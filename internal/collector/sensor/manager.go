package sensor

import (
	"sync"
	"time"
)

// SensorManager 传感器管理器
type SensorManager struct {
	sensors     map[byte]HumidityTemperatureSensor
	mu          sync.RWMutex
	lastScanTime time.Time
}

// NewSensorManager 创建新的传感器管理器
func NewSensorManager() *SensorManager {
	return &SensorManager{
		sensors:     make(map[byte]HumidityTemperatureSensor),
		lastScanTime: time.Time{},
	}
}

// AddSensor 添加传感器
func (m *SensorManager) AddSensor(sensor HumidityTemperatureSensor) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	
	m.sensors[sensor.GetAddress()] = sensor
	return nil
}

// RemoveSensor 移除传感器
func (m *SensorManager) RemoveSensor(address byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	
	delete(m.sensors, address)
	return nil
}

// GetSensor 获取传感器
func (m *SensorManager) GetSensor(address byte) (HumidityTemperatureSensor, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	
	sensor, exists := m.sensors[address]
	return sensor, exists
}

// GetAllSensors 获取所有传感器
func (m *SensorManager) GetAllSensors() []HumidityTemperatureSensor {
	m.mu.RLock()
	defer m.mu.RUnlock()
	
	sensors := make([]HumidityTemperatureSensor, 0, len(m.sensors))
	for _, sensor := range m.sensors {
		sensors = append(sensors, sensor)
	}
	return sensors
}

// GetSensorCount 获取传感器数量
func (m *SensorManager) GetSensorCount() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	
	return len(m.sensors)
}

// ScanSensors 扫描所有传感器
func (m *SensorManager) ScanSensors() map[byte]*SensorData {
	m.mu.RLock()
	sensors := make([]HumidityTemperatureSensor, 0, len(m.sensors))
	for _, sensor := range m.sensors {
		sensors = append(sensors, sensor)
	}
	m.mu.RUnlock()
	
	// RS485 是半双工总线，必须串行读取，不能并发访问同一串口。
	results := make(map[byte]*SensorData)
	for _, s := range sensors {
		data, err := s.ReadAll()
		if err != nil {
			// 创建错误数据
			data = &SensorData{
				Temperature: 0,
				Humidity:    0,
				Timestamp:   time.Now(),
				Status:      "error",
				Error:       err.Error(),
			}
		}
		results[s.GetAddress()] = data
	}

	m.lastScanTime = time.Now()
	return results
}

// GetSensorStatus 获取传感器状态
func (m *SensorManager) GetSensorStatus() map[byte]string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	
	status := make(map[byte]string)
	for address, sensor := range m.sensors {
		status[address] = sensor.GetStatus()
	}
	return status
}

// GetLastScanTime 获取最后扫描时间
func (m *SensorManager) GetLastScanTime() time.Time {
	m.mu.RLock()
	defer m.mu.RUnlock()
	
	return m.lastScanTime
}
