package game

import "testing"

func analysisCard(suit Suit, rank Rank) Card {
	return Card{Suit: suit, Rank: rank}
}

func analysisRepeat(card Card, count int) []Card {
	cards := make([]Card, count)
	for i := range cards {
		cards[i] = card
	}
	return cards
}

func appendAnalysisKans(hand []Card, suit Suit, ranks ...Rank) []Card {
	for _, rank := range ranks {
		hand = append(hand, analysisRepeat(analysisCard(suit, rank), 3)...)
	}
	return hand
}

func TestChiShapes(t *testing.T) {
	if isRun([]Card{
		analysisCard(SuitLower, 1),
		analysisCard(SuitUpper, 2),
		analysisCard(SuitLower, 3),
	}) {
		t.Fatal("大小写不统一的相连三张不应成列")
	}
	if isRun([]Card{
		analysisCard(SuitUpper, 2),
		analysisCard(SuitLower, 7),
		analysisCard(SuitUpper, 10),
	}) {
		t.Fatal("大小写不统一的二七十不应成列")
	}
	mixed := []Card{
		analysisCard(SuitLower, 5),
		analysisCard(SuitLower, 5),
		analysisCard(SuitUpper, 5),
	}
	if !isSameRankChi(mixed) {
		t.Fatal("小小大应作为同点吃")
	}
	if got := runHu(mixed); got != 0 {
		t.Fatalf("同点吃胡数 = %d，期望 0", got)
	}
	if !isValidChi(mixed) {
		t.Fatal("同点吃应通过吃组合校验")
	}
	if isValidChi(analysisRepeat(analysisCard(SuitLower, 5), 3)) {
		t.Fatal("大小写全同属碰/坎，不应通过吃组合校验")
	}
}

func TestAnalyzeSameRankChi(t *testing.T) {
	hand := []Card{
		analysisCard(SuitLower, 5),
		analysisCard(SuitLower, 5),
		analysisCard(SuitUpper, 5),
	}
	hand = appendAnalysisKans(hand, SuitLower, 1, 2, 3, 4, 6, 7)

	analysis, ok := Analyze(hand, nil)
	if !ok {
		t.Fatal("同点吃加六个坎应能成型")
	}
	if analysis.HuShu != 42 {
		t.Fatalf("胡数 = %d，期望同点吃 0 胡加六坎 42 胡（二、七为红坎各 9 胡，其余各 6 胡）", analysis.HuShu)
	}
	if len(analysis.Groups) != WinSlots {
		t.Fatalf("分组数 = %d，期望 %d", len(analysis.Groups), WinSlots)
	}
	found := false
	for _, group := range analysis.Groups {
		if group.Kind == MeldChi && isSameRankChi(group.Cards) {
			found = true
		}
	}
	if !found {
		t.Fatalf("拆分结果应包含同点吃组合：%+v", analysis.Groups)
	}

	items := HuBreakdown(analysis.Groups)
	sum := 0
	for _, item := range items {
		sum += item.Hu
	}
	if sum != analysis.HuShu {
		t.Fatalf("胡息明细合计 = %d，期望等于总胡息 %d：%+v", sum, analysis.HuShu, items)
	}
	if len(items) != len(analysis.Groups) {
		t.Fatalf("明细列数 = %d，期望 %d", len(items), len(analysis.Groups))
	}
}

func TestAnalyzeKeepsTriplesAsKan(t *testing.T) {
	var hand []Card
	hand = appendAnalysisKans(hand, SuitLower, 1, 2, 3, 4, 5, 6, 8)

	analysis, ok := Analyze(hand, nil)
	if !ok {
		t.Fatal("七个坎应能成型")
	}
	if analysis.HuShu != 45 {
		t.Fatalf("胡数 = %d，期望 45", analysis.HuShu)
	}
	for i, group := range analysis.Groups {
		if group.Kind != MeldKan || len(group.Cards) != 3 {
			t.Fatalf("第 %d 组应为不可拆的坎，实际 %+v", i, group)
		}
	}
}

