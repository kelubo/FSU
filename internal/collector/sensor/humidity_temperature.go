package sensor

import (
	"errors"
	"time"

	"fsu/internal/collector/modbus"
)

// 错误定义
var (
	ErrSensorNotConnected = errors.New("sensor not connected")
	ErrSensorReadFailed   = errors.New("sensor read failed")
	ErrInvalidSensorData  = errors.New("invalid sensor data")
)

// SensorData 传感器数据
type SensorData struct {
	Temperature      float64   `json:"temperature"`
	Humidity         float64   `json:"humidity"`
	TemperatureRaw   uint16    `json:"temperature_raw"`
	HumidityRaw      uint16    `json:"humidity_raw"`
	Timestamp        time.Time `json:"timestamp"`
	Status           string    `json:"status"`
	Error            string    `json:"error,omitempty"`
}

// HumidityTemperatureSensor 温湿度传感器接口
type HumidityTemperatureSensor interface {
	// ReadTemperature 读取温度
	ReadTemperature() (float64, error)
	// ReadHumidity 读取湿度
	ReadHumidity() (float64, error)
	// ReadAll 读取所有数据
	ReadAll() (*SensorData, error)
	// GetAddress 获取传感器地址
	GetAddress() byte
	// GetName 获取传感器名称
	GetName() string
	// GetLocation 获取传感器位置
	GetLocation() string
	// GetStatus 获取传感器状态
	GetStatus() string
	// SetCompensation 设置补偿值
	SetCompensation(tempComp, humComp float64)
}

// RegisterMap 寄存器映射
type RegisterMap struct {
	Temperature             uint16 `json:"temperature"`
	Humidity                uint16 `json:"humidity"`
	TemperatureCompensation uint16 `json:"temperature_compensation"`
	HumidityCompensation    uint16 `json:"humidity_compensation"`
}

// ModbusHumidityTemperatureSensor Modbus温湿度传感器实现
type ModbusHumidityTemperatureSensor struct {
	address                 byte
	name                    string
	location                string
	client                  *modbus.Client
	registerMap             RegisterMap
	temperatureCompensation float64
	humidityCompensation    float64
	status                  string
	lastReadTime            time.Time
	lastError               string
}

// NewModbusHumidityTemperatureSensor 创建新的Modbus温湿度传感器
func NewModbusHumidityTemperatureSensor(
	address byte,
	name string,
	location string,
	client *modbus.Client,
	registerMap RegisterMap,
) *ModbusHumidityTemperatureSensor {
	return &ModbusHumidityTemperatureSensor{
		address:                 address,
		name:                    name,
		location:                location,
		client:                  client,
		registerMap:             registerMap,
		temperatureCompensation: 0.0,
		humidityCompensation:    0.0,
		status:                  "initializing",
		lastReadTime:            time.Time{},
		lastError:               "",
	}
}

// ReadTemperature 读取温度
func (s *ModbusHumidityTemperatureSensor) ReadTemperature() (float64, error) {
	data, err := s.ReadAll()
	if err != nil {
		return 0, err
	}
	return data.Temperature, nil
}

// ReadHumidity 读取湿度
func (s *ModbusHumidityTemperatureSensor) ReadHumidity() (float64, error) {
	data, err := s.ReadAll()
	if err != nil {
		return 0, err
	}
	return data.Humidity, nil
}

// ReadAll 读取所有数据
func (s *ModbusHumidityTemperatureSensor) ReadAll() (*SensorData, error) {
	// 读取温度和湿度寄存器
	registers, err := s.client.ReadInputRegisters(s.address, s.registerMap.Temperature, 2)
	if err != nil {
		s.status = "error"
		s.lastError = err.Error()
		return nil, ErrSensorReadFailed
	}

	if len(registers) < 2 {
		s.status = "error"
		s.lastError = "insufficient data"
		return nil, ErrInvalidSensorData
	}

	// 解析温度数据（假设温度数据为0.1℃单位）
	temperatureRaw := registers[0]
	temperature := float64(temperatureRaw) / 10.0

	// 解析湿度数据（假设湿度数据为0.1%RH单位）
	humidityRaw := registers[1]
	humidity := float64(humidityRaw) / 10.0

	// 应用补偿
	temperature += s.temperatureCompensation
	humidity += s.humidityCompensation

	// 验证数据合理性
	if !isValidTemperature(temperature) {
		s.status = "error"
		s.lastError = "invalid temperature value"
		return nil, ErrInvalidSensorData
	}

	if !isValidHumidity(humidity) {
		s.status = "error"
		s.lastError = "invalid humidity value"
		return nil, ErrInvalidSensorData
	}

	// 更新状态
	s.status = "ok"
	s.lastError = ""
	s.lastReadTime = time.Now()

	return &SensorData{
		Temperature:      temperature,
		Humidity:         humidity,
		TemperatureRaw:   temperatureRaw,
		HumidityRaw:      humidityRaw,
		Timestamp:        s.lastReadTime,
		Status:           s.status,
	}, nil
}

// GetAddress 获取传感器地址
func (s *ModbusHumidityTemperatureSensor) GetAddress() byte {
	return s.address
}

// GetName 获取传感器名称
func (s *ModbusHumidityTemperatureSensor) GetName() string {
	return s.name
}

// GetLocation 获取传感器位置
func (s *ModbusHumidityTemperatureSensor) GetLocation() string {
	return s.location
}

// GetStatus 获取传感器状态
func (s *ModbusHumidityTemperatureSensor) GetStatus() string {
	return s.status
}

// SetCompensation 设置补偿值
func (s *ModbusHumidityTemperatureSensor) SetCompensation(tempComp, humComp float64) {
	s.temperatureCompensation = tempComp
	s.humidityCompensation = humComp
}

// 验证温度值是否合理
func isValidTemperature(temp float64) bool {
	return temp >= -40.0 && temp <= 85.0
}

// 验证湿度值是否合理
func isValidHumidity(hum float64) bool {
	return hum >= 0.0 && hum <= 100.0
}
