package storage

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"fsu/internal/collector/sensor"
)

// ErrHistoryNotLocal 边缘端不保留历史数据，只能查询最新值。
var ErrHistoryNotLocal = errors.New("边缘端仅保留未发送队列，历史数据请查询中心 InfluxDB")

// OutboxRecord 一条待转发到中心的采样记录。
type OutboxRecord struct {
	SensorID       string
	Location       string
	Source         string
	Temperature    float64
	Humidity       float64
	TemperatureRaw uint16
	HumidityRaw    uint16
	Status         string
	TSMillis       int64
}

// EdgeOutboxConfig 边缘未发送队列参数。
type EdgeOutboxConfig struct {
	Path          string
	FlushInterval time.Duration
	BatchSize     int
	MaxBytes      int64
	MaxAge        time.Duration
}

// EdgeOutbox 用 SQLite 保存尚未发往中心的数据，并在后台批量转发到 InfluxDB 3.x。
// 本地只保留最新值缓存，不承担历史查询。
type EdgeOutbox struct {
	db     *sql.DB
	insert *sql.Stmt
	writer *InfluxWriter
	cfg    EdgeOutboxConfig

	latestMu sync.RWMutex
	latest   map[string]*sensor.SensorData

	nextAttempt time.Time
	backoff     time.Duration

	stopCh  chan struct{}
	doneCh  chan struct{}
	closeMu sync.Mutex
	closed  bool
}

// NewEdgeOutbox 打开队列数据库并启动后台转发。
func NewEdgeOutbox(cfg EdgeOutboxConfig, influx InfluxWriterConfig) (*EdgeOutbox, error) {
	if cfg.Path == "" {
		cfg.Path = "./data/outbox.db"
	}
	if cfg.FlushInterval <= 0 {
		cfg.FlushInterval = time.Second
	}
	if cfg.BatchSize <= 0 {
		cfg.BatchSize = 5000
	}
	if cfg.MaxAge <= 0 {
		cfg.MaxAge = 7 * 24 * time.Hour
	}
	if cfg.MaxBytes <= 0 {
		cfg.MaxBytes = 2 << 30 // 2 GB
	}

	if err := os.MkdirAll(filepath.Dir(cfg.Path), 0o755); err != nil {
		return nil, err
	}

	db, err := sql.Open("sqlite", cfg.Path)
	if err != nil {
		return nil, err
	}
	// SQLite 同一时刻只允许一个写连接，避免 outbox 内的锁竞争。
	db.SetMaxOpenConns(1)

	for _, pragma := range []string{
		"PRAGMA journal_mode=WAL",
		"PRAGMA synchronous=NORMAL",
		"PRAGMA busy_timeout=5000",
	} {
		if _, err := db.Exec(pragma); err != nil {
			db.Close()
			return nil, err
		}
	}

	if err := createOutboxTable(db); err != nil {
		db.Close()
		return nil, err
	}

	stmt, err := db.Prepare(`
		INSERT INTO outbox (
			sensor_id, location, source, temperature, humidity,
			temperature_raw, humidity_raw, status, ts_ms, enqueued_ms
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`)
	if err != nil {
		db.Close()
		return nil, err
	}

	o := &EdgeOutbox{
		db:     db,
		insert: stmt,
		writer: NewInfluxWriter(influx),
		cfg:    cfg,
		latest: make(map[string]*sensor.SensorData),
		stopCh: make(chan struct{}),
		doneCh: make(chan struct{}),
	}

	if o.writer.Enabled() {
		go o.forwardLoop()
	} else {
		log.Println("未配置 influx.url，采样只写入本地队列，不会转发到中心")
		close(o.doneCh)
	}

	return o, nil
}

