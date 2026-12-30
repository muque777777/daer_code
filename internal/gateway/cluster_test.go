package gateway

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/cluster"
	"github.com/muque777777/daer_code/internal/game"
	"github.com/muque777777/daer_code/internal/protocol"
	"github.com/muque777777/daer_code/internal/protoconv"
	"github.com/muque777777/daer_code/internal/room"
)

type clusterFrame struct {
	kind  protocol.Kind
	epoch uint16
	seq   uint32
	ev    *daerapi.RoomEvent
}

// clusterConn 记录经集群通道投递到本节点的下行帧。
type clusterConn struct {
	userID    string
	sessionID string

	mu     sync.Mutex
	frames []clusterFrame
}

func newClusterConn(userID, sessionID string) *clusterConn {
	return &clusterConn{userID: userID, sessionID: sessionID}
}

func (c *clusterConn) UserID() string { return c.userID }

func (c *clusterConn) SessionID() string { return c.sessionID }

func (c *clusterConn) SendFrame(kind protocol.Kind, epoch uint16, seq uint32, payload []byte) error {
	ev := &daerapi.RoomEvent{}
	if err := proto.Unmarshal(payload, ev); err != nil {
		return err
	}
	c.mu.Lock()
	c.frames = append(c.frames, clusterFrame{kind: kind, epoch: epoch, seq: seq, ev: ev})
	c.mu.Unlock()
	return nil
}

func (c *clusterConn) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.frames)
}

func (c *clusterConn) latestState() *daerapi.GameState {
	c.mu.Lock()
	defer c.mu.Unlock()
	var latest *daerapi.GameState
	for _, frame := range c.frames {
		if state := frame.ev.GetState(); state != nil {
			latest = state
		}
	}
	return latest
}

func (c *clusterConn) waitFrom(mark int, pred func(*daerapi.RoomEvent) bool, timeout time.Duration) *daerapi.RoomEvent {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		for i := mark; i < len(c.frames); i++ {
			if pred(c.frames[i].ev) {
				found := c.frames[i].ev
				c.mu.Unlock()
				return found
			}
		}
		c.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
	return nil
}

type clusterTestNode struct {
	node    *cluster.Node
	manager *room.Manager
	router  *ClusterRouter
	dir     *sessionDirectory
}

func newClusterTestNode(backend *cluster.MemoryBackend, id string) *clusterTestNode {
	node := cluster.NewNode(cluster.Options{ID: id, Registry: backend, Transport: backend})
	manager := room.NewManager(room.Options{
		TickInterval:   10 * time.Millisecond,
		DeclareTimeout: 40 * time.Millisecond,
		ClaimTimeout:   40 * time.Millisecond,
		TurnTimeout:    2 * time.Second,
		ReserveRoom: func(roomID string) (bool, error) {
			return backend.ReserveRoom(context.Background(), roomID, node.ID())
		},
		ClaimRoom: func(ctx context.Context, roomID string) (bool, error) {
			return backend.ClaimRoom(ctx, roomID, node.ID())
		},
		OnRoomRemoved: func(roomID string) {
			_ = backend.ClearRoomOwner(context.Background(), roomID)
		},
	})
	router := NewClusterRouter(manager, node, nil)
	dir := newSessionDirectory()
	router.BindSessions(dir)
	node.SetExecutor(router)
	return &clusterTestNode{node: node, manager: manager, router: router, dir: dir}
}

func startClusterTestNodes(t *testing.T, backend *cluster.MemoryBackend, nodes ...*clusterTestNode) context.Context {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	for _, n := range nodes {
		if err := n.node.Start(ctx); err != nil {
			t.Fatalf("start node %s: %v", n.node.ID(), err)
		}
	}
	for _, n := range nodes {
		if err := backend.WaitSubscribed(ctx, n.node.ID()); err != nil {
			t.Fatalf("wait node %s subscribed: %v", n.node.ID(), err)
		}
	}
	t.Cleanup(func() {
		for _, n := range nodes {
			n.node.Stop()
			n.manager.Shutdown()
		}
	})
	return ctx
}

