// Package admin 提供运维管理后台：实时看板、用户、牌局与充值查询。
package admin

import (
	"context"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/muque777777/daer_code/internal/media"
	"github.com/muque777777/daer_code/internal/metrics"
	"github.com/muque777777/daer_code/internal/room"
	"github.com/muque777777/daer_code/pkg/database"
)

//go:embed index.html
var assets embed.FS

// RoomSource 提供本节点房间视图；由 room.Manager 实现。
type RoomSource interface {
	SnapshotRooms() []room.RoomView
	CountRooms() int
	RoomOf(userID string) string
}

// Store 是管理后台使用的只读查询接口；由 database.Store 实现。
type Store interface {
	GetUser(ctx context.Context, userID string) (database.User, error)
	SearchUsersPage(ctx context.Context, keyword string, page, pageSize int) ([]database.User, int, error)
	ListAdminRoundsPage(ctx context.Context, filter database.AdminRoundFilter) ([]database.AdminRoundSummary, int, error)
	GetAdminRound(ctx context.Context, roundID string) (*database.AdminRoundDetail, error)
	ListAdminSessionsPage(ctx context.Context, filter database.AdminSessionFilter) ([]database.AdminSessionSummary, int, error)
	GetAdminSession(ctx context.Context, sessionID string) (*database.AdminSessionDetail, error)
	// ListAntiCheatEvents 返回最近的风控提示记录。
	ListAntiCheatEvents(ctx context.Context, minScore, limit int) ([]database.AntiCheatEvent, error)
}

// MetricsStore 持久化并查询时序指标。
type MetricsStore interface {
	RecordMetricSample(ctx context.Context, at time.Time, onlineUsers, lobbyUsers, roomUsers, rooms int, framesTotal uint64) error
	QueryMetricSeries(ctx context.Context, granularity time.Duration, from, to time.Time) ([]database.MetricPoint, error)
	DeleteMetricBucketsBefore(ctx context.Context, cutoff time.Time) (int64, error)
}

// BillingStore 提供充值趋势与用户充值消费查询。
type BillingStore interface {
	RechargeTrend(ctx context.Context, from, to time.Time, bucket time.Duration) ([]database.RechargeTrendPoint, error)
	RechargeSummary(ctx context.Context, from, to time.Time) (database.RechargeSummary, error)
	ListRechargeOrders(ctx context.Context, filter database.RechargeOrderFilter) ([]database.AdminPaymentOrder, int, error)
	UserBillingSummary(ctx context.Context, userID string) (database.UserBillingSummary, error)
	ListUserRechargeOrders(ctx context.Context, userID string, page, pageSize int) ([]database.AdminPaymentOrder, int, error)
	ListUserConsumption(ctx context.Context, userID string, page, pageSize int) ([]database.ConsumeRow, int, error)
}

// ModerationStore 提供账号封禁写入与审计查询；由 database.Store 实现。
type ModerationStore interface {
	BanUser(ctx context.Context, userID, reason, operator, sourceIP string, until *time.Time) (database.User, error)
	UnbanUser(ctx context.Context, userID, reason, operator, sourceIP string) (database.User, error)
	ListUserBans(ctx context.Context, userID string, page, pageSize int) ([]database.UserBanRecord, int, error)
}

// BanPublisher 广播封禁事件；由 pkg/cache.BanNotifier 实现。
type BanPublisher interface {
	PublishBan(ctx context.Context, userID, reason string, until *time.Time) error
}

// VoiceStore 提供语音元数据审计查询；由 database.Store 实现。
type VoiceStore interface {
	ListVoiceMessages(ctx context.Context, status string, limit, offset int) ([]database.VoiceMessage, int, error)
	GetVoiceMessage(ctx context.Context, id string) (database.VoiceMessage, error)
}

// SessionView 是在线会话的展示字段；节点后台返回，聚合后台合并去重。
type SessionView struct {
	UserID      string    `json:"user_id"`
	Nickname    string    `json:"nickname"`
	SessionID   string    `json:"session_id"`
	RoomID      string    `json:"room_id"`
	ConnectedAt time.Time `json:"connected_at"`
	LastSeenAt  time.Time `json:"last_seen_at"`
}

