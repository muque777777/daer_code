package game

import (
	"testing"
	"time"
)

func controlledEngine(cfg RuleConfig) *Engine {
	e := NewEngine([]string{"u0", "u1", "u2"}, cfg, 0, 1)
	e.turn.phase = PhasePlaying
	e.turn.current = 0
	e.turn.awaiting = true
	e.turn.opening = false
	e.settle.bottomCard = c(SuitLower, 2)
	e.settle.circleCard = c(SuitLower, 2)
	for _, p := range e.players {
		p.HasEntered = true
	}
	return e
}

// closeDeclaring 依次放弃摆牌与爆牌，推进到庄家行牌。
// 起手垅已在开局自动示众，双垅补牌也无需玩家表态，这里只需处理摆牌与爆牌两个窗口。
func closeDeclaring(t *testing.T, e *Engine) {
	t.Helper()
	for step := 0; step < 64 && e.Phase() == PhaseDeclaring; step++ {
		switch e.declare.stage {
		case DeclareStageSpecial:
			if len(e.declare.specialPending) == 0 {
				t.Fatal("摆牌子阶段没有待表态座位，声明流程可能卡住")
			}
			for seat := range e.declare.specialPending {
				if err := e.DeclineSpecial(seat); err != nil {
					t.Fatalf("座位 %d 放弃摆牌失败: %v", seat, err)
				}
			}
		case DeclareStageBao:
			if len(e.declare.baoPending) == 0 {
				t.Fatal("爆牌子阶段没有待表态座位，声明流程可能卡住")
			}
			for seat := range e.declare.baoPending {
				if err := e.DeclineBao(seat); err != nil {
					t.Fatalf("座位 %d 放弃爆牌失败: %v", seat, err)
				}
			}
		default:
			e.advanceDeclare()
		}
	}
	if e.Phase() == PhaseDeclaring {
		t.Fatal("声明阶段未能结束")
	}
}

func TestEngineStartDeal(t *testing.T) {
	t.Run("无人可爆牌时跳过声明阶段", func(t *testing.T) {
		e := NewEngine([]string{"u0", "u1", "u2"}, DefaultRuleConfig(), 0, 1)
		if err := e.Start(); err != nil {
			t.Fatalf("Start 失败: %v", err)
		}
		if e.Phase() != PhasePlaying || e.CurrentSeat() != 0 || !e.turn.awaiting {
			t.Fatalf("开局状态错误: phase=%v current=%d awaiting=%v", e.Phase(), e.CurrentSeat(), e.turn.awaiting)
		}
		// 三家都不能爆牌：庄家直接补摸到 21 张，其余两家各 20 张。
		if got := len(e.Player(0).Hand); got != 21 {
			t.Fatalf("庄家手牌 = %d, 期望 21", got)
		}
		for _, seat := range []int{1, 2} {
			if got := len(e.Player(seat).Hand); got != 20 {
				t.Fatalf("座位 %d 手牌 = %d, 期望 20", seat, got)
			}
			if e.Player(seat).HasEntered {
				t.Fatalf("闲家 %d 起手不应视为已进牌", seat)
			}
		}
		if e.WallRemain() != 19 || !e.CircleCard().Valid() {
			t.Fatalf("牌墙或圈牌错误: remain=%d circle=%v", e.WallRemain(), e.CircleCard())
		}
		if !e.DeclareExpiry().IsZero() {
			t.Fatalf("跳过声明阶段后不应有声明截止时间: %v", e.DeclareExpiry())
		}
		total := e.WallRemain()
		for seat := 0; seat < 3; seat++ {
			total += len(e.Player(seat).Hand)
		}
		if total != TotalCards {
			t.Fatalf("牌数合计 = %d, 期望 %d", total, TotalCards)
		}
	})

	t.Run("有人可爆牌时进入声明阶段", func(t *testing.T) {
		e := NewEngine([]string{"u0", "u1", "u2"}, DefaultRuleConfig(), 0, 930)
		if err := e.Start(); err != nil {
			t.Fatalf("Start 失败: %v", err)
		}
		if e.Phase() != PhaseDeclaring || e.CurrentSeat() != 0 {
			t.Fatalf("开局状态错误: phase=%v current=%d", e.Phase(), e.CurrentSeat())
		}
		for seat := 0; seat < 3; seat++ {
			p := e.Player(seat)
			total := len(p.Hand)
			for _, meld := range p.Melds {
				total += len(meld.Cards)
			}
			if total != 20 {
				t.Fatalf("座位 %d 起手总牌数 = %d, 期望 20", seat, total)
			}
		}
		if e.WallRemain() != 20 || !e.CircleCard().Valid() {
			t.Fatalf("牌墙或圈牌错误: remain=%d circle=%v", e.WallRemain(), e.CircleCard())
		}
	})
}

func TestEngineDiscardAndAdvance(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	e.Player(0).Hand = []Card{c(SuitLower, 1)}
	e.Player(1).Hand = []Card{c(SuitUpper, 9)}
	e.Player(2).Hand = []Card{c(SuitUpper, 8)}
	d := c(SuitUpper, 4)
	e.turn.wall = []Card{d}
	if err := e.Discard(1, c(SuitUpper, 9)); err != ErrNotYourTurn {
		t.Fatalf("非法打牌错误 = %v", err)
	}
	if err := e.Discard(0, c(SuitLower, 1)); err != nil {
		t.Fatal(err)
	}
	p1 := e.Player(1)
	if len(p1.Hand) != 1 {
		t.Fatalf("普通摸牌不入手牌，手牌 = %v", p1.Hand)
	}
	// 翻牌无人可用：自动打入牌河，不再要求手动出牌。
	if len(p1.ExposedDraws) != 0 || len(p1.Discards) != 1 || p1.Discards[0] != d {
		t.Fatalf("翻牌应自动进牌河: exposed=%v discards=%v", p1.ExposedDraws, p1.Discards)
	}
	if len(p1.DiscardTags) != 1 || p1.DiscardTags[0] != DiscardTagFlip {
		t.Fatalf("翻牌标记错误: %v", p1.DiscardTags)
	}
	// 牌墙耗尽，本局黄庄结束。
	if e.Phase() != PhaseFinished {
		t.Fatalf("牌墙耗尽后应结束，实际 phase=%v", e.Phase())
	}
}

func TestDiscardRejectsBreakingKan(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	p := e.Player(0)
	kan := c(SuitLower, 3)
	p.Hand = []Card{kan, kan, kan, c(SuitUpper, 5)}

	if err := e.Discard(0, kan); err != ErrCannotBreakKan {
		t.Fatalf("拆坎出牌错误 = %v, 期望 ErrCannotBreakKan", err)
	}
	if len(p.Hand) != 4 || len(p.Discards) != 0 || !e.turn.awaiting || e.CurrentSeat() != 0 {
		t.Fatalf("拆坎被拒后状态被修改: hand=%v discards=%v awaiting=%v current=%d",
			p.Hand, p.Discards, e.turn.awaiting, e.CurrentSeat())
	}

	// 同一手牌打出非坎牌应允许，证明守卫只拦截三张相同的坎。
	e.turn.wall = []Card{c(SuitUpper, 7)}
	if err := e.Discard(0, c(SuitUpper, 5)); err != nil {
		t.Fatalf("打出非坎牌失败: %v", err)
	}
	if len(p.Discards) != 1 || p.Discards[0] != c(SuitUpper, 5) {
		t.Fatalf("非坎牌未进入牌河: %v", p.Discards)
	}
}

func TestDiscardRequiresDeclaringQuad(t *testing.T) {
	t.Run("手牌四张相同", func(t *testing.T) {
		e := controlledEngine(DefaultRuleConfig())
		p := e.Player(0)
		quad := c(SuitUpper, 4)
		p.Hand = []Card{quad, quad, quad, quad, c(SuitLower, 6)}

		if err := e.Discard(0, c(SuitLower, 6)); err != ErrMustDeclareQuad {
			t.Fatalf("未声明四张相同出牌错误 = %v, 期望 ErrMustDeclareQuad", err)
		}
		if len(p.Discards) != 0 || !e.turn.awaiting || e.CurrentSeat() != 0 {
			t.Fatalf("拒绝后状态被修改: discards=%v awaiting=%v current=%d",
				p.Discards, e.turn.awaiting, e.CurrentSeat())
		}
	})

	t.Run("手牌三张加翻牌一张", func(t *testing.T) {
		e := controlledEngine(DefaultRuleConfig())
		p := e.Player(0)
		quad := c(SuitLower, 7)
		p.Hand = []Card{quad, quad, quad, c(SuitUpper, 2)}
		p.ExposedDraws = []Card{quad}

		if err := e.Discard(0, c(SuitUpper, 2)); err != ErrMustDeclareQuad {
			t.Fatalf("手牌加翻牌凑四张出牌错误 = %v, 期望 ErrMustDeclareQuad", err)
		}
		if len(p.Discards) != 0 || !e.turn.awaiting {
			t.Fatalf("拒绝后状态被修改: discards=%v awaiting=%v", p.Discards, e.turn.awaiting)
		}
	})
}

func TestStartCircleCardDefaultsToUpperTwo(t *testing.T) {
	e := NewEngine([]string{"u0", "u1", "u2"}, DefaultRuleConfig(), 0, 1)
	if err := e.Start(); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	if want := c(SuitUpper, 2); e.CircleCard() != want {
		t.Fatalf("首圈圈牌 = %v, 期望 %v", e.CircleCard(), want)
	}
}

func TestSetCircleCardOverridesDefault(t *testing.T) {
	e := NewEngine([]string{"u0", "u1", "u2"}, DefaultRuleConfig(), 0, 1)
	want := c(SuitLower, 7)
	e.SetCircleCard(want)
	if err := e.Start(); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	if e.CircleCard() != want {
		t.Fatalf("圈牌 = %v, 期望 %v", e.CircleCard(), want)
	}
}

func TestCircleCardSequence(t *testing.T) {
	want := []Card{
		c(SuitUpper, 2), c(SuitUpper, 7), c(SuitUpper, 10),
		c(SuitLower, 2), c(SuitLower, 7), c(SuitLower, 10),
	}
	for i, card := range want {
		if got := CircleCardAt(i); got != card {
			t.Fatalf("第 %d 圈圈牌 = %v, 期望 %v", i, got, card)
		}
	}
	if got := CircleCardAt(len(want)); got != want[0] {
		t.Fatalf("圈牌未循环: %v", got)
	}
	if got := CircleCardAt(-1); got != want[len(want)-1] {
		t.Fatalf("负下标圈牌 = %v, 期望 %v", got, want[len(want)-1])
	}
}

func TestNormalDrawAutoPassesWhenUnused(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	e.Player(0).Hand = []Card{c(SuitLower, 1)}
	e.Player(1).Hand = []Card{c(SuitUpper, 9)}
	e.Player(2).Hand = []Card{c(SuitUpper, 8)}
	d := c(SuitUpper, 4)
	e.turn.wall = []Card{d}
	e.startTurn(1)
	p := e.Player(1)
	if len(p.Hand) != 1 || p.Hand[0] != c(SuitUpper, 9) {
		t.Fatalf("普通摸牌不应进入手牌: %v", p.Hand)
	}
	if len(p.ExposedDraws) != 0 {
		t.Fatalf("无人使用的翻牌应自动过: %v", p.ExposedDraws)
	}
	if len(p.Discards) != 1 || p.Discards[0] != d || p.DiscardTags[0] != DiscardTagFlip {
		t.Fatalf("翻牌应自动进牌河: %v %v", p.Discards, p.DiscardTags)
	}
	if e.Phase() != PhaseFinished {
		t.Fatalf("牌墙耗尽后应结束: %v", e.Phase())
	}
}

func TestDiscardMustUseExposedDraw(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	d := c(SuitUpper, 4)
	p := e.Player(1)
	p.Hand = []Card{c(SuitUpper, 9)}
	p.ExposedDraws = []Card{d}
	e.turn.phase = PhasePlaying
	e.turn.current = 1
	e.turn.awaiting = true
	e.turn.lastCardIsDraw = true
	e.claim.lastDiscard = []Card{d}
	e.claim.lastDiscardSeat = 1
	if err := e.Discard(1, c(SuitUpper, 9)); err != ErrMustDiscardDraw {
		t.Fatalf("有翻牌时打手牌错误 = %v", err)
	}
	if err := e.Discard(1, d); err != nil {
		t.Fatal(err)
	}
	if len(p.ExposedDraws) != 0 || len(p.Discards) != 1 || p.Discards[0] != d {
		t.Fatalf("打出翻牌后状态错误: exposed=%v discards=%v", p.ExposedDraws, p.Discards)
	}
	if len(p.DiscardTags) != 1 || p.DiscardTags[0] != DiscardTagNormal {
		t.Fatalf("手动打牌标记错误: %v", p.DiscardTags)
	}
}

func TestSelfPengWithExposedDraw(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	e.Player(0).Hand = []Card{c(SuitLower, 1)}
	e.Player(1).Hand = []Card{c(SuitLower, 2), c(SuitLower, 2), c(SuitUpper, 5)}
	e.Player(2).Hand = []Card{c(SuitUpper, 8)}
	d := c(SuitLower, 2)
	e.turn.wall = []Card{d}
	e.startTurn(1)
	p := e.Player(1)
	if len(p.ExposedDraws) != 0 || len(p.Melds) != 1 || p.Melds[0].Kind != MeldPeng {
		t.Fatalf("翻牌与手牌对子应自动自己碰: exposed=%v melds=%v", p.ExposedDraws, p.Melds)
	}
	if len(p.Melds[0].Cards) != 3 || p.Melds[0].Cards[0] != d || p.Melds[0].FromSeat != 1 {
		t.Fatalf("自己碰组合错误: %+v", p.Melds[0])
	}
	if len(p.Hand) != 1 || p.Hand[0] != c(SuitUpper, 5) {
		t.Fatalf("碰后手牌错误: %v", p.Hand)
	}
	if err := e.Discard(1, c(SuitUpper, 5)); err != nil {
		t.Fatalf("自己碰后应可打出手牌: %v", err)
	}
}

