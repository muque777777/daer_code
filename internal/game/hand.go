package game

// WinSlots 是一副成型手牌需要的「列」数：7 列 × 3 张 = 21 张。
const WinSlots = 7

// isRun 判断 3 张牌能否构成相连列：同大小写的相连三张（如一二三、三四五、七八九），
// 或「二七十」/「贰柒拾」。是否计胡由 runHu 另行判断。
func isRun(cards []Card) bool {
	if len(cards) != 3 {
		return false
	}
	suit := cards[0].Suit
	var ranks [3]Rank
	for i, c := range cards {
		if !c.Valid() || c.Suit != suit {
			return false
		}
		ranks[i] = c.Rank
	}
	r0, r1, r2 := sortRanks(ranks[0], ranks[1], ranks[2])

	// 二七十
	if r0 == 2 && r1 == 7 && r2 == 10 {
		return true
	}
	// 同大小写相连三张
	return r0+1 == r1 && r1+1 == r2
}

// sortRanks 对三张牌的点数做定长排序，避免为判型分配临时切片。
func sortRanks(a, b, c Rank) (Rank, Rank, Rank) {
	if a > b {
		a, b = b, a
	}
	if b > c {
		b, c = c, b
	}
	if a > b {
		a, b = b, a
	}
	return a, b, c
}

// isSameRankChi 判断 3 张牌是否为同点吃：点数相同，但大小写不全部相同。
// 大小写全部相同时是碰/坎，不属于吃。
func isSameRankChi(cards []Card) bool {
	if len(cards) != 3 {
		return false
	}
	rank := cards[0].Rank
	hasLower, hasUpper := false, false
	for _, card := range cards {
		if !card.Valid() || card.Rank != rank {
			return false
		}
		if card.Suit == SuitLower {
			hasLower = true
		} else {
			hasUpper = true
		}
	}
	return hasLower && hasUpper
}

// isValidChi 判断 3 张牌能否作为吃组合：同大小写的相连列/二七十，或同点大小写混合。
func isValidChi(cards []Card) bool {
	return isRun(cards) || isSameRankChi(cards)
}

// runHu 计算一列的胡数：
// 小一二三 3、大壹贰叁 6；小二七十 6、大贰柒拾 9；其他相连列与同点吃 0 胡。
func runHu(cards []Card) int {
	if !isRun(cards) {
		return 0
	}
	r0, r1, r2 := sortRanks(cards[0].Rank, cards[1].Rank, cards[2].Rank)
	upper := cards[0].Suit == SuitUpper

	switch {
	case r0 == 2 && r1 == 7 && r2 == 10:
		if upper {
			return 9
		}
		return 6
	case r0 == 1 && r1 == 2 && r2 == 3:
		if upper {
			return 6
		}
		return 3
	default:
		// 四五六、七八九等相连列成立但不计胡。
		return 0
	}
}

// HuItem 是最终拆牌中一列的胡息明细。
type HuItem struct {
	Kind  MeldKind
	Cards []Card
	Hu    int
}

// HuBreakdown 按最终拆牌逐列计算胡息，用于展示胡息构成；
// 结果合计等于 HandAnalysis.HuShu。
func HuBreakdown(groups []Meld) []HuItem {
	items := make([]HuItem, 0, len(groups))
	for _, group := range groups {
		hu := 0
		switch group.Kind {
		case MeldChi:
			if len(group.Cards) >= 3 {
				hu = runHu(group.Cards[:3])
			}
		case MeldPeng, MeldKan, MeldZhao, MeldLong:
			hu = meldHu(group.Kind, group.Face())
		}
		items = append(items, HuItem{Kind: group.Kind, Cards: append([]Card(nil), group.Cards...), Hu: hu})
	}
	return items
}

// HandAnalysis 是胡牌拆分的最大胡数及对应分组。
type HandAnalysis struct {
	HuShu  int
	Groups []Meld
}

// handCounts 按 [大小写][点数] 记录牌面数量：大小写下标 0=小写、1=大写，点数 1..10。
type handCounts [2][11]uint8

func suitIndex(s Suit) int { return int(s) - int(SuitLower) }

func buildHandCounts(cards []Card) (handCounts, bool) {
	return buildHandCountsLimit(cards, 3)
}

// buildHandCountsQuad 允许单个牌面出现 4 张，用于判断胡牌张凑成第 4 张的牌型。
func buildHandCountsQuad(cards []Card) (handCounts, bool) {
	return buildHandCountsLimit(cards, DeckPerCard)
}

