package model

// WechatSession 是微信登录会话，包含敏感信息，仅允许服务端访问。
type WechatSession struct {
	OpenID     string `json:"openid"`
	UnionID    string `json:"unionid,omitempty"`
	SessionKey string `json:"session_key"`
	UpdatedAt  int64  `json:"updated_at"`
}
