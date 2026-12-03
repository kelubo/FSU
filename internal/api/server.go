package api

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"fsu/internal/auth"
	"fsu/internal/collector/sensor"
	"fsu/internal/config"
	"fsu/internal/storage"
)

// maxHistoryPoints 单次历史查询允许的最大聚合点数，避免一次拉取过多数据。
const maxHistoryPoints = 10000

// Server 对前端提供 HTTP API。前端静态文件由 Nginx 托管，/api 反向代理到本服务。
type Server struct {
	store   storage.Storage
	history *storage.InfluxQuerier
	auth    *auth.Manager
	http    *http.Server

	cfgPath string
	mu      sync.RWMutex
	cfg     *config.Config
	restart func(names ...string)
	toggle  func(name string, enabled bool)
}

// Start 按配置启动 API 服务。configPath 用于把传感器变更写回 YAML。
// API 未启用时返回 (nil, nil)。
func Start(cfg *config.Config, store storage.Storage, configPath string) (*Server, error) {
	if cfg == nil || !cfg.API.Enabled {
		return nil, nil
	}
	listen := cfg.API.Listen
	if listen == "" {
		listen = ":8080"
	}

	s := &Server{
		store:   store,
		auth:    auth.NewManager(cfg.Auth),
		cfg:     cfg,
		cfgPath: configPath,
		history: storage.NewInfluxQuerier(storage.InfluxQueryConfig{
			URL:      cfg.Influx.URL,
			Database: cfg.Influx.Database,
			Token:    cfg.Influx.Token,
			Timeout:  time.Duration(cfg.Influx.Timeout) * time.Second,
		}),
	}
	if s.auth.Enabled() && s.auth.UserCount() == 0 {
		return nil, fmt.Errorf("auth.enabled 为 true，但 auth.users 中没有有效账号")
	}
	if !s.auth.Enabled() {
		log.Printf("警告: 未启用登录验证，所有 API 均可匿名访问")
	}

	ln, err := net.Listen("tcp", listen)
	if err != nil {
		return nil, err
	}

	s.http = &http.Server{Handler: s.routes()}
	go func() {
		if err := s.http.Serve(ln); err != nil && err != http.ErrServerClosed {
			log.Printf("HTTP API 异常退出: %v", err)
		}
	}()
	log.Printf("HTTP API 已启动: %s", listen)
	return s, nil
}

// Stop 优雅关闭 API 服务。
func (s *Server) Stop() error {
	if s == nil || s.http == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return s.http.Shutdown(ctx)
}

// SetDriverRestarter 注册驱动重启回调，配置保存后用于让驱动重新读取 YAML。
func (s *Server) SetDriverRestarter(fn func(names ...string)) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.restart = fn
	s.mu.Unlock()
}

// SetDriverToggler 注册驱动启停回调，用于前端开关直接启用或停止驱动。
func (s *Server) SetDriverToggler(fn func(name string, enabled bool)) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.toggle = fn
	s.mu.Unlock()
}

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/health", s.handleHealth)
	mux.HandleFunc("/api/v1/auth/status", s.handleAuthStatus)
	mux.HandleFunc("/api/v1/auth/login", s.handleLogin)

	mux.Handle("/api/v1/auth/logout", s.requireAuth(http.HandlerFunc(s.handleLogout)))
	mux.Handle("/api/v1/auth/me", s.requireAuth(http.HandlerFunc(s.handleMe)))
	mux.Handle("/api/v1/auth/password", s.requireAuth(http.HandlerFunc(s.handleChangePassword)))

	mux.Handle("/api/v1/sensors", s.requireAuth(http.HandlerFunc(s.handleSensors)))
	mux.Handle("/api/v1/sensor-config", s.requireAuth(http.HandlerFunc(s.handleSensorConfig)))
	mux.Handle("/api/v1/system-config", s.requireAuth(http.HandlerFunc(s.handleSystemConfig)))
	mux.Handle("/api/v1/manual-reading", s.requireAuth(http.HandlerFunc(s.handleManualReading)))
	mux.Handle("/api/v1/latest", s.requireAuth(http.HandlerFunc(s.handleLatest)))
	mux.Handle("/api/v1/history", s.requireAuth(http.HandlerFunc(s.handleHistory)))
	return mux
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if !allowGet(w, r) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":          "ok",
		"time":            time.Now(),
		"history_enabled": s.history.Enabled(),
	})
}

// authContextKey 登录用户名在请求上下文中的键。
type authContextKey struct{}

