package meta

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/muque777777/daer_code/internal/apperr"
)

const (
	maxRequestBody = 64 << 10

	// authRateLimit 按 (客户端 IP, device_id) 限制单个设备的登录频率；
	// authIPRateLimit 是同一 IP 的总量上限，避免随机 device_id 绕过限制。
	authRateLimit     = 10
	authIPRateLimit   = 120
	wsTicketRateLimit = 60
	authRateWindow    = time.Minute
	retryAfterSecond  = 5
)

// Server 是 Meta 服务的 HTTP 入口。
type Server struct {
	svc       *Service
	log       *slog.Logger
	limiter   *ipLimiter
	ipLimiter *ipLimiter
	// ticketLimiter 单独限制 ws-ticket 签发频率，避免短时间刷取大量票据。
	ticketLimiter *ipLimiter
	handler       http.Handler
}

func NewServer(svc *Service, log *slog.Logger) *Server {
	if log == nil {
		log = slog.Default()
	}
	s := &Server{
		svc:           svc,
		log:           log,
		limiter:       newIPLimiter(authRateLimit, authRateWindow),
		ipLimiter:     newIPLimiter(authIPRateLimit, authRateWindow),
		ticketLimiter: newIPLimiter(wsTicketRateLimit, authRateWindow),
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/health", s.handleHealth)
	mux.HandleFunc("POST /api/v1/auth/wechat", s.handleWechatLogin)
	mux.HandleFunc("POST /api/v1/auth/device", s.handleDeviceLogin)
	mux.HandleFunc("POST /api/v1/auth/refresh", s.handleRefresh)
	mux.HandleFunc("POST /api/v1/ws-ticket", s.handleWSTicket)

	s.handler = s.withRequestID(s.recover(s.accessLog(mux)))
	return s
}

// Handler 返回带中间件的根 handler。
func (s *Server) Handler() http.Handler { return s.handler }

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "service": "daer-meta"})
}

