package game

import "testing"

// TestComputeAwakeSettlementHu 覆盖兴文四人房醒家胡牌结算：由胡牌者支付一份，翻数同赢家。
func TestComputeAwakeSettlementHu(t *testing.T) {
	cases := []struct {
		name       string
		baseScore  int
		cap        int
		winnerFan  int
		wantBase   int
		wantPoints int
	}{
		{"2/3/4 自摸红胡 ×4", 2, 80, 4, 1, 4},
		{"5/6/7 无番 ×1", 5, 140, 0, 2, 2},
		{"10/15/20 ×4", 10, 400, 4, 5, 20},
		{"封顶截断", 2, 80, 256, 1, 80},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := RuleConfig{Region: RegionXingwen, BaseScore: tc.baseScore, Cap: tc.cap}
			res := &RoundResult{Reason: "hu", WinnerSeat: 1, Score: ScoreResult{Fan: tc.winnerFan}}
			awake := ComputeAwakeSettlement(cfg, res, 2, []int{0, 1, 3})
			if awake == nil {
				t.Fatal("应产生醒家结算")
			}
			if awake.Seat != 2 || awake.Base != tc.wantBase || awake.Points != tc.wantPoints || awake.Total != tc.wantPoints {
				t.Fatalf("醒家结算错误: %+v", awake)
			}
			if len(awake.Payers) != 1 || awake.Payers[0] != 1 {
				t.Fatalf("胡牌时仅胡牌者支付: %+v", awake.Payers)
			}
		})
	}
}

// TestComputeAwakeSettlementDraw 覆盖兴文四人房荒庄醒家结算：大胡底分，三名上桌者各付一份。
func TestComputeAwakeSettlementDraw(t *testing.T) {
	redBottom := c(SuitLower, 2)
	blackBottom := c(SuitLower, 1)
	cases := []struct {
		name        string
		baseScore   int
		cap         int
		plays       []SpecialPlay
		bottom      Card
		wantPoints  int
		wantReasons []string
	}{
		{"2/3/4 无翻倍", 2, 80, nil, redBottom, 4, nil},
		{"5/6/7 无翻倍", 5, 140, nil, redBottom, 7, nil},
		{"10/15/20 无翻倍", 10, 400, nil, redBottom, 20, nil},
		{"无限归 ×2", 2, 80, []SpecialPlay{SpecialInfinityGui}, blackBottom, 8, []string{"unlimited_gui"}},
		{"红底且底牌为红 ×2", 2, 80, []SpecialPlay{SpecialRedBottom}, redBottom, 8, []string{"red_bottom"}},
		{"红底但底牌为黑不翻", 2, 80, []SpecialPlay{SpecialRedBottom}, blackBottom, 4, nil},
		{"无限归与红底叠乘 ×4", 2, 80, []SpecialPlay{SpecialInfinityGui, SpecialRedBottom}, redBottom, 16, []string{"unlimited_gui", "red_bottom"}},
		{"普通归不触发荒庄翻倍", 2, 80, []SpecialPlay{SpecialGui}, redBottom, 4, nil},
		{"荒庄封顶截断", 10, 20, []SpecialPlay{SpecialInfinityGui, SpecialRedBottom}, redBottom, 20, []string{"unlimited_gui", "red_bottom"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := RuleConfig{Region: RegionXingwen, BaseScore: tc.baseScore, Cap: tc.cap, SpecialPlays: tc.plays}
			res := &RoundResult{Reason: "draw", WinnerSeat: -1, Score: ScoreResult{BottomCard: tc.bottom}}
			awake := ComputeAwakeSettlement(cfg, res, 2, []int{0, 1, 3})
			if awake == nil {
				t.Fatal("应产生醒家结算")
			}
			if awake.Points != tc.wantPoints || awake.Total != tc.wantPoints*3 {
				t.Fatalf("醒家荒庄结算错误: %+v", awake)
			}
			if len(awake.Payers) != 3 {
				t.Fatalf("荒庄应由三名上桌者各付一份: %+v", awake.Payers)
			}
			if len(awake.Reasons) != len(tc.wantReasons) {
				t.Fatalf("翻倍原因 = %v, 期望 %v", awake.Reasons, tc.wantReasons)
			}
			for i := range tc.wantReasons {
				if awake.Reasons[i] != tc.wantReasons[i] {
					t.Fatalf("翻倍原因 = %v, 期望 %v", awake.Reasons, tc.wantReasons)
				}
			}
		})
	}
}

// TestComputeAwakeSettlementOnlyXingwen 泸州与非四人房不产生醒家结算。
func TestComputeAwakeSettlementOnlyXingwen(t *testing.T) {
	res := &RoundResult{Reason: "hu", WinnerSeat: 0, Score: ScoreResult{Fan: 2}}
	luzhou := RuleConfig{Region: RegionLuzhou, BaseMode: BaseModePlain, BaseScore: 2, Cap: 32}
	if got := ComputeAwakeSettlement(luzhou, res, 2, []int{0, 1, 3}); got != nil {
		t.Fatalf("泸州不应产生醒家结算: %+v", got)
	}
}
