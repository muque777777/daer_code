package game

import "testing"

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