func createOutboxTable(db *sql.DB) error {
	statements := []string{
		`CREATE TABLE IF NOT EXISTS outbox (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			sensor_id TEXT NOT NULL,
			location TEXT NOT NULL DEFAULT '',
			source TEXT NOT NULL DEFAULT '',
			temperature REAL,
			humidity REAL,
			temperature_raw INTEGER,
			humidity_raw INTEGER,
			status TEXT,
			ts_ms INTEGER NOT NULL,
			enqueued_ms INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE INDEX IF NOT EXISTS idx_outbox_ts ON outbox(ts_ms)`,
	}
	for _, stmt := range statements {
		if _, err := db.Exec(stmt); err != nil {
			return err
		}
	}
	// 兼容旧版本数据库：补录功能引入 enqueued_ms，缺失时补加。
	if _, err := db.Exec(
		`ALTER TABLE outbox ADD COLUMN enqueued_ms INTEGER NOT NULL DEFAULT 0`); err != nil &&
		!strings.Contains(err.Error(), "duplicate column name") {
		return err
	}
	return nil
}

// StoreData 采样入队并更新最新值缓存。
func (o *EdgeOutbox) StoreData(sensorID, location, source string, data *sensor.SensorData) {
	if data == nil {
		return
	}
	ts := data.Timestamp
	if ts.IsZero() {
		ts = time.Now()
	}

	if _, err := o.insert.Exec(
		sensorID, location, source,
		data.Temperature, data.Humidity,
		data.TemperatureRaw, data.HumidityRaw,
		data.Status, ts.UnixMilli(), time.Now().UnixMilli(),
	); err != nil {
		log.Printf("写入本地队列失败: %v", err)
		return
	}

	snapshot := *data
	snapshot.Timestamp = ts
	o.latestMu.Lock()
	// 补录历史数据时不能覆盖已有的较新最新值。
	if prev, ok := o.latest[sensorID]; !ok || !ts.Before(prev.Timestamp) {
		o.latest[sensorID] = &snapshot
	}
	o.latestMu.Unlock()
}

// GetLatestData 返回内存中的最新值。
func (o *EdgeOutbox) GetLatestData(sensorID string) (*sensor.SensorData, error) {
	o.latestMu.RLock()
	data, ok := o.latest[sensorID]
	o.latestMu.RUnlock()
	if !ok {
		return nil, nil
	}
	snapshot := *data
	return &snapshot, nil
}

// GetDataByTimeRange 边缘端不提供历史查询。
func (o *EdgeOutbox) GetDataByTimeRange(string, time.Time, time.Time) ([]*sensor.SensorData, error) {
	return nil, ErrHistoryNotLocal
}

// GetAllSensors 返回已入队过的传感器 ID。
func (o *EdgeOutbox) GetAllSensors() []string {
	o.latestMu.RLock()
	sensors := make([]string, 0, len(o.latest))
	for id := range o.latest {
		sensors = append(sensors, id)
	}
	o.latestMu.RUnlock()
	sort.Strings(sensors)
	return sensors
}

// ClearData 清除某传感器尚未转发的数据和最新值缓存。
func (o *EdgeOutbox) ClearData(sensorID string) error {
	if _, err := o.db.Exec(`DELETE FROM outbox WHERE sensor_id = ?`, sensorID); err != nil {
		return err
	}
	o.latestMu.Lock()
	delete(o.latest, sensorID)
	o.latestMu.Unlock()
	return nil
}

// Close 停止转发并关闭数据库。
func (o *EdgeOutbox) Close() error {
	o.closeMu.Lock()
	if o.closed {
		o.closeMu.Unlock()
		return nil
	}
	o.closed = true
	close(o.stopCh)
	o.closeMu.Unlock()

	<-o.doneCh
	if o.insert != nil {
		o.insert.Close()
	}
	return o.db.Close()
}

// forwardLoop 周期性把队列中的最早一批数据发往中心。
func (o *EdgeOutbox) forwardLoop() {
	defer close(o.doneCh)

	ticker := time.NewTicker(o.cfg.FlushInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			if time.Now().Before(o.nextAttempt) {
				continue
			}
			o.flush()
		case <-o.stopCh:
			if time.Now().After(o.nextAttempt) {
				o.flush()
			}
			return
		}
	}
}

