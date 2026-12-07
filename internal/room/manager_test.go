package room

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/game"
	"github.com/muque777777/daer_code/internal/protocol"
	"github.com/muque777777/daer_code/internal/protoconv"
)

type capturedFrame struct {
	kind  protocol.Kind
	epoch uint16
	seq   uint32
	ev    *daerapi.RoomEvent
}

type fakeConn struct {
	userID    string
	sessionID string

	mu     sync.Mutex
	frames []capturedFrame
}

func newFakeConn(userID, sessionID string) *fakeConn {
	return &fakeConn{userID: userID, sessionID: sessionID}
}

func (c *fakeConn) UserID() string { return c.userID }

func (c *fakeConn) SessionID() string { return c.sessionID }

func (c *fakeConn) SendFrame(kind protocol.Kind, epoch uint16, seq uint32, payload []byte) error {
	ev := &daerapi.RoomEvent{}
	if err := proto.Unmarshal(payload, ev); err != nil {
		return err
	}
	c.mu.Lock()
	c.frames = append(c.frames, capturedFrame{kind: kind, epoch: epoch, seq: seq, ev: ev})
	c.mu.Unlock()
	return nil
}

func (c *fakeConn) events() []capturedFrame {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]capturedFrame(nil), c.frames...)
}

func (c *fakeConn) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.frames)
}

func (c *fakeConn) find(pred func(*daerapi.RoomEvent) bool) *daerapi.RoomEvent {
	for _, frame := range c.events() {
		if pred(frame.ev) {
			return frame.ev
		}
	}
	return nil
}

func (c *fakeConn) findAfter(mark int, pred func(*daerapi.RoomEvent) bool) *daerapi.RoomEvent {
	frames := c.events()
	for i := mark; i < len(frames); i++ {
		if pred(frames[i].ev) {
			return frames[i].ev
		}
	}
	return nil
}

func (c *fakeConn) latestState() *daerapi.GameState {
	var latest *daerapi.GameState
	for _, frame := range c.events() {
		if state := frame.ev.GetState(); state != nil {
			latest = state
		}
	}
	return latest
}

func (c *fakeConn) lastEpoch() uint16 {
	frames := c.events()
	if len(frames) == 0 {
		return 0
	}
	return frames[len(frames)-1].epoch
}

func waitFor(t *testing.T, timeout time.Duration, cond func() bool) bool {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return cond()
}

func testRules() *daerapi.GameRuleConfig {
	rules := game.DefaultRuleConfig()
	return protoconv.RuleConfigToProto(rules)
}

func TestPlayingRoomKeepsOfflineGrace(t *testing.T) {
	manager := NewManager(Options{
		TickInterval:   10 * time.Millisecond,
		DeclareTimeout: 40 * time.Millisecond,
		ClaimTimeout:   40 * time.Millisecond,
		TurnTimeout:    3 * time.Second,
		OfflineTimeout: 400 * time.Millisecond,
	})
	ctx := context.Background()

	conns := []*fakeConn{
		newFakeConn("user-1", "sess-1"),
		newFakeConn("user-2", "sess-2"),
		newFakeConn("user-3", "sess-3"),
	}
	if err := manager.Create(ctx, conns[0], &daerapi.CreateRoomRequest{
		GameMode: "classic", Rounds: 1, Rules: testRules(),
	}); err != nil {
		t.Fatalf("create room: %v", err)
	}
	snapshot := conns[0].find(func(ev *daerapi.RoomEvent) bool { return ev.GetSnapshot() != nil })
	if snapshot == nil {
		t.Fatal("creator did not receive snapshot")
	}
	roomID := snapshot.GetSnapshot().GetRoom().GetRoomId()
	for _, conn := range conns[1:] {
		if err := manager.Join(ctx, conn, roomID, 0, 0); err != nil {
			t.Fatalf("join room: %v", err)
		}
	}
	for _, conn := range conns {
		if err := manager.Ready(ctx, conn, true, ""); err != nil {
			t.Fatalf("ready %s: %v", conn.userID, err)
		}
	}
	if !waitFor(t, 2*time.Second, func() bool {
		state := conns[0].latestState()
		return state != nil && state.GetPhase() == game.PhasePlaying.String()
	}) {
		t.Fatal("game did not reach playing phase")
	}

	for _, conn := range conns {
		manager.Disconnect(conn)
	}
	time.Sleep(150 * time.Millisecond)
	if !manager.Owns(roomID) {
		t.Fatal("playing room dissolved before offline grace elapsed")
	}
	if !waitFor(t, 2*time.Second, func() bool { return !manager.Owns(roomID) }) {
		t.Fatal("playing room was not dissolved after offline grace")
	}
}

