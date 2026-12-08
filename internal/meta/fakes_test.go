package meta

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/muque777777/daer_code/pkg/cache"
	"github.com/muque777777/daer_code/pkg/database"
)

type fakeUsers struct {
	openIDs map[string]database.User
	devices map[string]database.User
	nextID  int64
}

func newFakeUsers() *fakeUsers {
	return &fakeUsers{openIDs: map[string]database.User{}, devices: map[string]database.User{}}
}

func (f *fakeUsers) newUserID() string {
	f.nextID++
	return strconv.FormatInt(10000000+f.nextID, 10)
}

func (f *fakeUsers) UpsertUserByOpenID(_ context.Context, openID, unionID, nickname, avatarURL string) (database.User, bool, error) {
	if user, ok := f.openIDs[openID]; ok {
		return user, false, nil
	}
	user := database.User{UserID: f.newUserID(), OpenID: openID, UnionID: unionID, Nickname: nickname, AvatarURL: avatarURL}
	f.openIDs[openID] = user
	return user, true, nil
}

func (f *fakeUsers) UpsertUserByDevice(_ context.Context, deviceID string) (database.User, bool, error) {
	if user, ok := f.devices[deviceID]; ok {
		return user, false, nil
	}
	user := database.User{UserID: f.newUserID(), DeviceID: deviceID}
	f.devices[deviceID] = user
	return user, true, nil
}

type fakeRefresh struct {
	tokens  map[string]storedToken
	revokes int
}

type storedToken struct {
	database.RefreshToken
	revoked bool
}

func newFakeRefresh() *fakeRefresh {
	return &fakeRefresh{tokens: map[string]storedToken{}}
}

func (f *fakeRefresh) InsertRefreshToken(_ context.Context, token database.RefreshToken) error {
	f.tokens[token.TokenHash] = storedToken{RefreshToken: token}
	return nil
}

func (f *fakeRefresh) RotateRefreshToken(_ context.Context, oldHash string, next database.RefreshToken) (string, string, string, error) {
	old, ok := f.tokens[oldHash]
	if !ok || old.revoked || !old.ExpiresAt.After(time.Now()) {
		return "", "", "", database.ErrRefreshTokenInvalid
	}
	old.revoked = true
	f.tokens[oldHash] = old

	next.UserID = old.UserID
	next.SessionID = old.SessionID
	next.Device = old.Device
	f.tokens[next.TokenHash] = storedToken{RefreshToken: next}
	return old.UserID, old.SessionID, old.Device, nil
}

func (f *fakeRefresh) RevokeUserRefreshTokens(_ context.Context, userID string) error {
	f.revokes++
	for hash, token := range f.tokens {
		if token.UserID == userID && !token.revoked {
			token.revoked = true
			f.tokens[hash] = token
		}
	}
	return nil
}

type fakeTickets struct {
	last cache.Ticket
	ttl  time.Duration
}

func (f *fakeTickets) Issue(_ context.Context, ticket cache.Ticket, ttl time.Duration) (string, error) {
	f.last = ticket
	f.ttl = ttl
	return "ticket-token", nil
}

type fakeWechat struct {
	configured bool
	openID     string
	unionID    string
	err        error
}

func (f *fakeWechat) Configured() bool { return f.configured }

func (f *fakeWechat) Code2Session(context.Context, string) (string, string, error) {
	if f.err != nil {
		return "", "", f.err
	}
	return f.openID, f.unionID, nil
}

// newTestService 组装一个依赖全部为内存实现的 Service。
func newTestService(wechat *fakeWechat) (*Service, *fakeUsers, *fakeRefresh, *fakeTickets) {
	users := newFakeUsers()
	refresh := newFakeRefresh()
	tickets := &fakeTickets{}
	svc := NewService(Deps{
		Users:        users,
		Refresh:      refresh,
		Tickets:      tickets,
		Wechat:       wechat,
		Signer:       NewSigner([]byte("test-secret-test-secret-test-secret"), 15*time.Minute),
		RefreshTTL:   30 * 24 * time.Hour,
		TicketTTL:    time.Minute,
		DeviceLogin:  true,
		SingleDevice: true,
	})
	return svc, users, refresh, tickets
}

var errTestWechat = errors.New("wechat unavailable")
