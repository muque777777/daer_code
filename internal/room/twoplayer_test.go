package room

import (
	"context"
	"errors"
	"testing"
	"time"

	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/game"
	"github.com/muque777777/daer_code/internal/protoconv"
)

// TestTwoPlayerRoomCreateJoinAndStart 覆盖二人房：建房人数、满员拒绝第三人、两人准备后按 20/20 发牌。
func TestTwoPlayerRoomCreateJoinAndStart(t *testing.T) {
	manager := NewManager(Options{
		TickInterval:   10 * time.Millisecond,
		DeclareTimeout: 40 * time.Millisecond,
		ClaimTimeout:   40 * time.Millisecond,
		TurnTimeout:    3 * time.Second,
	})
	ctx := context.Background()

	rules := game.DefaultRuleConfig()
	rules.MaxPlayers = 2
	owner := newFakeConn("user-1", "sess-1")
	guest := newFakeConn("user-2", "sess-2")
	third := newFakeConn("user-3", "sess-3")
	if err := manager.Create(ctx, owner, &daerapi.CreateRoomRequest{
		GameMode: "classic", Rounds: 1, Rules: protoconv.RuleConfigToProto(rules),
	}); err != nil {
		t.Fatalf("create two-player room: %v", err)
	}
	snapshot := owner.find(func(ev *daerapi.RoomEvent) bool { return ev.GetSnapshot() != nil })
	if snapshot == nil {
		t.Fatal("creator did not receive snapshot")
	}
	room := snapshot.GetSnapshot().GetRoom()
	roomID := room.GetRoomId()
	if got := room.GetMaxPlayers(); got != 2 {
		t.Fatalf("room max_players = %d, 期望 2", got)
	}
	if got := room.GetRules().GetMaxPlayers(); got != 2 {
		t.Fatalf("rules max_players = %d, 期望 2", got)
	}

	if err := manager.Join(ctx, guest, roomID, 0, 0, JoinInfo{}); err != nil {
		t.Fatalf("second player join: %v", err)
	}
	if err := manager.Join(ctx, third, roomID, 0, 0, JoinInfo{}); !errors.Is(err, ErrRoomFull) {
		t.Fatalf("third player join err = %v, 期望 ErrRoomFull", err)
	}

	for _, conn := range []*fakeConn{owner, guest} {
		if err := manager.Ready(ctx, conn, true, ""); err != nil {
			t.Fatalf("ready %s: %v", conn.userID, err)
		}
	}
	if !waitFor(t, 3*time.Second, func() bool {
		state := owner.latestState()
		return state != nil && state.GetPhase() == game.PhasePlaying.String()
	}) {
		t.Fatal("two-player game did not reach playing phase")
	}
	state := owner.latestState()
	if got := len(state.GetPlayers()); got != 2 {
		t.Fatalf("game players = %d, 期望 2", got)
	}
	if got := state.GetSelfSeat(); got != 0 {
		t.Fatalf("owner self_seat = %d, 期望 0", got)
	}
	if got := len(state.GetSelfHand()); got != 21 {
		t.Fatalf("庄家手牌 = %d, 期望 21", got)
	}
	if got := state.GetWallRemain(); got != 39 {
		t.Fatalf("牌墙 = %d, 期望 39", got)
	}
	if got := state.GetPlayers()[1].GetHandCount(); got != 20 {
		t.Fatalf("闲家手牌 = %d, 期望 20", got)
	}
}
