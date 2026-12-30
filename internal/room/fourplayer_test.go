package room

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/game"
	"github.com/muque777777/daer_code/internal/protoconv"
)

// TestFourPlayerRoomCreateJoinAndStart 覆盖四人轮庄房：建房人数、满员拒绝第五人、
// 四人准备后庄家、下家、上家上桌，庄家对家轮空；醒家没有自己的手牌，只能观察庄家暗手。
func TestFourPlayerRoomCreateJoinAndStart(t *testing.T) {
	manager := NewManager(Options{
		TickInterval:   10 * time.Millisecond,
		DeclareTimeout: 40 * time.Millisecond,
		ClaimTimeout:   40 * time.Millisecond,
		TurnTimeout:    3 * time.Second,
	})
	ctx := context.Background()

	rules := game.DefaultRuleConfig()
	rules.MaxPlayers = 4
	conns := []*fakeConn{
		newFakeConn("user-1", "sess-1"),
		newFakeConn("user-2", "sess-2"),
		newFakeConn("user-3", "sess-3"),
		newFakeConn("user-4", "sess-4"),
	}
	fifth := newFakeConn("user-5", "sess-5")
	if err := manager.Create(ctx, conns[0], &daerapi.CreateRoomRequest{
		GameMode: "classic", Rounds: 4, Rules: protoconv.RuleConfigToProto(rules),
	}); err != nil {
		t.Fatalf("create four-player room: %v", err)
	}
	snapshot := conns[0].find(func(ev *daerapi.RoomEvent) bool { return ev.GetSnapshot() != nil })
	if snapshot == nil {
		t.Fatal("creator did not receive snapshot")
	}
	roomID := snapshot.GetSnapshot().GetRoom().GetRoomId()
	if got := snapshot.GetSnapshot().GetRoom().GetMaxPlayers(); got != 4 {
		t.Fatalf("room max_players = %d, 期望 4", got)
	}

	for _, conn := range conns[1:] {
		if err := manager.Join(ctx, conn, roomID, 0, 0, JoinInfo{}); err != nil {
			t.Fatalf("join %s: %v", conn.userID, err)
		}
	}
	if err := manager.Join(ctx, fifth, roomID, 0, 0, JoinInfo{}); !errors.Is(err, ErrRoomFull) {
		t.Fatalf("fifth player join err = %v, 期望 ErrRoomFull", err)
	}

	for _, conn := range conns {
		if err := manager.Ready(ctx, conn, true, ""); err != nil {
			t.Fatalf("ready %s: %v", conn.userID, err)
		}
	}
	if !waitFor(t, 3*time.Second, func() bool {
		state := conns[0].latestState()
		return state != nil && state.GetPhase() == game.PhasePlaying.String()
	}) {
		t.Fatal("four-player game did not reach playing phase")
	}

	// 首局庄家为座位 0，轮空座位为庄家对家（座位 2）。
	dealerState := conns[0].latestState()
	if got := dealerState.GetSelfSeat(); got != 0 {
		t.Fatalf("dealer self_seat = %d, 期望 0", got)
	}
	if got := len(dealerState.GetSelfHand()); got != 21 {
		t.Fatalf("庄家手牌 = %d, 期望 21", got)
	}
	if got := len(dealerState.GetPlayers()); got != 3 {
		t.Fatalf("上桌玩家 = %d, 期望 3", got)
	}
	if got := dealerState.GetWallRemain(); got != 19 {
		t.Fatalf("牌墙 = %d, 期望 19", got)
	}

	sittingOut := conns[2].latestState()
	if got := sittingOut.GetSelfSeat(); got != -1 {
		t.Fatalf("轮空玩家 self_seat = %d, 期望 -1", got)
	}
	if got := len(sittingOut.GetSelfHand()); got != 0 {
		t.Fatalf("轮空玩家手牌 = %d, 期望 0", got)
	}
	if sittingOut.GetClaimOptions() != nil {
		t.Fatal("轮空玩家不应收到任何响应选项")
	}
	observed := sittingOut.GetObservedHand()
	if observed == nil {
		t.Fatal("醒家应收到庄家观察手牌")
	}
	if observed.GetSeat() != dealerState.GetDealerSeat() {
		t.Fatalf("醒家观察座位 = %d, 期望庄家座位 %d", observed.GetSeat(), dealerState.GetDealerSeat())
	}
	requireSameWireCards(t, observed.GetCards(), dealerState.GetSelfHand())
	for _, p := range sittingOut.GetPlayers() {
		if len(p.GetHand()) != 0 {
			t.Fatalf("行牌中 players[].hand 不应承载醒家观察手牌: seat=%d hand=%v", p.GetSeat(), p.GetHand())
		}
	}
	if dealerState.GetObservedHand() != nil {
		t.Fatal("庄家不应收到观察手牌字段")
	}

	// 轮空玩家不能提交行牌指令。
	if err := manager.Game(ctx, conns[2], &daerapi.GameCmd{
		Body: &daerapi.GameCmd_Pass{Pass: &daerapi.PassRequest{}},
	}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("轮空玩家出牌 err = %v, 期望 ErrUnsupported", err)
	}

	// 庄家对家轮空，庄家上家（座位 3）正常上桌并持有 20 张手牌。
	upperState := conns[3].latestState()
	if got := upperState.GetSelfSeat(); got != 3 {
		t.Fatalf("上家 self_seat = %d, 期望 3", got)
	}
	if got := len(upperState.GetSelfHand()); got != 20 {
		t.Fatalf("上家手牌 = %d, 期望 20", got)
	}
	if upperState.GetObservedHand() != nil {
		t.Fatal("普通上桌玩家不应收到观察手牌字段")
	}

	// 醒家重连必须通过全量快照恢复同一份庄家暗手，且仍没有自己的手牌和操作权限。
	reconnected := newFakeConn("user-3", "sess-3-reconnected")
	if err := manager.Join(ctx, reconnected, roomID, 0, 0, JoinInfo{}); err != nil {
		t.Fatalf("醒家重连失败: %v", err)
	}
	event := reconnected.find(func(ev *daerapi.RoomEvent) bool { return ev.GetSnapshot() != nil })
	if event == nil || event.GetSnapshot().GetGame() == nil {
		t.Fatal("醒家重连未收到牌局快照")
	}
	resumed := event.GetSnapshot().GetGame()
	if resumed.GetSelfSeat() != -1 || len(resumed.GetSelfHand()) != 0 || resumed.GetClaimOptions() != nil {
		t.Fatalf("醒家重连后的私有状态错误: %+v", resumed)
	}
	if resumed.GetObservedHand() == nil || resumed.GetObservedHand().GetSeat() != dealerState.GetDealerSeat() {
		t.Fatalf("醒家重连后的观察座位错误: %+v", resumed.GetObservedHand())
	}
	requireSameWireCards(t, resumed.GetObservedHand().GetCards(), dealerState.GetSelfHand())
}