// requireAuth 校验 Bearer 令牌。未启用登录验证时直接放行。
func (s *Server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.auth.Enabled() {
			next.ServeHTTP(w, r)
			return
		}
		username, _, ok := s.auth.Validate(bearerToken(r))
		if !ok {
			w.Header().Set("WWW-Authenticate", `Bearer realm="fsu"`)
			writeError(w, http.StatusUnauthorized, "未登录或登录已过期")
			return
		}
		ctx := context.WithValue(r.Context(), authContextKey{}, username)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// bearerToken 从 Authorization 头中提取 Bearer 令牌。
func bearerToken(r *http.Request) string {
	header := strings.TrimSpace(r.Header.Get("Authorization"))
	const prefix = "bearer "
	if len(header) <= len(prefix) || !strings.EqualFold(header[:len(prefix)], prefix) {
		return ""
	}
	return strings.TrimSpace(header[len(prefix):])
}

type authStatusResponse struct {
	Enabled       bool   `json:"enabled"`
	UserCount     int    `json:"user_count"`
	Authenticated bool   `json:"authenticated"`
	Username      string `json:"username,omitempty"`
}

// handleAuthStatus 返回是否启用登录验证，并附带当前令牌的校验结果。
func (s *Server) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	if !allowGet(w, r) {
		return
	}
	resp := authStatusResponse{
		Enabled:   s.auth.Enabled(),
		UserCount: s.auth.UserCount(),
	}
	if token := bearerToken(r); token != "" {
		if username, _, ok := s.auth.Validate(token); ok {
			resp.Authenticated = true
			resp.Username = username
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type loginResponse struct {
	Username  string    `json:"username"`
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
}

// handleLogin 校验用户名密码并签发会话令牌。
func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeError(w, http.StatusMethodNotAllowed, "仅支持 POST")
		return
	}
	if !s.auth.Enabled() {
		writeError(w, http.StatusBadRequest, "未启用登录验证，无需登录")
		return
	}

	var req loginRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求体格式错误: "+err.Error())
		return
	}
	username := strings.TrimSpace(req.Username)
	if username == "" || req.Password == "" {
		writeError(w, http.StatusBadRequest, "用户名和密码不能为空")
		return
	}
	if !s.auth.Verify(username, req.Password) {
		writeError(w, http.StatusUnauthorized, "用户名或密码错误")
		return
	}

	token, expiresAt, err := s.auth.StartSession(username)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "创建会话失败")
		return
	}
	writeJSON(w, http.StatusOK, loginResponse{Username: username, Token: token, ExpiresAt: expiresAt})
}

// handleLogout 注销当前令牌。
func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeError(w, http.StatusMethodNotAllowed, "仅支持 POST")
		return
	}
	s.auth.Logout(bearerToken(r))
	writeJSON(w, http.StatusOK, map[string]string{"status": "logged_out"})
}

// handleMe 返回当前登录用户信息。
func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	if !allowGet(w, r) {
		return
	}
	username, expiresAt, ok := s.auth.Validate(bearerToken(r))
	if !ok {
		w.Header().Set("WWW-Authenticate", `Bearer realm="fsu"`)
		writeError(w, http.StatusUnauthorized, "未登录或登录已过期")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"username":   username,
		"expires_at": expiresAt,
	})
}

type changePasswordRequest struct {
	OldPassword string `json:"old_password"`
	NewPassword string `json:"new_password"`
}

// handleChangePassword 修改当前账号密码，写回配置文件并重新签发令牌。
func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut && r.Method != http.MethodPost {
		w.Header().Set("Allow", "PUT, POST")
		writeError(w, http.StatusMethodNotAllowed, "仅支持 PUT、POST")
		return
	}
	if !s.auth.Enabled() {
		writeError(w, http.StatusBadRequest, "未启用登录验证")
		return
	}
	username, _ := r.Context().Value(authContextKey{}).(string)
	if username == "" {
		writeError(w, http.StatusUnauthorized, "未登录")
		return
	}

	var req changePasswordRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求体格式错误: "+err.Error())
		return
	}
	if req.OldPassword == "" || req.NewPassword == "" {
		writeError(w, http.StatusBadRequest, "原密码和新密码不能为空")
		return
	}
	if len([]rune(req.NewPassword)) < 8 {
		writeError(w, http.StatusBadRequest, "新密码至少 8 位")
		return
	}
	if len([]rune(req.NewPassword)) > 128 {
		writeError(w, http.StatusBadRequest, "新密码不能超过 128 位")
		return
	}
	if req.OldPassword == req.NewPassword {
		writeError(w, http.StatusBadRequest, "新密码不能与原密码相同")
		return
	}
	if !s.auth.Verify(username, req.OldPassword) {
		writeError(w, http.StatusForbidden, "原密码错误")
		return
	}

	hash, err := auth.HashPassword(req.NewPassword)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "生成密码哈希失败")
		return
	}

	s.mu.RLock()
	cfgPath := s.cfgPath
	s.mu.RUnlock()
	if cfgPath == "" {
		writeError(w, http.StatusInternalServerError, "未指定配置文件路径")
		return
	}
	if err := config.SavePasswordHash(cfgPath, username, hash); err != nil {
		writeError(w, http.StatusInternalServerError, "保存配置失败: "+err.Error())
		return
	}

	s.auth.UpdatePasswordHash(username, hash)
	// 修改密码后注销该账号的全部会话，并给当前请求签发新令牌。
	s.auth.InvalidateUser(username)
	token, expiresAt, err := s.auth.StartSession(username)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "创建会话失败")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"status":     "password_changed",
		"token":      token,
		"expires_at": expiresAt,
	})
}

