package unit

import (
	"testing"

	"fsu/internal/collector/sensor"
)

// TestIsValidTemperature 测试温度值验证
func TestIsValidTemperature(t *testing.T) {
	// 测试有效温度范围
	validTemperatures := []float64{-40.0, 0.0, 25.0, 85.0}
	for _, temp := range validTemperatures {
		if !isValidTemperature(temp) {
			t.Errorf("Temperature %f should be valid", temp)
		}
	}

	// 测试无效温度范围
	invalidTemperatures := []float64{-40.1, 85.1}
	for _, temp := range invalidTemperatures {
		if isValidTemperature(temp) {
			t.Errorf("Temperature %f should be invalid", temp)
		}
	}
}

// TestIsValidHumidity 测试湿度值验证
func TestIsValidHumidity(t *testing.T) {
	// 测试有效湿度范围
	validHumidityValues := []float64{0.0, 50.0, 100.0}
	for _, hum := range validHumidityValues {
		if !isValidHumidity(hum) {
			t.Errorf("Humidity %f should be valid", hum)
		}
	}

	// 测试无效湿度范围
	invalidHumidityValues := []float64{-0.1, 100.1}
	for _, hum := range invalidHumidityValues {
		if isValidHumidity(hum) {
			t.Errorf("Humidity %f should be invalid", hum)
		}
	}
}

// TestSensorManager 测试传感器管理器
func TestSensorManager(t *testing.T) {
	// 创建传感器管理器
	manager := sensor.NewSensorManager()

	// 测试传感器计数
	if manager.GetSensorCount() != 0 {
		t.Errorf("Initial sensor count should be 0, got %d", manager.GetSensorCount())
	}

	// 测试添加和移除传感器
	// 注意：这里需要模拟传感器实现，实际测试时需要创建真实的传感器对象
	// 由于我们没有具体的传感器实现，这里只测试管理器的基本功能

	// 测试获取所有传感器
	sensors := manager.GetAllSensors()
	if len(sensors) != 0 {
		t.Errorf("Initial sensors length should be 0, got %d", len(sensors))
	}

	// 测试传感器状态
	status := manager.GetSensorStatus()
	if len(status) != 0 {
		t.Errorf("Initial status length should be 0, got %d", len(status))
	}
}

// 辅助函数：验证温度值是否合理
func isValidTemperature(temp float64) bool {
	return temp >= -40.0 && temp <= 85.0
}

// 辅助函数：验证湿度值是否合理
func isValidHumidity(hum float64) bool {
	return hum >= 0.0 && hum <= 100.0
}
