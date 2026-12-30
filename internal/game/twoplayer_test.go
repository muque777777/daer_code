package game

import (
	"reflect"
	"testing"
)

// twoPlayerEngine 构造已进入行牌阶段的二人引擎，便于直接摆牌验证行牌与结算。
func twoPlayerEngine(cfg RuleConfig) *Engine {
	if cfg.MaxPlayers == 0 {
		cfg.MaxPlayers = 2
	}
	e := NewEngine([]string{"u0", "u1"}, cfg, 0, 1)
	e.turn.phase = PhasePlaying
	e.turn.current = 0
	e.turn.awaiting = true
	e.turn.opening = false
	e.settle.bottomCard = c(SuitLower, 9)
	e.settle.circleCard = c(SuitLower, 9)
	for _, p := range e.players {
		p.HasEntered = true
	}
	return e
}

func TestTwoPlayerStartDeal(t *testing.T) {
	cfg := DefaultRuleConfig()
	cfg.MaxPlayers = 2
	e := NewEngine([]string{"u0", "u1"}, cfg, 0, 1)
	if err := e.Start(); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	// 二人房使用同一副牌的前 40 张，二人各 20 张；无起手垅与爆牌时直接进入庄家行牌。
	if e.Phase() != PhasePlaying || e.CurrentSeat() != 0 || !e.turn.awaiting {
		t.Fatalf("开局状态错误: phase=%v current=%d awaiting=%v", e.Phase(), e.CurrentSeat(), e.turn.awaiting)
	}
	if got := len(e.Player(0).Hand); got != 21 {
		t.Fatalf("庄家手牌 = %d, 期望 21", got)
	}
	if got := len(e.Player(1).Hand); got != 20 {
		t.Fatalf("闲家手牌 = %d, 期望 20", got)
	}
	if e.WallRemain() != 39 {
		t.Fatalf("二人房牌墙 = %d, 期望 39", e.WallRemain())
	}
	total := e.WallRemain() + len(e.Player(0).Hand) + len(e.Player(1).Hand)
	if total != TotalCards {
		t.Fatalf("牌数合计 = %d, 期望 %d", total, TotalCards)
	}
}

func TestStartRejectsPlayerCountMismatch(t *testing.T) {
	// 二人座位却按三人规则开局：人数与规则不一致，应拒绝发牌。
	e := NewEngine([]string{"u0", "u1"}, DefaultRuleConfig(), 0, 1)
	if err := e.Start(); err == nil {
		t.Fatal("二人座位 + 三人规则应拒绝开局")
	}
	// 超过三人同样不支持。
	four := NewEngine([]string{"u0", "u1", "u2", "u3"}, DefaultRuleConfig(), 0, 1)
	if err := four.Start(); err == nil {
		t.Fatal("四人座位应拒绝开局")
	}
}

func TestTwoPlayerDiscardAndFlipAdvance(t *testing.T) {
	e := twoPlayerEngine(DefaultRuleConfig())
	e.Player(0).Hand = []Card{c(SuitLower, 1)}
	e.Player(1).Hand = []Card{c(SuitUpper, 9)}
	d := c(SuitUpper, 4)
	e.turn.wall = []Card{d}
	if err := e.Discard(1, c(SuitUpper, 9)); err != ErrNotYourTurn {
		t.Fatalf("非法打牌错误 = %v", err)
	}
	if err := e.Discard(0, c(SuitLower, 1)); err != nil {
		t.Fatal(err)
	}
	// 唯一对手是下家：无牌可响应时翻牌自动打入牌河，随后摸空牌墙黄庄。
	p1 := e.Player(1)
	if len(p1.ExposedDraws) != 0 || len(p1.Discards) != 1 || p1.Discards[0] != d {
		t.Fatalf("翻牌应自动进牌河: exposed=%v discards=%v", p1.ExposedDraws, p1.Discards)
	}
	if len(p1.DiscardTags) != 1 || p1.DiscardTags[0] != DiscardTagFlip {
		t.Fatalf("翻牌标记错误: %v", p1.DiscardTags)
	}
	res := e.Result()
	if e.Phase() != PhaseFinished || res == nil || res.Reason != "draw" {
		t.Fatalf("牌墙耗尽后应黄庄: phase=%v result=%+v", e.Phase(), res)
	}
	if len(res.Score.Deltas) != 2 || res.Score.Deltas[0] != 0 || res.Score.Deltas[1] != 0 {
		t.Fatalf("泸州黄庄不应赔付: %v", res.Score.Deltas)
	}
}