func TestCrossNodeRoutesCommandsAndFrames(t *testing.T) {
	backend := cluster.NewMemoryBackend()
	a := newClusterTestNode(backend, "node-a")
	b := newClusterTestNode(backend, "node-b")
	ctx := startClusterTestNodes(t, backend, a, b)

	owner := newClusterConn("user-1", "sess-1")
	a.dir.register(owner.sessionID, owner)
	rules := protoconv.RuleConfigToProto(game.DefaultRuleConfig())
	if err := a.router.Create(ctx, owner, &daerapi.CreateRoomRequest{
		GameMode: "classic",
		Rounds:   1,
		Rules:    rules,
	}); err != nil {
		t.Fatalf("create room: %v", err)
	}
	snapshot := owner.waitFrom(0, func(ev *daerapi.RoomEvent) bool { return ev.GetSnapshot() != nil }, 3*time.Second)
	if snapshot == nil {
		t.Fatal("creator did not receive snapshot")
	}
	roomID := snapshot.GetSnapshot().GetRoom().GetRoomId()

	// 远端玩家进房：指令转发到属主节点，快照经集群通道回投本节点。
	guest := newClusterConn("user-2", "sess-2")
	b.dir.register(guest.sessionID, guest)
	if err := b.router.Join(ctx, guest, roomID, 0, 0, room.JoinInfo{}); err != nil {
		t.Fatalf("cross-node join: %v", err)
	}
	if guest.waitFrom(0, func(ev *daerapi.RoomEvent) bool { return ev.GetSnapshot() != nil }, 3*time.Second) == nil {
		t.Fatal("joiner did not receive snapshot through cluster transport")
	}

	third := newClusterConn("user-3", "sess-3")
	b.dir.register(third.sessionID, third)
	if err := b.router.Join(ctx, third, roomID, 0, 0, room.JoinInfo{}); err != nil {
		t.Fatalf("cross-node join: %v", err)
	}
	if third.waitFrom(0, func(ev *daerapi.RoomEvent) bool { return ev.GetSnapshot() != nil }, 3*time.Second) == nil {
		t.Fatal("third player did not receive snapshot through cluster transport")
	}

	for _, player := range []struct {
		router *ClusterRouter
		conn   *clusterConn
	}{{a.router, owner}, {b.router, guest}, {b.router, third}} {
		if err := player.router.Ready(ctx, player.conn, true, ""); err != nil {
			t.Fatalf("ready %s: %v", player.conn.userID, err)
		}
	}

	for _, conn := range []*clusterConn{owner, guest, third} {
		if conn.waitFrom(0, func(ev *daerapi.RoomEvent) bool { return ev.GetStart() != nil }, 3*time.Second) == nil {
			t.Fatalf("%s did not receive game start", conn.userID)
		}
	}
	if owner.waitFrom(0, func(ev *daerapi.RoomEvent) bool {
		state := ev.GetState()
		return state != nil && state.GetPhase() == game.PhasePlaying.String()
	}, 3*time.Second) == nil {
		t.Fatal("game did not reach playing phase")
	}

	// 非当前行动玩家在远端节点出牌，错误码应原样跨节点返回。
	state := owner.latestState()
	current := state.GetPlayers()[state.GetCurrentSeat()].GetUserId()
	other := guest
	if current == guest.userID {
		other = third
	}
	if other.waitFrom(0, func(ev *daerapi.RoomEvent) bool { return ev.GetState() != nil }, 3*time.Second) == nil {
		t.Fatalf("%s did not receive its private state", other.userID)
	}
	hand := other.latestState().GetSelfHand()
	if len(hand) == 0 {
		t.Fatalf("%s has no hand for cross-node game command", other.userID)
	}
	err := b.router.Game(ctx, other, &daerapi.GameCmd{Body: &daerapi.GameCmd_Discard{
		Discard: &daerapi.DiscardRequest{Card: hand[0]},
	}})
	var coded *cluster.CodedError
	if !errors.As(err, &coded) {
		t.Fatalf("expected coded error from remote owner, got %v", err)
	}
	if coded.ErrorCode != int32(daerapi.ErrorCode_ERROR_CODE_NOT_YOUR_TURN) {
		t.Fatalf("unexpected remote error code %d", coded.ErrorCode)
	}

	// 远端重同步：epoch 不匹配时属主节点经集群通道补发全量快照。
	mark := guest.count()
	if err := b.router.Resync(ctx, guest, roomID, 1, 0); err != nil {
		t.Fatalf("cross-node resync: %v", err)
	}
	if guest.waitFrom(mark, func(ev *daerapi.RoomEvent) bool { return ev.GetSnapshot() != nil }, 3*time.Second) == nil {
		t.Fatal("resync snapshot was not delivered through cluster transport")
	}
}