func TestManagerRoomFlow(t *testing.T) {
	manager := NewManager(Options{
		TickInterval:   10 * time.Millisecond,
		DeclareTimeout: 40 * time.Millisecond,
		ClaimTimeout:   40 * time.Millisecond,
		TurnTimeout:    2 * time.Second,
	})
	ctx := context.Background()

	conns := []*fakeConn{
		newFakeConn("user-1", "sess-1"),
		newFakeConn("user-2", "sess-2"),
		newFakeConn("user-3", "sess-3"),
	}

	if err := manager.Create(ctx, conns[0], &daerapi.CreateRoomRequest{
		GameMode: "classic",
		Rounds:   1,
		Rules:    testRules(),
	}); err != nil {
		t.Fatalf("create room: %v", err)
	}
	if !waitFor(t, time.Second, func() bool {
		return conns[0].find(func(ev *daerapi.RoomEvent) bool { return ev.GetSnapshot() != nil }) != nil
	}) {
		t.Fatal("creator did not receive snapshot")
	}
	snapshot := conns[0].find(func(ev *daerapi.RoomEvent) bool { return ev.GetSnapshot() != nil })
	roomID := snapshot.GetSnapshot().GetRoom().GetRoomId()
	if len(roomID) != 6 {
		t.Fatalf("unexpected room id %q", roomID)
	}

	for _, conn := range conns[1:] {
		if err := manager.Join(ctx, conn, roomID, 0, 0); err != nil {
			t.Fatalf("join room: %v", err)
		}
		if !waitFor(t, time.Second, func() bool {
			return conn.find(func(ev *daerapi.RoomEvent) bool { return ev.GetSnapshot() != nil }) != nil
		}) {
			t.Fatalf("%s did not receive snapshot", conn.userID)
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

	// 发牌后可能先进入开局声明阶段，声明超时后由 tick 推进到 playing。
	if !waitFor(t, 2*time.Second, func() bool {
		state := conns[0].latestState()
		return state != nil && state.GetPhase() == game.PhasePlaying.String()
	}) {
		state := conns[0].latestState()
		t.Fatalf("game did not reach playing phase, latest phase: %v", state.GetPhase())
	}

	state := conns[0].latestState()
	current := int(state.GetCurrentSeat())
	actor := conns[current]
	actorState := actor.latestState()
	if actorState.GetCurrentSeat() != int32(current) {
		t.Fatalf("seat %d state missing on its connection", current)
	}

	// 非当前行动玩家出牌应被拒绝，并映射为稳定的错误码。
	other := conns[(current+1)%len(conns)]
	otherHand := other.latestState().GetSelfHand()
	if len(otherHand) == 0 {
		t.Fatal("non-current player has no hand in private state")
	}
	err := manager.Game(ctx, other, &daerapi.GameCmd{Body: &daerapi.GameCmd_Discard{
		Discard: &daerapi.DiscardRequest{Card: otherHand[0]},
	}})
	if !errors.Is(err, game.ErrNotYourTurn) {
		t.Fatalf("out-of-turn discard: got %v", err)
	}
	if code := Code(err); code != daerapi.ErrorCode_ERROR_CODE_NOT_YOUR_TURN {
		t.Fatalf("unexpected error code %v", code)
	}

	mark := actor.count()
	if quads := actorState.GetSelfQuadCards(); len(quads) > 0 {
		err := manager.Game(ctx, actor, &daerapi.GameCmd{Body: &daerapi.GameCmd_DeclareQuad{
			DeclareQuad: &daerapi.DeclareQuadRequest{Card: quads[0]},
		}})
		if err != nil {
			t.Fatalf("declare quad: %v", err)
		}
	} else {
		card := pickDiscard(t, actorState.GetSelfHand())
		err := manager.Game(ctx, actor, &daerapi.GameCmd{Body: &daerapi.GameCmd_Discard{
			Discard: &daerapi.DiscardRequest{Card: card},
		}})
		if err != nil {
			t.Fatalf("discard: %v", err)
		}
	}

	if !waitFor(t, 2*time.Second, func() bool {
		return actor.findAfter(mark, func(ev *daerapi.RoomEvent) bool { return ev.GetState() != nil }) != nil
	}) {
		t.Fatal("no game state broadcast after action")
	}
}

// pickDiscard 选一张不构成坎的手牌，避免触发“坎不可破”规则。
func pickDiscard(t *testing.T, hand []*daerapi.Card) *daerapi.Card {
	t.Helper()
	counts := make(map[int32]int, len(hand))
	for _, card := range hand {
		counts[cardKey(card)]++
	}
	for _, card := range hand {
		if counts[cardKey(card)] < 3 {
			return card
		}
	}
	t.Fatal("no legal discard candidate")
	return nil
}

func cardKey(card *daerapi.Card) int32 {
	return int32(card.GetSuit())*100 + int32(card.GetRank())
}

func TestManagerErrors(t *testing.T) {
	manager := NewManager(Options{TickInterval: 10 * time.Millisecond})
	ctx := context.Background()

	owner := newFakeConn("owner", "s-owner")
	guest := newFakeConn("guest", "s-guest")

	if err := manager.Create(ctx, owner, &daerapi.CreateRoomRequest{Rules: testRules()}); err != nil {
		t.Fatalf("create: %v", err)
	}
	snapshot := owner.find(func(ev *daerapi.RoomEvent) bool { return ev.GetSnapshot() != nil })
	roomID := snapshot.GetSnapshot().GetRoom().GetRoomId()

	if err := manager.Join(ctx, guest, "000000", 0, 0); err != ErrRoomNotFound {
		t.Fatalf("join missing room: got %v", err)
	}
	if err := manager.Ready(ctx, guest, true, ""); err != ErrNotInRoom {
		t.Fatalf("ready without room: got %v", err)
	}
	if err := manager.Dissolve(ctx, guest, roomID, ""); err != ErrRoomNotFound {
		t.Fatalf("dissolve as non-member: got %v", err)
	}
	if err := manager.Join(ctx, guest, roomID, 0, 0); err != nil {
		t.Fatalf("join: %v", err)
	}
	if err := manager.Dissolve(ctx, guest, roomID, ""); err != ErrNotOwner {
		t.Fatalf("dissolve as guest: got %v", err)
	}
	if err := manager.Dissolve(ctx, owner, roomID, ""); err != nil {
		t.Fatalf("dissolve as owner: %v", err)
	}
	if !waitFor(t, time.Second, func() bool {
		return guest.find(func(ev *daerapi.RoomEvent) bool { return ev.GetClosed() != nil }) != nil
	}) {
		t.Fatal("guest did not receive room closed event")
	}
	if err := manager.Join(ctx, guest, roomID, 0, 0); err != ErrRoomNotFound {
		t.Fatalf("join dissolved room: got %v", err)
	}
}

// TestDuplicateClientMsgID 回归：同一 client_msg_id 在去重窗口内只执行一次。
func TestDuplicateClientMsgID(t *testing.T) {
	manager := NewManager(Options{TickInterval: 10 * time.Millisecond})
	ctx := context.Background()

	owner := newFakeConn("owner", "s-owner")
	guest := newFakeConn("guest", "s-guest")
	if err := manager.Create(ctx, owner, &daerapi.CreateRoomRequest{Rules: testRules()}); err != nil {
		t.Fatalf("create: %v", err)
	}
	snapshot := owner.find(func(ev *daerapi.RoomEvent) bool { return ev.GetSnapshot() != nil })
	roomID := snapshot.GetSnapshot().GetRoom().GetRoomId()
	if err := manager.Join(ctx, guest, roomID, 0, 0); err != nil {
		t.Fatalf("join: %v", err)
	}

	if err := manager.Ready(ctx, guest, true, "msg-1"); err != nil {
		t.Fatalf("first ready: %v", err)
	}
	if err := manager.Ready(ctx, guest, true, "msg-1"); err != ErrDuplicateRequest {
		t.Fatalf("duplicate ready = %v, want ErrDuplicateRequest", err)
	}
	// 新幂等键应正常执行。
	if err := manager.Ready(ctx, guest, false, "msg-2"); err != nil {
		t.Fatalf("ready with new msg id: %v", err)
	}
}
