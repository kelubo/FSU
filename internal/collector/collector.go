package collector

import (
	"log"
	"sync"
	"time"

	"fsu/internal/collector/modbus"
	"fsu/internal/collector/sensor"
	"fsu/internal/storage"
)

// CollectorConfig 采集器配置
type CollectorConfig struct {
	Port       string
	BaudRate   int
	DataBits   int
	StopBits   int
	Parity     string
	Timeout    time.Duration
	RetryCount int
	Interval   time.Duration
	Storage    storage.Storage
	// SensorIntervals 按传感器地址覆盖 Interval；未配置的地址沿用 Interval。
	SensorIntervals map[byte]time.Duration
	// Client 为可选的外部 Modbus 客户端；非 nil 时直接复用，不再自行打开串口。
	Client *modbus.Client
}

// Collector 数据采集器
type Collector struct {
	config      CollectorConfig
	client      *modbus.Client
	sensorMgr   *sensor.SensorManager
	storage     storage.Storage
	isRunning   bool
	mu          sync.Mutex
	lastCollect time.Time
	// scanMu 保证同一时刻只有一次总线扫描，RS485 为半双工总线。
	scanMu  sync.Mutex
	lastRun map[byte]time.Time
}

// NewCollector 创建新的数据采集器
func NewCollector(config CollectorConfig) (*Collector, error) {
	// 优先复用外部已创建的 Modbus 客户端，避免重复打开同一串口
	client := config.Client
	if client == nil {
		modbusConfig := modbus.ClientConfig{
			Port:       config.Port,
			BaudRate:   config.BaudRate,
			DataBits:   config.DataBits,
			StopBits:   config.StopBits,
			Parity:     config.Parity,
			Timeout:    config.Timeout,
			RetryCount: config.RetryCount,
		}

		var err error
		client, err = modbus.NewClient(modbusConfig)
		if err != nil {
			return nil, err
		}
	}

	return &Collector{
		config:      config,
		client:      client,
		sensorMgr:   sensor.NewSensorManager(),
		storage:     config.Storage,
		isRunning:   false,
		lastCollect: time.Time{},
		lastRun:     make(map[byte]time.Time),
	}, nil
}

// Close 关闭采集器
func (c *Collector) Close() error {
	c.Stop()
	if c.client != nil {
		return c.client.Close()
	}
	return nil
}

// Start 启动采集器
func (c *Collector) Start() error {
	c.mu.Lock()
	if c.isRunning {
		c.mu.Unlock()
		return nil
	}
	c.isRunning = true
	c.mu.Unlock()

	log.Println("Starting data collector...")

	// 启动采集协程
	go c.collectLoop()

	return nil
}

// Stop 停止采集器
func (c *Collector) Stop() error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if !c.isRunning {
		return nil
	}

	log.Println("Stopping data collector...")
	c.isRunning = false
	return nil
}

// AddSensor 添加传感器
func (c *Collector) AddSensor(sensor sensor.HumidityTemperatureSensor) error {
	return c.sensorMgr.AddSensor(sensor)
}

// RemoveSensor 移除传感器
func (c *Collector) RemoveSensor(address byte) error {
	return c.sensorMgr.RemoveSensor(address)
}

// GetSensor 获取传感器
func (c *Collector) GetSensor(address byte) (sensor.HumidityTemperatureSensor, bool) {
	return c.sensorMgr.GetSensor(address)
}

// GetAllSensors 获取所有传感器
func (c *Collector) GetAllSensors() []sensor.HumidityTemperatureSensor {
	return c.sensorMgr.GetAllSensors()
}

// CollectData 手动采集数据
func (c *Collector) CollectData() map[byte]*sensor.SensorData {
	c.scanMu.Lock()
	defer c.scanMu.Unlock()

	data := c.sensorMgr.ScanSensors()
	c.setLastCollect(time.Now())

	// 存储数据
	if c.storage != nil {
		for addr, sensorData := range data {
			sensorObj, exists := c.sensorMgr.GetSensor(addr)
			if exists {
				c.storage.StoreData(sensorObj.GetName(), sensorObj.GetLocation(), "", sensorData)
			}
		}
	}

	return data
}

// GetLatestData 获取最新数据
func (c *Collector) GetLatestData() map[byte]*sensor.SensorData {
	return c.CollectData()
}

// GetSensorData 获取指定传感器数据
func (c *Collector) GetSensorData(address byte) (*sensor.SensorData, error) {
	sensorObj, exists := c.sensorMgr.GetSensor(address)
	if !exists {
		return nil, modbus.ErrInvalidResponse
	}

	return sensorObj.ReadAll()
}

// GetCollectorStatus 获取采集器状态
func (c *Collector) GetCollectorStatus() map[string]interface{} {
	c.mu.Lock()
	defer c.mu.Unlock()

	return map[string]interface{}{
		"is_running":    c.isRunning,
		"last_collect":  c.lastCollect,
		"sensor_count":  c.sensorMgr.GetSensorCount(),
		"sensor_status": c.sensorMgr.GetSensorStatus(),
	}
}

// collectLoop 采集循环。按各传感器的间隔依次扫描，保证总线串行访问。
func (c *Collector) collectLoop() {
	// 首次采集所有传感器
	c.collectDue(true)

	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()

	for range ticker.C {
		c.mu.Lock()
		running := c.isRunning
		c.mu.Unlock()
		if !running {
			return
		}
		c.collectDue(false)
	}
}

// collectDue 扫描到期的传感器；force 为 true 时忽略间隔。
func (c *Collector) collectDue(force bool) {
	c.scanMu.Lock()
	defer c.scanMu.Unlock()

	now := time.Now()
	for _, sensorObj := range c.sensorMgr.GetAllSensors() {
		addr := sensorObj.GetAddress()
		if !force {
			last := c.lastRun[addr]
			if !last.IsZero() && now.Sub(last) < c.intervalFor(addr) {
				continue
			}
		}

		data, err := sensorObj.ReadAll()
		if err != nil {
			data = &sensor.SensorData{
				Timestamp: now,
				Status:    "error",
				Error:     err.Error(),
			}
		}
		c.lastRun[addr] = now
		c.setLastCollect(now)

		if c.storage != nil {
			c.storage.StoreData(sensorObj.GetName(), sensorObj.GetLocation(), "", data)
		}
	}
}

func (c *Collector) intervalFor(address byte) time.Duration {
	if interval, ok := c.config.SensorIntervals[address]; ok && interval > 0 {
		return interval
	}
	if c.config.Interval > 0 {
		return c.config.Interval
	}
	return 10 * time.Second
}

func (c *Collector) setLastCollect(t time.Time) {
	c.mu.Lock()
	c.lastCollect = t
	c.mu.Unlock()
}
