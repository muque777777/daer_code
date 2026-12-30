package room

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/game"
)

type memStore struct {
	mu   sync.Mutex
	data map[string][]byte
}

func newMemStore() *memStore {
	return &memStore{data: make(map[string][]byte)}
}

func (s *memStore) Save(_ context.Context, roomID string, data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data[roomID] = append([]byte(nil), data...)
	return nil
}

func (s *memStore) Delete(_ context.Context, roomID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.data, roomID)
	return nil
}

func (s *memStore) LoadAll(_ context.Context) (map[string][]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := make(map[string][]byte, len(s.data))
	for id, data := range s.data {
		result[id] = append([]byte(nil), data...)
	}
	return result, nil
}

func (s *memStore) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.data)
}

func snapshotOptions(store SnapshotStore) Options {
	return Options{
		TickInterval:     10 * time.Millisecond,
		DeclareTimeout:   40 * time.Millisecond,
		ClaimTimeout:     40 * time.Millisecond,
		TurnTimeout:      2 * time.Second,
		Snapshots:        store,
		SnapshotInterval: 20 * time.Millisecond,
	}
}

func TestManagerRecoversRoomSnapshot(t *testing.T) {
	store := newMemStore()
	manager := NewManager(snapshotOptions(store))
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
		return state != nil && state.GetPhase() != "declaring" && state.GetPhase() != ""
	}) {
		t.Fatal("game did not progress past declaring")
	}
	before := conns[0].latestState()
	originalEpoch := conns[0].lastEpoch()

	// 模拟进程崩溃：停止 actor 但不删快照。
	manager.Shutdown()
	if store.count() == 0 {
		t.Fatal("no snapshot persisted before shutdown")
	}

	recovered := NewManager(snapshotOptions(store))
	if err := recovered.Recover(ctx); err != nil {
		t.Fatalf("recover: %v", err)
	}
	reconnect := newFakeConn("user-1", "sess-1-new")
	if err := recovered.Join(ctx, reconnect, roomID, 0, 0, JoinInfo{}); err != nil {
		t.Fatalf("rejoin recovered room: %v", err)
	}
	snapshotEvent := reconnect.find(func(ev *daerapi.RoomEvent) bool {
		return ev.GetSnapshot() != nil
	})
	if snapshotEvent == nil {
		t.Fatal("recovered room did not send snapshot")
	}
	if got := reconnect.lastEpoch(); got != originalEpoch+1 {
		t.Fatalf("expected epoch %d after recovery, got %d", originalEpoch+1, got)
	}
	snapshot := snapshotEvent.GetSnapshot()
	if !snapshot.GetHasGame() {
		t.Fatal("recovered snapshot lost game state")
	}
	if got, want := snapshot.GetGame().GetPhase(), before.GetPhase(); got != want {
		t.Fatalf("recovered phase %q, want %q", got, before.GetPhase())
	}
	if got, want := len(snapshot.GetGame().GetSelfHand()), len(before.GetSelfHand()); got != want {
		t.Fatalf("recovered hand size %d, want %d", got, want)
	}
}

// 恢复的房间也必须初始化去重表，否则首条带 client_msg_id 的指令会让房间 panic 关房。
func TestRecoveredRoomHandlesClientMsgDedup(t *testing.T) {
	store := newMemStore()
	manager := NewManager(snapshotOptions(store))
	ctx := context.Background()

	creator := newFakeConn("user-1", "sess-1")
	if err := manager.Create(ctx, creator, &daerapi.CreateRoomRequest{Rules: testRules()}); err != nil {
		t.Fatalf("create: %v", err)
	}
	roomID := creator.find(func(ev *daerapi.RoomEvent) bool {
		return ev.GetSnapshot() != nil
	}).GetSnapshot().GetRoom().GetRoomId()
	manager.Shutdown()

	recovered := NewManager(snapshotOptions(store))
	if err := recovered.Recover(ctx); err != nil {
		t.Fatalf("recover: %v", err)
	}
	conn := newFakeConn("user-1", "sess-1-new")
	if err := recovered.Join(ctx, conn, roomID, 0, 0, JoinInfo{}); err != nil {
		t.Fatalf("rejoin recovered room: %v", err)
	}
	if err := recovered.Ready(ctx, conn, true, "msg-1"); err != nil {
		t.Fatalf("ready on recovered room: %v", err)
	}
	// 同一条 client_msg_id 重复提交应被去重拒绝，而不是再次执行。
	if err := recovered.Ready(ctx, conn, true, "msg-1"); !errors.Is(err, ErrDuplicateRequest) {
		t.Fatalf("duplicate ready: got %v, want ErrDuplicateRequest", err)
	}
}

