package room

import (
	"context"
	"testing"

	daerapi "github.com/muque777777/daer_code/api"
)

func TestManagerSnapshotRooms(t *testing.T) {
	manager := NewManager(Options{})
	owner := newFakeConn("owner", "sess-owner")
	if err := manager.Create(context.Background(), owner, &daerapi.CreateRoomRequest{Rules: testRules()}); err != nil {
		t.Fatalf("create: %v", err)
	}
	defer manager.Shutdown()

	if got := manager.CountRooms(); got != 1 {
		t.Fatalf("CountRooms = %d, want 1", got)
	}
	views := manager.SnapshotRooms()
	if len(views) != 1 {
		t.Fatalf("SnapshotRooms len = %d, want 1", len(views))
	}
	view := views[0]
	if view.RoomID == "" || view.OwnerID != "owner" {
		t.Fatalf("unexpected room view: %+v", view)
	}
	if view.Players != 1 || view.Online != 1 {
		t.Fatalf("players/online = %d/%d, want 1/1", view.Players, view.Online)
	}
	if view.Status != StatusWaiting {
		t.Fatalf("status = %q, want %q", view.Status, StatusWaiting)
	}
	if got := manager.RoomOf("owner"); got != view.RoomID {
		t.Fatalf("RoomOf = %q, want %q", got, view.RoomID)
	}
	if got := manager.RoomOf("missing"); got != "" {
		t.Fatalf("RoomOf missing = %q, want empty", got)
	}
}
