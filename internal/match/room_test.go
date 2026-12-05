package match

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"
	"google.golang.org/protobuf/proto"

	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/game"
	"github.com/muque777777/daer_code/internal/protoconv"
	roompkg "github.com/muque777777/daer_code/internal/room"
)

func TestAccumulateDeltas(t *testing.T) {
	total := make([]int, 3)
	accumulateDeltas(total, []int{3, -1, -2})
	accumulateDeltas(total, []int{-5, 2, 3})
	accumulateDeltas(total, []int{1})

	want := []int{-1, 1, 1}
	for seat := range want {
		if total[seat] != want[seat] {
			t.Fatalf("seat %d total = %d, want %d", seat, total[seat], want[seat])
		}
	}
}

func TestNextAvailableSeatReusesFreedSeat(t *testing.T) {
	room := &roomState{MaxPlayers: 3, Players: map[string]*player{}}
	for _, uid := range []string{"a", "b", "c"} {
		room.Players[uid] = &player{UserID: uid, Seat: room.nextAvailableSeat()}
	}
	if room.nextAvailableSeat() != -1 {
		t.Fatalf("座位已满时应返回 -1")
	}

	delete(room.Players, "b")
	if got := room.nextAvailableSeat(); got != 1 {
		t.Fatalf("离开后空出的座位 = %d，期望 1", got)
	}
	room.Players["b"] = &player{UserID: "b", Seat: room.nextAvailableSeat()}

	ids := room.userIDsBySeat()
	want := []string{"a", "b", "c"}
	for seat, uid := range want {
		if ids[seat] != uid {
			t.Fatalf("座位 %d = %q，期望 %q（重新进房不应新增座位）", seat, ids[seat], uid)
		}
	}
}

type fakeDispatcher struct{}

func (fakeDispatcher) BroadcastMessage(int64, []byte, []runtime.Presence, runtime.Presence, bool) error {
	return nil
}

func (fakeDispatcher) BroadcastMessageDeferred(int64, []byte, []runtime.Presence, runtime.Presence, bool) error {
	return nil
}

func (fakeDispatcher) MatchKick([]runtime.Presence) error { return nil }
func (fakeDispatcher) MatchLabelUpdate(string) error      { return nil }

func TestJoinLeaveRejoinKeepsSeatLayout(t *testing.T) {
	m := &RoomMatch{}
	room := &roomState{
		RoomID:     "room",
		Status:     roompkg.StatusWaiting,
		MaxPlayers: 3,
		Rounds:     1,
		Players:    map[string]*player{},
		Rules:      game.DefaultRuleConfig(),
	}
	room.TotalDeltas = make([]int, room.MaxPlayers)
	ctx := context.Background()
	dispatcher := fakeDispatcher{}

	join := func(uid string) {
		presence := fakePresence{userID: uid}
		if _, ok, reason := m.MatchJoinAttempt(ctx, fakeLogger{}, nil, nil, dispatcher, 0, room, presence, nil); !ok {
			t.Fatalf("%s 加入失败: %s", uid, reason)
		}
		m.MatchJoin(ctx, fakeLogger{}, nil, nil, dispatcher, 0, room, []runtime.Presence{presence})
	}

	join("a")
	join("b")
	join("c")
	m.MatchLeave(ctx, fakeLogger{}, nil, nil, dispatcher, 0, room, []runtime.Presence{fakePresence{userID: "b"}})
	join("b")

	ids := room.userIDsBySeat()
	for seat, want := range []string{"a", "b", "c"} {
		if ids[seat] != want {
			t.Fatalf("座位 %d = %q，期望 %q（退出再进入不应新增座位）", seat, ids[seat], want)
		}
	}

	m.startGame(fakeLogger{}, dispatcher, room)
	if room.Engine == nil {
		t.Fatal("开局失败，引擎为空")
	}
	for seat := 0; seat < 3; seat++ {
		if got := len(room.Engine.Player(seat).Hand); got == 0 {
			t.Fatalf("座位 %d 的玩家未拿到牌", seat)
		}
	}
}

type recordedMessage struct {
	opCode    int64
	data      []byte
	presences []runtime.Presence
}

type recordingDispatcher struct {
	fakeDispatcher
	messages []recordedMessage
}