// 恢复出的房间必须初始化所有 map，尤其是 actor 指令路径会直接写入的去重表与 ack 表。
func TestRestoreRoomInitializesMaps(t *testing.T) {
	base := roomSnapshot{
		Version:     snapshotVersion,
		RoomID:      "room-maps",
		OwnerID:     "user-1",
		GameMode:    "classic",
		Rounds:      1,
		Status:      StatusWaiting,
		TotalDeltas: make([]int, defaultMaxPlayers),
		Members: []memberSnapshot{
			{UserID: "user-1", Nickname: "a", Seat: 0},
			{UserID: "user-2", Nickname: "b", Seat: 1},
			{UserID: "user-3", Nickname: "c", Seat: 2},
		},
	}
	opts := snapshotOptions(newMemStore())
	opts.applyDefaults()
	waiting, err := restoreRoom(base, opts)
	if err != nil {
		t.Fatalf("restore waiting room: %v", err)
	}
	assertRoomMapsInitialized(t, waiting)

	engine := game.NewEngine([]string{"user-1", "user-2", "user-3"}, game.DefaultRuleConfig(), 0, 42)
	if err := engine.Start(); err != nil {
		t.Fatalf("start engine: %v", err)
	}
	if engine.Phase() == game.PhaseDeclaring {
		engine.ExpireDeclare(time.Now().Add(time.Hour))
	}
	state := engine.ExportState()
	base.Status = StatusPlaying
	base.Engine = &state
	playing, err := restoreRoom(base, opts)
	if err != nil {
		t.Fatalf("restore playing room: %v", err)
	}
	assertRoomMapsInitialized(t, playing)
	if playing.engine == nil {
		t.Fatal("playing room lost engine state")
	}
}

func assertRoomMapsInitialized(t *testing.T, room *Room) {
	t.Helper()
	if room.members == nil {
		t.Fatal("members map is nil")
	}
	if room.acks == nil {
		t.Fatal("acks map is nil")
	}
	if room.dedup == nil {
		t.Fatal("dedup map is nil")
	}
}

func TestRestoreRoomKeepsCircleState(t *testing.T) {
	base := roomSnapshot{
		Version:         snapshotVersion,
		RoomID:          "room-circle",
		OwnerID:         "user-1",
		GameMode:        "classic",
		Rounds:          1,
		Status:          StatusWaiting,
		TotalDeltas:     make([]int, defaultMaxPlayers),
		CircleIndex:     3,
		CircleStartDeal: 2,
		Members: []memberSnapshot{
			{UserID: "user-1", Nickname: "a", Seat: 0},
			{UserID: "user-2", Nickname: "b", Seat: 1},
			{UserID: "user-3", Nickname: "c", Seat: 2},
		},
	}
	opts := snapshotOptions(newMemStore())
	opts.applyDefaults()
	restored, err := restoreRoom(base, opts)
	if err != nil {
		t.Fatalf("restore room: %v", err)
	}
	if restored.circleIndex != 3 || restored.circleStartDeal != 2 {
		t.Fatalf("圈状态未恢复: index=%d startDeal=%d", restored.circleIndex, restored.circleStartDeal)
	}
}

