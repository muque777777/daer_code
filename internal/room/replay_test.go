package room

import (
	"context"
	"testing"
	"time"

	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/game"
)

func (c *fakeConn) lastSeq() uint32 {
	frames := c.events()
	if len(frames) == 0 {
		return 0
	}
	return frames[len(frames)-1].seq
}

func maxSeq(conns ...*fakeConn) uint32 {
	var max uint32
	for _, conn := range conns {
		if seq := conn.lastSeq(); seq > max {
			max = seq
		}
	}
	return max
}

func hasSnapshot(c *fakeConn) bool {
	return c.find(func(ev *daerapi.RoomEvent) bool { return ev.GetSnapshot() != nil }) != nil
}

// startTestGame 建房、三人准备并等待牌局进入 playing。
func startTestGame(t *testing.T, manager *Manager, ctx context.Context) ([]*fakeConn, string) {
	t.Helper()
	conns := []*fakeConn{
		newFakeConn("user-1", "sess-1"),
		newFakeConn("user-2", "sess-2"),
		newFakeConn("user-3", "sess-3"),
	}
	if err := manager.Create(ctx, conns[0], &daerapi.CreateRoomRequest{Rules: testRules()}); err != nil {
		t.Fatalf("create: %v", err)
	}
	if !waitFor(t, time.Second, func() bool { return hasSnapshot(conns[0]) }) {
		t.Fatal("creator did not receive snapshot")
	}
	roomID := conns[0].find(func(ev *daerapi.RoomEvent) bool {
		return ev.GetSnapshot() != nil
	}).GetSnapshot().GetRoom().GetRoomId()
	for _, conn := range conns[1:] {
		if err := manager.Join(ctx, conn, roomID, 0, 0, JoinInfo{}); err != nil {
			t.Fatalf("join %s: %v", conn.userID, err)
		}
	}
	for _, conn := range conns {
		if err := manager.Ready(ctx, conn, true, ""); err != nil {
			t.Fatalf("ready %s: %v", conn.userID, err)
		}
	}
	for _, conn := range conns {
		if !waitFor(t, 2*time.Second, func() bool {
			return conn.find(func(ev *daerapi.RoomEvent) bool { return ev.GetStart() != nil }) != nil
		}) {
			t.Fatalf("%s did not receive game start", conn.userID)
		}
	}
	if !waitFor(t, 2*time.Second, func() bool {
		state := conns[0].latestState()
		return state != nil && state.GetPhase() == game.PhasePlaying.String()
	}) {
		t.Fatal("game did not reach playing phase")
	}
	return conns, roomID
}

func replayOptions() Options {
	return Options{
		TickInterval:   10 * time.Millisecond,
		DeclareTimeout: 60 * time.Millisecond,
		ClaimTimeout:   60 * time.Millisecond,
		TurnTimeout:    150 * time.Millisecond,
	}
}

func TestResumeReplaysMissedEvents(t *testing.T) {
	manager := NewManager(replayOptions())
	ctx := context.Background()
	conns, roomID := startTestGame(t, manager, ctx)

	offline := conns[0]
	lastSeq := offline.lastSeq()
	epoch := uint32(offline.lastEpoch())
	manager.Disconnect(offline)

	// 断开后制造新事件：当前行动者在线则主动出牌，否则等待超时自动代打。
	current := int(conns[1].latestState().GetCurrentSeat())
	if current != 0 {
		actor := conns[current]
		if err := manager.Game(ctx, actor, &daerapi.GameCmd{Body: &daerapi.GameCmd_Discard{
			Discard: &daerapi.DiscardRequest{Card: pickDiscard(t, actor.latestState().GetSelfHand())},
		}}); err != nil {
			t.Fatalf("discard while user-1 offline: %v", err)
		}
	}
	onlineMark := maxSeq(conns[1], conns[2])
	if !waitFor(t, 2*time.Second, func() bool { return maxSeq(conns[1], conns[2]) > onlineMark }) {
		t.Fatal("no events generated while user-1 offline")
	}

	reconnect := newFakeConn("user-1", "sess-1-new")
	if err := manager.Resync(ctx, reconnect, roomID, epoch, lastSeq); err != nil {
		t.Fatalf("resync: %v", err)
	}
	frames := reconnect.events()
	if len(frames) == 0 {
		t.Fatal("resume did not replay any events")
	}
	prev := lastSeq
	for _, frame := range frames {
		if uint32(frame.epoch) != epoch {
			t.Fatalf("replayed epoch %d, want %d", frame.epoch, epoch)
		}
		if frame.seq <= prev {
			t.Fatalf("replayed seq %d is not increasing after %d", frame.seq, prev)
		}
		prev = frame.seq
	}
	state := reconnect.latestState()
	if state == nil {
		t.Fatal("resume did not replay a game state")
	}
	if len(state.GetSelfHand()) == 0 {
		t.Fatal("replayed state lost the private hand")
	}
	if !hasSnapshot(reconnect) {
		t.Fatal("resume did not finish with a full snapshot")
	}
}