func buildHandCountsLimit(cards []Card, max uint8) (handCounts, bool) {
	var cnt handCounts
	for _, card := range cards {
		if !card.Valid() {
			return cnt, false
		}
		s, r := suitIndex(card.Suit), int(card.Rank)
		cnt[s][r]++
		if cnt[s][r] > max {
			return cnt, false
		}
	}
	return cnt, true
}

func (cnt *handCounts) empty() bool {
	for s := 0; s < len(cnt); s++ {
		for r := int(RankMin); r <= int(RankMax); r++ {
			if cnt[s][r] != 0 {
				return false
			}
		}
	}
	return true
}

// minFace 返回当前数量非 0 的最小牌面（按大小写、点数排序）。
func (cnt *handCounts) minFace() (Card, bool) {
	for s := 0; s < len(cnt); s++ {
		for r := int(RankMin); r <= int(RankMax); r++ {
			if cnt[s][r] > 0 {
				return Card{Suit: Suit(s + int(SuitLower)), Rank: Rank(r)}, true
			}
		}
	}
	return Card{}, false
}

// meldDesc 是拆牌回溯栈中的一列：坎/将记录重复牌面，吃记录三张牌。
type meldDesc struct {
	kind  MeldKind
	face  Card
	cards [3]Card
}

// Analyze 判断「手牌 + 已展示组合」能否凑成 7 列，并返回最大胡数及对应分组。
//
// 约定：
//   - 招 / 垅 为 4 张，但只占 1 个「列」槽位，多出的牌不计入 21 张；
//   - 手牌通常拆成 (7 - 已展示组合数) 个三张组合（坎或列）；
//   - 招/垅后手牌会少一张，此时手牌中须有且仅有一对作为将牌，其余牌再拆成列；
//   - 手牌中的三张相同必须作为坎，四张相同必须先声明垅；
//   - 不同拆分方式可能得到不同胡数，取最大值。
func Analyze(concealed []Card, melds []Meld) (HandAnalysis, bool) {
	cnt, ok := buildHandCounts(concealed)
	if !ok {
		return HandAnalysis{}, false
	}
	return analyzeCounts(&cnt, len(concealed), melds)
}

// analyzeCounts 在已构建的牌面数量上完成胡牌分析，供查叫逐张候选牌增量复用。
func analyzeCounts(cnt *handCounts, concealedLen int, melds []Meld) (HandAnalysis, bool) {
	needSlots := WinSlots - len(melds)
	if needSlots < 0 {
		return HandAnalysis{}, false
	}
	// 招/垅（以及带比牌的吃）会用 4 张牌占一个列位，手牌因此少一张。
	hasFourCardMeld := false
	for _, m := range melds {
		if m.Kind.IsQuad() || (m.Kind == MeldChi && len(m.Cards) == 4) {
			hasFourCardMeld = true
			break
		}
	}

	expected := needSlots * 3
	pairNeeded := false
	switch concealedLen {
	case expected:
	case expected - 1:
		if !hasFourCardMeld {
			return HandAnalysis{}, false
		}
		// 招/垅占一个列位但多带一张，手牌只剩 3n+2 张，必须有且仅有一对作将牌。
		pairNeeded = true
	default:
		return HandAnalysis{}, false
	}

	groups := make([]Meld, 0, WinSlots)
	meldScore := 0
	for _, m := range melds {
		switch {
		case m.Kind == MeldChi:
			if len(m.Cards) != 3 && len(m.Cards) != 4 {
				return HandAnalysis{}, false
			}
			if !isValidChi(m.Cards[:3]) {
				return HandAnalysis{}, false
			}
			for _, card := range m.Cards {
				if !card.Valid() {
					return HandAnalysis{}, false
				}
			}
			// 第四张只是比牌，不参与列的胡数计算。
			meldScore += runHu(m.Cards[:3])
		case m.Kind.IsTriple():
			if !validSameMeld(m.Cards, 3) {
				return HandAnalysis{}, false
			}
			meldScore += meldHu(m.Kind, m.Face())
		case m.Kind.IsQuad():
			if !validSameMeld(m.Cards, 4) {
				return HandAnalysis{}, false
			}
			meldScore += meldHu(m.Kind, m.Face())
		default:
			return HandAnalysis{}, false
		}
		groups = append(groups, m)
	}

	var (
		ok        bool
		handScore int
		descs     [WinSlots]meldDesc
	)
	if pairNeeded {
		ok, handScore, descs = decomposeWithPair(cnt, needSlots)
	} else {
		ok, handScore, descs = decomposeMax(cnt, needSlots)
	}
	if !ok {
		return HandAnalysis{}, false
	}

	// 所有拆分出的列共用一块牌缓冲区，避免每列单独分配。
	cardBuf := make([]Card, concealedLen)
	off := 0
	for i := 0; i < needSlots; i++ {
		desc := descs[i]
		n := 3
		if desc.kind == MeldPair {
			n = 2
		}
		segment := cardBuf[off : off+n]
		if desc.kind == MeldChi {
			copy(segment, desc.cards[:3])
		} else {
			for j := range segment {
				segment[j] = desc.face
			}
		}
		off += n
		groups = append(groups, Meld{Kind: desc.kind, Cards: segment})
	}
	return HandAnalysis{HuShu: meldScore + handScore, Groups: groups}, true
}