func TestAdvanceCircleOnDealerReturn(t *testing.T) {
	r := &Room{circleIndex: 0, circleStartDeal: 0}
	r.advanceCircle(0, 0) // 连庄不换圈
	if r.circleIndex != 0 {
		t.Fatalf("连庄不应换圈: %d", r.circleIndex)
	}
	r.advanceCircle(0, 1) // 庄家移动但未回到起始庄
	if r.circleIndex != 0 {
		t.Fatalf("未跑完一圈不应换圈: %d", r.circleIndex)
	}
	r.advanceCircle(1, 0) // 庄家回到本圈起始庄
	if r.circleIndex != 1 {
		t.Fatalf("跑完一圈应切到下一张圈牌: %d", r.circleIndex)
	}
	r.circleIndex = len(game.CircleCards) - 1
	r.advanceCircle(2, 0)
	if r.circleIndex != 0 {
		t.Fatalf("圈牌应循环回大贰: %d", r.circleIndex)
	}
}

func TestRecoverHonorsClaimRoom(t *testing.T) {
	store := newMemStore()
	ctx := context.Background()

	creator := newFakeConn("user-1", "sess-1")
	first := NewManager(snapshotOptions(store))
	if err := first.Create(ctx, creator, &daerapi.CreateRoomRequest{Rules: testRules()}); err != nil {
		t.Fatalf("create: %v", err)
	}
	snapshot := creator.find(func(ev *daerapi.RoomEvent) bool { return ev.GetSnapshot() != nil })
	roomID := snapshot.GetSnapshot().GetRoom().GetRoomId()
	originalEpoch := creator.lastEpoch()
	first.Shutdown()

	// 属主仍存活时不接管，快照必须保留。
	skippedOpts := snapshotOptions(store)
	skippedOpts.ClaimRoom = func(context.Context, string) (bool, error) { return false, nil }
	skipped := NewManager(skippedOpts)
	if err := skipped.Recover(ctx); err != nil {
		t.Fatalf("recover: %v", err)
	}
	if store.count() != 1 {
		t.Fatalf("snapshot removed although claim was refused, remaining %d", store.count())
	}
	if err := skipped.Join(ctx, newFakeConn("user-1", "sess-1-b"), roomID, 0, 0, JoinInfo{}); err != ErrRoomNotFound {
		t.Fatalf("room recovered without claim, join error: %v", err)
	}

	// 接管成功后恢复房间，epoch+1。
	claimedOpts := snapshotOptions(store)
	claimedOpts.ClaimRoom = func(context.Context, string) (bool, error) { return true, nil }
	claimed := NewManager(claimedOpts)
	if err := claimed.Recover(ctx); err != nil {
		t.Fatalf("recover: %v", err)
	}
	reconnect := newFakeConn("user-1", "sess-1-c")
	if err := claimed.Join(ctx, reconnect, roomID, 0, 0, JoinInfo{}); err != nil {
		t.Fatalf("rejoin claimed room: %v", err)
	}
	if got := reconnect.lastEpoch(); got != originalEpoch+1 {
		t.Fatalf("expected epoch %d after claim, got %d", originalEpoch+1, got)
	}
	if reconnect.find(func(ev *daerapi.RoomEvent) bool { return ev.GetSnapshot() != nil }) == nil {
		t.Fatal("claimed room did not send snapshot")
	}
}

