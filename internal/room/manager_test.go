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
	avatar    string

	mu     sync.Mutex
	frames []capturedFrame
}

func newFakeConn(userID, sessionID string) *fakeConn {
	return &fakeConn{userID: userID, sessionID: sessionID}
}

func (c *fakeConn) UserID() string { return c.userID }

func (c *fakeConn) SessionID() string { return c.sessionID }

func (c *fakeConn) Avatar() string { return c.avatar }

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
		if err := manager.Join(ctx, conn, roomID, 0, 0, JoinInfo{}); err != nil {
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

// TestWaitingOfflineMemberRemoved 未开局时掉线超过宽限期应被移出房间。
func TestWaitingOfflineMemberRemoved(t *testing.T) {
	manager := NewManager(Options{
		TickInterval:   10 * time.Millisecond,
		OfflineGrace:   80 * time.Millisecond,
		OfflineTimeout: 10 * time.Second,
	})
	ctx := context.Background()

	owner := newFakeConn("user-1", "sess-1")
	guest := newFakeConn("user-2", "sess-2")
	if err := manager.Create(ctx, owner, &daerapi.CreateRoomRequest{Rules: testRules()}); err != nil {
		t.Fatalf("create: %v", err)
	}
	roomID := owner.find(func(ev *daerapi.RoomEvent) bool {
		return ev.GetSnapshot() != nil
	}).GetSnapshot().GetRoom().GetRoomId()
	if err := manager.Join(ctx, guest, roomID, 0, 0, JoinInfo{}); err != nil {
		t.Fatalf("join: %v", err)
	}

	mark := owner.count()
	manager.Disconnect(guest)
	if !waitFor(t, 2*time.Second, func() bool {
		return owner.findAfter(mark, func(ev *daerapi.RoomEvent) bool {
			players := ev.GetRoom().GetPlayers()
			return len(players) == 1 && players[0].GetUserId() == "user-1"
		}) != nil
	}) {
		t.Fatal("offline guest was not removed from waiting room")
	}
	if !manager.Owns(roomID) {
		t.Fatal("waiting room should stay alive after a guest is removed")
	}
}

// TestWaitingOwnerOfflineDissolvesRoom 未开局时房主掉线超时应解散房间。
func TestWaitingOwnerOfflineDissolvesRoom(t *testing.T) {
	manager := NewManager(Options{
		TickInterval:   10 * time.Millisecond,
		OfflineGrace:   80 * time.Millisecond,
		OfflineTimeout: 10 * time.Second,
	})
	ctx := context.Background()

	owner := newFakeConn("user-1", "sess-1")
	guest := newFakeConn("user-2", "sess-2")
	if err := manager.Create(ctx, owner, &daerapi.CreateRoomRequest{Rules: testRules()}); err != nil {
		t.Fatalf("create: %v", err)
	}
	roomID := owner.find(func(ev *daerapi.RoomEvent) bool {
		return ev.GetSnapshot() != nil
	}).GetSnapshot().GetRoom().GetRoomId()
	if err := manager.Join(ctx, guest, roomID, 0, 0, JoinInfo{}); err != nil {
		t.Fatalf("join: %v", err)
	}

	manager.Disconnect(owner)
	if !waitFor(t, 2*time.Second, func() bool { return !manager.Owns(roomID) }) {
		t.Fatal("waiting room should dissolve when the owner stays offline")
	}
	closed := guest.find(func(ev *daerapi.RoomEvent) bool { return ev.GetClosed() != nil })
	if closed == nil {
		t.Fatal("guest did not receive room closed event")
	}
	if got := closed.GetClosed().GetReason(); got != "owner_offline" {
		t.Fatalf("closed reason = %q, want owner_offline", got)
	}
}

// TestDissolveVoteRejectBroadcastsAndCooldown 有人拒绝时立即结束投票并进入冷却。
func TestDissolveVoteRejectBroadcastsAndCooldown(t *testing.T) {
	manager := NewManager(snapshotOptions(nil))
	roomID, conns := startThreePlayerGame(t, manager)
	ctx := context.Background()

	if err := manager.VoteDissolve(ctx, conns[0], roomID, true, ""); err != nil {
		t.Fatalf("initiate vote: %v", err)
	}
	if err := manager.VoteDissolve(ctx, conns[1], roomID, false, ""); err != nil {
		t.Fatalf("reject vote: %v", err)
	}

	ev := conns[0].find(func(ev *daerapi.RoomEvent) bool { return ev.GetVoteResult() != nil })
	if ev == nil {
		t.Fatal("vote result event not broadcast")
	}
	result := ev.GetVoteResult()
	if result.GetPassed() {
		t.Fatal("rejected vote should not pass")
	}
	if result.GetInitiatorSeat() != 0 || result.GetRejectorSeat() != 1 {
		t.Fatalf("unexpected seats: initiator=%d rejector=%d", result.GetInitiatorSeat(), result.GetRejectorSeat())
	}
	if !manager.Owns(roomID) {
		t.Fatal("room should stay alive after a rejected vote")
	}
	// 冷却期内不允许再次发起。
	if err := manager.VoteDissolve(ctx, conns[0], roomID, true, ""); err != ErrVoteCooldown {
		t.Fatalf("second vote = %v, want ErrVoteCooldown", err)
	}
	// 冷却中也应广播带冷却时间的房间状态，供客户端倒计时。
	if !waitFor(t, time.Second, func() bool {
		return conns[0].find(func(ev *daerapi.RoomEvent) bool {
			return ev.GetRoom().GetVoteCooldownUntilMs() > 0 && ev.GetRoom().GetDissolveVote() == nil
		}) != nil
	}) {
		t.Fatal("room state with vote cooldown not broadcast")
	}
}

// TestVoteDissolveIncludesSessionSummary 全员同意解散时下发本场战绩。
func TestVoteDissolveIncludesSessionSummary(t *testing.T) {
	manager := NewManager(snapshotOptions(nil))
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
	if got := closed.GetClosed().GetReason(); got != "voted" {
		t.Fatalf("closed reason = %q, want voted", got)
	}
	summary := closed.GetClosed().GetSummary()
	if summary == nil {
		t.Fatal("dissolve should carry session summary")
	}
	if !summary.GetAborted() || summary.GetCompletedRounds() != 0 {
		t.Fatalf("unexpected summary: aborted=%v completed=%d", summary.GetAborted(), summary.GetCompletedRounds())
	}
	if got := len(summary.GetScores()); got != 3 {
		t.Fatalf("summary scores = %d, want 3", got)
	}
}

// TestPlayingOfflineMemberBecomesTrustee 行牌中掉线超过宽限期转为托管，房间不因单人掉线解散。
func TestPlayingOfflineMemberBecomesTrustee(t *testing.T) {
	manager := NewManager(Options{
		TickInterval:   10 * time.Millisecond,
		DeclareTimeout: 40 * time.Millisecond,
		ClaimTimeout:   40 * time.Millisecond,
		TurnTimeout:    3 * time.Second,
		OfflineGrace:   80 * time.Millisecond,
		OfflineTimeout: 10 * time.Second,
	})
	roomID, conns := startThreePlayerGame(t, manager)

	mark := conns[0].count()
	manager.Disconnect(conns[1])
	if !waitFor(t, 2*time.Second, func() bool {
		return conns[0].findAfter(mark, func(ev *daerapi.RoomEvent) bool {
			for _, p := range ev.GetRoom().GetPlayers() {
				if p.GetUserId() == "user-2" && p.GetTrustee() {
					return true
				}
			}
			return false
		}) != nil
	}) {
		t.Fatal("offline player was not switched to trustee during play")
	}
	if !manager.Owns(roomID) {
		t.Fatal("playing room should not dissolve for a single offline player")
	}
}

// enterBetweenRounds 把已开打的房间直接推进到局间，用于验证局间约束。
func enterBetweenRounds(t *testing.T, manager *Manager, roomID, userID string) {
	t.Helper()
	room := manager.roomFor(userID, roomID)
	if room == nil {
		t.Fatal("room not found")
	}
	if err := room.do(func() {
		room.status = StatusBetweenRounds
		room.engine = nil
		room.round = 1
		for _, m := range room.members {
			m.ready = false
			m.trusteeAuto = false
		}
		room.broadcastRoomState()
	}); err != nil {
		t.Fatalf("enter between rounds: %v", err)
	}
}

// TestBetweenRoundsForbidsLeaveAndOwnerDissolve 局间不能自由退出，房主也不能单方解散。
func TestBetweenRoundsForbidsLeaveAndOwnerDissolve(t *testing.T) {
	manager := NewManager(snapshotOptions(nil))
	roomID, conns := startThreePlayerGame(t, manager)
	ctx := context.Background()
	enterBetweenRounds(t, manager, roomID, conns[0].userID)

	if err := manager.Leave(ctx, conns[1], roomID, ""); err != ErrCannotLeaveDuringRound {
		t.Fatalf("leave during between rounds = %v, want ErrCannotLeaveDuringRound", err)
	}
	if err := manager.Dissolve(ctx, conns[0], roomID, ""); err != ErrDissolveVoteRequired {
		t.Fatalf("owner dissolve during between rounds = %v, want ErrDissolveVoteRequired", err)
	}
	if !manager.Owns(roomID) {
		t.Fatal("room should stay alive while between rounds")
	}
}

// TestBetweenRoundsVoteDissolveSummary 局间投票解散，战绩按已结算局统计且不算中断。
func TestBetweenRoundsVoteDissolveSummary(t *testing.T) {
	manager := NewManager(snapshotOptions(nil))
	roomID, conns := startThreePlayerGame(t, manager)
	ctx := context.Background()
	enterBetweenRounds(t, manager, roomID, conns[0].userID)

	for _, conn := range conns {
		if err := manager.VoteDissolve(ctx, conn, roomID, true, ""); err != nil {
			t.Fatalf("vote dissolve %s: %v", conn.userID, err)
		}
	}

	closed := conns[0].find(func(ev *daerapi.RoomEvent) bool { return ev.GetClosed() != nil })
	if closed == nil {
		t.Fatal("room closed event not broadcast")
	}
	if got := closed.GetClosed().GetReason(); got != "voted" {
		t.Fatalf("closed reason = %q, want voted", got)
	}
	summary := closed.GetClosed().GetSummary()
	if summary == nil {
		t.Fatal("dissolve should carry session summary")
	}
	if summary.GetAborted() || summary.GetCompletedRounds() != 1 {
		t.Fatalf("unexpected summary: aborted=%v completed=%d", summary.GetAborted(), summary.GetCompletedRounds())
	}
}

// TestBetweenRoundsOfflineKeepsSeat 局间掉线超过宽限期保留座位并标记托管，不移出房间。
func TestBetweenRoundsOfflineKeepsSeat(t *testing.T) {
	manager := NewManager(Options{
		TickInterval:   10 * time.Millisecond,
		DeclareTimeout: 40 * time.Millisecond,
		ClaimTimeout:   40 * time.Millisecond,
		TurnTimeout:    3 * time.Second,
		OfflineGrace:   80 * time.Millisecond,
		OfflineTimeout: 10 * time.Second,
	})
	roomID, conns := startThreePlayerGame(t, manager)
	enterBetweenRounds(t, manager, roomID, conns[0].userID)

	mark := conns[0].count()
	manager.Disconnect(conns[1])
	if !waitFor(t, 2*time.Second, func() bool {
		return conns[0].findAfter(mark, func(ev *daerapi.RoomEvent) bool {
			players := ev.GetRoom().GetPlayers()
			if len(players) != 3 {
				return false
			}
			for _, p := range players {
				if p.GetUserId() == "user-2" {
					return p.GetTrustee()
				}
			}
			return false
		}) != nil
	}) {
		t.Fatal("offline player should keep the seat and be marked as trustee during between rounds")
	}
	if !manager.Owns(roomID) {
		t.Fatal("room should not dissolve for an offline member between rounds")
	}
}

// TestForceEndForBanDuringPlay 行牌中封禁成员应立即终止整场，并按中断局结算。
func TestForceEndForBanDuringPlay(t *testing.T) {
	manager := NewManager(snapshotOptions(nil))
	roomID, conns := startThreePlayerGame(t, manager)

	if !manager.ForceEndForBan("user-2") {
		t.Fatal("ForceEndForBan should end a playing room")
	}
	if !waitFor(t, 2*time.Second, func() bool { return !manager.Owns(roomID) }) {
		t.Fatal("banned room was not dissolved")
	}
	closed := conns[0].find(func(ev *daerapi.RoomEvent) bool { return ev.GetClosed() != nil })
	if closed == nil {
		t.Fatal("room closed event not broadcast")
	}
	if got := closed.GetClosed().GetReason(); got != CloseReasonBanned {
		t.Fatalf("closed reason = %q, want %q", got, CloseReasonBanned)
	}
	summary := closed.GetClosed().GetSummary()
	if summary == nil {
		t.Fatal("banned dissolve should carry session summary")
	}
	if !summary.GetAborted() || summary.GetCompletedRounds() != 0 {
		t.Fatalf("unexpected summary: aborted=%v completed=%d", summary.GetAborted(), summary.GetCompletedRounds())
	}
	if got := len(summary.GetScores()); got != 3 {
		t.Fatalf("summary scores = %d, want 3", got)
	}
}

// TestForceEndForBanBetweenRounds 局间封禁成员同样终止整场，已结算局数保留。
func TestForceEndForBanBetweenRounds(t *testing.T) {
	manager := NewManager(snapshotOptions(nil))
	roomID, conns := startThreePlayerGame(t, manager)
	enterBetweenRounds(t, manager, roomID, conns[0].userID)

	if !manager.ForceEndForBan("user-3") {
		t.Fatal("ForceEndForBan should end a between-rounds room")
	}
	if !waitFor(t, 2*time.Second, func() bool { return !manager.Owns(roomID) }) {
		t.Fatal("banned room was not dissolved")
	}
	closed := conns[0].find(func(ev *daerapi.RoomEvent) bool { return ev.GetClosed() != nil })
	if closed == nil {
		t.Fatal("room closed event not broadcast")
	}
	if got := closed.GetClosed().GetReason(); got != CloseReasonBanned {
		t.Fatalf("closed reason = %q, want %q", got, CloseReasonBanned)
	}
	summary := closed.GetClosed().GetSummary()
	if summary == nil {
		t.Fatal("banned dissolve should carry session summary")
	}
	if summary.GetAborted() || summary.GetCompletedRounds() != 1 {
		t.Fatalf("unexpected summary: aborted=%v completed=%d", summary.GetAborted(), summary.GetCompletedRounds())
	}
}

// TestForceEndForBanWaitingRoomKeepsAlive 等待中的房间不因封禁解散，只依赖离线宽限移除座位。
func TestForceEndForBanWaitingRoomKeepsAlive(t *testing.T) {
	manager := NewManager(snapshotOptions(nil))
	ctx := context.Background()

	owner := newFakeConn("user-1", "sess-1")
	guest := newFakeConn("user-2", "sess-2")
	if err := manager.Create(ctx, owner, &daerapi.CreateRoomRequest{Rules: testRules()}); err != nil {
		t.Fatalf("create: %v", err)
	}
	roomID := owner.find(func(ev *daerapi.RoomEvent) bool {
		return ev.GetSnapshot() != nil
	}).GetSnapshot().GetRoom().GetRoomId()
	if err := manager.Join(ctx, guest, roomID, 0, 0, JoinInfo{}); err != nil {
		t.Fatalf("join: %v", err)
	}

	if manager.ForceEndForBan("user-2") {
		t.Fatal("waiting room should not be dissolved by a ban")
	}
	if !manager.Owns(roomID) {
		t.Fatal("waiting room should stay alive")
	}
	if owner.find(func(ev *daerapi.RoomEvent) bool { return ev.GetClosed() != nil }) != nil {
		t.Fatal("waiting room should not broadcast room closed")
	}
}

// TestForceEndForBanIsIdempotent 重复触发封禁终止只广播一次 RoomClosed。
func TestForceEndForBanIsIdempotent(t *testing.T) {
	manager := NewManager(snapshotOptions(nil))
	roomID, conns := startThreePlayerGame(t, manager)

	if !manager.ForceEndForBan("user-2") {
		t.Fatal("first ForceEndForBan should end the room")
	}
	if manager.ForceEndForBan("user-2") {
		t.Fatal("second ForceEndForBan should be a no-op")
	}

	closed := 0
	for _, frame := range conns[0].events() {
		if frame.ev.GetClosed() != nil {
			closed++
		}
	}
	if closed != 1 {
		t.Fatalf("room closed events = %d, want 1", closed)
	}
	if !waitFor(t, 2*time.Second, func() bool { return !manager.Owns(roomID) }) {
		t.Fatal("room should be dissolved")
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
		if err := manager.Join(ctx, conn, roomID, 0, 0, JoinInfo{}); err != nil {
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

	if err := manager.Join(ctx, guest, "000000", 0, 0, JoinInfo{}); err != ErrRoomNotFound {
		t.Fatalf("join missing room: got %v", err)
	}
	if err := manager.Ready(ctx, guest, true, ""); err != ErrNotInRoom {
		t.Fatalf("ready without room: got %v", err)
	}
	if err := manager.Dissolve(ctx, guest, roomID, ""); err != ErrRoomNotFound {
		t.Fatalf("dissolve as non-member: got %v", err)
	}
	if err := manager.Join(ctx, guest, roomID, 0, 0, JoinInfo{}); err != nil {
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
	if err := manager.Join(ctx, guest, roomID, 0, 0, JoinInfo{}); err != ErrRoomNotFound {
		t.Fatalf("join dissolved room: got %v", err)
	}
}

// TestRefreshProfileUpdatesMemberNickname 回归：资料更新后房间成员展示昵称立即刷新并广播。
func TestRefreshProfileUpdatesMemberNickname(t *testing.T) {
	manager := NewManager(Options{TickInterval: 10 * time.Millisecond})
	ctx := context.Background()

	owner := newFakeConn("owner", "s-owner")
	if err := manager.Create(ctx, owner, &daerapi.CreateRoomRequest{Rules: testRules()}); err != nil {
		t.Fatalf("create: %v", err)
	}

	if err := manager.RefreshProfile(ctx, "owner", "新昵称"); err != nil {
		t.Fatalf("RefreshProfile: %v", err)
	}
	if !waitFor(t, time.Second, func() bool {
		ev := owner.find(func(ev *daerapi.RoomEvent) bool {
			players := ev.GetRoom().GetPlayers()
			return len(players) == 1 && players[0].GetNickname() == "新昵称"
		})
		return ev != nil
	}) {
		t.Fatal("room state with refreshed nickname not broadcast")
	}

	// 不在本节点房间的用户静默忽略，不返回错误。
	if err := manager.RefreshProfile(ctx, "ghost", "x"); err != nil {
		t.Fatalf("RefreshProfile for absent user = %v, want nil", err)
	}
}

// TestJoinCarriesPlayerAvatar 进房与重连时都应使用当前连接携带的头像。
func TestJoinCarriesPlayerAvatar(t *testing.T) {
	manager := NewManager(Options{TickInterval: 10 * time.Millisecond})
	ctx := context.Background()

	owner := newFakeConn("10000001", "s-owner")
	owner.avatar = "https://example.com/owner.png"
	guest := newFakeConn("10000002", "s-guest")
	guest.avatar = "https://example.com/guest.png"

	if err := manager.Create(ctx, owner, &daerapi.CreateRoomRequest{Rules: testRules()}); err != nil {
		t.Fatalf("create: %v", err)
	}
	roomID := manager.RoomOf("10000001")
	if err := manager.Join(ctx, guest, roomID, 0, 0, JoinInfo{}); err != nil {
		t.Fatalf("join: %v", err)
	}

	if !waitFor(t, time.Second, func() bool {
		return owner.find(func(ev *daerapi.RoomEvent) bool {
			for _, p := range ev.GetRoom().GetPlayers() {
				if p.GetUserId() == "10000002" && p.GetAvatarUrl() == "https://example.com/guest.png" {
					return true
				}
			}
			return false
		}) != nil
	}) {
		t.Fatal("room state did not carry joined player's avatar")
	}

	// 同一玩家重连：用新连接携带的头像替换。
	reconnected := newFakeConn("10000002", "s-guest-2")
	reconnected.avatar = "https://example.com/guest-new.png"
	if err := manager.Join(ctx, reconnected, roomID, 0, 0, JoinInfo{}); err != nil {
		t.Fatalf("reconnect: %v", err)
	}
	if !waitFor(t, time.Second, func() bool {
		return owner.find(func(ev *daerapi.RoomEvent) bool {
			for _, p := range ev.GetRoom().GetPlayers() {
				if p.GetUserId() == "10000002" && p.GetAvatarUrl() == "https://example.com/guest-new.png" {
					return true
				}
			}
			return false
		}) != nil
	}) {
		t.Fatal("room state did not refresh avatar after reconnect")
	}
}

// TestJoinSourceBroadcast 进房来源随 RoomState 广播；重连不改写首次来源。
func TestJoinSourceBroadcast(t *testing.T) {
	manager := NewManager(Options{TickInterval: 10 * time.Millisecond})
	ctx := context.Background()

	owner := newFakeConn("10000001", "s-owner")
	guest := newFakeConn("10000002", "s-guest")
	if err := manager.Create(ctx, owner, &daerapi.CreateRoomRequest{Rules: testRules()}); err != nil {
		t.Fatalf("create: %v", err)
	}
	roomID := manager.RoomOf("10000001")
	info := JoinInfo{
		Source:          daerapi.JoinSource_JOIN_SOURCE_INVITE_LINK,
		InviterNickname: " 小明 ",
	}
	if err := manager.Join(ctx, guest, roomID, 0, 0, info); err != nil {
		t.Fatalf("join with invite: %v", err)
	}
	findPlayer := func(ev *daerapi.RoomEvent, userID string) *daerapi.RoomPlayer {
		for _, p := range ev.GetRoom().GetPlayers() {
			if p.GetUserId() == userID {
				return p
			}
		}
		return nil
	}
	if !waitFor(t, time.Second, func() bool {
		ev := owner.find(func(ev *daerapi.RoomEvent) bool {
			p := findPlayer(ev, "10000002")
			return p != nil && p.GetJoinSource() == daerapi.JoinSource_JOIN_SOURCE_INVITE_LINK
		})
		return ev != nil
	}) {
		t.Fatal("room state did not broadcast invite join source")
	}
	if got := findPlayer(owner.find(func(ev *daerapi.RoomEvent) bool {
		return findPlayer(ev, "10000002") != nil && ev.GetRoom() != nil
	}), "10000002").GetInviterNickname(); got != "小明" {
		t.Fatalf("inviter nickname = %q, want %q", got, "小明")
	}

	// 重连即使上报房号来源，也保留首次进房来源。
	mark := owner.count()
	reconnected := newFakeConn("10000002", "s-guest-2")
	if err := manager.Join(ctx, reconnected, roomID, 0, 0,
		JoinInfo{Source: daerapi.JoinSource_JOIN_SOURCE_ROOM_ID}); err != nil {
		t.Fatalf("reconnect: %v", err)
	}
	if !waitFor(t, time.Second, func() bool {
		return owner.findAfter(mark, func(ev *daerapi.RoomEvent) bool {
			p := findPlayer(ev, "10000002")
			return p != nil && p.GetJoinSource() == daerapi.JoinSource_JOIN_SOURCE_INVITE_LINK &&
				p.GetInviterNickname() == "小明"
		}) != nil
	}) {
		t.Fatal("reconnect overwrote first join source")
	}

	// 未上报来源的普通进房按房号处理，且不携带邀请人。
	other := newFakeConn("10000003", "s-other")
	if err := manager.Join(ctx, other, roomID, 0, 0, JoinInfo{}); err != nil {
		t.Fatalf("join other: %v", err)
	}
	if !waitFor(t, time.Second, func() bool {
		return owner.find(func(ev *daerapi.RoomEvent) bool {
			p := findPlayer(ev, "10000003")
			return p != nil && p.GetJoinSource() == daerapi.JoinSource_JOIN_SOURCE_ROOM_ID && p.GetInviterNickname() == ""
		}) != nil
	}) {
		t.Fatal("room state did not normalize join source to room id")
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
	if err := manager.Join(ctx, guest, roomID, 0, 0, JoinInfo{}); err != nil {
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

// TestNewRoomAllocatesDistinctEpoch 回归：同一连接解散房间后立即重建，
// 新房间必须换新 epoch，否则新房间 seq 从 1 开始会被客户端当作重复帧丢弃。
func TestNewRoomAllocatesDistinctEpoch(t *testing.T) {
	manager := NewManager(Options{TickInterval: 10 * time.Millisecond})
	ctx := context.Background()
	conn := newFakeConn("u-epoch", "s-epoch")

	if err := manager.Create(ctx, conn, &daerapi.CreateRoomRequest{Rules: testRules()}); err != nil {
		t.Fatalf("create: %v", err)
	}
	firstID := manager.RoomOf("u-epoch")
	firstEpoch := conn.lastEpoch()
	if firstEpoch == 0 {
		t.Fatal("new room epoch should not be 0")
	}
	if err := manager.Dissolve(ctx, conn, firstID, ""); err != nil {
		t.Fatalf("dissolve: %v", err)
	}
	if !waitFor(t, time.Second, func() bool { return !manager.Owns(firstID) }) {
		t.Fatal("room not removed after dissolve")
	}

	if err := manager.Create(ctx, conn, &daerapi.CreateRoomRequest{Rules: testRules()}); err != nil {
		t.Fatalf("recreate: %v", err)
	}
	secondEpoch := conn.lastEpoch()
	if secondEpoch == 0 {
		t.Fatal("recreated room epoch should not be 0")
	}
	if secondEpoch == firstEpoch {
		t.Fatalf("recreated room reused epoch %d", firstEpoch)
	}
}