// Config 是管理后台的启动参数。
type Config struct {
	// Token 是唯一的管理凭证，请求需携带 Authorization: Bearer <token>。
	Token        string
	Store        Store
	Rooms        RoomSource
	Metrics      *metrics.Registry
	MetricsStore MetricsStore
	BillingStore BillingStore
	Moderation   ModerationStore
	Bans         BanPublisher
	VoiceStore   VoiceStore
	// Media 提供素材上传与管理；仅聚合后台配置。
	Media *media.Service
	// TestConfig 提供测试比赛与测试房发牌配置；为空时关闭预设手牌接口。
	TestConfig TestConfigStore
	// Presets 提供预设手牌与开局牌堆读写；为空时关闭预设手牌接口。
	Presets PresetStore
	// Snapshots 读取房间快照，用于按房间查看当前局；为空时该字段不可用。
	Snapshots SnapshotLoader
	// Sessions 返回本节点在线会话；无网关的进程返回空。
	Sessions func() []SessionView
	Log      *slog.Logger
}

// Server 是管理后台 HTTP 服务。
type Server struct {
	cfg      Config
	index    []byte
	requests atomic.Uint64
	// limiter 对 /api/* 做每 IP 限流，防止绕过 nginx 直连聚合端口刷接口。
	limiter *ipRateLimiter
}

func New(cfg Config) (*Server, error) {
	if strings.TrimSpace(cfg.Token) == "" {
		return nil, errors.New("admin token is required")
	}
	if cfg.Store == nil {
		return nil, errors.New("admin store is required")
	}
	if cfg.Rooms == nil {
		cfg.Rooms = nopRoomSource{}
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	index, err := assets.ReadFile("index.html")
	if err != nil {
		return nil, err
	}
	return &Server{cfg: cfg, index: index, limiter: newIPRateLimiter(adminAPIRateLimit, time.Second)}, nil
}

// nopRoomSource 用于没有本地房间的进程（如纯路由 gateway、聚合 admin）。
type nopRoomSource struct{}

func (nopRoomSource) SnapshotRooms() []room.RoomView { return nil }
func (nopRoomSource) CountRooms() int                { return 0 }
func (nopRoomSource) RoomOf(string) string           { return "" }

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", s.handleIndex)
	mux.HandleFunc("GET /api/stats", s.auth(s.handleStats))
	mux.HandleFunc("GET /api/rooms", s.auth(s.handleRooms))
	mux.HandleFunc("GET /api/sessions", s.auth(s.handleSessions))
	mux.HandleFunc("GET /api/anti-cheat/events", s.auth(withQueryTimeout(s.handleAntiCheatEvents)))
	mux.HandleFunc("GET /api/voices", s.auth(withQueryTimeout(s.handleVoices)))
	mux.HandleFunc("GET /api/voices/{id}", s.auth(withQueryTimeout(s.handleVoiceDetail)))
	mux.HandleFunc("GET /api/users", s.auth(withQueryTimeout(s.handleUsers)))
	mux.HandleFunc("GET /api/users/{id}", s.auth(withQueryTimeout(s.handleUserDetail)))
	mux.HandleFunc("GET /api/users/{id}/billing", s.auth(withQueryTimeout(s.handleUserBilling)))
	mux.HandleFunc("GET /api/users/{id}/bans", s.auth(withQueryTimeout(s.handleUserBans)))
	mux.HandleFunc("POST /api/users/{id}/ban", s.auth(withQueryTimeout(s.handleBanUser)))
	mux.HandleFunc("POST /api/users/{id}/unban", s.auth(withQueryTimeout(s.handleUnbanUser)))
	mux.HandleFunc("GET /api/rounds", s.auth(withQueryTimeout(s.handleRounds)))
	mux.HandleFunc("GET /api/rounds/{id}", s.auth(withQueryTimeout(s.handleRoundDetail)))
	mux.HandleFunc("GET /api/game-sessions", s.auth(withQueryTimeout(s.handleGameSessions)))
	mux.HandleFunc("GET /api/game-sessions/{id}", s.auth(withQueryTimeout(s.handleGameSessionDetail)))
	mux.HandleFunc("GET /api/timeseries", s.auth(withQueryTimeout(s.handleTimeseries)))
	mux.HandleFunc("GET /api/recharge/trend", s.auth(withQueryTimeout(s.handleRechargeTrend)))
	mux.HandleFunc("GET /api/recharge/orders", s.auth(withQueryTimeout(s.handleRechargeOrders)))
	mux.HandleFunc("POST /api/media", s.auth(s.handleMediaUpload))
	mux.HandleFunc("GET /api/media", s.auth(withQueryTimeout(s.handleMediaList)))
	mux.HandleFunc("GET /api/media/{id}", s.auth(withQueryTimeout(s.handleMediaDetail)))
	mux.HandleFunc("GET /api/media/{id}/content", s.handleMediaContent)
	mux.HandleFunc("DELETE /api/media/{id}", s.auth(s.handleMediaDelete))
	mux.HandleFunc("GET /media/{id}", s.handlePublicMedia)
	s.registerTestDealRoutes(mux)
	return mux
}

