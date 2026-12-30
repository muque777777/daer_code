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
		{"黑小一", c(SuitLower, 1), [4]int{1, 6, 9, 12}},
		{"黑大三", c(SuitUpper, 3), [4]int{3, 9, 12, 15}},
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
		{[]Card{c(SuitLower, 4), c(SuitLower, 5), c(SuitLower, 6)}, 0},
		{[]Card{c(SuitUpper, 4), c(SuitUpper, 5), c(SuitUpper, 6)}, 0},
		{[]Card{c(SuitLower, 7), c(SuitLower, 8), c(SuitLower, 9)}, 0},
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
	if !isRun([]Card{c(SuitLower, 1), c(SuitLower, 2), c(SuitLower, 3)}) {
		t.Error("一二三应成列")
	}
	if !isRun([]Card{c(SuitUpper, 1), c(SuitUpper, 2), c(SuitUpper, 3)}) {
		t.Error("壹贰叁应成列")
	}
	if !isRun([]Card{c(SuitUpper, 7), c(SuitUpper, 8), c(SuitUpper, 9)}) {
		t.Error("大七八九应成列")
	}
	if !isRun([]Card{c(SuitLower, 4), c(SuitLower, 5), c(SuitLower, 6)}) {
		t.Error("小四五六应成列")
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
	// 7 个坎：2、3、4、5、6、8、9（小写），2 为红坎 9，其余 6 个黑坎各 6，共 45。
	var hand []Card
	for _, r := range []Rank{2, 3, 4, 5, 6, 8, 9} {
		hand = append(hand, repeat(c(SuitLower, r), 3)...)
	}
	ok, hu := AnalyzeHand(hand, nil)
	if !ok {
		t.Fatal("应能胡牌")
	}
	if hu != 45 {
		t.Fatalf("胡数 = %d, 期望 45", hu)
	}
	if ok, _ := CanWin(hand, nil); !ok {
		t.Fatal("45 胡应满足胡牌条件")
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
	// 4 个黑小坎各 6 胡，三个列分别 3、6、9 胡，合计 42。
	if hu != 42 {
		t.Fatalf("胡数 = %d, 期望 42", hu)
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
	// 碰2=6；6 个黑坎各 6，合计 42。
	if hu != 42 {
		t.Fatalf("胡数 = %d, 期望 42", hu)
	}
}

func TestComputeFan(t *testing.T) {
	cfg := DefaultRuleConfig() // 默认自摸翻倍；恰/乱只作标记，不直接计倍
	if fan, qia, _ := ComputeFan(cfg, 20, false); fan != 0 || !qia {
		t.Fatalf("整胡倍数 = %d qia=%v, 期望 0 true", fan, qia)
	}
	if fan, _, luan := ComputeFan(cfg, 0, false); fan != 0 || !luan {
		t.Fatalf("乱胡倍数 = %d", fan)
	}
	if fan, _, _ := ComputeFan(cfg, 20, true); fan != 2 {
		t.Fatalf("自摸整胡倍数 = %d, 期望 2", fan)
	}
	if fan, _, _ := ComputeFan(cfg, 15, false); fan != 0 {
		t.Fatalf("普通胡倍数 = %d, 期望 0", fan)
	}
	xingwen := cfg
	xingwen.Region = RegionXingwen
	xingwen.BaseScore = 2
	xingwen.Cap = 80
	xingwen.SpecialPlays = []SpecialPlay{SpecialWholeHuDouble}
	if fan, _, _ := ComputeFan(xingwen, 20, false); fan != 2 {
		t.Fatalf("兴文整胡翻倍应为 ×2，实际 %d", fan)
	}
	if fan, _, _ := ComputeFan(xingwen, 25, false); fan != 0 {
		t.Fatalf("非整胡不应触发整胡翻倍，实际 %d", fan)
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
		if got := TierLabel(RegionXingwen, tc.hu); got != tc.want {
			t.Errorf("TierLabel(Xingwen, %d) = %q, 期望 %q", tc.hu, got, tc.want)
		}
	}
}

func TestEffectiveBase(t *testing.T) {
	luzhou := DefaultRuleConfig()
	luzhou.BaseMode = BaseModeAdd
	luzhou.BaseScore = 3
	luzhou.Cap = 48
	plain := DefaultRuleConfig()
	xingwen := DefaultRuleConfig()
	xingwen.Region = RegionXingwen
	xingwen.BaseScore = 5
	xingwen.Cap = 140
	xingwenHigh := DefaultRuleConfig()
	xingwenHigh.Region = RegionXingwen
	xingwenHigh.BaseScore = 10
	xingwenHigh.Cap = 400
	cases := []struct {
		name string
		cfg  RuleConfig
		hu   int
		want int
	}{
		{"泸州梗10", luzhou, 10, 3},
		{"泸州10多胡", luzhou, 15, 3},
		{"泸州梗20", luzhou, 20, 4},
		{"泸州20多胡", luzhou, 29, 4},
		{"泸州梗30", luzhou, 30, 5},
		{"泸州梗40", luzhou, 40, 6},
		{"泸州无胡默认同20多", luzhou, 0, 4},
		{"泸州不加底10多胡", plain, 10, 2},
		{"泸州不加底20多胡", plain, 20, 3},
		{"泸州不加底30多胡", plain, 30, 4},
		{"泸州不加底40多胡", plain, 40, 5},
		{"泸州不加底无胡同20多", plain, 0, 3},
		{"兴文小", xingwen, 10, 5},
		{"兴文中", xingwen, 16, 6},
		{"兴文大", xingwen, 21, 7},
		{"兴文五甲台", xingwen, 46, 12},
		{"兴文10/15/20小", xingwenHigh, 10, 10},
		{"兴文10/15/20中", xingwenHigh, 16, 15},
		{"兴文无胡按中档", xingwenHigh, 0, 15},
	}
	for _, tc := range cases {
		if got := EffectiveBase(tc.cfg, tc.hu); got != tc.want {
			t.Errorf("%s: EffectiveBase(%+v, %d) = %d, 期望 %d", tc.name, tc.cfg, tc.hu, got, tc.want)
		}
	}
	// 恰乱只影响梗胡与无胡底分。
	luzhou.QiaLuan = QiaLuan56
	if got := EffectiveBase(luzhou, 20); got != 5 {
		t.Errorf("恰五乱六梗20 = %d, 期望 5", got)
	}
	if got := EffectiveBase(luzhou, 25); got != 4 {
		t.Errorf("恰五乱六非梗胡应走常规档 = %d, 期望 4", got)
	}
	if got := EffectiveBase(luzhou, 0); got != 6 {
		t.Errorf("恰五乱六无胡 = %d, 期望 6", got)
	}
	// 旧配置的底分起始值统一归一到模式阶梯：加底 3、不加底 2。
	legacyAdd := RuleConfig{BaseMode: BaseModeAdd, BaseScore: 5, Cap: 48, QiaLuan: QiaLuanDefault}
	if err := legacyAdd.Validate(); err != nil || legacyAdd.BaseScore != 3 {
		t.Errorf("加底旧配置应归一为 3: score=%d err=%v", legacyAdd.BaseScore, err)
	}
	legacyPlain := RuleConfig{BaseMode: BaseModePlain, BaseScore: 4, Cap: 32, QiaLuan: QiaLuanDefault}
	if err := legacyPlain.Validate(); err != nil || legacyPlain.BaseScore != 2 {
		t.Errorf("不加底旧配置应归一为 2: score=%d err=%v", legacyPlain.BaseScore, err)
	}
}

func TestNoSelfDrawFanOnDealerOpeningDraw(t *testing.T) {
	in := ScoreInput{Config: DefaultRuleConfig(), HuShu: 15, WinnerSeat: 0, WinType: WinSelfDraw, PlayerCount: 3, DealerSeat: 0}
	normal := ComputeScore(in)
	in.NoSelfDrawFan = true
	opening := ComputeScore(in)
	if normal.Fan != 2 || opening.Fan != 0 {
		t.Fatalf("庄家未爆牌起手第 21 张自摸不计自摸倍数: normal=%d opening=%d", normal.Fan, opening.Fan)
	}
	for _, p := range opening.Patterns {
		if p == "self_draw" {
			t.Fatal("庄家起手第 21 张自摸不应记录自摸名堂")
		}
	}
}

func TestComputeScoreSelfDraw(t *testing.T) {
	cfg := RuleConfig{BaseMode: BaseModeAdd, BaseScore: 3, Cap: 96, QiaLuan: QiaLuanDefault, SelfDrawDouble: true}
	res := ComputeScore(ScoreInput{
		Config:      cfg,
		HuShu:       20,
		WinnerSeat:  1,
		WinType:     WinSelfDraw,
		PlayerCount: 3,
		DealerSeat:  0,
	})
	// 加底 20 段底分 4；自摸 ×2 -> points=8；加底不改变支付逻辑。
	if res.Points != 8 {
		t.Fatalf("单家应付 = %d, 期望 8", res.Points)
	}
	want := []int{-8, 16, -8}
	for i, w := range want {
		if res.Deltas[i] != w {
			t.Fatalf("座位 %d 得分 = %d, 期望 %d", i, res.Deltas[i], w)
		}
	}
}

func TestComputeScoreCap(t *testing.T) {
	cfg := RuleConfig{
		BaseMode: BaseModeAdd, BaseScore: 3, Cap: 48, QiaLuan: QiaLuan810,
		SelfDrawDouble: true, SpecialPlays: []SpecialPlay{SpecialGui},
	}
	res := ComputeScore(ScoreInput{
		Config:      cfg,
		HuShu:       20,
		WinnerSeat:  1,
		WinType:     WinSelfDraw,
		PlayerCount: 3,
		DealerSeat:  0,
		QuadCount:   4, // 4 个招/垅 -> 归 ×16
	})
	if res.Points != 48 {
		t.Fatalf("封顶后应付 = %d, 期望 48", res.Points)
	}
}

func TestComputeScoreDiscardPayAll(t *testing.T) {
	cfg := RuleConfig{BaseMode: BaseModePlain, BaseScore: 2, Cap: 256, QiaLuan: QiaLuanDefault, DiscardPayAll: true}
	res := ComputeScore(ScoreInput{
		Config:        cfg,
		HuShu:         10,
		WinnerSeat:    0,
		DiscarderSeat: 2,
		WinType:       WinDiscard,
		PlayerCount:   3,
		DealerSeat:    0,
	})
	// 无自摸、无恰乱番，不加底 10 段底分 2、0 番 -> 单份 2；点炮包赔 2 份 = 4。
	if res.Points != 2 {
		t.Fatalf("单份 = %d, 期望 2", res.Points)
	}
	if res.Deltas[2] != -4 || res.Deltas[0] != 4 {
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
		{"天胡", SpecialGui, ScoreInput{Cards: mixedCards, TianHu: true}, 2, "tian_hu"},
		{"地胡", SpecialGui, ScoreInput{Cards: mixedCards, DiHu: true}, 2, "di_hu"},
		{"水上漂", SpecialAirFly, ScoreInput{Cards: mixedCards, WaterDrift: true}, 2, "water_drift"},
		{"海底捞", SpecialAirFly, ScoreInput{Cards: mixedCards, SeaBottom: true}, 2, "sea_bottom"},
		{"海底炮", SpecialAirFly, ScoreInput{Cards: mixedCards, SeaBottomPao: true}, 2, "sea_bottom_pao"},
		{"归与昆胡", SpecialGui, ScoreInput{Cards: mixedCards, Groups: []Meld{blackQuad}}, 4, "gui"},
		{"圈", SpecialCircle, ScoreInput{Cards: mixedCards, Groups: []Meld{redPeng, plainRun}, CircleCard: c(SuitLower, 2)}, 2, "circle"},
		{"空中飞", SpecialAirFly, ScoreInput{Cards: mixedCards, BeforeFirstPlayDraw: true}, 2, "air_fly"},
		{"昆四番", SpecialKunFourFan, ScoreInput{Cards: []Card{c(SuitLower, 2)}, Groups: []Meld{blackQuad}}, 4, "kun_hu"},
		{"红底", SpecialRedBottom, ScoreInput{Cards: mixedCards, Groups: []Meld{redPeng, plainRun}, BottomCard: c(SuitLower, 2)}, 2, "red_bottom"},
		{"堂底归", SpecialHallBottomGui, ScoreInput{Cards: mixedCards, Groups: []Meld{{Kind: MeldLong, Cards: repeat(c(SuitLower, 2), 4)}, plainRun}, BottomCard: c(SuitLower, 2)}, 2, "hall_bottom_gui"},
		{"二维码", SpecialQRCode, ScoreInput{Cards: []Card{{Suit: SuitLower, Rank: 1, QR: true}, c(SuitUpper, 10), c(SuitUpper, 3)}}, 2, "qr_code"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := RuleConfig{BaseMode: BaseModePlain, BaseScore: 2, Cap: 256, QiaLuan: QiaLuanDefault, SpecialPlays: []SpecialPlay{tc.play}}
			if tc.tag == "water_drift" || tc.tag == "sea_bottom" || tc.tag == "sea_bottom_pao" {
				cfg.Region = RegionXingwen
				cfg.BaseScore = 2
				cfg.Cap = 80
			}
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
	// 行牌阶段摸过牌后，即使自摸也不再算空中飞。
	afterDraw := ScoreInput{
		Config:      RuleConfig{BaseMode: BaseModePlain, BaseScore: 2, Cap: 256, QiaLuan: QiaLuanDefault, SpecialPlays: []SpecialPlay{SpecialAirFly}},
		Cards:       mixedCards,
		WinType:     WinSelfDraw,
		HuShu:       15,
		PlayerCount: 3,
	}
	if fan, _, _, patterns, _ := EvaluateFan(afterDraw); fan != 0 || containsString(patterns, "air_fly") {
		t.Fatalf("行牌摸牌后自摸不应计空中飞: fan=%d patterns=%v", fan, patterns)
	}
}

// TestEvaluateQRCode 二维码只认带标记的物理牌：小一、大拾各一张，含任一 +2，最多一次。
func TestEvaluateQRCode(t *testing.T) {
	cfg := RuleConfig{BaseMode: BaseModePlain, BaseScore: 2, Cap: 256, QiaLuan: QiaLuanDefault, SpecialPlays: []SpecialPlay{SpecialQRCode}}
	qrLowerOne := Card{Suit: SuitLower, Rank: 1, QR: true}
	qrUpperTen := Card{Suit: SuitUpper, Rank: 10, QR: true}
	cases := []struct {
		name  string
		cards []Card
		want  int
	}{
		{"仅有带码小一", []Card{qrLowerOne, c(SuitLower, 2)}, 2},
		{"仅有带码大拾", []Card{c(SuitLower, 2), qrUpperTen}, 2},
		{"两张带码齐备仍只算一次", []Card{qrLowerOne, qrUpperTen, c(SuitLower, 2)}, 2},
		{"普通小一与大拾不算", []Card{c(SuitLower, 1), c(SuitUpper, 10), c(SuitLower, 2)}, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := ScoreInput{Config: cfg, HuShu: 15, PlayerCount: 3, Cards: tc.cards}
			fan, _, _, patterns, _ := EvaluateFan(in)
			if fan != tc.want || containsString(patterns, "qr_code") != (tc.want > 0) {
				t.Fatalf("fan=%d patterns=%v, 期望 fan=%d", fan, patterns, tc.want)
			}
		})
	}
}

// TestMarkQRCards 每局恰好标记一张小一与一张大拾。
func TestMarkQRCards(t *testing.T) {
	deck := NewDeck()
	MarkQRCards(deck)
	lowerOne, upperTen := 0, 0
	for _, card := range deck {
		if !card.QR {
			continue
		}
		switch {
		case card.Suit == SuitLower && card.Rank == 1:
			lowerOne++
		case card.Suit == SuitUpper && card.Rank == 10:
			upperTen++
		default:
			t.Fatalf("不应给其他牌面标记二维码: %v", card)
		}
	}
	if lowerOne != 1 || upperTen != 1 {
		t.Fatalf("带码牌数量错误: 小一=%d 大拾=%d", lowerOne, upperTen)
	}
	if got := CountByFace(deck)[c(SuitLower, 1)]; got != 4 {
		t.Fatalf("CountByFace 应忽略二维码标记，小一计数=%d", got)
	}
}

// TestMeldCardsKeepSingleQR 碰/招/垅复制同面牌时，最多只保留一张带码标记。
func TestMeldCardsKeepSingleQR(t *testing.T) {
	marked := Card{Suit: SuitLower, Rank: 1, QR: true}
	if !hasQRFace([]Card{marked, c(SuitLower, 1)}, c(SuitLower, 1)) {
		t.Fatal("应能识别手牌中的带码牌")
	}
	cards := buildMeldCards(c(SuitLower, 1), 4, true)
	qr := 0
	for _, card := range cards {
		if card.QR {
			qr++
		}
	}
	if qr != 1 {
		t.Fatalf("明牌应只保留一张带码标记，实际=%d", qr)
	}
}

// TestBlackOpeningFixedPoints 黑摆按封顶给固定分，不计胡息、恰乱、黑胡及其它番型，
// 也不叠加庄家加底。
func TestBlackOpeningFixedPoints(t *testing.T) {
	for _, tc := range []struct {
		cap  int
		want int
	}{
		{32, 4}, {48, 6}, {64, 8}, {80, 10}, {96, 12}, {128, 16}, {140, 17}, {256, 32}, {400, 50},
	} {
		cfg := RuleConfig{
			BaseMode: BaseModePlain, BaseScore: 2, Cap: tc.cap, QiaLuan: QiaLuan810,
			SpecialPlays: []SpecialPlay{SpecialBlackOpening, SpecialGui, SpecialAirFly},
		}
		res := SettleHu(ScoreInput{
			Config: cfg, HuShu: 50, WinnerSeat: 1, DiscarderSeat: -1, WinType: WinSelfDraw,
			PlayerCount: 3, DealerSeat: 0, Cards: []Card{c(SuitLower, 1)},
			SpecialWin: SpecialWinBlackOpening, TianHu: true, DiHu: true, BaoCount: 2,
		})
		if res.Points != tc.want || res.Fan != 0 {
			t.Fatalf("封顶 %d: points=%d fan=%d, 期望 %d/0", tc.cap, res.Points, res.Fan, tc.want)
		}
		if len(res.Patterns) != 1 || res.Patterns[0] != "black_opening" {
			t.Fatalf("封顶 %d 名堂错误: %v", tc.cap, res.Patterns)
		}
		if res.Special != SpecialWinBlackOpening {
			t.Fatalf("封顶 %d 黑摆结算错误: %+v", tc.cap, res)
		}
		if got := res.Deltas; got[0] != -tc.want || got[2] != -tc.want || got[1] != 2*tc.want {
			t.Fatalf("封顶 %d 不应叠加加底: %v", tc.cap, got)
		}
	}
}

// TestBlackHuStillCountsFan 黑胡走正常计分：0 红 ×10 倍，胡息与其它番型照常计算。
func TestBlackHuStillCountsFan(t *testing.T) {
	cfg := RuleConfig{BaseMode: BaseModePlain, BaseScore: 2, Cap: 256, QiaLuan: QiaLuanDefault}
	in := ScoreInput{Config: cfg, HuShu: 20, WinType: WinDiscard, Cards: []Card{c(SuitLower, 1), c(SuitUpper, 3)}}
	fan, _, _, patterns, red := EvaluateFan(in)
	if red != 0 || fan != 10 || !containsString(patterns, "black_hu") || containsString(patterns, "qia_hu") {
		t.Fatalf("黑胡应正常计倍: fan=%d red=%d patterns=%v", fan, red, patterns)
	}
	in.DiscarderSeat = 2
	in.PlayerCount = 3
	in.DealerSeat = 0
	if res := SettleHu(in); res.Points != 30 || res.Special != SpecialWinNormal {
		t.Fatalf("黑胡应按 3×10 结算: %+v", res)
	}
}

func TestCircleAndKunHu(t *testing.T) {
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
	// 红胡 2 × 圈 2 × 昆胡 2 = 8。
	if red != 10 || fan != 8 || containsString(patterns, "red_circle") || !containsString(patterns, "kun_hu") || !containsString(patterns, "circle") {
		t.Fatalf("red=%d fan=%d patterns=%v", red, fan, patterns)
	}
}

func TestKunHuNeedsHuInEveryColumn(t *testing.T) {
	cfg := DefaultRuleConfig()
	// 两列非将牌：一列有胡息、一列同点吃 0 胡，将牌全黑 —— 不成立昆胡。
	groups := []Meld{
		{Kind: MeldPeng, Cards: repeat(c(SuitUpper, 2), 3)},
		{Kind: MeldChi, Cards: []Card{c(SuitLower, 5), c(SuitUpper, 5), c(SuitUpper, 5)}},
		{Kind: MeldPair, Cards: repeat(c(SuitLower, 9), 2)},
	}
	_, _, _, patterns, _ := EvaluateFan(ScoreInput{Config: cfg, HuShu: 10, Cards: []Card{c(SuitLower, 1)}, Groups: groups})
	if containsString(patterns, "kun_hu") {
		t.Fatalf("存在 0 胡非将牌列时不应成立昆胡: %v", patterns)
	}

	// 非将牌列都有胡息，将牌全黑 —— 将牌列不参与，昆胡成立。
	groups[1] = Meld{Kind: MeldChi, Cards: []Card{c(SuitLower, 1), c(SuitLower, 2), c(SuitLower, 3)}}
	_, _, _, patterns, _ = EvaluateFan(ScoreInput{Config: cfg, HuShu: 10, Cards: []Card{c(SuitLower, 1)}, Groups: groups})
	if !containsString(patterns, "kun_hu") {
		t.Fatalf("将牌列不应参与昆胡判定，非将牌列均有胡息时应成立: %v", patterns)
	}
}

func TestFullRuleConfig(t *testing.T) {
	cfg := FullRuleConfig()
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, play := range []SpecialPlay{
		SpecialThreeLongFourKan, SpecialGui, SpecialThreeZhaoWin, SpecialCircle, SpecialAirFly,
		SpecialWaterDrift, SpecialBlackOpening, SpecialKunFourFan, SpecialRedBottom, SpecialHallBottomGui,
		SpecialQRCode,
	} {
		if !cfg.Enabled(play) {
			t.Fatalf("泸州全玩法配置缺少 %d", play)
		}
	}
	if cfg.Enabled(SpecialBloodBattle) || cfg.BottomReveal != BottomRevealStart {
		t.Fatalf("全玩法默认应为开局翻且不开血战: reveal=%d plays=%v", cfg.BottomReveal, cfg.SpecialPlays)
	}

	xingwen := DefaultRuleConfig()
	xingwen.Region = RegionXingwen
	xingwen.BaseScore = 2
	xingwen.Cap = 80
	xingwen.SpecialPlays = []SpecialPlay{SpecialGui, SpecialCircle, SpecialAirFly, SpecialWholeHuDouble, SpecialCheckReady}
	if err := xingwen.Validate(); err != nil {
		t.Fatalf("兴文标准配置应合法: %v", err)
	}
	xingwen.Cap = 140
	if err := xingwen.Validate(); err == nil {
		t.Fatal("兴文 2/3/4 方案配 140 封顶应被拒绝")
	}
	xingwen.Cap = 80
	xingwen.SpecialPlays = append(xingwen.SpecialPlays, SpecialBlackOpening)
	if err := xingwen.Validate(); err == nil {
		t.Fatal("兴文不应支持黑摆")
	}
}

// TestXingwenGuiAndBottomOptions 覆盖无限归主从关系、旧配置归一与红堂底校验。
func TestXingwenGuiAndBottomOptions(t *testing.T) {
	cfg := DefaultRuleConfig()
	cfg.Region = RegionXingwen
	cfg.BaseScore = 2
	cfg.Cap = 80
	cfg.SpecialPlays = []SpecialPlay{SpecialInfinityGui, SpecialRedBottom, SpecialHallBottomGui}
	cfg.BottomReveal = BottomRevealStart
	if err := cfg.Validate(); err != nil {
		t.Fatalf("兴文无限归+红底+堂底归应合法: %v", err)
	}
	if !cfg.Enabled(SpecialGui) || !cfg.Enabled(SpecialInfinityGui) {
		t.Fatalf("旧配置只有无限归时应自动补上归: %v", cfg.SpecialPlays)
	}
	both := cfg
	both.SpecialPlays = []SpecialPlay{SpecialGui, SpecialInfinityGui}
	if err := both.Validate(); err != nil {
		t.Fatalf("归与无限归作为主从选项同时开启应合法: %v", err)
	}
	qr := cfg
	qr.SpecialPlays = []SpecialPlay{SpecialQRCode}
	qr.BottomReveal = BottomRevealUnspecified
	if err := qr.Validate(); err != nil {
		t.Fatalf("兴文二维码应可选: %v", err)
	}
}

func TestWaterDriftOptionByRegion(t *testing.T) {
	luzhou := DefaultRuleConfig()
	luzhou.SpecialPlays = []SpecialPlay{SpecialWaterDrift}
	if err := luzhou.Validate(); err != nil {
		t.Fatalf("泸州独立水上漂应合法: %v", err)
	}
	xingwen := DefaultRuleConfig()
	xingwen.Region = RegionXingwen
	xingwen.BaseScore = 2
	xingwen.Cap = 80
	xingwen.SpecialPlays = []SpecialPlay{SpecialWaterDrift}
	if err := xingwen.Validate(); err == nil {
		t.Fatal("兴文水上漂应沿用合并开关，不应接受独立枚举")
	}
}

func TestValidateBottomReveal(t *testing.T) {
	makeCfg := func(plays ...SpecialPlay) RuleConfig {
		cfg := DefaultRuleConfig()
		cfg.SpecialPlays = plays
		return cfg
	}
	redOnly := makeCfg(SpecialRedBottom)
	if err := redOnly.Validate(); err == nil {
		t.Fatal("红底未指定翻牌时机应被拒绝")
	}
	hallOnly := makeCfg(SpecialHallBottomGui)
	if err := hallOnly.Validate(); err == nil {
		t.Fatal("堂底归未指定翻牌时机应被拒绝")
	}
	cfg := makeCfg(SpecialRedBottom, SpecialHallBottomGui)
	cfg.BottomReveal = BottomRevealEnd
	if err := cfg.Validate(); err != nil {
		t.Fatalf("红底+堂底归+结束翻应合法: %v", err)
	}
	bad := makeCfg(SpecialRedBottom)
	bad.BottomReveal = BottomReveal(9)
	if err := bad.Validate(); err == nil {
		t.Fatal("非法翻牌时机应被拒绝")
	}
	// 未开启相关玩法时，翻牌时机归零。
	off := makeCfg(SpecialGui)
	off.BottomReveal = BottomRevealStart
	if err := off.Validate(); err != nil {
		t.Fatalf("无红底/堂底归时应忽略翻牌时机: %v", err)
	}
	if off.BottomReveal != BottomRevealUnspecified {
		t.Fatalf("无红底/堂底归时翻牌时机应归零，实际 %d", off.BottomReveal)
	}
	// 旧 14 不再受支持。
	legacy := makeCfg(SpecialPlay(14))
	legacy.BottomReveal = BottomRevealEnd
	if err := legacy.Validate(); err == nil {
		t.Fatal("旧结束翻玩法 14 应被拒绝")
	}
}

// TestGuiCountsDeclaredQuads 归：只统计招/垅（已声明或成型的四张组合）。
func TestGuiCountsDeclaredQuads(t *testing.T) {
	cfg := RuleConfig{BaseMode: BaseModePlain, BaseScore: 2, Cap: 256, QiaLuan: QiaLuanDefault, SpecialPlays: []SpecialPlay{SpecialGui}}
	cases := []struct {
		name      string
		cards     []Card
		groups    []Meld
		quadCount int
		want      int
		wantTag   string
	}{
		{"三张同面不计归", []Card{c(SuitLower, 1), c(SuitLower, 1), c(SuitLower, 1), c(SuitLower, 2)}, nil, 0, 0, "gui"},
		{"四张同面散牌不算普通归", []Card{c(SuitLower, 1), c(SuitLower, 1), c(SuitLower, 1), c(SuitLower, 1), c(SuitLower, 2)}, nil, 0, 0, "gui"},
		// 单组招/垅同时满足昆胡，故总倍数为 归×2 × 昆胡×2。
		{"招四张计归", []Card{c(SuitLower, 1), c(SuitLower, 1), c(SuitLower, 1), c(SuitLower, 1), c(SuitLower, 2)}, []Meld{{Kind: MeldZhao, Cards: repeat(c(SuitLower, 1), 4)}}, 0, 4, "gui"},
		{"垅四张计归", []Card{c(SuitUpper, 2), c(SuitUpper, 2), c(SuitUpper, 2), c(SuitUpper, 2), c(SuitLower, 3)}, []Meld{{Kind: MeldLong, Cards: repeat(c(SuitUpper, 2), 4)}}, 0, 4, "gui"},
		{"两组招垅归×4", []Card{
			c(SuitLower, 1), c(SuitLower, 1), c(SuitLower, 1), c(SuitLower, 1),
			c(SuitUpper, 2), c(SuitUpper, 2), c(SuitUpper, 2), c(SuitUpper, 2),
		}, []Meld{
			{Kind: MeldZhao, Cards: repeat(c(SuitLower, 1), 4)},
			{Kind: MeldLong, Cards: repeat(c(SuitUpper, 2), 4)},
		}, 0, 8, "gui"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := ScoreInput{Config: cfg, HuShu: 15, PlayerCount: 3, Cards: tc.cards, Groups: tc.groups, QuadCount: tc.quadCount}
			fan, _, _, patterns, _ := EvaluateFan(in)
			if tc.want == 0 {
				if containsString(patterns, tc.wantTag) || fan != 0 {
					t.Fatalf("不应计归: fan=%d patterns=%v", fan, patterns)
				}
				return
			}
			if !containsString(patterns, tc.wantTag) || fan != tc.want {
				t.Fatalf("fan=%d patterns=%v, 期望归倍数 %d", fan, patterns, tc.want)
			}
		})
	}
}

// TestUnlimitedGuiCountsAnyFourOfKind 无限归：胡牌时同牌面凑满四张即计一个，不限成列形式。
func TestUnlimitedGuiCountsAnyFourOfKind(t *testing.T) {
	cfg := RuleConfig{BaseMode: BaseModePlain, BaseScore: 2, Cap: 256, QiaLuan: QiaLuanDefault, SpecialPlays: []SpecialPlay{SpecialGui, SpecialInfinityGui}}
	cases := []struct {
		name   string
		cards  []Card
		groups []Meld
		want   int
	}{
		{"三张同面不计归", []Card{c(SuitLower, 1), c(SuitLower, 1), c(SuitLower, 1), c(SuitLower, 2)}, nil, 0},
		{"四张同面散牌也计归", []Card{c(SuitLower, 1), c(SuitLower, 1), c(SuitLower, 1), c(SuitLower, 1), c(SuitLower, 2)}, nil, 2},
		// 副露碰三张 + 手牌一张凑满四张也计归；单组碰同时满足昆胡，故总倍数为 无限归×2 × 昆胡×2。
		{"碰三张加手牌一张凑四张计归", []Card{c(SuitLower, 1), c(SuitLower, 1), c(SuitLower, 1), c(SuitLower, 1), c(SuitLower, 2)}, []Meld{{Kind: MeldPeng, Cards: repeat(c(SuitLower, 1), 3)}}, 4},
		{"两组四张同面归×4", []Card{
			c(SuitLower, 1), c(SuitLower, 1), c(SuitLower, 1), c(SuitLower, 1),
			c(SuitUpper, 2), c(SuitUpper, 2), c(SuitUpper, 2), c(SuitUpper, 2),
		}, nil, 4},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := ScoreInput{Config: cfg, HuShu: 15, PlayerCount: 3, Cards: tc.cards, Groups: tc.groups}
			fan, _, _, patterns, _ := EvaluateFan(in)
			if tc.want == 0 {
				if containsString(patterns, "unlimited_gui") || fan != 0 {
					t.Fatalf("不应计无限归: fan=%d patterns=%v", fan, patterns)
				}
				return
			}
			if !containsString(patterns, "unlimited_gui") || fan != tc.want {
				t.Fatalf("fan=%d patterns=%v, 期望无限归倍数 %d", fan, patterns, tc.want)
			}
			if containsString(patterns, "gui") {
				t.Fatalf("归与无限归同时开启时不应重复计普通归: %v", patterns)
			}
		})
	}
}

