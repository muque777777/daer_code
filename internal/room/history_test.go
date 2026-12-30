package room

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/game"
	"github.com/muque777777/daer_code/pkg/database"
)

type fakeHistory struct {
	mu       sync.Mutex
	records  []database.RoundRecord
	players  [][]database.RoundPlayer
	actions  [][]database.RoundAction
	sessions []database.SessionRecord
}

func (f *fakeHistory) SaveRound(_ context.Context, record database.RoundRecord, players []database.RoundPlayer, actions []database.RoundAction) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.records = append(f.records, record)
	f.players = append(f.players, append([]database.RoundPlayer(nil), players...))
	f.actions = append(f.actions, append([]database.RoundAction(nil), actions...))
	return nil
}

func (f *fakeHistory) SaveSession(_ context.Context, record database.SessionRecord, _ []database.SessionPlayer) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sessions = append(f.sessions, record)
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

func (f *fakeHistory) waitSession(t *testing.T, timeout time.Duration) database.SessionRecord {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		f.mu.Lock()
		if len(f.sessions) > 0 {
			record := f.sessions[0]
			f.mu.Unlock()
			return record
		}
		f.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("session history was not saved")
	return database.SessionRecord{}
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
		if err := manager.Join(ctx, conn, roomID, 0, 0, JoinInfo{}); err != nil {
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
	if record.RoundNo != 1 || record.RoundsTotal != 4 || record.DealerSeat != 0 {
		t.Fatalf("unexpected round metadata: %+v", record)
	}
	if record.Rules == nil || record.Rules.Region != 1 || record.Rules.BaseScore != 2 ||
		record.Rules.Cap != 32 || record.Rules.MaxPlayers != 3 || !record.Rules.SelfDrawDouble {
		t.Fatalf("unexpected room rules snapshot: %+v", record.Rules)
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
		WinnerSeat: 0, DiscarderSeat: 2, HuShu: 6, Reason: "hu", Seq: 1, WinType: game.WinDiscard,
		TotalDeltas: []int{6, -3, -3},
		Score: game.ScoreResult{
			Special: "qia", Fan: 4, Points: 48,
			Patterns:   []string{"qia_hu", "tian_bao"},
			FanDetails: []game.FanItem{{Pattern: "qia_hu", Fan: 2}, {Pattern: "tian_bao", Fan: 2}},
			HuDetails:  []game.HuItem{{Kind: game.MeldPeng, Hu: 9}, {Kind: game.MeldChi, Hu: 6}, {Kind: game.MeldPair, Hu: 0}},
			Deltas:     []int{6, -3, -3},
		},
		ReadyDetails: []game.ReadyDetail{{
			Seat: 1, Ting: true, WinCard: game.Card{Suit: game.SuitLower, Rank: 8},
			HuShu: 16, Fan: 8, Points: 96, Delta: 192,
			Patterns:   []string{"kun_hu", "check_extra"},
			FanDetails: []game.FanItem{{Pattern: "kun_hu", Fan: 4}, {Pattern: "check_extra", Fan: 2}},
			HuDetails:  []game.HuItem{{Kind: game.MeldPeng, Hu: 9}, {Kind: game.MeldPair, Hu: 0}},
		}},
	}
	if err := room.do(func() {
		accumulateDeltas(room.totalDeltas, res.TotalDeltas)
		room.finalRound = false
		room.roundPersisted = true
		room.recordRoundSettle(res)
		room.saveRoundHistory(res)
	}); err != nil {
		t.Fatalf("save history: %v", err)
	}

	record, players, actions := store.wait(t, 2*time.Second)
	if record.Reason != "hu" || record.WinnerSeat != 0 || record.DiscarderSeat != 2 || record.HuShu != 6 {
		t.Fatalf("unexpected settlement record: %+v", record)
	}
	var settles []database.RoundSettle
	if err := json.Unmarshal([]byte(record.SettleJSON), &settles); err != nil {
		t.Fatalf("decode settle json: %v", err)
	}
	if len(settles) != 1 || settles[0].Fan != 4 || settles[0].Points != 48 || settles[0].WinType != "discard" {
		t.Fatalf("unexpected settle detail: %+v", settles)
	}
	if len(settles[0].FanDetails) != 2 || settles[0].FanDetails[1].Pattern != "tian_bao" {
		t.Fatalf("unexpected fan details: %+v", settles[0].FanDetails)
	}
	if len(settles[0].HuDetails) != 3 || settles[0].HuDetails[0].Hu != 9 {
		t.Fatalf("unexpected hu details: %+v", settles[0].HuDetails)
	}
	if len(settles[0].ReadyDetails) != 1 {
		t.Fatalf("unexpected ready details: %+v", settles[0].ReadyDetails)
	}
	ready := settles[0].ReadyDetails[0]
	if ready.Seat != 1 || !ready.Ting || ready.Points != 96 || ready.Delta != 192 {
		t.Fatalf("unexpected ready item: %+v", ready)
	}
	var winCards []struct {
		Suit int `json:"suit"`
		Rank int `json:"rank"`
	}
	if err := json.Unmarshal([]byte(ready.WinCard), &winCards); err != nil || len(winCards) != 1 || winCards[0].Rank != 8 {
		t.Fatalf("unexpected ready win card: %q err=%v", ready.WinCard, err)
	}
	if len(ready.FanDetails) != 2 || ready.FanDetails[1].Pattern != "check_extra" {
		t.Fatalf("unexpected ready fan details: %+v", ready.FanDetails)
	}
	if len(ready.HuDetails) != 2 || ready.HuDetails[0].Hu != 9 {
		t.Fatalf("unexpected ready hu details: %+v", ready.HuDetails)
	}
	if record.Special != "qia" || record.BaoType != "" || record.FinalRound {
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

// TestCompletedSessionBroadcastsSettlementAndSavesHistory 打满一场后广播场结算并落库。
func TestCompletedSessionBroadcastsSettlementAndSavesHistory(t *testing.T) {
	store := &fakeHistory{}
	manager := historyManager(store)
	roomID, conns := startThreePlayerGame(t, manager)
	room := manager.roomFor(conns[0].userID, roomID)
	mark := conns[0].count()

	var totalRounds int
	if err := room.do(func() {
		totalRounds = room.rounds
		room.sessionID = "session-1"
		room.sessionStartedAt = time.Now().Add(-time.Minute)
		room.round = room.rounds
		room.totalDeltas = []int{10, -4, -6}
		room.roundSettled = true
		room.status = StatusPlaying
		room.settleSessionLocked("completed", true)
		room.resetSession()
		room.broadcastRoomState()
	}); err != nil {
		t.Fatalf("settle session: %v", err)
	}

	event := conns[0].findAfter(mark, func(ev *daerapi.RoomEvent) bool {
		return ev.GetSessionResult() != nil
	})
	if event == nil {
		t.Fatal("session result was not broadcast")
	}
	result := event.GetSessionResult()
	if got := result.GetSessionId(); got != "session-1" {
		t.Fatalf("session id = %q, want session-1", got)
	}
	if result.GetAborted() {
		t.Fatal("completed session should not be aborted")
	}
	if got := result.GetCompletedRounds(); got != int32(totalRounds) {
		t.Fatalf("completed rounds = %d, want %d", got, totalRounds)
	}
	if got := len(result.GetScores()); got != 3 {
		t.Fatalf("scores = %d, want 3", got)
	}
	if got := result.GetRanks(); len(got) != 3 || got[0] != 1 || got[1] != 2 || got[2] != 3 {
		t.Fatalf("ranks = %v, want [1 2 3]", got)
	}

	record := store.waitSession(t, 2*time.Second)
	if record.SessionID != "session-1" || record.Aborted || record.EndReason != "completed" {
		t.Fatalf("unexpected session record: %+v", record)
	}
	if record.CompletedRounds != record.RoundsTotal || record.RoundsTotal == 0 {
		t.Fatalf("unexpected session rounds: completed=%d total=%d", record.CompletedRounds, record.RoundsTotal)
	}
}

// TestVoteDissolveSavesAbortedSession 行牌中投票解散时按中断场落库，并与 RoomClosed 摘要一致。
func TestVoteDissolveSavesAbortedSession(t *testing.T) {
	store := &fakeHistory{}
	manager := historyManager(store)
	roomID, conns := startThreePlayerGame(t, manager)
	ctx := context.Background()

	for _, conn := range conns {
		if err := manager.VoteDissolve(ctx, conn, roomID, true, ""); err != nil {
			t.Fatalf("vote dissolve %s: %v", conn.userID, err)
		}
	}
	closed := conns[0].find(func(ev *daerapi.RoomEvent) bool { return ev.GetClosed() != nil })
	if closed == nil {
		t.Fatal("room closed event not broadcast")
	}
	summary := closed.GetClosed().GetSummary()
	if summary == nil || summary.GetSessionId() == "" {
		t.Fatalf("closed summary should carry session id, got %+v", summary)
	}

	record := store.waitSession(t, 2*time.Second)
	if !record.Aborted || record.EndReason != "voted" {
		t.Fatalf("unexpected aborted session record: %+v", record)
	}
	if record.SessionID != summary.GetSessionId() {
		t.Fatalf("session id mismatch: record=%q summary=%q", record.SessionID, summary.GetSessionId())
	}
	if record.CompletedRounds != int(summary.GetCompletedRounds()) {
		t.Fatalf("completed rounds mismatch: record=%d summary=%d", record.CompletedRounds, summary.GetCompletedRounds())
	}
}