func TestSelfPengIgnoresPassedChi(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	e.Player(0).Hand = []Card{c(SuitLower, 1)}
	e.Player(1).Hand = []Card{c(SuitUpper, 1), c(SuitUpper, 1), c(SuitUpper, 9)}
	// 之前主动过张吃过牌（过张只禁吃被放弃的牌面），自己摸进的翻牌仍按有对必碰处理。
	e.Player(1).PassedChi = map[Card]bool{c(SuitUpper, 1): true}
	e.Player(2).Hand = []Card{c(SuitUpper, 8)}
	d := c(SuitUpper, 1)
	e.turn.wall = []Card{d}
	e.startTurn(1)
	p := e.Player(1)
	if len(p.ExposedDraws) != 0 {
		t.Fatalf("翻牌与手牌对子必须碰，过张不应阻止必碰: exposed=%v melds=%v", p.ExposedDraws, p.Melds)
	}
	if len(p.Melds) != 1 || p.Melds[0].Kind != MeldPeng {
		t.Fatalf("翻牌与手牌对子应自动自己碰: melds=%v", p.Melds)
	}
	if len(p.Hand) != 1 || p.Hand[0] != c(SuitUpper, 9) {
		t.Fatalf("碰后手牌错误: %v", p.Hand)
	}
	if err := e.Discard(1, c(SuitUpper, 9)); err != nil {
		t.Fatalf("碰后应可打出手牌: %v", err)
	}
}

func TestFlipperCannotPassWhenCanHuAndPeng(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	e.Player(0).Hand = []Card{c(SuitLower, 1)}
	for _, rank := range []Rank{1, 2, 3, 4, 5, 6} {
		e.Player(1).Hand = append(e.Player(1).Hand, repeat(c(SuitUpper, rank), 3)...)
	}
	d := c(SuitUpper, 7)
	e.Player(1).Hand = append(e.Player(1).Hand, repeat(d, 2)...)
	e.Player(2).Hand = []Card{c(SuitUpper, 9)}
	e.turn.wall = []Card{d}
	e.startTurn(1)

	opts := e.PendingClaim()[1]
	if !opts.CanHu || !opts.CanPeng || !opts.MustClaim {
		t.Fatalf("翻牌可胡且可碰时应保留选择并标记必碰: %+v", opts)
	}
	if err := e.Pass(1); err != ErrMustClaim {
		t.Fatalf("可胡且可碰的翻牌不能过牌跳过必碰，实际 err=%v", err)
	}
	if e.Player(1).Out {
		t.Fatal("过牌失败不应结束牌局")
	}
}

func TestFlipperCanChiOwnFlip(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	e.Player(0).Hand = []Card{c(SuitLower, 1)}
	e.Player(1).Hand = []Card{c(SuitUpper, 1), c(SuitUpper, 2), c(SuitUpper, 9)}
	e.Player(2).Hand = []Card{c(SuitLower, 8)}
	d := c(SuitUpper, 3)
	e.turn.wall = []Card{d}
	e.startTurn(1)
	if e.Phase() != PhaseClaiming {
		t.Fatalf("翻牌人可吃时应进入响应阶段，实际 %v", e.Phase())
	}
	opts := e.SnapshotFor(1).ClaimOptions
	if opts == nil || !opts.CanChi {
		t.Fatalf("翻牌人应可先吃: %+v", opts)
	}
	if next := e.SnapshotFor(2).ClaimOptions; next != nil && next.CanChi {
		t.Fatalf("翻牌响应阶段下家不应吃: %+v", next)
	}
	if err := e.ClaimChi(1, [2]Card{c(SuitUpper, 1), c(SuitUpper, 2)}); err != nil {
		t.Fatalf("翻牌人自己吃失败: %v", err)
	}
	p := e.Player(1)
	if len(p.Melds) != 1 || p.Melds[0].Kind != MeldChi || e.turn.current != 1 || !e.turn.awaiting {
		t.Fatalf("自己吃后状态错误: melds=%v current=%d awaiting=%v", p.Melds, e.turn.current, e.turn.awaiting)
	}
	if len(p.ExposedDraws) != 0 || len(p.Hand) != 1 || p.Hand[0] != c(SuitUpper, 9) {
		t.Fatalf("自己吃后手牌错误: exposed=%v hand=%v", p.ExposedDraws, p.Hand)
	}
	if err := e.Discard(1, c(SuitUpper, 9)); err != nil {
		t.Fatalf("自己吃后应可打牌: %v", err)
	}
}

func TestNextPlayerChiOnlyAfterFlipDiscarded(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	e.Player(0).Hand = []Card{c(SuitLower, 1)}
	e.Player(1).Hand = []Card{c(SuitUpper, 9), c(SuitLower, 5)}
	e.Player(2).Hand = []Card{c(SuitUpper, 1), c(SuitUpper, 2)}
	d := c(SuitUpper, 3)
	e.turn.wall = []Card{d}
	e.startTurn(1)
	// 翻牌无人可用，系统自动打入牌河后才允许下家吃。
	p := e.Player(1)
	if len(p.ExposedDraws) != 0 || len(p.Discards) != 1 || p.Discards[0] != d {
		t.Fatalf("翻牌应自动进牌河: exposed=%v discards=%v", p.ExposedDraws, p.Discards)
	}
	if len(p.DiscardTags) != 1 || p.DiscardTags[0] != DiscardTagFlip {
		t.Fatalf("翻牌标记错误: %v", p.DiscardTags)
	}
	if e.Phase() != PhaseClaiming {
		t.Fatalf("翻牌自动过后应进入响应阶段，实际 %v", e.Phase())
	}
	opts := e.SnapshotFor(2).ClaimOptions
	if opts == nil || !opts.CanChi {
		t.Fatalf("翻牌打入牌河后下家应可吃: %+v", opts)
	}
	if err := e.ClaimChi(2, [2]Card{c(SuitUpper, 1), c(SuitUpper, 2)}); err != nil {
		t.Fatalf("下家吃牌失败: %v", err)
	}
}

func TestFlipperPassDeclinesSelfChi(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	e.Player(0).Hand = []Card{c(SuitLower, 1)}
	e.Player(1).Hand = []Card{c(SuitUpper, 1), c(SuitUpper, 2), c(SuitUpper, 9)}
	e.Player(2).Hand = []Card{c(SuitLower, 8)}
	d := c(SuitUpper, 3)
	e.turn.wall = []Card{d}
	e.startTurn(1)
	if e.Phase() != PhaseClaiming {
		t.Fatalf("应进入响应阶段，实际 %v", e.Phase())
	}
	if err := e.Pass(1); err != nil {
		t.Fatal(err)
	}
	p := e.Player(1)
	if len(p.Melds) != 0 {
		t.Fatalf("过牌后不应吃: %v", p.Melds)
	}
	// 过牌后系统自动把翻牌打入牌河，不再需要手动出牌。
	if len(p.ExposedDraws) != 0 || len(p.Discards) != 1 || p.Discards[0] != d {
		t.Fatalf("翻牌应自动进牌河: exposed=%v discards=%v", p.ExposedDraws, p.Discards)
	}
	if len(p.DiscardTags) != 1 || p.DiscardTags[0] != DiscardTagFlip {
		t.Fatalf("翻牌标记错误: %v", p.DiscardTags)
	}
	if e.Phase() != PhaseFinished {
		t.Fatalf("牌墙耗尽后应结束，实际 %v", e.Phase())
	}
}

func TestDealerFirstDrawEntersHiddenHand(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	e.Player(0).Hand = []Card{c(SuitLower, 1)}
	e.Player(1).Hand = []Card{c(SuitUpper, 9)}
	e.Player(2).Hand = []Card{c(SuitUpper, 8)}
	d := c(SuitUpper, 4)
	e.turn.wall = []Card{d}
	e.startTurn(0)
	if len(e.Player(0).Hand) != 2 || len(e.Player(0).ExposedDraws) != 0 {
		t.Fatalf("庄家第一张摸牌应进入手牌: hand=%v exposed=%v", e.Player(0).Hand, e.Player(0).ExposedDraws)
	}
}

func TestReplacementDrawEntersHiddenHand(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	e.Player(1).Hand = []Card{c(SuitLower, 1)}
	e.Player(0).Hand = nil
	e.Player(2).Hand = nil
	d := c(SuitUpper, 4)
	e.turn.wall = []Card{d}
	e.drawInto(1, true)
	if len(e.Player(1).Hand) != 2 || len(e.Player(1).ExposedDraws) != 0 {
		t.Fatalf("招/垅补牌应进入手牌: hand=%v exposed=%v", e.Player(1).Hand, e.Player(1).ExposedDraws)
	}
}

func TestReplacementSelfClaimDoesNotDuplicate(t *testing.T) {
	d := c(SuitLower, 2)
	cases := []struct {
		name      string
		have      int
		wantMeld  MeldKind
		wantHand  int
		wantCards int
	}{
		{name: "只有一张时不碰", have: 1, wantHand: 2, wantCards: 2},
		{name: "两张时碰", have: 2, wantMeld: MeldPeng, wantHand: 0, wantCards: 3},
		{name: "三张时招", have: 3, wantMeld: MeldZhao, wantHand: 0, wantCards: 4},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := controlledEngine(DefaultRuleConfig())
			e.Player(1).Hand = repeat(d, tc.have)
			e.turn.wall = []Card{d}
			e.drawInto(1, true)

			p := e.Player(1)
			if len(p.Melds) == 0 {
				if tc.wantMeld != 0 {
					t.Fatalf("应形成 %v，实际无明牌", tc.wantMeld)
				}
			} else if p.Melds[0].Kind != tc.wantMeld {
				t.Fatalf("明牌类型 = %v, 期望 %v", p.Melds[0].Kind, tc.wantMeld)
			}
			physical := len(p.Hand) + len(p.ExposedDraws)
			for _, meld := range p.Melds {
				physical += len(meld.Cards)
			}
			if physical != tc.wantCards {
				t.Fatalf("物理牌数 = %d, 期望 %d (hand=%v melds=%+v)", physical, tc.wantCards, p.Hand, p.Melds)
			}
			if len(p.Hand) != tc.wantHand {
				t.Fatalf("手牌 = %v, 期望 %d 张", p.Hand, tc.wantHand)
			}
		})
	}
}

func TestDealerFirstDrawSelfPengDoesNotDuplicate(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	d := c(SuitLower, 2)
	e.Player(0).Hand = repeat(d, 2)
	e.turn.wall = []Card{d}
	e.startTurn(0)

	p := e.Player(0)
	if len(p.Melds) != 1 || p.Melds[0].Kind != MeldPeng {
		t.Fatalf("庄家首摸两张同牌应碰: %+v", p.Melds)
	}
	physical := len(p.Hand) + len(p.ExposedDraws)
	for _, meld := range p.Melds {
		physical += len(meld.Cards)
	}
	if physical != 3 {
		t.Fatalf("物理牌数 = %d, 期望 3 (hand=%v melds=%+v)", physical, p.Hand, p.Melds)
	}
}

func TestSeventhMeldWithoutDiscardNotOffered(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	d := c(SuitLower, 9)

	// 玩家 1 已有 6 个黑小碰，手牌只剩一对九，总和正好 20 张。
	for _, rank := range []Rank{1, 3, 4, 5, 6, 8} {
		e.Player(1).Melds = append(e.Player(1).Melds, Meld{
			Kind: MeldPeng, Cards: repeat(c(SuitLower, rank), 3), FromSeat: -1,
		})
	}
	e.Player(1).Hand = []Card{d, d}
	e.Player(0).Hand = []Card{d}
	e.Player(2).Hand = []Card{c(SuitUpper, 5)}
	e.turn.wall = []Card{c(SuitUpper, 7)}

	if err := e.Discard(0, d); err != nil {
		t.Fatalf("Discard 失败: %v", err)
	}
	p := e.Player(1)
	if len(p.Melds) != 6 || len(p.Hand) != 2 {
		t.Fatalf("玩家 1 不应执行第 7 组明牌: melds=%d hand=%v", len(p.Melds), p.Hand)
	}
	// 新胡数下该牌可作为第 7 列（6 个黑小碰 + 一坎九，共 12 胡），
	// 因此提供的是胡而不是第 7 碰；放弃后牌墙耗尽，本局结束。
	opts, ok := e.PendingClaim()[1]
	if !ok || !opts.CanHu {
		t.Fatalf("应提供胡: ok=%v opts=%+v", ok, opts)
	}
	if err := e.Pass(1); err != nil {
		t.Fatalf("Pass 失败: %v", err)
	}
	if e.Phase() != PhaseFinished {
		t.Fatalf("牌墙耗尽后应结束: phase=%v", e.Phase())
	}
}

func TestClaimZhaoNotGuardedBySeventhMeld(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	d := c(SuitLower, 9)
	p := e.Player(1)
	for _, rank := range []Rank{1, 3, 4, 5, 6, 8} {
		p.Melds = append(p.Melds, Meld{
			Kind: MeldPeng, Cards: repeat(c(SuitLower, rank), 3), FromSeat: -1,
		})
	}
	// 直接构造 6 组明牌 + 三张手牌 + 一张翻牌来覆盖判定函数。
	// 正常行牌在 6 组明牌时手牌只剩 2 张，凑不出招；这里验证的是招的判定本身：
	// 招必补摸一张，不会无牌可打，因此不能套用“第 7 列死局”过滤。
	p.Hand = repeat(d, 3)
	p.ExposedDraws = []Card{d}
	e.claim.lastDiscardSeat = 1
	e.turn.lastCardIsDraw = true
	e.turn.lastDrawInHand = false

	opts := e.claimOptionsFor(1, d)
	if !opts.CanZhao {
		t.Fatalf("6 组明牌时招必补摸，不应被判死: %+v", opts)
	}
}