func (d *recordingDispatcher) BroadcastMessage(opCode int64, data []byte, presences []runtime.Presence, sender runtime.Presence, reliable bool) error {
	d.messages = append(d.messages, recordedMessage{
		opCode: opCode, data: append([]byte(nil), data...), presences: presences,
	})
	return nil
}

// snapshotFor 解析指定玩家收到的 RoomSnapshot。
func snapshotFor(t *testing.T, messages []recordedMessage, userID string) *daerapi.RoomSnapshot {
	t.Helper()
	var snapshot *daerapi.RoomSnapshot
	for _, msg := range messages {
		if msg.opCode != eventSnapshot || len(msg.presences) != 1 || msg.presences[0].GetUserId() != userID {
			continue
		}
		s := &daerapi.RoomSnapshot{}
		if err := proto.Unmarshal(msg.data, s); err != nil {
			t.Fatalf("解析 RoomSnapshot 失败: %v", err)
		}
		snapshot = s
	}
	if snapshot == nil {
		t.Fatalf("未收到玩家 %s 的 RoomSnapshot", userID)
	}
	return snapshot
}

func TestRejoinDuringGameRestoresSeatAndGameState(t *testing.T) {
	m := &RoomMatch{}
	room := &roomState{
		RoomID:     "room",
		Status:     roompkg.StatusWaiting,
		MaxPlayers: 3,
		Rounds:     1,
		Players:    map[string]*player{},
		Rules:      game.DefaultRuleConfig(),
	}
	room.TotalDeltas = make([]int, room.MaxPlayers)
	ctx := context.Background()
	dispatcher := &recordingDispatcher{}

	join := func(uid string) {
		presence := fakePresence{userID: uid}
		if _, ok, reason := m.MatchJoinAttempt(ctx, fakeLogger{}, nil, nil, dispatcher, 0, room, presence, nil); !ok {
			t.Fatalf("%s 加入失败: %s", uid, reason)
		}
		m.MatchJoin(ctx, fakeLogger{}, nil, nil, dispatcher, 0, room, []runtime.Presence{presence})
	}

	join("a")
	join("b")
	join("c")
	m.startGame(fakeLogger{}, dispatcher, room)
	if room.Engine == nil {
		t.Fatal("开局失败，引擎为空")
	}

	m.MatchLeave(ctx, fakeLogger{}, nil, nil, dispatcher, 0, room, []runtime.Presence{fakePresence{userID: "b"}})
	if _, exists := room.Players["b"]; exists {
		t.Fatal("离开后不应继续留在房间玩家列表")
	}
	if seat, ok := room.reservedSeat("b"); !ok || seat != 1 {
		t.Fatalf("牌局中离开应保留原座位 1，实际 seat=%d ok=%v", seat, ok)
	}
	if got := room.nextAvailableSeat(); got != -1 {
		t.Fatalf("保留座位不应分配给他人，实际可用座位 = %d", got)
	}

	dispatcher.messages = nil
	if _, ok, reason := m.MatchJoinAttempt(ctx, fakeLogger{}, nil, nil, dispatcher, 0, room, fakePresence{userID: "b"}, nil); !ok {
		t.Fatalf("牌局中离开的玩家应允许重新进入，reason = %q", reason)
	}
	m.MatchJoin(ctx, fakeLogger{}, nil, nil, dispatcher, 0, room, []runtime.Presence{fakePresence{userID: "b"}})

	// 重连者只收到一条 RoomSnapshot；其他玩家仍收到 RoomState。
	snapshot := snapshotFor(t, dispatcher.messages, "b")
	if snapshot.Room == nil || snapshot.Room.Status != roompkg.StatusPlaying {
		t.Fatalf("快照房间状态 = %v，期望 playing", snapshot.Room.GetStatus())
	}
	if !snapshot.HasGame || snapshot.Game == nil {
		t.Fatal("重连快照应包含牌局快照")
	}
	for _, msg := range dispatcher.messages {
		for _, pr := range msg.presences {
			if pr.GetUserId() == "b" && msg.opCode != eventSnapshot {
				t.Fatalf("重连者不应再收到单独消息 op=%d", msg.opCode)
			}
		}
	}

	p := room.Players["b"]
	if p == nil || p.Seat != 1 {
		t.Fatalf("重新进入后应回到原座位 1，实际 %+v", p)
	}
	if _, ok := room.reservedSeat("b"); ok {
		t.Fatal("重新进入后应清除座位保留")
	}

	if snapshot.Game.SelfSeat != 1 {
		t.Fatalf("快照牌局座位 = %d，期望 1", snapshot.Game.SelfSeat)
	}
	if got, want := len(snapshot.Game.SelfHand), len(room.Engine.Player(1).Hand); got != want {
		t.Fatalf("快照手牌数 = %d，期望 %d", got, want)
	}
}

