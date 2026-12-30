package cache

import (
	"context"
	"testing"
	"time"
)

func TestRoomSnapshotStoreIntegration(t *testing.T) {
	store := NewRoomSnapshotStore("127.0.0.1:6379", "", 15)
	defer store.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := store.Ping(ctx); err != nil {
		t.Skipf("redis unavailable: %v", err)
	}
	if err := store.Delete(ctx, "test-room-a"); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if err := store.Save(ctx, "test-room-a", []byte(`{"v":1}`)); err != nil {
		t.Fatalf("save: %v", err)
	}
	all, err := store.LoadAll(ctx)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if got := string(all["test-room-a"]); got != `{"v":1}` {
		t.Fatalf("unexpected value %q", got)
	}
	if err := store.Delete(ctx, "test-room-a"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	all, err = store.LoadAll(ctx)
	if err != nil {
		t.Fatalf("load after delete: %v", err)
	}
	if _, ok := all["test-room-a"]; ok {
		t.Fatal("snapshot still present after delete")
	}
}
