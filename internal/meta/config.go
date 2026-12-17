package meta

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// RedisConfig 是 Meta 服务连接 Redis 的参数。
type RedisConfig struct {
	Address  string
	Password string
	DB       int
}

// Config 是 Meta 服务的运行配置，全部来自环境变量。
type Config struct {
	HTTPAddr    string
	DatabaseURL string
	Redis       RedisConfig
	JWTSecret   []byte
	AccessTTL   time.Duration
	RefreshTTL  time.Duration
	TicketTTL   time.Duration
	DeviceLogin bool
	// SingleDevice 为 true 时，新登录会撤销该用户之前的所有刷新令牌。
	SingleDevice bool
	WechatAppID  string
	WechatSecret string
	Production   bool
}

// LoadConfig 从环境变量读取配置并做基础校验。
func LoadConfig() (Config, error) {
	// 生产环境默认关闭设备登录：该模式只用于本地联调，上线后应改用微信登录。
	production := isProduction()
	cfg := Config{
		HTTPAddr:     envOr("DAER_HTTP_ADDR", ":8080"),
		DatabaseURL:  envOr("DAER_DATABASE_URL", "daer:localdb@tcp(127.0.0.1:3306)/daer?charset=utf8mb4&parseTime=true&loc=UTC&time_zone=%27%2B00%3A00%27&transaction_isolation=%27READ-COMMITTED%27&multiStatements=false"),
		JWTSecret:    []byte(strings.TrimSpace(os.Getenv("META_JWT_SECRET"))),
		DeviceLogin:  envBool("DAER_DEVICE_LOGIN", !production),
		SingleDevice: envBool("META_SINGLE_DEVICE", true),
		WechatAppID:  strings.TrimSpace(os.Getenv("WECHAT_APP_ID")),
		WechatSecret: strings.TrimSpace(os.Getenv("WECHAT_APP_SECRET")),
		Production:   production,
		Redis: RedisConfig{
			Address:  envOr("REDIS_ADDRESS", "127.0.0.1:6379"),
			Password: os.Getenv("REDIS_PASSWORD"),
		},
	}

	var err error
	if cfg.AccessTTL, err = envDuration("META_ACCESS_TTL", 15*time.Minute); err != nil {
		return Config{}, err
	}
	if cfg.RefreshTTL, err = envDuration("META_REFRESH_TTL", 30*24*time.Hour); err != nil {
		return Config{}, err
	}
	if cfg.TicketTTL, err = envDuration("META_TICKET_TTL", 5*time.Minute); err != nil {
		return Config{}, err
	}

	if raw := strings.TrimSpace(os.Getenv("REDIS_DB")); raw != "" {
		db, parseErr := strconv.Atoi(raw)
		if parseErr != nil {
			return Config{}, fmt.Errorf("invalid REDIS_DB %q: %w", raw, parseErr)
		}
		cfg.Redis.DB = db
	}

	if len(cfg.JWTSecret) == 0 {
		return Config{}, fmt.Errorf("META_JWT_SECRET is required")
	}
	if cfg.Production && len(cfg.JWTSecret) < 32 {
		return Config{}, fmt.Errorf("META_JWT_SECRET must be at least 32 bytes in production")
	}
	if cfg.AccessTTL <= 0 || cfg.RefreshTTL <= cfg.AccessTTL || cfg.TicketTTL <= 0 {
		return Config{}, fmt.Errorf("invalid token ttl: access=%s refresh=%s ticket=%s",
			cfg.AccessTTL, cfg.RefreshTTL, cfg.TicketTTL)
	}
	return cfg, nil
}

func envOr(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func envBool(key string, fallback bool) bool {
	raw := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	switch raw {
	case "":
		return fallback
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return fallback
	}
}

func envDuration(key string, fallback time.Duration) (time.Duration, error) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback, nil
	}
	value, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("invalid %s %q: %w", key, raw, err)
	}
	return value, nil
}

func isProduction() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("DAER_ENV"))) {
	case "prod", "production":
		return true
	default:
		return false
	}
}
