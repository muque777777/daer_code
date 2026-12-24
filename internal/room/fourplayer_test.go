package room

import (
	"context"
	"errors"
	"testing"
	"time"

	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/game"
	"github.com/muque777777/daer_code/internal/protoconv"
)

// TestFourPlayerRoomCreateJoinAndStart 覆盖四人轮庄房：建房人数、满员拒绝第五人、
// 四人准备后庄家、下家、上家上桌，庄家对家轮空且不下发任何手牌。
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
