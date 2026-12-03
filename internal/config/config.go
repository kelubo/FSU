// Package config 定义 FSU 各进程（fsu-core 与各厂商驱动）共享的配置结构。
package config

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// Config 全局配置，对应 configs/sensors.yaml。
type Config struct {
	Serial    SerialConfig    `yaml:"serial"`
	Collector CollectorConfig `yaml:"collector"`
	Storage   StorageConfig   `yaml:"storage"`
	Influx    InfluxConfig    `yaml:"influx"`
	API       APIConfig       `yaml:"api"`
	Sensors   []SensorConfig  `yaml:"sensors"`
	RSNet     RSNetConfig     `yaml:"rsnet"`
	// ManualSensors 无联网功能的温湿度计，数据由人工录入，没有采集周期。
	ManualSensors []ManualSensorConfig `yaml:"manual_sensors"`
	Plugins       PluginsConfig        `yaml:"plugins"`
	Auth          AuthConfig           `yaml:"auth"`
}

// AuthConfig 登录验证配置。
type AuthConfig struct {
	Enabled bool `yaml:"enabled"`
	// SessionTTLHours 会话有效期（小时），省略或非正数时默认 12 小时。
	SessionTTLHours int        `yaml:"session_ttl_hours"`
	Users           []AuthUser `yaml:"users"`
}

// AuthUser 登录账号。密码只保存哈希，不保存明文。
type AuthUser struct {
	Username     string `yaml:"username" json:"username"`
	PasswordHash string `yaml:"password_hash" json:"-"`
}

// APIConfig 后端 HTTP API 参数。前端由 Nginx 托管，/api 反向代理到该服务。
type APIConfig struct {
	Enabled bool   `yaml:"enabled"`
	Listen  string `yaml:"listen"`
}

// SerialConfig RS485 串口参数。
type SerialConfig struct {
	Port     string `yaml:"port"`
	BaudRate int    `yaml:"baud_rate"`
	Parity   string `yaml:"parity"`
	DataBits int    `yaml:"data_bits"`
	StopBits int    `yaml:"stop_bits"`
}

// CollectorConfig RS485 Modbus 轮询采集参数。
type CollectorConfig struct {
	Enabled    bool `yaml:"enabled"`
	Interval   int  `yaml:"interval"`
	Timeout    int  `yaml:"timeout"`
	RetryCount int  `yaml:"retry_count"`
}

// StorageConfig 存储后端参数。
type StorageConfig struct {
	Type       string       `yaml:"type"`
	Path       string       `yaml:"path"`
	MaxSamples int          `yaml:"max_samples"`
	Outbox     OutboxConfig `yaml:"outbox"`
}

// OutboxConfig 边缘未发送队列参数。
type OutboxConfig struct {
	// FlushInterval 转发间隔（秒）。
	FlushInterval int `yaml:"flush_interval"`
	// BatchSize 单次转发最大行数。
	BatchSize int `yaml:"batch_size"`
	// MaxBytes 队列文件大小上限（字节），0 或省略时默认 2 GB。
	MaxBytes int64 `yaml:"max_bytes"`
	// MaxAgeDays 队列数据最长保留天数，超期从最旧开始丢弃。
	MaxAgeDays int `yaml:"max_age_days"`
}

// InfluxConfig 中心 InfluxDB 3.x 写入参数。
type InfluxConfig struct {
	URL      string `yaml:"url"`
	Database string `yaml:"database"`
	Token    string `yaml:"token"`
	// Timeout 单次写入超时（秒）。
	Timeout int `yaml:"timeout"`
}

// SensorConfig 单个 Modbus 温湿度传感器的寄存器映射与补偿。
type SensorConfig struct {
	Address  byte   `yaml:"address" json:"address"`
	Name     string `yaml:"name" json:"name"`
	Location string `yaml:"location" json:"location"`
	// Interval 该传感器的采集间隔（秒），0 表示沿用 collector.interval。
	Interval     int                `yaml:"interval" json:"interval"`
	RegisterMap  RegisterMapConfig  `yaml:"register_map" json:"register_map"`
	Compensation CompensationConfig `yaml:"compensation" json:"compensation"`
}

