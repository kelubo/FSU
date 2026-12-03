// fsu-core 是动力环境监测系统的核心进程：
// 加载配置、初始化存储、按 plugins 配置拉起各厂商驱动子进程，
// 并统一接收驱动上报的采样并落库。核心进程不包含任何厂商协议实现，
// 因此其二进制体积恒定，新增厂商只需新增驱动进程。
package main

import (
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"fsu/internal/api"
	"fsu/internal/auth"
	"fsu/internal/collector/sensor"
	"fsu/internal/config"
	"fsu/internal/plugin"
	"fsu/internal/storage"
)

// coreHandler 将各驱动上报的采样统一写入存储。
type coreHandler struct {
	store storage.Storage
}

// OnSample 把插件采样转换为通用传感器数据并落库。
func (h coreHandler) OnSample(source string, s *plugin.Sample) {
	name := s.Name
	if name == "" {
		name = fmt.Sprintf("%s-%s-%s", source, s.DeviceID, s.NodeID)
	}
	ts := s.Timestamp
	if ts.IsZero() {
		ts = time.Now()
	}
	data := &sensor.SensorData{
		Temperature: s.Metrics[plugin.MetricTemperature],
		Humidity:    s.Metrics[plugin.MetricHumidity],
		Timestamp:   ts,
		Status:      "ok",
	}
	h.store.StoreData(name, s.Location, source, data)
}

// OnStatus 记录驱动状态。
func (h coreHandler) OnStatus(source, state, message string) {
	log.Printf("驱动 %s 状态: %s %s", source, state, message)
}

// printPasswordHash 从输入读取明文密码并输出可写入 auth.users[].password_hash 的哈希。
func printPasswordHash(in io.Reader, out io.Writer) error {
	data, err := io.ReadAll(io.LimitReader(in, 4096))
	if err != nil {
		return err
	}
	password := strings.TrimRight(string(data), "\r\n")
	if password == "" {
		return fmt.Errorf("密码不能为空")
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, hash)
	return err
}

func main() {
	configPath := flag.String("config", "configs/sensors.yaml", "配置文件路径")
	hashPassword := flag.Bool("hash-password", false, "从标准输入读取明文密码并输出哈希后退出")
	flag.Parse()

	if *hashPassword {
		if err := printPasswordHash(os.Stdin, os.Stdout); err != nil {
			log.Fatalf("生成密码哈希失败: %v", err)
		}
		return
	}

	cfg, err := config.Load(*configPath)
	if err != nil {
		log.Fatalf("加载配置失败: %v", err)
	}

	store, err := newStorage(cfg)
	if err != nil {
		log.Fatalf("初始化存储失败: %v", err)
	}
	defer store.Close()

	supervisor := plugin.NewSupervisor()

	socket := cfg.Plugins.Socket
	if socket == "" {
		socket = "/tmp/fsu-core.sock"
	}

	// 预先构建驱动启动参数，供初始启动和前端开关启用时复用。
	driverSpecs := make(map[string]plugin.DriverSpec, len(cfg.Plugins.Drivers))
	for _, d := range cfg.Plugins.Drivers {
		if strings.TrimSpace(d.Command) == "" {
			continue
		}
		args := make([]string, 0, len(d.Args)+6)
		args = append(args, d.Args...)
		args = append(args, "-config", *configPath, "-core-socket", socket, "-source", d.Name)
		driverSpecs[d.Name] = plugin.DriverSpec{Name: d.Name, Command: d.Command, Args: args}
	}

	apiServer, err := api.Start(cfg, store, *configPath)
	if err != nil {
		log.Fatalf("启动 HTTP API 失败: %v", err)
	}
	defer apiServer.Stop()
	// 传感器配置变更后由 API 触发对应驱动重启，使新配置生效。
	apiServer.SetDriverRestarter(supervisor.Restart)
	// 前端开关即时启用或停止驱动；配置已由 API 写回 YAML。
	apiServer.SetDriverToggler(func(name string, enabled bool) {
		if !enabled {
			supervisor.StopDriver(name)
			return
		}
		spec, ok := driverSpecs[name]
		if !ok {
			log.Printf("驱动 %s 未配置可执行命令，无法启动", name)
			return
		}
		supervisor.Start(spec)
	})

	server := plugin.NewServer(socket, coreHandler{store: store})
	if err := server.Start(); err != nil {
		log.Fatalf("启动插件服务失败: %v", err)
	}
	defer server.Stop()
	log.Printf("插件服务已监听: %s", socket)

	started := 0
	for _, d := range cfg.Plugins.Drivers {
		if !d.Enabled {
			log.Printf("驱动 %s 未启用，跳过", d.Name)
			continue
		}
		spec, ok := driverSpecs[d.Name]
		if !ok {
			log.Printf("驱动 %s 未配置可执行命令，跳过", d.Name)
			continue
		}
		supervisor.Start(spec)
		started++
	}
	if started == 0 {
		log.Println("警告: 未启用任何驱动，fsu-core 仅保持插件服务")
	}

	waitForInterrupt()

	log.Println("正在停止驱动进程...")
	supervisor.Stop()
	log.Println("fsu-core 已退出")
}

// newStorage 依据配置创建存储后端。
// edge_outbox 是生产形态：本地只留未发送队列，中心由 InfluxDB 3.x 长期保存。
func newStorage(cfg *config.Config) (storage.Storage, error) {
	switch cfg.Storage.Type {
	case "edge_outbox":
		return storage.NewEdgeOutbox(
			storage.EdgeOutboxConfig{
				Path:          cfg.Storage.Path,
				FlushInterval: time.Duration(cfg.Storage.Outbox.FlushInterval) * time.Second,
				BatchSize:     cfg.Storage.Outbox.BatchSize,
				MaxBytes:      cfg.Storage.Outbox.MaxBytes,
				MaxAge:        time.Duration(cfg.Storage.Outbox.MaxAgeDays) * 24 * time.Hour,
			},
			storage.InfluxWriterConfig{
				URL:      cfg.Influx.URL,
				Database: cfg.Influx.Database,
				Token:    cfg.Influx.Token,
				Timeout:  time.Duration(cfg.Influx.Timeout) * time.Second,
			},
		)
	case "sqlite":
		return storage.NewSQLiteStorage(cfg.Storage.Path, cfg.Storage.MaxSamples)
	case "memory":
		return storage.NewMemoryStorage(cfg.Storage.MaxSamples), nil
	default:
		return nil, fmt.Errorf("无效的存储类型: %s", cfg.Storage.Type)
	}
}

// waitForInterrupt 等待中断信号。
func waitForInterrupt() {
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)
	<-sigChan
	fmt.Println("\n收到中断信号，正在退出...")
}
