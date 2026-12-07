package cluster

import (
	"context"
	"testing"
	"time"
)

// TestRedisBackendIntegration 验证属主注册表与 Pub/Sub 在真实 Redis 上的行为；
// 使用 DB 15 隔离，Redis 不可用时跳过。
func TestRedisBackendIntegration(t *testing.T) {
	backend := NewRedisBackend("127.0.0.1:6379", "", 15)
	defer backend.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := backend.Ping(ctx); err != nil {
		t.Skipf("redis unavailable: %v", err)
	}

	const (
		roomID = "test-cluster-room"
		nodeA  = "test-node-a"
		nodeB  = "test-node-b"
	)
	cleanup := func() {
		_ = backend.ClearRoomOwner(context.Background(), roomID)
		_ = backend.RemoveNode(context.Background(), nodeA)
		_ = backend.RemoveNode(context.Background(), nodeB)
	}
	cleanup()
	defer cleanup()

	if err := backend.Heartbeat(ctx, NodeInfo{ID: nodeA}); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	if alive, err := backend.NodeAlive(ctx, nodeA); err != nil || !alive {
		t.Fatalf("node should be alive, alive=%v err=%v", alive, err)
	}

	ok, err := backend.ReserveRoom(ctx, roomID, nodeA)
	if err != nil || !ok {
		t.Fatalf("reserve room: ok=%v err=%v", ok, err)
	}
	if ok, err = backend.ReserveRoom(ctx, roomID, nodeB); err != nil || ok {
		t.Fatalf("second reserve should fail: ok=%v err=%v", ok, err)
	}
	if owner, err := backend.RoomOwner(ctx, roomID); err != nil || owner != nodeA {
		t.Fatalf("unexpected owner %q err=%v", owner, err)
	}

	// 属主存活时不能被接管。
	if claimed, err := backend.ClaimRoom(ctx, roomID, nodeB); err != nil || claimed {
		t.Fatalf("claim with live owner: claimed=%v err=%v", claimed, err)
	}
	if err := backend.RemoveNode(ctx, nodeA); err != nil {
		t.Fatalf("remove node: %v", err)
	}
	if claimed, err := backend.ClaimRoom(ctx, roomID, nodeB); err != nil || !claimed {
		t.Fatalf("claim after owner removed: claimed=%v err=%v", claimed, err)
	}
	if owner, err := backend.RoomOwner(ctx, roomID); err != nil || owner != nodeB {
		t.Fatalf("unexpected owner after claim %q err=%v", owner, err)
	}
	if err := backend.ClearRoomOwner(ctx, roomID); err != nil {
		t.Fatalf("clear owner: %v", err)
	}
	if owner, err := backend.RoomOwner(ctx, roomID); err != nil || owner != "" {
		t.Fatalf("owner should be empty, got %q err=%v", owner, err)
	}

	// Pub/Sub 投递到目标节点。
	received := make(chan string, 1)
	subCtx, stopSub := context.WithCancel(ctx)
	subDone := make(chan error, 1)
	go func() {
		subDone <- backend.Subscribe(subCtx, nodeB, func(data []byte) {
			select {
			case received <- string(data):
			default:
			}
		})
	}()
	defer func() {
		stopSub()
		<-subDone
	}()

	deadline := time.Now().Add(3 * time.Second)
	for {
		if err := backend.Publish(ctx, nodeB, []byte("ping")); err != nil {
			t.Fatalf("publish: %v", err)
		}
		select {
		case got := <-received:
			if got != "ping" {
				t.Fatalf("unexpected payload %q", got)
			}
			return
		case <-time.After(20 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			t.Fatal("subscription did not receive published message")
		}
	}
}
