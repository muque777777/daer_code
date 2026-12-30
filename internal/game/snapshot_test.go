package game

import (
	"reflect"
	"testing"
)

// TestWithAwakeObservedHand 锁定四人房醒家的私有观察权限：
// 只能看到庄家暗手，不能污染公共快照或其他座位，也不能借 players[].hand 泄露其他手牌。
func TestWithAwakeObservedHand(t *testing.T) {
	engine := NewEngine([]string{"u0", "u1", "u2"}, DefaultRuleConfig(), 0, 7)
	if err := engine.Start(); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	base := engine.SnapshotCommon()
	awake := engine.WithAwake(base)
	if awake.SelfSeat != -1 || len(awake.SelfHand) != 0 || awake.ClaimOptions != nil {
		t.Fatalf("醒家私有状态错误: self_seat=%d self_hand=%d options=%+v",
			awake.SelfSeat, len(awake.SelfHand), awake.ClaimOptions)
	}
	if awake.ObservedHand == nil || awake.ObservedHand.Seat != engine.dealer {
		t.Fatalf("醒家观察手牌错误: %+v", awake.ObservedHand)
	}
	want := append([]Card(nil), engine.Player(engine.dealer).Hand...)
	sortHand(want)
	if !reflect.DeepEqual(awake.ObservedHand.Cards, want) {
		t.Fatalf("醒家看到的庄家手牌 = %v, 期望 %v", awake.ObservedHand.Cards, want)
	}
	for _, p := range awake.Players {
		if len(p.Hand) != 0 {
			t.Fatalf("行牌中 players[].hand 仍应为空，座位 %d 得到 %v", p.Seat, p.Hand)
		}
	}
	for seat := range engine.players {
		ordinary := engine.WithSeat(base, seat)
		if ordinary.ObservedHand != nil {
			t.Fatalf("普通座位 %d 不应收到观察手牌: %+v", seat, ordinary.ObservedHand)
		}
		for _, p := range ordinary.Players {
			if len(p.Hand) != 0 {
				t.Fatalf("醒家快照污染了座位 %d 的公共手牌: seat=%d hand=%v", seat, p.Seat, p.Hand)
			}
		}
	}
	if base.ObservedHand != nil || len(base.Players[engine.dealer].Hand) != 0 {
		t.Fatalf("公共快照被醒家观察字段污染: %+v", base)
	}

	// 修改醒家拿到的牌不能反向修改引擎内部手牌。
	if len(want) > 0 {
		original := engine.Player(engine.dealer).Hand[0]
		awake.ObservedHand.Cards[0] = Card{}
		if got := engine.Player(engine.dealer).Hand[0]; got != original {
			t.Fatalf("观察手牌未深拷贝，引擎首牌被改为 %+v", got)
		}
	}
}

// TestWithAwakeObservedHandTracksDiscard 验证庄家出牌后醒家看到最新暗手。
func TestWithAwakeObservedHandTracksDiscard(t *testing.T) {
	engine := controlledEngine(DefaultRuleConfig())
	discard := c(SuitLower, 1)
	remain := c(SuitLower, 2)
	engine.Player(0).Hand = []Card{discard, remain}
	// 下家持有二、三，可以吃庄家打出的一，令流程停在响应窗口，避免自动翻牌继续推进。
	engine.Player(1).Hand = []Card{c(SuitLower, 2), c(SuitLower, 3)}
	engine.Player(2).Hand = []Card{c(SuitUpper, 9)}
	if err := engine.Discard(0, discard); err != nil {
		t.Fatalf("庄家出牌失败: %v", err)
	}
	awake := engine.WithAwake(engine.SnapshotCommon())
	if awake.ObservedHand == nil || !reflect.DeepEqual(awake.ObservedHand.Cards, []Card{remain}) {
		t.Fatalf("庄家出牌后的观察手牌 = %+v, 期望 [%v]", awake.ObservedHand, remain)
	}
}