// 等待阶段重连只收到一条 RoomSnapshot，且不携带牌局快照。
func TestRejoinInWaitingOnlySendsRoomState(t *testing.T) {
	m := &RoomMatch{}
	room := &roomState{
		RoomID:     "room",
		Status:     roompkg.StatusWaiting,
		MaxPlayers: 3,
		Rounds:     1,
		Players:    map[string]*player{},
		Rules:      game.DefaultRuleConfig(),
	}
	room.TotalDeltas = make([]int, room.MaxPlayers)
	ctx := context.Background()
	dispatcher := &recordingDispatcher{}

	join := func(uid string) {
		presence := fakePresence{userID: uid}
		if _, ok, reason := m.MatchJoinAttempt(ctx, fakeLogger{}, nil, nil, dispatcher, 0, room, presence, nil); !ok {
			t.Fatalf("%s 加入失败: %s", uid, reason)
		}
		m.MatchJoin(ctx, fakeLogger{}, nil, nil, dispatcher, 0, room, []runtime.Presence{presence})
	}

	join("a")
	join("b")
	join("c")
	m.MatchLeave(ctx, fakeLogger{}, nil, nil, dispatcher, 0, room, []runtime.Presence{fakePresence{userID: "b"}})

	dispatcher.messages = nil
	join("b")

	for _, msg := range dispatcher.messages {
		for _, pr := range msg.presences {
			if pr.GetUserId() == "b" && msg.opCode != eventSnapshot {
				t.Fatalf("等待阶段重连者不应收到单独消息 op=%d", msg.opCode)
			}
		}
	}
	snapshot := snapshotFor(t, dispatcher.messages, "b")
	if snapshot.Room == nil || snapshot.Room.Status != roompkg.StatusWaiting {
		t.Fatalf("快照房间状态 = %v，期望 waiting", snapshot.Room.GetStatus())
	}
	if snapshot.HasGame {
		t.Fatal("未开局时快照不应包含牌局")
	}
}

// 等待阶段最后一个玩家被动离线时保留房间，交给空房间宽限期，允许刷新/重连恢复。
func TestLastPlayerLeaveKeepsRoomForReconnect(t *testing.T) {
	m := &RoomMatch{}
	room := &roomState{
		RoomID:     "room",
		OwnerID:    "a",
		Status:     roompkg.StatusWaiting,
		MaxPlayers: 3,
		Rounds:     1,
		Players:    map[string]*player{},
		Rules:      game.DefaultRuleConfig(),
	}
	room.TotalDeltas = make([]int, room.MaxPlayers)
	ctx := context.Background()
	dispatcher := &recordingDispatcher{}
	presence := fakePresence{userID: "a"}

	m.MatchJoin(ctx, fakeLogger{}, nil, nil, dispatcher, 0, room, []runtime.Presence{presence})
	if got := m.MatchLeave(ctx, fakeLogger{}, nil, nil, dispatcher, 0, room, []runtime.Presence{presence}); got == nil {
		t.Fatal("最后一个玩家离线不应立即销毁房间")
	}

	room.Status = roompkg.StatusDissolved
	if got := m.MatchLeave(ctx, fakeLogger{}, nil, nil, dispatcher, 0, room, []runtime.Presence{presence}); got != nil {
		t.Fatal("已解散的房间应立即结束")
	}
}

func TestNewRoundIDUnique(t *testing.T) {
	first := newRoundID()
	second := newRoundID()
	if len(first) != 36 || first == second {
		t.Fatalf("局 ID 应为唯一 UUID v4: %q, %q", first, second)
	}
}

func TestHistoryCardsJSON(t *testing.T) {
	cards := []game.Card{{Suit: game.SuitLower, Rank: 2}, {Suit: game.SuitUpper, Rank: 7}}
	if got := protoconv.CardsJSON(cards); got != `[{"suit":1,"rank":2},{"suit":2,"rank":7}]` {
		t.Fatalf("卡牌 JSON = %s", got)
	}
}

