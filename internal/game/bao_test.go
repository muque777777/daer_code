package game

import "testing"

// baoListeningHand 返回 20 张已下叫的手牌：六坎 + 大贰大四，补大叁即可成牌。
func baoListeningHand() []Card {
	var hand []Card
	for _, rank := range []Rank{1, 3, 5, 7, 9} {
		hand = append(hand, repeat(c(SuitLower, rank), 3)...)
	}
	hand = append(hand, repeat(c(SuitUpper, 1), 3)...)
	return append(hand, c(SuitUpper, 2), c(SuitUpper, 4))
}

// baoJunkHand 返回 20 张明显未下叫的手牌，用于验证不具备爆牌资格。
func baoJunkHand() []Card {
	var hand []Card
	for _, face := range []Card{
		c(SuitLower, 1), c(SuitLower, 10), c(SuitUpper, 1), c(SuitUpper, 10),
	} {
		hand = append(hand, repeat(face, 3)...)
	}
	for _, face := range []Card{
		c(SuitLower, 2), c(SuitUpper, 2), c(SuitLower, 9), c(SuitUpper, 9),
	} {
		hand = append(hand, repeat(face, 2)...)
	}
	return hand
}

// resetDealtQuads 在测试改写发牌手牌后重算起手垅，避免残留旧发牌的待示众标记。
func resetDealtQuads(e *Engine) {
	for _, p := range e.players {
		p.dealtQuads = dealtQuads(p.Hand)
	}
}

func TestDeclareBaoRequiresTingHand(t *testing.T) {
	e := NewEngine([]string{"u0", "u1", "u2"}, DefaultRuleConfig(), 0, 930)
	if err := e.Start(); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	e.Player(0).Hand = baoListeningHand()
	e.Player(1).Hand = baoJunkHand()
	e.Player(2).Hand = baoJunkHand()

	if !e.CanDeclareBao(0) || e.CanDeclareBao(1) || e.CanDeclareBao(2) {
		t.Fatalf("爆牌资格判定错误: 0=%v 1=%v 2=%v",
			e.CanDeclareBao(0), e.CanDeclareBao(1), e.CanDeclareBao(2))
	}
	if err := e.DeclareBao(1); err != ErrCannotBao {
		t.Fatalf("未下叫爆牌错误 = %v, 期望 ErrCannotBao", err)
	}
	if err := e.DeclareBao(0); err != nil {
		t.Fatalf("下叫玩家爆牌失败: %v", err)
	}
	if !e.Player(0).Bao || !e.Player(0).DeclareResponded {
		t.Fatalf("爆牌状态未记录: %+v", e.Player(0))
	}
}

func TestDeclareBaoWindowAndDealerExtraDraw(t *testing.T) {
	t.Run("庄家爆牌不补摸", func(t *testing.T) {
		e := NewEngine([]string{"u0", "u1", "u2"}, DefaultRuleConfig(), 0, 930)
		if err := e.Start(); err != nil {
			t.Fatalf("Start 失败: %v", err)
		}
		e.Player(0).Hand = baoListeningHand()
		e.Player(1).Hand = baoJunkHand()
		e.Player(2).Hand = baoJunkHand()
		resetDealtQuads(e)

		if err := e.DeclareBao(0); err != nil {
			t.Fatal(err)
		}
		if err := e.Pass(1); err != nil {
			t.Fatal(err)
		}
		if err := e.Pass(2); err != nil {
			t.Fatal(err)
		}
		if e.Phase() != PhasePlaying || e.CurrentSeat() != 0 || !e.turn.awaiting {
			t.Fatalf("声明结束后状态错误: phase=%v current=%d awaiting=%v",
				e.Phase(), e.CurrentSeat(), e.turn.awaiting)
		}
		if got := len(e.Player(0).Hand); got != 20 {
			t.Fatalf("爆牌庄家不应补摸，手牌 = %d, 期望 20", got)
		}
		if e.WallRemain() != 20 {
			t.Fatalf("爆牌庄家不应消耗底牌，剩余 = %d, 期望 20", e.WallRemain())
		}
		// 庄家首舍仍可正常打出非坎牌。
		if err := e.Discard(0, c(SuitUpper, 2)); err != nil {
			t.Fatalf("爆牌庄家首舍失败: %v", err)
		}
	})

	t.Run("闲家爆牌庄家仍补摸", func(t *testing.T) {
		e := NewEngine([]string{"u0", "u1", "u2"}, DefaultRuleConfig(), 0, 930)
		if err := e.Start(); err != nil {
			t.Fatalf("Start 失败: %v", err)
		}
		e.Player(0).Hand = baoJunkHand()
		e.Player(1).Hand = baoListeningHand()
		e.Player(2).Hand = baoJunkHand()
		resetDealtQuads(e)

		if err := e.DeclareBao(1); err != nil {
			t.Fatal(err)
		}
		if err := e.Pass(0); err != nil {
			t.Fatal(err)
		}
		if err := e.Pass(2); err != nil {
			t.Fatal(err)
		}
		if e.Phase() != PhasePlaying || e.CurrentSeat() != 0 {
			t.Fatalf("声明结束后应轮到庄家: phase=%v current=%d", e.Phase(), e.CurrentSeat())
		}
		if got := len(e.Player(0).Hand); got != 21 {
			t.Fatalf("未爆牌庄家应补摸到 21 张，实际 %d", got)
		}
		if e.WallRemain() != 19 {
			t.Fatalf("庄家补摸后底牌 = %d, 期望 19", e.WallRemain())
		}
	})
}

