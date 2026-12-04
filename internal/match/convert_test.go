package match

import (
	"testing"

	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/game"
)

func newStartedEngine(t *testing.T) *game.Engine {
	t.Helper()
	engine := game.NewEngine([]string{"u0", "u1", "u2"}, game.DefaultRuleConfig(), 0, 7)
	if err := engine.Start(); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	if engine.Phase() != game.PhaseDeclaring {
		return engine
	}
	for seat := 0; seat < engine.PlayerCount(); seat++ {
		if err := engine.Pass(seat); err != nil {
			t.Fatalf("座位 %d 放弃爆牌失败: %v", seat, err)
		}
	}
	return engine
}

// TestProtoMessagesCarryProtocolVersion 锁定下发的房间/牌局/结算消息都带协议版本号。
func TestProtoMessagesCarryProtocolVersion(t *testing.T) {
	engine := newStartedEngine(t)
	room := &roomState{RoomID: "room", Engine: engine, TotalDeltas: []int{0, 0, 0}}

	if got := buildGameStateProto(room, engine.SnapshotFor(0)).GetProtocolVersion(); got != daerapi.ProtocolVersion {
		t.Fatalf("GameState.protocol_version = %d, 期望 %d", got, daerapi.ProtocolVersion)
	}
	if got := buildRoomStateProto(room).GetProtocolVersion(); got != daerapi.ProtocolVersion {
		t.Fatalf("RoomState.protocol_version = %d, 期望 %d", got, daerapi.ProtocolVersion)
	}
	if got := buildGameResultProto(room, &game.RoundResult{}).GetProtocolVersion(); got != daerapi.ProtocolVersion {
		t.Fatalf("GameResult.protocol_version = %d, 期望 %d", got, daerapi.ProtocolVersion)
	}
}

// TestBuildGameStateProtoDeclaringPhase 锁定发牌后的爆牌声明阶段与表态字段下发。
func TestBuildGameStateProtoDeclaringPhase(t *testing.T) {
	engine := game.NewEngine([]string{"u0", "u1", "u2"}, game.DefaultRuleConfig(), 0, 930)
	if err := engine.Start(); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	room := &roomState{RoomID: "room", Engine: engine}

	gs := buildGameStateProto(room, engine.SnapshotFor(0))
	if gs.GetPhase() != game.PhaseDeclaring.String() {
		t.Fatalf("Phase = %q, 期望 %q", gs.GetPhase(), game.PhaseDeclaring.String())
	}
	if gs.GetDeclareDeadlineMs() == 0 {
		t.Fatal("声明阶段应下发 declare_deadline_ms")
	}
	for seat, p := range gs.GetPlayers() {
		if p.GetDeclareResponded() {
			t.Fatalf("座位 %d 尚未表态，declare_responded 应为 false", seat)
		}
	}

	if err := engine.Pass(1); err != nil {
		t.Fatalf("座位 1 放弃爆牌失败: %v", err)
	}
	gs = buildGameStateProto(room, engine.SnapshotFor(0))
	if !gs.GetPlayers()[1].GetDeclareResponded() {
		t.Fatal("座位 1 已放弃爆牌，declare_responded 应为 true")
	}
	if got := len(gs.GetSelfHand()); got != 20 {
		t.Fatalf("声明阶段 SelfHand = %d 张, 期望 20", got)
	}
}

// TestBuildGameStateProtoUsesCommonTable 锁定 v3 公共牌河/副露只走 table，players 内不再重复。
func TestBuildGameStateProtoUsesCommonTable(t *testing.T) {
	engine := newStartedEngine(t)
	engine.Player(0).Discards = []game.Card{{Suit: game.SuitLower, Rank: 5}}
	engine.Player(0).DiscardTags = []string{"discard"}
	engine.Player(0).ExposedDraws = []game.Card{{Suit: game.SuitUpper, Rank: 2}}
	engine.Player(0).Melds = []game.Meld{{
		Kind:  game.MeldPeng,
		Cards: []game.Card{{Suit: game.SuitLower, Rank: 3}, {Suit: game.SuitLower, Rank: 3}, {Suit: game.SuitLower, Rank: 3}},
	}}
	room := &roomState{RoomID: "room", Engine: engine}

	gs := buildGameStateProto(room, engine.SnapshotFor(0))
	table := gs.GetTable()
	if table == nil || len(table.GetSeats()) != len(gs.GetPlayers()) {
		t.Fatalf("table.seats 应与 players 一一对应，实际 table=%v players=%d", table, len(gs.GetPlayers()))
	}
	seat0 := table.GetSeats()[0]
	if len(seat0.GetDiscards()) != 1 || len(seat0.GetMelds()) != 1 || len(seat0.GetExposedDraws()) != 1 {
		t.Fatalf("table.seats[0] 公共信息缺失：%+v", seat0)
	}
	if got := seat0.GetDiscardTags(); len(got) != 1 || got[0] != "discard" {
		t.Fatalf("table.seats[0].discard_tags = %v, 期望 [discard]", got)
	}
	for i, p := range gs.GetPlayers() {
		if len(p.GetDiscards()) != 0 || len(p.GetMelds()) != 0 ||
			len(p.GetExposedDraws()) != 0 || len(p.GetDiscardTags()) != 0 {
			t.Fatalf("座位 %d 的公共牌河/副露不应在 players 内重复下发", i)
		}
	}
}

