package gateway

import (
	"os"
	"strings"
	"time"
)

// Config 是 WebSocket 网关的运行参数。
type Config struct {
	Addr string
	// NodeID 用于跨节点踢人广播；为空时单端策略仅在进程内生效。
	NodeID string
	// SingleSession 为真时同一账号只保留最新一条连接，新连接会踢掉旧连接。
	SingleSession bool
	// SessionLeaseTTL 是账号连接租约的有效期，续约间隔为其三分之一。
	SessionLeaseTTL time.Duration
	// HeartbeatInterval 是下发给客户端的应用层心跳间隔；0 表示不需要客户端心跳，
	// 连接保活由服务端主动 Ping/Pong 完成。
	HeartbeatInterval time.Duration
	PingInterval      time.Duration // 服务端主动发送 Ping 的间隔
	PingTimeout       time.Duration // 单次 Ping 等待 Pong 的超时
	HelloTimeout      time.Duration // 升级后等待 Hello 的时限
	ReadTimeout       time.Duration // 兜底：长时间既无数据帧也无 Pong 则断开
	WriteTimeout      time.Duration // 单帧写出超时
	ResumeWindow      time.Duration // 断线后座位保留时长，随 Welcome 下发
	AllowAllOrigins   bool
	Origins           []string
}

// LoadConfig 从环境变量加载网关配置。
func LoadConfig() Config {
	cfg := Config{
		Addr: envString("DAER_GATEWAY_ADDR", ":8081"),
		// 0 表示客户端无需发送心跳：后台标签页/小程序被挂起时 JS 定时器不可靠，
		// 改由服务端主动 Ping，浏览器与微信原生网络栈会自动回 Pong。
		NodeID:            envString("DAER_NODE_ID", ""),
		SingleSession:     boolEnvDefault("DAER_GATEWAY_SINGLE_SESSION", true),
		SessionLeaseTTL:   45 * time.Second,
		HeartbeatInterval: 0,
		PingInterval:      25 * time.Second,
		PingTimeout:       10 * time.Second,
		HelloTimeout:      5 * time.Second,
		ReadTimeout:       90 * time.Second,
		WriteTimeout:      10 * time.Second,
		ResumeWindow:      5 * time.Minute,
		// Origin 默认只放行本机调试来源；局域网/正式域名需通过
		// DAER_GATEWAY_ORIGINS 显式配置，避免任意网页盗用票据跨源连入（CSWSH）。
		AllowAllOrigins: false,
		Origins:         []string{"localhost:*", "127.0.0.1:*", "[::1]:*"},
	}
	if origins := envString("DAER_GATEWAY_ORIGINS", ""); origins != "" {
		cfg.AllowAllOrigins = false
		cfg.Origins = nil
		for _, origin := range strings.Split(origins, ",") {
			if trimmed := strings.TrimSpace(origin); trimmed != "" {
				cfg.Origins = append(cfg.Origins, trimmed)
			}
		}
	}
	if v := envString("DAER_GATEWAY_ALLOW_ALL_ORIGINS", ""); v != "" {
		cfg.AllowAllOrigins = v == "1" || strings.EqualFold(v, "true")
	}
	return cfg
}

func envString(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func boolEnvDefault(key string, fallback bool) bool {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	return value == "1" || strings.EqualFold(value, "true") || strings.EqualFold(value, "yes")
}
