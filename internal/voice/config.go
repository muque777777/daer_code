package voice

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config 是语音存储与审核配置，全部来自环境变量。
type Config struct {
	// StoreKind 取 local 或 cos；开发默认 local，生产建议 cos。
	StoreKind string
	// LocalDir 是本地存储根目录，仅 StoreKind=local 时生效。
	LocalDir string
	// PublicBaseURL 是本服务对外可访问的 HTTPS 地址，用于生成播放与审核 URL。
	PublicBaseURL string
	// SignSecret 用于签发播放 URL 的短期签名。
	SignSecret []byte
	// TTL 是音频保留时长，默认 24 小时。
	TTL time.Duration
	// MaxBytes 是单条音频大小上限。
	MaxBytes int64
	// MaxPerDay 是单个用户每日上传条数上限。
	MaxPerDay int
	// PlayTTL 是下发给客户端的播放 URL 有效期。
	PlayTTL time.Duration
	// CheckTTL 是提交给微信审核的音频 URL 有效期。
	CheckTTL time.Duration
	// WechatToken 是微信消息推送配置的 Token，用于校验审核回调签名；为空时跳过校验。
	WechatToken string
	Production  bool
	COS         COSConfig
}

// LoadConfig 从环境变量读取语音配置并做基础校验。
func LoadConfig() (Config, error) {
	cfg := Config{
		StoreKind:     strings.ToLower(envOr("DAER_VOICE_STORE", "local")),
		LocalDir:      envOr("DAER_VOICE_LOCAL_DIR", "run/voice"),
		PublicBaseURL: strings.TrimRight(envOr("DAER_VOICE_PUBLIC_BASE_URL", "http://127.0.0.1:8080"), "/"),
		WechatToken:   strings.TrimSpace(os.Getenv("WECHAT_TOKEN")),
		Production:    isProduction(),
	}

	secret := strings.TrimSpace(os.Getenv("DAER_VOICE_SIGN_SECRET"))
	if secret == "" {
		// 未单独配置时复用登录密钥，保证签名不可伪造。
		secret = strings.TrimSpace(os.Getenv("META_JWT_SECRET"))
	}
	if secret == "" {
		return Config{}, fmt.Errorf("DAER_VOICE_SIGN_SECRET or META_JWT_SECRET is required")
	}
	cfg.SignSecret = []byte(secret)

	var err error
	if cfg.TTL, err = envDuration("DAER_VOICE_TTL", 24*time.Hour); err != nil {
		return Config{}, err
	}
	if cfg.PlayTTL, err = envDuration("DAER_VOICE_PLAY_TTL", time.Hour); err != nil {
		return Config{}, err
	}
	if cfg.CheckTTL, err = envDuration("DAER_VOICE_CHECK_TTL", time.Hour); err != nil {
		return Config{}, err
	}
	cfg.MaxBytes = int64Env("DAER_VOICE_MAX_BYTES", 256<<10)
	cfg.MaxPerDay = intEnv("DAER_VOICE_MAX_PER_DAY", 50)

	cfg.COS = COSConfig{
		SecretID:  strings.TrimSpace(os.Getenv("COS_SECRET_ID")),
		SecretKey: strings.TrimSpace(os.Getenv("COS_SECRET_KEY")),
		Bucket:    strings.TrimSpace(os.Getenv("COS_BUCKET")),
		Region:    strings.TrimSpace(os.Getenv("COS_REGION")),
		Endpoint:  strings.TrimSpace(os.Getenv("COS_ENDPOINT")),
	}

	switch cfg.StoreKind {
	case "local", "cos":
	default:
		return Config{}, fmt.Errorf("invalid DAER_VOICE_STORE %q: use local or cos", cfg.StoreKind)
	}
	if cfg.StoreKind == "cos" && (cfg.COS.SecretID == "" || cfg.COS.SecretKey == "" ||
		cfg.COS.Bucket == "" || cfg.COS.Region == "") {
		return Config{}, fmt.Errorf("COS_SECRET_ID / COS_SECRET_KEY / COS_BUCKET / COS_REGION are required when DAER_VOICE_STORE=cos")
	}
	if cfg.Production && !strings.HasPrefix(cfg.PublicBaseURL, "https://") {
		return Config{}, fmt.Errorf("DAER_VOICE_PUBLIC_BASE_URL must be https in production")
	}
	return cfg, nil
}

func envOr(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func intEnv(key string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value <= 0 {
		return fallback
	}
	return value
}

func int64Env(key string, fallback int64) int64 {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || value <= 0 {
		return fallback
	}
	return value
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