// RegisterMapConfig Modbus 寄存器地址映射。
type RegisterMapConfig struct {
	Temperature             uint16 `yaml:"temperature" json:"temperature"`
	Humidity                uint16 `yaml:"humidity" json:"humidity"`
	TemperatureCompensation uint16 `yaml:"temperature_compensation" json:"temperature_compensation"`
	HumidityCompensation    uint16 `yaml:"humidity_compensation" json:"humidity_compensation"`
}

// CompensationConfig 温湿度补偿值。
type CompensationConfig struct {
	Temperature float64 `yaml:"temperature" json:"temperature"`
	Humidity    float64 `yaml:"humidity" json:"humidity"`
}

// RSNetConfig 仁硕电子（建大仁科）WiFi 温湿度计接入配置。
// 设备作为 TCP 客户端主动连接本服务，默认端口 2404。
type RSNetConfig struct {
	Enabled bool                `yaml:"enabled"`
	Listen  string              `yaml:"listen"`
	Sensors []RSNetSensorConfig `yaml:"sensors"`
}

// RSNetSensorConfig 单个 rsnet 节点（device_id + node_id）的名称与位置。
type RSNetSensorConfig struct {
	DeviceID int    `yaml:"device_id" json:"device_id"`
	NodeID   int    `yaml:"node_id" json:"node_id"`
	Name     string `yaml:"name" json:"name"`
	Location string `yaml:"location" json:"location"`
}

// ManualSensorConfig 无联网功能的温湿度计，数据由人工录入。
// 这类传感器不参与自动采集，也没有采集周期。
type ManualSensorConfig struct {
	Name     string `yaml:"name" json:"name"`
	Location string `yaml:"location" json:"location"`
}

// PluginsConfig 进程级插件配置：fsu-core 据此拉起各驱动进程。
type PluginsConfig struct {
	// Socket fsu-core 与驱动进程通信的 Unix 域套接字路径。
	Socket  string         `yaml:"socket"`
	Drivers []DriverConfig `yaml:"drivers"`
}

// DriverConfig 单个驱动进程的启动方式。
type DriverConfig struct {
	Name    string   `yaml:"name"`
	Command string   `yaml:"command"`
	Args    []string `yaml:"args"`
	Enabled bool     `yaml:"enabled"`
}

// Load 从指定路径读取并解析 YAML 配置。
func Load(path string) (*Config, error) {
	file, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	var cfg Config
	if err := yaml.Unmarshal(file, &cfg); err != nil {
		return nil, err
	}

	return &cfg, nil
}

// SaveSensors 只替换配置文件中的 sensors、rsnet.sensors 与 manual_sensors 三段，
// 其余配置项与注释保持原样，并以原子方式写回。
func SaveSensors(path string, sensors []SensorConfig, rsnetSensors []RSNetSensorConfig, manualSensors []ManualSensorConfig) error {
	doc, err := loadDocument(path)
	if err != nil {
		return err
	}
	root := doc.Content[0]

	if err := setMappingValue(root, "sensors", sensors); err != nil {
		return err
	}

	rsnet := mappingValue(root, "rsnet")
	if rsnet == nil {
		rsnet = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		root.Content = append(root.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "rsnet"}, rsnet)
	}
	if rsnet.Kind != yaml.MappingNode {
		return fmt.Errorf("rsnet 配置不是映射")
	}
	if err := setMappingValue(rsnet, "sensors", rsnetSensors); err != nil {
		return err
	}

	if err := setMappingValue(root, "manual_sensors", manualSensors); err != nil {
		return err
	}

	return saveDocument(path, doc)
}

