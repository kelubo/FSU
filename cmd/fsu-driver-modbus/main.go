// fsu-driver-modbus 是 RS485 Modbus 温湿度传感器的驱动进程。
// 它按配置轮询串口上的传感器，读取后通过插件协议转发给 fsu-core。
package main

import (
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"fsu/internal/collector"
	"fsu/internal/collector/modbus"
	"fsu/internal/collector/sensor"
	"fsu/internal/config"
	"fsu/internal/plugin"
	"fsu/internal/storage"
)

// coreSink 实现 storage.Storage，把采集器的写存储动作转发为插件上报。
// 驱动进程自身不做持久化，仅向上报。
type coreSink struct {
	client *plugin.Client
}

// StoreData 将一次采样封装为插件消息上报给 fsu-core。
func (s coreSink) StoreData(name, location, source string, data *sensor.SensorData) {
	if data == nil {
		return
	}
	sample := plugin.Sample{
		DeviceID: name,
		Name:     name,
		Location: location,
		Metrics: map[string]float64{
			plugin.MetricTemperature: data.Temperature,
			plugin.MetricHumidity:    data.Humidity,
		},
		Timestamp: data.Timestamp,
	}
	if err := s.client.SendSample(sample); err != nil {
		log.Printf("上报采样失败: %v", err)
	}
}

// GetLatestData 驱动侧无本地存储，返回空。
func (s coreSink) GetLatestData(string) (*sensor.SensorData, error) { return nil, nil }

// GetDataByTimeRange 驱动侧无本地存储，返回空。
func (s coreSink) GetDataByTimeRange(string, time.Time, time.Time) ([]*sensor.SensorData, error) {
	return nil, nil
}

// GetAllSensors 驱动侧无本地存储，返回空。
func (s coreSink) GetAllSensors() []string { return nil }

// ClearData 驱动侧无本地存储，空实现。
func (s coreSink) ClearData(string) error { return nil }

// Close 空实现。
func (s coreSink) Close() error { return nil }

func main() {
	configPath := flag.String("config", "configs/sensors.yaml", "配置文件路径")
	coreSocket := flag.String("core-socket", "/tmp/fsu-core.sock", "fsu-core 插件套接字路径")
	source := flag.String("source", "modbus", "驱动名称（上报时标识来源）")
	flag.Parse()

	cfg, err := config.Load(*configPath)
	if err != nil {
		log.Fatalf("加载配置失败: %v", err)
	}
	if !cfg.Collector.Enabled || cfg.Serial.Port == "" {
		log.Fatal("配置中 collector.enabled 为 false 或未配置串口，驱动退出")
	}

	client, err := plugin.Dial(*coreSocket, *source, 30*time.Second)
	if err != nil {
		log.Fatalf("连接 fsu-core 失败: %v", err)
	}
	defer client.Close()
	log.Printf("已连接 fsu-core: %s", *coreSocket)

	coll, err := buildModbusCollector(cfg, coreSink{client: client})
	if err != nil {
		log.Fatalf("创建采集器失败: %v", err)
	}
	defer coll.Close()
	log.Println("fsu-driver-modbus 已启动")

	waitForInterrupt()

	if err := coll.Stop(); err != nil {
		log.Printf("停止采集器出错: %v", err)
	}
	log.Println("fsu-driver-modbus 已退出")
}

// buildModbusCollector 创建并启动 RS485 Modbus 采集器。
// Modbus 客户端仅创建一次并复用给采集器与传感器，避免重复打开同一串口。
func buildModbusCollector(cfg *config.Config, store storage.Storage) (*collector.Collector, error) {
	modbusConfig := modbus.ClientConfig{
		Port:       cfg.Serial.Port,
		BaudRate:   cfg.Serial.BaudRate,
		DataBits:   cfg.Serial.DataBits,
		StopBits:   cfg.Serial.StopBits,
		Parity:     cfg.Serial.Parity,
		Timeout:    time.Duration(cfg.Collector.Timeout) * time.Second,
		RetryCount: cfg.Collector.RetryCount,
	}

	client, err := modbus.NewClient(modbusConfig)
	if err != nil {
		return nil, err
	}

	// 传感器可单独指定采集间隔，未指定时继承 collector.interval。
	intervals := make(map[byte]time.Duration)
	for _, sc := range cfg.Sensors {
		if sc.Interval > 0 {
			intervals[sc.Address] = time.Duration(sc.Interval) * time.Second
		}
	}

	collectorConfig := collector.CollectorConfig{
		Port:            cfg.Serial.Port,
		BaudRate:        cfg.Serial.BaudRate,
		DataBits:        cfg.Serial.DataBits,
		StopBits:        cfg.Serial.StopBits,
		Parity:          cfg.Serial.Parity,
		Timeout:         time.Duration(cfg.Collector.Timeout) * time.Second,
		RetryCount:      cfg.Collector.RetryCount,
		Interval:        time.Duration(cfg.Collector.Interval) * time.Second,
		SensorIntervals: intervals,
		Storage:         store,
		Client:          client,
	}

	coll, err := collector.NewCollector(collectorConfig)
	if err != nil {
		client.Close()
		return nil, err
	}

	for _, sc := range cfg.Sensors {
		sensorObj := sensor.NewModbusHumidityTemperatureSensor(
			sc.Address,
			sc.Name,
			sc.Location,
			client,
			sensor.RegisterMap{
				Temperature:             sc.RegisterMap.Temperature,
				Humidity:                sc.RegisterMap.Humidity,
				TemperatureCompensation: sc.RegisterMap.TemperatureCompensation,
				HumidityCompensation:    sc.RegisterMap.HumidityCompensation,
			},
		)
		sensorObj.SetCompensation(sc.Compensation.Temperature, sc.Compensation.Humidity)

		if err := coll.AddSensor(sensorObj); err != nil {
			log.Printf("添加传感器 %s 失败: %v", sc.Name, err)
		} else {
			log.Printf("已添加传感器: %s (地址: %d, 位置: %s)", sc.Name, sc.Address, sc.Location)
		}
	}

	if err := coll.Start(); err != nil {
		return nil, err
	}

	return coll, nil
}

// waitForInterrupt 等待中断信号。
func waitForInterrupt() {
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)
	<-sigChan
}