func TestActionDeadline(t *testing.T) {
	now := time.Now()
	room := &roomState{lastActionAt: now}
	if got, want := room.actionDeadline(), now.Add(inactivityTimeout); !got.Equal(want) {
		t.Fatalf("解散时间 = %v，期望 %v", got, want)
	}
	if empty := (&roomState{}).actionDeadline(); !empty.IsZero() {
		t.Fatalf("未记录行动时间时应返回零值，实际 %v", empty)
	}
}

func TestCanContinue(t *testing.T) {
	room := &roomState{Rounds: 2, Round: 1, Players: map[string]*player{"a": {}, "b": {}, "c": {}}}
	if !room.canContinue() {
		t.Fatal("第一局结束且满员时应继续下一局")
	}

	room.Round = 2
	if room.canContinue() {
		t.Fatal("打满局数后不应继续")
	}

	room.Round = 1
	delete(room.Players, "c")
	if room.canContinue() {
		t.Fatal("在场玩家不足 3 人时不应继续")
	}
}

func TestParseDissolveSignal(t *testing.T) {
	userID, ok := parseDissolveSignal("dissolve:abc-123")
	if !ok || userID != "abc-123" {
		t.Fatalf("解析解散信号失败: %q %v", userID, ok)
	}
	if _, ok = parseDissolveSignal("dissolve:"); ok {
		t.Fatal("空 user_id 不应视为解散信号")
	}
	if _, ok = parseDissolveSignal("other:abc"); ok {
		t.Fatal("非解散信号不应被识别")
	}
}

func TestResetSessionState(t *testing.T) {
	room := &roomState{
		Rounds:        2,
		Round:         2,
		FinalRound:    true,
		RoundSettled:  true,
		NextDealer:    2,
		TotalDeltas:   []int{6, -3, -3},
		Engine:        &game.Engine{},
		RoundID:       "round-id",
		Status:        roompkg.StatusPlaying,
		reservedSeats: map[string]int{"x": 1},
		Players: map[string]*player{
			"a": {UserID: "a", Seat: 0, Ready: true},
			"b": {UserID: "b", Seat: 1, Ready: true},
			"c": {UserID: "c", Seat: 2, Ready: true},
		},
	}
	room.resetSessionState()

	if room.Status != roompkg.StatusWaiting {
		t.Fatalf("打满局数后应回到 waiting，实际 %s", room.Status)
	}
	if room.Round != 0 || room.FinalRound || room.RoundSettled || room.NextDealer != dealerSeat {
		t.Fatalf("局状态未重置: round=%d final=%v settled=%v dealer=%d",
			room.Round, room.FinalRound, room.RoundSettled, room.NextDealer)
	}
	for seat, delta := range room.TotalDeltas {
		if delta != 0 {
			t.Fatalf("座位 %d 累计分未清零: %d", seat, delta)
		}
	}
	if room.Engine != nil || room.RoundID != "" || !room.RoundPersisted {
		t.Fatalf("牌局数据未清理: engine=%v round_id=%q persisted=%v",
			room.Engine, room.RoundID, room.RoundPersisted)
	}
	if room.reservedSeats != nil {
		t.Fatalf("重置后应清空座位保留，实际 %v", room.reservedSeats)
	}
	if len(room.Players) != 3 {
		t.Fatalf("重置后应保留玩家，实际 %d 人", len(room.Players))
	}
	for _, p := range room.Players {
		if p.Ready {
			t.Fatalf("玩家 %s 的准备状态应重置", p.UserID)
		}
	}
}

func TestDissolvedRoomRejectsReservedSeatRejoin(t *testing.T) {
	room := &roomState{
		RoomID:        "room",
		Status:        roompkg.StatusDissolved,
		MaxPlayers:    3,
		Players:       map[string]*player{},
		reservedSeats: map[string]int{"b": 1},
	}
	_, ok, reason := (&RoomMatch{}).MatchJoinAttempt(
		context.Background(), fakeLogger{}, nil, nil, fakeDispatcher{}, 0, room, fakePresence{userID: "b"}, nil)
	if ok {
		t.Fatal("已解散房间不应允许保留座位玩家重新进入")
	}
	if !strings.Contains(reason, "ROOM_DISSOLVED") {
		t.Fatalf("reason = %q, want ROOM_DISSOLVED", reason)
	}
}