func TestAnalyzeDoesNotSplitLaterTriple(t *testing.T) {
	// 若允许拆三张二，可组成两个一二三和一个二七十，再加四个坎成型。
	// 二必须先作为坎保留，剩余两个一、两个三、七、十无法组成两列。
	var hand []Card
	hand = append(hand, analysisRepeat(analysisCard(SuitLower, 1), 2)...)
	hand = append(hand, analysisRepeat(analysisCard(SuitLower, 2), 3)...)
	hand = append(hand, analysisRepeat(analysisCard(SuitLower, 3), 2)...)
	hand = append(hand, analysisCard(SuitLower, 7), analysisCard(SuitLower, 10))
	hand = appendAnalysisKans(hand, SuitLower, 4, 5, 6, 8)

	if analysis, ok := Analyze(hand, nil); ok {
		t.Fatalf("不应拆开后段坎来凑列：%+v", analysis)
	}
}

func TestAnalyzeRejectsUndeclaredQuad(t *testing.T) {
	hand := analysisRepeat(analysisCard(SuitLower, 1), 4)
	hand = append(hand, analysisCard(SuitLower, 2), analysisCard(SuitLower, 3))
	hand = appendAnalysisKans(hand, SuitLower, 4, 5, 6, 8, 9)

	if analysis, ok := Analyze(hand, nil); ok {
		t.Fatalf("四张相同必须先 DeclareQuad，不应拆成坎加列：%+v", analysis)
	}
}

func TestAnalyzeChiWithComparisonCard(t *testing.T) {
	comparison := analysisCard(SuitUpper, 10)
	melds := []Meld{{
		Kind: MeldChi,
		Cards: []Card{
			analysisCard(SuitLower, 1),
			analysisCard(SuitLower, 2),
			analysisCard(SuitLower, 3),
			comparison,
		},
	}}
	var hand []Card
	hand = appendAnalysisKans(hand, SuitLower, 4, 5, 6, 8, 9)
	hand = appendAnalysisKans(hand, SuitUpper, 4)

	analysis, ok := Analyze(hand, melds)
	if !ok {
		t.Fatal("带第四张比牌的吃组合应能参与胡牌分析")
	}
	// 小一二三 3 胡；五个小写黑坎各 6 胡共 30，大写四坎 9 胡。
	if analysis.HuShu != 42 {
		t.Fatalf("胡数 = %d，期望 42，比牌不应额外计胡", analysis.HuShu)
	}
	if len(analysis.Groups) != WinSlots || len(analysis.Groups[0].Cards) != 4 {
		t.Fatalf("分组应保留四张吃组合且总数为 7：%+v", analysis.Groups)
	}
	if analysis.Groups[0].Cards[3] != comparison {
		t.Fatalf("吃组合第四张应保留为比牌，实际 %+v", analysis.Groups[0].Cards)
	}
}

func TestAnalyzePairAsTrumpAfterQuad(t *testing.T) {
	zhao := Meld{Kind: MeldZhao, Cards: analysisRepeat(analysisCard(SuitUpper, 1), 4)}
	var hand []Card
	hand = append(hand, analysisRepeat(analysisCard(SuitLower, 9), 2)...)
	hand = append(hand, analysisCard(SuitLower, 1), analysisCard(SuitLower, 2), analysisCard(SuitLower, 3))
	hand = appendAnalysisKans(hand, SuitLower, 4, 5, 6, 8)

	analysis, ok := Analyze(hand, []Meld{zhao})
	if !ok {
		t.Fatal("招之后手牌 17 张、有且仅有一对应能作为将牌成型")
	}
	// 小一二三 3 胡 + 四个黑坎 24 胡 + 大壹招 12 胡。
	if analysis.HuShu != 39 {
		t.Fatalf("胡数 = %d，期望 39", analysis.HuShu)
	}
	if len(analysis.Groups) != WinSlots {
		t.Fatalf("分组数 = %d，期望 %d", len(analysis.Groups), WinSlots)
	}
	pairs := 0
	for _, group := range analysis.Groups {
		if group.Kind == MeldPair {
			pairs++
			if len(group.Cards) != 2 || group.Cards[0] != group.Cards[1] {
				t.Fatalf("将牌应为两张相同牌：%+v", group)
			}
		}
	}
	if pairs != 1 {
		t.Fatalf("手牌中应恰有一对将牌，实际 %d 对：%+v", pairs, analysis.Groups)
	}
}