// SaveDriverSwitches 更新自动采集开关：collector.enabled、rsnet.enabled
// 以及 plugins.drivers 中 modbus / rsnet 驱动的 enabled，其余配置与注释保持不变。
func SaveDriverSwitches(path string, modbusEnabled, rsnetEnabled bool) error {
	doc, err := loadDocument(path)
	if err != nil {
		return err
	}
	root := doc.Content[0]

	collector := mappingValue(root, "collector")
	if collector == nil || collector.Kind != yaml.MappingNode {
		return fmt.Errorf("collector 配置不是映射")
	}
	if err := setMappingValue(collector, "enabled", modbusEnabled); err != nil {
		return err
	}

	rsnet := mappingValue(root, "rsnet")
	if rsnet == nil || rsnet.Kind != yaml.MappingNode {
		return fmt.Errorf("rsnet 配置不是映射")
	}
	if err := setMappingValue(rsnet, "enabled", rsnetEnabled); err != nil {
		return err
	}

	plugins := mappingValue(root, "plugins")
	if plugins == nil || plugins.Kind != yaml.MappingNode {
		return fmt.Errorf("plugins 配置不是映射")
	}
	drivers := mappingValue(plugins, "drivers")
	if drivers == nil || drivers.Kind != yaml.SequenceNode {
		return fmt.Errorf("plugins.drivers 配置不是列表")
	}

	updated := 0
	for _, item := range drivers.Content {
		if item.Kind != yaml.MappingNode {
			continue
		}
		name := mappingValue(item, "name")
		if name == nil {
			continue
		}
		var enabled bool
		switch name.Value {
		case "modbus":
			enabled = modbusEnabled
		case "rsnet":
			enabled = rsnetEnabled
		default:
			continue
		}
		if err := setMappingValue(item, "enabled", enabled); err != nil {
			return err
		}
		updated++
	}
	if updated == 0 {
		return fmt.Errorf("plugins.drivers 中未找到 modbus 或 rsnet 驱动")
	}

	return saveDocument(path, doc)
}

// SavePasswordHash 更新 auth.users 中指定账号的密码哈希，其余配置与注释保持不变。
func SavePasswordHash(path, username, hash string) error {
	doc, err := loadDocument(path)
	if err != nil {
		return err
	}
	root := doc.Content[0]

	authNode := mappingValue(root, "auth")
	if authNode == nil || authNode.Kind != yaml.MappingNode {
		return fmt.Errorf("auth 配置不是映射")
	}
	users := mappingValue(authNode, "users")
	if users == nil || users.Kind != yaml.SequenceNode {
		return fmt.Errorf("auth.users 配置不是列表")
	}

	for _, item := range users.Content {
		if item.Kind != yaml.MappingNode {
			continue
		}
		name := mappingValue(item, "username")
		if name == nil || name.Value != username {
			continue
		}
		if err := setMappingValue(item, "password_hash", hash); err != nil {
			return err
		}
		return saveDocument(path, doc)
	}
	return fmt.Errorf("auth.users 中未找到账号 %s", username)
}

// loadDocument 读取 YAML 文件并返回文档节点，保证根节点为映射。
func loadDocument(path string) (*yaml.Node, error) {
	if path == "" {
		return nil, fmt.Errorf("配置文件路径为空")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	if len(doc.Content) == 0 {
		doc.Kind = yaml.DocumentNode
		doc.Content = []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}
	}
	if doc.Content[0].Kind != yaml.MappingNode {
		return nil, fmt.Errorf("配置文件根节点不是映射")
	}
	return &doc, nil
}

// saveDocument 以 2 空格缩进原子写回 YAML 文档，保留原有注释。
func saveDocument(path string, doc *yaml.Node) error {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return err
	}
	if err := enc.Close(); err != nil {
		return err
	}
	return writeFileAtomic(path, buf.Bytes())
}

// setMappingValue 设置映射中某个键的值；键不存在时追加到末尾。
func setMappingValue(mapping *yaml.Node, key string, value any) error {
	node, err := encodeNode(value)
	if err != nil {
		return err
	}
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			old := mapping.Content[i+1]
			// 保留原值所在行的注释，避免写回后丢失说明。
			node.HeadComment = old.HeadComment
			node.LineComment = old.LineComment
			node.FootComment = old.FootComment
			mapping.Content[i+1] = node
			return nil
		}
	}
	mapping.Content = append(mapping.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, node)
	return nil
}

// mappingValue 返回映射中某个键对应的值节点，不存在时返回 nil。
func mappingValue(mapping *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			return mapping.Content[i+1]
		}
	}
	return nil
}

func encodeNode(value any) (*yaml.Node, error) {
	node := &yaml.Node{}
	if err := node.Encode(value); err != nil {
		return nil, err
	}
	return node, nil
}

// writeFileAtomic 先写同目录临时文件再重命名，避免写入中断导致配置损坏。
func writeFileAtomic(path string, data []byte) error {
	mode := os.FileMode(0o644)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}

	tmp, err := os.CreateTemp(filepath.Dir(path), ".fsu-config-*.yaml")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)

	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}