// TestFourPlayerAwakeObservedHandMapsDealerSeat 覆盖非零庄家座位：
// 醒家座位 3 应观察房间座位 1 的庄家，而不是误用引擎座位或固定座位 0。
func TestFourPlayerAwakeObservedHandMapsDealerSeat(t *testing.T) {
	engine := game.NewEngine([]string{"u0", "u1", "u2"}, game.DefaultRuleConfig(), 0, 9)
	if err := engine.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	r := &Room{maxPlayers: 4, roundDealer: 1, engine: engine}
	base := engine.SnapshotCommon()
	awake := r.gameStateProto(r.gameSnapshotForMember(base, &member{seat: 3}))
	dealer := r.gameStateProto(r.gameSnapshotForMember(base, &member{seat: 1}))
	if awake.GetObservedHand() == nil || awake.GetObservedHand().GetSeat() != 1 {
		t.Fatalf("醒家观察座位 = %+v, 期望房间座位 1", awake.GetObservedHand())
	}
	requireSameWireCards(t, awake.GetObservedHand().GetCards(), dealer.GetSelfHand())
	if dealer.GetObservedHand() != nil {
		t.Fatalf("庄家不应收到观察手牌: %+v", dealer.GetObservedHand())
	}
}

func requireSameWireCards(t *testing.T, got, want []*daerapi.Card) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("牌数 = %d, 期望 %d: got=%v want=%v", len(got), len(want), got, want)
	}
	for i := range want {
		if got[i].GetSuit() != want[i].GetSuit() || got[i].GetRank() != want[i].GetRank() || got[i].GetQr() != want[i].GetQr() {
			t.Fatalf("第 %d 张牌 = %v, 期望 %v", i, got[i], want[i])
		}
	}
}

