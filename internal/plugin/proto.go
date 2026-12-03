// Package plugin 定义 fsu-core 与各厂商驱动进程之间的进程级插件协议。
//
// 传输：Unix 域套接字（fsu-core 监听，驱动进程主动连接）。
// 编码：JSON Lines（每行一条 JSON 消息），便于调试与跨语言实现。
// 方向：驱动 → core 单向上报；core 不向驱动下发指令。
package plugin

import "time"

// 消息类型。
const (
	TypeHello  = "hello"  // 驱动握手
	TypeSample = "sample" // 采样数据
	TypeStatus = "status" // 驱动状态
)

// 采样指标键。当前阶段仅温湿度，后续厂商可扩展新键。
const (
	MetricTemperature = "temperature"
	MetricHumidity    = "humidity"
)

// protocolVersion 协议版本，随握手上报。
const protocolVersion = "1.0"

// Message 是插件协议中的一条消息。
type Message struct {
	Type    string  `json:"type"`
	Source  string  `json:"source,omitempty"`
	Version string  `json:"version,omitempty"`
	Sample  *Sample `json:"sample,omitempty"`
	Status  *Status `json:"status,omitempty"`
}

// Sample 表示一个设备节点的一次采样。
type Sample struct {
	DeviceID  string             `json:"device_id"`
	NodeID    string             `json:"node_id,omitempty"`
	Name      string             `json:"name"`
	Location  string             `json:"location"`
	Metrics   map[string]float64 `json:"metrics"`
	Timestamp time.Time          `json:"timestamp"`
}

// Status 表示驱动运行状态的上报。
type Status struct {
	State   string `json:"state"`
	Message string `json:"message,omitempty"`
}