func TestDrawClaimAutoPeng(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	e.Player(1).Hand = repeat(c(SuitLower, 2), 2)
	e.Player(2).Hand = []Card{c(SuitUpper, 9)}
	e.turn.wall = []Card{c(SuitLower, 2)}
	e.startTurn(0)
	if e.Phase() != PhasePlaying || e.CurrentSeat() != 1 || !e.turn.awaiting {
		t.Fatalf("翻牌无人可选时应直接自动碰并轮到碰牌者打牌: phase=%v current=%d awaiting=%v", e.Phase(), e.CurrentSeat(), e.turn.awaiting)
	}
	if len(e.Player(1).Melds) != 1 || e.Player(1).Melds[0].Kind != MeldPeng {
		t.Fatalf("应自动碰: %+v", e.Player(1))
	}
	if len(e.Player(0).Hand) != 0 {
		t.Fatal("被碰走的翻牌应从原玩家手牌移除")
	}
	if err := e.ClaimPeng(1); err == nil {
		t.Fatal("碰已自动执行，迟到请求应被拒绝")
	}
}

func TestZhaoPriorityOverPeng(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	e.Player(1).Hand = repeat(c(SuitLower, 2), 3)
	e.Player(2).Hand = repeat(c(SuitLower, 2), 2)
	e.turn.wall = []Card{c(SuitLower, 2)}
	e.startTurn(0)
	if len(e.Player(1).Melds) != 1 || e.Player(1).Melds[0].Kind != MeldZhao || e.Player(1).ZhaoCount != 1 {
		t.Fatalf("招应优先于碰并自动执行: %+v", e.Player(1))
	}
	if len(e.Player(2).Melds) != 0 {
		t.Fatal("低优先级碰不应生效")
	}
}

func TestChiAfterDiscardAndCompare(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	d := c(SuitLower, 3)
	e.Player(0).Hand = []Card{d}
	hand := []Card{c(SuitLower, 1), c(SuitLower, 2), d, c(SuitLower, 4), c(SuitLower, 5)}
	e.Player(1).Hand = append([]Card(nil), hand...)
	e.Player(2).Hand = []Card{c(SuitUpper, 9)}
	if err := e.Discard(0, d); err != nil {
		t.Fatal(err)
	}
	pair := [2]Card{c(SuitLower, 1), c(SuitLower, 2)}
	idx := matchChiOptionIndex(e.claim.pending[1].ChiOptions, []Card{pair[0], pair[1]})
	if idx < 0 {
		t.Fatalf("应能吃到一二三: %+v", e.claim.pending[1].ChiOptions)
	}
	candidates := e.claim.pending[1].ChiCompareOptions[idx]
	if len(candidates) != 1 {
		t.Fatalf("应有一组比牌整列: %+v", candidates)
	}
	compare := []Card{c(SuitLower, 3), c(SuitLower, 4), c(SuitLower, 5)}
	if err := e.ClaimChiWithCompare(1, pair, compare); err != nil {
		t.Fatal(err)
	}
	melds := e.Player(1).Melds
	if len(melds) != 2 {
		t.Fatalf("吃与比牌应各为一列: %+v", melds)
	}
	if len(melds[1].Cards) != 3 {
		t.Fatalf("比牌应整列 3 张移入明牌: %+v", melds[1])
	}
	if len(e.Player(1).Hand) != 0 {
		t.Fatal("吃 2 张与比牌 3 张都应从手牌移出")
	}
}

func TestChiCompareRequiresChoiceWhenMultiple(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	d := c(SuitLower, 3)
	e.Player(0).Hand = []Card{d}
	hand := []Card{
		c(SuitLower, 1), c(SuitLower, 2), c(SuitLower, 2), c(SuitLower, 3),
		c(SuitLower, 4), c(SuitLower, 5),
	}
	e.Player(1).Hand = append([]Card(nil), hand...)
	e.Player(2).Hand = []Card{c(SuitUpper, 9)}
	if err := e.Discard(0, d); err != nil {
		t.Fatal(err)
	}
	pair := [2]Card{c(SuitLower, 1), c(SuitLower, 2)}
	idx := matchChiOptionIndex(e.claim.pending[1].ChiOptions, []Card{pair[0], pair[1]})
	if idx < 0 {
		t.Fatalf("应能吃到一二三: %+v", e.claim.pending[1].ChiOptions)
	}
	if got := len(e.claim.pending[1].ChiCompareOptions[idx]); got != 2 {
		t.Fatalf("应有两组比牌整列，实际 %d: %+v", got, e.claim.pending[1].ChiCompareOptions[idx])
	}
	if err := e.ClaimChi(1, pair); err != ErrMustCompare {
		t.Fatalf("多种比牌未选择时错误 = %v", err)
	}
	compare := []Card{c(SuitLower, 2), c(SuitLower, 3), c(SuitLower, 4)}
	if err := e.ClaimChiWithCompare(1, pair, compare); err != nil {
		t.Fatal(err)
	}
	if len(e.Player(1).Melds) != 2 || len(e.Player(1).Melds[1].Cards) != 3 {
		t.Fatalf("比牌应整列移入明牌: %+v", e.Player(1).Melds)
	}
}

func TestChiCompareFailureMarksPassed(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	d := c(SuitLower, 3)
	e.Player(0).Hand = []Card{d}
	e.Player(1).Hand = []Card{
		c(SuitLower, 1), c(SuitLower, 2), c(SuitLower, 2), c(SuitLower, 3),
		c(SuitLower, 4), c(SuitLower, 5),
	}
	e.Player(2).Hand = []Card{c(SuitUpper, 9)}
	if err := e.Discard(0, d); err != nil {
		t.Fatal(err)
	}
	pair := [2]Card{c(SuitLower, 1), c(SuitLower, 2)}
	bad := []Card{c(SuitUpper, 1), c(SuitUpper, 2), c(SuitUpper, 3)}
	if err := e.ClaimChiWithCompare(1, pair, bad); err != ErrCannotClaim {
		t.Fatalf("无法完成的比牌应被拒绝: %v", err)
	}
	if !e.Player(1).passedChi(d) {
		t.Fatal("比牌失败后该牌面应视为过张")
	}
}

func TestSameRankChiExemptFromCompare(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	d := c(SuitLower, 3)
	e.Player(0).Hand = []Card{d}
	e.Player(1).Hand = []Card{c(SuitUpper, 3), c(SuitUpper, 3), d, c(SuitLower, 4), c(SuitLower, 5)}
	e.Player(2).Hand = []Card{c(SuitUpper, 9)}
	if err := e.Discard(0, d); err != nil {
		t.Fatal(err)
	}
	pair := [2]Card{c(SuitUpper, 3), c(SuitUpper, 3)}
	idx := matchChiOptionIndex(e.claim.pending[1].ChiOptions, []Card{pair[0], pair[1]})
	if idx < 0 {
		t.Fatalf("应能同点吃: %+v", e.claim.pending[1].ChiOptions)
	}
	if got := len(e.claim.pending[1].ChiCompareOptions[idx]); got != 0 {
		t.Fatalf("同点吃应免比，实际候选 %d", got)
	}
	if err := e.ClaimChi(1, pair); err != nil {
		t.Fatal(err)
	}
	if len(e.Player(1).Melds) != 1 {
		t.Fatalf("免比时只应有一个吃列: %+v", e.Player(1).Melds)
	}
}

func TestChiBlockedWhenSameFaceCannotCompare(t *testing.T) {
	cases := []struct {
		name  string
		hand  []Card
		allow bool
	}{
		{
			name:  "同面牌无法成列时不能吃",
			hand:  []Card{c(SuitLower, 1), c(SuitLower, 2), c(SuitLower, 3), c(SuitUpper, 9)},
			allow: false,
		},
		{
			name:  "同面牌能成列时仍可吃并必须比牌",
			hand:  []Card{c(SuitLower, 1), c(SuitLower, 2), c(SuitLower, 3), c(SuitLower, 4), c(SuitLower, 5)},
			allow: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := controlledEngine(DefaultRuleConfig())
			d := c(SuitLower, 3)
			e.Player(0).Hand = []Card{d}
			e.Player(1).Hand = append([]Card(nil), tc.hand...)
			e.Player(2).Hand = []Card{c(SuitUpper, 8)}
			e.turn.wall = []Card{c(SuitUpper, 4)}
			if err := e.Discard(0, d); err != nil {
				t.Fatal(err)
			}
			pair := []Card{c(SuitLower, 1), c(SuitLower, 2)}
			opts, ok := e.claim.pending[1]
			idx := -1
			if ok {
				idx = matchChiOptionIndex(opts.ChiOptions, pair)
			}
			if got := idx >= 0; got != tc.allow {
				t.Fatalf("吃法是否可用 = %v，期望 %v: %+v", got, tc.allow, opts)
			}
			if !tc.allow {
				return
			}
			if len(opts.ChiCompareOptions[idx]) == 0 {
				t.Fatal("可吃时必须提供比牌整列")
			}
		})
	}
}

func TestPassChiOnlyLocksSameCard(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	d := c(SuitLower, 3)
	e.Player(0).Hand = []Card{d}
	e.Player(1).Hand = []Card{c(SuitLower, 1), c(SuitLower, 2)}
	e.Player(2).Hand = []Card{c(SuitUpper, 9)}
	e.turn.wall = []Card{c(SuitUpper, 4)}
	if err := e.Discard(0, d); err != nil {
		t.Fatal(err)
	}
	if err := e.Pass(1); err != nil {
		t.Fatal(err)
	}
	p := e.Player(1)
	if !p.passedChi(d) {
		t.Fatal("过张后应记录被放弃的牌面")
	}

	// 同一牌面再次舍出：不可再吃，但仍可碰、可胡。
	e.claim.lastDiscardSeat = 0
	e.claim.lastDiscard = []Card{d}
	e.turn.lastCardIsDraw = false
	p.Hand = []Card{d, d, c(SuitLower, 9)}
	opts := e.claimOptionsFor(1, d)
	if opts.CanChi {
		t.Fatal("过张后不应再吃同一牌面")
	}
	if !opts.CanPeng {
		t.Fatal("过张不应禁止碰")
	}

	var win []Card
	for _, rank := range []Rank{1, 2, 4, 5, 6, 8} {
		win = append(win, repeat(c(SuitLower, rank), 3)...)
	}
	p.Hand = append(win, d, d)
	opts = e.claimOptionsFor(1, d)
	if !opts.CanHu {
		t.Fatal("过张不应禁止胡被放弃的牌面")
	}

	// 其他牌面仍可正常吃。
	d2 := c(SuitLower, 2)
	p.Hand = []Card{c(SuitLower, 1), c(SuitLower, 3), c(SuitLower, 9)}
	opts = e.claimOptionsFor(1, d2)
	if !opts.CanChi {
		t.Fatal("过张只禁吃被放弃的牌面，其他牌面仍应可吃")
	}
}

func TestDeclaringQuadAllowedBeforeEntering(t *testing.T) {
	// 开局声明阶段：闲家即使尚未进牌，也能在庄家首牌前示众起手垅，且不补牌。
	e := NewEngine([]string{"u0", "u1", "u2"}, DefaultRuleConfig(), 0, 1)
	e.turn.phase = PhaseDeclaring
	e.turn.current = 0
	e.turn.opening = true
	e.declare.expiry = time.Now().Add(time.Hour)
	e.turn.wall = []Card{c(SuitUpper, 4)}
	e.Player(1).HasEntered = false
	e.Player(1).Hand = repeat(c(SuitLower, 1), 4)
	e.Player(1).dealtQuads = map[Card]bool{c(SuitLower, 1): true}
	if err := e.DeclareQuad(1, c(SuitLower, 1)); err != nil {
		t.Fatalf("声明阶段示众垅失败: %v", err)
	}
	if len(e.Player(1).Melds) != 1 || e.Player(1).Melds[0].Kind != MeldLong {
		t.Fatalf("应示众为垅: %+v", e.Player(1).Melds)
	}
	if len(e.turn.wall) != 1 {
		t.Fatalf("声明阶段示众垅不应补牌，底牌 = %d", len(e.turn.wall))
	}
	if e.Phase() != PhaseDeclaring {
		t.Fatalf("其他玩家尚未表态时不应结束声明阶段: %v", e.Phase())
	}
}

func TestQuadKindOnlyDealtCountsAsLong(t *testing.T) {
	// 发牌时四张齐全：垅。
	e := controlledEngine(DefaultRuleConfig())
	e.Player(0).Hand = repeat(c(SuitLower, 1), 4)
	e.Player(0).dealtQuads = map[Card]bool{c(SuitLower, 1): true}
	e.turn.wall = []Card{c(SuitUpper, 4)}
	if err := e.DeclareQuad(0, c(SuitLower, 1)); err != nil {
		t.Fatal(err)
	}
	if e.Player(0).Melds[0].Kind != MeldLong || e.Player(0).ZhaoCount != 0 {
		t.Fatalf("发牌齐全的四张应为垅: %+v", e.Player(0).Melds[0])
	}

	// 行牌中凑齐第四张：招。
	e2 := controlledEngine(DefaultRuleConfig())
	e2.Player(0).Hand = repeat(c(SuitLower, 2), 4)
	e2.Player(0).dealtQuads = map[Card]bool{}
	e2.turn.wall = []Card{c(SuitUpper, 5)}
	if err := e2.DeclareQuad(0, c(SuitLower, 2)); err != nil {
		t.Fatal(err)
	}
	if e2.Player(0).Melds[0].Kind != MeldZhao || e2.Player(0).ZhaoCount != 1 {
		t.Fatalf("行牌中凑齐的四张应为招: %+v", e2.Player(0).Melds[0])
	}
}

func TestPengAllowsDealtQuadDeclaration(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	// 闲家未进牌，起手四张小一；碰出小二后应能立即示众垅，不能形成死锁。
	e.Player(1).HasEntered = false
	e.Player(1).Hand = append(repeat(c(SuitLower, 1), 4), repeat(c(SuitLower, 2), 2)...)
	e.Player(1).dealtQuads = map[Card]bool{c(SuitLower, 1): true}
	e.Player(0).Hand = []Card{c(SuitLower, 2)}
	e.Player(2).Hand = []Card{c(SuitUpper, 9)}
	e.turn.wall = []Card{c(SuitUpper, 4)}
	if err := e.Discard(0, c(SuitLower, 2)); err != nil {
		t.Fatal(err)
	}
	if len(e.Player(1).Melds) != 1 || e.Player(1).Melds[0].Kind != MeldPeng {
		t.Fatalf("应自动碰: %+v", e.Player(1))
	}
	if err := e.DeclareQuad(1, c(SuitLower, 1)); err != nil {
		t.Fatal(err)
	}
	if len(e.Player(1).Melds) != 2 || e.Player(1).Melds[1].Kind != MeldLong {
		t.Fatalf("碰后应能示众起手垅: %+v", e.Player(1).Melds)
	}
}

