package voice

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/muque777777/daer_code/internal/apperr"
	"github.com/muque777777/daer_code/pkg/database"
)

const (
	// maxDurationMS 是单条录音的最大时长，覆盖 10 秒场景并留出余量。
	maxDurationMS = 60_000
	// traceLookupAttempts 是审核回调先于 trace_id 落库时的重试次数。
	traceLookupAttempts = 3
	traceLookupDelay    = time.Second
)

// 允许上传的音频类型与扩展名。
var audioExtensions = map[string]string{
	"audio/aac":   ".aac",
	"audio/mpeg":  ".mp3",
	"audio/mp3":   ".mp3",
	"audio/amr":   ".amr",
	"audio/wav":   ".wav",
	"audio/x-wav": ".wav",
	"audio/webm":  ".webm",
	"audio/ogg":   ".ogg",
	"audio/mp4":   ".m4a",
	"audio/x-m4a": ".m4a",
}

// Repo 是语音元数据的持久化能力，由 pkg/database.Store 实现。
type Repo interface {
	InsertVoiceMessage(ctx context.Context, m database.VoiceMessage) error
	GetVoiceMessage(ctx context.Context, id string) (database.VoiceMessage, error)
	GetVoiceMessageByTrace(ctx context.Context, traceID string) (database.VoiceMessage, error)
	SetVoiceTrace(ctx context.Context, id, traceID string) error
	MarkVoiceChecked(ctx context.Context, id, status, traceID string) error
	MarkVoiceRevoked(ctx context.Context, id, reason string) error
	MarkVoiceDeleted(ctx context.Context, id string) error
	ExpiredVoiceMessages(ctx context.Context, limit int) ([]database.VoiceMessage, error)
	CountUserVoiceSince(ctx context.Context, userID string, since time.Time) (int, error)
	GetUserOpenID(ctx context.Context, userID string) (string, error)
	PurgeVoiceMessagesBefore(ctx context.Context, before time.Time) (int64, error)
}

// Checker 提交微信内容安全审核；由 internal/wechat.Client 实现。
type Checker interface {
	MediaCheckAsync(ctx context.Context, mediaURL string, mediaType int32, openID string) (string, error)
}

// RevokePublisher 广播撤回事件；由 RevokeNotifier 实现。
type RevokePublisher interface {
	Publish(ctx context.Context, notice RevokeNotice) error
}

// Service 实现录音语音的上传、播放签名、举报、审核回调与到期清理。
type Service struct {
	cfg       Config
	store     ObjectStore
	repo      Repo
	checker   Checker
	publisher RevokePublisher
	log       *slog.Logger
	now       func() time.Time
	lastPurge time.Time
}

// NewService 构造语音服务；checker 或 publisher 可以为 nil，对应能力会被跳过。
func NewService(cfg Config, store ObjectStore, repo Repo, checker Checker, publisher RevokePublisher, log *slog.Logger) *Service {
	if log == nil {
		log = slog.Default()
	}
	return &Service{
		cfg:       cfg,
		store:     store,
		repo:      repo,
		checker:   checker,
		publisher: publisher,
		log:       log,
		now:       time.Now,
	}
}

// UploadResult 是上传成功后返回给客户端的数据。
type UploadResult struct {
	VoiceKey   string    `json:"voice_key"`
	DurationMS int32     `json:"duration_ms"`
	ExpiresAt  time.Time `json:"expires_at"`
}