// 即使没有新事件可补发，重连也必须收到带牌局的全量快照。
func TestResumeSendsSnapshotWithoutNewEvents(t *testing.T) {
	manager := NewManager(replayOptions())
	ctx := context.Background()
	conns, roomID := startTestGame(t, manager, ctx)

	epoch := uint32(conns[0].lastEpoch())
	lastSeq := conns[0].lastSeq()
	reconnect := newFakeConn("user-1", "sess-1-new")
	if err := manager.Resync(ctx, reconnect, roomID, epoch, lastSeq); err != nil {
		t.Fatalf("resync: %v", err)
	}
	if !hasSnapshot(reconnect) {
		t.Fatal("resume without new events did not receive a full snapshot")
	}
	if snap := reconnect.find(func(ev *daerapi.RoomEvent) bool { return ev.GetSnapshot() != nil }).GetSnapshot(); !snap.GetHasGame() {
		t.Fatal("snapshot lost the running game")
	}
}

func TestResumeFallsBackToSnapshot(t *testing.T) {
	manager := NewManager(replayOptions())
	ctx := context.Background()
	conns, roomID := startTestGame(t, manager, ctx)
	lastSeq := conns[0].lastSeq()
	epoch := uint32(conns[0].lastEpoch())

	mismatch := newFakeConn("user-1", "sess-1-a")
	if err := manager.Resync(ctx, mismatch, roomID, epoch+1, lastSeq); err != nil {
		t.Fatalf("resync with mismatched epoch: %v", err)
	}
	if !hasSnapshot(mismatch) {
		t.Fatal("epoch mismatch did not fall back to snapshot")
	}
	if got := uint32(mismatch.lastEpoch()); got != epoch {
		t.Fatalf("fallback snapshot epoch %d, want %d", got, epoch)
	}

	ahead := newFakeConn("user-1", "sess-1-b")
	if err := manager.Resync(ctx, ahead, roomID, epoch, lastSeq+1000); err != nil {
		t.Fatalf("resync with future seq: %v", err)
	}
	if !hasSnapshot(ahead) {
		t.Fatal("future last_seq did not fall back to snapshot")
	}
}

func TestAckTrimsReplayBuffer(t *testing.T) {
	manager := NewManager(replayOptions())
	ctx := context.Background()
	conns, roomID := startTestGame(t, manager, ctx)

	manager.mu.Lock()
	room := manager.rooms[roomID]
	manager.mu.Unlock()
	if room == nil {
		t.Fatal("room not found")
	}

	var ackSeq uint32
	_ = room.do(func() { ackSeq = room.seq })
	for _, conn := range conns {
		manager.Ack(conn, uint32(conn.lastEpoch()), ackSeq)
	}

	var stale int
	_ = room.do(func() {
		for _, ev := range room.replay {
			if ev.seq <= ackSeq {
				stale++
			}
		}
	})
	if stale != 0 {
		t.Fatalf("replay buffer still holds %d acked events", stale)
	}
}