func TestEightBlockSkipsDiscard(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	e.Player(0).Hand = repeat(c(SuitLower, 1), 4)
	e.Player(0).dealtQuads = nil // 行牌中凑齐的四张按招处理
	e.Player(0).QuadActionCount = 1
	e.turn.wall = []Card{c(SuitUpper, 4), c(SuitUpper, 5)}
	if err := e.DeclareQuad(0, c(SuitLower, 1)); err != nil {
		t.Fatal(err)
	}
	if e.Player(0).QuadActionCount != 2 || e.CurrentSeat() != 1 {
		t.Fatalf("第二次招垅应八块免出并交给下家: current=%d", e.CurrentSeat())
	}
	if e.WallRemain() != 0 {
		t.Fatalf("补牌与下家摸牌后底牌应为 0, 实际 %d", e.WallRemain())
	}
}

// plainHand20 返回 20 张不含四张相同的普通手牌，用于声明阶段测试。
func plainHand20() []Card {
	var hand []Card
	for _, rank := range []Rank{1, 3, 5, 7, 9} {
		hand = append(hand, repeat(c(SuitLower, rank), 3)...)
	}
	hand = append(hand, repeat(c(SuitUpper, 1), 3)...)
	return append(hand, c(SuitUpper, 3), c(SuitUpper, 3))
}

// declaringEngine 构造一个停在开局声明阶段的引擎，底牌足够庄家补摸。
func declaringEngine() *Engine {
	e := NewEngine([]string{"u0", "u1", "u2"}, DefaultRuleConfig(), 0, 1)
	e.turn.phase = PhaseDeclaring
	e.turn.current = 0
	e.turn.opening = true
	e.declare.expiry = time.Now().Add(time.Hour)
	e.turn.wall = []Card{c(SuitUpper, 4), c(SuitUpper, 5)}
	for _, p := range e.players {
		p.Hand = plainHand20()
		p.dealtQuads = map[Card]bool{}
	}
	return e
}

func TestStartAutoRevealsDealtLongs(t *testing.T) {
	// 起手垅在 Start 时自动示众，不需要玩家再手动亮牌。
	found := false
	for seed := int64(1); seed <= 5000; seed++ {
		e := NewEngine([]string{"u0", "u1", "u2"}, DefaultRuleConfig(), 0, seed)
		if err := e.Start(); err != nil {
			t.Fatalf("seed %d 开局失败: %v", seed, err)
		}
		revealed := 0
		for _, p := range e.players {
			for _, meld := range p.Melds {
				if meld.Kind == MeldLong {
					revealed++
				}
			}
			if len(p.dealtQuads) != 0 {
				t.Fatalf("seed %d 座位 %d 起手垅未自动示众", seed, p.Seat)
			}
		}
		if revealed == 0 {
			continue
		}
		found = true
		closeDeclaring(t, e)
		if e.Phase() != PhasePlaying || e.CurrentSeat() != e.dealer {
			t.Fatalf("seed %d 声明结束后应轮到庄家: phase=%v current=%d", seed, e.Phase(), e.CurrentSeat())
		}
	}
	if !found {
		t.Fatal("5000 个种子内未找到带起手垅的开局")
	}
}

func TestFinishDeclaringTwoLongsDrawBonus(t *testing.T) {
	e := declaringEngine()
	e.Player(1).Hand = append(repeat(c(SuitLower, 2), 4), repeat(c(SuitLower, 4), 4)...)
	e.Player(1).Hand = append(e.Player(1).Hand, repeat(c(SuitLower, 6), 3)...)
	e.Player(1).Hand = append(e.Player(1).Hand, repeat(c(SuitLower, 8), 3)...)
	e.Player(1).Hand = append(e.Player(1).Hand, repeat(c(SuitUpper, 2), 3)...)
	e.Player(1).Hand = append(e.Player(1).Hand, repeat(c(SuitUpper, 4), 3)...)
	e.Player(1).dealtQuads = map[Card]bool{c(SuitLower, 2): true, c(SuitLower, 4): true}
	bonus, dealerExtra := c(SuitUpper, 6), c(SuitUpper, 8)
	e.turn.wall = []Card{bonus, dealerExtra}

	// 模拟 Start 的自动示众与双垅补牌队列，再走完整声明流程。
	for _, p := range e.players {
		e.revealRemainingLongs(p)
	}
	e.declare.bonusDue = e.collectLongBonusSeats()
	e.beginSpecialStage(nil)
	e.advanceDeclare()
	closeDeclaring(t, e)

	p1 := e.Player(1)
	if len(p1.Melds) != 2 || p1.Melds[0].Kind != MeldLong || p1.Melds[1].Kind != MeldLong {
		t.Fatalf("应示众两个垅: %+v", p1.Melds)
	}
	if len(p1.Hand) != 13 || countOf(p1.Hand, bonus) != 1 {
		t.Fatalf("双垅应补摸 1 张进手牌: hand=%d bonus=%d", len(p1.Hand), countOf(p1.Hand, bonus))
	}
	if len(e.Player(0).Hand) != 21 || countOf(e.Player(0).Hand, dealerExtra) != 1 {
		t.Fatalf("庄家未爆牌应补摸第 21 张: hand=%d", len(e.Player(0).Hand))
	}
	if e.WallRemain() != 0 {
		t.Fatalf("双垅补牌与庄家补牌后底牌应为 0, 实际 %d", e.WallRemain())
	}
	found := false
	for _, log := range e.ActionLogs() {
		if log.Detail == "双垅补牌" {
			found = true
		}
	}
	if !found {
		t.Fatal("缺少双拢补牌行牌记录")
	}
}

func TestExpireDeclareRevealsRemainingLongs(t *testing.T) {
	e := declaringEngine()
	e.Player(2).Hand = append(repeat(c(SuitUpper, 9), 4), plainHand20()...)
	e.Player(2).Hand = e.Player(2).Hand[:20]
	e.Player(2).dealtQuads = map[Card]bool{c(SuitUpper, 9): true}
	for _, p := range e.players {
		e.revealRemainingLongs(p)
	}
	// 摆牌子阶段超时：等待座位统一按过，并推进到庄家行牌。
	e.declare.stage = DeclareStageSpecial
	e.declare.specialPending = map[int]bool{1: true}
	e.declare.expiry = time.Now().Add(-time.Second)

	if !e.ExpireDeclare(time.Now()) {
		t.Fatal("超时应触发声明阶段推进")
	}
	closeDeclaring(t, e)
	if e.Phase() != PhasePlaying {
		t.Fatalf("声明超时后应进入行牌阶段: %v", e.Phase())
	}
	p2 := e.Player(2)
	if len(p2.Melds) != 1 || p2.Melds[0].Kind != MeldLong || len(p2.dealtQuads) != 0 {
		t.Fatalf("未示众的垅应已自动亮出: melds=%+v dealt=%v", p2.Melds, p2.dealtQuads)
	}
	for _, p := range e.players {
		if !p.DeclareResponded {
			t.Fatalf("超时后座位 %d 应视为已表态", p.Seat)
		}
	}
}

func TestOpeningBlackWin(t *testing.T) {
	cfg := DefaultRuleConfig()
	cfg.SpecialPlays = []SpecialPlay{SpecialBlackOpening}
	e := controlledEngine(cfg)
	e.turn.phase = PhaseDeclaring
	e.turn.opening = true
	e.declare.stage = DeclareStageSpecial
	e.declare.specialPending = map[int]bool{1: true}
	e.Player(1).Hand = []Card{c(SuitLower, 1), c(SuitUpper, 3), c(SuitLower, 4)}
	if err := e.SelfDrawWin(1); err != nil {
		t.Fatal(err)
	}
	if e.Result().Score.Special != SpecialWinBlackOpening || e.Result().Score.BaoType != "" {
		t.Fatalf("黑摆结算错误: %+v", e.Result())
	}
	// 黑摆是固定分：不计胡息与番数，只保留黑摆名堂，也不叠加黑胡/天爆。
	if e.Result().HuShu != 0 || e.Result().Score.Fan != 0 {
		t.Fatalf("黑摆不应计胡息与番数: hu=%d fan=%d", e.Result().HuShu, e.Result().Score.Fan)
	}
	if len(e.Result().Score.Patterns) != 1 || e.Result().Score.Patterns[0] != "black_opening" {
		t.Fatalf("黑摆名堂错误: %v", e.Result().Score.Patterns)
	}
	want := BlackOpeningPoints(cfg.Cap)
	if e.Result().Score.Points != want {
		t.Fatalf("黑摆固定分 = %d, 期望 %d", e.Result().Score.Points, want)
	}
	// 固定分即单家赔付，且不叠加庄家加底：三人局赢家实得 2 份。
	if got := e.Result().Score.Deltas; got[0] != -want || got[2] != -want || got[1] != 2*want {
		t.Fatalf("黑摆得失分错误: %v", got)
	}
}

func TestOpeningThreeLongOrFourKan(t *testing.T) {
	for _, tc := range []struct {
		name string
		hand []Card
	}{
		{"三垅", append(append(repeat(c(SuitLower, 1), 4), repeat(c(SuitUpper, 3), 4)...), repeat(c(SuitLower, 4), 4)...)},
		{"四坎", append(append(append(repeat(c(SuitLower, 1), 3), repeat(c(SuitUpper, 3), 3)...), repeat(c(SuitLower, 4), 3)...), repeat(c(SuitUpper, 5), 3)...)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := DefaultRuleConfig()
			cfg.SpecialPlays = []SpecialPlay{SpecialThreeLongFourKan}
			e := controlledEngine(cfg)
			e.turn.phase = PhaseDeclaring
			e.turn.opening = true
			e.declare.stage = DeclareStageSpecial
			e.declare.specialPending = map[int]bool{0: true}
			e.Player(0).Hand = tc.hand
			if err := e.SelfDrawWin(0); err != nil {
				t.Fatal(err)
			}
			if e.Result().Score.Special != SpecialWinThreeLongKan || e.Result().Score.BaoType != "天爆" {
				t.Fatalf("特殊胡 = %s 爆牌 = %s, 期望天爆", e.Result().Score.Special, e.Result().Score.BaoType)
			}
		})
	}
}

func TestReplacementDrawSelfWinIsDiBao(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	p := e.Player(0)
	// 六个坎 + 两张边张，补牌摸进中间张成列，凑成 7 列。
	for _, rank := range []Rank{1, 3, 5, 7, 9} {
		p.Hand = append(p.Hand, repeat(c(SuitLower, rank), 3)...)
	}
	p.Hand = append(p.Hand, repeat(c(SuitUpper, 1), 3)...)
	p.Hand = append(p.Hand, c(SuitUpper, 2), c(SuitUpper, 4))
	e.turn.wall = []Card{c(SuitUpper, 3)}

	e.drawInto(0, true)
	if !p.baoNext {
		t.Fatal("招/垅补牌后应标记地爆候选")
	}
	if err := e.SelfDrawWin(0); err != nil {
		t.Fatalf("补牌自摸失败: %v", err)
	}

	res := e.Result()
	if res == nil || res.WinType != WinSelfDraw || res.WinnerSeat != 0 {
		t.Fatalf("补牌自摸结算错误: %+v", res)
	}
	if res.Score.BaoType != "地爆" || !containsString(res.Score.Patterns, "地爆") {
		t.Fatalf("爆牌类型 = %q patterns=%v, 期望地爆", res.Score.BaoType, res.Score.Patterns)
	}
}

func TestThirdZhaoWinsWithoutTenHu(t *testing.T) {
	cfg := DefaultRuleConfig()
	cfg.SpecialPlays = []SpecialPlay{SpecialThreeZhaoWin}
	e := controlledEngine(cfg)
	e.Player(1).Hand = repeat(c(SuitLower, 2), 3)
	e.Player(1).ZhaoCount = 2
	e.Player(2).Hand = []Card{c(SuitUpper, 9)}
	e.turn.wall = []Card{c(SuitLower, 2)}
	e.startTurn(0)
	if e.Phase() != PhaseFinished || e.Result().Score.Special != SpecialWinThreeZhao || e.Result().HuShu != 0 {
		t.Fatalf("三招胡应自动执行且不受 10 胡限制: %+v", e.Result())
	}
	if e.Result().Score.BaoType != "顶爆" {
		t.Fatalf("三招胡爆牌类型 = %q, 期望顶爆", e.Result().Score.BaoType)
	}
}

func TestBloodBattleTwoWinners(t *testing.T) {
	cfg := DefaultRuleConfig()
	cfg.SpecialPlays = []SpecialPlay{SpecialBloodBattle}
	e := controlledEngine(cfg)
	for _, rank := range []Rank{1, 2, 3, 4, 5, 6, 7} {
		e.Player(0).Hand = append(e.Player(0).Hand, repeat(c(SuitLower, rank), 3)...)
	}
	for _, rank := range []Rank{1, 2, 3, 4, 5, 6} {
		e.Player(1).Hand = append(e.Player(1).Hand, repeat(c(SuitUpper, rank), 3)...)
	}
	e.Player(1).Hand = append(e.Player(1).Hand, repeat(c(SuitUpper, 7), 2)...)
	e.Player(2).Hand = []Card{c(SuitUpper, 9)}
	e.turn.wall = []Card{c(SuitUpper, 7)}
	// 玩家 0 需处于“刚摸牌”状态才能自摸；本用例用于验证血战可连续两家胡牌。
	e.turn.justDrew = true
	if err := e.SelfDrawWin(0); err != nil {
		t.Fatal(err)
	}
	if e.Phase() == PhaseFinished || !e.Player(0).Out || e.CurrentSeat() != 1 {
		t.Fatalf("第一胡后血战应继续: phase=%v current=%d", e.Phase(), e.CurrentSeat())
	}
	if err := e.SelfDrawWin(1); err != nil {
		t.Fatal(err)
	}
	if e.Phase() != PhaseFinished || !e.Player(1).Out || e.ResultSeq() != 2 {
		t.Fatalf("第二胡后应结束: phase=%v seq=%d", e.Phase(), e.ResultSeq())
	}
	if e.Result().NextDealerSeat != 0 {
		t.Fatalf("血战应由第一胡坐庄, 实际 %d", e.Result().NextDealerSeat)
	}
}