func TestTwoPlayerOpponentCanChiDiscard(t *testing.T) {
	e := twoPlayerEngine(DefaultRuleConfig())
	e.Player(0).Hand = []Card{c(SuitLower, 1), c(SuitUpper, 9)}
	e.Player(1).Hand = []Card{c(SuitLower, 2), c(SuitLower, 3), c(SuitUpper, 8)}
	e.turn.wall = []Card{c(SuitUpper, 4)}
	if err := e.Discard(0, c(SuitLower, 1)); err != nil {
		t.Fatal(err)
	}
	// 二人房唯一对手同时是下家，舍牌可直接吃。
	opts, ok := e.PendingClaim()[1]
	if !ok || !opts.CanChi {
		t.Fatalf("唯一对手应可吃舍牌: %+v", opts)
	}
	if err := e.ClaimChi(1, [2]Card{c(SuitLower, 2), c(SuitLower, 3)}); err != nil {
		t.Fatalf("吃牌失败: %v", err)
	}
	p := e.Player(1)
	if len(p.Melds) != 1 || p.Melds[0].Kind != MeldChi {
		t.Fatalf("吃后副露错误: %+v", p.Melds)
	}
	if e.CurrentSeat() != 1 || !e.turn.awaiting {
		t.Fatalf("吃后应由座位 1 出牌: current=%d awaiting=%v", e.CurrentSeat(), e.turn.awaiting)
	}
	if len(p.Hand) != 1 || p.Hand[0] != c(SuitUpper, 8) {
		t.Fatalf("吃后手牌错误: %v", p.Hand)
	}
	if err := e.Discard(1, c(SuitUpper, 8)); err != nil {
		t.Fatalf("吃后应可出牌: %v", err)
	}
}

func TestTwoPlayerSinglePayerSettlement(t *testing.T) {
	cfg := DefaultRuleConfig()
	cfg.MaxPlayers = 2

	selfDraw := SettleHu(ScoreInput{
		Config: cfg, HuShu: 10, WinnerSeat: 0, WinType: WinSelfDraw,
		PlayerCount: 2, DealerSeat: 0,
	})
	if selfDraw.Points <= 0 {
		t.Fatalf("自摸得分应大于 0: %+v", selfDraw)
	}
	if want := []int{selfDraw.Points, -selfDraw.Points}; !reflect.DeepEqual(selfDraw.Deltas, want) {
		t.Fatalf("二人自摸应由唯一对手单付: got=%v want=%v", selfDraw.Deltas, want)
	}

	cfg.DiscardPayAll = true
	discard := SettleHu(ScoreInput{
		Config: cfg, HuShu: 10, WinnerSeat: 1, DiscarderSeat: 0, WinType: WinDiscard,
		PlayerCount: 2, DealerSeat: 0,
	})
	if want := []int{-discard.Points, discard.Points}; !reflect.DeepEqual(discard.Deltas, want) {
		t.Fatalf("二人点炮仅放炮者单付: got=%v want=%v", discard.Deltas, want)
	}
	if discard.Deltas[0]+discard.Deltas[1] != 0 {
		t.Fatalf("净得分之和应为 0: %v", discard.Deltas)
	}
}

func TestTwoPlayerDrawCheckReady(t *testing.T) {
	cfg := DefaultRuleConfig()
	cfg.Region = RegionXingwen
	cfg.BaseScore = 2
	cfg.Cap = 80
	cfg.MaxPlayers = 2
	cfg.SpecialPlays = []SpecialPlay{SpecialCheckReady}
	e := twoPlayerEngine(cfg)
	// 座位 0：小写 1~6 各一坎 + 一对小八，唯一听口小八。
	for _, rank := range []Rank{1, 2, 3, 4, 5, 6} {
		e.Player(0).Hand = append(e.Player(0).Hand, repeat(c(SuitLower, rank), 3)...)
	}
	e.Player(0).Hand = append(e.Player(0).Hand, repeat(c(SuitLower, 8), 2)...)
	// 座位 1：小写 1~5 各四张，任何补牌都超过四张同面，必然未下叫。
	for _, rank := range []Rank{1, 2, 3, 4, 5} {
		e.Player(1).Hand = append(e.Player(1).Hand, repeat(c(SuitLower, rank), 4)...)
	}

	e.finishDraw()
	res := e.Result()
	if res == nil || res.Reason != "draw" {
		t.Fatalf("黄庄结果错误: %+v", res)
	}
	if len(res.TingSeats) != 1 || res.TingSeats[0] != 0 {
		t.Fatalf("下叫座位 = %v, 期望 [0]", res.TingSeats)
	}
	if len(res.Score.Deltas) != 2 || res.Score.Deltas[0] <= 0 || res.Score.Deltas[1] >= 0 {
		t.Fatalf("未下叫者应单付给下叫者: %v", res.Score.Deltas)
	}
	if res.Score.Deltas[0]+res.Score.Deltas[1] != 0 {
		t.Fatalf("净得分之和应为 0: %v", res.Score.Deltas)
	}
	if res.NextDealerSeat != 0 {
		t.Fatalf("庄家已下叫应连庄, 实际 %d", res.NextDealerSeat)
	}
}