// TestFourPlayerSeatMapping 覆盖四人房引擎三座位映射：庄家、下家、上家上桌，庄家对家轮空。
func TestFourPlayerSeatMapping(t *testing.T) {
	r := &Room{maxPlayers: 4, roundDealer: 1}
	want := map[int]int{1: 0, 2: 1, 3: -1, 0: 2}
	for roomSeat, engineSeat := range want {
		if got := r.engineSeatOf(roomSeat); got != engineSeat {
			t.Fatalf("engineSeatOf(%d) = %d, 期望 %d", roomSeat, got, engineSeat)
		}
	}
	for engineSeat, roomSeat := range map[int]int{0: 1, 1: 2, 2: 0} {
		if got := r.roomSeatOf(engineSeat); got != roomSeat {
			t.Fatalf("roomSeatOf(%d) = %d, 期望 %d", engineSeat, got, roomSeat)
		}
	}
	if got := r.roomSeatOf(-1); got != -1 {
		t.Fatalf("roomSeatOf(-1) = %d, 期望 -1", got)
	}

	// 非四人房不做任何换算。
	three := &Room{maxPlayers: 3}
	if got := three.engineSeatOf(2); got != 2 {
		t.Fatalf("三人房 engineSeatOf(2) = %d, 期望 2", got)
	}
}

// TestFourPlayerResultView 覆盖四人房结算映射：座位回映、轮空座位补 0、换庄随引擎结果。
func TestFourPlayerResultView(t *testing.T) {
	r := &Room{maxPlayers: 4, roundDealer: 1}
	res := &game.RoundResult{
		WinnerSeat: 1, DiscarderSeat: 0, NextDealerSeat: 1,
		Score:       game.ScoreResult{Deltas: []int{-4, 4, 0}},
		TotalDeltas: []int{-4, 4, 0},
		TingSeats:   []int{0, 1},
		BaoSeats:    []int{2},
	}
	view := r.resultView(res)
	if view.WinnerSeat != 2 {
		t.Fatalf("winner = %d, 期望真实座位 2", view.WinnerSeat)
	}
	if view.DiscarderSeat != 1 {
		t.Fatalf("discarder = %d, 期望真实座位 1", view.DiscarderSeat)
	}
	if view.NextDealerSeat != 2 {
		t.Fatalf("闲家胡牌后 next dealer = %d, 期望庄家下家 2", view.NextDealerSeat)
	}
	if len(view.Score.Deltas) != 4 || len(view.TotalDeltas) != 4 {
		t.Fatalf("得失分长度 = %d/%d, 期望 4/4", len(view.Score.Deltas), len(view.TotalDeltas))
	}
	if view.Score.Deltas[1] != -4 || view.Score.Deltas[2] != 4 {
		t.Fatalf("得失分映射错误: %v", view.Score.Deltas)
	}
	if view.Score.Deltas[0] != 0 || view.Score.Deltas[3] != 0 {
		t.Fatalf("轮空座位得失分应为 0: %v", view.Score.Deltas)
	}
	if len(view.TingSeats) != 2 || view.TingSeats[0] != 1 || view.TingSeats[1] != 2 {
		t.Fatalf("查叫座位映射错误: %v", view.TingSeats)
	}
	if len(view.BaoSeats) != 1 || view.BaoSeats[0] != 0 {
		t.Fatalf("爆牌座位映射错误: %v", view.BaoSeats)
	}
	// 原结果不允许被修改。
	if res.WinnerSeat != 1 || len(res.Score.Deltas) != 3 {
		t.Fatalf("resultView 不应修改引擎结算: %+v", res)
	}

	// 庄家胡牌时引擎给出连庄（engine seat 0 -> 房间座位 1）。
	dealerWin := &game.RoundResult{
		WinnerSeat: 0, DiscarderSeat: -1, NextDealerSeat: 0,
		Score: game.ScoreResult{Deltas: []int{4, -2, -2}}, TotalDeltas: []int{4, -2, -2},
	}
	if got := r.resultView(dealerWin).NextDealerSeat; got != 1 {
		t.Fatalf("庄家胡牌应连庄在房间座位 1，实际 %d", got)
	}
}

