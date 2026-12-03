package storage

import (
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// measurementName 中心 InfluxDB 中的表名（measurement）。
const measurementName = "env_sample"

// InfluxWriterConfig 中心 InfluxDB 3.x 写入参数。
type InfluxWriterConfig struct {
	URL      string
	Database string
	Token    string
	// Timeout 单次写入超时。
	Timeout time.Duration
}

// InfluxWriter 通过 InfluxDB 3.x 的 /api/v3/write_lp 端点批量写入 line protocol。
type InfluxWriter struct {
	baseURL  string
	database string
	token    string
	client   *http.Client
}

// NewInfluxWriter 创建 InfluxDB 写入器。
func NewInfluxWriter(cfg InfluxWriterConfig) *InfluxWriter {
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	database := cfg.Database
	if database == "" {
		database = "fsu"
	}
	return &InfluxWriter{
		baseURL:  strings.TrimRight(cfg.URL, "/"),
		database: database,
		token:    cfg.Token,
		client:   &http.Client{Timeout: timeout},
	}
}

// Enabled 是否配置了中心地址。
func (w *InfluxWriter) Enabled() bool {
	return w != nil && w.baseURL != ""
}

// Write 批量写入 line protocol。任一批次整体成功才返回 nil。
func (w *InfluxWriter) Write(ctx context.Context, lines []string) error {
	if len(lines) == 0 {
		return nil
	}
	if !w.Enabled() {
		return fmt.Errorf("未配置 influx.url")
	}

	endpoint := fmt.Sprintf("%s/api/v3/write_lp?db=%s&precision=millisecond",
		w.baseURL, url.QueryEscape(w.database))

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint,
		strings.NewReader(strings.Join(lines, "\n")))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "text/plain; charset=utf-8")
	if w.token != "" {
		req.Header.Set("Authorization", "Bearer "+w.token)
	}

	resp, err := w.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	// 3.x 的 write_lp 默认允许部分行失败，失败信息会放在 200 响应体里。
	if len(strings.TrimSpace(string(body))) > 0 {
		log.Printf("InfluxDB 返回写入告警（该批非法行已跳过）: %s", strings.TrimSpace(string(body)))
	}
	return nil
}

// buildLine 把一条队列记录编码为 line protocol。
func buildLine(r *OutboxRecord) string {
	var b strings.Builder

	b.WriteString(measurementName)
	writeTag(&b, "sensor_id", r.SensorID)
	writeTag(&b, "location", r.Location)
	writeTag(&b, "source", r.Source)

	b.WriteByte(' ')
	b.WriteString("temperature=")
	b.WriteString(strconv.FormatFloat(r.Temperature, 'g', -1, 64))
	b.WriteString(",humidity=")
	b.WriteString(strconv.FormatFloat(r.Humidity, 'g', -1, 64))

	// 0 表示驱动未提供原始值，不写入以免产生误导性数据。
	if r.TemperatureRaw != 0 {
		b.WriteString(",temperature_raw=")
		b.WriteString(strconv.FormatInt(int64(r.TemperatureRaw), 10))
		b.WriteByte('i')
	}
	if r.HumidityRaw != 0 {
		b.WriteString(",humidity_raw=")
		b.WriteString(strconv.FormatInt(int64(r.HumidityRaw), 10))
		b.WriteByte('i')
	}

	b.WriteString(",status=")
	writeStringField(&b, r.Status)
	b.WriteByte(' ')
	b.WriteString(strconv.FormatInt(r.TSMillis, 10))

	return b.String()
}

// writeTag 写入一个 tag；tag 的 key/value 需转义逗号、空格、等号。
// 空 tag 值在 line protocol 中不合法，直接省略。
func writeTag(b *strings.Builder, key, value string) {
	if value == "" {
		return
	}
	b.WriteByte(',')
	b.WriteString(key)
	b.WriteByte('=')
	b.WriteString(escapeTagValue(value))
}

func escapeTagValue(s string) string {
	if !strings.ContainsAny(s, `\, =`) {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case ',':
			b.WriteString(`\,`)
		case ' ':
			b.WriteString(`\ `)
		case '=':
			b.WriteString(`\=`)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// writeStringField 写入带引号的字符串 field。
func writeStringField(b *strings.Builder, value string) {
	if value == "" {
		value = "ok"
	}
	b.WriteByte('"')
	b.WriteString(strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(value))
	b.WriteByte('"')
}
