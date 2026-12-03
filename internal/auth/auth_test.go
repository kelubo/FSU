package auth

import (
	"testing"
	"time"

	"fsu/internal/config"
)

func TestHashPasswordAndVerify(t *testing.T) {
	hash, err := HashPassword("admin123")
	if err != nil {
		t.Fatalf("HashPassword() error = %v", err)
	}
	if hash == "admin123" {
		t.Fatal("哈希结果不能等于明文")
	}
	if !VerifyPassword(hash, "admin123") {
		t.Fatal("正确密码应校验通过")
	}
	if VerifyPassword(hash, "admin124") {
		t.Fatal("错误密码不应校验通过")
	}
	if VerifyPassword(hash, "") {
		t.Fatal("空密码不应校验通过")
	}
	if VerifyPassword("not-a-hash", "admin123") {
		t.Fatal("非法哈希格式不应校验通过")
	}
}

func TestManagerVerify(t *testing.T) {
	hash, err := HashPassword("secret-pass")
	if err != nil {
		t.Fatalf("HashPassword() error = %v", err)
	}
	m := NewManager(config.AuthConfig{
		Enabled: true,
		Users: []config.AuthUser{
			{Username: "admin", PasswordHash: hash},
			{Username: "  ", PasswordHash: hash},
			{Username: "empty", PasswordHash: ""},
		},
	})

	if m.UserCount() != 1 {
		t.Fatalf("有效用户数 = %d, want 1", m.UserCount())
	}
	if !m.Verify("admin", "secret-pass") {
		t.Fatal("正确账号密码应校验通过")
	}
	if m.Verify("admin", "wrong-pass") {
		t.Fatal("错误密码不应校验通过")
	}
	if m.Verify("nobody", "secret-pass") {
		t.Fatal("不存在的用户不应校验通过")
	}
}

func TestSessionLifecycle(t *testing.T) {
	now := time.Date(2026, 10, 19, 10, 0, 0, 0, time.UTC)
	m := NewManager(config.AuthConfig{
		Enabled:         true,
		SessionTTLHours: 1,
		Users:           []config.AuthUser{{Username: "admin", PasswordHash: "x"}},
	})
	m.now = func() time.Time { return now }

	token, expiresAt, err := m.StartSession("admin")
	if err != nil {
		t.Fatalf("StartSession() error = %v", err)
	}
	if token == "" {
		t.Fatal("令牌不能为空")
	}
	if !expiresAt.Equal(now.Add(time.Hour)) {
		t.Fatalf("过期时间 = %v, want %v", expiresAt, now.Add(time.Hour))
	}

	username, gotExpiry, ok := m.Validate(token)
	if !ok || username != "admin" {
		t.Fatalf("Validate() = (%q, %v, %v), want (admin, %v, true)", username, gotExpiry, ok, expiresAt)
	}

	// 过期后立即失效。
	now = now.Add(time.Hour)
	if _, _, ok := m.Validate(token); ok {
		t.Fatal("过期令牌不应校验通过")
	}

	// 注销后失效。
	token, _, err = m.StartSession("admin")
	if err != nil {
		t.Fatalf("StartSession() error = %v", err)
	}
	m.Logout(token)
	if _, _, ok := m.Validate(token); ok {
		t.Fatal("注销后的令牌不应校验通过")
	}
}

func TestInvalidateUserAndUpdatePassword(t *testing.T) {
	m := NewManager(config.AuthConfig{
		Enabled: true,
		Users:   []config.AuthUser{{Username: "admin", PasswordHash: "old"}},
	})

	first, _, err := m.StartSession("admin")
	if err != nil {
		t.Fatalf("StartSession() error = %v", err)
	}
	second, _, err := m.StartSession("admin")
	if err != nil {
		t.Fatalf("StartSession() error = %v", err)
	}

	if !m.UpdatePasswordHash("admin", "new") {
		t.Fatal("更新已存在账号的哈希应成功")
	}
	if m.UpdatePasswordHash("nobody", "new") {
		t.Fatal("更新不存在账号的哈希应失败")
	}

	m.InvalidateUser("admin")
	for _, token := range []string{first, second} {
		if _, _, ok := m.Validate(token); ok {
			t.Fatal("InvalidateUser 后令牌不应校验通过")
		}
	}
}

func TestDisabledManager(t *testing.T) {
	m := NewManager(config.AuthConfig{Enabled: false})
	if m.Enabled() {
		t.Fatal("Enabled() = true, want false")
	}
	if m.Verify("admin", "admin123") {
		t.Fatal("未配置用户时不应校验通过")
	}
}
