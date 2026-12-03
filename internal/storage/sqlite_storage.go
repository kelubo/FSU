package storage

import (
	"database/sql"
	"fmt"
	"time"

	"fsu/internal/collector/sensor"

	_ "modernc.org/sqlite"
)

// SQLiteStorage SQLite存储实现
type SQLiteStorage struct {
	db         *sql.DB
	maxSamples int
}

// NewSQLiteStorage 创建新的SQLite存储
func NewSQLiteStorage(dbPath string, maxSamples int) (*SQLiteStorage, error) {
	if maxSamples <= 0 {
		maxSamples = 10000 // 默认值
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, err
	}

	// 测试连接
	if err := db.Ping(); err != nil {
		return nil, err
	}

	// 创建表
	if err := createTables(db); err != nil {
		return nil, err
	}

	return &SQLiteStorage{
		db:         db,
		maxSamples: maxSamples,
	}, nil
}

// createTables 创建数据表
func createTables(db *sql.DB) error {
	// 创建传感器数据表
	schema := `
	CREATE TABLE IF NOT EXISTS sensor_data (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		sensor_name TEXT NOT NULL,
		location TEXT,
		temperature REAL,
		humidity REAL,
		temperature_raw INTEGER,
		humidity_raw INTEGER,
		status TEXT,
		error TEXT,
		timestamp DATETIME NOT NULL,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);

	CREATE INDEX IF NOT EXISTS idx_sensor_name ON sensor_data(sensor_name);
	CREATE INDEX IF NOT EXISTS idx_timestamp ON sensor_data(timestamp);
	CREATE INDEX IF NOT EXISTS idx_sensor_timestamp ON sensor_data(sensor_name, timestamp);
	`

	_, err := db.Exec(schema)
	return err
}

// StoreData 存储传感器数据
func (s *SQLiteStorage) StoreData(sensorName, location, source string, data *sensor.SensorData) {
	// 插入数据
	query := `
	INSERT INTO sensor_data (
		sensor_name, location, temperature, humidity, 
		temperature_raw, humidity_raw, status, error, timestamp
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`

	_, err := s.db.Exec(
		query,
		sensorName,
		location,
		data.Temperature,
		data.Humidity,
		data.TemperatureRaw,
		data.HumidityRaw,
		data.Status,
		data.Error,
		data.Timestamp,
	)

	if err != nil {
		fmt.Printf("Error storing data: %v\n", err)
		return
	}

	// 清理旧数据
	s.cleanupOldData(sensorName)
}

// cleanupOldData 清理旧数据
func (s *SQLiteStorage) cleanupOldData(sensorName string) {
	// 保留最近的maxSamples条数据
	query := `
	DELETE FROM sensor_data 
	WHERE id IN (
		SELECT id FROM sensor_data 
		WHERE sensor_name = ? 
		ORDER BY timestamp DESC 
		LIMIT -1 OFFSET ?
	)
	`

	_, err := s.db.Exec(query, sensorName, s.maxSamples)
	if err != nil {
		fmt.Printf("Error cleaning up old data: %v\n", err)
	}
}

// GetLatestData 获取最新数据
func (s *SQLiteStorage) GetLatestData(sensorName string) (*sensor.SensorData, error) {
	query := `
	SELECT temperature, humidity, temperature_raw, humidity_raw, 
	       status, error, timestamp 
	FROM sensor_data 
	WHERE sensor_name = ? 
	ORDER BY timestamp DESC 
	LIMIT 1
	`

	row := s.db.QueryRow(query, sensorName)

	var data sensor.SensorData
	var temperature, humidity sql.NullFloat64
	var temperatureRaw, humidityRaw sql.NullInt64
	var status, errorStr sql.NullString
	var timestamp time.Time

	err := row.Scan(
		&temperature,
		&humidity,
		&temperatureRaw,
		&humidityRaw,
		&status,
		&errorStr,
		&timestamp,
	)

	if err == sql.ErrNoRows {
		return nil, nil
	}

	if err != nil {
		return nil, err
	}

	// 处理空值
	if temperature.Valid {
		data.Temperature = temperature.Float64
	}

	if humidity.Valid {
		data.Humidity = humidity.Float64
	}

	if temperatureRaw.Valid {
		data.TemperatureRaw = uint16(temperatureRaw.Int64)
	}

	if humidityRaw.Valid {
		data.HumidityRaw = uint16(humidityRaw.Int64)
	}

	if status.Valid {
		data.Status = status.String
	}

	if errorStr.Valid {
		data.Error = errorStr.String
	}

	data.Timestamp = timestamp

	return &data, nil
}

// GetDataByTimeRange 根据时间范围获取数据
func (s *SQLiteStorage) GetDataByTimeRange(sensorName string, startTime, endTime time.Time) ([]*sensor.SensorData, error) {
	query := `
	SELECT temperature, humidity, temperature_raw, humidity_raw, 
	       status, error, timestamp 
	FROM sensor_data 
	WHERE sensor_name = ? 
	  AND timestamp BETWEEN ? AND ? 
	ORDER BY timestamp ASC
	`

	rows, err := s.db.Query(query, sensorName, startTime, endTime)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var result []*sensor.SensorData

	for rows.Next() {
		var data sensor.SensorData
		var temperature, humidity sql.NullFloat64
		var temperatureRaw, humidityRaw sql.NullInt64
		var status, errorStr sql.NullString
		var timestamp time.Time

		err := rows.Scan(
			&temperature,
			&humidity,
			&temperatureRaw,
			&humidityRaw,
			&status,
			&errorStr,
			&timestamp,
		)

		if err != nil {
			return nil, err
		}

		// 处理空值
		if temperature.Valid {
			data.Temperature = temperature.Float64
		}

		if humidity.Valid {
			data.Humidity = humidity.Float64
		}

		if temperatureRaw.Valid {
			data.TemperatureRaw = uint16(temperatureRaw.Int64)
		}

		if humidityRaw.Valid {
			data.HumidityRaw = uint16(humidityRaw.Int64)
		}

		if status.Valid {
			data.Status = status.String
		}

		if errorStr.Valid {
			data.Error = errorStr.String
		}

		data.Timestamp = timestamp
		result = append(result, &data)
	}

	if err = rows.Err(); err != nil {
		return nil, err
	}

	return result, nil
}

// GetAllSensors 获取所有传感器名称
func (s *SQLiteStorage) GetAllSensors() []string {
	query := `SELECT DISTINCT sensor_name FROM sensor_data ORDER BY sensor_name`

	rows, err := s.db.Query(query)
	if err != nil {
		return []string{}
	}
	defer rows.Close()

	var sensors []string
	for rows.Next() {
		var sensorName string
		if err := rows.Scan(&sensorName); err != nil {
			continue
		}
		sensors = append(sensors, sensorName)
	}

	return sensors
}

// ClearData 清除数据
func (s *SQLiteStorage) ClearData(sensorName string) error {
	query := `DELETE FROM sensor_data WHERE sensor_name = ?`
	_, err := s.db.Exec(query, sensorName)
	return err
}

// Close 关闭存储
func (s *SQLiteStorage) Close() error {
	if s.db != nil {
		return s.db.Close()
	}
	return nil
}
