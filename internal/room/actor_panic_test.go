package room

import (
	"context"
	"errors"
	"testing"
	"time"

	daerapi "github.com/muque777777/daer_code/api"
)

// TestRoomActorPanicClosesRoom 验证 actor 内命令 panic 会被 recover，
// 房间立即解散且后续 do 返回 ErrRoomClosed，而不是协程死亡后无限阻塞。
func TestRoomActorPanicClosesRoom(t *testing.T) {
	manager := NewManager(Options{
		TickInterval: 10 * time.Millisecond,
	})
	ctx := context.Background()

	owner := newFakeConn("user-panic", "sess-panic")
	if err := manager.Create(ctx, owner, &daerapi.CreateRoomRequest{
		GameMode: "classic", Rounds: 1, Rules: testRules(),
	}); err != nil {
		t.Fatalf("create room: %v", err)
	}
	snapshot := owner.find(func(ev *daerapi.RoomEvent) bool { return ev.GetSnapshot() != nil })
	if snapshot == nil {
		t.Fatal("creator did not receive snapshot")
	}
	roomID := snapshot.GetSnapshot().GetRoom().GetRoomId()
	room := manager.rooms[roomID]
	if room == nil {
		t.Fatalf("room %s not found in manager", roomID)
	}

	if err := room.do(func() { panic("boom") }); !errors.Is(err, ErrRoomClosed) {
		t.Fatalf("panicking do returned %v, want ErrRoomClosed", err)
	}
	if !waitFor(t, 2*time.Second, func() bool { return !manager.Owns(roomID) }) {
		t.Fatal("room was not deregistered after actor panic")
	}
	if err := room.do(func() {}); !errors.Is(err, ErrRoomClosed) {
		t.Fatalf("do after close returned %v, want ErrRoomClosed", err)
	}
}

// 房间因 panic 关闭时必须清理快照与集群元数据，避免重启后把异常房间恢复出来。
func TestRoomActorPanicClearsSnapshotAndOwner(t *testing.T) {
	store := newMemStore()
	removed := make(chan string, 1)
	opts := snapshotOptions(store)
	opts.OnRoomRemoved = func(roomID string) { removed <- roomID }
	manager := NewManager(opts)
	ctx := context.Background()

	owner := newFakeConn("user-panic", "sess-panic")
	if err := manager.Create(ctx, owner, &daerapi.CreateRoomRequest{
		GameMode: "classic", Rounds: 1, Rules: testRules(),
	}); err != nil {
		t.Fatalf("create room: %v", err)
	}
	roomID := owner.find(func(ev *daerapi.RoomEvent) bool {
		return ev.GetSnapshot() != nil
	}).GetSnapshot().GetRoom().GetRoomId()
	room := manager.rooms[roomID]
	if room == nil {
		t.Fatalf("room %s not found in manager", roomID)
	}
	if !waitFor(t, 2*time.Second, func() bool { return store.count() > 0 }) {
		t.Fatal("snapshot was not persisted before panic")
	}

	if err := room.do(func() { panic("boom") }); !errors.Is(err, ErrRoomClosed) {
		t.Fatalf("panicking do returned %v, want ErrRoomClosed", err)
	}
	if !waitFor(t, 2*time.Second, func() bool { return store.count() == 0 }) {
		t.Fatal("snapshot was not deleted after actor panic")
	}
	select {
	case got := <-removed:
		if got != roomID {
			t.Fatalf("OnRoomRemoved got %q, want %q", got, roomID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("OnRoomRemoved was not called after actor panic")
	}
}