func TestCrossNodeRoutingRejectsDeadOwner(t *testing.T) {
	backend := cluster.NewMemoryBackend()
	a := newClusterTestNode(backend, "node-a")
	b := newClusterTestNode(backend, "node-b")
	ctx := startClusterTestNodes(t, backend, a, b)

	owner := newClusterConn("user-1", "sess-1")
	a.dir.register(owner.sessionID, owner)
	if err := a.router.Create(ctx, owner, &daerapi.CreateRoomRequest{
		Rules: protoconv.RuleConfigToProto(game.DefaultRuleConfig()),
	}); err != nil {
		t.Fatalf("create room: %v", err)
	}
	snapshot := owner.waitFrom(0, func(ev *daerapi.RoomEvent) bool { return ev.GetSnapshot() != nil }, 3*time.Second)
	if snapshot == nil {
		t.Fatal("creator did not receive snapshot")
	}
	roomID := snapshot.GetSnapshot().GetRoom().GetRoomId()

	// 属主节点下线后，其他节点不再转发指令，而是视为房间不存在。
	a.node.Stop()
	guest := newClusterConn("user-2", "sess-2")
	b.dir.register(guest.sessionID, guest)
	if err := b.router.Join(ctx, guest, roomID, 0, 0, room.JoinInfo{}); !errors.Is(err, room.ErrRoomNotFound) {
		t.Fatalf("join room on dead owner: got %v, want ErrRoomNotFound", err)
	}
}

func TestCreateRoomSkipsDeadRoomNode(t *testing.T) {
	backend := cluster.NewMemoryBackend()
	a := newClusterTestNode(backend, "node-a")
	b := newClusterTestNode(backend, "node-b")
	ctx := startClusterTestNodes(t, backend, a, b)

	// node-dead 从未注册心跳，建房应自动跳过它并路由到存活的 node-b。
	a.router.SetRoomNodes([]string{"node-dead", "node-b"})

	owner := newClusterConn("user-1", "sess-1")
	a.dir.register(owner.sessionID, owner)
	if err := a.router.Create(ctx, owner, &daerapi.CreateRoomRequest{
		Rules: protoconv.RuleConfigToProto(game.DefaultRuleConfig()),
	}); err != nil {
		t.Fatalf("create room: %v", err)
	}
	if roomID := b.manager.RoomOf("user-1"); roomID == "" {
		t.Fatal("room was not created on the alive room node")
	}
}