func TestDissolveClearsRejoinState(t *testing.T) {
	room := &roomState{
		RoomID:            "room",
		Status:            roompkg.StatusPlaying,
		MaxPlayers:        3,
		Players:           map[string]*player{"a": {UserID: "a", Seat: 0}},
		reservedSeats:     map[string]int{"b": 1},
		SeenUsers:         map[string]bool{"a": true, "b": true},
		PendingLocations:  map[string]geoPoint{"b": {Lat: 1, Lng: 2}},
		LocationConfirmed: map[string]bool{"a": true},
		Engine:            &game.Engine{},
	}

	(&RoomMatch{}).dissolve(context.Background(), fakeLogger{}, fakeDispatcher{}, room)

	if room.Status != roompkg.StatusDissolved {
		t.Fatalf("房间状态 = %s，期望 dissolved", room.Status)
	}
	if len(room.Players) != 0 {
		t.Fatalf("解散后应清空玩家，实际 %d 人", len(room.Players))
	}
	if room.reservedSeats != nil {
		t.Fatalf("解散后应清空座位保留，实际 %v", room.reservedSeats)
	}
	if len(room.PendingLocations) != 0 {
		t.Fatalf("解散后应清空待处理坐标，实际 %v", room.PendingLocations)
	}
	if len(room.SeenUsers) != 0 {
		t.Fatalf("解散后应清空进房记录，实际 %v", room.SeenUsers)
	}
	if len(room.LocationConfirmed) != 0 {
		t.Fatalf("解散后应清空位置确认，实际 %v", room.LocationConfirmed)
	}
	if room.Engine != nil {
		t.Fatal("解散后应释放牌局引擎")
	}
}

func TestMatchLeaveAutoActsCurrentPlayer(t *testing.T) {
	m := &RoomMatch{}
	room := &roomState{
		RoomID:     "room",
		Status:     roompkg.StatusWaiting,
		MaxPlayers: 3,
		Rounds:     1,
		Players:    map[string]*player{},
		Rules:      game.DefaultRuleConfig(),
	}
	room.TotalDeltas = make([]int, room.MaxPlayers)
	ctx := context.Background()
	dispatcher := fakeDispatcher{}

	for _, uid := range []string{"a", "b", "c"} {
		presence := fakePresence{userID: uid}
		if _, ok, reason := m.MatchJoinAttempt(ctx, fakeLogger{}, nil, nil, dispatcher, 0, room, presence, nil); !ok {
			t.Fatalf("%s 加入失败: %s", uid, reason)
		}
		m.MatchJoin(ctx, fakeLogger{}, nil, nil, dispatcher, 0, room, []runtime.Presence{presence})
	}
	m.startGame(fakeLogger{}, dispatcher, room)
	if room.Engine == nil {
		t.Fatal("开局失败，引擎为空")
	}
	if room.Engine.Phase() == game.PhaseDeclaring {
		for seat := 0; seat < room.Engine.PlayerCount(); seat++ {
			if err := room.Engine.Pass(seat); err != nil {
				t.Fatalf("座位 %d 放弃爆牌失败: %v", seat, err)
			}
		}
	}
	if room.Engine.Phase() != game.PhasePlaying {
		t.Fatalf("开局后阶段 = %v，期望 playing", room.Engine.Phase())
	}

	seat := room.Engine.CurrentSeat()
	userID := room.userIDsBySeat()[seat]
	m.MatchLeave(ctx, fakeLogger{}, nil, nil, dispatcher, 0, room, []runtime.Presence{fakePresence{userID: userID}})

	if room.Engine.Phase() == game.PhasePlaying && room.Engine.CurrentSeat() == seat {
		t.Fatalf("当前行动玩家离场后应立即代打推进，座位 %d 仍停滞", seat)
	}
}