// TestWithAwakeStopsObservingWhenFinished 结束态恢复现有全桌公示，不再额外携带观察字段。
func TestWithAwakeStopsObservingWhenFinished(t *testing.T) {
	engine := NewEngine([]string{"u0", "u1", "u2"}, DefaultRuleConfig(), 0, 7)
	if err := engine.Start(); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	closeDeclaring(t, engine)
	var hand []Card
	for _, rank := range []Rank{1, 2, 3, 4, 5, 6, 8} {
		hand = append(hand, repeat(c(SuitLower, rank), 3)...)
	}
	engine.Player(0).Hand = hand
	if err := engine.SelfDrawWin(0); err != nil {
		t.Fatalf("SelfDrawWin 失败: %v", err)
	}
	awake := engine.WithAwake(engine.SnapshotCommon())
	if awake.ObservedHand != nil {
		t.Fatalf("结束态不应再携带观察手牌: %+v", awake.ObservedHand)
	}
	for _, p := range awake.Players {
		if len(p.Hand) != p.HandCount {
			t.Fatalf("结束态座位 %d 公示手牌数 %d, 期望 %d", p.Seat, len(p.Hand), p.HandCount)
		}
	}
}

// TestSnapshotClonesMelds 锁定快照对副露做深拷贝：之后修改引擎内部数组不影响已生成的快照。
func TestSnapshotClonesMelds(t *testing.T) {
	engine := NewEngine([]string{"u0", "u1", "u2"}, DefaultRuleConfig(), 0, 7)
	if err := engine.Start(); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	engine.Player(0).Melds = []Meld{{
		Kind:  MeldPeng,
		Cards: []Card{{Suit: SuitLower, Rank: 1}, {Suit: SuitLower, Rank: 1}, {Suit: SuitLower, Rank: 1}},
	}}

	snap := engine.SnapshotFor(0)
	if len(snap.Players[0].Melds) != 1 || len(snap.Players[0].Melds[0].Cards) != 3 {
		t.Fatalf("快照副露 = %+v, 期望 1 组 3 张", snap.Players[0].Melds)
	}

	engine.Player(0).Melds[0].Cards[0] = Card{Suit: SuitUpper, Rank: 9}

	if got := snap.Players[0].Melds[0].Cards[0]; got != (Card{Suit: SuitLower, Rank: 1}) {
		t.Fatalf("快照副露被引擎内部修改污染：%+v", got)
	}
}

// TestSnapshotClonesResult 锁定快照对结算结果做深拷贝：
// 引擎在血战查叫等流程中会原地累加 Score.Deltas，快照内容必须保持不变。
func TestSnapshotClonesResult(t *testing.T) {
	engine := NewEngine([]string{"u0", "u1", "u2"}, DefaultRuleConfig(), 0, 7)
	if err := engine.Start(); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	closeDeclaring(t, engine)

	var hand []Card
	for _, rank := range []Rank{1, 2, 3, 4, 5, 6, 8} {
		for i := 0; i < 3; i++ {
			hand = append(hand, Card{Suit: SuitLower, Rank: rank})
		}
	}
	engine.Player(0).Hand = hand
	if err := engine.SelfDrawWin(0); err != nil {
		t.Fatalf("SelfDrawWin 失败: %v", err)
	}

	snap := engine.SnapshotFor(0)
	if snap.Result == nil {
		t.Fatal("结束后快照应包含结算结果")
	}
	before := append([]int(nil), snap.Result.Score.Deltas...)
	beforeTotal := append([]int(nil), snap.Result.TotalDeltas...)

	internal := engine.Result()
	for seat := range internal.Score.Deltas {
		internal.Score.Deltas[seat] += 100
	}
	for seat := range internal.TotalDeltas {
		internal.TotalDeltas[seat] += 100
	}

	for seat := range before {
		if snap.Result.Score.Deltas[seat] != before[seat] {
			t.Fatalf("座位 %d 的快照 Score.Deltas 被引擎内部修改污染：%d -> %d",
				seat, before[seat], snap.Result.Score.Deltas[seat])
		}
		if snap.Result.TotalDeltas[seat] != beforeTotal[seat] {
			t.Fatalf("座位 %d 的快照 TotalDeltas 被引擎内部修改污染：%d -> %d",
				seat, beforeTotal[seat], snap.Result.TotalDeltas[seat])
		}
	}
}