// TestCrossNodeKickVote 验证踢人投票的发起与同意都能跨节点路由到房间属主。
func TestCrossNodeKickVote(t *testing.T) {
	backend := cluster.NewMemoryBackend()
	a := newClusterTestNode(backend, "node-a")
	b := newClusterTestNode(backend, "node-b")
	ctx := startClusterTestNodes(t, backend, a, b)

	owner := newClusterConn("user-1", "sess-1")
	a.dir.register(owner.sessionID, owner)
	if err := a.router.Create(ctx, owner, &daerapi.CreateRoomRequest{
		Rules: protoconv.RuleConfigToProto(game.DefaultRuleConfig()),
	}); err != nil {
		t.Fatalf("create room: %v", err)
	}
	snapshot := owner.waitFrom(0, func(ev *daerapi.RoomEvent) bool { return ev.GetSnapshot() != nil }, 3*time.Second)
	if snapshot == nil {
		t.Fatal("creator did not receive snapshot")
	}
	roomID := snapshot.GetSnapshot().GetRoom().GetRoomId()

	guest := newClusterConn("user-2", "sess-2")
	b.dir.register(guest.sessionID, guest)
	if err := b.router.Join(ctx, guest, roomID, 0, 0, room.JoinInfo{}); err != nil {
		t.Fatalf("cross-node join: %v", err)
	}
	if guest.waitFrom(0, func(ev *daerapi.RoomEvent) bool { return ev.GetSnapshot() != nil }, 3*time.Second) == nil {
		t.Fatal("guest did not receive snapshot")
	}
	third := newClusterConn("user-3", "sess-3")
	b.dir.register(third.sessionID, third)
	if err := b.router.Join(ctx, third, roomID, 0, 0, room.JoinInfo{}); err != nil {
		t.Fatalf("cross-node join: %v", err)
	}
	if third.waitFrom(0, func(ev *daerapi.RoomEvent) bool { return ev.GetSnapshot() != nil }, 3*time.Second) == nil {
		t.Fatal("third player did not receive snapshot")
	}

	// 远端玩家发起投票，指令应转发到属主节点并广播投票状态。
	mark := owner.count()
	if err := b.router.VoteKick(ctx, guest, roomID, "user-3", true, ""); err != nil {
		t.Fatalf("cross-node vote kick: %v", err)
	}
	if owner.waitFrom(mark, func(ev *daerapi.RoomEvent) bool {
		return ev.GetRoom().GetKickVote() != nil
	}, 3*time.Second) == nil {
		t.Fatal("kick vote state was not broadcast through cluster transport")
	}

	// 属主本节点同意，投票通过后目标应收到 kicked 关闭事件。
	if err := a.router.VoteKick(ctx, owner, "", "", true, ""); err != nil {
		t.Fatalf("owner agree: %v", err)
	}
	result := owner.waitFrom(mark, func(ev *daerapi.RoomEvent) bool {
		return ev.GetKickVoteResult() != nil
	}, 3*time.Second)
	if result == nil {
		t.Fatal("kick vote result was not broadcast")
	}
	if !result.GetKickVoteResult().GetPassed() || result.GetKickVoteResult().GetTargetUserId() != "user-3" {
		t.Fatalf("unexpected kick result: %+v", result.GetKickVoteResult())
	}
	closed := third.waitFrom(0, func(ev *daerapi.RoomEvent) bool { return ev.GetClosed() != nil }, 3*time.Second)
	if closed == nil || closed.GetClosed().GetReason() != room.CloseReasonKicked {
		t.Fatalf("target closed event = %+v, want reason %q", closed, room.CloseReasonKicked)
	}
}

func TestRecoverRoomValidatesCachedBinding(t *testing.T) {
	backend := cluster.NewMemoryBackend()
	a := newClusterTestNode(backend, "node-a")
	b := newClusterTestNode(backend, "node-b")
	ctx := startClusterTestNodes(t, backend, a, b)
	a.router.SetRoomNodes([]string{"node-b"})

	owner := newClusterConn("user-1", "sess-1")
	a.dir.register(owner.sessionID, owner)
	if err := a.router.Create(ctx, owner, &daerapi.CreateRoomRequest{
		Rules: protoconv.RuleConfigToProto(game.DefaultRuleConfig()),
	}); err != nil {
		t.Fatalf("create room: %v", err)
	}
	roomID := b.manager.RoomOf("user-1")
	if roomID == "" {
		t.Fatal("room was not created on node-b")
	}
	if got := a.router.RecoverRoom("user-1"); got != roomID {
		t.Fatalf("recover valid binding: got %q, want %q", got, roomID)
	}

	// 已解散/丢失的房间不应再作为恢复提示下发。
	a.router.remember("user-2", "404404")
	if got := a.router.RecoverRoom("user-2"); got != "" {
		t.Fatalf("recover stale binding: got %q, want empty", got)
	}
}