// adminQueryTimeout 是管理端数据库查询的硬超时，避免慢查询长期占用生产连接。
const adminQueryTimeout = 3 * time.Second

func withQueryTimeout(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), adminQueryTimeout)
		defer cancel()
		next(w, r.WithContext(ctx))
	}
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(s.index)
}

type statsResponse struct {
	metrics.Snapshot
	// LobbyUsers 是已握手但未进入房间的在线人数。
	LobbyUsers int `json:"lobby_users"`
	// RoomUsers 是当前绑定房间（等待/对局/局间）的在线人数。
	RoomUsers          int    `json:"room_users"`
	AdminRequestsTotal uint64 `json:"admin_requests_total"`
}

func (s *Server) handleStats(w http.ResponseWriter, _ *http.Request) {
	snapshot := metrics.Snapshot{
		Time:       time.Now(),
		Goroutines: runtime.NumGoroutine(),
		Rooms:      s.cfg.Rooms.CountRooms(),
	}
	if s.cfg.Metrics != nil {
		snapshot = s.cfg.Metrics.Snapshot(s.cfg.Rooms.CountRooms())
	}
	lobbyUsers, roomUsers := 0, 0
	if s.cfg.Sessions != nil {
		for _, session := range s.cfg.Sessions() {
			if session.RoomID == "" {
				lobbyUsers++
			} else {
				roomUsers++
			}
		}
	}
	writeJSON(w, http.StatusOK, statsResponse{
		Snapshot:           snapshot,
		LobbyUsers:         lobbyUsers,
		RoomUsers:          roomUsers,
		AdminRequestsTotal: s.requests.Load(),
	})
}

func (s *Server) handleRooms(w http.ResponseWriter, r *http.Request) {
	views := s.cfg.Rooms.SnapshotRooms()
	views = filterRooms(views, r.URL.Query().Get("status"), r.URL.Query().Get("q"))
	sort.Slice(views, func(i, j int) bool { return views[i].RoomID < views[j].RoomID })
	if r.URL.Query().Get("all") == "1" {
		writeJSON(w, http.StatusOK, map[string]any{
			"rooms": views,
			"total": len(views),
		})
		return
	}
	page, pageSize := pageQuery(r)
	items, total := paginate(views, page, pageSize)
	writeJSON(w, http.StatusOK, map[string]any{
		"rooms":     items,
		"total":     total,
		"page":      page,
		"page_size": pageSize,
	})
}

func (s *Server) handleSessions(w http.ResponseWriter, _ *http.Request) {
	sessions := []SessionView{}
	if s.cfg.Sessions != nil {
		sessions = s.cfg.Sessions()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"sessions": sessions,
		"time":     time.Now(),
	})
}

func (s *Server) handleUsers(w http.ResponseWriter, r *http.Request) {
	page, pageSize := pageQuery(r)
	users, total, err := s.cfg.Store.SearchUsersPage(r.Context(), r.URL.Query().Get("q"), page, pageSize)
	if err != nil {
		s.logError("search users", err)
		writeError(w, http.StatusInternalServerError, "query failed")
		return
	}
	if users == nil {
		users = []database.User{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"users":     users,
		"total":     total,
		"page":      page,
		"page_size": pageSize,
	})
}

func (s *Server) handleUserDetail(w http.ResponseWriter, r *http.Request) {
	userID := r.PathValue("id")
	user, err := s.cfg.Store.GetUser(r.Context(), userID)
	if errors.Is(err, database.ErrUserNotFound) {
		writeError(w, http.StatusNotFound, "user not found")
		return
	}
	if err != nil {
		s.logError("get user", err)
		writeError(w, http.StatusInternalServerError, "query failed")
		return
	}
	rounds, _, err := s.cfg.Store.ListAdminRoundsPage(r.Context(), database.AdminRoundFilter{
		UserID:   userID,
		Page:     1,
		PageSize: 10,
	})
	if err != nil {
		s.logError("list user rounds", err)
		writeError(w, http.StatusInternalServerError, "query failed")
		return
	}
	if rounds == nil {
		rounds = []database.AdminRoundSummary{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"user":    user,
		"room_id": s.cfg.Rooms.RoomOf(userID),
		"rounds":  rounds,
	})
}