func TestLuzhouWaterDriftAndFixedSeaPatterns(t *testing.T) {
	cards := []Card{c(SuitLower, 1), c(SuitLower, 2), c(SuitUpper, 3)}
	tests := []struct {
		name  string
		plays []SpecialPlay
		in    ScoreInput
		want  string
	}{
		{name: "水上漂默认关闭", in: ScoreInput{WaterDrift: true}},
		{name: "水上漂独立开启", plays: []SpecialPlay{SpecialWaterDrift}, in: ScoreInput{WaterDrift: true}, want: "water_drift"},
		{name: "空中飞不带水上漂", plays: []SpecialPlay{SpecialAirFly}, in: ScoreInput{WaterDrift: true}},
		{name: "海底捞固定开启", in: ScoreInput{SeaBottom: true}, want: "sea_bottom"},
		{name: "海底炮固定开启", in: ScoreInput{SeaBottomPao: true}, want: "sea_bottom_pao"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			in := tc.in
			in.Config = DefaultRuleConfig()
			in.Config.SpecialPlays = tc.plays
			in.Cards = cards
			in.HuShu = 15
			fan, _, _, patterns, _ := EvaluateFan(in)
			if tc.want == "" {
				if fan != 0 || len(patterns) != 0 {
					t.Fatalf("不应计番: fan=%d patterns=%v", fan, patterns)
				}
				return
			}
			if fan != 2 || !containsString(patterns, tc.want) {
				t.Fatalf("fan=%d patterns=%v, 期望 %s ×2", fan, patterns, tc.want)
			}
		})
	}

	xingwenOff := ScoreInput{
		Config: RuleConfig{Region: RegionXingwen, BaseScore: 2, Cap: 80},
		Cards:  cards, HuShu: 15, WaterDrift: true, SeaBottom: true, SeaBottomPao: true,
	}
	if fan, _, _, patterns, _ := EvaluateFan(xingwenOff); fan != 0 || len(patterns) != 0 {
		t.Fatalf("兴文合并开关关闭时不应计水上漂或海底名堂: fan=%d patterns=%v", fan, patterns)
	}
}