// AnalyzeWin 判断胡牌牌型，兼容胡牌张与手牌凑成第 4 张形成新招的牌型：
// 手牌某牌面 4 张时视为一个招（4 张占 1 列），其余手牌须含且仅含一对将牌。
func AnalyzeWin(concealed []Card, melds []Meld) (HandAnalysis, bool) {
	if analysis, ok := Analyze(concealed, melds); ok {
		return analysis, true
	}
	cnt, ok := buildHandCountsQuad(concealed)
	if !ok {
		return HandAnalysis{}, false
	}
	return analyzeWinCounts(&cnt, len(concealed), melds)
}

// analyzeWinCounts 在牌面计数上支持“胡牌张凑成第 4 张”的拆分，供查叫逐张候选增量复用。
func analyzeWinCounts(cnt *handCounts, concealedLen int, melds []Meld) (HandAnalysis, bool) {
	if analysis, ok := analyzeCounts(cnt, concealedLen, melds); ok {
		return analysis, true
	}
	for s := 0; s < len(cnt); s++ {
		for r := int(RankMin); r <= int(RankMax); r++ {
			if cnt[s][r] != DeckPerCard {
				continue
			}
			face := Card{Suit: Suit(s + int(SuitLower)), Rank: Rank(r)}
			local := *cnt
			local[s][r] = 0
			trial := make([]Meld, 0, len(melds)+1)
			trial = append(trial, melds...)
			trial = append(trial, Meld{Kind: MeldZhao, Cards: repeatCards(face, DeckPerCard), FromSeat: -1})
			if analysis, ok := analyzeCounts(&local, concealedLen-DeckPerCard, trial); ok {
				return analysis, true
			}
		}
	}
	return HandAnalysis{}, false
}

// AnalyzeHand 判断「手牌 + 已展示组合」能否凑成 7 列并返回最大胡数。
func AnalyzeHand(concealed []Card, melds []Meld) (ok bool, huShu int) {
	analysis, ok := AnalyzeWin(concealed, melds)
	return ok, analysis.HuShu
}

func validSameMeld(cards []Card, want int) bool {
	if len(cards) != want || !cards[0].Valid() {
		return false
	}
	face := cards[0]
	for _, card := range cards[1:] {
		if card != face {
			return false
		}
	}
	return true
}

// decomposeMax 在手牌中寻找可行的三张拆分，返回最大胡数及对应列的栈式描述。
func decomposeMax(cnt *handCounts, need int) (bool, int, [WinSlots]meldDesc) {
	var scratch [WinSlots][WinSlots]meldDesc
	hu, ok := recDecompose(cnt, need, 0, &scratch)
	return ok, hu, scratch[0]
}

// decomposeWithPair 在手牌中取有且仅有一对作将牌，其余牌拆成 need-1 个三张组合。
func decomposeWithPair(cnt *handCounts, need int) (bool, int, [WinSlots]meldDesc) {
	var best [WinSlots]meldDesc
	bestScore := -1
	var scratch [WinSlots][WinSlots]meldDesc
	for s := 0; s < len(cnt); s++ {
		for r := int(RankMin); r <= int(RankMax); r++ {
			// 只能取原本就成对的两张作将牌，不能拆三张相同的坎。
			if cnt[s][r] != 2 {
				continue
			}
			cnt[s][r] -= 2
			score, ok := recDecompose(cnt, need-1, 0, &scratch)
			cnt[s][r] += 2
			if !ok || score <= bestScore {
				continue
			}
			bestScore = score
			best[0] = meldDesc{kind: MeldPair, face: Card{Suit: Suit(s + int(SuitLower)), Rank: Rank(r)}}
			copy(best[1:need], scratch[0][:need-1])
		}
	}
	if bestScore < 0 {
		return false, 0, best
	}
	return true, bestScore, best
}

