package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"

	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/metrics"
	"github.com/muque777777/daer_code/internal/protocol"
	"github.com/muque777777/daer_code/internal/room"
	"github.com/muque777777/daer_code/pkg/cache"
)

// ticketProtocolPrefix 是票据走 WebSocket 子协议时的前缀，
// 票据不出现在 URL 查询串中，避免被代理与访问日志记录后重放。
const ticketProtocolPrefix = "daer-ticket."

// TicketConsumer 消费一次性 WS 票据；由 meta 的 TicketStore 实现。
type TicketConsumer interface {
	Consume(ctx context.Context, token string) (cache.Ticket, error)
}

// BanChecker 在升级前复核账号封禁状态，并定期兜底扫描在线账号。
type BanChecker interface {
	IsUserBanned(ctx context.Context, userID string) (bool, error)
	BannedUserIDs(ctx context.Context, userIDs []string) ([]string, error)
}

// banSweepInterval 是 Redis 广播失效时的兜底扫描周期。
const banSweepInterval = 30 * time.Second

// Router 把网关收到的房间/行牌指令路由到房间层；由 room.Manager 实现。
type Router interface {
	Create(ctx context.Context, conn room.Conn, req *daerapi.CreateRoomRequest) error
	Match(ctx context.Context, conn room.Conn, req *daerapi.MatchRoomRequest) error
	ChangeTable(ctx context.Context, conn room.Conn) error
	SetTrustee(ctx context.Context, conn room.Conn, req *daerapi.SetTrusteeRequest, clientMsgID string) error
	Join(ctx context.Context, conn room.Conn, roomID string, lat, lng float64, info room.JoinInfo) error
	Leave(ctx context.Context, conn room.Conn, roomID, clientMsgID string) error
	Ready(ctx context.Context, conn room.Conn, ready bool, clientMsgID string) error
	Dissolve(ctx context.Context, conn room.Conn, roomID, clientMsgID string) error
	VoteDissolve(ctx context.Context, conn room.Conn, roomID string, agree bool, clientMsgID string) error
	VoteKick(ctx context.Context, conn room.Conn, roomID, targetUserID string, agree bool, clientMsgID string) error
	LocationConfirm(ctx context.Context, conn room.Conn, clientMsgID string) error
	Resync(ctx context.Context, conn room.Conn, roomID string, epoch, lastSeq uint32) error
	// Ack 记录客户端已确认的下行 seq；不产生下行。
	Ack(conn room.Conn, epoch, seq uint32)
	Game(ctx context.Context, conn room.Conn, cmd *daerapi.GameCmd) error
	Disconnect(conn room.Conn)
}

// Server 承载 /ws 升级与连接生命周期。
type Server struct {
	cfg     Config
	tickets TicketConsumer
	router  Router
	log     *slog.Logger
	dir     *sessionDirectory
	metrics *metrics.Registry
	leases  *cache.SessionLeaseStore
	// profiles 订阅资料变更；nil 时不同步昵称，仅依赖重连签票刷新。
	profiles *cache.ProfileNotifier
	// bans 订阅全节点封禁广播；nil 时仅依赖登录与签票拦截。
	bans *cache.BanNotifier
	// banCheck 在握手前复核封禁，关闭“封禁前签发、封禁后使用”的票据窗口。
	banCheck BanChecker
}

func NewServer(cfg Config, tickets TicketConsumer, router Router, log *slog.Logger) *Server {
	if log == nil {
		log = slog.Default()
	}
	s := &Server{
		cfg:     cfg,
		tickets: tickets,
		router:  router,
		log:     log,
		dir:     newSessionDirectory(),
		metrics: metrics.New(),
	}
	// ClusterRouter 需要按 sessionID 投递跨节点下行帧。
	if binder, ok := router.(interface{ BindSessions(*sessionDirectory) }); ok {
		binder.BindSessions(s.dir)
	}
	return s
}

// Metrics 返回网关指标注册表，供管理后台读取。
func (s *Server) Metrics() *metrics.Registry { return s.metrics }

// SetSessionLease 启用跨节点单端在线；store 为 nil 时仅依赖进程内会话索引。
func (s *Server) SetSessionLease(store *cache.SessionLeaseStore) {
	s.leases = store
}

// SetProfileNotifier 启用资料变更推送；store 为 nil 时不同步在线昵称。
func (s *Server) SetProfileNotifier(store *cache.ProfileNotifier) {
	s.profiles = store
}

// SetBanNotifier 启用封禁广播；store 为 nil 时仅依赖登录与签票拦截。
func (s *Server) SetBanNotifier(store *cache.BanNotifier) {
	s.bans = store
}

