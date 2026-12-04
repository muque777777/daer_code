package game

import "testing"

func c(suit Suit, rank Rank) Card { return Card{Suit: suit, Rank: rank} }

// repeat 生成 n 张相同的牌。
func repeat(card Card, n int) []Card {
	out := make([]Card, n)
	for i := range out {
		out[i] = card
	}
	return out
}

func TestDeckComposition(t *testing.T) {
	deck := NewDeck()
	if len(deck) != TotalCards {
		t.Fatalf("牌数 = %d, 期望 %d", len(deck), TotalCards)
	}
	red := 0
	counts := CountByFace(deck)
	for _, n := range counts {
		if n != DeckPerCard {
			t.Fatalf("每种牌面应有 %d 张，实际 %d", DeckPerCard, n)
		}
	}
	for _, card := range deck {
		if card.IsRed() {
			red++
		}
	}
	if red != 24 {
		t.Fatalf("红牌 = %d, 期望 24", red)
	}
}

func TestMeldHuTable(t *testing.T) {
	cases := []struct {
		name string
		card Card
		want [4]int // peng, kan, zhao, long
	}{
		{"黑小一", c(SuitLower, 1), [4]int{1, 3, 6, 9}},
		{"黑大三", c(SuitUpper, 3), [4]int{3, 6, 9, 12}},
		{"红小七", c(SuitLower, 7), [4]int{6, 9, 12, 15}},
		{"红大拾", c(SuitUpper, 10), [4]int{9, 12, 15, 18}},
	}
	kinds := []MeldKind{MeldPeng, MeldKan, MeldZhao, MeldLong}
	for _, tc := range cases {
		for i, k := range kinds {
			if got := meldHu(k, tc.card); got != tc.want[i] {
				t.Errorf("%s %v 胡数 = %d, 期望 %d", tc.name, k, got, tc.want[i])
			}
		}
	}
}

func TestRunHu(t *testing.T) {
	cases := []struct {
		cards []Card
		want  int
	}{
		{[]Card{c(SuitLower, 1), c(SuitLower, 2), c(SuitLower, 3)}, 3},
		{[]Card{c(SuitUpper, 1), c(SuitUpper, 2), c(SuitUpper, 3)}, 6},
		{[]Card{c(SuitLower, 2), c(SuitLower, 7), c(SuitLower, 10)}, 6},
		{[]Card{c(SuitUpper, 2), c(SuitUpper, 7), c(SuitUpper, 10)}, 9},
		{[]Card{c(SuitLower, 4), c(SuitLower, 5), c(SuitLower, 6)}, 3},
		{[]Card{c(SuitUpper, 4), c(SuitUpper, 5), c(SuitUpper, 6)}, 6},
		{[]Card{c(SuitLower, 7), c(SuitLower, 8), c(SuitLower, 9)}, 3},
	}
	for _, tc := range cases {
		if got := runHu(tc.cards); got != tc.want {
			t.Errorf("%v 胡数 = %d, 期望 %d", tc.cards, got, tc.want)
		}
	}
}

func TestIsRun(t *testing.T) {
	if !isRun([]Card{c(SuitLower, 2), c(SuitLower, 7), c(SuitLower, 10)}) {
		t.Error("二七十应成列")
	}
	if !isRun([]Card{c(SuitUpper, 7), c(SuitUpper, 8), c(SuitUpper, 9)}) {
		t.Error("七八九应成列")
	}
	if isRun([]Card{c(SuitLower, 1), c(SuitUpper, 2), c(SuitLower, 3)}) {
		t.Error("大小写不统一不应成相连列")
	}
	if isRun([]Card{c(SuitLower, 1), c(SuitLower, 2), c(SuitLower, 4)}) {
		t.Error("不相连不应成列")
	}
}

func TestIsSameRankChi(t *testing.T) {
	if !isSameRankChi([]Card{c(SuitLower, 5), c(SuitLower, 5), c(SuitUpper, 5)}) {
		t.Error("小小大应作为同点吃")
	}
	if !isSameRankChi([]Card{c(SuitLower, 5), c(SuitUpper, 5), c(SuitUpper, 5)}) {
		t.Error("小大大应作为同点吃")
	}
	if isSameRankChi([]Card{c(SuitLower, 5), c(SuitLower, 5), c(SuitLower, 5)}) {
		t.Error("大小写全同属碰/坎，不应算吃")
	}
	if isSameRankChi([]Card{c(SuitLower, 5), c(SuitLower, 5), c(SuitUpper, 6)}) {
		t.Error("点数不同不应算同点吃")
	}
}