// recDecompose 从最小牌面开始回溯拆列，结果写入 scratch[depth][0:need]。
func recDecompose(cnt *handCounts, need, depth int, scratch *[WinSlots][WinSlots]meldDesc) (int, bool) {
	if need == 0 {
		if !cnt.empty() {
			return 0, false
		}
		return 0, true
	}

	min, found := cnt.minFace()
	if !found {
		return 0, false
	}
	s, r := suitIndex(min.Suit), int(min.Rank)

	// 坎不可拆：当前牌有三张时只能先取坎。
	if cnt[s][r] >= 3 {
		cnt[s][r] -= 3
		rest, ok := recDecompose(cnt, need-1, depth+1, scratch)
		cnt[s][r] += 3
		if !ok {
			return 0, false
		}
		scratch[depth][0] = meldDesc{kind: MeldKan, face: min}
		if need > 1 {
			copy(scratch[depth][1:need], scratch[depth+1][:need-1])
		}
		return meldHu(MeldKan, min) + rest, true
	}

	best := -1
	try := func(group [3]Card) {
		for _, card := range group {
			cs, cr := suitIndex(card.Suit), int(card.Rank)
			// 牌面不足或该牌仍有三张（坎不可拆）时跳过。
			if cnt[cs][cr] == 0 || cnt[cs][cr] >= 3 {
				return
			}
		}
		for _, card := range group {
			cnt[suitIndex(card.Suit)][int(card.Rank)]--
		}
		rest, ok := recDecompose(cnt, need-1, depth+1, scratch)
		for _, card := range group {
			cnt[suitIndex(card.Suit)][int(card.Rank)]++
		}
		if !ok {
			return
		}
		hu := runHu(group[:]) + rest
		if hu > best {
			best = hu
			scratch[depth][0] = meldDesc{kind: MeldChi, cards: group}
			if need > 1 {
				copy(scratch[depth][1:need], scratch[depth+1][:need-1])
			}
		}
	}

	// 当前最小牌可能位于同大小写列的任意点数位置。
	for _, ranks := range runPatterns {
		if min.Rank != ranks[0] && min.Rank != ranks[1] && min.Rank != ranks[2] {
			continue
		}
		var run [3]Card
		minPos := -1
		for i, rank := range ranks {
			run[i] = Card{Suit: min.Suit, Rank: rank}
			if rank == min.Rank {
				minPos = i
			}
		}
		run[minPos] = min
		try(run)
	}

	// 同点吃：点数相同、大小写不全相同（全相同属碰/坎）。
	lower := Card{Suit: SuitLower, Rank: min.Rank}
	upper := Card{Suit: SuitUpper, Rank: min.Rank}
	trySameRank := func(lowerCount, upperCount int) {
		if int(cnt[0][int(min.Rank)]) < lowerCount || int(cnt[1][int(min.Rank)]) < upperCount {
			return
		}
		var group [3]Card
		pos := 0
		for i := 0; i < lowerCount; i++ {
			group[pos] = lower
			pos++
		}
		for i := 0; i < upperCount; i++ {
			group[pos] = upper
			pos++
		}
		try(group)
	}
	trySameRank(2, 1)
	trySameRank(1, 2)

	if best < 0 {
		return 0, false
	}
	return best, true
}

// runPatterns 是所有合法的相连列：1-2-3 到 8-9-10，以及二七十。
var runPatterns = [9][3]Rank{
	{1, 2, 3}, {2, 3, 4}, {3, 4, 5}, {4, 5, 6}, {5, 6, 7},
	{6, 7, 8}, {7, 8, 9}, {8, 9, 10}, {2, 7, 10},
}

// MinHuToWin 是胡牌所需的最小胡数。
const MinHuToWin = 10

// CanWin 判断当前手牌是否满足胡牌条件（成型 + 胡数 ≥ 10）。
func CanWin(concealed []Card, melds []Meld) (ok bool, huShu int) {
	ok, huShu = AnalyzeHand(concealed, melds)
	if !ok {
		return false, huShu
	}
	return huShu >= MinHuToWin, huShu
}