func TestDrawCheckReadyAndDealer(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	for _, rank := range []Rank{1, 2, 3, 4, 5, 6} {
		e.Player(0).Hand = append(e.Player(0).Hand, repeat(c(SuitLower, rank), 3)...)
	}
	e.Player(0).Hand = append(e.Player(0).Hand, repeat(c(SuitLower, 7), 2)...)
	e.Player(1).Hand = []Card{c(SuitUpper, 4), c(SuitUpper, 8), c(SuitLower, 9)}
	e.Player(2).Hand = []Card{c(SuitUpper, 5), c(SuitUpper, 8), c(SuitLower, 9)}
	e.finishDraw()
	res := e.Result()
	if res.Reason != "draw" || len(res.TingSeats) != 1 || res.TingSeats[0] != 0 {
		t.Fatalf("查叫结果错误: %+v", res)
	}
	if res.Score.Deltas[0] <= 0 || res.Score.Deltas[1] >= 0 || res.Score.Deltas[2] >= 0 {
		t.Fatalf("未下叫者应赔给下叫者: %v", res.Score.Deltas)
	}
	if res.NextDealerSeat != 0 {
		t.Fatalf("庄家已下叫应连庄, 实际 %d", res.NextDealerSeat)
	}
}

func TestDealerOpeningDrawIsNotWaterDrift(t *testing.T) {
	cfg := DefaultRuleConfig()
	cfg.SpecialPlays = []SpecialPlay{SpecialWaterDrift}
	e := controlledEngine(cfg)
	p := e.Player(0)
	for _, rank := range []Rank{1, 2, 3, 4, 5, 6} {
		p.Hand = append(p.Hand, repeat(c(SuitLower, rank), 3)...)
	}
	p.Hand = append(p.Hand, repeat(c(SuitLower, 7), 2)...)
	e.turn.wall = []Card{c(SuitLower, 7), c(SuitUpper, 9)}

	e.dealDealerDraw()
	if err := e.SelfDrawWin(0); err != nil {
		t.Fatalf("庄家第 21 张自摸失败: %v", err)
	}
	if containsString(e.Result().Score.Patterns, "water_drift") {
		t.Fatalf("庄家第 21 张不应计水上漂: %v", e.Result().Score.Patterns)
	}
}

func TestWaterDriftFirstPlayDraw(t *testing.T) {
	cfg := DefaultRuleConfig()
	cfg.SpecialPlays = []SpecialPlay{SpecialWaterDrift}
	e := controlledEngine(cfg)
	p := e.Player(1)
	for _, rank := range []Rank{1, 2, 3, 4, 5, 6} {
		p.Hand = append(p.Hand, repeat(c(SuitLower, rank), 3)...)
	}
	p.Hand = append(p.Hand, repeat(c(SuitLower, 7), 2)...)
	e.turn.wall = []Card{c(SuitLower, 7), c(SuitUpper, 9)}

	e.drawInto(1, false)
	if err := e.SelfDrawWin(1); err != nil {
		t.Fatalf("行牌第一张摸牌自摸失败: %v", err)
	}
	if !containsString(e.Result().Score.Patterns, "water_drift") {
		t.Fatalf("缺少水上漂: %v", e.Result().Score.Patterns)
	}
}

func TestWaterDriftClaimedByOther(t *testing.T) {
	cfg := DefaultRuleConfig()
	cfg.SpecialPlays = []SpecialPlay{SpecialWaterDrift}
	e := controlledEngine(cfg)
	d := c(SuitUpper, 7)
	e.Player(1).Hand = []Card{c(SuitUpper, 1)}
	p := e.Player(2)
	for _, rank := range []Rank{1, 2, 3, 4, 5, 6} {
		p.Hand = append(p.Hand, repeat(c(SuitUpper, rank), 3)...)
	}
	p.Hand = append(p.Hand, repeat(d, 2)...)
	e.turn.wall = []Card{d, c(SuitLower, 9)}

	e.drawInto(1, false)
	if err := e.ClaimHu(2); err != nil {
		t.Fatalf("抢胡第一张翻牌失败: %v", err)
	}
	if !containsString(e.Result().Score.Patterns, "water_drift") {
		t.Fatalf("抢胡第一张翻牌应计水上漂: %v", e.Result().Score.Patterns)
	}
}

func TestSeaBottomLastWallDraw(t *testing.T) {
	cfg := DefaultRuleConfig()
	cfg.SpecialPlays = []SpecialPlay{SpecialSeaBottom}
	e := controlledEngine(cfg)
	p := e.Player(1)
	for _, rank := range []Rank{1, 2, 3, 4, 5, 6} {
		p.Hand = append(p.Hand, repeat(c(SuitLower, rank), 3)...)
	}
	p.Hand = append(p.Hand, repeat(c(SuitLower, 7), 2)...)
	e.turn.wall = []Card{c(SuitLower, 7)}

	e.drawInto(1, false)
	if err := e.SelfDrawWin(1); err != nil {
		t.Fatalf("摸最后一张自摸失败: %v", err)
	}
	if !containsString(e.Result().Score.Patterns, "sea_bottom") {
		t.Fatalf("缺少海底捞: %v", e.Result().Score.Patterns)
	}
}

func TestSeaBottomClaimedLastDraw(t *testing.T) {
	cfg := DefaultRuleConfig()
	cfg.SpecialPlays = []SpecialPlay{SpecialSeaBottom}
	e := controlledEngine(cfg)
	d := c(SuitUpper, 7)
	e.Player(1).Hand = []Card{c(SuitUpper, 1)}
	p := e.Player(2)
	for _, rank := range []Rank{1, 2, 3, 4, 5, 6} {
		p.Hand = append(p.Hand, repeat(c(SuitUpper, rank), 3)...)
	}
	p.Hand = append(p.Hand, repeat(d, 2)...)
	e.turn.wall = []Card{d}

	e.drawInto(1, false)
	if err := e.ClaimHu(2); err != nil {
		t.Fatalf("抢胡最后一张翻牌失败: %v", err)
	}
	if !containsString(e.Result().Score.Patterns, "sea_bottom") {
		t.Fatalf("抢胡最后一张翻牌应计海底捞: %v", e.Result().Score.Patterns)
	}
}

func TestSeaBottomStacksWithRedBottom(t *testing.T) {
	cfg := DefaultRuleConfig()
	cfg.SpecialPlays = []SpecialPlay{SpecialSeaBottom, SpecialRedBottom}
	e := controlledEngine(cfg)
	p := e.Player(1)
	for _, rank := range []Rank{1, 2, 3, 4, 5, 6} {
		p.Hand = append(p.Hand, repeat(c(SuitLower, rank), 3)...)
	}
	p.Hand = append(p.Hand, repeat(c(SuitLower, 7), 2)...)
	last := c(SuitLower, 7) // 7 为红牌，最后一张同时满足红底
	e.turn.wall = []Card{last}
	e.settle.bottomCard = last

	e.drawInto(1, false)
	if err := e.SelfDrawWin(1); err != nil {
		t.Fatalf("摸最后一张自摸失败: %v", err)
	}
	patterns := e.Result().Score.Patterns
	if !containsString(patterns, "sea_bottom") || !containsString(patterns, "red_bottom") {
		t.Fatalf("海底捞与红底应叠加: %v", patterns)
	}
}

func TestSeaBottomPaoEmptyWall(t *testing.T) {
	cfg := DefaultRuleConfig()
	cfg.SpecialPlays = []SpecialPlay{SpecialSeaBottomPao}
	e := controlledEngine(cfg)
	d := c(SuitUpper, 7)
	e.Player(0).Hand = []Card{d}
	p := e.Player(1)
	for _, rank := range []Rank{1, 2, 3, 4, 5, 6} {
		p.Hand = append(p.Hand, repeat(c(SuitUpper, rank), 3)...)
	}
	p.Hand = append(p.Hand, repeat(d, 2)...)
	e.turn.wall = nil

	if err := e.Discard(0, d); err != nil {
		t.Fatalf("空牌墙舍牌失败: %v", err)
	}
	if err := e.ClaimHu(1); err != nil {
		t.Fatalf("空牌墙点炮胡失败: %v", err)
	}
	patterns := e.Result().Score.Patterns
	if !containsString(patterns, "sea_bottom_pao") {
		t.Fatalf("缺少海底炮: %v", patterns)
	}
	if containsString(patterns, "sea_bottom") {
		t.Fatalf("海底炮不应叠加海底捞: %v", patterns)
	}
}

func TestSeaPatternsRespectSwitch(t *testing.T) {
	// 默认配置未开启三个开关：即便同时满足第一张与最后一张，也不计名堂。
	e := controlledEngine(DefaultRuleConfig())
	p := e.Player(1)
	for _, rank := range []Rank{1, 2, 3, 4, 5, 6} {
		p.Hand = append(p.Hand, repeat(c(SuitLower, rank), 3)...)
	}
	p.Hand = append(p.Hand, repeat(c(SuitLower, 7), 2)...)
	e.turn.wall = []Card{c(SuitLower, 7)}

	e.drawInto(1, false)
	if err := e.SelfDrawWin(1); err != nil {
		t.Fatalf("摸最后一张自摸失败: %v", err)
	}
	patterns := e.Result().Score.Patterns
	for _, tag := range []string{"water_drift", "sea_bottom", "sea_bottom_pao"} {
		if containsString(patterns, tag) {
			t.Fatalf("开关关闭时不应出现 %s: %v", tag, patterns)
		}
	}
}

func TestDealerOpeningDrawIsTianHu(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	p := e.Player(0)
	for _, rank := range []Rank{1, 2, 3, 4, 5, 6} {
		p.Hand = append(p.Hand, repeat(c(SuitLower, rank), 3)...)
	}
	p.Hand = append(p.Hand, repeat(c(SuitLower, 7), 2)...)
	e.turn.wall = []Card{c(SuitLower, 7)}

	e.dealDealerDraw()
	if err := e.SelfDrawWin(0); err != nil {
		t.Fatalf("庄家第 21 张自摸失败: %v", err)
	}
	res := e.Result()
	if res == nil || res.WinType != WinSelfDraw || res.WinnerSeat != 0 {
		t.Fatalf("天胡结算错误: %+v", res)
	}
	if !containsString(res.Score.Patterns, "tian_hu") {
		t.Fatalf("缺少天胡名堂: %v", res.Score.Patterns)
	}
	if containsString(res.Score.Patterns, "self_draw") {
		t.Fatal("天胡不应再计自摸名堂")
	}
}

// TestBaoDealerOpeningDrawCountsSelfDrawTianHu 覆盖口径：庄家已爆牌时第21张仍公开，
// 庄家拿到后自摸 = 自摸 + 天胡 + 爆胡，且不再叠加天爆。
func TestBaoDealerOpeningDrawCountsSelfDrawTianHu(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	p := e.Player(0)
	p.Bao = true
	for _, rank := range []Rank{1, 2, 3, 4, 5, 6} {
		p.Hand = append(p.Hand, repeat(c(SuitLower, rank), 3)...)
	}
	p.Hand = append(p.Hand, repeat(c(SuitLower, 7), 2)...)
	e.Player(1).Hand = nil
	e.Player(2).Hand = nil
	e.turn.wall = []Card{c(SuitLower, 7)}

	e.dealDealerDrawPublic()
	if e.Phase() != PhaseClaiming {
		t.Fatalf("公开第21张后应进入响应窗口，phase=%v", e.Phase())
	}
	if err := e.SelfDrawWin(0); err != nil {
		t.Fatalf("庄家公开第21张自摸失败: %v", err)
	}
	res := e.Result()
	if res == nil || res.WinType != WinSelfDraw || res.WinnerSeat != 0 {
		t.Fatalf("爆牌天胡结算错误: %+v", res)
	}
	if !containsString(res.Score.Patterns, "tian_hu") || !containsString(res.Score.Patterns, "self_draw") ||
		!containsString(res.Score.Patterns, "bao_hu") {
		t.Fatalf("应同时包含天胡/自摸/爆胡: %v", res.Score.Patterns)
	}
	if res.Score.BaoType != "" {
		t.Fatalf("第21张不应叠加天爆，实际 %q", res.Score.BaoType)
	}
}

// TestBaoDealerOpening21ClaimedByOtherIsDiscard 覆盖庄家已爆牌时第21张被闲家胡，
// 按庄家点炮结算，不算地胡。
func TestBaoDealerOpening21ClaimedByOtherIsDiscard(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	e.Player(0).Bao = true
	e.Player(0).Hand = []Card{c(SuitLower, 1)}
	p1 := e.Player(1)
	for _, rank := range []Rank{1, 2, 3, 4, 5, 6} {
		p1.Hand = append(p1.Hand, repeat(c(SuitUpper, rank), 3)...)
	}
	p1.Hand = append(p1.Hand, repeat(c(SuitUpper, 7), 2)...)
	e.Player(2).Hand = []Card{c(SuitLower, 9)}
	e.turn.wall = []Card{c(SuitUpper, 7)}

	e.dealDealerDrawPublic()
	if err := e.ClaimHu(1); err != nil {
		t.Fatalf("闲家胡第21张失败: %v", err)
	}
	res := e.Result()
	if res == nil || res.WinType != WinDiscard || res.WinnerSeat != 1 || res.DiscarderSeat != 0 {
		t.Fatalf("第21张被闲家胡应按庄家点炮结算: %+v", res)
	}
	if containsString(res.Score.Patterns, "di_hu") {
		t.Fatalf("公开过的第21张不应计地胡: %v", res.Score.Patterns)
	}
}

// TestOpening21AutoPassNotDiHu 覆盖爆牌庄家第21张自动过出后再被胡，不算地胡。
func TestOpening21AutoPassNotDiHu(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	e.turn.discardCount = 1
	e.turn.opening21Discarded = true
	e.finishHu(1, 0, WinDiscard, 20, SpecialWinNormal, "", nil)
	res := e.Result()
	if res == nil {
		t.Fatal("结算结果为空")
	}
	if containsString(res.Score.Patterns, "di_hu") {
		t.Fatalf("爆牌第21张自动过出不应计地胡: %v", res.Score.Patterns)
	}
}

