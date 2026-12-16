package voice

import (
	"crypto/sha1"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/muque777777/daer_code/internal/apperr"
	"github.com/muque777777/daer_code/pkg/database"
)

// HTTPHandler 提供音频下载与微信审核回调两个公网入口。
// 下载地址使用 HMAC 签名鉴权，不依赖登录态，便于小程序与微信审核机器人直接拉取。
type HTTPHandler struct {
	svc *Service
	log *slog.Logger
}

func NewHTTPHandler(svc *Service, log *slog.Logger) *HTTPHandler {
	if log == nil {
		log = slog.Default()
	}
	return &HTTPHandler{svc: svc, log: log}
}

// ServeHTTP 处理 GET /api/v1/voice/media/{voice_key}?exp=..&sig=..。
func (h *HTTPHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	key := strings.TrimPrefix(r.URL.Path, "/api/v1/voice/media/")
	key = strings.TrimSuffix(key, "/")
	if key == "" || strings.Contains(key, "/") {
		http.NotFound(w, r)
		return
	}
	query := r.URL.Query()
	if !h.svc.VerifySignedURL(key, query.Get("exp"), query.Get("sig")) {
		http.Error(w, "invalid or expired signature", http.StatusForbidden)
		return
	}

	msg, err := h.svc.Get(r.Context(), key)
	if err != nil {
		h.writeAppError(w, err)
		return
	}
	switch msg.Status {
	case database.VoiceStatusRevoked, database.VoiceStatusDeleted:
		http.NotFound(w, r)
		return
	}

	if h.svc.StoreName() == "cos" {
		signed, err := h.svc.Presign(r.Context(), msg, 5*time.Minute)
		if err != nil {
			h.log.Warn("presign voice failed", "voice_key", key, "error", err)
			http.Error(w, "storage unavailable", http.StatusBadGateway)
			return
		}
		http.Redirect(w, r, signed, http.StatusFound)
		return
	}

	reader, size, err := h.svc.OpenAudio(r.Context(), msg)
	if err != nil {
		if errors.Is(err, database.ErrVoiceNotFound) {
			http.NotFound(w, r)
			return
		}
		h.log.Warn("open voice failed", "voice_key", key, "error", err)
		http.Error(w, "storage unavailable", http.StatusBadGateway)
		return
	}
	defer reader.Close()

	if msg.ContentType != "" {
		w.Header().Set("Content-Type", msg.ContentType)
	}
	w.Header().Set("Content-Length", itoa(size))
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Method == http.MethodHead {
		return
	}
	if _, err = io.Copy(w, reader); err != nil {
		h.log.Warn("stream voice failed", "voice_key", key, "error", err)
	}
}

// HandleWechatCheck 处理微信消息推送中的 wxa_media_check 审核结果。
func (h *HTTPHandler) HandleWechatCheck(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !h.verifyWechatSignature(r) {
		http.Error(w, "invalid signature", http.StatusForbidden)
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		http.Error(w, "read body failed", http.StatusBadRequest)
		return
	}
	var payload MediaCheckPayload
	if err = json.Unmarshal(body, &payload); err != nil {
		http.Error(w, "invalid payload", http.StatusBadRequest)
		return
	}
	if payload.Event != "" && payload.Event != "wxa_media_check" {
		// 忽略其他事件，返回 success 避免微信重试。
		w.WriteHeader(http.StatusOK)
		return
	}
	if err = h.svc.HandleMediaCheck(r.Context(), payload); err != nil {
		h.log.Warn("handle media check failed", "trace_id", payload.TraceID, "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("success"))
}

// verifyWechatSignature 校验微信消息推送签名；未配置 Token 时仅开发环境跳过校验，
// 生产环境必须拒绝，避免匿名伪造审核回调。
func (h *HTTPHandler) verifyWechatSignature(r *http.Request) bool {
	token := h.svc.cfg.WechatToken
	if token == "" {
		return !h.svc.cfg.Production
	}
	query := r.URL.Query()
	signature := query.Get("signature")
	timestamp := query.Get("timestamp")
	nonce := query.Get("nonce")
	if signature == "" || timestamp == "" || nonce == "" {
		return false
	}
	items := []string{token, timestamp, nonce}
	sort.Strings(items)
	sum := sha1.Sum([]byte(strings.Join(items, "")))
	return subtle.ConstantTimeCompare([]byte(hex.EncodeToString(sum[:])), []byte(signature)) == 1
}

func (h *HTTPHandler) writeAppError(w http.ResponseWriter, err error) {
	var appErr *apperr.Error
	if errors.As(err, &appErr) {
		switch appErr.Code {
		case apperr.CodeVoiceNotFound:
			http.NotFound(w, nil)
			return
		case apperr.CodePermissionDenied:
			http.Error(w, appErr.Message, http.StatusForbidden)
			return
		}
	}
	http.Error(w, "internal error", http.StatusInternalServerError)
}

func itoa(value int64) string {
	if value == 0 {
		return "0"
	}
	var buf [20]byte
	pos := len(buf)
	for value > 0 {
		pos--
		buf[pos] = byte('0' + value%10)
		value /= 10
	}
	return string(buf[pos:])
}
