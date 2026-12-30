// Package rpc 提供 Meta 服务的 HTTP RPC 入口。
//
// 客户端以 POST /api/v1/rpc/{name} 调用，请求体与响应体都是裸 protobuf 二进制，
// 鉴权使用 Authorization: Bearer <access_token>。错误统一返回 JSON：
//
//	{"error":{"code":"COMPETITION_NOT_FOUND","message":"..."}}
package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/muque777777/daer_code/internal/apperr"
	"github.com/muque777777/daer_code/internal/meta"
	"github.com/muque777777/daer_code/internal/voice"
	"github.com/muque777777/daer_code/pkg/cache"
	"github.com/muque777777/daer_code/pkg/database"
)

const maxRequestBody = 1 << 20

const (
	// rpcRateLimit 限制单用户每分钟 RPC 调用次数，保护数据库与下游服务。
	rpcRateLimit  = 120
	rpcRateWindow = time.Minute
)

// handler 处理一次已鉴权的 RPC 调用。
type handler func(ctx context.Context, userID string, body []byte) (proto.Message, error)

// protoMessage 是 proto.Message 的简写，便于各业务文件共用。
type protoMessage = proto.Message

// ProfilePublisher 把资料变更广播给网关节点；由 pkg/cache.ProfileNotifier 实现。
type ProfilePublisher interface {
	Publish(ctx context.Context, notice cache.ProfileNotice) error
}

// Server 把 HTTP 请求分派到具体的业务处理函数。
type Server struct {
	signer *meta.Signer
	store  *database.Store
	log    *slog.Logger
	// profiles 为 nil 时资料变更不做广播，仅写库。
	profiles ProfilePublisher
	// payMock 为 true 时充值订单直接入账，仅用于本地联调。
	payMock bool
	routes  map[string]handler
	limiter *userRateLimiter
	// bans 为 nil 时跳过请求级封禁检查。
	bans *banGuard
	// voice 为 nil 时语音 RPC 不可用。
	voice *voice.Service
}

// Config 是 Server 的依赖。
type Config struct {
	Signer   *meta.Signer
	Store    *database.Store
	Log      *slog.Logger
	Profiles ProfilePublisher
	PayMock  bool
	Voice    *voice.Service
}

func NewServer(cfg Config) *Server {
	log := cfg.Log
	if log == nil {
		log = slog.Default()
	}
	s := &Server{signer: cfg.Signer, store: cfg.Store, log: log, profiles: cfg.Profiles, payMock: cfg.PayMock,
		voice: cfg.Voice, limiter: newUserRateLimiter(rpcRateLimit, rpcRateWindow)}
	if cfg.Store != nil {
		s.bans = newBanGuard(cfg.Store)
	}
	s.routes = map[string]handler{
		"user_get_profile":    s.handleGetProfile,
		"user_update_profile": s.handleUpdateProfile,

		"game_history_list": s.handleHistoryList,
		"game_history_get":  s.handleHistoryGet,

		"game_history_session_list": s.handleSessionList,
		"game_history_session_get":  s.handleSessionGet,

		"competition_list":          s.handleCompetitionList,
		"competition_create":        s.handleCompetitionCreate,
		"competition_apply":         s.handleCompetitionApply,
		"competition_review":        s.handleCompetitionReview,
		"competition_leave":         s.handleCompetitionLeave,
		"competition_remove_member": s.handleCompetitionRemoveMember,
		"competition_end":           s.handleCompetitionEnd,
		"competition_detail":        s.handleCompetitionDetail,
		"competition_leaderboard":   s.handleCompetitionLeaderboard,

		"shop_wallet_get":      s.handleWallet,
		"shop_products_list":   s.handleShopProducts,
		"shop_items_list":      s.handleInventory,
		"shop_item_purchase":   s.handlePurchaseItem,
		"shop_recharge_create": s.handleRechargeCreate,
		"shop_recharge_get":    s.handleRechargeGet,
		"shop_recharge_list":   s.handleRechargeList,

		"voice_upload": s.handleVoiceUpload,
		"voice_report": s.handleVoiceReport,
	}
	return s
}