// TestHallBottomGuiAnyThree 堂底归：胡牌时已有 3 张底牌（不限成列方式）×2，只算一次。
func TestHallBottomGuiAnyThree(t *testing.T) {
	cfg := RuleConfig{BaseMode: BaseModePlain, BaseScore: 2, Cap: 256, QiaLuan: QiaLuanDefault, SpecialPlays: []SpecialPlay{SpecialHallBottomGui}}
	bottom := c(SuitLower, 2)
	cases := []struct {
		name  string
		cards []Card
		want  bool
	}{
		{"仅两张底牌不成立", []Card{c(SuitLower, 2), c(SuitLower, 2), c(SuitLower, 3)}, false},
		{"三张散牌底牌成立", []Card{c(SuitLower, 2), c(SuitLower, 2), c(SuitLower, 2), c(SuitLower, 3)}, true},
		{"四张底牌仍只算一次", []Card{c(SuitLower, 2), c(SuitLower, 2), c(SuitLower, 2), c(SuitLower, 2), c(SuitLower, 3)}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, _, patterns, _ := EvaluateFan(ScoreInput{
				Config: cfg, HuShu: 15, PlayerCount: 3, Cards: tc.cards, BottomCard: bottom,
			})
			got := containsString(patterns, "hall_bottom_gui")
			if got != tc.want {
				t.Fatalf("堂底归 = %v, 期望 %v (patterns=%v)", got, tc.want, patterns)
			}
		})
	}
}