// Upload 校验并保存一条录音语音，随后异步提交微信审核。
func (s *Service) Upload(ctx context.Context, userID, roomID string, audio []byte, durationMS int32, contentType string) (UploadResult, error) {
	if len(audio) == 0 {
		return UploadResult{}, apperr.New(apperr.CodeInvalidArgument, "audio is required")
	}
	if int64(len(audio)) > s.cfg.MaxBytes {
		return UploadResult{}, apperr.Errorf(apperr.CodeInvalidArgument,
			"audio too large: %d > %d bytes", len(audio), s.cfg.MaxBytes)
	}
	if durationMS <= 0 || durationMS > maxDurationMS {
		return UploadResult{}, apperr.Errorf(apperr.CodeInvalidArgument,
			"invalid duration_ms %d: must be between 1 and %d", durationMS, maxDurationMS)
	}
	contentType = strings.ToLower(strings.TrimSpace(contentType))
	if contentType == "" {
		contentType = "audio/aac"
	}
	ext, ok := audioExtensions[contentType]
	if !ok {
		return UploadResult{}, apperr.Errorf(apperr.CodeInvalidArgument,
			"unsupported content_type %q", contentType)
	}
	if s.store == nil {
		return UploadResult{}, apperr.New(apperr.CodeInternal, "voice storage is not configured")
	}

	now := s.now()
	if s.cfg.MaxPerDay > 0 {
		dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
		count, err := s.repo.CountUserVoiceSince(ctx, userID, dayStart)
		if err != nil {
			return UploadResult{}, fmt.Errorf("count user voice: %w", err)
		}
		if count >= s.cfg.MaxPerDay {
			return UploadResult{}, apperr.New(apperr.CodeRateLimited, "daily voice upload limit reached")
		}
	}

	id, err := newVoiceID()
	if err != nil {
		return UploadResult{}, fmt.Errorf("generate voice id: %w", err)
	}
	msg := database.VoiceMessage{
		ID:          id,
		UserID:      userID,
		RoomID:      roomID,
		ObjectKey:   fmt.Sprintf("voice/%s/%s%s", now.Format("20060102"), id, ext),
		ContentType: contentType,
		DurationMS:  durationMS,
		SizeBytes:   len(audio),
		Status:      database.VoiceStatusPending,
		CreatedAt:   now,
		ExpiresAt:   now.Add(s.cfg.TTL),
	}

	if err = s.store.Put(ctx, msg.ObjectKey, bytes.NewReader(audio), int64(len(audio)), contentType); err != nil {
		return UploadResult{}, err
	}
	if err = s.repo.InsertVoiceMessage(ctx, msg); err != nil {
		// 元数据写入失败时删除刚上传的对象，避免产生孤儿文件。
		if delErr := s.store.Delete(context.Background(), msg.ObjectKey); delErr != nil {
			s.log.Warn("cleanup orphan voice object failed", "key", msg.ObjectKey, "error", delErr)
		}
		return UploadResult{}, err
	}

	if s.checker != nil {
		go s.submitCheck(msg)
	}
	return UploadResult{VoiceKey: msg.ID, DurationMS: durationMS, ExpiresAt: msg.ExpiresAt}, nil
}

// submitCheck 异步提交微信内容安全审核。
func (s *Service) submitCheck(msg database.VoiceMessage) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	mediaURL, err := s.checkMediaURL(ctx, msg)
	if err != nil {
		s.log.Warn("build voice check url failed", "voice_key", msg.ID, "error", err)
		return
	}
	openID, err := s.repo.GetUserOpenID(ctx, msg.UserID)
	if err != nil {
		s.log.Warn("load voice check openid failed", "user_id", msg.UserID, "error", err)
	}
	traceID, err := s.checker.MediaCheckAsync(ctx, mediaURL, 2, openID)
	if err != nil {
		s.log.Warn("submit media check failed", "voice_key", msg.ID, "error", err)
		return
	}
	if err = s.repo.SetVoiceTrace(ctx, msg.ID, traceID); err != nil {
		s.log.Warn("save voice trace failed", "voice_key", msg.ID, "error", err)
	}
}

// checkMediaURL 返回微信可以公网下载的音频地址。
func (s *Service) checkMediaURL(ctx context.Context, msg database.VoiceMessage) (string, error) {
	if s.store != nil && s.store.Name() == "cos" {
		return s.store.PresignGet(ctx, msg.ObjectKey, s.cfg.CheckTTL)
	}
	return s.SignedURL(msg.ID, s.cfg.CheckTTL), nil
}

// ValidateForRoom 在房间广播前校验 voice_key 的归属与状态。
func (s *Service) ValidateForRoom(ctx context.Context, userID, roomID, voiceKey string) error {
	msg, err := s.repo.GetVoiceMessage(ctx, voiceKey)
	if errors.Is(err, database.ErrVoiceNotFound) {
		return apperr.New(apperr.CodeVoiceNotFound, "voice message not found")
	}
	if err != nil {
		return err
	}
	if msg.UserID != userID {
		return apperr.New(apperr.CodePermissionDenied, "voice does not belong to current user")
	}
	// 语音必须绑定到当前房间：上传时强制 room_id，广播时再核对，防止跨房复用 voice_key。
	if roomID == "" || msg.RoomID != roomID {
		return apperr.New(apperr.CodePermissionDenied, "voice does not belong to current room")
	}
	switch msg.Status {
	case database.VoiceStatusRevoked, database.VoiceStatusDeleted:
		return apperr.New(apperr.CodeVoiceUnavailable, "voice is no longer available")
	}
	if !msg.ExpiresAt.After(s.now()) {
		return apperr.New(apperr.CodeVoiceUnavailable, "voice has expired")
	}
	return nil
}

