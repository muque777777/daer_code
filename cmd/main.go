package main

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"

	roommatch "github.com/muque777777/daer_code/internal/match"
	"github.com/muque777777/daer_code/internal/payment"
	"github.com/muque777777/daer_code/internal/rpc"
	"github.com/muque777777/daer_code/internal/service"
	"github.com/muque777777/daer_code/internal/wechat"
	"github.com/muque777777/daer_code/pkg/cache"
	"github.com/muque777777/daer_code/pkg/database"
)

// InitModule 是 Nakama 加载 Go 插件(.so)后查找的入口函数。
func InitModule(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, initializer runtime.Initializer) error {
	logger.Info("daer_code module loaded")

	wechatClient := wechat.NewClient(os.Getenv("WECHAT_APP_ID"), os.Getenv("WECHAT_APP_SECRET"))
	if !wechatClient.Configured() {
		logger.Warn("WECHAT_APP_ID / WECHAT_APP_SECRET not set, wechat login is unavailable")
	}

	redisDB := 0
	if raw := strings.TrimSpace(os.Getenv("REDIS_DB")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil {
			logger.Warn("invalid REDIS_DB %q, fallback to 0: %v", raw, err)
		} else {
			redisDB = parsed
		}
	}
	roomStore := cache.NewRoomStore(envOrDefault("REDIS_ADDRESS", "127.0.0.1:6379"), os.Getenv("REDIS_PASSWORD"), redisDB)
	pingCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := roomStore.Ping(pingCtx); err != nil {
		logger.Warn("redis unavailable, room features will fail: %v", err)
	}

	profileService := service.NewProfile(nk, logger)
	authService := service.NewAuth(nk, logger, wechatClient, profileService)
	roomService := service.NewRoom(nk, logger, roomStore)

	historyStore := database.New(db)
	historyService := service.NewHistory(historyStore)
	competitionService := service.NewCompetition(historyStore, profileService, nk, logger)

	payMock := strings.TrimSpace(os.Getenv("WECHAT_PAY_MOCK")) == "1"
	if payMock && isProductionEnv() {
		logger.Error("WECHAT_PAY_MOCK=1 is forbidden when DAER_ENV=production")
		return errors.New("WECHAT_PAY_MOCK=1 is forbidden in production")
	}
	payClient, payErr := payment.NewClient(payment.Config{
		AppID:           os.Getenv("WECHAT_APP_ID"),
		MchID:           os.Getenv("WECHAT_MCH_ID"),
		SerialNo:        os.Getenv("WECHAT_PAY_SERIAL_NO"),
		APIv3Key:        os.Getenv("WECHAT_PAY_API_V3_KEY"),
		PrivateKeyPEM:   loadPEM(os.Getenv("WECHAT_PAY_PRIVATE_KEY_FILE"), os.Getenv("WECHAT_PAY_PRIVATE_KEY"), logger),
		PlatformCertPEM: loadPEM(os.Getenv("WECHAT_PAY_PLATFORM_CERT_FILE"), os.Getenv("WECHAT_PAY_PLATFORM_CERT"), logger),
		NotifyURL:       os.Getenv("WECHAT_PAY_NOTIFY_URL"),
	})
	if payErr != nil {
		if errors.Is(payErr, payment.ErrConfigMissing) {
			logger.Warn("wechat pay is not configured, recharge requires WECHAT_PAY_MOCK=1: %v", payErr)
		} else {
			logger.Error("wechat pay config invalid, recharge is unavailable: %v", payErr)
		}
		payClient = nil
	} else if payMock {
		logger.Warn("WECHAT_PAY_MOCK=1 enabled: recharge orders are settled without wechat pay, never use in production")
	}
	shopService := service.NewShop(historyStore, nk, logger, payClient, payMock)

	schemaCtx, schemaCancel := context.WithTimeout(ctx, 10*time.Second)
	if err := database.EnsureSchema(schemaCtx, db); err != nil {
		schemaCancel()
		logger.Error("failed to ensure game history schema: %v", err)
		return err
	}
	schemaCancel()

	if err := initializer.RegisterMatch(service.MatchModuleRoom, func(_ context.Context, _ runtime.Logger, _ *sql.DB, nk runtime.NakamaModule) (runtime.Match, error) {
		return roommatch.NewRoomMatch(roomStore, profileService, historyStore, competitionService, nk, logger), nil
	}); err != nil {
		logger.Error("failed to register room match: %v", err)
		return err
	}

	if err := rpc.Register(initializer, authService, profileService, roomService, competitionService, historyService, shopService, roomStore); err != nil {
		logger.Error("failed to register rpcs: %v", err)
		return err
	}

	return nil
}

// loadPEM 优先读取只读文件挂载的密钥内容，其次回退到环境变量。
func loadPEM(filePath, inline string, logger runtime.Logger) string {
	filePath = strings.TrimSpace(filePath)
	if filePath == "" {
		return inline
	}
	data, err := os.ReadFile(filePath)
	if err != nil {
		logger.Error("read pem file %s failed: %v", filePath, err)
		return ""
	}
	return string(data)
}

func envOrDefault(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

// isProductionEnv 判断是否为生产部署；DAER_ENV 未设置时按开发环境处理。
func isProductionEnv() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("DAER_ENV"))) {
	case "prod", "production":
		return true
	default:
		return false
	}
}
