package meta

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/muque777777/daer_code/internal/apperr"
	"github.com/muque777777/daer_code/internal/wechat"
	"github.com/muque777777/daer_code/pkg/cache"
	"github.com/muque777777/daer_code/pkg/database"
)

// UserRepo 是 Meta 需要的用户读写能力，由 pkg/database.Store 实现。
type UserRepo interface {
	UpsertUserByOpenID(ctx context.Context, openID, unionID, nickname, avatarURL string) (database.User, bool, error)
	UpsertUserByDevice(ctx context.Context, deviceID string) (database.User, bool, error)
}

// UserReader 是可选能力：能按 user_id 读取用户时，登录后各入口会额外校验封禁状态。
type UserReader interface {
	GetUser(ctx context.Context, userID string) (database.User, error)
}

// RefreshRepo 是刷新令牌的持久化能力。
type RefreshRepo interface {
	InsertRefreshToken(ctx context.Context, token database.RefreshToken) error
	RotateRefreshToken(ctx context.Context, oldHash string, next database.RefreshToken) (userID, sessionID, device string, err error)
	RevokeUserRefreshTokens(ctx context.Context, userID string) error
}

// TicketIssuer 是 WS 一次性票据的签发能力，由 pkg/cache.TicketStore 实现。
type TicketIssuer interface {
	Issue(ctx context.Context, ticket cache.Ticket, ttl time.Duration) (string, error)
}

// WechatExchanger 把 wx.login 的 code 换成 openid；便于测试替换。
type WechatExchanger interface {
	Configured() bool
	Code2Session(ctx context.Context, code string) (openID, unionID string, err error)
}

// Deps 是 Service 的依赖集合。
type Deps struct {
	Users        UserRepo
	Refresh      RefreshRepo
	Tickets      TicketIssuer
	Wechat       WechatExchanger
	Signer       *Signer
	RefreshTTL   time.Duration
	TicketTTL    time.Duration
	DeviceLogin  bool
	SingleDevice bool
	Now          func() time.Time
}

// Service 实现登录、刷新与 WS 票据签发。
type Service struct {
	deps Deps
}

func NewService(deps Deps) *Service {
	if deps.Now == nil {
		deps.Now = time.Now
	}
	return &Service{deps: deps}
}

// WechatLoginRequest 是微信登录入参。
type WechatLoginRequest struct {
	Code      string
	Nickname  string
	AvatarURL string
	Device    string
}

// LoginResult 是登录/刷新成功后返回给客户端的数据。
type LoginResult struct {
	UserID       string `json:"user_id"`
	SessionID    string `json:"session_id"`
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int64  `json:"expires_in"`
	Created      bool   `json:"created"`
	NeedProfile  bool   `json:"need_profile"`
}

// TicketResult 是 WS 票据签发结果。
type TicketResult struct {
	Ticket    string `json:"ticket"`
	ExpiresIn int64  `json:"expires_in"`
}

// DeviceLoginEnabled 报告是否允许设备号登录（仅开发与网页调试）。
func (s *Service) DeviceLoginEnabled() bool { return s.deps.DeviceLogin }