// Get 按 voice_key 读取元数据。
func (s *Service) Get(ctx context.Context, voiceKey string) (database.VoiceMessage, error) {
	msg, err := s.repo.GetVoiceMessage(ctx, voiceKey)
	if errors.Is(err, database.ErrVoiceNotFound) {
		return database.VoiceMessage{}, apperr.New(apperr.CodeVoiceNotFound, "voice message not found")
	}
	return msg, err
}

// PlayURL 返回下发给客户端的播放地址。
func (s *Service) PlayURL(voiceKey string) string {
	return s.SignedURL(voiceKey, s.cfg.PlayTTL)
}

// SignedURL 生成带 exp + HMAC 签名的播放地址。
func (s *Service) SignedURL(voiceKey string, ttl time.Duration) string {
	exp := s.now().Add(ttl).Unix()
	return fmt.Sprintf("%s/api/v1/voice/media/%s?exp=%d&sig=%s",
		s.cfg.PublicBaseURL, voiceKey, exp, s.sign(voiceKey, exp))
}

// VerifySignedURL 校验播放地址的签名与有效期。
func (s *Service) VerifySignedURL(voiceKey, expRaw, sig string) bool {
	exp, err := strconv.ParseInt(expRaw, 10, 64)
	if err != nil || s.now().Unix() > exp {
		return false
	}
	return hmac.Equal([]byte(s.sign(voiceKey, exp)), []byte(sig))
}