// SetBanChecker 启用握手前封禁复核；checker 为 nil 时跳过该检查。
func (s *Server) SetBanChecker(checker BanChecker) {
	s.banCheck = checker
}

// SessionView 是在线会话的管理端展示字段。
type SessionView struct {
	UserID      string    `json:"user_id"`
	Nickname    string    `json:"nickname"`
	SessionID   string    `json:"session_id"`
	RoomID      string    `json:"room_id"`
	ConnectedAt time.Time `json:"connected_at"`
	LastSeenAt  time.Time `json:"last_seen_at"`
}

// Sessions 返回本网关当前在线会话快照，供节点管理接口汇总。
func (s *Server) Sessions() []SessionView {
	return s.dir.snapshot(s.router)
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/ws", s.handleWS)
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	return mux
}

// Serve 启动 HTTP 服务并在 ctx 结束后优雅关闭。
func (s *Server) Serve(ctx context.Context) error {
	if s.leases != nil && s.cfg.SingleSession {
		go s.leases.SubscribeKicks(ctx, s.cfg.NodeID, s.handleKick)
	}
	if s.profiles != nil {
		go s.profiles.Subscribe(ctx, s.handleProfileUpdate)
	}
	if s.bans != nil {
		go s.bans.SubscribeBans(ctx, s.handleBan)
	}
	if s.banCheck != nil {
		go s.runBanSweep(ctx)
	}
	server := &http.Server{
		Addr:              s.cfg.Addr,
		Handler:           s.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() {
		s.log.Info("gateway listening", "addr", s.cfg.Addr)
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case <-ctx.Done():
	case err := <-errCh:
		return err
	}

	// 退出前通知本节点会话改连其他网关，避免客户端等待 TCP 超时；
	// 短暂等待用于把 go_away 帧刷出，随后进程退出会关闭剩余连接。
	s.broadcastGoAway()
	time.Sleep(500 * time.Millisecond)

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return server.Shutdown(shutdownCtx)
}

// broadcastGoAway 向本节点全部在线会话发送 go_away，提示客户端尽快重连其他实例。
func (s *Server) broadcastGoAway() {
	sessions := s.dir.all()
	if len(sessions) == 0 {
		return
	}
	s.log.Info("broadcast go_away before shutdown", "sessions", len(sessions))
	control := &daerapi.Control{Body: &daerapi.Control_GoAway{GoAway: &daerapi.GoAway{
		Reason:       daerapi.GoAwayReason_GO_AWAY_SHUTDOWN,
		RetryAfterMs: 300,
	}}}
	for _, sess := range sessions {
		sess.sendControl(control)
	}
}

// ticketFromRequest 优先从 Sec-WebSocket-Protocol 子协议头取票据；
// 查询串回退仅兼容非浏览器旧客户端，新客户端一律走子协议。
func ticketFromRequest(r *http.Request) string {
	for _, header := range r.Header.Values("Sec-WebSocket-Protocol") {
		for _, part := range strings.Split(header, ",") {
			if trimmed := strings.TrimSpace(part); strings.HasPrefix(trimmed, ticketProtocolPrefix) {
				return strings.TrimPrefix(trimmed, ticketProtocolPrefix)
			}
		}
	}
	return r.URL.Query().Get("ticket")
}

// clientIPFromRequest 解析客户端真实 IP：优先代理头，回退到连接地址。
// 代理头只在存在多层转发时取最左侧的非内网地址，避免客户端伪造首个值。
func clientIPFromRequest(r *http.Request) string {
	for _, header := range []string{"X-Forwarded-For", "X-Real-IP"} {
		value := r.Header.Get(header)
		if value == "" {
			continue
		}
		for _, part := range strings.Split(value, ",") {
			ip := strings.TrimSpace(part)
			if ip == "" {
				continue
			}
			if host, _, err := net.SplitHostPort(ip); err == nil {
				ip = host
			}
			if net.ParseIP(ip) != nil {
				return ip
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ticketID := ticketFromRequest(r)
	if ticketID == "" {
		writeJSONError(w, http.StatusUnauthorized, "missing ticket")
		return
	}
	ticket, err := s.tickets.Consume(r.Context(), ticketID)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, "invalid or expired ticket")
		return
	}
	if s.banCheck != nil {
		if banned, checkErr := s.banCheck.IsUserBanned(r.Context(), ticket.UserID); checkErr == nil && banned {
			writeJSONError(w, http.StatusForbidden, "account banned")
			return
		}
	}

	opts := &websocket.AcceptOptions{
		InsecureSkipVerify: s.cfg.AllowAllOrigins,
		CompressionMode:    websocket.CompressionDisabled,
	}
	if !s.cfg.AllowAllOrigins {
		opts.OriginPatterns = s.cfg.Origins
	}
	// 客户端用子协议传票据时，回选同名子协议让握手完整通过。
	if strings.Contains(r.Header.Get("Sec-WebSocket-Protocol"), ticketProtocolPrefix) {
		opts.Subprotocols = []string{ticketProtocolPrefix + ticketID}
	}
	conn, err := websocket.Accept(w, r, opts)
	if err != nil {
		s.log.Warn("websocket accept failed", "user_id", ticket.UserID, "error", err)
		return
	}
	conn.SetReadLimit(protocol.MaxFrameSize + 1024)

	sess := newSession(conn, ticket, s.cfg, s.router, s.dir, s.leases, s.log, s.metrics)
	sess.setClientIP(clientIPFromRequest(r))
	started := time.Now()
	s.log.Info("websocket session opened",
		"user_id", ticket.UserID, "session_id", ticket.SessionID, "conn_id", sess.connID)
	sess.serve(r.Context())
	s.log.Info("websocket session closed",
		"user_id", ticket.UserID, "session_id", ticket.SessionID, "conn_id", sess.connID,
		"duration_ms", time.Since(started).Milliseconds())
}

// handleKick 处理其他节点发来的踢人通知；优先按连接级 ID 定位，只关闭属于同一用户的连接。
func (s *Server) handleKick(notice cache.KickNotice) {
	var sess *Session
	if notice.ConnID != "" {
		sess = s.dir.getConn(notice.ConnID)
	}
	if sess == nil {
		sess = s.dir.get(notice.SessionID)
	}
	if sess == nil || sess.userID != notice.UserID {
		return
	}
	s.log.Info("kick session", "session_id", notice.SessionID, "conn_id", notice.ConnID, "code", notice.Code)
	code := websocket.StatusCode(notice.Code)
	if code < 4000 || code > 4999 {
		code = closeCodeSessionReplaced
	}
	reason := notice.Reason
	if reason == "" {
		reason = "session replaced"
	}
	go sess.kick(code, reason)
}

// runBanSweep 定期回源数据库，兜底 Redis 广播丢失或不可用的情况。
func (s *Server) runBanSweep(ctx context.Context) {
	ticker := time.NewTicker(banSweepInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.sweepBanned(ctx)
		}
	}
}

func (s *Server) sweepBanned(ctx context.Context) {
	userIDs := s.dir.userIDs()
	if len(userIDs) == 0 {
		return
	}
	checkCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	banned, err := s.banCheck.BannedUserIDs(checkCtx, userIDs)
	cancel()
	if err != nil {
		s.log.Warn("ban sweep failed", "error", err)
		return
	}
	for _, userID := range banned {
		s.log.Info("ban sweep kicked session", "user_id", userID)
		s.handleBan(cache.BanNotice{UserID: userID, Reason: "periodic ban check"})
	}
}

// handleBan 处理全节点封禁广播，关闭本节点该账号的全部连接。
// 客户端收到 4003 后应停止自动重连；重新签票会被 Meta 拒绝。
func (s *Server) handleBan(notice cache.BanNotice) {
	sessions := s.dir.allByUser(notice.UserID)
	for _, sess := range sessions {
		s.log.Info("kick banned session", "user_id", notice.UserID, "conn_id", sess.connID,
			"until", notice.Until)
		go func(sess *Session) {
			// 先同步补一个错误帧，客户端可在断开前展示具体原因。
			sess.sendWireErrorNow(daerapi.ErrorCode_ERROR_CODE_ACCOUNT_BANNED, "account banned")
			sess.kick(closeCodeAccountBanned, "account banned")
		}(sess)
	}
}

// handleProfileUpdate 在资料变更后刷新本节点会话昵称，并同步到用户所在房间。
// 用户不在本节点或不在房间时静默返回，下次签票/重连会拿到最新资料。
func (s *Server) handleProfileUpdate(notice cache.ProfileNotice) {
	sess := s.dir.getByUser(notice.UserID)
	if sess == nil {
		return
	}
	sess.setNickname(notice.Nickname)
	refresher, ok := s.router.(interface {
		RefreshProfile(context.Context, string, string) error
	})
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := refresher.RefreshProfile(ctx, notice.UserID, notice.Nickname); err != nil && !errors.Is(err, room.ErrNotInRoom) {
		s.log.Warn("refresh room profile failed", "user_id", notice.UserID, "error", err)
	}
}

func writeJSONError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": message})
}