type sensorView struct {
	Name        string     `json:"name"`
	Location    string     `json:"location"`
	Type        string     `json:"type"`
	Temperature float64    `json:"temperature"`
	Humidity    float64    `json:"humidity"`
	Status      string     `json:"status"`
	Time        *time.Time `json:"time,omitempty"`
	HasData     bool       `json:"has_data"`
}

// handleSensors 返回配置中的全部传感器，并合并运行时的最新值。
func (s *Server) handleSensors(w http.ResponseWriter, r *http.Request) {
	if !allowGet(w, r) {
		return
	}

	s.mu.RLock()
	views := make([]sensorView, 0)
	known := make(map[string]bool)
	if s.cfg != nil {
		for _, item := range s.cfg.Sensors {
			views = append(views, sensorView{Name: item.Name, Location: item.Location, Type: "modbus"})
			known[item.Name] = true
		}
		for _, item := range s.cfg.RSNet.Sensors {
			views = append(views, sensorView{Name: item.Name, Location: item.Location, Type: "rsnet"})
			known[item.Name] = true
		}
		for _, item := range s.cfg.ManualSensors {
			views = append(views, sensorView{Name: item.Name, Location: item.Location, Type: "manual"})
			known[item.Name] = true
		}
	}
	s.mu.RUnlock()

	// 补充配置中不存在、但历史上报过数据的传感器。
	for _, name := range s.store.GetAllSensors() {
		if known[name] {
			continue
		}
		views = append(views, sensorView{Name: name, Type: "unknown"})
	}

	for i := range views {
		if data, err := s.store.GetLatestData(views[i].Name); err == nil && data != nil {
			views[i].Temperature = data.Temperature
			views[i].Humidity = data.Humidity
			views[i].Status = data.Status
			ts := data.Timestamp
			views[i].Time = &ts
			views[i].HasData = true
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"sensors": views})
}

// sensorConfigResponse 传感器配置视图，按驱动类型分组。
type sensorConfigResponse struct {
	Modbus []config.SensorConfig       `json:"modbus"`
	RSNet  []config.RSNetSensorConfig  `json:"rsnet"`
	Manual []config.ManualSensorConfig `json:"manual"`
}

// sensorConfigRequest 写操作的请求体，sensor 为对应类型的传感器对象。
type sensorConfigRequest struct {
	Type   string          `json:"type"`
	Sensor json.RawMessage `json:"sensor"`
}

func (s *Server) handleSensorConfig(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.listSensorConfig(w)
	case http.MethodPost:
		s.createSensor(w, r)
	case http.MethodPut:
		s.updateSensor(w, r)
	case http.MethodDelete:
		s.deleteSensor(w, r)
	default:
		w.Header().Set("Allow", "GET, POST, PUT, DELETE")
		writeError(w, http.StatusMethodNotAllowed, "仅支持 GET、POST、PUT、DELETE")
	}
}

// systemConfigResponse 自动采集驱动开关状态。
type systemConfigResponse struct {
	ModbusEnabled bool `json:"modbus_enabled"`
	RSNetEnabled  bool `json:"rsnet_enabled"`
}

// systemConfigRequest 开关更新请求，字段为 nil 表示保持原值。
type systemConfigRequest struct {
	ModbusEnabled *bool `json:"modbus_enabled"`
	RSNetEnabled  *bool `json:"rsnet_enabled"`
}

// handleSystemConfig 读取或更新 Modbus 采集、rsnet 接入的开关。
// 修改会写回配置文件，并即时启动或停止对应驱动。
func (s *Server) handleSystemConfig(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.readSystemConfig(w)
	case http.MethodPut, http.MethodPost:
		s.updateSystemConfig(w, r)
	default:
		w.Header().Set("Allow", "GET, PUT, POST")
		writeError(w, http.StatusMethodNotAllowed, "仅支持 GET、PUT、POST")
	}
}

