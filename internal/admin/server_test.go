package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/muque777777/daer_code/internal/game"
	"github.com/muque777777/daer_code/internal/metrics"
	"github.com/muque777777/daer_code/internal/room"
	"github.com/muque777777/daer_code/pkg/database"
)

const testToken = "test-admin-token"

type fakeStore struct {
	user     database.User
	rounds   []database.AdminRoundSummary
	detail   *database.AdminRoundDetail
	sessions []database.AdminSessionSummary
	session  *database.AdminSessionDetail
}

func (f *fakeStore) GetUser(_ context.Context, userID string) (database.User, error) {
	if f.user.UserID != userID {
		return database.User{}, database.ErrUserNotFound
	}
	return f.user, nil
}

func (f *fakeStore) SearchUsersPage(_ context.Context, keyword string, _, _ int) ([]database.User, int, error) {
	if keyword != "" && keyword != f.user.UserID && keyword != f.user.Nickname {
		return nil, 0, nil
	}
	return []database.User{f.user}, 1, nil
}

func (f *fakeStore) ListAdminRoundsPage(_ context.Context, filter database.AdminRoundFilter) ([]database.AdminRoundSummary, int, error) {
	if filter.UserID != "" && filter.UserID != f.user.UserID {
		return nil, 0, nil
	}
	return f.rounds, len(f.rounds), nil
}

func (f *fakeStore) GetAdminRound(_ context.Context, roundID string) (*database.AdminRoundDetail, error) {
	if f.detail == nil || f.detail.RoundID != roundID {
		return nil, database.ErrNotFound
	}
	return f.detail, nil
}

func (f *fakeStore) ListAdminSessionsPage(_ context.Context, filter database.AdminSessionFilter) ([]database.AdminSessionSummary, int, error) {
	if filter.UserID != "" && filter.UserID != f.user.UserID {
		return nil, 0, nil
	}
	return f.sessions, len(f.sessions), nil
}

func (f *fakeStore) GetAdminSession(_ context.Context, sessionID string) (*database.AdminSessionDetail, error) {
	if f.session == nil || f.session.SessionID != sessionID {
		return nil, database.ErrNotFound
	}
	return f.session, nil
}

func (f *fakeStore) ListAntiCheatEvents(context.Context, int, int) ([]database.AntiCheatEvent, error) {
	return nil, nil
}

type fakeRooms struct {
	views []room.RoomView
}

func (f *fakeRooms) SnapshotRooms() []room.RoomView { return f.views }

func (f *fakeRooms) CountRooms() int { return len(f.views) }

func (f *fakeRooms) RoomOf(userID string) string {
	for _, view := range f.views {
		if view.OwnerID == userID {
			return view.RoomID
		}
	}
	return ""
}

func newTestServer(t *testing.T) (*Server, *metrics.Registry) {
	t.Helper()
	registry := metrics.New()
	store := &fakeStore{
		user: database.User{
			UserID:      "u-1",
			Nickname:    "小明",
			OpenID:      "openid-1",
			LastLoginAt: time.Now(),
		},
		rounds: []database.AdminRoundSummary{{
			RoundID:     "r-1",
			RoomID:      "123456",
			GameMode:    "classic",
			RoundNo:     1,
			RoundsTotal: 8,
			Reason:      "自摸",
			PlayerCount: 3,
			FinishedAt:  time.Now(),
		}},
		detail: &database.AdminRoundDetail{
			RoundRecord: database.RoundRecord{
				RoundID:     "r-1",
				RoomID:      "123456",
				GameMode:    "classic",
				RoundNo:     1,
				RoundsTotal: 8,
				Reason:      "自摸",
				WinnerSeat:  1,
				HuShu:       2,
			},
			Players: []database.RoundPlayer{{Seat: 1, UserID: "u-1", Nickname: "小明", Delta: 6, IsWinner: true}},
			Actions: []database.RoundAction{{Seq: 1, Type: "discard", Seat: 1}},
		},
	}
	rooms := &fakeRooms{views: []room.RoomView{{
		RoomID: "123456", OwnerID: "u-1", Status: "playing", GameMode: "classic",
		Round: 1, Rounds: 8, Players: 3, Online: 3,
	}}}
	server, err := New(Config{
		Token:   testToken,
		Store:   store,
		Rooms:   rooms,
		Metrics: registry,
	})
	if err != nil {
		t.Fatalf("new admin server: %v", err)
	}
	return server, registry
}