// 局间缺员只回到等待阶段，必须保留本场局序号与累计分，等待补位后继续。
func TestBetweenRoundsMissingPlayerKeepsSessionScore(t *testing.T) {
	m := &RoomMatch{}
	room := &roomState{
		RoomID:      "room",
		Status:      roompkg.StatusBetweenRounds,
		MaxPlayers:  3,
		Rounds:      2,
		Round:       1,
		NextDealer:  2,
		TotalDeltas: []int{5, -2, -3},
		Players: map[string]*player{
			"a": {UserID: "a", Seat: 0, Ready: true},
			"b": {UserID: "b", Seat: 1, Ready: true},
		},
	}

	got := m.MatchLoop(context.Background(), fakeLogger{}, nil, nil, fakeDispatcher{}, 0, room, nil)
	if got == nil {
		t.Fatal("局间缺员不应销毁房间")
	}
	if room.Status != roompkg.StatusWaiting {
		t.Fatalf("缺员等待补位应回到 waiting，实际 %s", room.Status)
	}
	if room.Round != 1 {
		t.Fatalf("缺员补位不应丢失本场局序号，实际 %d", room.Round)
	}
	if room.NextDealer != 2 {
		t.Fatalf("缺员补位应保留下一局庄家，实际 %d", room.NextDealer)
	}
	for seat, want := range []int{5, -2, -3} {
		if room.TotalDeltas[seat] != want {
			t.Fatalf("座位 %d 累计分 = %d，期望 %d（缺员不应清零）", seat, room.TotalDeltas[seat], want)
		}
	}
	for _, p := range room.Players {
		if p.Ready {
			t.Fatalf("等待补位应清空玩家 %s 的准备状态", p.UserID)
		}
	}
}

// 空房间宽限期内仍需推进历史落库，避免最后一局丢失。
func TestEmptyRoomStillDrainsHistory(t *testing.T) {
	m := &RoomMatch{saveDone: make(chan roundSaveResult, 4)}
	room := &roomState{
		RoomID:     "room",
		MaxPlayers: 3,
		RoundID:    "r1",
		Players:    map[string]*player{},
	}
	task := &roundSaveTask{roundID: "r1", engine: &game.Engine{}}
	room.pendingHistory = []*roundSaveTask{task}
	m.saveDone <- roundSaveResult{task: task}

	got := m.MatchLoop(context.Background(), fakeLogger{}, nil, nil, fakeDispatcher{}, 0, room, nil)
	if got == nil {
		t.Fatal("空房间宽限期内不应销毁对局")
	}
	if len(room.pendingHistory) != 0 {
		t.Fatalf("空房间也应推进历史落库，剩余 %d 条", len(room.pendingHistory))
	}
	if !room.RoundPersisted {
		t.Fatal("落库成功后应标记当前局已持久化")
	}
}

// terminate 信号让对局在下一 tick 结束，用于建房绑定失败时回收资源。
func TestTerminateSignalEndsMatch(t *testing.T) {
	m := &RoomMatch{}
	room := &roomState{RoomID: "room", Players: map[string]*player{}}

	state, msg := m.MatchSignal(context.Background(), fakeLogger{}, nil, nil, fakeDispatcher{}, 0, room, "terminate")
	if state == nil || msg != "OK" {
		t.Fatalf("terminate 信号处理异常: state=%v msg=%q", state, msg)
	}
	if !room.terminateNextTick {
		t.Fatal("terminate 信号应设置结束标记")
	}
	if got := m.MatchLoop(context.Background(), fakeLogger{}, nil, nil, fakeDispatcher{}, 0, room, nil); got != nil {
		t.Fatal("设置结束标记后 MatchLoop 应返回 nil 结束对局")
	}
}

// 落库失败按退避重试，超过上限后丢弃任务，避免无限重试。
func TestHistorySaveFailureRetriesThenDrops(t *testing.T) {
	m := &RoomMatch{saveDone: make(chan roundSaveResult, 32)}
	room := &roomState{RoomID: "room"}
	task := &roundSaveTask{roundID: "r1", engine: &game.Engine{}}
	room.pendingHistory = []*roundSaveTask{task}

	for attempt := 1; attempt < maxHistorySaveAttempts; attempt++ {
		m.saveDone <- roundSaveResult{task: task, err: errors.New("db down")}
		m.drainHistoryResults(room, fakeLogger{})
		if task.attempts != attempt {
			t.Fatalf("失败次数 = %d，期望 %d", task.attempts, attempt)
		}
		if !task.nextRetry.After(time.Now()) {
			t.Fatal("失败后应设置退避时间")
		}
		if len(room.pendingHistory) != 1 {
			t.Fatalf("未达上限应保留任务，实际剩余 %d 条", len(room.pendingHistory))
		}
	}

	m.saveDone <- roundSaveResult{task: task, err: errors.New("db down")}
	m.drainHistoryResults(room, fakeLogger{})
	if len(room.pendingHistory) != 0 {
		t.Fatalf("超过重试上限应丢弃任务，实际剩余 %d 条", len(room.pendingHistory))
	}
}

