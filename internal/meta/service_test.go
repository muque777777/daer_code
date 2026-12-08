package meta

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/muque777777/daer_code/internal/apperr"
	"github.com/muque777777/daer_code/pkg/database"
)

func appErrCode(t *testing.T, err error) string {
	t.Helper()
	var appErr *apperr.Error
	if !errors.As(err, &appErr) {
		t.Fatalf("err = %v, want *apperr.Error", err)
	}
	return appErr.Code
}

func TestWechatLoginCreatesUser(t *testing.T) {
	wx := &fakeWechat{configured: true, openID: "openid-1", unionID: "union-1"}
	svc, users, refresh, _ := newTestService(wx)

	result, err := svc.WechatLogin(context.Background(), WechatLoginRequest{
		Code: "code-1", Nickname: "  小明  ", AvatarURL: "https://example.com/a.png", Device: "device-1",
	})
	if err != nil {
		t.Fatalf("WechatLogin: %v", err)
	}
	if !result.Created {
		t.Fatal("created = false, want true on first login")
	}
	if result.NeedProfile {
		t.Fatal("need_profile = true, want false when nickname provided")
	}
	if result.ExpiresIn != int64((15*time.Minute)/time.Second) {
		t.Fatalf("expires_in = %d", result.ExpiresIn)
	}

	user := users.openIDs["openid-1"]
	if user.Nickname != "小明" {
		t.Fatalf("nickname = %q, want 小明", user.Nickname)
	}
	if len(refresh.tokens) != 1 {
		t.Fatalf("refresh tokens = %d, want 1", len(refresh.tokens))
	}

	claims, err := svc.VerifyAccess(result.AccessToken)
	if err != nil {
		t.Fatalf("VerifyAccess: %v", err)
	}
	if claims.UserID != result.UserID || claims.SessionID != result.SessionID {
		t.Fatalf("claims = %+v, result = %+v", claims, result)
	}
}

func TestWechatLoginSecondTimeNotCreated(t *testing.T) {
	wx := &fakeWechat{configured: true, openID: "openid-1"}
	svc, _, _, _ := newTestService(wx)

	first, err := svc.WechatLogin(context.Background(), WechatLoginRequest{Code: "code-1"})
	if err != nil {
		t.Fatalf("first login: %v", err)
	}
	if !first.NeedProfile {
		t.Fatal("need_profile = false, want true when nickname is empty")
	}

	second, err := svc.WechatLogin(context.Background(), WechatLoginRequest{Code: "code-2"})
	if err != nil {
		t.Fatalf("second login: %v", err)
	}
	if second.Created {
		t.Fatal("created = true on second login")
	}
	if second.UserID != first.UserID {
		t.Fatalf("user id changed: %s -> %s", first.UserID, second.UserID)
	}
}

func TestWechatLoginErrors(t *testing.T) {
	t.Run("not configured", func(t *testing.T) {
		svc, _, _, _ := newTestService(&fakeWechat{configured: false})
		_, err := svc.WechatLogin(context.Background(), WechatLoginRequest{Code: "code"})
		if code := appErrCode(t, err); code != apperr.CodeWechatConfig {
			t.Fatalf("code = %s, want %s", code, apperr.CodeWechatConfig)
		}
	})

	t.Run("missing code", func(t *testing.T) {
		svc, _, _, _ := newTestService(&fakeWechat{configured: true})
		_, err := svc.WechatLogin(context.Background(), WechatLoginRequest{})
		if code := appErrCode(t, err); code != apperr.CodeInvalidArgument {
			t.Fatalf("code = %s, want %s", code, apperr.CodeInvalidArgument)
		}
	})

	t.Run("wechat unavailable", func(t *testing.T) {
		svc, _, _, _ := newTestService(&fakeWechat{configured: true, err: errTestWechat})
		_, err := svc.WechatLogin(context.Background(), WechatLoginRequest{Code: "code"})
		if code := appErrCode(t, err); code != apperr.CodeWechatUnavailable {
			t.Fatalf("code = %s, want %s", code, apperr.CodeWechatUnavailable)
		}
	})
}

func TestDeviceLogin(t *testing.T) {
	svc, _, _, _ := newTestService(&fakeWechat{})

	result, err := svc.DeviceLogin(context.Background(), "device-12345678")
	if err != nil {
		t.Fatalf("DeviceLogin: %v", err)
	}
	if !result.Created || result.UserID == "" || result.RefreshToken == "" {
		t.Fatalf("unexpected result: %+v", result)
	}

	second, err := svc.DeviceLogin(context.Background(), "device-12345678")
	if err != nil {
		t.Fatalf("second DeviceLogin: %v", err)
	}
	if second.UserID != result.UserID {
		t.Fatalf("user id changed: %s -> %s", result.UserID, second.UserID)
	}
}