func (s *Server) readSystemConfig(w http.ResponseWriter) {
	s.mu.RLock()
	resp := systemConfigResponse{}
	if s.cfg != nil {
		resp.ModbusEnabled = s.cfg.Collector.Enabled
		resp.RSNetEnabled = s.cfg.RSNet.Enabled
	}
	s.mu.RUnlock()
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) updateSystemConfig(w http.ResponseWriter, r *http.Request) {
	var req systemConfigRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求体格式错误: "+err.Error())
		return
	}
	if req.ModbusEnabled == nil && req.RSNetEnabled == nil {
		writeError(w, http.StatusBadRequest, "至少提供一个开关字段")
		return
	}

	s.mu.Lock()
	if s.cfg == nil {
		s.mu.Unlock()
		writeError(w, http.StatusServiceUnavailable, "配置未加载")
		return
	}
	if s.cfgPath == "" {
		s.mu.Unlock()
		writeError(w, http.StatusInternalServerError, "未指定配置文件路径")
		return
	}

	modbus := s.cfg.Collector.Enabled
	rsnet := s.cfg.RSNet.Enabled
	if req.ModbusEnabled != nil {
		modbus = *req.ModbusEnabled
	}
	if req.RSNetEnabled != nil {
		rsnet = *req.RSNetEnabled
	}

	if modbus {
		if strings.TrimSpace(s.cfg.Serial.Port) == "" {
			s.mu.Unlock()
			writeError(w, http.StatusBadRequest, "启用 Modbus 采集前请先配置串口 serial.port")
			return
		}
		if !hasDriverCommand(s.cfg.Plugins.Drivers, "modbus") {
			s.mu.Unlock()
			writeError(w, http.StatusBadRequest, "plugins.drivers 中缺少可用的 modbus 驱动，无法启用")
			return
		}
	}
	if rsnet {
		if strings.TrimSpace(s.cfg.RSNet.Listen) == "" {
			s.mu.Unlock()
			writeError(w, http.StatusBadRequest, "启用 rsnet 前请先配置监听地址 rsnet.listen")
			return
		}
		if !hasDriverCommand(s.cfg.Plugins.Drivers, "rsnet") {
			s.mu.Unlock()
			writeError(w, http.StatusBadRequest, "plugins.drivers 中缺少可用的 rsnet 驱动，无法启用")
			return
		}
	}

	if err := config.SaveDriverSwitches(s.cfgPath, modbus, rsnet); err != nil {
		s.mu.Unlock()
		writeError(w, http.StatusInternalServerError, "保存配置失败: "+err.Error())
		return
	}

	s.cfg.Collector.Enabled = modbus
	s.cfg.RSNet.Enabled = rsnet
	for i := range s.cfg.Plugins.Drivers {
		switch s.cfg.Plugins.Drivers[i].Name {
		case "modbus":
			s.cfg.Plugins.Drivers[i].Enabled = modbus
		case "rsnet":
			s.cfg.Plugins.Drivers[i].Enabled = rsnet
		}
	}
	toggle := s.toggle
	s.mu.Unlock()

	if toggle != nil {
		toggle("modbus", modbus)
		toggle("rsnet", rsnet)
	}

	writeJSON(w, http.StatusOK, systemConfigResponse{ModbusEnabled: modbus, RSNetEnabled: rsnet})
}

// hasDriverCommand 判断 plugins.drivers 中是否存在指定名称且配置了启动命令的驱动。
func hasDriverCommand(drivers []config.DriverConfig, name string) bool {
	for _, driver := range drivers {
		if driver.Name == name && strings.TrimSpace(driver.Command) != "" {
			return true
		}
	}
	return false
}

