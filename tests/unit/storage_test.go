package unit

import (
	"testing"
	"time"

	"fsu/internal/collector/sensor"
	"fsu/internal/storage"
)

// TestMemoryStorage 测试内存存储
func TestMemoryStorage(t *testing.T) {
	// 创建内存存储
	memStorage := storage.NewMemoryStorage(100)

	// 创建测试数据
	testData := &sensor.SensorData{
		Temperature:  25.5,
		Humidity:     60.0,
		TemperatureRaw: 255,
		HumidityRaw:    600,
		Timestamp:     time.Now(),
		Status:        "ok",
	}

	// 测试存储数据
	memStorage.StoreData("sensor1", "room1", "", testData)

	// 测试获取最新数据
	latestData, err := memStorage.GetLatestData("sensor1")
	if err != nil {
		t.Errorf("GetLatestData failed: %v", err)
	}

	if latestData == nil {
		t.Error("GetLatestData returned nil")
	}

	// 测试获取所有传感器
	sensors := memStorage.GetAllSensors()
	if len(sensors) != 1 {
		t.Errorf("GetAllSensors returned %d sensors, expected 1", len(sensors))
	}

	if sensors[0] != "sensor1" {
		t.Errorf("GetAllSensors returned incorrect sensor name: expected 'sensor1', got '%s'", sensors[0])
	}

	// 测试根据时间范围获取数据
	startTime := time.Now().Add(-1 * time.Hour)
	endTime := time.Now().Add(1 * time.Hour)
	dataByTimeRange, err := memStorage.GetDataByTimeRange("sensor1", startTime, endTime)
	if err != nil {
		t.Errorf("GetDataByTimeRange failed: %v", err)
	}

	if len(dataByTimeRange) != 1 {
		t.Errorf("GetDataByTimeRange returned %d data points, expected 1", len(dataByTimeRange))
	}

	// 测试清除数据
	err = memStorage.ClearData("sensor1")
	if err != nil {
		t.Errorf("ClearData failed: %v", err)
	}

	// 验证数据已清除
	latestDataAfterClear, err := memStorage.GetLatestData("sensor1")
	if err != nil {
		t.Errorf("GetLatestData after clear failed: %v", err)
	}

	if latestDataAfterClear != nil {
		t.Error("GetLatestData after clear should return nil")
	}

	// 测试关闭存储
	err = memStorage.Close()
	if err != nil {
		t.Errorf("Close failed: %v", err)
	}
}

// TestSQLiteStorage 测试SQLite存储
func TestSQLiteStorage(t *testing.T) {
	// 创建SQLite存储（使用内存数据库）
	sqliteStorage, err := storage.NewSQLiteStorage(":memory:", 100)
	if err != nil {
		t.Errorf("NewSQLiteStorage failed: %v", err)
	}
	defer sqliteStorage.Close()

	// 创建测试数据
	testData := &sensor.SensorData{
		Temperature:  25.5,
		Humidity:     60.0,
		TemperatureRaw: 255,
		HumidityRaw:    600,
		Timestamp:     time.Now(),
		Status:        "ok",
	}

	// 测试存储数据
	sqliteStorage.StoreData("sensor1", "room1", "", testData)

	// 测试获取最新数据
	latestData, err := sqliteStorage.GetLatestData("sensor1")
	if err != nil {
		t.Errorf("GetLatestData failed: %v", err)
	}

	if latestData == nil {
		t.Error("GetLatestData returned nil")
	}

	// 测试获取所有传感器
	sensors := sqliteStorage.GetAllSensors()
	if len(sensors) != 1 {
		t.Errorf("GetAllSensors returned %d sensors, expected 1", len(sensors))
	}

	if sensors[0] != "sensor1" {
		t.Errorf("GetAllSensors returned incorrect sensor name: expected 'sensor1', got '%s'", sensors[0])
	}

	// 测试根据时间范围获取数据
	startTime := time.Now().Add(-1 * time.Hour)
	endTime := time.Now().Add(1 * time.Hour)
	dataByTimeRange, err := sqliteStorage.GetDataByTimeRange("sensor1", startTime, endTime)
	if err != nil {
		t.Errorf("GetDataByTimeRange failed: %v", err)
	}

	if len(dataByTimeRange) != 1 {
		t.Errorf("GetDataByTimeRange returned %d data points, expected 1", len(dataByTimeRange))
	}

	// 测试清除数据
	err = sqliteStorage.ClearData("sensor1")
	if err != nil {
		t.Errorf("ClearData failed: %v", err)
	}

	// 验证数据已清除
	latestDataAfterClear, err := sqliteStorage.GetLatestData("sensor1")
	if err != nil {
		t.Errorf("GetLatestData after clear failed: %v", err)
	}

	if latestDataAfterClear != nil {
		t.Error("GetLatestData after clear should return nil")
	}

	// 测试关闭存储
	err = sqliteStorage.Close()
	if err != nil {
		t.Errorf("Close failed: %v", err)
	}
}