// Handler 返回挂载在 /api/v1/rpc/ 下的处理器。
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeError(w, apperr.New(apperr.CodeInvalidArgument, "method not allowed"))
			return
		}
		name := strings.TrimPrefix(r.URL.Path, "/api/v1/rpc/")
		route, ok := s.routes[name]
		if !ok || name == "" {
			writeError(w, apperr.New(apperr.CodeInvalidArgument, "unknown rpc "+name))
			return
		}
		token := bearerToken(r)
		claims, err := s.signer.Verify(token)
		if err != nil {
			writeError(w, apperr.New(apperr.CodeUnauthenticated, "access token is invalid or expired"))
			return
		}
		if !s.limiter.allow(claims.UserID) {
			w.Header().Set("Retry-After", "5")
			writeError(w, apperr.New(apperr.CodeRateLimited, "too many requests, please retry later"))
			return
		}
		if s.bans != nil {
			banned, banErr := s.bans.isBanned(r.Context(), claims.UserID)
			if banErr != nil {
				// 封禁检查失败不阻断正常请求，登录与签票入口仍以数据库为准。
				s.log.Warn("rpc ban check failed", "user_id", claims.UserID, "error", banErr)
			} else if banned {
				writeError(w, apperr.New(apperr.CodeUserBanned, "account is banned"))
				return
			}
		}

		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequestBody))
		if err != nil {
			writeError(w, apperr.New(apperr.CodeInvalidArgument, "request body too large"))
			return
		}
		resp, err := route(r.Context(), claims.UserID, body)
		if err != nil {
			s.log.Warn("rpc failed", "rpc", name, "user_id", claims.UserID, "error", err)
			writeError(w, err)
			return
		}
		payload, err := proto.Marshal(resp)
		if err != nil {
			writeError(w, apperr.Errorf(apperr.CodeInternal, "marshal response: %v", err))
			return
		}
		w.Header().Set("Content-Type", "application/x-protobuf")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload)
	})
}

// decode 解码请求体；空请求体视为空消息。
func decode(body []byte, msg proto.Message) error {
	if len(body) == 0 {
		return nil
	}
	if err := proto.Unmarshal(body, msg); err != nil {
		return apperr.New(apperr.CodeInvalidArgument, "request body is not a valid protobuf message")
	}
	return nil
}

func writeError(w http.ResponseWriter, err error) {
	code, message := apperr.CodeInternal, "internal error"
	var appErr *apperr.Error
	if errors.As(err, &appErr) {
		code, message = appErr.Code, appErr.Message
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(statusFor(code))
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]string{"code": code, "message": message},
	})
}

func statusFor(code string) int {
	switch code {
	case apperr.CodeInvalidArgument, apperr.CodeShopInsufficientDiamonds:
		return http.StatusBadRequest
	case apperr.CodeUnauthenticated:
		return http.StatusUnauthorized
	case apperr.CodePermissionDenied, apperr.CodeUserBanned,
		apperr.CodeCompetitionForbidden, apperr.CodeCompetitionMemberRequired:
		return http.StatusForbidden
	case apperr.CodeCompetitionNotFound, apperr.CodeRoundNotFound,
		apperr.CodeShopProductNotFound, apperr.CodeShopOrderNotFound:
		return http.StatusNotFound
	case apperr.CodePaymentOrderState:
		return http.StatusConflict
	case apperr.CodePaymentConfigMissing, apperr.CodePaymentUnavailable:
		return http.StatusServiceUnavailable
	case apperr.CodeRateLimited:
		return http.StatusTooManyRequests
	default:
		return http.StatusInternalServerError
	}
}

func bearerToken(r *http.Request) string {
	header := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(header) > 7 && strings.EqualFold(header[:7], "bearer ") {
		return strings.TrimSpace(header[7:])
	}
	return ""
}

// userRateLimiter 是按 user_id 的固定窗口限流器。
type userRateLimiter struct {
	mu      sync.Mutex
	limit   int
	window  time.Duration
	entries map[string]userRateEntry
}

type userRateEntry struct {
	count   int
	resetAt time.Time
}

func newUserRateLimiter(limit int, window time.Duration) *userRateLimiter {
	return &userRateLimiter{limit: limit, window: window, entries: make(map[string]userRateEntry)}
}

func (l *userRateLimiter) allow(userID string) bool {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.entries) > 4096 {
		for key, entry := range l.entries {
			if now.After(entry.resetAt) {
				delete(l.entries, key)
			}
		}
	}
	entry, ok := l.entries[userID]
	if !ok || now.After(entry.resetAt) {
		l.entries[userID] = userRateEntry{count: 1, resetAt: now.Add(l.window)}
		return true
	}
	if entry.count >= l.limit {
		return false
	}
	entry.count++
	l.entries[userID] = entry
	return true
}