func TestDeviceLoginRejectsInvalidInput(t *testing.T) {
	svc, _, _, _ := newTestService(&fakeWechat{})

	if _, err := svc.DeviceLogin(context.Background(), "short"); appErrCode(t, err) != apperr.CodeInvalidArgument {
		t.Fatalf("short device id should be rejected")
	}
	if _, err := svc.DeviceLogin(context.Background(), "device id with space"); appErrCode(t, err) != apperr.CodeInvalidArgument {
		t.Fatalf("device id with invalid chars should be rejected")
	}

	svc.deps.DeviceLogin = false
	if _, err := svc.DeviceLogin(context.Background(), "device-12345678"); appErrCode(t, err) != apperr.CodePermissionDenied {
		t.Fatalf("disabled device login should return permission denied")
	}
}

func TestRefreshRotatesToken(t *testing.T) {
	svc, _, _, _ := newTestService(&fakeWechat{})

	login, err := svc.DeviceLogin(context.Background(), "device-12345678")
	if err != nil {
		t.Fatalf("DeviceLogin: %v", err)
	}

	refreshed, err := svc.Refresh(context.Background(), login.RefreshToken)
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if refreshed.RefreshToken == login.RefreshToken {
		t.Fatal("refresh token was not rotated")
	}
	if refreshed.SessionID != login.SessionID {
		t.Fatalf("session id changed: %s -> %s", login.SessionID, refreshed.SessionID)
	}
	if refreshed.UserID != login.UserID {
		t.Fatalf("user id changed: %s -> %s", login.UserID, refreshed.UserID)
	}

	// 旧刷新令牌已撤销，再次使用必须失败。
	if _, err = svc.Refresh(context.Background(), login.RefreshToken); appErrCode(t, err) != apperr.CodeUnauthenticated {
		t.Fatalf("reused refresh token should be rejected, err = %v", err)
	}
}

func TestRefreshRejectsUnknownToken(t *testing.T) {
	svc, _, _, _ := newTestService(&fakeWechat{})
	if _, err := svc.Refresh(context.Background(), "not-a-real-token"); appErrCode(t, err) != apperr.CodeUnauthenticated {
		t.Fatalf("err = %v, want unauthenticated", err)
	}
}

func TestSingleDeviceRevokesOldTokens(t *testing.T) {
	svc, _, refresh, _ := newTestService(&fakeWechat{})

	first, err := svc.DeviceLogin(context.Background(), "device-12345678")
	if err != nil {
		t.Fatalf("first login: %v", err)
	}
	if _, err = svc.DeviceLogin(context.Background(), "device-12345678"); err != nil {
		t.Fatalf("second login: %v", err)
	}
	if refresh.revokes != 2 {
		t.Fatalf("revoke calls = %d, want 2", refresh.revokes)
	}
	if _, err = svc.Refresh(context.Background(), first.RefreshToken); appErrCode(t, err) != apperr.CodeUnauthenticated {
		t.Fatalf("old refresh token should be revoked, err = %v", err)
	}
}

func TestIssueTicket(t *testing.T) {
	svc, _, _, tickets := newTestService(&fakeWechat{})

	login, err := svc.DeviceLogin(context.Background(), "device-12345678")
	if err != nil {
		t.Fatalf("DeviceLogin: %v", err)
	}

	result, err := svc.IssueTicket(context.Background(), login.AccessToken)
	if err != nil {
		t.Fatalf("IssueTicket: %v", err)
	}
	if result.Ticket != "ticket-token" || result.ExpiresIn != 60 {
		t.Fatalf("result = %+v", result)
	}
	if tickets.last.UserID != login.UserID || tickets.last.SessionID != login.SessionID {
		t.Fatalf("ticket = %+v, want user %s session %s", tickets.last, login.UserID, login.SessionID)
	}

	if _, err = svc.IssueTicket(context.Background(), "bad-token"); appErrCode(t, err) != apperr.CodeUnauthenticated {
		t.Fatalf("bad access token should be rejected, err = %v", err)
	}
}

// profileUsers 在 fakeUsers 基础上提供 GetUser，用于验证签票读取最新资料。
type profileUsers struct {
	*fakeUsers
	nickname string
}

func (f *profileUsers) GetUser(_ context.Context, userID string) (database.User, error) {
	return database.User{UserID: userID, Nickname: f.nickname}, nil
}