// 封禁参数上限：原因 200 字，时长 10 年，操作人 64 字。
const (
	maxBanReasonRunes   = 200
	maxBanOperatorRunes = 64
	maxBanDuration      = 10 * 365 * 24 * time.Hour
)

type banRequest struct {
	Reason          string `json:"reason"`
	DurationSeconds int64  `json:"duration_seconds"`
	Operator        string `json:"operator"`
}

// handleBanUser 封禁账号并广播踢下线；duration_seconds 为 0 表示永久封禁。
func (s *Server) handleBanUser(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Moderation == nil {
		writeError(w, http.StatusServiceUnavailable, "moderation store unavailable")
		return
	}
	userID := strings.TrimSpace(r.PathValue("id"))
	if userID == "" {
		writeError(w, http.StatusBadRequest, "user id is required")
		return
	}
	var req banRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		writeError(w, http.StatusBadRequest, "reason is required")
		return
	}
	if utf8.RuneCountInString(reason) > maxBanReasonRunes {
		writeError(w, http.StatusBadRequest, "reason is too long")
		return
	}
	if req.DurationSeconds < 0 || req.DurationSeconds > int64(maxBanDuration/time.Second) {
		writeError(w, http.StatusBadRequest, "duration is out of range")
		return
	}
	operator := strings.TrimSpace(req.Operator)
	if operator == "" {
		operator = "admin"
	}
	if utf8.RuneCountInString(operator) > maxBanOperatorRunes {
		writeError(w, http.StatusBadRequest, "operator is too long")
		return
	}
	var until *time.Time
	if req.DurationSeconds > 0 {
		expiresAt := time.Now().Add(time.Duration(req.DurationSeconds) * time.Second)
		until = &expiresAt
	}

	user, err := s.cfg.Moderation.BanUser(r.Context(), userID, reason, operator, clientIP(r), until)
	if errors.Is(err, database.ErrUserNotFound) {
		writeError(w, http.StatusNotFound, "user not found")
		return
	}
	if err != nil {
		s.logError("ban user", err)
		writeError(w, http.StatusInternalServerError, "ban failed")
		return
	}
	s.publishBan(userID, reason, until)
	writeJSON(w, http.StatusOK, map[string]any{"user": user})
}

// handleUnbanUser 解除封禁；解封不恢复已撤销的刷新令牌，用户需重新登录。
func (s *Server) handleUnbanUser(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Moderation == nil {
		writeError(w, http.StatusServiceUnavailable, "moderation store unavailable")
		return
	}
	userID := strings.TrimSpace(r.PathValue("id"))
	if userID == "" {
		writeError(w, http.StatusBadRequest, "user id is required")
		return
	}
	var req banRequest
	if r.ContentLength > 0 {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid request body")
			return
		}
	}
	reason := strings.TrimSpace(req.Reason)
	if utf8.RuneCountInString(reason) > maxBanReasonRunes {
		writeError(w, http.StatusBadRequest, "reason is too long")
		return
	}
	operator := strings.TrimSpace(req.Operator)
	if operator == "" {
		operator = "admin"
	}
	if utf8.RuneCountInString(operator) > maxBanOperatorRunes {
		writeError(w, http.StatusBadRequest, "operator is too long")
		return
	}

	user, err := s.cfg.Moderation.UnbanUser(r.Context(), userID, reason, operator, clientIP(r))
	if errors.Is(err, database.ErrUserNotFound) {
		writeError(w, http.StatusNotFound, "user not found")
		return
	}
	if err != nil {
		s.logError("unban user", err)
		writeError(w, http.StatusInternalServerError, "unban failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": user})
}