// TestNonDealerSelfDrawCountsSelfDraw 覆盖任何玩家自己补牌/翻牌胡都算自摸。
func TestNonDealerSelfDrawCountsSelfDraw(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	p := e.Player(1)
	for _, rank := range []Rank{1, 2, 3, 4, 5, 6, 7} {
		p.Hand = append(p.Hand, repeat(c(SuitLower, rank), 3)...)
	}
	e.turn.current = 1
	e.turn.awaiting = true
	e.turn.justDrew = true
	if err := e.SelfDrawWin(1); err != nil {
		t.Fatalf("闲家自摸失败: %v", err)
	}
	res := e.Result()
	if res == nil || !containsString(res.Score.Patterns, "self_draw") {
		t.Fatalf("闲家自摸应计自摸名堂: %+v", res)
	}
}

// TestLongBonusChainRevealsAndDrawsAgain 覆盖补牌凑成第4张自动成垅并继续补牌。
func TestLongBonusChainRevealsAndDrawsAgain(t *testing.T) {
	e := declaringEngine()
	p := e.Player(1)
	// 两个起手垅 + 三张叁 + 九张散牌，补到第四张叁后再补一张。
	p.Hand = nil
	p.Hand = append(p.Hand, repeat(c(SuitLower, 2), 4)...)
	p.Hand = append(p.Hand, repeat(c(SuitLower, 4), 4)...)
	p.Hand = append(p.Hand, repeat(c(SuitLower, 6), 3)...)
	p.Hand = append(p.Hand, repeat(c(SuitLower, 8), 3)...)
	p.Hand = append(p.Hand, repeat(c(SuitUpper, 2), 3)...)
	p.Hand = append(p.Hand, repeat(c(SuitUpper, 4), 3)...)
	p.dealtQuads = map[Card]bool{c(SuitLower, 2): true, c(SuitLower, 4): true}
	fourth, extra := c(SuitLower, 6), c(SuitUpper, 8)
	e.turn.wall = []Card{fourth, extra, c(SuitUpper, 9)}
	for _, seat := range e.players {
		e.revealRemainingLongs(seat)
	}
	e.declare.bonusDue = e.collectLongBonusSeats()
	e.beginSpecialStage(nil)
	e.advanceDeclare()
	closeDeclaring(t, e)

	longs := 0
	for _, meld := range p.Melds {
		if meld.Kind == MeldLong {
			longs++
		}
	}
	if longs != 3 {
		t.Fatalf("补牌成垅后应共有 3 个垅，实际 %d: %+v", longs, p.Melds)
	}
	if countOf(p.Hand, extra) != 1 {
		t.Fatalf("补牌成垅后应继续补摸一张，extra=%d", countOf(p.Hand, extra))
	}
}

// TestOpening21ClaimedByZhaoClosesTianHuWindow 覆盖庄家已爆牌公开的第21张被闲家招走，
// 天胡窗口立即关闭，庄家之后自摸不再计天胡。
func TestOpening21ClaimedByZhaoClosesTianHuWindow(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	e.Player(0).Bao = true
	e.Player(0).Hand = []Card{c(SuitLower, 1)}
	p1 := e.Player(1)
	p1.Hand = append(p1.Hand, repeat(c(SuitUpper, 5), 3)...)
	p1.Hand = append(p1.Hand, c(SuitLower, 9))
	e.Player(2).Hand = []Card{c(SuitLower, 8)}
	e.turn.wall = []Card{c(SuitUpper, 5), c(SuitLower, 2), c(SuitLower, 3)}

	e.dealDealerDrawPublic()
	if e.turn.dealerOpeningDraw {
		t.Fatal("第21张被闲家招走后应关闭天胡窗口")
	}
	zhao := false
	for _, meld := range p1.Melds {
		if meld.Kind == MeldZhao && sameFace(meld.Cards[0], c(SuitUpper, 5)) {
			zhao = true
		}
	}
	if !zhao {
		t.Fatalf("闲家应招走第21张: %+v", p1.Melds)
	}
}

func TestDiHuOnDealerFirstDiscard(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	d := c(SuitUpper, 7)
	e.Player(0).Hand = []Card{d, c(SuitLower, 9)}
	for _, rank := range []Rank{1, 2, 3, 4, 5, 6} {
		e.Player(1).Hand = append(e.Player(1).Hand, repeat(c(SuitUpper, rank), 3)...)
	}
	e.Player(1).Hand = append(e.Player(1).Hand, repeat(d, 2)...)
	e.Player(2).Hand = []Card{c(SuitLower, 8)}

	if err := e.Discard(0, d); err != nil {
		t.Fatal(err)
	}
	if err := e.ClaimHu(1); err != nil {
		t.Fatal(err)
	}
	res := e.Result()
	if res == nil || res.WinType != WinDiscard || res.WinnerSeat != 1 {
		t.Fatalf("地胡结算错误: %+v", res)
	}
	if !containsString(res.Score.Patterns, "di_hu") {
		t.Fatalf("缺少地胡名堂: %v", res.Score.Patterns)
	}
}

func TestDiscardClaimHu(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	d := c(SuitUpper, 7)
	e.Player(0).Hand = []Card{d}
	for _, rank := range []Rank{1, 2, 3, 4, 5, 6} {
		e.Player(1).Hand = append(e.Player(1).Hand, repeat(c(SuitUpper, rank), 3)...)
	}
	e.Player(1).Hand = append(e.Player(1).Hand, repeat(d, 2)...)
	if err := e.Discard(0, d); err != nil {
		t.Fatal(err)
	}
	if !e.PendingClaim()[1].CanHu {
		t.Fatal("点炮胡选项缺失")
	}
	if err := e.ClaimHu(1); err != nil {
		t.Fatal(err)
	}
	if e.Phase() != PhaseFinished || e.Result().WinType != WinDiscard || e.Result().WinnerSeat != 1 || e.Result().DiscarderSeat != 0 {
		t.Fatalf("点炮结算错误: %+v", e.Result())
	}
}

func TestMultiHuPrefersNextSeatAfterDiscarder(t *testing.T) {
	// 两家同时胡同一张舍牌时取距舍牌者最近的一家，
	// 即出牌者下家优先（手册的逆时针顺序）。
	huHand := func(d Card) []Card {
		hand := make([]Card, 0, 20)
		for _, rank := range []Rank{1, 2, 3, 4, 5, 6} {
			hand = append(hand, repeat(c(SuitUpper, rank), 3)...)
		}
		return append(hand, repeat(d, 2)...)
	}
	cases := []struct {
		name     string
		source   int
		claimors []int
		wantWin  int
	}{
		{name: "舍牌座0", source: 0, claimors: []int{2, 1}, wantWin: 1},
		{name: "舍牌座2", source: 2, claimors: []int{1, 0}, wantWin: 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := controlledEngine(DefaultRuleConfig())
			e.turn.current = tc.source
			d := c(SuitUpper, 7)
			e.Player(tc.source).Hand = []Card{c(SuitLower, 1), d}
			for _, seat := range tc.claimors {
				e.Player(seat).Hand = huHand(d)
			}

			if err := e.Discard(tc.source, d); err != nil {
				t.Fatalf("舍牌失败: %v", err)
			}
			for _, seat := range tc.claimors {
				if !e.PendingClaim()[seat].CanHu {
					t.Fatalf("座位 %d 缺少点炮胡选项", seat)
				}
			}

			// 后位先提交也不影响结算，顺序不应成为优先级依据。
			for _, seat := range tc.claimors {
				if err := e.ClaimHu(seat); err != nil {
					t.Fatalf("座位 %d 声明胡失败: %v", seat, err)
				}
			}

			res := e.Result()
			if e.Phase() != PhaseFinished || res == nil {
				t.Fatalf("两家声明胡后未结算: phase=%v result=%+v", e.Phase(), res)
			}
			if res.WinnerSeat != tc.wantWin || res.WinType != WinDiscard || res.DiscarderSeat != tc.source {
				t.Fatalf("赢家 = 座%d type=%v 点炮座=%d, 期望 座%d 点炮 座%d",
					res.WinnerSeat, res.WinType, res.DiscarderSeat, tc.wantWin, tc.source)
			}
		})
	}
}

func TestDiscardsShownAndRemovedWhenClaimed(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	d := c(SuitLower, 2)
	e.Player(0).Hand = []Card{d, c(SuitLower, 1)}
	e.Player(1).Hand = append(repeat(d, 2), c(SuitUpper, 9))
	e.Player(2).Hand = []Card{c(SuitLower, 7)}

	if err := e.Discard(0, d); err != nil {
		t.Fatal(err)
	}
	if len(e.Player(1).Melds) != 1 || len(e.Player(0).Discards) != 0 {
		t.Fatalf("舍牌被碰后不应留在牌河: discards=%+v", e.Player(0).Discards)
	}

	discard := c(SuitUpper, 9)
	if err := e.Discard(1, discard); err != nil {
		t.Fatal(err)
	}
	snap := e.SnapshotFor(0)
	var got []Card
	for _, p := range snap.Players {
		if p.Seat == 1 {
			got = p.Discards
		}
	}
	if len(got) != 1 || got[0] != discard {
		t.Fatalf("座位 1 的打牌 = %+v，期望 [%v]", got, discard)
	}
}

func TestAirFlyFromWall(t *testing.T) {
	cfg := DefaultRuleConfig()
	cfg.SpecialPlays = []SpecialPlay{SpecialAirFly}
	e := controlledEngine(cfg)
	for _, rank := range []Rank{1, 2, 3, 4, 5, 6} {
		e.Player(0).Hand = append(e.Player(0).Hand, repeat(c(SuitUpper, rank), 3)...)
	}
	e.Player(0).Hand = append(e.Player(0).Hand, repeat(c(SuitUpper, 7), 2)...)
	e.Player(1).Hand = []Card{c(SuitLower, 4)}
	e.Player(2).Hand = []Card{c(SuitLower, 5)}
	e.turn.wall = []Card{c(SuitUpper, 7)}
	// 跳过庄家第 21 张的天胡窗口，验证普通翻牌自摸的空中飞。
	e.turn.dealerFirstDrawDone = true
	e.startTurn(0)
	if phase := e.Phase(); phase != PhasePlaying && phase != PhaseClaiming {
		t.Fatalf("摸牌后阶段错误: %v", phase)
	}
	if !e.SnapshotFor(0).LastCardIsDraw || len(e.SnapshotFor(0).LastDiscard) != 1 {
		t.Fatal("翻牌窗口应在快照中展示翻牌")
	}
	if err := e.SelfDrawWin(0); err != nil {
		t.Fatal(err)
	}
	if e.Result().Score.Special != SpecialWinAirFly || e.Result().Score.BaoType != "顶爆" {
		t.Fatalf("空中飞结算错误: %+v", e.Result().Score)
	}
}

func TestSnapshotPlayersHideHandsUntilFinished(t *testing.T) {
	e := NewEngine([]string{"u0", "u1", "u2"}, DefaultRuleConfig(), 0, 7)
	if err := e.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	snap := e.SnapshotFor(-1)
	if len(snap.Players) != 3 {
		t.Fatalf("players=%d", len(snap.Players))
	}
	for _, p := range snap.Players {
		if len(p.Hand) != 0 {
			t.Fatalf("行牌中不应公示座位 %d 的手牌", p.Seat)
		}
	}

	// 七坎手牌自摸结束本局后，才公示所有玩家手牌。
	var hand []Card
	for _, rank := range []Rank{1, 2, 3, 4, 5, 6, 8} {
		hand = append(hand, repeat(c(SuitLower, rank), 3)...)
	}
	closeDeclaring(t, e)
	e.Player(0).Hand = hand
	if err := e.SelfDrawWin(0); err != nil {
		t.Fatalf("self draw: %v", err)
	}
	snap = e.SnapshotFor(-1)
	for _, p := range snap.Players {
		if len(p.Hand) != p.HandCount {
			t.Fatalf("座位 %d 手牌数 %d 与 hand_count %d 不一致", p.Seat, len(p.Hand), p.HandCount)
		}
	}
}

func TestActionLogRecordsDiscardAndAutoPeng(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	d := c(SuitLower, 2)
	e.Player(0).Hand = []Card{d}
	e.Player(1).Hand = repeat(d, 2)
	e.Player(2).Hand = []Card{c(SuitUpper, 9)}
	if err := e.Discard(0, d); err != nil {
		t.Fatal(err)
	}
	logs := e.DrainActionLogs()
	if len(logs) != 2 {
		t.Fatalf("行牌记录 = %d 条，期望 2: %+v", len(logs), logs)
	}
	if logs[0].Seq != 1 || logs[0].Type != "discard" || logs[0].Seat != 0 || len(logs[0].Cards) != 1 {
		t.Fatalf("第一条应为舍牌: %+v", logs[0])
	}
	if logs[1].Seq != 2 || logs[1].Type != "peng" || logs[1].Seat != 1 || logs[1].SourceSeat != 0 {
		t.Fatalf("第二条应为自动碰: %+v", logs[1])
	}
	if len(e.DrainActionLogs()) != 0 {
		t.Fatal("取走日志后应清空")
	}
}

func TestDiscardAutoPeng(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	d := c(SuitLower, 2)
	e.Player(0).Hand = []Card{d}
	e.Player(1).Hand = repeat(d, 2)
	e.Player(2).Hand = []Card{c(SuitUpper, 9)}
	if err := e.Discard(0, d); err != nil {
		t.Fatal(err)
	}
	if len(e.Player(1).Melds) != 1 || e.Player(1).Melds[0].Kind != MeldPeng {
		t.Fatalf("舍牌后应立即自动碰: %+v", e.Player(1))
	}
	if e.Phase() != PhasePlaying || e.CurrentSeat() != 1 {
		t.Fatalf("自动碰后应直接轮到碰牌者打牌: phase=%v current=%d", e.Phase(), e.CurrentSeat())
	}
	if err := e.ClaimPeng(1); err == nil {
		t.Fatal("碰已自动执行，迟到请求应被拒绝")
	}
}

