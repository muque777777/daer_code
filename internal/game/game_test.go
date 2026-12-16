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
	if isRun([]Card{c(SuitUpper, 7), c(SuitUpper, 8), c(SuitUpper, 9)}) {
		t.Error("七八九不成立，只有一二三/壹贰叁与二七十/贰柒拾成列")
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

func TestEffectiveBase(t *testing.T) {
	cases := []struct {
		base, hu, want int
	}{
		{3, 10, 3},  // 小：起始底分
		{3, 15, 3},  // 小
		{3, 16, 4},  // 中 +1
		{3, 20, 4},  // 中
		{3, 21, 5},  // 大 +2
		{3, 46, 10}, // 五甲台 +7
		{4, 20, 5},  // 起始 4，中档 5
		{2, 0, 2},   // 乱胡不升档
	}
	for _, tc := range cases {
		if got := EffectiveBase(tc.base, tc.hu); got != tc.want {
			t.Errorf("EffectiveBase(%d, %d) = %d, 期望 %d", tc.base, tc.hu, got, tc.want)
		}
	}
}

func TestNoSelfDrawFanOnDealerOpeningDraw(t *testing.T) {
	in := ScoreInput{Config: DefaultRuleConfig(), HuShu: 15, WinnerSeat: 0, WinType: WinSelfDraw, PlayerCount: 3, DealerSeat: 0}
	normal := ComputeScore(in)
	in.NoSelfDrawFan = true
	opening := ComputeScore(in)
	if normal.Fan != opening.Fan+1 {
		t.Fatalf("庄家未爆牌起手第 21 张自摸不计自摸番: normal=%d opening=%d", normal.Fan, opening.Fan)
	}
	for _, p := range opening.Patterns {
		if p == "self_draw" {
			t.Fatal("庄家起手第 21 张自摸不应记录自摸名堂")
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
	// 20 胡属中档，底分 4+1=5；fan=3 -> points=40，自摸各付 40；加底再从庄家扣 5。
	if res.Points != 40 {
		t.Fatalf("单家应付 = %d, 期望 40", res.Points)
	}
	want := []int{-45, 85, -40}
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
		{"天胡", SpecialGui, ScoreInput{Cards: mixedCards, TianHu: true}, 2, "tian_hu"},
		{"地胡", SpecialGui, ScoreInput{Cards: mixedCards, DiHu: true}, 2, "di_hu"},
		{"水上漂", SpecialWaterDrift, ScoreInput{Cards: mixedCards, WaterDrift: true}, 2, "water_drift"},
		{"海底捞", SpecialSeaBottom, ScoreInput{Cards: mixedCards, SeaBottom: true}, 2, "sea_bottom"},
		{"海底炮", SpecialSeaBottomPao, ScoreInput{Cards: mixedCards, SeaBottomPao: true}, 2, "sea_bottom_pao"},
		{"归", SpecialGui, ScoreInput{Cards: mixedCards, Groups: []Meld{blackQuad}}, 6, "gui"},
		{"圈", SpecialCircle, ScoreInput{Cards: mixedCards, Groups: []Meld{redPeng, plainRun}, CircleCard: c(SuitLower, 2)}, 2, "circle"},
		{"空中飞", SpecialAirFly, ScoreInput{Cards: mixedCards, SpecialWin: SpecialWinAirFly}, 2, "air_fly"},
		{"地爆", SpecialGui, ScoreInput{Cards: mixedCards, BaoType: "地爆"}, 2, "地爆"},
		{"顶爆", SpecialGui, ScoreInput{Cards: mixedCards, BaoType: "顶爆"}, 2, "顶爆"},
		{"昆归", SpecialKunGui, ScoreInput{Cards: []Card{c(SuitLower, 1)}, Groups: []Meld{blackQuad}}, 18, "kun_gui"},
		{"红底续翻", SpecialRedBottom, ScoreInput{Cards: mixedCards, Groups: []Meld{redPeng, plainRun}, BottomCard: c(SuitLower, 2)}, 3, "red_bottom_follow"},
		{"堂底归", SpecialHallBottomGui, ScoreInput{Cards: mixedCards, Groups: []Meld{{Kind: MeldLong, Cards: repeat(c(SuitLower, 2), 4)}, plainRun}, BottomCard: c(SuitLower, 2)}, 2, "hall_bottom_gui"},
		{"二维码", SpecialQRCode, ScoreInput{Cards: []Card{{Suit: SuitLower, Rank: 1, QR: true}, c(SuitUpper, 10), c(SuitUpper, 3)}}, 2, "qr_code"},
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
		{48, 6}, {96, 12}, {128, 16}, {256, 32}, {280, 35}, {512, 40},
	} {
		cfg := RuleConfig{
			BaseMode: BaseModeAdd, BaseScore: 7, Cap: tc.cap, QiaLuan: QiaLuan810,
			SpecialPlays: []SpecialPlay{SpecialBlackOpening, SpecialGui, SpecialAirFly},
		}
		res := SettleHu(ScoreInput{
			Config: cfg, HuShu: 50, WinnerSeat: 1, DiscarderSeat: -1, WinType: WinSelfDraw,
			PlayerCount: 3, DealerSeat: 0, Cards: []Card{c(SuitLower, 1)},
			SpecialWin: SpecialWinBlackOpening, BaoType: "天爆", TianHu: true, DiHu: true,
			BaoCount: 2, WinnerBao: true, ExtraFan: 5,
		})
		if res.Points != tc.want || res.Fan != 0 {
			t.Fatalf("封顶 %d: points=%d fan=%d, 期望 %d/0", tc.cap, res.Points, res.Fan, tc.want)
		}
		if len(res.Patterns) != 1 || res.Patterns[0] != "black_opening" {
			t.Fatalf("封顶 %d 名堂错误: %v", tc.cap, res.Patterns)
		}
		if res.BaoType != "" || res.Special != SpecialWinBlackOpening {
			t.Fatalf("封顶 %d 黑摆不应带爆牌名堂: %+v", tc.cap, res)
		}
		if got := res.Deltas; got[0] != -tc.want || got[2] != -tc.want || got[1] != 2*tc.want {
			t.Fatalf("封顶 %d 不应叠加加底: %v", tc.cap, got)
		}
	}
}

// TestBlackHuStillCountsFan 黑胡走正常计分：0 红 +10 番，胡息与其它番型照常计算。
func TestBlackHuStillCountsFan(t *testing.T) {
	cfg := RuleConfig{BaseMode: BaseModePlain, BaseScore: 2, Cap: 256, QiaLuan: QiaLuanDefault}
	in := ScoreInput{Config: cfg, HuShu: 20, WinType: WinDiscard, Cards: []Card{c(SuitLower, 1), c(SuitUpper, 3)}}
	fan, _, _, patterns, red := EvaluateFan(in)
	if red != 0 || fan != 12 || !containsString(patterns, "black_hu") || !containsString(patterns, "qia_hu") {
		t.Fatalf("黑胡应正常计番: fan=%d red=%d patterns=%v", fan, red, patterns)
	}
	in.DiscarderSeat = 2
	in.PlayerCount = 3
	in.DealerSeat = 0
	if res := SettleHu(in); res.Points != 256 || res.Special != SpecialWinNormal || res.BaoType != "" {
		t.Fatalf("黑胡按正常封顶结算: %+v", res)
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
	// 红胡 2 + 圈 2 + 昆胡 4 = 8；圈与红牌独立，不再单独计红圈。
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