// handleUserBans 返回某个用户的封禁/解封审计记录。
func (s *Server) handleUserBans(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Moderation == nil {
		writeError(w, http.StatusServiceUnavailable, "moderation store unavailable")
		return
	}
	page, pageSize := pageQuery(r)
	records, total, err := s.cfg.Moderation.ListUserBans(r.Context(), r.PathValue("id"), page, pageSize)
	if err != nil {
		s.logError("list user bans", err)
		writeError(w, http.StatusInternalServerError, "query failed")
		return
	}
	if records == nil {
		records = []database.UserBanRecord{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"bans":      records,
		"total":     total,
		"page":      page,
		"page_size": pageSize,
	})
}

// publishBan 尽力广播封禁事件；Redis 故障不影响数据库封禁结果。
func (s *Server) publishBan(userID, reason string, until *time.Time) {
	if s.cfg.Bans == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := s.cfg.Bans.PublishBan(ctx, userID, reason, until); err != nil {
		s.cfg.Log.Warn("publish ban notice failed", "user_id", userID, "error", err)
	}
}

func (s *Server) handleUserBilling(w http.ResponseWriter, r *http.Request) {
	if s.cfg.BillingStore == nil {
		writeError(w, http.StatusServiceUnavailable, "billing store unavailable")
		return
	}
	userID := r.PathValue("id")
	kind := strings.TrimSpace(r.URL.Query().Get("type"))
	if kind == "" {
		kind = "recharge"
	}
	page, pageSize := pageQuery(r)
	summary, err := s.cfg.BillingStore.UserBillingSummary(r.Context(), userID)
	if err != nil {
		s.logError("user billing summary", err)
		writeError(w, http.StatusInternalServerError, "query failed")
		return
	}

	var items any
	var total int
	switch kind {
	case "consume":
		rows, count, listErr := s.cfg.BillingStore.ListUserConsumption(r.Context(), userID, page, pageSize)
		if listErr != nil {
			s.logError("list user consumption", listErr)
			writeError(w, http.StatusInternalServerError, "query failed")
			return
		}
		if rows == nil {
			rows = []database.ConsumeRow{}
		}
		items, total = rows, count
	default:
		kind = "recharge"
		rows, count, listErr := s.cfg.BillingStore.ListUserRechargeOrders(r.Context(), userID, page, pageSize)
		if listErr != nil {
			s.logError("list user recharge orders", listErr)
			writeError(w, http.StatusInternalServerError, "query failed")
			return
		}
		if rows == nil {
			rows = []database.AdminPaymentOrder{}
		}
		items, total = rows, count
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"user_id":   userID,
		"type":      kind,
		"summary":   summary,
		"items":     items,
		"total":     total,
		"page":      page,
		"page_size": pageSize,
	})
}

func (s *Server) handleRounds(w http.ResponseWriter, r *http.Request) {
	page, pageSize := pageQuery(r)
	filter := database.AdminRoundFilter{
		UserID:   r.URL.Query().Get("user_id"),
		RoomID:   r.URL.Query().Get("room_id"),
		GameMode: r.URL.Query().Get("game_mode"),
		Reason:   r.URL.Query().Get("reason"),
		From:     timeQuery(r, "from"),
		To:       timeQuery(r, "to"),
		Page:     page,
		PageSize: pageSize,
	}
	rounds, total, err := s.cfg.Store.ListAdminRoundsPage(r.Context(), filter)
	if err != nil {
		s.logError("list rounds", err)
		writeError(w, http.StatusInternalServerError, "query failed")
		return
	}
	if rounds == nil {
		rounds = []database.AdminRoundSummary{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"rounds":    rounds,
		"total":     total,
		"page":      page,
		"page_size": pageSize,
	})
}