func TestHuChoiceDelaysAutoPeng(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	d := c(SuitUpper, 7)
	e.Player(0).Hand = []Card{d}
	e.Player(1).Hand = repeat(d, 2)
	for _, rank := range []Rank{1, 2, 3, 4, 5, 6} {
		e.Player(2).Hand = append(e.Player(2).Hand, repeat(c(SuitUpper, rank), 3)...)
	}
	e.Player(2).Hand = append(e.Player(2).Hand, repeat(d, 2)...)
	if err := e.Discard(0, d); err != nil {
		t.Fatal(err)
	}
	if len(e.Player(1).Melds) != 0 {
		t.Fatal("存在可胡玩家时应等待其选择，碰不能抢先执行")
	}
	if opts := e.SnapshotFor(2).ClaimOptions; opts == nil || !opts.CanHu {
		t.Fatalf("应保留胡牌选择，实际 %+v", opts)
	}
	if err := e.ClaimHu(2); err != nil {
		t.Fatal(err)
	}
	if e.Phase() != PhaseFinished || e.Result().WinnerSeat != 2 {
		t.Fatalf("胡应优先于碰: %+v", e.Result())
	}
	if len(e.Player(1).Melds) != 0 {
		t.Fatal("胡牌后碰不应生效")
	}
}

func TestPengBeatsChiWithoutPenalty(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	d := c(SuitLower, 3)
	e.Player(0).Hand = []Card{d}
	e.Player(1).Hand = []Card{c(SuitLower, 1), c(SuitLower, 2)}
	e.Player(2).Hand = repeat(d, 2)
	if err := e.Discard(0, d); err != nil {
		t.Fatal(err)
	}
	if len(e.Player(2).Melds) != 1 || e.Player(2).Melds[0].Kind != MeldPeng {
		t.Fatalf("碰应优先于吃并自动执行: %+v", e.Player(2))
	}
	if len(e.Player(1).PassedChi) != 0 {
		t.Fatal("因碰失去吃牌机会不应视为主动过张")
	}
}

func TestChiOptions(t *testing.T) {
	hand := []Card{
		c(SuitLower, 1), c(SuitUpper, 2),
		c(SuitLower, 6), c(SuitLower, 8),
		c(SuitLower, 7), c(SuitLower, 10),
	}
	opts := chiOptions(hand, c(SuitLower, 3))
	if matchChiOption(opts, []Card{c(SuitLower, 1), c(SuitUpper, 2)}) {
		t.Fatalf("大小写不统一不应吃成相连列: %v", opts)
	}
	opts = chiOptions(hand, c(SuitLower, 2))
	if !matchChiOption(opts, []Card{c(SuitLower, 7), c(SuitLower, 10)}) {
		t.Fatalf("吃 2 应有二七十组合: %v", opts)
	}
	// 同点吃：小小大吃大五，大小写全同的小五对小五只能碰。
	sameRank := []Card{c(SuitLower, 5), c(SuitUpper, 5), c(SuitLower, 6), c(SuitLower, 7)}
	opts = chiOptions(sameRank, c(SuitLower, 5))
	if !matchChiOption(opts, []Card{c(SuitLower, 5), c(SuitUpper, 5)}) {
		t.Fatalf("小小大应可作为同点吃: %v", opts)
	}
	allSame := []Card{c(SuitLower, 5), c(SuitLower, 5), c(SuitLower, 6)}
	if opts = chiOptions(allSame, c(SuitLower, 5)); len(opts) != 0 {
		t.Fatalf("大小写全同属碰，不应提供吃选项: %v", opts)
	}
}

func TestChiOptionsMultipleChoices(t *testing.T) {
	hand := []Card{c(SuitLower, 1), c(SuitLower, 2), c(SuitLower, 4), c(SuitLower, 5)}
	opts := chiOptions(hand, c(SuitLower, 3))
	if len(opts) != 3 {
		t.Fatalf("应提供三种吃法，实际 %d: %v", len(opts), opts)
	}
	for _, want := range [][2]Card{
		{c(SuitLower, 1), c(SuitLower, 2)},
		{c(SuitLower, 2), c(SuitLower, 4)},
		{c(SuitLower, 4), c(SuitLower, 5)},
	} {
		if !matchChiOption(opts, []Card{want[0], want[1]}) {
			t.Fatalf("缺少吃法 %v: %v", want, opts)
		}
	}
}