// WechatLogin 用 wx.login 的 code 登录，首次登录自动创建用户。
func (s *Service) WechatLogin(ctx context.Context, req WechatLoginRequest) (*LoginResult, error) {
	code := strings.TrimSpace(req.Code)
	if code == "" {
		return nil, apperr.New(apperr.CodeInvalidArgument, "code is required")
	}
	if s.deps.Wechat == nil || !s.deps.Wechat.Configured() {
		return nil, apperr.New(apperr.CodeWechatConfig, "wechat login is not configured")
	}

	openID, unionID, err := s.deps.Wechat.Code2Session(ctx, code)
	if err != nil {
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

	user, created, err := s.deps.Users.UpsertUserByOpenID(ctx,
		openID, unionID, sanitizeNickname(req.Nickname), sanitizeAvatar(req.AvatarURL))
	if err != nil {
		return nil, apperr.Errorf(apperr.CodeInternal, "upsert user: %v", err)
	}

	return s.startSession(ctx, user, req.Device, created)
}

// DeviceLogin 用设备号登录，仅用于开发调试与网页端。
func (s *Service) DeviceLogin(ctx context.Context, deviceID string) (*LoginResult, error) {
	if !s.deps.DeviceLogin {
		return nil, apperr.New(apperr.CodePermissionDenied, "device login is disabled")
	}
	deviceID = strings.TrimSpace(deviceID)
	if !validDeviceID(deviceID) {
		return nil, apperr.New(apperr.CodeInvalidArgument, "device_id must be 8-128 chars of [A-Za-z0-9_-]")
	}

	user, created, err := s.deps.Users.UpsertUserByDevice(ctx, deviceID)
	if err != nil {
		return nil, apperr.Errorf(apperr.CodeInternal, "upsert user: %v", err)
	}
	return s.startSession(ctx, user, deviceID, created)
}

// Refresh 轮换刷新令牌并签发新的访问令牌；旧刷新令牌立即失效。
func (s *Service) Refresh(ctx context.Context, refreshToken string) (*LoginResult, error) {
	refreshToken = strings.TrimSpace(refreshToken)
	if refreshToken == "" {
		return nil, apperr.New(apperr.CodeUnauthenticated, "refresh_token is required")
	}

	nextToken, err := newRefreshToken()
	if err != nil {
		return nil, apperr.Errorf(apperr.CodeInternal, "generate refresh token: %v", err)
	}
	userID, sessionID, _, err := s.deps.Refresh.RotateRefreshToken(ctx, hashToken(refreshToken), database.RefreshToken{
		TokenHash: hashToken(nextToken),
		ExpiresAt: s.deps.Now().Add(s.deps.RefreshTTL),
	})
	if errors.Is(err, database.ErrRefreshTokenInvalid) {
		return nil, apperr.New(apperr.CodeUnauthenticated, "refresh token is invalid or expired")
	}
	if err != nil {
		return nil, apperr.Errorf(apperr.CodeInternal, "rotate refresh token: %v", err)
	}
	// 封禁后旧的 access token 可能仍在有效期内，刷新入口必须再次校验。
	// 查库失败时拒绝续期（fail closed），避免数据库抖动期间被封号者绕过校验。
	if reader, ok := s.deps.Users.(UserReader); ok {
		user, getErr := reader.GetUser(ctx, userID)
		if getErr != nil {
			_ = s.deps.Refresh.RevokeUserRefreshTokens(ctx, userID)
			return nil, apperr.Errorf(apperr.CodeInternal, "get user: %v", getErr)
		}
		if banErr := bannedError(user, s.deps.Now()); banErr != nil {
			// 撤销刚轮换出的刷新令牌，避免封禁用户继续续期。
			_ = s.deps.Refresh.RevokeUserRefreshTokens(ctx, userID)
			return nil, banErr
		}
	}

	accessToken, _, err := s.deps.Signer.Sign(userID, sessionID)
	if err != nil {
		return nil, apperr.Errorf(apperr.CodeInternal, "sign access token: %v", err)
	}
	return &LoginResult{
		UserID:       userID,
		SessionID:    sessionID,
		AccessToken:  accessToken,
		RefreshToken: nextToken,
		ExpiresIn:    int64(s.deps.Signer.TTL() / time.Second),
	}, nil
}

// IssueTicket 校验访问令牌并签发一次性 WS 票据。
func (s *Service) IssueTicket(ctx context.Context, accessToken string) (*TicketResult, error) {
	claims, err := s.deps.Signer.Verify(strings.TrimSpace(accessToken))
	if err != nil {
		return nil, apperr.New(apperr.CodeUnauthenticated, "access token is invalid or expired")
	}
	// 昵称随票据下发，网关建立房间成员时无需再查库。每次签票都读库，
	// 保证资料更新后重连或换端立即拿到新昵称；签票已按 IP+device 限流，开销可忽略。
	// 同一处查询同时拦截已封禁账号，阻止其重新建立 WebSocket。
	nickname := ""
	avatarURL := ""
	if reader, ok := s.deps.Users.(UserReader); ok {
		user, getErr := reader.GetUser(ctx, claims.UserID)
		if getErr != nil {
			// 查库失败时拒绝签票，避免被封禁账号在数据库抖动期间建立连接。
			return nil, apperr.Errorf(apperr.CodeInternal, "get user: %v", getErr)
		}
		if banErr := bannedError(user, s.deps.Now()); banErr != nil {
			return nil, banErr
		}
		nickname = user.Nickname
		avatarURL = user.AvatarURL
		// 资料未完善（昵称为空）不允许建立 WebSocket，避免无效会话进入在线统计。
		if strings.TrimSpace(nickname) == "" {
			return nil, apperr.New(apperr.CodePermissionDenied,
				"profile incomplete: call user_update_profile before requesting a ws ticket")
		}
	}
	ticket, err := s.deps.Tickets.Issue(ctx,
		cache.Ticket{UserID: claims.UserID, SessionID: claims.SessionID, Nickname: nickname, AvatarURL: avatarURL}, s.deps.TicketTTL)
	if err != nil {
		return nil, apperr.Errorf(apperr.CodeInternal, "issue ws ticket: %v", err)
	}
	return &TicketResult{Ticket: ticket, ExpiresIn: int64(s.deps.TicketTTL / time.Second)}, nil
}

// VerifyAccess 校验访问令牌，供网关等内部调用方复用。
func (s *Service) VerifyAccess(accessToken string) (Claims, error) {
	return s.deps.Signer.Verify(accessToken)
}

func (s *Service) startSession(ctx context.Context, user database.User, device string, created bool) (*LoginResult, error) {
	if err := bannedError(user, s.deps.Now()); err != nil {
		return nil, err
	}
	sessionID, err := newUUID()
	if err != nil {
		return nil, apperr.Errorf(apperr.CodeInternal, "generate session id: %v", err)
	}
	refreshToken, err := newRefreshToken()
	if err != nil {
		return nil, apperr.Errorf(apperr.CodeInternal, "generate refresh token: %v", err)
	}

	if s.deps.SingleDevice {
		if err = s.deps.Refresh.RevokeUserRefreshTokens(ctx, user.UserID); err != nil {
			return nil, apperr.Errorf(apperr.CodeInternal, "revoke previous sessions: %v", err)
		}
	}
	if err = s.deps.Refresh.InsertRefreshToken(ctx, database.RefreshToken{
		TokenHash: hashToken(refreshToken),
		UserID:    user.UserID,
		SessionID: sessionID,
		Device:    device,
		ExpiresAt: s.deps.Now().Add(s.deps.RefreshTTL),
	}); err != nil {
		return nil, apperr.Errorf(apperr.CodeInternal, "save refresh token: %v", err)
	}

	accessToken, _, err := s.deps.Signer.Sign(user.UserID, sessionID)
	if err != nil {
		return nil, apperr.Errorf(apperr.CodeInternal, "sign access token: %v", err)
	}
	return &LoginResult{
		UserID:       user.UserID,
		SessionID:    sessionID,
		AccessToken:  accessToken,
		RefreshToken: refreshToken,
		ExpiresIn:    int64(s.deps.Signer.TTL() / time.Second),
		Created:      created,
		NeedProfile:  user.Nickname == "",
	}, nil
}

// bannedError 在账号处于封禁期时返回 USER_BANNED；到期封禁自然放行。
func bannedError(user database.User, now time.Time) error {
	if !user.BanActive(now) {
		return nil
	}
	if user.BanUntil != nil {
		return apperr.New(apperr.CodeUserBanned,
			"account banned until "+user.BanUntil.UTC().Format(time.RFC3339))
	}
	return apperr.New(apperr.CodeUserBanned, "account permanently banned")
}

func validDeviceID(deviceID string) bool {
	if len(deviceID) < 8 || len(deviceID) > 128 {
		return false
	}
	for _, r := range deviceID {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
		default:
			return false
		}
	}
	return true
}

func sanitizeAvatar(avatarURL string) string {
	avatarURL = strings.TrimSpace(avatarURL)
	if len(avatarURL) > 512 {
		avatarURL = avatarURL[:512]
	}
	return avatarURL
}