// TestFourPlayerAwakeSettlement 覆盖兴文四人房醒家结算：胡牌由胡牌者支付，荒庄三名上桌者各付。
func TestFourPlayerAwakeSettlement(t *testing.T) {
	r := &Room{
		maxPlayers: 4, roundDealer: 1,
		rules: game.RuleConfig{
			Region: game.RegionXingwen, MaxPlayers: 4, BaseScore: 2, Cap: 80,
			SpecialPlays: []game.SpecialPlay{game.SpecialInfinityGui, game.SpecialRedBottom},
		},
	}
	// 庄家房间座位 1；引擎座位 1（下家）胡牌 → 房间座位 2 为胡牌者，房间座位 3 轮空为醒家。
	hu := &game.RoundResult{
		Reason: "hu", WinnerSeat: 1, DiscarderSeat: 0, NextDealerSeat: 1,
		Score:       game.ScoreResult{Fan: 4, Deltas: []int{-4, 4, 0}},
		TotalDeltas: []int{-4, 4, 0},
	}
	view := r.resultView(hu)
	if view.Awake == nil {
		t.Fatal("兴文四人房应产生醒家结算")
	}
	if view.Awake.Seat != 3 || view.Awake.Points != 4 || view.Awake.Total != 4 {
		t.Fatalf("醒家结算错误: %+v", view.Awake)
	}
	if view.Score.Deltas[2] != 0 || view.Score.Deltas[3] != 4 || view.TotalDeltas[3] != 4 {
		// 赢家由胡牌者座位 2 支付：原 +4 扣除醒家 4 后为 0；醒家 +4。
		t.Fatalf("胡牌醒家得失分错误: deltas=%v total=%v", view.Score.Deltas, view.TotalDeltas)
	}
	if view.Score.Deltas[2] != 0 || view.Score.Deltas[1] != -4 {
		t.Fatalf("胡牌者与点炮者得失分错误: %v", view.Score.Deltas)
	}
	if hu.Score.Deltas[3-3] != -4 || len(hu.Score.Deltas) != 3 {
		t.Fatalf("resultView 不应修改引擎结算: %+v", hu)
	}

	// 荒庄：底牌为红，无限归 ×2 + 红底 ×2，大胡底分 4 → 单份 16，三家各付，醒家净得 48。
	draw := &game.RoundResult{
		Reason: "draw", WinnerSeat: -1, DiscarderSeat: -1, NextDealerSeat: 1,
		Score:       game.ScoreResult{Deltas: []int{0, 0, 0}, BottomCard: game.Card{Suit: game.SuitLower, Rank: 2}},
		TotalDeltas: []int{0, 0, 0},
	}
	view = r.resultView(draw)
	if view.Awake == nil || view.Awake.Points != 16 || view.Awake.Total != 48 {
		t.Fatalf("荒庄醒家结算错误: %+v", view.Awake)
	}
	for _, seat := range []int{1, 2, 0} { // 上桌房间座位：庄家 1、下家 2、上家 0
		if view.Score.Deltas[seat] != -16 || view.TotalDeltas[seat] != -16 {
			t.Fatalf("荒庄上桌座位 %d 应扣 16: %v", seat, view.Score.Deltas)
		}
	}
	if view.Score.Deltas[3] != 48 || view.TotalDeltas[3] != 48 {
		t.Fatalf("荒庄醒家应得 48: %v", view.Score.Deltas)
	}
}