func (s *Server) handleRoundDetail(w http.ResponseWriter, r *http.Request) {
	detail, err := s.cfg.Store.GetAdminRound(r.Context(), r.PathValue("id"))
	if errors.Is(err, database.ErrNotFound) {
		writeError(w, http.StatusNotFound, "round not found")
		return
	}
	if err != nil {
		s.logError("get round", err)
		writeError(w, http.StatusInternalServerError, "query failed")
		return
	}
	if deal := s.roundDealOf(r.Context(), detail.RoundID); deal != nil {
		writeJSON(w, http.StatusOK, struct {
			*database.AdminRoundDetail
			Deal *roundDealView `json:"deal,omitempty"`
		}{detail, deal})
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *Server) handleGameSessions(w http.ResponseWriter, r *http.Request) {
	page, pageSize := pageQuery(r)
	filter := database.AdminSessionFilter{
		UserID:    r.URL.Query().Get("user_id"),
		RoomID:    r.URL.Query().Get("room_id"),
		GameMode:  r.URL.Query().Get("game_mode"),
		EndReason: r.URL.Query().Get("end_reason"),
		From:      timeQuery(r, "from"),
		To:        timeQuery(r, "to"),
		Page:      page,
		PageSize:  pageSize,
	}
	sessions, total, err := s.cfg.Store.ListAdminSessionsPage(r.Context(), filter)
	if err != nil {
		s.logError("list game sessions", err)
		writeError(w, http.StatusInternalServerError, "query failed")
		return
	}
	if sessions == nil {
		sessions = []database.AdminSessionSummary{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"sessions":  sessions,
		"total":     total,
		"page":      page,
		"page_size": pageSize,
	})
}

func (s *Server) handleGameSessionDetail(w http.ResponseWriter, r *http.Request) {
	detail, err := s.cfg.Store.GetAdminSession(r.Context(), r.PathValue("id"))
	if errors.Is(err, database.ErrNotFound) {
		writeError(w, http.StatusNotFound, "session not found")
		return
	}
	if err != nil {
		s.logError("get game session", err)
		writeError(w, http.StatusInternalServerError, "query failed")
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *Server) handleTimeseries(w http.ResponseWriter, r *http.Request) {
	if s.cfg.MetricsStore == nil {
		writeError(w, http.StatusServiceUnavailable, "metrics store unavailable")
		return
	}
	granularity, window, ok := granularityQuery(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid granularity")
		return
	}
	from, to := rangeQuery(r, window, metricMaxBack)
	points, err := s.cfg.MetricsStore.QueryMetricSeries(r.Context(), granularity, from, to)
	if err != nil {
		s.logError("query timeseries", err)
		writeError(w, http.StatusInternalServerError, "query failed")
		return
	}
	if points == nil {
		points = []database.MetricPoint{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"granularity": r.URL.Query().Get("granularity"),
		"from":        from,
		"to":          to,
		"points":      points,
	})
}

func (s *Server) handleRechargeTrend(w http.ResponseWriter, r *http.Request) {
	if s.cfg.BillingStore == nil {
		writeError(w, http.StatusServiceUnavailable, "billing store unavailable")
		return
	}
	granularity, window, ok := granularityQuery(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid granularity")
		return
	}
	// 充值订单不受指标 7 天保留期限制，自定义区间不做跨度截断。
	from, to := rangeQuery(r, window, 0)
	points, err := s.cfg.BillingStore.RechargeTrend(r.Context(), from, to, granularity)
	if err != nil {
		s.logError("query recharge trend", err)
		writeError(w, http.StatusInternalServerError, "query failed")
		return
	}
	summary, err := s.cfg.BillingStore.RechargeSummary(r.Context(), from, to)
	if err != nil {
		s.logError("summarize recharge", err)
		writeError(w, http.StatusInternalServerError, "query failed")
		return
	}
	if points == nil {
		points = []database.RechargeTrendPoint{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"granularity": r.URL.Query().Get("granularity"),
		"from":        from,
		"to":          to,
		"summary":     summary,
		"points":      points,
	})
}

func (s *Server) handleRechargeOrders(w http.ResponseWriter, r *http.Request) {
	if s.cfg.BillingStore == nil {
		writeError(w, http.StatusServiceUnavailable, "billing store unavailable")
		return
	}
	page, pageSize := pageQuery(r)
	orders, total, err := s.cfg.BillingStore.ListRechargeOrders(r.Context(), database.RechargeOrderFilter{
		Query:    r.URL.Query().Get("q"),
		Status:   r.URL.Query().Get("status"),
		From:     timeQuery(r, "from"),
		To:       timeQuery(r, "to"),
		Page:     page,
		PageSize: pageSize,
	})
	if err != nil {
		s.logError("list recharge orders", err)
		writeError(w, http.StatusInternalServerError, "query failed")
		return
	}
	if orders == nil {
		orders = []database.AdminPaymentOrder{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"orders":    orders,
		"total":     total,
		"page":      page,
		"page_size": pageSize,
	})
}

func (s *Server) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.requests.Add(1)
		if !s.limiter.allow(clientIP(r)) {
			writeError(w, http.StatusTooManyRequests, "too many requests")
			return
		}
		token := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		if token == "" || subtle.ConstantTimeCompare([]byte(token), []byte(s.cfg.Token)) != 1 {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		next(w, r)
	}
}

// adminAPIRateLimit 是聚合后台每 IP 每秒的请求上限；正常后台轮询约 1~2 r/s。
const adminAPIRateLimit = 30

// clientIP 提取对端 IP，供限流使用。
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// ipRateLimiter 是固定窗口限流器，防止绕过 nginx 的直连刷量。
type ipRateLimiter struct {
	mu      sync.Mutex
	limit   int
	window  time.Duration
	entries map[string]ipRateEntry
}

type ipRateEntry struct {
	start time.Time
	count int
}

func newIPRateLimiter(limit int, window time.Duration) *ipRateLimiter {
	return &ipRateLimiter{limit: limit, window: window, entries: make(map[string]ipRateEntry)}
}

func (l *ipRateLimiter) allow(ip string) bool {
	if ip == "" {
		return true
	}
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	entry, ok := l.entries[ip]
	if !ok || now.Sub(entry.start) >= l.window {
		entry = ipRateEntry{start: now}
	}
	entry.count++
	l.entries[ip] = entry
	if len(l.entries) > 4096 {
		for key, value := range l.entries {
			if now.Sub(value.start) >= l.window {
				delete(l.entries, key)
			}
		}
	}
	return entry.count <= l.limit
}

func (s *Server) logError(action string, err error) {
	s.cfg.Log.Error("admin "+action+" failed", "error", err)
}

func intQuery(r *http.Request, key string, fallback int) int {
	raw := r.URL.Query().Get(key)
	if raw == "" {
		return fallback
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	return value
}

// pageQuery 解析统一分页参数：page 从 1 开始，page_size 默认 20、上限 100。
func pageQuery(r *http.Request) (int, int) {
	page := intQuery(r, "page", 1)
	pageSize := intQuery(r, "page_size", 20)
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}
	return page, pageSize
}

func timeQuery(r *http.Request, key string) time.Time {
	raw := strings.TrimSpace(r.URL.Query().Get(key))
	if raw == "" {
		return time.Time{}
	}
	value, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}
	}
	return value
}

