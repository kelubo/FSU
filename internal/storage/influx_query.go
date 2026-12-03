package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// InfluxQueryConfig 中心 InfluxDB 3.x 查询配置。
type InfluxQueryConfig struct {
	URL      string
	Database string
	Token    string
	Timeout  time.Duration
}

// InfluxQuerier 通过 InfluxDB 3.x 的 /api/v3/query_sql 接口查询历史数据。
// InfluxDB 3.x 只支持 SQL / InfluxQL，不支持 Flux。
type InfluxQuerier struct {
	baseURL  string
	database string
	token    string
	client   *http.Client
}

func NewInfluxQuerier(cfg InfluxQueryConfig) *InfluxQuerier {
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	return &InfluxQuerier{
		baseURL:  strings.TrimRight(cfg.URL, "/"),
		database: cfg.Database,
		token:    cfg.Token,
		client:   &http.Client{Timeout: timeout},
	}
}

// Enabled 未配置 URL 或 database 时不可查询。
func (q *InfluxQuerier) Enabled() bool {
	return q != nil && q.baseURL != "" && q.database != ""
}

// HistoryPoint 一条按时间聚合后的历史数据。
type HistoryPoint struct {
	Time        string   `json:"time"`
	Temperature *float64 `json:"temperature"`
	Humidity    *float64 `json:"humidity"`
}

// QueryHistory 查询指定传感器在 [start, end) 内按 step 聚合的温度/湿度均值。
func (q *InfluxQuerier) QueryHistory(ctx context.Context, sensorID string, start, end time.Time, step time.Duration) ([]HistoryPoint, error) {
	if !q.Enabled() {
		return nil, fmt.Errorf("未配置 InfluxDB 查询地址")
	}
	seconds := int64(step / time.Second)
	if seconds < 1 {
		seconds = 1
	}

	// sensor_id 来自用户输入，单引号转义后再拼入 SQL。
	safeID := strings.ReplaceAll(sensorID, "'", "''")
	query := fmt.Sprintf(
		"SELECT date_bin(INTERVAL '%d seconds', time) AS time, "+
			"avg(temperature) AS temperature, avg(humidity) AS humidity "+
			"FROM %s WHERE sensor_id = '%s' AND time >= '%s' AND time < '%s' "+
			"GROUP BY 1 ORDER BY 1",
		seconds, measurementName, safeID,
		start.UTC().Format(time.RFC3339Nano),
		end.UTC().Format(time.RFC3339Nano),
	)

	endpoint := fmt.Sprintf("%s/api/v3/query_sql?db=%s&format=json&q=%s",
		q.baseURL, url.QueryEscape(q.database), url.QueryEscape(query))

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	if q.token != "" {
		req.Header.Set("Authorization", "Bearer "+q.token)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := q.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("查询 InfluxDB 失败: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("InfluxDB 查询返回 %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var rows []struct {
		Time        string   `json:"time"`
		Temperature *float64 `json:"temperature"`
		Humidity    *float64 `json:"humidity"`
	}
	if err := json.Unmarshal(body, &rows); err != nil {
		return nil, fmt.Errorf("解析 InfluxDB 查询结果失败: %w", err)
	}

	points := make([]HistoryPoint, 0, len(rows))
	for _, row := range rows {
		points = append(points, HistoryPoint{
			Time:        row.Time,
			Temperature: row.Temperature,
			Humidity:    row.Humidity,
		})
	}
	return points, nil
}

// StepString 将聚合步长格式化为便于阅读的形式。
func StepString(step time.Duration) string {
	return strconv.FormatInt(int64(step/time.Second), 10) + "s"
}
