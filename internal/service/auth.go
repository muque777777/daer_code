package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"

	"github.com/muque777777/daer_code/internal/apperr"
	"github.com/muque777777/daer_code/internal/token"
	"github.com/muque777777/daer_code/internal/wechat"
	"github.com/muque777777/daer_code/pkg/model"
)

const (
	storageCollectionWechat = "wechat"
	storageKeyWechatSession = "session"

	loginRateLimit  = 10
	loginRateWindow = time.Minute
)

// Auth 提供微信登录/注册能力。
type Auth struct {
	nk      runtime.NakamaModule
	logger  runtime.Logger
	wechat  *wechat.Client
	profile *Profile
	limiter loginRateLimiter
}

func NewAuth(nk runtime.NakamaModule, logger runtime.Logger, wechatClient *wechat.Client, profile *Profile) *Auth {
	return &Auth{nk: nk, logger: logger, wechat: wechatClient, profile: profile}
}

// LoginResult 是微信登录结果。
type LoginResult struct {
	UserID       string
	Username     string
	Token        string
	RefreshToken string
	Created      bool
	NeedProfile  bool
}

// WechatLogin 用 wx.login 的 code 登录，首次登录自动注册。
func (s *Auth) WechatLogin(ctx context.Context, code, nickname, avatarURL, clientIP string) (*LoginResult, error) {
	code = strings.TrimSpace(code)
	if code == "" {
		return nil, apperr.New(apperr.CodeInvalidArgument, "code is required")
	}
	if !s.limiter.allow(clientIP, time.Now()) {
		return nil, apperr.New(apperr.CodeRateLimited, "too many login attempts, please retry later")
	}
	if s.wechat == nil || !s.wechat.Configured() {
		return nil, apperr.New(apperr.CodeWechatConfig, "WECHAT_APP_ID / WECHAT_APP_SECRET not configured")
	}

	wxSession, err := s.wechat.Code2Session(ctx, code)
	if err != nil {
		// 对外只返回固定文案，不拼接底层错误，避免请求 URL 中的 AppSecret 泄漏给客户端。
		switch {
		case errors.Is(err, wechat.ErrConfigMissing), wechat.IsConfigError(err):
			return nil, apperr.New(apperr.CodeWechatConfig, "wechat login is not configured correctly")
		case wechat.IsInvalidCode(err):
			return nil, apperr.New(apperr.CodeWechatCodeInvalid, "wechat login code is invalid or expired")
		case wechat.IsAPIError(err):
			return nil, apperr.New(apperr.CodeWechatAPIError, "wechat login failed")
		default:
			return nil, apperr.New(apperr.CodeWechatUnavailable, "wechat service is temporarily unavailable")
		}
	}

	sessionToken, refreshToken, created, err := s.nk.AuthenticateCustom(ctx, "wx_"+wxSession.OpenID, "", true)
	if err != nil {
		return nil, apperr.Errorf(apperr.CodeInternal, "authenticate custom: %v", err)
	}

	userID, username, err := token.ParseSession(sessionToken)
	if err != nil {
		return nil, apperr.Errorf(apperr.CodeInternal, "parse session token: %v", err)
	}

	if err = s.saveWechatSession(ctx, userID, wxSession); err != nil {
		s.logger.Error("failed to persist wechat session for user %s: %v", userID, err)
	}

	nickname = sanitizeNickname(nickname)
	avatarURL = strings.TrimSpace(avatarURL)
	needProfile := true
	if _, need, getErr := s.profile.Get(ctx, userID); getErr != nil {
		s.logger.Error("failed to load profile for user %s: %v", userID, getErr)
	} else {
		needProfile = need
	}
	// 仅在昵称为空（首次登录）时写入，避免客户端昵称覆盖用户已设置的资料。
	if needProfile && nickname != "" {
		if err = s.profile.Update(ctx, userID, nickname, avatarURL); err != nil {
			return nil, err
		}
		needProfile = false
	}

	return &LoginResult{
		UserID:       userID,
		Username:     username,
		Token:        sessionToken,
		RefreshToken: refreshToken,
		Created:      created,
		NeedProfile:  needProfile,
	}, nil
}

func (s *Auth) saveWechatSession(ctx context.Context, userID string, wxSession *wechat.Session) error {
	value, err := json.Marshal(model.WechatSession{
		OpenID:     wxSession.OpenID,
		UnionID:    wxSession.UnionID,
		SessionKey: wxSession.SessionKey,
		UpdatedAt:  time.Now().Unix(),
	})
	if err != nil {
		return err
	}

	_, err = s.nk.StorageWrite(ctx, []*runtime.StorageWrite{{
		Collection:      storageCollectionWechat,
		Key:             storageKeyWechatSession,
		UserID:          userID,
		Value:           string(value),
		PermissionRead:  0,
		PermissionWrite: 0,
	}})
	return err
}

// loginRateLimiter 按客户端 IP 做固定窗口限流，保护微信登录接口。
type loginRateLimiter struct {
	mu     sync.Mutex
	window map[string]loginRateEntry
}

type loginRateEntry struct {
	start time.Time
	count int
}

func (l *loginRateLimiter) allow(ip string, now time.Time) bool {
	if ip == "" {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.window == nil {
		l.window = make(map[string]loginRateEntry)
	}
	entry, ok := l.window[ip]
	if !ok || now.Sub(entry.start) >= loginRateWindow {
		entry = loginRateEntry{start: now}
	}
	entry.count++
	l.window[ip] = entry
	// 防止 map 无限增长：超过阈值时清理过期窗口。
	if len(l.window) > 4096 {
		for key, value := range l.window {
			if now.Sub(value.start) >= loginRateWindow {
				delete(l.window, key)
			}
		}
	}
	return entry.count <= loginRateLimit
}
