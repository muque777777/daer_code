package rpc

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"
	"google.golang.org/protobuf/proto"

	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/apperr"
	"github.com/muque777777/daer_code/internal/codec"
	"github.com/muque777777/daer_code/internal/service"
)

// fakeLogger 只关心 Error 调用次数，其余方法由嵌入的接口兜底。
type fakeLogger struct {
	runtime.Logger
	errors int
}

func (l *fakeLogger) Error(string, ...interface{}) { l.errors++ }

type fakeRedis struct{ err error }

func (f fakeRedis) Ping(context.Context) error { return f.err }

// fakeInitializer 记录注册的 RPC ID 与 HTTP 路径；其余 Initializer 方法不会被调用。
type fakeInitializer struct {
	runtime.Initializer
	ids   []string
	paths []string
	err   error
}

func (f *fakeInitializer) RegisterRpc(id string, fn func(context.Context, runtime.Logger, *sql.DB, runtime.NakamaModule, string) (string, error)) error {
	f.ids = append(f.ids, id)
	return f.err
}

func (f *fakeInitializer) RegisterHttp(path string, fn func(http.ResponseWriter, *http.Request), methods ...string) error {
	f.paths = append(f.paths, path)
	return f.err
}

func sessionCtx(userID string) context.Context {
	return context.WithValue(context.Background(), runtime.RUNTIME_CTX_USER_ID, userID)
}

func assertAppCode(t *testing.T, err error, code string) {
	t.Helper()
	var appErr *apperr.Error
	if !errors.As(err, &appErr) {
		t.Fatalf("err = %v, 期望 *apperr.Error", err)
	}
	if appErr.Code != code {
		t.Fatalf("code = %s, 期望 %s（err=%v）", appErr.Code, code, err)
	}
}

func mustEncode(t *testing.T, msg proto.Message) string {
	t.Helper()
	payload, err := codec.Encode(msg)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	return payload
}