func (s *Server) handleWechatLogin(w http.ResponseWriter, r *http.Request) {
	if !s.allow(w, r, "wechat") {
		return
	}
	var req struct {
		Code      string `json:"code"`
		Nickname  string `json:"nickname"`
		AvatarURL string `json:"avatar_url"`
		Device    string `json:"device"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeAppError(w, err)
		return
	}

	result, err := s.svc.WechatLogin(r.Context(), WechatLoginRequest{
		Code:      req.Code,
		Nickname:  req.Nickname,
		AvatarURL: req.AvatarURL,
		Device:    req.Device,
	})
	if err != nil {
		s.log.Warn("wechat login failed",
			"req_id", requestIDFrom(r.Context()), "ip", clientIP(r), "error", err)
		writeAppError(w, err)
		return
	}
	s.log.Info("wechat login",
		"req_id", requestIDFrom(r.Context()), "user_id", result.UserID, "session_id", result.SessionID)
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleDeviceLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DeviceID string `json:"device_id"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeAppError(w, err)
		return
	}
	key := "device"
	if req.DeviceID != "" {
		key += ":" + req.DeviceID
	}
	if !s.allow(w, r, key) {
		return
	}

	result, err := s.svc.DeviceLogin(r.Context(), req.DeviceID)
	if err != nil {
		s.log.Warn("device login failed",
			"req_id", requestIDFrom(r.Context()), "ip", clientIP(r), "error", err)
		writeAppError(w, err)
		return
	}
	s.log.Info("device login",
		"req_id", requestIDFrom(r.Context()), "user_id", result.UserID, "session_id", result.SessionID)
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleRefresh(w http.ResponseWriter, r *http.Request) {
	if !s.allow(w, r, "") {
		return
	}
	var req struct {
		RefreshToken string `json:"refresh_token"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeAppError(w, err)
		return
	}

	result, err := s.svc.Refresh(r.Context(), req.RefreshToken)
	if err != nil {
		writeAppError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleWSTicket(w http.ResponseWriter, r *http.Request) {
	if !s.ticketLimiter.allow(clientIP(r), time.Now()) {
		w.Header().Set("Retry-After", strconv.Itoa(retryAfterSecond))
		writeAppError(w, apperr.New(apperr.CodeRateLimited, "too many ws tickets, please retry later"))
		return
	}
	token := bearerToken(r)
	if token == "" {
		writeAppError(w, apperr.New(apperr.CodeUnauthenticated, "Authorization: Bearer <access_token> is required"))
		return
	}
	result, err := s.svc.IssueTicket(r.Context(), token)
	if err != nil {
		writeAppError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// allow 对登录类接口限流；key 非空时按「IP + key」限流，并始终叠加 IP 总量上限。
func (s *Server) allow(w http.ResponseWriter, r *http.Request, key string) bool {
	now := time.Now()
	ip := clientIP(r)
	ok := s.ipLimiter.allow(ip, now)
	if ok && key != "" {
		ok = s.limiter.allow(ip+"|"+key, now)
	}
	if ok {
		return true
	}
	w.Header().Set("Retry-After", strconv.Itoa(retryAfterSecond))
	writeAppError(w, apperr.New(apperr.CodeRateLimited, "too many requests, please retry later"))
	return false
}

func (s *Server) recover(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				s.log.Error("panic in meta handler", "req_id", requestIDFrom(r.Context()), "path", r.URL.Path, "panic", rec)
				writeAppError(w, apperr.New(apperr.CodeInternal, "internal error"))
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func (s *Server) accessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		recorder := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(recorder, r)
		s.log.Info("http request",
			"req_id", requestIDFrom(r.Context()),
			"method", r.Method,
			"path", r.URL.Path,
			"status", recorder.status,
			"bytes", recorder.bytes,
			"ip", clientIP(r),
			"duration_ms", time.Since(start).Milliseconds(),
		)
	})
}

// requestIDKey 是请求 ID 在 context 中的键。
type requestIDKey struct{}

// withRequestID 读取或生成 X-Request-ID，回写响应头并放入 context，供日志串联。
func (s *Server) withRequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimSpace(r.Header.Get("X-Request-ID"))
		if id == "" {
			id = newRequestID()
		}
		w.Header().Set("X-Request-ID", id)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), requestIDKey{}, id)))
	})
}

func requestIDFrom(ctx context.Context) string {
	id, _ := ctx.Value(requestIDKey{}).(string)
	return id
}

func newRequestID() string {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err == nil {
		return hex.EncodeToString(buf[:])
	}
	return strconv.FormatInt(time.Now().UnixNano(), 36)
}

type statusRecorder struct {
	http.ResponseWriter
	status int
	bytes  int
}

func (r *statusRecorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	n, err := r.ResponseWriter.Write(b)
	r.bytes += n
	return n, err
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBody)
	decoder := json.NewDecoder(r.Body)
	if err := decoder.Decode(dst); err != nil {
		return apperr.New(apperr.CodeInvalidArgument, "request body must be a valid JSON object")
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeAppError(w http.ResponseWriter, err error) {
	code, message := apperr.CodeInternal, "internal error"
	var appErr *apperr.Error
	if errors.As(err, &appErr) {
		code, message = appErr.Code, appErr.Message
	}
	writeJSON(w, statusFor(code), map[string]any{
		"error": map[string]string{"code": code, "message": message},
	})
}

func statusFor(code string) int {
	switch code {
	case apperr.CodeInvalidArgument, apperr.CodeWechatCodeInvalid:
		return http.StatusBadRequest
	case apperr.CodeUnauthenticated:
		return http.StatusUnauthorized
	case apperr.CodePermissionDenied, apperr.CodeUserBanned:
		return http.StatusForbidden
	case apperr.CodeRateLimited:
		return http.StatusTooManyRequests
	case apperr.CodeWechatAPIError:
		return http.StatusBadGateway
	case apperr.CodeWechatUnavailable:
		return http.StatusServiceUnavailable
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

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// ipLimiter 是按 IP 的固定窗口限流器，仅用于保护登录接口。
type ipLimiter struct {
	mu      sync.Mutex
	limit   int
	window  time.Duration
	entries map[string]ipEntry
}

type ipEntry struct {
	start time.Time
	count int
}

func newIPLimiter(limit int, window time.Duration) *ipLimiter {
	return &ipLimiter{limit: limit, window: window, entries: make(map[string]ipEntry)}
}

func (l *ipLimiter) allow(ip string, now time.Time) bool {
	if ip == "" {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	entry, ok := l.entries[ip]
	if !ok || now.Sub(entry.start) >= l.window {
		entry = ipEntry{start: now}
	}
	entry.count++
	l.entries[ip] = entry

	// 防止 map 无限增长：超过阈值时清理过期窗口。
	if len(l.entries) > 4096 {
		for key, value := range l.entries {
			if now.Sub(value.start) >= l.window {
				delete(l.entries, key)
			}
		}
	}
	return entry.count <= l.limit
}