func TestOfflineRoomDissolves(t *testing.T) {
	store := newMemStore()
	opts := snapshotOptions(store)
	opts.OfflineTimeout = 200 * time.Millisecond
	manager := NewManager(opts)
	ctx := context.Background()

	owner := newFakeConn("owner", "s-owner")
	if err := manager.Create(ctx, owner, &daerapi.CreateRoomRequest{Rules: testRules()}); err != nil {
		t.Fatalf("create: %v", err)
	}
	roomID := owner.find(func(ev *daerapi.RoomEvent) bool {
		return ev.GetSnapshot() != nil
	}).GetSnapshot().GetRoom().GetRoomId()

	// 成员仍在线时不能被掉线兜底误杀。
	time.Sleep(3 * opts.OfflineTimeout)
	if !manager.Owns(roomID) {
		t.Fatal("room dissolved although its member is still online")
	}

	manager.Disconnect(owner)
	// 非行牌状态同样保留座位，等待玩家重连。
	time.Sleep(60 * time.Millisecond)
	if !manager.Owns(roomID) {
		t.Fatal("room dissolved before offline grace elapsed")
	}
	if !waitFor(t, time.Second, func() bool { return !manager.Owns(roomID) }) {
		t.Fatal("room with all members offline was not dissolved")
	}
	if !waitFor(t, time.Second, func() bool { return store.count() == 0 }) {
		t.Fatalf("offline room snapshot was not removed, remaining %d", store.count())
	}
}

func TestRecoverDiscardsStaleSnapshot(t *testing.T) {
	store := newMemStore()
	manager := NewManager(snapshotOptions(store))
	ctx := context.Background()

	owner := newFakeConn("owner", "s-owner")
	if err := manager.Create(ctx, owner, &daerapi.CreateRoomRequest{Rules: testRules()}); err != nil {
		t.Fatalf("create: %v", err)
	}
	roomID := owner.find(func(ev *daerapi.RoomEvent) bool {
		return ev.GetSnapshot() != nil
	}).GetSnapshot().GetRoom().GetRoomId()
	manager.Shutdown()

	items, err := store.LoadAll(ctx)
	if err != nil {
		t.Fatalf("load snapshots: %v", err)
	}
	var snapshot roomSnapshot
	if err := json.Unmarshal(items[roomID], &snapshot); err != nil {
		t.Fatalf("unmarshal snapshot: %v", err)
	}
	snapshot.LastActionAt = time.Now().Add(-2 * time.Hour)
	data, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	if err := store.Save(ctx, roomID, data); err != nil {
		t.Fatalf("save stale snapshot: %v", err)
	}

	recovered := NewManager(snapshotOptions(store))
	if err := recovered.Recover(ctx); err != nil {
		t.Fatalf("recover: %v", err)
	}
	if recovered.Owns(roomID) {
		t.Fatal("stale room snapshot should not be recovered")
	}
	if store.count() != 0 {
		t.Fatalf("stale snapshot was not deleted, remaining %d", store.count())
	}
}

func TestDissolveRemovesSnapshot(t *testing.T) {
	store := newMemStore()
	manager := NewManager(snapshotOptions(store))
	ctx := context.Background()

	owner := newFakeConn("owner", "s-owner")
	if err := manager.Create(ctx, owner, &daerapi.CreateRoomRequest{Rules: testRules()}); err != nil {
		t.Fatalf("create: %v", err)
	}
	if !waitFor(t, time.Second, func() bool { return store.count() == 1 }) {
		t.Fatalf("expected 1 snapshot after create, got %d", store.count())
	}
	roomID := owner.find(func(ev *daerapi.RoomEvent) bool {
		return ev.GetSnapshot() != nil
	}).GetSnapshot().GetRoom().GetRoomId()
	if err := manager.Dissolve(ctx, owner, roomID, ""); err != nil {
		t.Fatalf("dissolve: %v", err)
	}
	if !waitFor(t, time.Second, func() bool { return store.count() == 0 }) {
		t.Fatalf("snapshot was not deleted, remaining %d", store.count())
	}

	recovered := NewManager(snapshotOptions(store))
	if err := recovered.Recover(ctx); err != nil {
		t.Fatalf("recover: %v", err)
	}
	reconnect := newFakeConn("owner", "s-owner-2")
	if err := recovered.Join(ctx, reconnect, roomID, 0, 0, JoinInfo{}); err != ErrRoomNotFound {
		t.Fatalf("dissolved room was recovered, join error: %v", err)
	}
}