func TestAnalyzeHandWinning(t *testing.T) {
	// 7 个坎：2、3、4、5、6、8、9（小写），胡数 9+3*6 = 27。
	var hand []Card
	for _, r := range []Rank{2, 3, 4, 5, 6, 8, 9} {
		hand = append(hand, repeat(c(SuitLower, r), 3)...)
	}
	ok, hu := AnalyzeHand(hand, nil)
	if !ok {
		t.Fatal("应能胡牌")
	}
	if hu != 27 {
		t.Fatalf("胡数 = %d, 期望 27", hu)
	}
	if ok, _ := CanWin(hand, nil); !ok {
		t.Fatal("27 胡应满足胡牌条件")
	}
}

func TestAnalyzeHandNotWinning(t *testing.T) {
	// 6 个坎 + 三张无法成列的单牌（7、9、10 缺 8），无法凑成 7 列。
	var hand []Card
	for _, r := range []Rank{1, 2, 3, 4, 5, 6} {
		hand = append(hand, repeat(c(SuitLower, r), 3)...)
	}
	hand = append(hand, c(SuitLower, 7), c(SuitLower, 9), c(SuitLower, 10))
	if ok, _ := AnalyzeHand(hand, nil); ok {
		t.Fatal("含无法成列的单牌不应胡牌")
	}
}

func TestAnalyzeHandWithRuns(t *testing.T) {
	// 4 个不与其他列共享牌面的坎 + 小一二三 + 大壹贰叁 + 大贰柒拾。
	var hand []Card
	for _, r := range []Rank{4, 5, 8, 9} {
		hand = append(hand, repeat(c(SuitLower, r), 3)...)
	}
	hand = append(hand, c(SuitLower, 1), c(SuitLower, 2), c(SuitLower, 3))
	hand = append(hand, c(SuitUpper, 1), c(SuitUpper, 2), c(SuitUpper, 3))
	hand = append(hand, c(SuitUpper, 2), c(SuitUpper, 7), c(SuitUpper, 10))
	ok, hu := AnalyzeHand(hand, nil)
	if !ok {
		t.Fatal("应能胡牌")
	}
	// 4 个黑小坎各 3 胡，三个列分别 3、6、9 胡，合计 30。
	if hu != 30 {
		t.Fatalf("胡数 = %d, 期望 30", hu)
	}
}

func TestAnalyzeHandWithMelds(t *testing.T) {
	// 已碰 3 张 2，剩余需 6 个坎。
	melds := []Meld{{Kind: MeldPeng, Cards: repeat(c(SuitLower, 2), 3)}}
	var hand []Card
	for _, r := range []Rank{3, 4, 5, 6, 8, 9} {
		hand = append(hand, repeat(c(SuitLower, r), 3)...)
	}
	ok, hu := AnalyzeHand(hand, melds)
	if !ok {
		t.Fatal("应能胡牌")
	}
	// 碰2=6；6 个坎 = 3*6=18；合计 24。
	if hu != 24 {
		t.Fatalf("胡数 = %d, 期望 24", hu)
	}
}

func TestComputeFan(t *testing.T) {
	cfg := DefaultRuleConfig() // 恰 2 / 乱 2，自摸翻倍
	if fan, qia, _ := ComputeFan(cfg, 20, false); fan != 2 || !qia {
		t.Fatalf("整胡番数 = %d qia=%v, 期望 2 true", fan, qia)
	}
	if fan, _, luan := ComputeFan(cfg, 0, false); fan != 2 || !luan {
		t.Fatalf("乱胡番数 = %d", fan)
	}
	if fan, _, _ := ComputeFan(cfg, 20, true); fan != 3 {
		t.Fatalf("自摸整胡番数 = %d, 期望 3", fan)
	}
	if fan, _, _ := ComputeFan(cfg, 15, false); fan != 0 {
		t.Fatalf("普通胡番数 = %d, 期望 0", fan)
	}
}

