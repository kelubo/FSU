package plugin

import (
	"log"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

// DriverSpec 描述一个驱动进程的启动方式。
type DriverSpec struct {
	Name    string
	Command string
	Args    []string
}

// Supervisor 拉起并监管各驱动子进程：异常退出后按退避策略自动重启，Stop 时统一终止。
type Supervisor struct {
	mu      sync.Mutex
	procs   map[string]*exec.Cmd
	drivers map[string]*driverRun
	stopCh  chan struct{}
	wg      sync.WaitGroup
}

// driverRun 表示一个驱动的监管循环；stop 关闭后不再自动重启。
type driverRun struct {
	stop chan struct{}
}

// NewSupervisor 创建进程监管器。
func NewSupervisor() *Supervisor {
	return &Supervisor{
		procs:   make(map[string]*exec.Cmd),
		drivers: make(map[string]*driverRun),
		stopCh:  make(chan struct{}),
	}
}

// Start 异步启动一个驱动进程，并在其退出后自动重启。
// 同名驱动已在监管中时直接返回，可用于前端开关的重复启用。
func (s *Supervisor) Start(spec DriverSpec) {
	s.mu.Lock()
	if _, ok := s.drivers[spec.Name]; ok {
		s.mu.Unlock()
		return
	}
	run := &driverRun{stop: make(chan struct{})}
	s.drivers[spec.Name] = run
	s.mu.Unlock()

	s.wg.Add(1)
	go s.run(spec, run)
}

func (s *Supervisor) run(spec DriverSpec, run *driverRun) {
	defer s.wg.Done()

	const maxBackoff = 10 * time.Second
	backoff := 500 * time.Millisecond

	for {
		select {
		case <-s.stopCh:
			return
		case <-run.stop:
			return
		default:
		}

		cmd := exec.Command(spec.Command, spec.Args...)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		start := time.Now()

		if err := cmd.Start(); err != nil {
			log.Printf("supervisor: 启动驱动 %s 失败: %v", spec.Name, err)
		} else {
			// 注册进程与停止信号必须加锁判断，避免 StopDriver 在启动瞬间漏掉进程。
			s.mu.Lock()
			select {
			case <-s.stopCh:
				s.mu.Unlock()
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
				return
			case <-run.stop:
				s.mu.Unlock()
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
				return
			default:
			}
			s.procs[spec.Name] = cmd
			s.mu.Unlock()

			log.Printf("supervisor: 驱动 %s 已启动 (pid=%d)", spec.Name, cmd.Process.Pid)

			waitErr := cmd.Wait()

			s.mu.Lock()
			// 仅删除自己注册的进程，避免误删重启后新注册的进程。
			if s.procs[spec.Name] == cmd {
				delete(s.procs, spec.Name)
			}
			s.mu.Unlock()

			select {
			case <-s.stopCh:
				return
			case <-run.stop:
				return
			default:
			}
			log.Printf("supervisor: 驱动 %s 退出: %v", spec.Name, waitErr)
		}

		// 长时间稳定运行后重置退避
		if time.Since(start) > 30*time.Second {
			backoff = 500 * time.Millisecond
		}

		select {
		case <-s.stopCh:
			return
		case <-run.stop:
			return
		case <-time.After(backoff):
		}
		if backoff < maxBackoff {
			backoff *= 2
			if backoff > maxBackoff {
				backoff = maxBackoff
			}
		}
	}
}

// StopDriver 停止指定驱动并阻止其自动重启。未运行的名称会被忽略。
func (s *Supervisor) StopDriver(names ...string) {
	s.mu.Lock()
	targets := make([]*exec.Cmd, 0, len(names))
	for _, name := range names {
		if run, ok := s.drivers[name]; ok {
			close(run.stop)
			delete(s.drivers, name)
		}
		if c, ok := s.procs[name]; ok && c.Process != nil {
			targets = append(targets, c)
		}
	}
	s.mu.Unlock()

	for _, c := range targets {
		if err := c.Process.Signal(syscall.SIGTERM); err != nil {
			// Windows 不支持 SIGTERM，直接结束进程；监管循环已停止，不会重启。
			_ = c.Process.Kill()
		}
	}
}

// Restart 请求重启指定驱动。驱动收到 SIGTERM 退出后由 run 循环自动重新拉起，
// 从而重新读取配置文件。未运行或名称不匹配的驱动会被忽略。
func (s *Supervisor) Restart(names ...string) {
	type target struct {
		name string
		cmd  *exec.Cmd
	}

	s.mu.Lock()
	targets := make([]target, 0, len(names))
	for _, name := range names {
		if c, ok := s.procs[name]; ok && c.Process != nil {
			targets = append(targets, target{name: name, cmd: c})
		}
	}
	s.mu.Unlock()

	for _, t := range targets {
		log.Printf("supervisor: 正在重启驱动 %s (pid=%d)", t.name, t.cmd.Process.Pid)
		if err := t.cmd.Process.Signal(syscall.SIGTERM); err != nil {
			// Windows 不支持 SIGTERM，直接结束进程，由监管循环重新拉起。
			_ = t.cmd.Process.Kill()
		}
	}
}

// Stop 终止所有驱动进程：先 SIGTERM，超时后 SIGKILL。
func (s *Supervisor) Stop() {
	close(s.stopCh)

	s.mu.Lock()
	procs := make([]*exec.Cmd, 0, len(s.procs))
	for _, c := range s.procs {
		procs = append(procs, c)
	}
	s.mu.Unlock()

	for _, c := range procs {
		if c.Process != nil {
			c.Process.Signal(syscall.SIGTERM)
		}
	}

	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		for _, c := range procs {
			if c.Process != nil {
				c.Process.Kill()
			}
		}
		<-done
	}
}
