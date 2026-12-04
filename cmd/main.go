package main

import (
	"context"
	"database/sql"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"

	roommatch "github.com/muque777777/daer_code/internal/match"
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
	competitionService := service.NewCompetition(historyStore, profileService)
	schemaCtx, schemaCancel := context.WithTimeout(ctx, 10*time.Second)
	if err := database.EnsureSchema(schemaCtx, db); err != nil {
		schemaCancel()
		logger.Error("failed to ensure game history schema: %v", err)
		return err
	}
	schemaCancel()

	if err := initializer.RegisterMatch(service.MatchModuleRoom, func(_ context.Context, _ runtime.Logger, _ *sql.DB, _ runtime.NakamaModule) (runtime.Match, error) {
		return roommatch.NewRoomMatch(roomStore, profileService, historyStore), nil
	}); err != nil {
		logger.Error("failed to register room match: %v", err)
		return err
	}

	if err := rpc.Register(initializer, authService, profileService, roomService, competitionService, historyService, roomStore); err != nil {
		logger.Error("failed to register rpcs: %v", err)
		return err
	}

	return nil
}

func envOrDefault(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