func (s *Server) listSensorConfig(w http.ResponseWriter) {
	s.mu.RLock()
	resp := sensorConfigResponse{
		Modbus: []config.SensorConfig{},
		RSNet:  []config.RSNetSensorConfig{},
		Manual: []config.ManualSensorConfig{},
	}
	if s.cfg != nil {
		resp.Modbus = append(resp.Modbus, s.cfg.Sensors...)
		resp.RSNet = append(resp.RSNet, s.cfg.RSNet.Sensors...)
		resp.Manual = append(resp.Manual, s.cfg.ManualSensors...)
	}
	s.mu.RUnlock()
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) createSensor(w http.ResponseWriter, r *http.Request) {
	var req sensorConfigRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求体格式错误: "+err.Error())
		return
	}

	s.mu.Lock()
	if s.cfg == nil {
		s.mu.Unlock()
		writeError(w, http.StatusServiceUnavailable, "配置未加载")
		return
	}

	var restartName string
	switch req.Type {
	case "modbus":
		sensor, err := decodeModbus(req.Sensor)
		if err != nil {
			s.mu.Unlock()
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := validateModbus(s.cfg, sensor, ""); err != nil {
			s.mu.Unlock()
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		next := append(append([]config.SensorConfig{}, s.cfg.Sensors...), sensor)
		if err := s.persistLocked(next, s.cfg.RSNet.Sensors, s.cfg.ManualSensors); err != nil {
			s.mu.Unlock()
			writeError(w, http.StatusInternalServerError, "保存配置失败: "+err.Error())
			return
		}
		s.cfg.Sensors = next
		restartName = "modbus"
	case "rsnet":
		sensor, err := decodeRSNet(req.Sensor)
		if err != nil {
			s.mu.Unlock()
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := validateRSNet(s.cfg, sensor, ""); err != nil {
			s.mu.Unlock()
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		next := append(append([]config.RSNetSensorConfig{}, s.cfg.RSNet.Sensors...), sensor)
		if err := s.persistLocked(s.cfg.Sensors, next, s.cfg.ManualSensors); err != nil {
			s.mu.Unlock()
			writeError(w, http.StatusInternalServerError, "保存配置失败: "+err.Error())
			return
		}
		s.cfg.RSNet.Sensors = next
		restartName = "rsnet"
	case "manual":
		sensor, err := decodeManual(req.Sensor)
		if err != nil {
			s.mu.Unlock()
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := validateManual(s.cfg, sensor, ""); err != nil {
			s.mu.Unlock()
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		next := append(append([]config.ManualSensorConfig{}, s.cfg.ManualSensors...), sensor)
		if err := s.persistLocked(s.cfg.Sensors, s.cfg.RSNet.Sensors, next); err != nil {
			s.mu.Unlock()
			writeError(w, http.StatusInternalServerError, "保存配置失败: "+err.Error())
			return
		}
		s.cfg.ManualSensors = next
	default:
		s.mu.Unlock()
		writeError(w, http.StatusBadRequest, "type 必须是 modbus、rsnet 或 manual")
		return
	}
	restart := s.restart
	s.mu.Unlock()

	s.restartDriver(restart, restartName)
	writeJSON(w, http.StatusCreated, map[string]string{"status": "created"})
}

func (s *Server) updateSensor(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	kind := query.Get("type")
	original := strings.TrimSpace(query.Get("name"))
	if original == "" {
		writeError(w, http.StatusBadRequest, "缺少参数 name")
		return
	}

	var req sensorConfigRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求体格式错误: "+err.Error())
		return
	}
	if req.Type != "" && req.Type != kind {
		writeError(w, http.StatusBadRequest, "请求体 type 与查询参数不一致")
		return
	}

	s.mu.Lock()
	if s.cfg == nil {
		s.mu.Unlock()
		writeError(w, http.StatusServiceUnavailable, "配置未加载")
		return
	}

	var restartName string
	switch kind {
	case "modbus":
		sensor, err := decodeModbus(req.Sensor)
		if err != nil {
			s.mu.Unlock()
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		index := -1
		for i, item := range s.cfg.Sensors {
			if item.Name == original {
				index = i
				break
			}
		}
		if index < 0 {
			s.mu.Unlock()
			writeError(w, http.StatusNotFound, "未找到该 Modbus 传感器")
			return
		}
		if err := validateModbus(s.cfg, sensor, original); err != nil {
			s.mu.Unlock()
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		next := append([]config.SensorConfig{}, s.cfg.Sensors...)
		next[index] = sensor
		if err := s.persistLocked(next, s.cfg.RSNet.Sensors, s.cfg.ManualSensors); err != nil {
			s.mu.Unlock()
			writeError(w, http.StatusInternalServerError, "保存配置失败: "+err.Error())
			return
		}
		s.cfg.Sensors = next
		restartName = "modbus"
	case "rsnet":
		sensor, err := decodeRSNet(req.Sensor)
		if err != nil {
			s.mu.Unlock()
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		index := -1
		for i, item := range s.cfg.RSNet.Sensors {
			if item.Name == original {
				index = i
				break
			}
		}
		if index < 0 {
			s.mu.Unlock()
			writeError(w, http.StatusNotFound, "未找到该 rsnet 传感器")
			return
		}
		if err := validateRSNet(s.cfg, sensor, original); err != nil {
			s.mu.Unlock()
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		next := append([]config.RSNetSensorConfig{}, s.cfg.RSNet.Sensors...)
		next[index] = sensor
		if err := s.persistLocked(s.cfg.Sensors, next, s.cfg.ManualSensors); err != nil {
			s.mu.Unlock()
			writeError(w, http.StatusInternalServerError, "保存配置失败: "+err.Error())
			return
		}
		s.cfg.RSNet.Sensors = next
		restartName = "rsnet"
	case "manual":
		sensor, err := decodeManual(req.Sensor)
		if err != nil {
			s.mu.Unlock()
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		index := -1
		for i, item := range s.cfg.ManualSensors {
			if item.Name == original {
				index = i
				break
			}
		}
		if index < 0 {
			s.mu.Unlock()
			writeError(w, http.StatusNotFound, "未找到该人工录入传感器")
			return
		}
		if err := validateManual(s.cfg, sensor, original); err != nil {
			s.mu.Unlock()
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		next := append([]config.ManualSensorConfig{}, s.cfg.ManualSensors...)
		next[index] = sensor
		if err := s.persistLocked(s.cfg.Sensors, s.cfg.RSNet.Sensors, next); err != nil {
			s.mu.Unlock()
			writeError(w, http.StatusInternalServerError, "保存配置失败: "+err.Error())
			return
		}
		s.cfg.ManualSensors = next
	default:
		s.mu.Unlock()
		writeError(w, http.StatusBadRequest, "type 必须是 modbus、rsnet 或 manual")
		return
	}
	restart := s.restart
	s.mu.Unlock()

	s.restartDriver(restart, restartName)
	writeJSON(w, http.StatusOK, map[string]string{"status": "updated"})
}

func (s *Server) deleteSensor(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	kind := query.Get("type")
	original := strings.TrimSpace(query.Get("name"))
	if original == "" {
		writeError(w, http.StatusBadRequest, "缺少参数 name")
		return
	}

	s.mu.Lock()
	if s.cfg == nil {
		s.mu.Unlock()
		writeError(w, http.StatusServiceUnavailable, "配置未加载")
		return
	}

	var restartName string
	switch kind {
	case "modbus":
		next := make([]config.SensorConfig, 0, len(s.cfg.Sensors))
		for _, item := range s.cfg.Sensors {
			if item.Name != original {
				next = append(next, item)
			}
		}
		if len(next) == len(s.cfg.Sensors) {
			s.mu.Unlock()
			writeError(w, http.StatusNotFound, "未找到该 Modbus 传感器")
			return
		}
		if err := s.persistLocked(next, s.cfg.RSNet.Sensors, s.cfg.ManualSensors); err != nil {
			s.mu.Unlock()
			writeError(w, http.StatusInternalServerError, "保存配置失败: "+err.Error())
			return
		}
		s.cfg.Sensors = next
		restartName = "modbus"
	case "rsnet":
		next := make([]config.RSNetSensorConfig, 0, len(s.cfg.RSNet.Sensors))
		for _, item := range s.cfg.RSNet.Sensors {
			if item.Name != original {
				next = append(next, item)
			}
		}
		if len(next) == len(s.cfg.RSNet.Sensors) {
			s.mu.Unlock()
			writeError(w, http.StatusNotFound, "未找到该 rsnet 传感器")
			return
		}
		if err := s.persistLocked(s.cfg.Sensors, next, s.cfg.ManualSensors); err != nil {
			s.mu.Unlock()
			writeError(w, http.StatusInternalServerError, "保存配置失败: "+err.Error())
			return
		}
		s.cfg.RSNet.Sensors = next
		restartName = "rsnet"
	case "manual":
		next := make([]config.ManualSensorConfig, 0, len(s.cfg.ManualSensors))
		for _, item := range s.cfg.ManualSensors {
			if item.Name != original {
				next = append(next, item)
			}
		}
		if len(next) == len(s.cfg.ManualSensors) {
			s.mu.Unlock()
			writeError(w, http.StatusNotFound, "未找到该人工录入传感器")
			return
		}
		if err := s.persistLocked(s.cfg.Sensors, s.cfg.RSNet.Sensors, next); err != nil {
			s.mu.Unlock()
			writeError(w, http.StatusInternalServerError, "保存配置失败: "+err.Error())
			return
		}
		s.cfg.ManualSensors = next
	default:
		s.mu.Unlock()
		writeError(w, http.StatusBadRequest, "type 必须是 modbus、rsnet 或 manual")
		return
	}
	restart := s.restart
	s.mu.Unlock()

	s.restartDriver(restart, restartName)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

// persistLocked 保存配置。调用方需持有 s.mu 写锁。
func (s *Server) persistLocked(modbus []config.SensorConfig, rsnet []config.RSNetSensorConfig, manual []config.ManualSensorConfig) error {
	if s.cfgPath == "" {
		return fmt.Errorf("未指定配置文件路径")
	}
	return config.SaveSensors(s.cfgPath, modbus, rsnet, manual)
}

// restartDriver 调用注册的回调重启驱动，使新配置生效。
// 人工录入传感器不依赖驱动，name 为空时不重启。
func (s *Server) restartDriver(restart func(names ...string), name string) {
	if restart == nil || name == "" {
		return
	}
	restart(name)
}

func decodeJSON(r *http.Request, dst any) error {
	defer r.Body.Close()
	decoder := json.NewDecoder(r.Body)
	return decoder.Decode(dst)
}

func decodeModbus(raw json.RawMessage) (config.SensorConfig, error) {
	var sensor config.SensorConfig
	if len(raw) == 0 {
		return sensor, fmt.Errorf("缺少 sensor")
	}
	if err := json.Unmarshal(raw, &sensor); err != nil {
		return sensor, fmt.Errorf("传感器字段格式错误: %v", err)
	}
	sensor.Name = strings.TrimSpace(sensor.Name)
	sensor.Location = strings.TrimSpace(sensor.Location)
	return sensor, nil
}

func decodeRSNet(raw json.RawMessage) (config.RSNetSensorConfig, error) {
	var sensor config.RSNetSensorConfig
	if len(raw) == 0 {
		return sensor, fmt.Errorf("缺少 sensor")
	}
	if err := json.Unmarshal(raw, &sensor); err != nil {
		return sensor, fmt.Errorf("传感器字段格式错误: %v", err)
	}
	sensor.Name = strings.TrimSpace(sensor.Name)
	sensor.Location = strings.TrimSpace(sensor.Location)
	return sensor, nil
}

func decodeManual(raw json.RawMessage) (config.ManualSensorConfig, error) {
	var sensor config.ManualSensorConfig
	if len(raw) == 0 {
		return sensor, fmt.Errorf("缺少 sensor")
	}
	if err := json.Unmarshal(raw, &sensor); err != nil {
		return sensor, fmt.Errorf("传感器字段格式错误: %v", err)
	}
	sensor.Name = strings.TrimSpace(sensor.Name)
	sensor.Location = strings.TrimSpace(sensor.Location)
	return sensor, nil
}

func validateName(name, location string) error {
	if name == "" {
		return fmt.Errorf("传感器名称不能为空")
	}
	if len([]rune(name)) > 64 {
		return fmt.Errorf("传感器名称不能超过 64 个字符")
	}
	if strings.Contains(name, "@") {
		return fmt.Errorf("传感器名称不能包含 @")
	}
	if strings.Contains(location, "@") {
		return fmt.Errorf("位置不能包含 @")
	}
	return nil
}

func validateModbus(cfg *config.Config, sensor config.SensorConfig, original string) error {
	if err := validateName(sensor.Name, sensor.Location); err != nil {
		return err
	}
	if sensor.Address < 1 || sensor.Address > 247 {
		return fmt.Errorf("Modbus 地址必须在 1-247 之间")
	}
	if sensor.Interval < 0 {
		return fmt.Errorf("采集间隔不能为负数")
	}
	for _, item := range cfg.Sensors {
		if item.Name == original {
			continue
		}
		if item.Name == sensor.Name {
			return fmt.Errorf("传感器名称 %q 已存在", sensor.Name)
		}
	}
	for _, item := range cfg.RSNet.Sensors {
		if item.Name == sensor.Name {
			return fmt.Errorf("传感器名称 %q 已被 rsnet 传感器占用", sensor.Name)
		}
	}
	for _, item := range cfg.ManualSensors {
		if item.Name == sensor.Name {
			return fmt.Errorf("传感器名称 %q 已被人工录入传感器占用", sensor.Name)
		}
	}
	for _, item := range cfg.Sensors {
		if item.Name == original {
			continue
		}
		if item.Address == sensor.Address {
			return fmt.Errorf("Modbus 地址 %d 已被传感器 %q 占用", sensor.Address, item.Name)
		}
	}
	return nil
}

func validateRSNet(cfg *config.Config, sensor config.RSNetSensorConfig, original string) error {
	if err := validateName(sensor.Name, sensor.Location); err != nil {
		return err
	}
	if sensor.DeviceID < 0 || sensor.NodeID < 0 {
		return fmt.Errorf("设备编号和节点号不能为负数")
	}
	for _, item := range cfg.RSNet.Sensors {
		if item.Name == original {
			continue
		}
		if item.Name == sensor.Name {
			return fmt.Errorf("传感器名称 %q 已存在", sensor.Name)
		}
	}
	for _, item := range cfg.Sensors {
		if item.Name == sensor.Name {
			return fmt.Errorf("传感器名称 %q 已被 Modbus 传感器占用", sensor.Name)
		}
	}
	for _, item := range cfg.ManualSensors {
		if item.Name == sensor.Name {
			return fmt.Errorf("传感器名称 %q 已被人工录入传感器占用", sensor.Name)
		}
	}
	for _, item := range cfg.RSNet.Sensors {
		if item.Name == original {
			continue
		}
		if item.DeviceID == sensor.DeviceID && item.NodeID == sensor.NodeID {
			return fmt.Errorf("设备 %d 的节点 %d 已配置为传感器 %q", sensor.DeviceID, sensor.NodeID, item.Name)
		}
	}
	return nil
}

func validateManual(cfg *config.Config, sensor config.ManualSensorConfig, original string) error {
	if err := validateName(sensor.Name, sensor.Location); err != nil {
		return err
	}
	for _, item := range cfg.ManualSensors {
		if item.Name == original {
			continue
		}
		if item.Name == sensor.Name {
			return fmt.Errorf("传感器名称 %q 已存在", sensor.Name)
		}
	}
	for _, item := range cfg.Sensors {
		if item.Name == sensor.Name {
			return fmt.Errorf("传感器名称 %q 已被 Modbus 传感器占用", sensor.Name)
		}
	}
	for _, item := range cfg.RSNet.Sensors {
		if item.Name == sensor.Name {
			return fmt.Errorf("传感器名称 %q 已被 rsnet 传感器占用", sensor.Name)
		}
	}
	return nil
}

// manualReadingRequest 人工录入请求。温湿度必填，时间可指定为历史时刻以便补录。
type manualReadingRequest struct {
	Name        string     `json:"name"`
	Temperature *float64   `json:"temperature"`
	Humidity    *float64   `json:"humidity"`
	Time        *time.Time `json:"time"`
}

// handleManualReading 记录一次人工抄录的温湿度读数。
func (s *Server) handleManualReading(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeError(w, http.StatusMethodNotAllowed, "仅支持 POST")
		return
	}

	var req manualReadingRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求体格式错误: "+err.Error())
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		writeError(w, http.StatusBadRequest, "缺少传感器名称")
		return
	}
	if req.Temperature == nil || req.Humidity == nil {
		writeError(w, http.StatusBadRequest, "温度和湿度均为必填项")
		return
	}
	temperature, humidity := *req.Temperature, *req.Humidity
	if temperature < -40 || temperature > 85 {
		writeError(w, http.StatusBadRequest, "温度必须在 -40~85 ℃ 之间")
		return
	}
	if humidity < 0 || humidity > 100 {
		writeError(w, http.StatusBadRequest, "湿度必须在 0~100 % 之间")
		return
	}

	now := time.Now()
	recordedAt := now
	if req.Time != nil {
		recordedAt = *req.Time
		// 允许 1 分钟时钟误差，但不接受明显属于未来的记录。
		if recordedAt.After(now.Add(time.Minute)) {
			writeError(w, http.StatusBadRequest, "记录时间不能晚于当前时间")
			return
		}
	}

	s.mu.RLock()
	location := ""
	found := false
	if s.cfg != nil {
		for _, item := range s.cfg.ManualSensors {
			if item.Name == name {
				location = item.Location
				found = true
				break
			}
		}
	}
	s.mu.RUnlock()
	if !found {
		writeError(w, http.StatusNotFound, "未找到该人工录入传感器，请先在传感器管理中添加")
		return
	}

	s.store.StoreData(name, location, "manual", &sensor.SensorData{
		Temperature: temperature,
		Humidity:    humidity,
		Timestamp:   recordedAt,
		Status:      "ok",
	})

	writeJSON(w, http.StatusCreated, map[string]any{
		"status":      "recorded",
		"name":        name,
		"location":    location,
		"temperature": temperature,
		"humidity":    humidity,
		"time":        recordedAt,
		"received_at": now,
	})
}

func (s *Server) handleLatest(w http.ResponseWriter, r *http.Request) {
	if !allowGet(w, r) {
		return
	}
	sensorID := r.URL.Query().Get("sensor_id")
	if sensorID == "" {
		writeError(w, http.StatusBadRequest, "缺少参数 sensor_id")
		return
	}
	data, err := s.store.GetLatestData(sensorID)
	if err != nil || data == nil {
		writeError(w, http.StatusNotFound, "未找到该传感器的最新数据")
		return
	}
	writeJSON(w, http.StatusOK, data)
}

func (s *Server) handleHistory(w http.ResponseWriter, r *http.Request) {
	if !allowGet(w, r) {
		return
	}
	query := r.URL.Query()
	sensorID := query.Get("sensor_id")
	if sensorID == "" {
		writeError(w, http.StatusBadRequest, "缺少参数 sensor_id")
		return
	}
	if !s.history.Enabled() {
		writeError(w, http.StatusServiceUnavailable, "未配置 InfluxDB，无法查询历史数据")
		return
	}

	end := time.Now()
	if raw := query.Get("end"); raw != "" {
		parsed, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			writeError(w, http.StatusBadRequest, "end 必须是 RFC3339 时间，例如 2026-10-19T12:00:00Z")
			return
		}
		end = parsed
	}
	start := end.Add(-time.Hour)
	if raw := query.Get("start"); raw != "" {
		parsed, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			writeError(w, http.StatusBadRequest, "start 必须是 RFC3339 时间，例如 2026-10-18T12:00:00Z")
			return
		}
		start = parsed
	}
	if !end.After(start) {
		writeError(w, http.StatusBadRequest, "end 必须晚于 start")
		return
	}

	step := time.Minute
	if raw := query.Get("step"); raw != "" {
		parsed, err := time.ParseDuration(raw)
		if err != nil || parsed <= 0 {
			writeError(w, http.StatusBadRequest, "step 必须是大于 0 的时长，例如 60s、5m、1h")
			return
		}
		step = parsed
	}
	if step < time.Second {
		step = time.Second
	}
	if end.Sub(start)/step > maxHistoryPoints {
		writeError(w, http.StatusBadRequest, "时间范围过大，请增大 step 或缩小时间范围")
		return
	}

	points, err := s.history.QueryHistory(r.Context(), sensorID, start, end, step)
	if err != nil {
		log.Printf("历史查询失败: %v", err)
		writeError(w, http.StatusBadGateway, "查询中心 InfluxDB 失败")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"sensor_id": sensorID,
		"start":     start,
		"end":       end,
		"step":      storage.StepString(step),
		"points":    points,
	})
}

func allowGet(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeError(w, http.StatusMethodNotAllowed, "仅支持 GET")
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		log.Printf("写入响应失败: %v", err)
	}
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}
