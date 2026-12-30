package media

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/muque777777/daer_code/internal/objectstore"
)

// Config 是后台素材的上传、存储与访问配置。
type Config struct {
	StoreKind     string
	LocalDir      string
	ImageMaxBytes int64
	VideoMaxBytes int64
	URLTTL        time.Duration
	SignSecret    []byte
	COS           objectstore.COSConfig
}

// LoadConfig 从环境变量读取素材配置。
func LoadConfig() (Config, error) {
	cfg := Config{
		StoreKind:     strings.ToLower(envOr("DAER_MEDIA_STORE", "local")),
		LocalDir:      envOr("DAER_MEDIA_LOCAL_DIR", "run/media"),
		ImageMaxBytes: int64Env("DAER_MEDIA_IMAGE_MAX_BYTES", 10<<20),
		VideoMaxBytes: int64Env("DAER_MEDIA_VIDEO_MAX_BYTES", 200<<20),
		URLTTL:        durationEnv("DAER_MEDIA_URL_TTL", 10*time.Minute),
		COS: objectstore.COSConfig{
			SecretID:  strings.TrimSpace(os.Getenv("COS_SECRET_ID")),
			SecretKey: strings.TrimSpace(os.Getenv("COS_SECRET_KEY")),
			Bucket:    strings.TrimSpace(os.Getenv("COS_BUCKET")),
			Region:    strings.TrimSpace(os.Getenv("COS_REGION")),
			Endpoint:  strings.TrimSpace(os.Getenv("COS_ENDPOINT")),
			Timeout:   15 * time.Minute,
		},
	}
	secret := strings.TrimSpace(os.Getenv("DAER_MEDIA_SIGN_SECRET"))
	if secret == "" {
		secret = strings.TrimSpace(os.Getenv("DAER_ADMIN_TOKEN"))
	}
	if secret == "" {
		return Config{}, fmt.Errorf("DAER_MEDIA_SIGN_SECRET or DAER_ADMIN_TOKEN is required")
	}
	cfg.SignSecret = []byte(secret)
	if cfg.StoreKind != "local" && cfg.StoreKind != "cos" {
		return Config{}, fmt.Errorf("invalid DAER_MEDIA_STORE %q: use local or cos", cfg.StoreKind)
	}
	if cfg.StoreKind == "cos" && !cfg.COS.Configured() {
		return Config{}, fmt.Errorf("COS_SECRET_ID / COS_SECRET_KEY / COS_BUCKET / COS_REGION are required when DAER_MEDIA_STORE=cos")
	}
	if cfg.URLTTL <= 0 {
		return Config{}, fmt.Errorf("DAER_MEDIA_URL_TTL must be positive")
	}
	return cfg, nil
}

func envOr(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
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

func durationEnv(key string, fallback time.Duration) time.Duration {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	value, err := time.ParseDuration(raw)
	if err != nil {
		return fallback
	}
	return value
}