func TestHuTier(t *testing.T) {
	// 手册档位：10-15 小、16-20 中、21-25 大、26-30 甲台、31-35 双甲台、
	// 36-40 三甲台、41-45 四甲台、46 起五甲台；10 以下不显示档位。
	cases := []struct {
		hu   int
		want string
	}{
		{-1, ""}, {0, ""}, {9, ""},
		{10, "小"}, {15, "小"},
		{16, "中"}, {20, "中"},
		{21, "大"}, {25, "大"},
		{26, "甲台"}, {30, "甲台"},
		{31, "双甲台"}, {35, "双甲台"},
		{36, "三甲台"}, {40, "三甲台"},
		{41, "四甲台"}, {45, "四甲台"},
		{46, "五甲台"}, {50, "五甲台"},
		{51, "五甲台"}, {99, "五甲台"},
	}
	for _, tc := range cases {
		if got := HuTier(tc.hu); got != tc.want {
			t.Errorf("HuTier(%d) = %q, 期望 %q", tc.hu, got, tc.want)
		}
	}
}

func TestComputeScoreSelfDraw(t *testing.T) {
	cfg := RuleConfig{BaseMode: BaseModeAdd, BaseScore: 4, Cap: 96, QiaLuan: QiaLuanDefault, SelfDrawDouble: true}
	res := ComputeScore(ScoreInput{
		Config:      cfg,
		HuShu:       20,
		WinnerSeat:  1,
		WinType:     WinSelfDraw,
		PlayerCount: 3,
		DealerSeat:  0,
	})
	// fan=3 -> points=32，自摸各付 32；加底再从庄家扣 4。
	if res.Points != 32 {
		t.Fatalf("单家应付 = %d, 期望 32", res.Points)
	}
	want := []int{-36, 68, -32}
	for i, w := range want {
		if res.Deltas[i] != w {
			t.Fatalf("座位 %d 得分 = %d, 期望 %d", i, res.Deltas[i], w)
		}
	}
}

func TestComputeScoreCap(t *testing.T) {
	cfg := RuleConfig{BaseMode: BaseModeAdd, BaseScore: 5, Cap: 48, QiaLuan: QiaLuan810, SelfDrawDouble: true}
	res := ComputeScore(ScoreInput{
		Config:      cfg,
		HuShu:       20, // 恰 8 + 自摸 1 = 9 番 -> 5*512 远超封顶
		WinnerSeat:  1,
		WinType:     WinSelfDraw,
		PlayerCount: 3,
		DealerSeat:  0,
	})
	if res.Points != 48 {
		t.Fatalf("封顶后应付 = %d, 期望 48", res.Points)
	}
}

func TestComputeScoreDiscardPayAll(t *testing.T) {
	cfg := RuleConfig{BaseMode: BaseModePlain, BaseScore: 3, Cap: 256, QiaLuan: QiaLuanDefault, DiscardPayAll: true}
	res := ComputeScore(ScoreInput{
		Config:        cfg,
		HuShu:         10,
		WinnerSeat:    0,
		DiscarderSeat: 2,
		WinType:       WinDiscard,
		PlayerCount:   3,
		DealerSeat:    0,
	})
	// fan=2 -> points=12；点炮包赔付 2 份 = 24。
	if res.Points != 12 {
		t.Fatalf("单份 = %d, 期望 12", res.Points)
	}
	if res.Deltas[2] != -24 || res.Deltas[0] != 24 {
		t.Fatalf("包赔结算错误: %v", res.Deltas)
	}
}

