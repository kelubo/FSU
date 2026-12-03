package auth

import (
	"crypto/rand"
	"encoding/base64"
	"strings"
	"sync"
	"time"

	"fsu/internal/config"
)

// defaultSessionTTL 未配置有效期时使用的默认值。
const defaultSessionTTL = 12 * time.Hour

type session struct {
	username  string
	expiresAt time.Time
}

// Manager 管理配置中的用户账号与内存会话。
// 会话保存在进程内，fsu-core 重启后需要重新登录。
type Manager struct {
	mu       sync.Mutex
	enabled  bool
	ttl      time.Duration
	users    map[string]config.AuthUser
	sessions map[string]session
	// dummyHash 用于用户不存在时仍执行一次哈希校验，降低用户名枚举风险。
	dummyHash string
	now       func() time.Time
}

// NewManager 依据配置创建认证管理器。
func NewManager(cfg config.AuthConfig) *Manager {
	ttl := time.Duration(cfg.SessionTTLHours) * time.Hour
	if ttl <= 0 {
		ttl = defaultSessionTTL
	}

	users := make(map[string]config.AuthUser, len(cfg.Users))
	for _, user := range cfg.Users {
		name := strings.TrimSpace(user.Username)
		if name == "" || user.PasswordHash == "" {
			continue
		}
		user.Username = name
		users[name] = user
	}

	dummy, err := HashPassword("fsu-dummy-password")
	if err != nil {
		dummy = ""
	}

	return &Manager{
		enabled:   cfg.Enabled,
		ttl:       ttl,
		users:     users,
		sessions:  make(map[string]session),
		dummyHash: dummy,
		now:       time.Now,
	}
}

// Enabled 返回是否启用登录验证。
func (m *Manager) Enabled() bool {
	return m != nil && m.enabled
}

// UserCount 返回有效用户数量。
func (m *Manager) UserCount() int {
	if m == nil {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.users)
}

// Verify 校验用户名与密码。用户不存在时也会执行一次哈希运算。
func (m *Manager) Verify(username, password string) bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	user, ok := m.users[username]
	hash := m.dummyHash
	if ok {
		hash = user.PasswordHash
	}
	m.mu.Unlock()

	valid := hash != "" && VerifyPassword(hash, password)
	return ok && valid
}

// StartSession 为指定用户创建会话，返回令牌与过期时间。
func (m *Manager) StartSession(username string) (string, time.Time, error) {
	token, err := newToken()
	if err != nil {
		return "", time.Time{}, err
	}
	expiresAt := m.now().Add(m.ttl)

	m.mu.Lock()
	m.cleanupLocked()
	m.sessions[token] = session{username: username, expiresAt: expiresAt}
	m.mu.Unlock()

	return token, expiresAt, nil
}

// Validate 校验会话令牌，返回用户名与过期时间。
func (m *Manager) Validate(token string) (string, time.Time, bool) {
	if m == nil || token == "" {
		return "", time.Time{}, false
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	current, ok := m.sessions[token]
	if !ok {
		return "", time.Time{}, false
	}
	if !m.now().Before(current.expiresAt) {
		delete(m.sessions, token)
		return "", time.Time{}, false
	}
	return current.username, current.expiresAt, true
}

// Logout 注销指定会话。
func (m *Manager) Logout(token string) {
	if m == nil || token == "" {
		return
	}
	m.mu.Lock()
	delete(m.sessions, token)
	m.mu.Unlock()
}

// InvalidateUser 注销指定用户的全部会话，用于修改密码后强制重新登录。
func (m *Manager) InvalidateUser(username string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	for token, item := range m.sessions {
		if item.username == username {
			delete(m.sessions, token)
		}
	}
	m.mu.Unlock()
}

// UpdatePasswordHash 更新内存中的密码哈希。
func (m *Manager) UpdatePasswordHash(username, hash string) bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	user, ok := m.users[username]
	if !ok {
		return false
	}
	user.PasswordHash = hash
	m.users[username] = user
	return true
}

// cleanupLocked 清理已过期会话，调用方需持有锁。
func (m *Manager) cleanupLocked() {
	now := m.now()
	for token, item := range m.sessions {
		if !now.Before(item.expiresAt) {
			delete(m.sessions, token)
		}
	}
}

func newToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}