func TestCallerID(t *testing.T) {
	if _, err := callerID(context.Background()); err != nil {
		assertAppCode(t, err, apperr.CodeUnauthenticated)
	} else {
		t.Fatal("未携带 user_id 时不应返回用户")
	}

	userID, err := callerID(sessionCtx("u1"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if userID != "u1" {
		t.Fatalf("userID = %q, 期望 u1", userID)
	}
}

func TestHealthHandler(t *testing.T) {
	cases := []struct {
		name      string
		redis     redisPinger
		want      string
		wantError bool
	}{
		{name: "依赖可用", redis: fakeRedis{}, want: "ok"},
		{name: "未配置 Redis", redis: nil, want: "ok"},
		{name: "Redis 抖动", redis: fakeRedis{err: errors.New("dial timeout")}, want: "degraded", wantError: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logger := &fakeLogger{}
			payload, err := healthHandler(tc.redis)(context.Background(), logger, nil, nil, "")
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			resp := &daerapi.HealthResponse{}
			if err := codec.Decode(payload, resp); err != nil {
				t.Fatalf("decode: %v", err)
			}
			if resp.GetStatus() != tc.want {
				t.Fatalf("status = %q, 期望 %q", resp.GetStatus(), tc.want)
			}
			if resp.GetService() != "daer_code" || resp.GetProtocolVersion() != daerapi.ProtocolVersion {
				t.Fatalf("service/protocol = %q/%d, 与协议不一致", resp.GetService(), resp.GetProtocolVersion())
			}
			if got := logger.errors > 0; got != tc.wantError {
				t.Fatalf("error log = %v, 期望 %v", got, tc.wantError)
			}
		})
	}
}

func TestHandlersRequireSession(t *testing.T) {
	h := &Handlers{}
	handlers := map[string]handler{
		"user_update_profile":       h.updateProfile,
		"user_get_profile":          h.getProfile,
		"room_create":               h.createRoom,
		"room_join":                 h.joinRoom,
		"room_dissolve":             h.dissolveRoom,
		"game_history_list":         h.listGameHistory,
		"game_history_get":          h.getGameHistory,
		"competition_create":        h.createCompetition,
		"competition_end":           h.endCompetition,
		"competition_apply":         h.applyCompetition,
		"competition_review":        h.reviewCompetition,
		"competition_leave":         h.leaveCompetition,
		"competition_remove_member": h.removeCompetitionMember,
		"competition_list":          h.listCompetitions,
		"competition_detail":        h.getCompetition,
		"competition_leaderboard":   h.competitionLeaderboard,
	}
	for name, fn := range handlers {
		t.Run(name, func(t *testing.T) {
			_, err := fn(context.Background(), &fakeLogger{}, nil, nil, "")
			assertAppCode(t, err, apperr.CodeUnauthenticated)
		})
	}
}

func TestHandlersRejectInvalidPayload(t *testing.T) {
	h := &Handlers{}
	ctx := sessionCtx("u1")
	handlers := map[string]handler{
		"auth_wechat_login":         h.wechatLogin,
		"user_update_profile":       h.updateProfile,
		"room_create":               h.createRoom,
		"room_join":                 h.joinRoom,
		"room_dissolve":             h.dissolveRoom,
		"game_history_list":         h.listGameHistory,
		"game_history_get":          h.getGameHistory,
		"competition_create":        h.createCompetition,
		"competition_end":           h.endCompetition,
		"competition_apply":         h.applyCompetition,
		"competition_review":        h.reviewCompetition,
		"competition_leave":         h.leaveCompetition,
		"competition_remove_member": h.removeCompetitionMember,
		"competition_detail":        h.getCompetition,
		"competition_leaderboard":   h.competitionLeaderboard,
	}
	for name, fn := range handlers {
		t.Run(name, func(t *testing.T) {
			_, err := fn(ctx, &fakeLogger{}, nil, nil, "!!!not-base64!!!")
			assertAppCode(t, err, apperr.CodeInvalidArgument)
		})
	}
}

func TestGetGameHistoryRequiresRoundID(t *testing.T) {
	payload := mustEncode(t, &daerapi.GameHistoryGetRequest{})
	_, err := (&Handlers{}).getGameHistory(sessionCtx("u1"), &fakeLogger{}, nil, nil, payload)
	assertAppCode(t, err, apperr.CodeInvalidArgument)
}

func TestReviewCompetitionRequiresUserID(t *testing.T) {
	payload := mustEncode(t, &daerapi.ReviewCompetitionRequest{CompetitionId: "123456"})
	_, err := (&Handlers{}).reviewCompetition(sessionCtx("u1"), &fakeLogger{}, nil, nil, payload)
	assertAppCode(t, err, apperr.CodeInvalidArgument)
}

func TestListGameHistoryRejectsInvalidWindow(t *testing.T) {
	now := time.Now().UnixMilli()
	payload := mustEncode(t, &daerapi.GameHistoryListRequest{StartMs: now, EndMs: now - 1000})
	_, err := (&Handlers{}).listGameHistory(sessionCtx("u1"), &fakeLogger{}, nil, nil, payload)
	assertAppCode(t, err, apperr.CodeInvalidArgument)
}

func TestCompetitionLeaderboardRejectsInvalidWindow(t *testing.T) {
	now := time.Now().UnixMilli()
	payload := mustEncode(t, &daerapi.CompetitionLeaderboardRequest{CompetitionId: "123456", StartMs: now, EndMs: now - 1000})
	_, err := (&Handlers{}).competitionLeaderboard(sessionCtx("u1"), &fakeLogger{}, nil, nil, payload)
	assertAppCode(t, err, apperr.CodeInvalidArgument)
}

func TestBackfillRoundStorageRequiresServerKey(t *testing.T) {
	_, err := (&Handlers{}).backfillRoundStorage(sessionCtx("u1"), &fakeLogger{}, nil, nil, "")
	if err == nil {
		t.Fatal("客户端用户调用回填 RPC 应被拒绝")
	}
}

func TestRegisterRegistersAllRPCs(t *testing.T) {
	initializer := &fakeInitializer{}
	shop := service.NewShop(nil, nil, nil, nil, true)
	if err := Register(initializer, nil, nil, nil, nil, nil, shop, nil); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	want := []string{
		"daer_health", "auth_wechat_login", "user_update_profile", "user_get_profile",
		"room_create", "room_join", "room_dissolve",
		"game_history_list", "game_history_get",
		"competition_create", "competition_end", "competition_apply", "competition_review",
		"competition_leave", "competition_remove_member", "competition_list",
		"competition_detail", "competition_leaderboard",
		"shop_wallet_get", "shop_products_list", "shop_recharge_create", "shop_recharge_get", "shop_recharge_list",
		"shop_items_list", "shop_item_purchase",
		"admin_backfill_round_storage",
	}
	if len(initializer.ids) != len(want) {
		t.Fatalf("注册 %d 个 RPC, 期望 %d：%v", len(initializer.ids), len(want), initializer.ids)
	}
	got := make(map[string]bool, len(initializer.ids))
	for _, id := range initializer.ids {
		got[id] = true
	}
	for _, id := range want {
		if !got[id] {
			t.Fatalf("缺少 RPC 注册: %s（实际：%v）", id, initializer.ids)
		}
	}
	if len(initializer.paths) != 1 || initializer.paths[0] != "/daer/pay/notify" {
		t.Fatalf("支付回调路径注册异常: %v", initializer.paths)
	}
}

func TestRegisterPropagatesError(t *testing.T) {
	initializer := &fakeInitializer{err: errors.New("boom")}
	if err := Register(initializer, nil, nil, nil, nil, nil, nil, nil); err == nil {
		t.Fatal("RegisterRpc 失败时应返回错误")
	}
}
