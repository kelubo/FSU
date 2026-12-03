// fsu-driver-rsnet 是仁硕电子（建大仁科）WiFi 温湿度计的驱动进程。
// 它监听 TCP 端口接收设备主动上报，解析后通过插件协议转发给 fsu-core。
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"fsu/internal/collector/rsnet"
	"fsu/internal/config"
	"fsu/internal/plugin"
)

// sensorMeta 传感器名称与位置。
type sensorMeta struct {
	Name     string
	Location string
}

func main() {
	configPath := flag.String("config", "configs/sensors.yaml", "配置文件路径")
	coreSocket := flag.String("core-socket", "/tmp/fsu-core.sock", "fsu-core 插件套接字路径")
	source := flag.String("source", "rsnet", "驱动名称（上报时标识来源）")
	flag.Parse()

	cfg, err := config.Load(*configPath)
	if err != nil {
		log.Fatalf("加载配置失败: %v", err)
	}
	if !cfg.RSNet.Enabled {
		log.Fatal("配置中 rsnet.enabled 为 false，驱动退出")
	}

	client, err := plugin.Dial(*coreSocket, *source, 30*time.Second)
	if err != nil {
		log.Fatalf("连接 fsu-core 失败: %v", err)
	}
	defer client.Close()
	log.Printf("已连接 fsu-core: %s", *coreSocket)

	nameMap := make(map[[2]int]sensorMeta)
	for _, s := range cfg.RSNet.Sensors {
		nameMap[[2]int{s.DeviceID, s.NodeID}] = sensorMeta{Name: s.Name, Location: s.Location}
	}

	handler := rsnet.HandlerFunc(func(rt *rsnet.RealtimeData) {
		for _, node := range rt.Nodes {
			meta, ok := nameMap[[2]int{rt.DeviceID, node.NodeID}]
			if !ok {
				meta = sensorMeta{Name: fmt.Sprintf("RS-WS-WIFI-6-%d-%d", rt.DeviceID, node.NodeID)}
			}
			sample := plugin.Sample{
				DeviceID: fmt.Sprintf("%d", rt.DeviceID),
				NodeID:   fmt.Sprintf("%d", node.NodeID),
				Name:     meta.Name,
				Location: meta.Location,
				Metrics: map[string]float64{
					plugin.MetricTemperature: node.Temperature,
					plugin.MetricHumidity:    node.Humidity,
				},
				Timestamp: time.Now(),
			}
			if err := client.SendSample(sample); err != nil {
				log.Printf("上报采样失败: %v", err)
			}
		}
	})

	listen := cfg.RSNet.Listen
	if listen == "" {
		listen = ":2404"
	}
	server := rsnet.NewServer(listen, handler)
	if err := server.Start(); err != nil {
		log.Fatalf("启动 rsnet 服务端失败: %v", err)
	}
	defer server.Stop()
	log.Printf("rsnet 服务端已监听: %s", listen)

	waitForInterrupt()
	log.Println("fsu-driver-rsnet 已退出")
}

// waitForInterrupt 等待中断信号。
func waitForInterrupt() {
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)
	<-sigChan
}
