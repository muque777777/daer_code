package token

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
)

type claims struct {
	UserID   string `json:"uid"`
	Username string `json:"usn"`
}

// ParseSession 从 Nakama 会话 token(JWT) 中解析 user_id 和 username。
// token 由本进程刚签发，这里只读取载荷，不做签名校验。
func ParseSession(sessionToken string) (userID, username string, err error) {
	parts := strings.Split(sessionToken, ".")
	if len(parts) != 3 {
		return "", "", errors.New("invalid session token")
	}

	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", "", err
	}

	var c claims
	if err = json.Unmarshal(payload, &c); err != nil {
		return "", "", err
	}
	if c.UserID == "" {
		return "", "", errors.New("session token missing uid")
	}
	return c.UserID, c.Username, nil
}