func TestBaoCannotChiPengButMustZhao(t *testing.T) {
	d := c(SuitLower, 2)
	e := controlledEngine(DefaultRuleConfig())
	e.Player(1).Bao = true
	e.Player(1).Hand = []Card{d, d, d, c(SuitUpper, 5)}
	e.claim.lastDiscardSeat = 0
	e.turn.lastCardIsDraw = false

	opts := e.claimOptionsFor(1, d)
	if opts.CanChi || opts.CanPeng {
		t.Fatalf("爆牌后不应提供吃/碰: %+v", opts)
	}
	if !opts.CanZhao || !opts.MustClaim {
		t.Fatalf("爆牌后有招必须招: %+v", opts)
	}

	// 取消爆牌后，同一手牌应恢复碰/吃能力。
	e.Player(1).Bao = false
	e.Player(1).Hand = []Card{d, d, c(SuitLower, 3), c(SuitLower, 4)}
	opts = e.claimOptionsFor(1, d)
	if !opts.CanChi && !opts.CanPeng {
		t.Fatalf("非爆牌状态应保留吃/碰: %+v", opts)
	}
}

func TestBaoZhaoSkipsDiscard(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	p := e.Player(0)
	p.Bao = true
	quad := c(SuitLower, 6)
	p.Hand = repeat(quad, 4)
	e.turn.wall = []Card{c(SuitUpper, 4), c(SuitUpper, 5)}
	if err := e.DeclareQuad(0, quad); err != nil {
		t.Fatal(err)
	}
	if len(p.Discards) != 0 {
		t.Fatalf("爆牌玩家招牌后不应出牌: %v", p.Discards)
	}
	if e.CurrentSeat() == 0 {
		t.Fatalf("爆牌玩家招牌后应直接轮到下家，current=%d", e.CurrentSeat())
	}
}

func TestBaoFanTypes(t *testing.T) {
	cfg := DefaultRuleConfig()
	base, _, _, _, _ := EvaluateFan(ScoreInput{Config: cfg, HuShu: 11, WinType: WinDiscard})
	cases := []struct {
		name    string
		in      ScoreInput
		want    int
		pattern string
	}{
		{"爆胡", ScoreInput{Config: cfg, HuShu: 11, WinType: WinDiscard, BaoCount: 1, WinnerBao: true}, 2, "bao_hu"},
		{"杀爆", ScoreInput{Config: cfg, HuShu: 11, WinType: WinDiscard, BaoCount: 1}, 2, "sha_bao"},
		{"顶爆胡", ScoreInput{Config: cfg, HuShu: 11, WinType: WinDiscard, BaoCount: 2, WinnerBao: true}, 4, "ding_bao_hu"},
		{"顶爆胡覆盖爆胡", ScoreInput{Config: cfg, HuShu: 11, WinType: WinDiscard, BaoCount: 2}, 4, "ding_bao_hu"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fan, _, _, patterns, _ := EvaluateFan(tc.in)
			if fan-base != tc.want {
				t.Fatalf("爆牌番 = %d, 期望 %d（base=%d）", fan-base, tc.want, base)
			}
			if !containsString(patterns, tc.pattern) {
				t.Fatalf("缺少番型 %q: %v", tc.pattern, patterns)
			}
		})
	}
}

func TestBaoSeatsRecordedInResult(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	e.Player(0).Bao = true
	var hand []Card
	for _, rank := range []Rank{1, 2, 3, 4, 5, 6, 8} {
		hand = append(hand, repeat(c(SuitLower, rank), 3)...)
	}
	e.Player(0).Hand = hand
	e.turn.justDrew = true
	if err := e.SelfDrawWin(0); err != nil {
		t.Fatalf("自摸失败: %v", err)
	}
	res := e.Result()
	if len(res.BaoSeats) != 1 || res.BaoSeats[0] != 0 {
		t.Fatalf("结算爆牌座位 = %v, 期望 [0]", res.BaoSeats)
	}
	if !containsString(res.Score.Patterns, "bao_hu") {
		t.Fatalf("爆牌者自摸应计入爆胡: %v", res.Score.Patterns)
	}
}