func TestAnalyzePairRequiresQuadAndExactlyOnePair(t *testing.T) {
	zhao := Meld{Kind: MeldZhao, Cards: analysisRepeat(analysisCard(SuitUpper, 1), 4)}
	var groups []Card
	groups = append(groups, analysisCard(SuitLower, 1), analysisCard(SuitLower, 2), analysisCard(SuitLower, 3))
	groups = appendAnalysisKans(groups, SuitLower, 4, 5, 6, 8)

	// 17 张但没有对子，不能当将牌。
	noPair := append(append([]Card{}, groups...), analysisCard(SuitLower, 9), analysisCard(SuitLower, 10))
	if _, ok := Analyze(noPair, []Meld{zhao}); ok {
		t.Fatal("没有对子时不应允许 3n+2 手牌成型")
	}

	// 20 张、没有四张组合，不能把对子当将牌凑数。
	var sixGroups []Card
	sixGroups = appendAnalysisKans(sixGroups, SuitLower, 1, 2, 3, 4, 5, 6)
	noQuad := append(sixGroups, analysisRepeat(analysisCard(SuitLower, 9), 2)...)
	if _, ok := Analyze(noQuad, nil); ok {
		t.Fatal("没有招/垅时不应按将牌规则成型")
	}

	// 普通碰（3 张）也不能触发将牌规则。
	peng := Meld{Kind: MeldPeng, Cards: analysisRepeat(analysisCard(SuitUpper, 1), 3)}
	pair := analysisRepeat(analysisCard(SuitLower, 9), 2)
	shortAfterPeng := append(append([]Card{}, pair...), analysisCard(SuitLower, 1), analysisCard(SuitLower, 2), analysisCard(SuitLower, 3))
	shortAfterPeng = appendAnalysisKans(shortAfterPeng, SuitLower, 4, 5, 6, 8)
	if _, ok := Analyze(shortAfterPeng, []Meld{peng}); ok {
		t.Fatal("普通碰不应触发将牌规则")
	}
}

func TestAnalyzeValidatesExposedMeldShapes(t *testing.T) {
	var hand []Card
	hand = appendAnalysisKans(hand, SuitLower, 3, 4, 5, 6, 8, 9)
	one := analysisCard(SuitLower, 1)
	two := analysisCard(SuitLower, 2)

	cases := []struct {
		name string
		meld Meld
	}{
		{name: "碰必须三张", meld: Meld{Kind: MeldPeng, Cards: analysisRepeat(one, 4)}},
		{name: "坎必须相同", meld: Meld{Kind: MeldKan, Cards: []Card{one, one, two}}},
		{name: "招必须四张", meld: Meld{Kind: MeldZhao, Cards: analysisRepeat(one, 3)}},
		{name: "垅必须相同", meld: Meld{Kind: MeldLong, Cards: []Card{one, one, one, two}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, ok := Analyze(hand, []Meld{tc.meld}); ok {
				t.Fatalf("非法已展示组合不应通过：%+v", tc.meld)
			}
		})
	}
}

func TestAnalyzeSelectsMaxHuAndReturnsGroups(t *testing.T) {
	// 小一二三与大壹贰叁各成同大小写列，合计 9 胡，必须选最大路径。
	var hand []Card
	for _, suit := range []Suit{SuitLower, SuitUpper} {
		for rank := Rank(1); rank <= 3; rank++ {
			hand = append(hand, analysisCard(suit, rank))
		}
	}
	hand = appendAnalysisKans(hand, SuitLower, 4, 5, 6, 8, 9)

	analysis, ok := Analyze(hand, nil)
	if !ok {
		t.Fatal("两个一二三列加五个坎应能成型")
	}
	// 五个小写黑坎共 30 胡，最大列路径 9 胡。
	if analysis.HuShu != 39 {
		t.Fatalf("最大胡数 = %d，期望 39", analysis.HuShu)
	}
	if len(analysis.Groups) != WinSlots {
		t.Fatalf("分组数 = %d，期望 %d", len(analysis.Groups), WinSlots)
	}
	runScore := 0
	kanCount := 0
	for _, group := range analysis.Groups {
		switch group.Kind {
		case MeldChi:
			runScore += runHu(group.Cards)
		case MeldKan:
			kanCount++
		default:
			t.Fatalf("手牌拆分出现意外组合类型：%+v", group)
		}
	}
	if runScore != 9 || kanCount != 5 {
		t.Fatalf("最大路径应为 9 胡的两个列和五个坎，实际列胡数 %d、坎数 %d", runScore, kanCount)
	}

	ok, wrappedHu := AnalyzeHand(hand, nil)
	if !ok || wrappedHu != analysis.HuShu {
		t.Fatalf("AnalyzeHand 包装结果 = (%v, %d)，期望 (true, %d)", ok, wrappedHu, analysis.HuShu)
	}
}