// TestDiscardPayAllCapByRegion 放炮包赔封顶：泸州按每家封顶累加，兴文只按单份封顶。
func TestDiscardPayAllCapByRegion(t *testing.T) {
	luzhou := RuleConfig{
		Region: RegionLuzhou, BaseMode: BaseModePlain, BaseScore: 2, Cap: 256,
		QiaLuan: QiaLuanDefault, DiscardPayAll: true, SpecialPlays: []SpecialPlay{SpecialGui},
	}
	res := ComputeScore(ScoreInput{
		Config: luzhou, HuShu: 10, WinnerSeat: 0, DiscarderSeat: 2, WinType: WinDiscard,
		PlayerCount: 3, DealerSeat: 0, QuadCount: 7,
	})
	if res.Points != 256 {
		t.Fatalf("泸州封顶单份 = %d, 期望 256", res.Points)
	}
	if res.Deltas[2] != -512 || res.Deltas[0] != 512 || res.Deltas[1] != 0 {
		t.Fatalf("泸州包赔应由放炮方承担 2 份封顶: %v", res.Deltas)
	}

	xingwen := RuleConfig{
		Region: RegionXingwen, BaseScore: 2, Cap: 80,
		QiaLuan: QiaLuanDefault, DiscardPayAll: true, SpecialPlays: []SpecialPlay{SpecialGui},
	}
	res = ComputeScore(ScoreInput{
		Config: xingwen, HuShu: 10, WinnerSeat: 0, DiscarderSeat: 2, WinType: WinDiscard,
		PlayerCount: 3, DealerSeat: 0, QuadCount: 6,
	})
	if res.Points != 80 {
		t.Fatalf("兴文封顶单份 = %d, 期望 80", res.Points)
	}
	if res.Deltas[2] != -80 || res.Deltas[0] != 80 || res.Deltas[1] != 0 {
		t.Fatalf("兴文包赔封顶应由放炮方承担单份封顶: %v", res.Deltas)
	}

	// 未触发封顶时兴文包赔仍按在场输家人数翻倍。
	res = ComputeScore(ScoreInput{
		Config: xingwen, HuShu: 10, WinnerSeat: 0, DiscarderSeat: 2, WinType: WinDiscard,
		PlayerCount: 3, DealerSeat: 0,
	})
	if res.Points != 2 || res.Deltas[2] != -4 || res.Deltas[0] != 4 {
		t.Fatalf("兴文未封顶包赔错误: points=%d deltas=%v", res.Points, res.Deltas)
	}
}