// TestBuildGameResultProtoOmitsHands 锁定 v3 结算不再重复下发 hands。
func TestBuildGameResultProtoOmitsHands(t *testing.T) {
	engine := newStartedEngine(t)
	var hand []game.Card
	for _, rank := range []game.Rank{1, 2, 3, 4, 5, 6, 8} {
		for i := 0; i < 3; i++ {
			hand = append(hand, game.Card{Suit: game.SuitLower, Rank: rank})
		}
	}
	engine.Player(0).Hand = hand
	if err := engine.SelfDrawWin(0); err != nil {
		t.Fatalf("SelfDrawWin 失败: %v", err)
	}
	room := &roomState{RoomID: "room", Engine: engine}

	gr := buildGameResultProto(room, engine.Result())
	if got := len(gr.GetHands()); got != 0 {
		t.Fatalf("GameResult.hands 应为空（v3 已停止填充），实际 %d 条", got)
	}
	// 结束态 GameState 仍应公示手牌，供前端组装结算展示。
	gs := buildGameStateProto(room, engine.SnapshotFor(0))
	for seat, p := range gs.GetPlayers() {
		if len(p.GetHand()) == 0 {
			t.Fatalf("结束公示时座位 %d 的手牌应下发", seat)
		}
	}
}

// TestBuildGameStateProtoHidesHandsWhilePlaying 锁定对局中只下发自摸手牌、不下发他人手牌。
func TestBuildGameStateProtoHidesHandsWhilePlaying(t *testing.T) {
	engine := newStartedEngine(t)
	room := &roomState{RoomID: "room", Engine: engine}

	gs := buildGameStateProto(room, engine.SnapshotFor(0))
	if gs.GetPhase() != game.PhasePlaying.String() {
		t.Fatalf("Phase = %q, 期望 %q", gs.GetPhase(), game.PhasePlaying.String())
	}
	if got := len(gs.GetSelfHand()); got != 21 {
		t.Fatalf("庄家 SelfHand = %d 张, 期望 21", got)
	}
	if got := len(gs.GetPlayers()); got != 3 {
		t.Fatalf("Players = %d, 期望 3", got)
	}
	for seat, p := range gs.GetPlayers() {
		if len(p.GetHand()) != 0 {
			t.Fatalf("对局中座位 %d 的手牌不应下发，实际 %d 张", seat, len(p.GetHand()))
		}
	}
}

// TestBuildGameStateProtoRevealsHandsWhenFinished 锁定本局结束公示时下发所有玩家手牌。
func TestBuildGameStateProtoRevealsHandsWhenFinished(t *testing.T) {
	engine := newStartedEngine(t)

	// 用小写 1~6、8 各三张组成 21 张七坎手牌，自摸后引擎进入 finished。
	var hand []game.Card
	for _, rank := range []game.Rank{1, 2, 3, 4, 5, 6, 8} {
		for i := 0; i < 3; i++ {
			hand = append(hand, game.Card{Suit: game.SuitLower, Rank: rank})
		}
	}
	engine.Player(0).Hand = hand
	if err := engine.SelfDrawWin(0); err != nil {
		t.Fatalf("SelfDrawWin 失败: %v", err)
	}
	if engine.Phase() != game.PhaseFinished {
		t.Fatalf("Phase = %v, 期望 finished", engine.Phase())
	}

	room := &roomState{RoomID: "room", Engine: engine}
	gs := buildGameStateProto(room, engine.SnapshotFor(0))
	if gs.GetPhase() != game.PhaseFinished.String() {
		t.Fatalf("Phase = %q, 期望 %q", gs.GetPhase(), game.PhaseFinished.String())
	}
	if got := len(gs.GetSelfHand()); got != 21 {
		t.Fatalf("赢家 SelfHand = %d 张, 期望 21", got)
	}
	for seat, p := range gs.GetPlayers() {
		if len(p.GetHand()) == 0 {
			t.Fatalf("结束公示时座位 %d 的手牌应下发", seat)
		}
		if len(p.GetHand()) != int(p.GetHandCount()) {
			t.Fatalf("座位 %d 下发手牌 %d 张, 与 HandCount %d 不一致",
				seat, len(p.GetHand()), p.GetHandCount())
		}
	}
}
