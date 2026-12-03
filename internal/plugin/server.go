package plugin

import (
	"bufio"
	"encoding/json"
	"log"
	"net"
	"os"
	"sync"
)

// Handler 处理驱动上报的数据。source 为驱动名称。
type Handler interface {
	OnSample(source string, s *Sample)
	OnStatus(source, state, message string)
}

// Server 是 fsu-core 侧的插件服务端，监听 Unix 域套接字接收各驱动进程上报。
type Server struct {
	socket  string
	handler Handler

	mu      sync.Mutex
	ln      net.Listener
	conns   map[net.Conn]struct{}
	wg      sync.WaitGroup
	running bool
}

// NewServer 创建插件服务端。socket 为 Unix 域套接字文件路径。
func NewServer(socket string, handler Handler) *Server {
	return &Server{socket: socket, handler: handler, conns: make(map[net.Conn]struct{})}
}

// Start 移除残留套接字文件并开始监听。
func (s *Server) Start() error {
	if err := os.RemoveAll(s.socket); err != nil {
		return err
	}
	ln, err := net.Listen("unix", s.socket)
	if err != nil {
		return err
	}

	s.mu.Lock()
	s.ln = ln
	s.running = true
	s.mu.Unlock()

	s.wg.Add(1)
	go s.acceptLoop(ln)
	return nil
}

func (s *Server) acceptLoop(ln net.Listener) {
	defer s.wg.Done()
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		s.conns[conn] = struct{}{}
		s.mu.Unlock()

		s.wg.Add(1)
		go s.handleConn(conn)
	}
}

func (s *Server) handleConn(conn net.Conn) {
	defer s.wg.Done()
	defer conn.Close()
	defer func() {
		s.mu.Lock()
		delete(s.conns, conn)
		s.mu.Unlock()
	}()

	source := ""
	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 0, 4096), 1<<20)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}

		var m Message
		if err := json.Unmarshal(line, &m); err != nil {
			log.Printf("plugin: 解析消息失败（%s）: %v", conn.RemoteAddr(), err)
			continue
		}
		if m.Source != "" {
			source = m.Source
		}

		switch m.Type {
		case TypeHello:
			log.Printf("plugin: 驱动 %s 已连接", source)
		case TypeSample:
			if m.Sample != nil && s.handler != nil {
				s.handler.OnSample(source, m.Sample)
			}
		case TypeStatus:
			if m.Status != nil && s.handler != nil {
				s.handler.OnStatus(source, m.Status.State, m.Status.Message)
			}
		}
	}

	if err := scanner.Err(); err != nil {
		log.Printf("plugin: 驱动 %s 连接异常: %v", source, err)
	}
	if source != "" {
		log.Printf("plugin: 驱动 %s 已断开", source)
	}
}

// Stop 停止监听、关闭所有连接并清理套接字文件。
func (s *Server) Stop() {
	s.mu.Lock()
	if !s.running {
		s.mu.Unlock()
		return
	}
	s.running = false
	ln := s.ln
	s.ln = nil
	conns := make([]net.Conn, 0, len(s.conns))
	for c := range s.conns {
		conns = append(conns, c)
	}
	s.mu.Unlock()

	if ln != nil {
		ln.Close()
	}
	for _, c := range conns {
		c.Close()
	}
	s.wg.Wait()
	os.Remove(s.socket)
}