// TestIssueTicketUsesLatestNickname 回归：资料更新后再次签票必须携带新昵称，不能被进程内缓存滞后。
func TestIssueTicketUsesLatestNickname(t *testing.T) {
	users := &profileUsers{fakeUsers: newFakeUsers(), nickname: "旧昵称"}
	tickets := &fakeTickets{}
	svc := NewService(Deps{
		Users:     users,
		Tickets:   tickets,
		Signer:    NewSigner([]byte("test-secret-test-secret-test-secret"), 15*time.Minute),
		TicketTTL: time.Minute,
	})
	token, _, err := svc.deps.Signer.Sign("user-1", "session-1")
	if err != nil {
		t.Fatalf("sign: %v", err)
	}

	if _, err = svc.IssueTicket(context.Background(), token); err != nil {
		t.Fatalf("IssueTicket: %v", err)
	}
	if tickets.last.Nickname != "旧昵称" {
		t.Fatalf("nickname = %q, want 旧昵称", tickets.last.Nickname)
	}

	users.nickname = "新昵称"
	if _, err = svc.IssueTicket(context.Background(), token); err != nil {
		t.Fatalf("IssueTicket after update: %v", err)
	}
	if tickets.last.Nickname != "新昵称" {
		t.Fatalf("nickname = %q, want 新昵称", tickets.last.Nickname)
	}
}

// banAwareUsers 在 fakeUsers 基础上提供封禁字段，用于验证各入口的封禁拦截。
type banAwareUsers struct {
	*fakeUsers
	bannedAt *time.Time
	banUntil *time.Time
}

func (f *banAwareUsers) UpsertUserByDevice(ctx context.Context, deviceID string) (database.User, bool, error) {
	user, created, err := f.fakeUsers.UpsertUserByDevice(ctx, deviceID)
	user.BannedAt, user.BanUntil = f.bannedAt, f.banUntil
	return user, created, err
}

func (f *banAwareUsers) GetUser(_ context.Context, userID string) (database.User, error) {
	return database.User{
		UserID:   userID,
		Nickname: "测试玩家",
		BannedAt: f.bannedAt,
		BanUntil: f.banUntil,
	}, nil
}

func newBannedService(users UserRepo) (*Service, *fakeRefresh, *fakeTickets) {
	refresh := newFakeRefresh()
	tickets := &fakeTickets{}
	return NewService(Deps{
		Users:       users,
		Refresh:     refresh,
		Tickets:     tickets,
		Wechat:      &fakeWechat{},
		Signer:      NewSigner([]byte("test-secret-test-secret-test-secret"), 15*time.Minute),
		RefreshTTL:  30 * 24 * time.Hour,
		TicketTTL:   time.Minute,
		DeviceLogin: true,
	}), refresh, tickets
}

func TestLoginRejectsBannedUser(t *testing.T) {
	now := time.Now()
	users := &banAwareUsers{fakeUsers: newFakeUsers(), bannedAt: &now}
	svc, _, _ := newBannedService(users)

	if _, err := svc.DeviceLogin(context.Background(), "device-12345678"); appErrCode(t, err) != apperr.CodeUserBanned {
		t.Fatalf("banned login err = %v, want USER_BANNED", err)
	}

	// 限时封禁到期后应自然放行。
	expired := now.Add(-time.Minute)
	users.banUntil = &expired
	if _, err := svc.DeviceLogin(context.Background(), "device-12345678"); err != nil {
		t.Fatalf("expired ban should allow login, err = %v", err)
	}
}

func TestBannedUserCannotRefreshOrGetTicket(t *testing.T) {
	users := &banAwareUsers{fakeUsers: newFakeUsers()}
	svc, _, _ := newBannedService(users)

	login, err := svc.DeviceLogin(context.Background(), "device-12345678")
	if err != nil {
		t.Fatalf("DeviceLogin: %v", err)
	}
	now := time.Now()
	users.bannedAt = &now

	if _, err := svc.Refresh(context.Background(), login.RefreshToken); appErrCode(t, err) != apperr.CodeUserBanned {
		t.Fatalf("banned refresh err = %v, want USER_BANNED", err)
	}
	if _, err := svc.IssueTicket(context.Background(), login.AccessToken); appErrCode(t, err) != apperr.CodeUserBanned {
		t.Fatalf("banned ticket err = %v, want USER_BANNED", err)
	}
}

func TestRefreshTokenIsPersistedHashed(t *testing.T) {
	svc, _, refresh, _ := newTestService(&fakeWechat{})

	login, err := svc.DeviceLogin(context.Background(), "device-12345678")
	if err != nil {
		t.Fatalf("DeviceLogin: %v", err)
	}
	if _, ok := refresh.tokens[login.RefreshToken]; ok {
		t.Fatal("refresh token must not be stored in plaintext")
	}
	if _, ok := refresh.tokens[hashToken(login.RefreshToken)]; !ok {
		t.Fatal("hashed refresh token not found")
	}
}