func (o *EdgeOutbox) flush() {
	records, maxID, err := o.loadBatch()
	if err != nil {
		log.Printf("读取本地队列失败: %v", err)
		return
	}
	if len(records) == 0 {
		o.enforceLimits()
		return
	}

	lines := make([]string, len(records))
	for i := range records {
		lines[i] = buildLine(&records[i])
	}

	if err := o.writer.Write(context.Background(), lines); err != nil {
		o.backoff = nextBackoff(o.backoff)
		o.nextAttempt = time.Now().Add(o.backoff)
		log.Printf("转发到 InfluxDB 失败，%s 后重试（本批 %d 条仍未发送）: %v",
			o.backoff, len(records), err)
		return
	}

	o.backoff = 0
	o.nextAttempt = time.Time{}
	if _, err := o.db.Exec(`DELETE FROM outbox WHERE id <= ?`, maxID); err != nil {
		log.Printf("清理已发送数据失败: %v", err)
	}
	o.enforceLimits()
}

func (o *EdgeOutbox) loadBatch() ([]OutboxRecord, int64, error) {
	rows, err := o.db.Query(`
		SELECT id, sensor_id, COALESCE(location, ''), COALESCE(source, ''),
		       COALESCE(temperature, 0), COALESCE(humidity, 0),
		       COALESCE(temperature_raw, 0), COALESCE(humidity_raw, 0),
		       COALESCE(status, ''), ts_ms
		FROM outbox
		ORDER BY id
		LIMIT ?`, o.cfg.BatchSize)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var (
		records []OutboxRecord
		maxID   int64
	)
	for rows.Next() {
		var (
			id  int64
			r   OutboxRecord
			tem float64
			hum float64
			tr  int64
			hr  int64
		)
		if err := rows.Scan(&id, &r.SensorID, &r.Location, &r.Source,
			&tem, &hum, &tr, &hr, &r.Status, &r.TSMillis); err != nil {
			return nil, 0, err
		}
		r.Temperature = tem
		r.Humidity = hum
		r.TemperatureRaw = uint16(tr)
		r.HumidityRaw = uint16(hr)
		records = append(records, r)
		maxID = id
	}

	return records, maxID, rows.Err()
}

// enforceLimits 在队列超过天数或体积上限时丢弃最旧的 10%。
// 天数按入队时间计算：补录的历史读数采样时间可能很旧，但不该被视为积压。
func (o *EdgeOutbox) enforceLimits() {
	var (
		count  int64
		oldest sql.NullInt64
	)
	if err := o.db.QueryRow(
		`SELECT COUNT(*), MIN(CASE WHEN enqueued_ms > 0 THEN enqueued_ms ELSE ts_ms END) FROM outbox`,
	).Scan(&count, &oldest); err != nil {
		return
	}
	if count == 0 {
		return
	}

	overflow := false
	if o.cfg.MaxAge > 0 && oldest.Valid &&
		time.Since(time.UnixMilli(oldest.Int64)) > o.cfg.MaxAge {
		overflow = true
	}
	if o.cfg.MaxBytes > 0 && o.diskSize() > o.cfg.MaxBytes {
		overflow = true
	}
	if !overflow {
		return
	}

	drop := count / 10
	if drop < 1 {
		drop = 1
	}
	res, err := o.db.Exec(
		`DELETE FROM outbox WHERE id IN (SELECT id FROM outbox ORDER BY id LIMIT ?)`, drop)
	if err != nil {
		log.Printf("丢弃最旧队列数据失败: %v", err)
		return
	}
	affected, _ := res.RowsAffected()
	log.Printf("队列达到容量上限，已丢弃最旧的 %d 条数据", affected)
}

func (o *EdgeOutbox) diskSize() int64 {
	return fileSize(o.cfg.Path) + fileSize(o.cfg.Path+"-wal")
}

func fileSize(path string) int64 {
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return info.Size()
}

func nextBackoff(current time.Duration) time.Duration {
	if current <= 0 {
		return time.Second
	}
	next := current * 2
	if next > time.Minute {
		return time.Minute
	}
	return next
}
