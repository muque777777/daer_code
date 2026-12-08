package room

import (
	"context"
	"sync"
	"testing"
	"time"

	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/game"
	"github.com/muque777777/daer_code/pkg/database"
)

type fakeHistory struct {
	mu      sync.Mutex
	records []database.RoundRecord
	players [][]database.RoundPlayer
	actions [][]database.RoundAction
}

func (f *fakeHistory) SaveRound(_ context.Context, record database.RoundRecord, players []database.RoundPlayer, actions []database.RoundAction) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.records = append(f.records, record)
	f.players = append(f.players, append([]database.RoundPlayer(nil), players...))
	f.actions = append(f.actions, append([]database.RoundAction(nil), actions...))
	return nil
}

func (f *fakeHistory) wait(t *testing.T, timeout time.Duration) (database.RoundRecord, []database.RoundPlayer, []database.RoundAction) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		f.mu.Lock()
		if len(f.records) > 0 {
			record, players, actions := f.records[0], f.players[0], f.actions[0]
			f.mu.Unlock()
			return record, players, actions
		}
		f.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("round history was not saved")
	return database.RoundRecord{}, nil, nil
}

// startThreePlayerGame 创建房间、加入三人并推进到行牌阶段。
func startThreePlayerGame(t *testing.T, manager *Manager) (string, []*fakeConn) {
	t.Helper()
	ctx := context.Background()
	conns := []*fakeConn{
		newFakeConn("user-1", "sess-1"),
		newFakeConn("user-2", "sess-2"),
		newFakeConn("user-3", "sess-3"),
	}
	if err := manager.Create(ctx, conns[0], &daerapi.CreateRoomRequest{Rules: testRules()}); err != nil {
		t.Fatalf("create: %v", err)
	}
	roomID := conns[0].find(func(ev *daerapi.RoomEvent) bool {
		return ev.GetSnapshot() != nil
	}).GetSnapshot().GetRoom().GetRoomId()
	for _, conn := range conns[1:] {
		if err := manager.Join(ctx, conn, roomID, 0, 0); err != nil {
			t.Fatalf("join: %v", err)
		}
	}
	for _, conn := range conns {
		if err := manager.Ready(ctx, conn, true, ""); err != nil {
			t.Fatalf("ready: %v", err)
		}
	}
	if !waitFor(t, 2*time.Second, func() bool {
		state := conns[0].latestState()
		return state != nil && state.GetPhase() == game.PhasePlaying.String()
	}) {
		t.Fatal("game did not reach playing phase")
	}
	t.Cleanup(manager.Shutdown)
	return roomID, conns
}

func historyManager(store HistoryStore) *Manager {
	opts := snapshotOptions(nil)
	opts.History = store
	return NewManager(opts)
}

func TestDissolveSavesAbortedRoundHistory(t *testing.T) {
	store := &fakeHistory{}
	manager := historyManager(store)
	roomID, conns := startThreePlayerGame(t, manager)

	// 行牌中房主不能单独解散，需走全员投票；这里模拟全票同意。
	for _, conn := range conns {
		if err := manager.VoteDissolve(context.Background(), conn, roomID, true, ""); err != nil {
			t.Fatalf("vote dissolve: %v", err)
		}
	}
	record, players, actions := store.wait(t, 2*time.Second)

	if record.Reason != roundReasonAborted || record.WinnerSeat != -1 || record.DiscarderSeat != -1 {
		t.Fatalf("unexpected aborted record: %+v", record)
	}
	if record.RoomID != roomID || record.RoundID == "" {
		t.Fatalf("unexpected room/round id: %q/%q", record.RoomID, record.RoundID)
	}
	if record.RoundNo != 1 || record.RoundsTotal != 1 || record.DealerSeat != 0 {
		t.Fatalf("unexpected round metadata: %+v", record)
	}
	if record.StartedAt.IsZero() || record.FinishedAt.Before(record.StartedAt) {
		t.Fatalf("unexpected timestamps: start=%v finish=%v", record.StartedAt, record.FinishedAt)
	}
	if len(players) != 3 {
		t.Fatalf("expected 3 players, got %d", len(players))
	}
	for i, player := range players {
		if player.UserID != conns[i].userID {
			t.Fatalf("seat %d user %q, want %q", i, player.UserID, conns[i].userID)
		}
		if player.Delta != 0 || player.MatchTotal != 0 {
			t.Fatalf("aborted round should not score: %+v", player)
		}
	}
	if len(actions) == 0 {
		t.Fatal("aborted round should keep action log")
	}
}

func TestSettlementHistoryUsesRoundAndMatchTotals(t *testing.T) {
	store := &fakeHistory{}
	manager := historyManager(store)
	roomID, conns := startThreePlayerGame(t, manager)

	room := manager.roomFor(conns[0].userID, roomID)
	if room == nil {
		t.Fatal("room not found")
	}
	res := &game.RoundResult{
		WinnerSeat: 0, DiscarderSeat: 2, HuShu: 6, Reason: "hu",
		TotalDeltas: []int{6, -3, -3},
		Score:       game.ScoreResult{Special: "qia", BaoType: "tian_bao"},
	}
	if err := room.do(func() {
		accumulateDeltas(room.totalDeltas, res.TotalDeltas)
		room.finalRound = false
		room.roundPersisted = true
		room.saveRoundHistory(res)
	}); err != nil {
		t.Fatalf("save history: %v", err)
	}

	record, players, actions := store.wait(t, 2*time.Second)
	if record.Reason != "hu" || record.WinnerSeat != 0 || record.DiscarderSeat != 2 || record.HuShu != 6 {
		t.Fatalf("unexpected settlement record: %+v", record)
	}
	if record.Special != "qia" || record.BaoType != "tian_bao" || record.FinalRound {
		t.Fatalf("unexpected settlement flags: %+v", record)
	}
	if len(players) != 3 {
		t.Fatalf("expected 3 players, got %d", len(players))
	}
	want := []int{6, -3, -3}
	for seat, player := range players {
		if player.Delta != want[seat] || player.MatchTotal != want[seat] {
			t.Fatalf("seat %d delta/total = %d/%d, want %d/%d",
				seat, player.Delta, player.MatchTotal, want[seat], want[seat])
		}
	}
	if len(actions) == 0 {
		t.Fatal("settlement should keep action log")
	}
}
