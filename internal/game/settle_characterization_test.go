package game

import (
	"reflect"
	"testing"
)

// TestComputeScoreCharacterization 锁定 ComputeScore 的现有分支行为（含 golden 数值）。
func TestComputeScoreCharacterization(t *testing.T) {
	payAllCfg := DefaultRuleConfig()
	payAllCfg.DiscardPayAll = true

	capCfg := DefaultRuleConfig()
	capCfg.QiaLuan = QiaLuan810
	capCfg.SelfDrawDouble = false

	red := []Card{c(SuitLower, 2)}

	cases := []struct {
		name       string
		in         ScoreInput
		wantFan    int
		wantPoints int
		wantDeltas []int
		wantQia    bool
		wantLuan   bool
		wantTier   string
		wantPats   []string
	}{
		{
			name: "自摸",
			in: ScoreInput{
				Config: DefaultRuleConfig(), HuShu: 15, WinnerSeat: 0, DiscarderSeat: -1,
				WinType: WinSelfDraw, PlayerCount: 3, DealerSeat: 0, Cards: red,
			},
			wantFan: 1, wantPoints: 8, wantDeltas: []int{16, -8, -8},
			wantTier: "小", wantPats: []string{"self_draw"},
		},
		{
			name: "点炮恰胡",
			in: ScoreInput{
				Config: DefaultRuleConfig(), HuShu: 20, WinnerSeat: 0, DiscarderSeat: 1,
				WinType: WinDiscard, PlayerCount: 3, DealerSeat: 0, Cards: red,
			},
			wantFan: 2, wantPoints: 20, wantDeltas: []int{20, -20, 0},
			wantQia: true, wantTier: "中", wantPats: []string{"qia_hu"},
		},
		{
			name: "包赔",
			in: ScoreInput{
				Config: payAllCfg, HuShu: 20, WinnerSeat: 0, DiscarderSeat: 1,
				WinType: WinDiscard, PlayerCount: 3, DealerSeat: 0, Cards: red,
			},
			wantFan: 2, wantPoints: 20, wantDeltas: []int{40, -40, 0},
			wantQia: true, wantTier: "中", wantPats: []string{"qia_hu"},
		},
		{
			name: "封顶",
			in: ScoreInput{
				Config: capCfg, HuShu: 20, WinnerSeat: 0, DiscarderSeat: 1,
				WinType: WinDiscard, PlayerCount: 3, DealerSeat: 0, Cards: red,
			},
			wantFan: 8, wantPoints: 96, wantDeltas: []int{96, -96, 0},
			wantQia: true, wantTier: "中", wantPats: []string{"qia_hu"},
		},
		{
			name: "乱胡",
			in: ScoreInput{
				Config: DefaultRuleConfig(), HuShu: 0, WinnerSeat: 0, DiscarderSeat: 2,
				WinType: WinDiscard, PlayerCount: 3, DealerSeat: 0, Cards: red,
			},
			wantFan: 2, wantPoints: 16, wantDeltas: []int{16, 0, -16},
			wantLuan: true, wantTier: "", wantPats: []string{"luan_hu"},
		},
		{
			name: "加底",
			in: ScoreInput{
				Config: DefaultRuleConfig(), HuShu: 20, WinnerSeat: 0, DiscarderSeat: 1,
				WinType: WinDiscard, PlayerCount: 3, DealerSeat: 2, Cards: red,
			},
			wantFan: 2, wantPoints: 20, wantDeltas: []int{25, -20, -5},
			wantQia: true, wantTier: "中", wantPats: []string{"qia_hu"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ComputeScore(tc.in)
			if got.Fan != tc.wantFan {
				t.Fatalf("Fan = %d, 期望 %d", got.Fan, tc.wantFan)
			}
			if got.Points != tc.wantPoints {
				t.Fatalf("Points = %d, 期望 %d", got.Points, tc.wantPoints)
			}
			if !reflect.DeepEqual(got.Deltas, tc.wantDeltas) {
				t.Fatalf("Deltas = %v, 期望 %v", got.Deltas, tc.wantDeltas)
			}
			if !reflect.DeepEqual(got.Patterns, tc.wantPats) {
				t.Fatalf("Patterns = %v, 期望 %v", got.Patterns, tc.wantPats)
			}
			if got.QiaHu != tc.wantQia || got.LuanHu != tc.wantLuan {
				t.Fatalf("恰/乱 = (%v, %v), 期望 (%v, %v)",
					got.QiaHu, got.LuanHu, tc.wantQia, tc.wantLuan)
			}
			if got.Tier != tc.wantTier {
				t.Fatalf("Tier = %q, 期望 %q", got.Tier, tc.wantTier)
			}
			sum := 0
			for _, delta := range got.Deltas {
				sum += delta
			}
			if sum != 0 {
				t.Fatalf("三家净得分之和 = %d, 期望 0", sum)
			}
		})
	}
}

// TestCheckReadyScoresCharacterization 锁定黄庄查叫的支付金额与下叫座位。
func TestCheckReadyScoresCharacterization(t *testing.T) {
	// 20 张：小写 1~6 各一坎，外加一对小八；唯一听口为小八（7 坎）。
	tingHand := func() []Card {
		var hand []Card
		for _, rank := range []Rank{1, 2, 3, 4, 5, 6} {
			hand = append(hand, analysisRepeat(analysisCard(SuitLower, rank), 3)...)
		}
		return append(hand, analysisRepeat(analysisCard(SuitLower, 8), 2)...)
	}
	// 20 张：小写 1~5 各四张，任何补牌都超过三张同面，必然无法成型。
	notTingHand := func() []Card {
		var hand []Card
		for _, rank := range []Rank{1, 2, 3, 4, 5} {
			hand = append(hand, analysisRepeat(analysisCard(SuitLower, rank), 4)...)
		}
		return hand
	}

	cases := []struct {
		name       string
		hands      [3][]Card
		wantDeltas []int
		wantTing   []int
	}{
		{
			name: "一家下叫查双",
			// 下叫牌型为 6 个黑坎 + 碰小八，每列均有胡息，昆胡 +4 番，故单家赔付封顶 96。
			hands:      [3][]Card{tingHand(), notTingHand(), notTingHand()},
			wantDeltas: []int{192, -96, -96},
			wantTing:   []int{0},
		},
		{
			name:       "无人下叫",
			hands:      [3][]Card{notTingHand(), notTingHand(), notTingHand()},
			wantDeltas: []int{0, 0, 0},
			wantTing:   nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := NewEngine([]string{"u0", "u1", "u2"}, DefaultRuleConfig(), 0, 1)
			e.turn.phase = PhasePlaying
			e.settle.bottomCard = c(SuitLower, 9)
			e.settle.circleCard = c(SuitLower, 9)
			for seat, hand := range tc.hands {
				e.players[seat].Hand = hand
			}

			deltas, ting := e.checkReadyScores()
			if !reflect.DeepEqual(deltas, tc.wantDeltas) {
				t.Fatalf("Deltas = %v, 期望 %v", deltas, tc.wantDeltas)
			}
			if !reflect.DeepEqual(ting, tc.wantTing) {
				t.Fatalf("下叫座位 = %v, 期望 %v", ting, tc.wantTing)
			}
			sum := 0
			for _, delta := range deltas {
				sum += delta
			}
			if sum != 0 {
				t.Fatalf("三家净得分之和 = %d, 期望 0", sum)
			}
		})
	}
}