// granularityQuery 解析采样期并返回默认时间窗口。
func granularityQuery(r *http.Request) (time.Duration, time.Duration, bool) {
	switch strings.TrimSpace(r.URL.Query().Get("granularity")) {
	case "", "5m":
		return 5 * time.Minute, 6 * time.Hour, true
	case "1m":
		return time.Minute, time.Hour, true
	case "30m":
		return 30 * time.Minute, 24 * time.Hour, true
	case "1h":
		return time.Hour, 3 * 24 * time.Hour, true
	case "1d":
		return 24 * time.Hour, 7 * 24 * time.Hour, true
	default:
		return 0, 0, false
	}
}

// metricMaxBack 是指标桶的最大回溯跨度；充值等业务数据不受此限制。
const metricMaxBack = 7 * 24 * time.Hour

// rangeQuery 未显式指定时使用采样期对应的默认窗口；maxBack > 0 时限制区间最大跨度。
func rangeQuery(r *http.Request, window, maxBack time.Duration) (time.Time, time.Time) {
	from := timeQuery(r, "from")
	to := timeQuery(r, "to")
	if to.IsZero() {
		to = time.Now()
	}
	if from.IsZero() {
		from = to.Add(-window)
	}
	if from.After(to) {
		from = to.Add(-window)
	}
	if maxBack > 0 && to.Sub(from) > maxBack {
		from = to.Add(-maxBack)
	}
	return from, to
}

func filterRooms(views []room.RoomView, status, query string) []room.RoomView {
	status = strings.TrimSpace(status)
	query = strings.ToLower(strings.TrimSpace(query))
	result := make([]room.RoomView, 0, len(views))
	for _, view := range views {
		if status != "" && view.Status != status {
			continue
		}
		if query != "" {
			roomID := strings.ToLower(view.RoomID)
			ownerID := strings.ToLower(view.OwnerID)
			if !strings.Contains(roomID, query) && !strings.Contains(ownerID, query) {
				continue
			}
		}
		result = append(result, view)
	}
	return result
}

func paginate[T any](items []T, page, pageSize int) ([]T, int) {
	total := len(items)
	start := (page - 1) * pageSize
	if start >= total {
		return []T{}, total
	}
	end := start + pageSize
	if end > total {
		end = total
	}
	return items[start:end], total
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}