func TestEvaluateSpecialFans(t *testing.T) {
	blackQuad := Meld{Kind: MeldLong, Cards: repeat(c(SuitLower, 1), 4)}
	redPeng := Meld{Kind: MeldPeng, Cards: repeat(c(SuitLower, 2), 3)}
	plainRun := Meld{Kind: MeldChi, Cards: []Card{c(SuitLower, 4), c(SuitLower, 5), c(SuitLower, 6)}}
	mixedCards := []Card{c(SuitLower, 1), c(SuitLower, 2), c(SuitUpper, 3)}
	cases := []struct {
		name string
		play SpecialPlay
		in   ScoreInput
		fan  int
		tag  string
	}{
		{"归", SpecialGui, ScoreInput{Cards: mixedCards, Groups: []Meld{blackQuad}}, 2, "gui"},
		{"圈", SpecialCircle, ScoreInput{Cards: mixedCards, Groups: []Meld{redPeng, plainRun}, CircleCard: c(SuitLower, 2)}, 2, "circle"},
		{"空中飞", SpecialAirFly, ScoreInput{Cards: mixedCards, SpecialWin: SpecialWinAirFly}, 2, "air_fly"},
		{"黑摆", SpecialBlackOpening, ScoreInput{Cards: []Card{c(SuitLower, 1)}, SpecialWin: SpecialWinBlackOpening, BaoType: "天爆"}, 16, "black_opening"},
		{"地爆", SpecialGui, ScoreInput{Cards: mixedCards, BaoType: "地爆"}, 2, "地爆"},
		{"顶爆", SpecialGui, ScoreInput{Cards: mixedCards, BaoType: "顶爆"}, 2, "顶爆"},
		{"昆归", SpecialKunGui, ScoreInput{Cards: []Card{c(SuitLower, 1)}, Groups: []Meld{blackQuad}}, 14, "kun_gui"},
		{"红底续翻", SpecialRedBottom, ScoreInput{Cards: mixedCards, Groups: []Meld{redPeng, plainRun}, BottomCard: c(SuitLower, 2)}, 2, "red_bottom_follow"},
		{"堂底归", SpecialHallBottomGui, ScoreInput{Cards: mixedCards, Groups: []Meld{{Kind: MeldLong, Cards: repeat(c(SuitLower, 2), 4)}, plainRun}, BottomCard: c(SuitLower, 2)}, 2, "hall_bottom_gui"},
		{"二维码", SpecialQRCode, ScoreInput{Cards: []Card{c(SuitLower, 1), c(SuitUpper, 10), c(SuitUpper, 3)}}, 4, "qr_code"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := RuleConfig{BaseMode: BaseModePlain, BaseScore: 2, Cap: 256, QiaLuan: QiaLuanDefault, SpecialPlays: []SpecialPlay{tc.play}}
			in := tc.in
			in.Config = cfg
			in.HuShu = 15
			in.PlayerCount = 3
			fan, _, _, patterns, _ := EvaluateFan(in)
			if fan != tc.fan || !containsString(patterns, tc.tag) {
				t.Fatalf("fan=%d patterns=%v, 期望 fan=%d 且含 %s", fan, patterns, tc.fan, tc.tag)
			}
		})
	}
}

func TestRedCircleAndKunHu(t *testing.T) {
	cfg := DefaultRuleConfig()
	cfg.SpecialPlays = []SpecialPlay{SpecialCircle}
	var cards []Card
	for i := 0; i < 10; i++ {
		cards = append(cards, c(SuitLower, 2))
	}
	groups := []Meld{
		{Kind: MeldPeng, Cards: repeat(c(SuitLower, 2), 3)},
		{Kind: MeldChi, Cards: []Card{c(SuitUpper, 2), c(SuitUpper, 7), c(SuitUpper, 10)}},
	}
	fan, _, _, patterns, red := EvaluateFan(ScoreInput{Config: cfg, HuShu: 15, Cards: cards, Groups: groups, CircleCard: c(SuitLower, 2)})
	// 红胡 2 + 圈 2 + 红圈 2 + 坤胡 4 = 10。
	if red != 10 || fan != 10 || !containsString(patterns, "red_circle") || !containsString(patterns, "kun_hu") {
		t.Fatalf("red=%d fan=%d patterns=%v", red, fan, patterns)
	}
}

func TestFullRuleConfig(t *testing.T) {
	cfg := FullRuleConfig()
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	for play := SpecialThreeLongFourKan; play <= SpecialBloodBattle; play++ {
		if !cfg.Enabled(play) {
			t.Fatalf("全玩法配置缺少 %d", play)
		}
	}
	cfg.Cap = 280
	cfg.BaseScore = 7
	if err := cfg.Validate(); err != nil {
		t.Fatalf("兴文 7 底 280 封顶应合法: %v", err)
	}
}
