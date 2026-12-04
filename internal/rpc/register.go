package rpc

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"

	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/codec"
	"github.com/muque777777/daer_code/internal/service"
)

// healthCheckTimeout 健康检查中单次依赖探测的超时时间。
const healthCheckTimeout = 2 * time.Second

type handler func(context.Context, runtime.Logger, *sql.DB, runtime.NakamaModule, string) (string, error)

// redisPinger 抽象 Redis 连通性探测，健康检查用它确认房间依赖可用。
type redisPinger interface {
	Ping(ctx context.Context) error
}

// Handlers 聚合所有对外 RPC 处理器。
type Handlers struct {
	auth         *service.Auth
	profile      *service.Profile
	room         *service.Room
	competitions *service.Competition
	history      *service.History
	shop         *service.Shop
}

// Register 注册全部对外 RPC 与支付回调 HTTP 处理器。
func Register(initializer runtime.Initializer, auth *service.Auth, profile *service.Profile, room *service.Room, competitions *service.Competition, history *service.History, shop *service.Shop, redis redisPinger) error {
	h := &Handlers{auth: auth, profile: profile, room: room, competitions: competitions, history: history, shop: shop}

	rpcs := map[string]handler{
		"daer_health":                  healthHandler(redis),
		"auth_wechat_login":            h.wechatLogin,
		"user_update_profile":          h.updateProfile,
		"user_get_profile":             h.getProfile,
		"room_create":                  h.createRoom,
		"room_join":                    h.joinRoom,
		"room_dissolve":                h.dissolveRoom,
		"game_history_list":            h.listGameHistory,
		"game_history_get":             h.getGameHistory,
		"competition_create":           h.createCompetition,
		"competition_end":              h.endCompetition,
		"competition_apply":            h.applyCompetition,
		"competition_review":           h.reviewCompetition,
		"competition_leave":            h.leaveCompetition,
		"competition_remove_member":    h.removeCompetitionMember,
		"competition_list":             h.listCompetitions,
		"competition_detail":           h.getCompetition,
		"competition_leaderboard":      h.competitionLeaderboard,
		"shop_wallet_get":              h.getWallet,
		"shop_products_list":           h.listProducts,
		"shop_recharge_create":         h.createRecharge,
		"shop_recharge_get":            h.getRecharge,
		"shop_recharge_list":           h.listRecharges,
		"shop_items_list":              h.listInventory,
		"shop_item_purchase":           h.purchaseItem,
		"admin_backfill_round_storage": h.backfillRoundStorage,
	}
	for id, fn := range rpcs {
		if err := initializer.RegisterRpc(id, fn); err != nil {
			return fmt.Errorf("register rpc %s: %w", id, err)
		}
	}
	if shop != nil {
		if err := initializer.RegisterHttp("/daer/pay/notify", paymentNotifyHandler(shop), http.MethodPost); err != nil {
			return fmt.Errorf("register payment notify handler: %w", err)
		}
	}
	return nil
}

// healthHandler 返回健康检查处理器：同时探测 Redis 与数据库连通性，
// 任一依赖不可用时 status 返回 degraded，便于前端与运维及时发现异常。
func healthHandler(redis redisPinger) handler {
	return func(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
		status := "ok"
		checkCtx, cancel := context.WithTimeout(ctx, healthCheckTimeout)
		defer cancel()

		if redis != nil {
			if err := redis.Ping(checkCtx); err != nil {
				status = "degraded"
				logger.Error("health check: redis ping failed: %v", err)
			}
		}
		if db != nil {
			if err := db.PingContext(checkCtx); err != nil {
				status = "degraded"
				logger.Error("health check: database ping failed: %v", err)
			}
		}
		return codec.Encode(&daerapi.HealthResponse{
			Status:          status,
			Service:         "daer_code",
			ProtocolVersion: daerapi.ProtocolVersion,
		})
	}
}