func (s *Service) sign(voiceKey string, exp int64) string {
	mac := hmac.New(sha256.New, s.cfg.SignSecret)
	mac.Write([]byte(voiceKey))
	mac.Write([]byte("|"))
	mac.Write([]byte(strconv.FormatInt(exp, 10)))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// OpenAudio 返回本地音频流；COS 存储返回 ErrNotSupported，调用方应改用 Presign。
func (s *Service) OpenAudio(ctx context.Context, msg database.VoiceMessage) (io.ReadCloser, int64, error) {
	if s.store == nil {
		return nil, 0, apperr.New(apperr.CodeInternal, "voice storage is not configured")
	}
	return s.store.Open(ctx, msg.ObjectKey)
}

// Presign 返回对象存储的预签名地址。
func (s *Service) Presign(ctx context.Context, msg database.VoiceMessage, ttl time.Duration) (string, error) {
	if s.store == nil {
		return "", apperr.New(apperr.CodeInternal, "voice storage is not configured")
	}
	return s.store.PresignGet(ctx, msg.ObjectKey, ttl)
}

// StoreName 返回当前存储实现名称。
func (s *Service) StoreName() string {
	if s.store == nil {
		return "none"
	}
	return s.store.Name()
}

// Report 处理玩家举报：立即撤回并删除音频。
func (s *Service) Report(ctx context.Context, reporterID, voiceKey, reason string) (bool, error) {
	msg, err := s.repo.GetVoiceMessage(ctx, voiceKey)
	if errors.Is(err, database.ErrVoiceNotFound) {
		return false, apperr.New(apperr.CodeVoiceNotFound, "voice message not found")
	}
	if err != nil {
		return false, err
	}
	if msg.UserID == reporterID {
		return false, apperr.New(apperr.CodeInvalidArgument, "cannot report your own voice")
	}
	switch msg.Status {
	case database.VoiceStatusRevoked, database.VoiceStatusDeleted:
		return true, nil
	}
	if reason == "" {
		reason = "report"
	}
	if err = s.Revoke(ctx, msg.ID, "report"); err != nil {
		return false, err
	}
	s.log.Info("voice reported", "voice_key", msg.ID, "reporter", reporterID,
		"owner", msg.UserID, "reason", reason)
	return true, nil
}

// Revoke 标记撤回、删除音频并广播撤回事件。
func (s *Service) Revoke(ctx context.Context, voiceKey, reason string) error {
	msg, err := s.repo.GetVoiceMessage(ctx, voiceKey)
	if errors.Is(err, database.ErrVoiceNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	switch msg.Status {
	case database.VoiceStatusRevoked, database.VoiceStatusDeleted:
		return nil
	}
	if err = s.repo.MarkVoiceRevoked(ctx, msg.ID, reason); err != nil {
		return err
	}
	if s.store != nil {
		if err = s.store.Delete(ctx, msg.ObjectKey); err != nil {
			s.log.Warn("delete revoked voice object failed", "voice_key", msg.ID, "error", err)
		}
	}
	if s.publisher != nil {
		pubCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		notice := RevokeNotice{
			VoiceKey: msg.ID,
			RoomID:   msg.RoomID,
			UserID:   msg.UserID,
			Reason:   reason,
		}
		if err = s.publisher.Publish(pubCtx, notice); err != nil {
			s.log.Warn("publish voice revoke failed", "voice_key", msg.ID, "error", err)
		}
	}
	s.log.Info("voice revoked", "voice_key", msg.ID, "reason", reason)
	return nil
}

// MediaCheckResult 是微信 mediaCheckAsync 回调中的审核结论。
type MediaCheckResult struct {
	Suggest string `json:"suggest"` // pass / review / risky
	Label   int    `json:"label"`
}

// MediaCheckPayload 是微信事件推送的明文结构（wxa_media_check）。
type MediaCheckPayload struct {
	Event   string            `json:"Event"`
	TraceID string            `json:"trace_id"`
	ErrCode int               `json:"errcode"`
	ErrMsg  string            `json:"errmsg"`
	Result  *MediaCheckResult `json:"result"`
}

// HandleMediaCheck 处理微信审核回调。
func (s *Service) HandleMediaCheck(ctx context.Context, payload MediaCheckPayload) error {
	if payload.TraceID == "" {
		return nil
	}
	if payload.ErrCode != 0 {
		s.log.Warn("media check callback returned error",
			"trace_id", payload.TraceID, "errcode", payload.ErrCode, "errmsg", payload.ErrMsg)
		return nil
	}

	msg, err := s.findByTrace(ctx, payload.TraceID)
	if err != nil {
		if errors.Is(err, database.ErrVoiceNotFound) {
			s.log.Warn("media check callback for unknown trace", "trace_id", payload.TraceID)
			return nil
		}
		return err
	}

	suggest := ""
	if payload.Result != nil {
		suggest = strings.ToLower(strings.TrimSpace(payload.Result.Suggest))
	}
	switch suggest {
	case "pass":
		return s.repo.MarkVoiceChecked(ctx, msg.ID, database.VoiceStatusApproved, payload.TraceID)
	case "review":
		return s.repo.MarkVoiceChecked(ctx, msg.ID, database.VoiceStatusReview, payload.TraceID)
	case "risky":
		return s.Revoke(ctx, msg.ID, "media_check_risky")
	default:
		s.log.Warn("media check callback unknown suggest",
			"trace_id", payload.TraceID, "suggest", suggest)
		return nil
	}
}

// findByTrace 等待 trace_id 落库后返回对应消息；审核回调可能早于异步写入。
func (s *Service) findByTrace(ctx context.Context, traceID string) (database.VoiceMessage, error) {
	var lastErr error
	for attempt := 0; attempt < traceLookupAttempts; attempt++ {
		msg, err := s.repo.GetVoiceMessageByTrace(ctx, traceID)
		if err == nil {
			return msg, nil
		}
		lastErr = err
		if !errors.Is(err, database.ErrVoiceNotFound) {
			return database.VoiceMessage{}, err
		}
		select {
		case <-ctx.Done():
			return database.VoiceMessage{}, ctx.Err()
		case <-time.After(traceLookupDelay):
		}
	}
	return database.VoiceMessage{}, lastErr
}

// StartJanitor 启动到期清理任务；COS 存储由生命周期规则兜底，本地存储必须依赖该任务。
func (s *Service) StartJanitor(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 5 * time.Minute
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.cleanupExpired(ctx)
			}
		}
	}()
}

func (s *Service) cleanupExpired(ctx context.Context) {
	if s.store == nil {
		return
	}
	messages, err := s.repo.ExpiredVoiceMessages(ctx, 200)
	if err != nil {
		s.log.Warn("load expired voice messages failed", "error", err)
		return
	}
	for _, msg := range messages {
		if err = s.store.Delete(ctx, msg.ObjectKey); err != nil {
			s.log.Warn("delete expired voice object failed", "voice_key", msg.ID, "error", err)
			continue
		}
		if err = s.repo.MarkVoiceDeleted(ctx, msg.ID); err != nil {
			s.log.Warn("mark expired voice deleted failed", "voice_key", msg.ID, "error", err)
		}
	}

	// 元数据保留 90 天，每小时清理一次，避免无限增长。
	if s.lastPurge.IsZero() || s.now().Sub(s.lastPurge) >= time.Hour {
		cutoff := s.now().Add(-90 * 24 * time.Hour)
		removed, err := s.repo.PurgeVoiceMessagesBefore(ctx, cutoff)
		if err != nil {
			s.log.Warn("purge voice messages failed", "error", err)
		} else if removed > 0 {
			s.log.Info("purged voice messages", "count", removed)
		}
		s.lastPurge = s.now()
	}
}

func newVoiceID() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}
