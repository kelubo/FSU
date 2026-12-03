package storage

import (
	"strings"
	"time"

	"fsu/internal/collector/sensor"
)

// Storage 存储接口
type Storage interface {
	// StoreData 存储传感器数据，source 标识数据来源驱动。
	StoreData(sensorName, location, source string, data *sensor.SensorData)
	// GetLatestData 获取最新数据
	GetLatestData(sensorName string) (*sensor.SensorData, error)
	// GetDataByTimeRange 根据时间范围获取数据
	GetDataByTimeRange(sensorName string, startTime, endTime time.Time) ([]*sensor.SensorData, error)
	// GetAllSensors 获取所有传感器名称
	GetAllSensors() []string
	// ClearData 清除数据
	ClearData(sensorName string) error
	// Close 关闭存储
	Close() error
}

// MemoryStorage 内存存储实现
type MemoryStorage struct {
	data       map[string][]*sensor.SensorData
	maxSamples int
}

// NewMemoryStorage 创建新的内存存储
func NewMemoryStorage(maxSamples int) *MemoryStorage {
	if maxSamples <= 0 {
		maxSamples = 1000 // 默认值
	}
	return &MemoryStorage{
		data:       make(map[string][]*sensor.SensorData),
		maxSamples: maxSamples,
	}
}

// StoreData 存储传感器数据
func (s *MemoryStorage) StoreData(sensorName, location, source string, data *sensor.SensorData) {
	key := sensorName
	if location != "" {
		key = sensorName + "@" + location
	}

	// 添加数据
	s.data[key] = append(s.data[key], data)

	// 限制数据量
	if len(s.data[key]) > s.maxSamples {
		s.data[key] = s.data[key][len(s.data[key])-s.maxSamples:]
	}
}

// GetLatestData 获取最新数据
func (s *MemoryStorage) GetLatestData(sensorName string) (*sensor.SensorData, error) {
	var latest *sensor.SensorData
	pick := func(data []*sensor.SensorData) {
		for _, d := range data {
			if d != nil && (latest == nil || d.Timestamp.After(latest.Timestamp)) {
				latest = d
			}
		}
	}

	if data, exists := s.data[sensorName]; exists {
		pick(data)
	}
	if latest != nil {
		return latest, nil
	}

	// 尝试带位置的键（补录历史数据时不能取最后写入的一条）
	for key, data := range s.data {
		if len(key) > len(sensorName) && key[:len(sensorName)] == sensorName && key[len(sensorName)] == '@' {
			pick(data)
		}
	}

	return latest, nil
}

// GetDataByTimeRange 根据时间范围获取数据
func (s *MemoryStorage) GetDataByTimeRange(sensorName string, startTime, endTime time.Time) ([]*sensor.SensorData, error) {
	var result []*sensor.SensorData

	// 检查直接匹配
	if data, exists := s.data[sensorName]; exists {
		for _, d := range data {
			if (d.Timestamp.After(startTime) || d.Timestamp.Equal(startTime)) && 
			   (d.Timestamp.Before(endTime) || d.Timestamp.Equal(endTime)) {
				result = append(result, d)
			}
		}
	}

	// 检查带位置的键
	for key, data := range s.data {
		if key != sensorName && (len(key) <= len(sensorName) || key[:len(sensorName)] != sensorName || key[len(sensorName)] != '@') {
			continue
		}

		for _, d := range data {
			if (d.Timestamp.After(startTime) || d.Timestamp.Equal(startTime)) && 
			   (d.Timestamp.Before(endTime) || d.Timestamp.Equal(endTime)) {
				result = append(result, d)
			}
		}
	}

	return result, nil
}

// GetAllSensors 获取所有传感器名称
func (s *MemoryStorage) GetAllSensors() []string {
	var sensors []string
	seen := make(map[string]bool)

	for key := range s.data {
		// 提取传感器名称（去除位置部分）
		sensorName := key
		if atIdx := strings.LastIndex(key, "@"); atIdx != -1 {
			sensorName = key[:atIdx]
		}

		if !seen[sensorName] {
			sensors = append(sensors, sensorName)
			seen[sensorName] = true
		}
	}

	return sensors
}

// ClearData 清除数据
func (s *MemoryStorage) ClearData(sensorName string) error {
	// 清除直接匹配的
	delete(s.data, sensorName)

	// 清除带位置的
	for key := range s.data {
		if len(key) > len(sensorName) && key[:len(sensorName)] == sensorName && key[len(sensorName)] == '@' {
			delete(s.data, key)
		}
	}

	return nil
}

// Close 关闭存储
func (s *MemoryStorage) Close() error {
	// 内存存储不需要关闭
	return nil
}
