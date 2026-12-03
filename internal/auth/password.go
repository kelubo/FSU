// Package auth 提供登录校验、密码哈希与会话管理。
package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
)

const (
	// hashAlgorithm 当前使用的密码哈希算法标识。
	hashAlgorithm = "pbkdf2_sha256"
	// hashIterations PBKDF2 迭代次数，参考 OWASP 对 PBKDF2-HMAC-SHA256 的建议。
	hashIterations = 210000
	saltBytes      = 16
	keyBytes       = 32
)

// HashPassword 生成 PBKDF2-HMAC-SHA256 密码哈希。
// 输出格式：pbkdf2_sha256$迭代次数$盐(Base64)$哈希(Base64)。
func HashPassword(password string) (string, error) {
	salt := make([]byte, saltBytes)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := pbkdf2Key([]byte(password), salt, hashIterations, keyBytes)
	return fmt.Sprintf("%s$%d$%s$%s", hashAlgorithm, hashIterations,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key)), nil
}

// VerifyPassword 校验明文密码与存储的哈希是否匹配。
// 哈希格式无效时返回 false。
func VerifyPassword(encoded, password string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 4 || parts[0] != hashAlgorithm {
		return false
	}
	iterations, err := strconv.Atoi(parts[1])
	if err != nil || iterations <= 0 {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[2])
	if err != nil || len(salt) == 0 {
		return false
	}
	want, err := base64.RawStdEncoding.DecodeString(parts[3])
	if err != nil || len(want) == 0 {
		return false
	}
	got := pbkdf2Key([]byte(password), salt, iterations, len(want))
	return hmac.Equal(got, want)
}

// pbkdf2Key 实现 RFC 8018 定义的 PBKDF2，PRF 固定为 HMAC-SHA256。
// 自行实现是为了不引入额外依赖，并兼容 go 1.21。
func pbkdf2Key(password, salt []byte, iterations, keyLen int) []byte {
	prf := hmac.New(sha256.New, password)
	hashLen := prf.Size()
	blocks := (keyLen + hashLen - 1) / hashLen
	out := make([]byte, 0, blocks*hashLen)

	var counter [4]byte
	for block := 1; block <= blocks; block++ {
		prf.Reset()
		prf.Write(salt)
		counter[0] = byte(block >> 24)
		counter[1] = byte(block >> 16)
		counter[2] = byte(block >> 8)
		counter[3] = byte(block)
		prf.Write(counter[:])
		u := prf.Sum(nil)
		t := make([]byte, len(u))
		copy(t, u)
		for i := 1; i < iterations; i++ {
			prf.Reset()
			prf.Write(u)
			u = prf.Sum(nil)
			for j := range t {
				t[j] ^= u[j]
			}
		}
		out = append(out, t...)
	}
	return out[:keyLen]
}