// 落库成功才标记当前局已持久化，并清空待落库队列。
func TestHistorySaveSuccessMarksPersisted(t *testing.T) {
	m := &RoomMatch{saveDone: make(chan roundSaveResult, 4)}
	room := &roomState{RoomID: "room", RoundID: "r1", RoundPersisted: false}
	task := &roundSaveTask{roundID: "r1", engine: &game.Engine{}}
	room.pendingHistory = []*roundSaveTask{task}

	m.saveDone <- roundSaveResult{task: task}
	m.drainHistoryResults(room, fakeLogger{})

	if len(room.pendingHistory) != 0 {
		t.Fatalf("成功后应移除任务，实际剩余 %d 条", len(room.pendingHistory))
	}
	if !room.RoundPersisted {
		t.Fatal("成功后应标记当前局已持久化")
	}
}

// 离场保留的座位同样占用名额：满座时应拒绝新玩家，不能生成 seat=-1 的幽灵玩家。
func TestJoinAttemptRejectsWhenReservedSeatsFillRoom(t *testing.T) {
	m := &RoomMatch{}
	room := &roomState{
		RoomID:     "room",
		Status:     roompkg.StatusWaiting,
		MaxPlayers: 3,
		Players: map[string]*player{
			"a": {UserID: "a", Seat: 0},
			"b": {UserID: "b", Seat: 1},
		},
		reservedSeats: map[string]int{"c": 2},
	}
	ctx := context.Background()

	if _, ok, reason := m.MatchJoinAttempt(ctx, fakeLogger{}, nil, nil, fakeDispatcher{}, 0, room, fakePresence{userID: "d"}, nil); ok {
		t.Fatal("没有空闲座位时不应允许新玩家加入")
	} else if !strings.Contains(reason, "ROOM_FULL") {
		t.Fatalf("拒绝原因 = %q，期望包含 ROOM_FULL", reason)
	}
	if _, ok, reason := m.MatchJoinAttempt(ctx, fakeLogger{}, nil, nil, fakeDispatcher{}, 0, room, fakePresence{userID: "c"}, nil); !ok {
		t.Fatalf("保留座位的玩家应允许重连: %s", reason)
	}
}

// 中断局落库时应标记 aborted、不计得失分，但保留场累计与座位信息。
func TestBuildAbortedRoundTaskKeepsPartialRound(t *testing.T) {
	engine := game.NewEngine([]string{"u0", "u1", "u2"}, game.DefaultRuleConfig(), 1, 11)
	started := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	room := &roomState{
		RoomID:         "room",
		RoundID:        "round-9",
		Round:          2,
		Rounds:         4,
		Engine:         engine,
		TotalDeltas:    []int{6, -2, -4},
		RoundStartedAt: started,
		Players: map[string]*player{
			"u1": {UserID: "u1", Seat: 1, Nickname: "张三"},
		},
	}

	task := (&RoomMatch{}).buildAbortedRoundTask(room)
	if task == nil {
		t.Fatal("应生成中断局落库任务")
	}
	if task.record.Reason != roundReasonAborted || task.record.WinnerSeat != -1 || task.record.DiscarderSeat != -1 {
		t.Fatalf("中断局记录字段异常: %+v", task.record)
	}
	if !task.record.StartedAt.Equal(started) || task.record.FinishedAt.IsZero() {
		t.Fatalf("中断局时间字段异常: started=%v finished=%v", task.record.StartedAt, task.record.FinishedAt)
	}
	if len(task.players) != 3 {
		t.Fatalf("应保留 3 名玩家，实际 %d", len(task.players))
	}
	for _, p := range task.players {
		if p.Delta != 0 || p.IsWinner {
			t.Fatalf("中断局不应计得失分: %+v", p)
		}
		if p.MatchTotal != room.TotalDeltas[p.Seat] {
			t.Fatalf("座位 %d 场累计 = %d，期望 %d", p.Seat, p.MatchTotal, room.TotalDeltas[p.Seat])
		}
		if p.Seat == 1 && p.Nickname != "张三" {
			t.Fatalf("座位 1 昵称 = %q，期望 张三", p.Nickname)
		}
	}
}