func TestChiChoicesExposedAndApplied(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	d := c(SuitLower, 3)
	e.Player(0).Hand = []Card{d}
	e.Player(1).Hand = []Card{c(SuitLower, 1), c(SuitLower, 2), c(SuitLower, 4), c(SuitLower, 5)}
	e.Player(2).Hand = []Card{c(SuitUpper, 9)}
	if err := e.Discard(0, d); err != nil {
		t.Fatal(err)
	}

	opts := e.SnapshotFor(1).ClaimOptions
	if !opts.CanChi || len(opts.ChiOptions) != 3 {
		t.Fatalf("应向客户端下发全部吃法，实际 %+v", opts)
	}
	// 选择靠后的「四、五」吃法，服务端按玩家选择执行。
	if err := e.ClaimChi(1, [2]Card{c(SuitLower, 4), c(SuitLower, 5)}); err != nil {
		t.Fatal(err)
	}
	melds := e.Player(1).Melds
	if len(melds) != 1 || melds[0].Kind != MeldChi || len(melds[0].Cards) != 3 {
		t.Fatalf("应按玩家选择组成三四五列，实际 %+v", melds)
	}
	wantCards := map[Card]bool{d: true, c(SuitLower, 4): true, c(SuitLower, 5): true}
	for _, card := range melds[0].Cards {
		if !wantCards[card] {
			t.Fatalf("吃组合牌面错误: %+v", melds[0].Cards)
		}
		delete(wantCards, card)
	}
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func TestClaimZhaoDrawsReplacement(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	d := c(SuitLower, 2)
	replacement := c(SuitUpper, 4)
	e.Player(0).Hand = []Card{d}
	e.Player(1).Hand = repeat(d, 3)
	e.Player(2).Hand = []Card{c(SuitUpper, 9)}
	e.turn.wall = []Card{replacement, c(SuitUpper, 6)}

	if err := e.Discard(0, d); err != nil {
		t.Fatalf("Discard 失败: %v", err)
	}
	p := e.Player(1)
	if len(p.Melds) != 1 || p.Melds[0].Kind != MeldZhao {
		t.Fatalf("应自动招: %+v", p.Melds)
	}
	if len(p.Hand) != 1 || p.Hand[0] != replacement {
		t.Fatalf("响应招必须补牌进入手牌，实际手牌 %v", p.Hand)
	}
	if e.WallRemain() != 1 {
		t.Fatalf("补牌后牌墙应剩 1 张，实际 %d", e.WallRemain())
	}
	if e.Phase() != PhasePlaying || e.CurrentSeat() != 1 || !e.turn.awaiting {
		t.Fatalf("补牌后应轮到招牌者出牌: phase=%v current=%d awaiting=%v", e.Phase(), e.CurrentSeat(), e.turn.awaiting)
	}
}

func TestClaimZhaoEightBlockDrawsThenSkips(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	d := c(SuitLower, 2)
	replacement := c(SuitUpper, 4)
	e.Player(0).Hand = []Card{d}
	e.Player(1).Hand = repeat(d, 3)
	e.Player(1).QuadActionCount = 1
	e.Player(2).Hand = []Card{c(SuitUpper, 9)}
	e.turn.wall = []Card{replacement, c(SuitUpper, 6)}

	if err := e.Discard(0, d); err != nil {
		t.Fatalf("Discard 失败: %v", err)
	}
	if indexOf(e.Player(1).Hand, replacement) < 0 {
		t.Fatalf("八块免出前仍应补牌，手牌 %v", e.Player(1).Hand)
	}
	// 八块免出：补牌后不再出牌，下家摸牌；下家翻牌无人可用同样自动过。
	if e.WallRemain() != 0 {
		t.Fatalf("补牌与下家摸牌后牌墙应为 0，实际 %d", e.WallRemain())
	}
	p2 := e.Player(2)
	if len(p2.Discards) != 1 || p2.Discards[0] != c(SuitUpper, 6) {
		t.Fatalf("下家应摸到翻牌: %v", p2.Discards)
	}
	if len(p2.DiscardTags) != 1 || p2.DiscardTags[0] != DiscardTagFlip {
		t.Fatalf("下家翻牌标记错误: %v", p2.DiscardTags)
	}
}

func TestPengClearsDrawStateAndBlocksSelfDraw(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	d := c(SuitUpper, 9)
	for _, rank := range []Rank{1, 2, 3, 4, 5} {
		e.Player(1).Hand = append(e.Player(1).Hand, repeat(c(SuitLower, rank), 3)...)
	}
	e.Player(1).Hand = append(e.Player(1).Hand, repeat(d, 2)...)
	e.Player(1).Hand = append(e.Player(1).Hand, c(SuitLower, 7), c(SuitLower, 8), c(SuitUpper, 3))
	e.Player(1).lastDraw = c(SuitLower, 1)
	e.Player(1).baoNext = true
	e.Player(0).Hand = []Card{d}
	e.Player(2).Hand = []Card{c(SuitUpper, 8)}

	if err := e.Discard(0, d); err != nil {
		t.Fatalf("Discard 失败: %v", err)
	}
	p := e.Player(1)
	if len(p.Melds) != 1 || p.Melds[0].Kind != MeldPeng {
		t.Fatalf("应自动碰: %+v", p.Melds)
	}
	if p.lastDraw.Valid() || p.baoNext {
		t.Fatalf("碰后应清理摸牌残留: lastDraw=%v baoNext=%v", p.lastDraw, p.baoNext)
	}
	if err := e.SelfDrawWin(1); err != ErrCannotWin {
		t.Fatalf("碰后未摸牌不能直接自摸，实际 err=%v", err)
	}
	if err := e.Discard(1, c(SuitUpper, 3)); err != nil {
		t.Fatalf("碰后仍应能正常打牌: %v", err)
	}
}

func TestDeclareQuadWhileFlipPendingLeavesNoResidue(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	old := c(SuitLower, 1)
	quad := c(SuitLower, 9)
	replacement := c(SuitUpper, 5)
	e.Player(0).Hand = repeat(quad, 4)
	e.Player(0).ExposedDraws = []Card{old}
	e.Player(1).Hand = []Card{c(SuitUpper, 8)}
	e.Player(2).Hand = []Card{c(SuitUpper, 7)}
	e.turn.wall = []Card{replacement}

	if err := e.DeclareQuad(0, quad); err != nil {
		t.Fatalf("DeclareQuad 失败: %v", err)
	}
	if indexOf(e.Player(0).Hand, replacement) < 0 {
		t.Fatalf("招后应补牌进入手牌，实际 %v", e.Player(0).Hand)
	}
	// 旧翻牌仍可正常打出，不会永久卡在明示区。
	if err := e.Discard(0, old); err != nil {
		t.Fatalf("旧翻牌应可打出: %v", err)
	}
	if len(e.Player(0).ExposedDraws) != 0 {
		t.Fatalf("打出后不应残留翻牌: %v", e.Player(0).ExposedDraws)
	}
}

func TestStartTurnClearsStaleExposedDraw(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	old := c(SuitLower, 1)
	next := c(SuitUpper, 4)
	e.Player(1).ExposedDraws = []Card{old}
	e.turn.wall = []Card{next}

	e.startTurn(1)
	p := e.Player(1)
	if len(p.ExposedDraws) != 0 {
		t.Fatalf("旧翻牌与新翻牌都应自动过，实际明示 %v", p.ExposedDraws)
	}
	if len(p.Discards) != 2 || p.Discards[0] != old || p.Discards[1] != next {
		t.Fatalf("翻牌应按顺序进牌河，实际 %v", p.Discards)
	}
	if len(p.DiscardTags) != 2 || p.DiscardTags[0] != DiscardTagFlip || p.DiscardTags[1] != DiscardTagFlip {
		t.Fatalf("翻牌标记错误: %v", p.DiscardTags)
	}
}

func TestDiscardTagsStayAligned(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	p := e.Player(0)
	p.Discards = []Card{c(SuitLower, 1), c(SuitLower, 2)}
	p.DiscardTags = []string{DiscardTagNormal, DiscardTagFlip}
	e.removeLastDiscard(0)
	if len(p.Discards) != 1 || p.Discards[0] != c(SuitLower, 1) {
		t.Fatalf("牌河弹出错误: %v", p.Discards)
	}
	if len(p.DiscardTags) != 1 || p.DiscardTags[0] != DiscardTagNormal {
		t.Fatalf("标记未同步弹出: %v", p.DiscardTags)
	}
}

func TestBloodBattleLastWinNotOverwrittenByDraw(t *testing.T) {
	cfg := DefaultRuleConfig()
	cfg.SpecialPlays = []SpecialPlay{SpecialBloodBattle}
	e := controlledEngine(cfg)
	for _, rank := range []Rank{1, 2, 3, 4, 5, 6, 8} {
		e.Player(0).Hand = append(e.Player(0).Hand, repeat(c(SuitLower, rank), 3)...)
	}
	e.Player(1).Hand = []Card{c(SuitUpper, 4), c(SuitUpper, 8), c(SuitLower, 9)}
	e.Player(2).Hand = []Card{c(SuitUpper, 5), c(SuitUpper, 8), c(SuitLower, 9)}
	e.turn.wall = nil
	e.turn.justDrew = true

	if err := e.SelfDrawWin(0); err != nil {
		t.Fatalf("SelfDrawWin 失败: %v", err)
	}
	res := e.Result()
	if res == nil || res.Reason != "hu" || res.WinnerSeat != 0 || res.HuShu <= 0 {
		t.Fatalf("最后一胡不应被黄庄覆盖: %+v", res)
	}
	if res.Seq != 1 {
		t.Fatalf("胡牌与查叫应合并为一条结果，实际 seq=%d", res.Seq)
	}
	for i, delta := range res.Score.Deltas {
		if delta != res.TotalDeltas[i] {
			t.Fatalf("合并后本局得失分应与累计一致: deltas=%v total=%v", res.Score.Deltas, res.TotalDeltas)
		}
	}
	if e.Phase() != PhaseFinished {
		t.Fatalf("牌墙耗尽且仅剩一家时应结束本局，实际 %v", e.Phase())
	}
}

func TestFinishHuUsesWallHeadAsBottomCard(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	head := c(SuitUpper, 4)
	e.settle.bottomCard = c(SuitLower, 2)
	e.turn.wall = []Card{head, c(SuitUpper, 5)}
	for _, rank := range []Rank{1, 2, 3, 4, 5, 6, 8} {
		e.Player(0).Hand = append(e.Player(0).Hand, repeat(c(SuitLower, rank), 3)...)
	}
	e.turn.justDrew = true

	if err := e.SelfDrawWin(0); err != nil {
		t.Fatalf("SelfDrawWin 失败: %v", err)
	}
	if got := e.Result().Score.BottomCard; got != head {
		t.Fatalf("红底判定牌应取牌堆第一张 %v，实际 %v", head, got)
	}
}

func TestFinishHuFallsBackToWallTailWhenEmpty(t *testing.T) {
	cfg := DefaultRuleConfig()
	cfg.SpecialPlays = []SpecialPlay{SpecialRedBottom}
	e := controlledEngine(cfg)
	tail := c(SuitLower, 7)
	e.settle.bottomCard = tail
	e.turn.wall = nil
	for _, rank := range []Rank{1, 2, 3, 4, 5, 6, 8} {
		e.Player(0).Hand = append(e.Player(0).Hand, repeat(c(SuitLower, rank), 3)...)
	}
	e.turn.justDrew = true

	if err := e.SelfDrawWin(0); err != nil {
		t.Fatalf("SelfDrawWin 失败: %v", err)
	}
	if got := e.Result().Score.BottomCard; got != tail {
		t.Fatalf("牌堆为空时红底判定牌应取牌堆最后一张 %v，实际 %v", tail, got)
	}
	found := false
	for _, pattern := range e.Result().Score.Patterns {
		if pattern == "red_bottom" {
			found = true
		}
	}
	if !found {
		t.Fatalf("牌堆空且最后一张为红牌时应成立红底: %v", e.Result().Score.Patterns)
	}
}

func TestRedBottomUsesWallHead(t *testing.T) {
	cfg := DefaultRuleConfig()
	cfg.SpecialPlays = []SpecialPlay{SpecialRedBottom}
	e := controlledEngine(cfg)
	head := c(SuitUpper, 7)
	e.turn.wall = []Card{head, c(SuitLower, 1)}
	e.settle.bottomCard = c(SuitLower, 2)
	for _, rank := range []Rank{1, 2, 3, 4, 5, 6, 8} {
		e.Player(0).Hand = append(e.Player(0).Hand, repeat(c(SuitLower, rank), 3)...)
	}
	e.turn.justDrew = true

	if err := e.SelfDrawWin(0); err != nil {
		t.Fatalf("SelfDrawWin 失败: %v", err)
	}
	if got := e.Result().Score.BottomCard; got != head {
		t.Fatalf("红底判定牌应取牌堆第一张 %v，实际 %v", head, got)
	}
	found := false
	for _, pattern := range e.Result().Score.Patterns {
		if pattern == "red_bottom" {
			found = true
		}
	}
	if !found {
		t.Fatalf("牌堆第一张为红牌时应成立红底: %v", e.Result().Score.Patterns)
	}
}

func TestCircleDoesNotRequireRed(t *testing.T) {
	cfg := DefaultRuleConfig()
	cfg.SpecialPlays = []SpecialPlay{SpecialCircle}
	groups := []Meld{{Kind: MeldPeng, Cards: repeat(c(SuitLower, 9), 3)}}
	_, _, _, patterns, _ := EvaluateFan(ScoreInput{
		Config: cfg, HuShu: 10, Cards: []Card{c(SuitLower, 9)},
		Groups: groups, CircleCard: c(SuitUpper, 9),
	})
	found := false
	for _, pattern := range patterns {
		if pattern == "circle" {
			found = true
		}
	}
	if !found {
		t.Fatalf("圈只按点数判定，不应依赖红牌: %v", patterns)
	}
}

func TestDealerKeepsSeatWhenDealerWins(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	for _, rank := range []Rank{1, 2, 3, 4, 5, 6, 8} {
		e.Player(0).Hand = append(e.Player(0).Hand, repeat(c(SuitLower, rank), 3)...)
	}
	e.turn.justDrew = true
	if err := e.SelfDrawWin(0); err != nil {
		t.Fatalf("SelfDrawWin 失败: %v", err)
	}
	if got := e.Result().NextDealerSeat; got != 0 {
		t.Fatalf("庄家胡牌应连庄，实际下局庄家 %d", got)
	}
}

func TestDealerMovesToNextSeatWhenNonDealerWins(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	e.dealer = 1
	for _, rank := range []Rank{1, 2, 3, 4, 5, 6, 8} {
		e.Player(0).Hand = append(e.Player(0).Hand, repeat(c(SuitLower, rank), 3)...)
	}
	e.turn.justDrew = true
	if err := e.SelfDrawWin(0); err != nil {
		t.Fatalf("SelfDrawWin 失败: %v", err)
	}
	if got := e.Result().NextDealerSeat; got != 2 {
		t.Fatalf("闲家胡牌后庄家应顺移到下家 2，实际 %d", got)
	}
}

func TestExpireClaimsDisabledByDefault(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	e.turn.phase = PhaseClaiming
	e.claim.pending = map[int]ClaimOptions{1: {CanPeng: true}}
	e.claim.responded = map[int]bool{}
	if !e.claim.expiry.IsZero() {
		t.Fatalf("默认不应设置响应截止时间，实际 %v", e.claim.expiry)
	}
	if e.ExpireClaims(time.Now().Add(time.Hour)) {
		t.Fatal("未配置响应时限时不应自动推进")
	}
	if e.turn.phase != PhaseClaiming || e.claim.responded[1] {
		t.Fatal("响应状态应保持不变，等待玩家操作")
	}
}

func TestAbandonSeatResolvesClaimImmediately(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	e.turn.phase = PhaseClaiming
	e.turn.awaiting = false
	e.claim.lastDiscardSeat = 0
	e.claim.lastDiscard = []Card{c(SuitLower, 5)}
	e.claim.pending = map[int]ClaimOptions{
		1: {CanPeng: true},
		2: {CanChi: true},
	}
	e.claim.claims = map[int]Claim{}
	e.claim.responded = map[int]bool{}

	if !e.Abandon(1) {
		t.Fatal("离线玩家处于响应位时应立即处理")
	}
	if !e.claim.responded[1] {
		t.Fatal("离线玩家应被视为已响应")
	}
	if got := e.claim.claims[1].Type; got != ClaimPeng {
		t.Fatalf("离线玩家必碰应自动执行，实际 %v", got)
	}
	if e.claim.responded[2] {
		t.Fatal("其他在场玩家的响应状态不应被改变")
	}
	if e.Phase() != PhaseClaiming {
		t.Fatalf("仍有玩家待响应时应保持响应阶段，实际 %v", e.Phase())
	}
}

func TestAbandonSeatDoesNotAutoHu(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	e.turn.phase = PhaseClaiming
	e.turn.awaiting = false
	e.claim.lastDiscardSeat = 0
	e.claim.lastDiscard = []Card{c(SuitLower, 5)}
	e.claim.pending = map[int]ClaimOptions{
		1: {CanHu: true},
		2: {CanChi: true},
	}
	e.claim.claims = map[int]Claim{}
	e.claim.responded = map[int]bool{}

	if !e.Abandon(1) {
		t.Fatal("离线玩家处于响应位时应立即处理")
	}
	if got := e.claim.claims[1].Type; got == ClaimHu {
		t.Fatal("掉线代打不应自动胡")
	}
	if !e.claim.responded[1] {
		t.Fatal("掉线玩家的可选响应应视为放弃")
	}
	if e.claim.responded[2] {
		t.Fatal("其他在场玩家的响应状态不应被改变")
	}
	if e.Phase() != PhaseClaiming {
		t.Fatalf("仍有玩家待响应时应保持响应阶段，实际 %v", e.Phase())
	}
}

func TestAbandonSeatAutoDiscardsOnTurn(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	e.Player(0).Hand = []Card{c(SuitLower, 1), c(SuitUpper, 4)}
	e.Player(1).Hand = []Card{c(SuitUpper, 9)}
	e.Player(2).Hand = []Card{c(SuitUpper, 8)}
	e.turn.wall = []Card{c(SuitUpper, 3)}
	e.turn.deadline = time.Time{}

	if !e.Abandon(0) {
		t.Fatal("离线玩家处于出牌位时应立即代打")
	}
	if len(e.Player(0).Discards) != 1 {
		t.Fatalf("离线代打应打出一张手牌，实际 %v", e.Player(0).Discards)
	}
	if e.CurrentSeat() != 1 {
		t.Fatalf("代打后应轮到下家，实际 %d", e.CurrentSeat())
	}
}

func TestTrusteeActAutoHu(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	e.turn.phase = PhaseClaiming
	e.turn.awaiting = false
	e.claim.lastDiscardSeat = 0
	e.claim.lastDiscard = []Card{c(SuitLower, 5)}
	e.claim.pending = map[int]ClaimOptions{
		1: {CanHu: true, CanPeng: true},
		2: {CanChi: true},
	}
	e.claim.claims = map[int]Claim{}
	e.claim.responded = map[int]bool{}

	if !e.TrusteeAct(1) {
		t.Fatal("托管玩家处于响应位时应立即处理")
	}
	if got := e.claim.claims[1].Type; got != ClaimHu {
		t.Fatalf("托管应优先胡牌，实际 %v", got)
	}
	if !e.claim.responded[1] {
		t.Fatal("托管玩家应被视为已响应")
	}
	if e.claim.responded[2] {
		t.Fatal("其他在场玩家的响应状态不应被改变")
	}
}

func TestTrusteeActSkipsChi(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	e.turn.phase = PhaseClaiming
	e.turn.awaiting = false
	e.claim.lastDiscardSeat = 0
	e.claim.lastDiscard = []Card{c(SuitLower, 5)}
	e.claim.pending = map[int]ClaimOptions{
		1: {CanChi: true},
		2: {CanPeng: true},
	}
	e.claim.claims = map[int]Claim{}
	e.claim.responded = map[int]bool{}

	if !e.TrusteeAct(1) {
		t.Fatal("托管玩家处于响应位时应立即处理")
	}
	if _, ok := e.claim.claims[1]; ok {
		t.Fatalf("托管不应主动吃牌，实际 %v", e.claim.claims[1])
	}
	if !e.claim.responded[1] {
		t.Fatal("托管玩家的吃牌机会应视为放弃")
	}
	if e.Phase() != PhaseClaiming {
		t.Fatalf("仍有玩家待响应时应保持响应阶段，实际 %v", e.Phase())
	}
}

func TestTrusteeActAutoDiscardsOnTurn(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	e.Player(0).Hand = []Card{c(SuitLower, 1), c(SuitUpper, 4)}
	e.Player(1).Hand = []Card{c(SuitUpper, 9)}
	e.Player(2).Hand = []Card{c(SuitUpper, 8)}
	e.turn.wall = []Card{c(SuitUpper, 3)}
	e.turn.deadline = time.Time{}

	if !e.TrusteeAct(0) {
		t.Fatal("托管玩家处于出牌位时应立即代打")
	}
	if len(e.Player(0).Discards) != 1 {
		t.Fatalf("托管代打应打出一张手牌，实际 %v", e.Player(0).Discards)
	}
	if e.CurrentSeat() != 1 {
		t.Fatalf("代打后应轮到下家，实际 %d", e.CurrentSeat())
	}
}

func TestExpireTurnAutoDiscards(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	e.Player(0).Hand = []Card{c(SuitLower, 1), c(SuitUpper, 4)}
	e.Player(1).Hand = []Card{c(SuitUpper, 9)}
	e.Player(2).Hand = []Card{c(SuitUpper, 8)}
	e.turn.wall = []Card{c(SuitUpper, 3)}
	e.turn.deadline = time.Now().Add(-time.Second)

	if !e.ExpireTurn(time.Now()) {
		t.Fatal("超时未自动代打")
	}
	if len(e.Player(0).Discards) != 1 {
		t.Fatalf("超时应自动打出一张手牌，实际 %v", e.Player(0).Discards)
	}
	if e.CurrentSeat() != 1 {
		t.Fatalf("自动打牌后应轮到下家，实际 %d", e.CurrentSeat())
	}
}

func TestExpireTurnPrefersSelfDrawWin(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	for _, rank := range []Rank{1, 2, 3, 4, 5, 6, 8} {
		e.Player(0).Hand = append(e.Player(0).Hand, repeat(c(SuitLower, rank), 3)...)
	}
	e.Player(1).Hand = []Card{c(SuitUpper, 9)}
	e.Player(2).Hand = []Card{c(SuitUpper, 8)}
	e.turn.justDrew = true
	e.turn.deadline = time.Now().Add(-time.Second)

	if !e.ExpireTurn(time.Now()) {
		t.Fatal("超时未自动代打")
	}
	if e.Phase() != PhaseFinished || e.Result() == nil || e.Result().WinnerSeat != 0 {
		t.Fatalf("能自摸时超时应自动胡牌: phase=%v result=%+v", e.Phase(), e.Result())
	}
}

func TestExpireTurnFallsBackToDraw(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	// 三坎手牌：胡数不足，且每张都不可拆，形成无合法动作。
	e.Player(0).Hand = append(append(repeat(c(SuitLower, 1), 3), repeat(c(SuitLower, 3), 3)...), repeat(c(SuitLower, 4), 3)...)
	e.Player(1).Hand = []Card{c(SuitUpper, 9)}
	e.Player(2).Hand = []Card{c(SuitUpper, 8)}
	e.turn.deadline = time.Now().Add(-time.Second)

	if !e.ExpireTurn(time.Now()) {
		t.Fatal("超时未触发兜底")
	}
	if e.Phase() != PhaseFinished || e.Result() == nil || e.Result().Reason != "draw" {
		t.Fatalf("无合法动作时应按黄庄结束: phase=%v result=%+v", e.Phase(), e.Result())
	}
}