func request(t *testing.T, handler http.Handler, method, path, token string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestAdminRequiresToken(t *testing.T) {
	server, _ := newTestServer(t)
	handler := server.Handler()

	if rec := request(t, handler, http.MethodGet, "/api/stats", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no token status = %d, want 401", rec.Code)
	}
	if rec := request(t, handler, http.MethodGet, "/api/stats", "wrong"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token status = %d, want 401", rec.Code)
	}
	if rec := request(t, handler, http.MethodGet, "/api/stats", testToken); rec.Code != http.StatusOK {
		t.Fatalf("valid token status = %d, want 200", rec.Code)
	}
}

type fakeModeration struct {
	action   string
	reason   string
	operator string
	sourceIP string
	until    *time.Time
	user     database.User
}

func (f *fakeModeration) BanUser(_ context.Context, userID, reason, operator, sourceIP string, until *time.Time) (database.User, error) {
	f.action, f.reason, f.operator, f.sourceIP, f.until = "ban", reason, operator, sourceIP, until
	return f.user, nil
}

func (f *fakeModeration) UnbanUser(_ context.Context, userID, reason, operator, sourceIP string) (database.User, error) {
	f.action, f.reason, f.operator, f.sourceIP = "unban", reason, operator, sourceIP
	return f.user, nil
}

func (f *fakeModeration) ListUserBans(context.Context, string, int, int) ([]database.UserBanRecord, int, error) {
	return nil, 0, nil
}

type fakeBanPublisher struct {
	calls  int
	userID string
	reason string
	until  *time.Time
}

func (f *fakeBanPublisher) PublishBan(_ context.Context, userID, reason string, until *time.Time) error {
	f.calls++
	f.userID, f.reason, f.until = userID, reason, until
	return nil
}

func TestBanAndUnbanEndpoints(t *testing.T) {
	server, _ := newTestServer(t)
	mod := &fakeModeration{user: database.User{UserID: "u-1", Nickname: "小明"}}
	pub := &fakeBanPublisher{}
	server.cfg.Moderation = mod
	server.cfg.Bans = pub
	handler := server.Handler()

	post := func(path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+testToken)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	rec := post("/api/users/u-1/ban", `{"reason":"恶意刷屏","duration_seconds":3600}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("ban status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if mod.action != "ban" || mod.reason != "恶意刷屏" || mod.until == nil {
		t.Fatalf("ban call = %+v", mod)
	}
	if pub.calls != 1 || pub.userID != "u-1" || pub.until == nil {
		t.Fatalf("publish = %+v", pub)
	}

	if rec = post("/api/users/u-1/ban", `{"duration_seconds":3600}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("missing reason status = %d, want 400", rec.Code)
	}

	if rec = post("/api/users/u-1/unban", `{"reason":"申诉通过"}`); rec.Code != http.StatusOK {
		t.Fatalf("unban status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if mod.action != "unban" || mod.reason != "申诉通过" {
		t.Fatalf("unban call = %+v", mod)
	}
}

func TestAdminStats(t *testing.T) {
	server, registry := newTestServer(t)
	registry.SessionOpened()
	registry.FrameReceived()
	registry.CommandDispatched()

	rec := request(t, server.Handler(), http.MethodGet, "/api/stats", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var stats statsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &stats); err != nil {
		t.Fatalf("decode stats: %v", err)
	}
	if stats.OnlineUsers != 1 || stats.Rooms != 1 || stats.RequestsTotal != 1 || stats.CommandsTotal != 1 {
		t.Fatalf("unexpected stats: %+v", stats)
	}
	if stats.Goroutines <= 0 || stats.AdminRequestsTotal != 1 {
		t.Fatalf("unexpected runtime/admin stats: %+v", stats)
	}
}

func TestAdminUsersAndDetail(t *testing.T) {
	server, _ := newTestServer(t)
	handler := server.Handler()

	rec := request(t, handler, http.MethodGet, "/api/users?q=u-1", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("search status = %d, want 200", rec.Code)
	}
	var list struct {
		Users []database.User `json:"users"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode users: %v", err)
	}
	if len(list.Users) != 1 || list.Users[0].UserID != "u-1" {
		t.Fatalf("unexpected users: %+v", list.Users)
	}

	rec = request(t, handler, http.MethodGet, "/api/users/u-1", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("detail status = %d, want 200", rec.Code)
	}
	var detail struct {
		User   database.User                `json:"user"`
		RoomID string                       `json:"room_id"`
		Rounds []database.AdminRoundSummary `json:"rounds"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	if detail.User.UserID != "u-1" || detail.RoomID != "123456" || len(detail.Rounds) != 1 {
		t.Fatalf("unexpected detail: %+v", detail)
	}

	rec = request(t, handler, http.MethodGet, "/api/users/missing", testToken)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing user status = %d, want 404", rec.Code)
	}
}

func TestAdminRoundDetail(t *testing.T) {
	server, _ := newTestServer(t)
	handler := server.Handler()

	rec := request(t, handler, http.MethodGet, "/api/rounds?room_id=123456", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("list status = %d, want 200", rec.Code)
	}
	var list struct {
		Rounds []database.AdminRoundSummary `json:"rounds"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode rounds: %v", err)
	}
	if len(list.Rounds) != 1 || list.Rounds[0].RoundID != "r-1" {
		t.Fatalf("unexpected rounds: %+v", list.Rounds)
	}

	rec = request(t, handler, http.MethodGet, "/api/rounds/r-1", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("detail status = %d, want 200", rec.Code)
	}
	var detail database.AdminRoundDetail
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode round detail: %v", err)
	}
	if len(detail.Players) != 1 || len(detail.Actions) != 1 {
		t.Fatalf("unexpected round detail: %+v", detail)
	}
}

func TestAdminIndex(t *testing.T) {
	server, _ := newTestServer(t)
	rec := request(t, server.Handler(), http.MethodGet, "/", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("index status = %d, want 200", rec.Code)
	}
	if body := rec.Body.String(); !strings.Contains(body, "泸州大贰") {
		t.Fatal("index page content missing")
	}
}

func TestRangeQuery(t *testing.T) {
	from := time.Now().Add(-30 * 24 * time.Hour).UTC().Format(time.RFC3339)
	req := httptest.NewRequest(http.MethodGet, "/?from="+url.QueryEscape(from), nil)

	// 指标类查询保留 7 天回溯上限。
	gotFrom, gotTo := rangeQuery(req, 6*time.Hour, metricMaxBack)
	if gotTo.Sub(gotFrom) > 7*24*time.Hour+time.Minute {
		t.Fatalf("metric window = %v, want capped at 7 days", gotTo.Sub(gotFrom))
	}

	// 充值类查询允许超出 7 天的自定义区间。
	gotFrom, gotTo = rangeQuery(req, 6*time.Hour, 0)
	if span := gotTo.Sub(gotFrom); span < 29*24*time.Hour {
		t.Fatalf("billing window = %v, want full 30-day interval", span)
	}

	// 未显式指定时使用默认窗口。
	req = httptest.NewRequest(http.MethodGet, "/", nil)
	_, gotTo = rangeQuery(req, 6*time.Hour, 0)
	if span := time.Since(gotTo); span > time.Minute {
		t.Fatalf("default to = %v, want now", gotTo)
	}
}

// fakePresets 只实现牌局详情用到的 GetRoundDeal，其余接口保持空实现。
type fakePresets struct {
	deals map[string]database.RoundDeal
}

func (f *fakePresets) CreatePresetDeal(context.Context, database.PresetDeal) (database.PresetDeal, error) {
	return database.PresetDeal{}, nil
}

func (f *fakePresets) UpdatePresetDeal(context.Context, database.PresetDeal) error { return nil }

func (f *fakePresets) DeletePresetDeal(context.Context, int64) error { return nil }

func (f *fakePresets) GetPresetDeal(context.Context, int64) (database.PresetDeal, error) {
	return database.PresetDeal{}, database.ErrNotFound
}

func (f *fakePresets) ListPresetDeals(context.Context, string, int, int) ([]database.PresetDeal, int, error) {
	return nil, 0, nil
}

func (f *fakePresets) SaveRoundDeal(context.Context, database.RoundDeal) error { return nil }

func (f *fakePresets) GetRoundDeal(_ context.Context, roundID string) (database.RoundDeal, error) {
	deal, ok := f.deals[roundID]
	if !ok {
		return database.RoundDeal{}, database.ErrRoundDealNotFound
	}
	return deal, nil
}

func TestRoundDetailIncludesDeal(t *testing.T) {
	actual, ok := game.DemoDeck("tianhu", 1)
	if !ok {
		t.Fatal("preset not built")
	}
	relative := game.RelativeDeck(actual, 1)
	raw, err := json.Marshal(relative)
	if err != nil {
		t.Fatalf("marshal deck: %v", err)
	}
	store := &fakeStore{detail: &database.AdminRoundDetail{
		RoundRecord: database.RoundRecord{RoundID: "r-1", DealerSeat: 1},
	}}
	presets := &fakePresets{deals: map[string]database.RoundDeal{
		"r-1": {RoundID: "r-1", DealerSeat: 1, Cards: raw, DeckHash: game.DeckHash(relative)},
	}}
	server, err := New(Config{Token: testToken, Store: store, Presets: presets})
	if err != nil {
		t.Fatalf("new admin server: %v", err)
	}
	rec := request(t, server.Handler(), http.MethodGet, "/api/rounds/r-1", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var body struct {
		Deal *roundDealView `json:"deal"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body.Deal == nil || !body.Deal.Available {
		t.Fatalf("deal = %+v, want available", body.Deal)
	}
	if len(body.Deal.Hands) != 3 || len(body.Deal.Wall) != 20 {
		t.Fatalf("hands = %d, wall = %d", len(body.Deal.Hands), len(body.Deal.Wall))
	}
	for seat, hand := range body.Deal.Hands {
		if hand.Seat != seat || len(hand.Cards) != 20 {
			t.Fatalf("hand %d: seat=%d cards=%d", seat, hand.Seat, len(hand.Cards))
		}
		if hand.Cards[0] != actual[seat*20] {
			t.Fatalf("hand %d first card = %v, want %v", seat, hand.Cards[0], actual[seat*20])
		}
	}
	if body.Deal.Wall[0] != actual[60] {
		t.Fatalf("wall first card = %v, want %v", body.Deal.Wall[0], actual[60])
	}
}

func TestRoundDetailWithoutDealOmitsField(t *testing.T) {
	store := &fakeStore{detail: &database.AdminRoundDetail{
		RoundRecord: database.RoundRecord{RoundID: "r-1"},
	}}
	server, err := New(Config{Token: testToken, Store: store, Presets: &fakePresets{}})
	if err != nil {
		t.Fatalf("new admin server: %v", err)
	}
	rec := request(t, server.Handler(), http.MethodGet, "/api/rounds/r-1", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if _, ok := body["deal"]; ok {
		t.Fatal("deal field should be omitted when no record")
	}
}