// TestFourPlayerAwakeSettlementIdempotent 覆盖广播、重连重复构建结算视图：
// 每次都从引擎原始结果计算，不能把醒家支付重复累加，也不能污染引擎结果。
func TestFourPlayerAwakeSettlementIdempotent(t *testing.T) {
	r := &Room{
		maxPlayers: 4, roundDealer: 0,
		rules: game.RuleConfig{Region: game.RegionXingwen, MaxPlayers: 4, BaseScore: 2, Cap: 80},
	}
	raw := &game.RoundResult{
		Reason: "hu", WinnerSeat: 0, DiscarderSeat: -1, NextDealerSeat: 0,
		Score:       game.ScoreResult{Fan: 2, Deltas: []int{4, -2, -2}},
		TotalDeltas: []int{14, -6, -8},
	}
	first := r.resultView(raw)
	second := r.resultView(raw)
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("重复构建醒家结算结果不一致: first=%+v second=%+v", first, second)
	}
	if !reflect.DeepEqual(raw.Score.Deltas, []int{4, -2, -2}) || !reflect.DeepEqual(raw.TotalDeltas, []int{14, -6, -8}) {
		t.Fatalf("重复构建不应修改引擎原始结果: %+v", raw)
	}
	// 小胡底分 2 的一半为 1，赢家倍数 2，醒家座位 2 收 2；赢家座位 0 支付。
	if got, want := first.Score.Deltas, []int{2, -2, 2, -2}; !reflect.DeepEqual(got, want) {
		t.Fatalf("醒家本局得失分 = %v, 期望 %v", got, want)
	}
	if got, want := first.TotalDeltas, []int{12, -6, 2, -8}; !reflect.DeepEqual(got, want) {
		t.Fatalf("醒家局内累计分 = %v, 期望 %v", got, want)
	}
}

// TestFourPlayerCircleAdvancesEveryFourRounds 覆盖四人房 4 局一圈：庄家顺移回起始庄时切圈牌。
func TestFourPlayerCircleAdvancesEveryFourRounds(t *testing.T) {
	r := &Room{maxPlayers: 4, roundDealer: 0, circleStartDeal: 0}
	for round := 1; round <= 4; round++ {
		next := r.roomSeatOf(1)
		r.advanceCircle(r.roundDealer, next)
		r.roundDealer = next
		if round < 4 && r.circleIndex != 0 {
			t.Fatalf("第 %d 局不应换圈，circleIndex = %d", round, r.circleIndex)
		}
	}
	if r.circleIndex != 1 {
		t.Fatalf("四局跑完一圈应切到下一张圈牌，circleIndex = %d", r.circleIndex)
	}
}

// TestFourPlayerRoomRejectsCompetition 覆盖四人房只在普通建房开放：归属比赛时拒绝创建。
func TestFourPlayerRoomRejectsCompetition(t *testing.T) {
	manager := NewManager(Options{TickInterval: 10 * time.Millisecond})
	rules := game.DefaultRuleConfig()
	rules.MaxPlayers = 4
	err := manager.Create(context.Background(), newFakeConn("user-1", "sess-1"), &daerapi.CreateRoomRequest{
		GameMode: "classic", Rounds: 4, CompetitionId: "comp-1", Rules: protoconv.RuleConfigToProto(rules),
	})
	if !errors.Is(err, ErrInvalidRules) {
		t.Fatalf("比赛房四人创建 err = %v, 期望 ErrInvalidRules", err)
	}
}

// TestFourPlayerTrainingRoomSeatsThreeBots 覆盖四人训练房：1 真人 + 3 机器人补满座位。
func TestFourPlayerTrainingRoomSeatsThreeBots(t *testing.T) {
	manager := NewManager(Options{
		TickInterval: 10 * time.Millisecond,
		Bots:         &fakeBotPool{},
	})
	rules := game.DefaultRuleConfig()
	rules.MaxPlayers = 4
	owner := newFakeConn("user-1", "sess-1")
	if err := manager.Create(context.Background(), owner, &daerapi.CreateRoomRequest{
		GameMode: "classic", Rounds: 4, Training: true, Rules: protoconv.RuleConfigToProto(rules),
	}); err != nil {
		t.Fatalf("create four-player training room: %v", err)
	}
	if !waitFor(t, 3*time.Second, func() bool {
		snapshot := owner.find(func(ev *daerapi.RoomEvent) bool { return ev.GetSnapshot() != nil })
		if snapshot == nil {
			return false
		}
		players := snapshot.GetSnapshot().GetRoom().GetPlayers()
		if len(players) != 4 {
			return false
		}
		bots := 0
		for _, p := range players {
			if p.GetUserId() != "user-1" {
				bots++
			}
		}
		return bots == 3
	}) {
		t.Fatal("four-player training room did not seat three bots")
	}

	state := owner.find(func(ev *daerapi.RoomEvent) bool { return ev.GetSnapshot() != nil }).GetSnapshot().GetRoom()
	if got := state.GetMaxPlayers(); got != 4 {
		t.Fatalf("training room max_players = %d, 期望 4", got)
	}
}
