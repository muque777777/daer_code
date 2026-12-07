package meta

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"
)

const refreshTokenBytes = 32

// newUUID 生成 UUID v4 字符串，用作 user_id / session_id。
func newUUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40 // version 4
	b[8] = (b[8] & 0x3f) | 0x80 // variant 10
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

// newRefreshToken 生成刷新令牌明文；只把 SHA-256 哈希写入数据库。
func newRefreshToken() (string, error) {
	raw := make([]byte, refreshTokenBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// hashToken 计算刷新令牌的 SHA-256 十六进制摘要，作为数据库主键。
func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// sanitizeNickname 清理昵称：去掉首尾空白、控制字符，并按 32 个字符截断。
func sanitizeNickname(nickname string) string {
	nickname = strings.TrimSpace(nickname)
	nickname = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, nickname)
	runes := []rune(nickname)
	if len(runes) > 32 {
		runes = runes[:32]
	}
	return string(runes)
}