// TestAnalyzeHandQuadDoubleWait 覆盖「手牌33322」双听口：
// 胡3时四张3先声明为垅，只留22作将；胡2时拆成333与222两坎。
func TestAnalyzeHandQuadDoubleWait(t *testing.T) {
	melds := make([]Meld, 0, 5)
	for _, rank := range []Rank{1, 4, 5, 6, 7} {
		melds = append(melds, Meld{Kind: MeldKan, Cards: analysisRepeat(analysisCard(SuitLower, rank), 3)})
	}
	// 胡 3：3333 已声明为垅，手牌只剩 22 作将。
	withLong := append(append([]Meld(nil), melds...), Meld{
		Kind: MeldLong, Cards: analysisRepeat(analysisCard(SuitLower, 3), 4),
	})
	pairHand := []Card{analysisCard(SuitLower, 2), analysisCard(SuitLower, 2)}
	analysis, ok := Analyze(pairHand, withLong)
	if !ok {
		t.Fatal("胡3：3333成垅后22应能作为将牌成型")
	}
	if analysis.HuShu != 45 {
		t.Fatalf("胡3胡数 = %d，期望 45", analysis.HuShu)
	}

	// 胡 2：333 + 222 两坎，无将牌要求。
	winOnTwo := []Card{
		analysisCard(SuitLower, 3), analysisCard(SuitLower, 3), analysisCard(SuitLower, 3),
		analysisCard(SuitLower, 2), analysisCard(SuitLower, 2), analysisCard(SuitLower, 2),
	}
	analysis, ok = Analyze(winOnTwo, melds)
	if !ok {
		t.Fatal("胡2：333与222应作为两坎成型")
	}
	if analysis.HuShu != 48 {
		t.Fatalf("胡2胡数 = %d，期望 48", analysis.HuShu)
	}
}

// TestAnalyzeWinQuadDoubleWait 覆盖胡牌张凑成第 4 张的双听口：
// 333+22 胡 3 时 3333 作招、22 作将；胡 2 时 333 与 222 两坎。
func TestAnalyzeWinQuadDoubleWait(t *testing.T) {
	var melds []Meld
	for _, rank := range []Rank{1, 4, 5, 6, 7} {
		melds = append(melds, Meld{Kind: MeldKan, Cards: analysisRepeat(analysisCard(SuitLower, rank), 3)})
	}
	winOnThree := []Card{
		analysisCard(SuitLower, 3), analysisCard(SuitLower, 3),
		analysisCard(SuitLower, 3), analysisCard(SuitLower, 3),
		analysisCard(SuitLower, 2), analysisCard(SuitLower, 2),
	}
	if _, ok := Analyze(winOnThree, melds); ok {
		t.Fatal("普通拆分不应接受手牌四张同面")
	}
	analysis, ok := AnalyzeWin(winOnThree, melds)
	if !ok {
		t.Fatal("胡3：3333应作为招、22作为将牌成型")
	}
	quads, pairs := 0, 0
	for _, group := range analysis.Groups {
		if group.Kind == MeldZhao && len(group.Cards) == 4 && group.Face().Face() == analysisCard(SuitLower, 3).Face() {
			quads++
		}
		if group.Kind == MeldPair {
			pairs++
		}
	}
	if quads != 1 || pairs != 1 {
		t.Fatalf("胡3拆牌应有 1 个招与 1 对将牌，实际 %+v", analysis.Groups)
	}
	if ok, _ := CanWin(winOnThree, melds); !ok {
		t.Fatal("胡3应满足胡牌条件")
	}

	winOnTwo := []Card{
		analysisCard(SuitLower, 3), analysisCard(SuitLower, 3), analysisCard(SuitLower, 3),
		analysisCard(SuitLower, 2), analysisCard(SuitLower, 2), analysisCard(SuitLower, 2),
	}
	if ok, _ := CanWin(winOnTwo, melds); !ok {
		t.Fatal("胡2：333与222应作为两坎成型")
	}
}
