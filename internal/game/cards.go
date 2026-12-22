package game

import (
	"sort"
)

func sortHand(hand []Card) {
	sort.Slice(hand, func(i, j int) bool {
		if hand[i].Suit != hand[j].Suit {
			return hand[i].Suit < hand[j].Suit
		}
		return hand[i].Rank < hand[j].Rank
	})
}

// insertHand 把一张牌插入已经排序的手牌，避免每次摸牌都全量排序。
func insertHand(hand []Card, card Card) []Card {
	hand = append(hand, card)
	i := len(hand) - 1
	for i > 0 && cardLess(card, hand[i-1]) {
		hand[i] = hand[i-1]
		i--
	}
	hand[i] = card
	return hand
}

func cardLess(a, b Card) bool {
	if a.Suit != b.Suit {
		return a.Suit < b.Suit
	}
	return a.Rank < b.Rank
}

func indexOf(hand []Card, c Card) int {
	for i, h := range hand {
		if sameFace(h, c) {
			return i
		}
	}
	return -1
}

func countOf(hand []Card, c Card) int {
	count := 0
	for _, h := range hand {
		if sameFace(h, c) {
			count++
		}
	}
	return count
}

// allCards 返回手牌与翻牌的全部牌，用于招/碰/胡等判定（不含已亮出的组合）。
func allCards(p *PlayerState) []Card {
	all := make([]Card, 0, len(p.Hand)+len(p.ExposedDraws))
	all = append(all, p.Hand...)
	all = append(all, p.ExposedDraws...)
	return all
}

func lastIndexOf(cards []Card, c Card) int {
	for i := len(cards) - 1; i >= 0; i-- {
		if sameFace(cards[i], c) {
			return i
		}
	}
	return -1
}

// removeOneAny 优先从翻牌移除，其次从手牌移除。
func removeOneAny(p *PlayerState, c Card) bool {
	if pos := lastIndexOf(p.ExposedDraws, c); pos >= 0 {
		p.ExposedDraws = append(p.ExposedDraws[:pos], p.ExposedDraws[pos+1:]...)
		return true
	}
	return removeOne(p, c)
}

func removeNAny(p *PlayerState, c Card, n int) {
	for i := 0; i < n; i++ {
		if !removeOneAny(p, c) {
			return
		}
	}
}

// takeDrawnCard 在翻牌被取走时，从翻牌者手中移除该牌。
func (e *Engine) takeDrawnCard(seat int, d Card) {
	p := e.players[seat]
	if e.turn.lastDrawInHand {
		removeOne(p, d)
		return
	}
	if n := len(p.ExposedDraws); n > 0 && sameFace(p.ExposedDraws[n-1], d) {
		p.ExposedDraws = p.ExposedDraws[:n-1]
		return
	}
	removeOneAny(p, d)
}

func removeOne(p *PlayerState, c Card) bool {
	pos := indexOf(p.Hand, c)
	if pos < 0 {
		return false
	}
	p.Hand = append(p.Hand[:pos], p.Hand[pos+1:]...)
	return true
}

func removeN(p *PlayerState, c Card, n int) {
	for i := 0; i < n; i++ {
		if !removeOne(p, c) {
			return
		}
	}
}

func repeatCards(card Card, n int) []Card {
	cards := make([]Card, n)
	for i := range cards {
		cards[i] = card
	}
	return cards
}

// buildMeldCards 构造 n 张同面明牌；来源含带二维码的牌时仅第一张保留标记。
func buildMeldCards(face Card, n int, hasQR bool) []Card {
	face.QR = false
	cards := repeatCards(face, n)
	if hasQR && n > 0 {
		cards[0].QR = true
	}
	return cards
}

// keepSingleQR 若一组牌中有多张带码标记，只保留第一张。
func keepSingleQR(cards []Card) []Card {
	seen := false
	for i := range cards {
		if !cards[i].QR {
			continue
		}
		if seen {
			cards[i].QR = false
		} else {
			seen = true
		}
	}
	return cards
}

// hasQRFace 判断一组牌中是否有指定牌面的带二维码牌。
func hasQRFace(cards []Card, face Card) bool {
	for _, c := range cards {
		if c.QR && sameFace(c, face) {
			return true
		}
	}
	return false
}

func quadCards(hand []Card) []Card {
	var quads []Card
	for card, count := range CountByFace(hand) {
		if count == 4 {
			quads = append(quads, card)
		}
	}
	sortHand(quads)
	return quads
}

// dealtQuads 记录发牌时即已四张齐全的牌面，只有这些组合可声明为垅。
func dealtQuads(hand []Card) map[Card]bool {
	quads := make(map[Card]bool)
	for card, count := range CountByFace(hand) {
		if count == 4 {
			quads[card] = true
		}
	}
	return quads
}

func sameSuit(cards []Card) bool {
	if len(cards) == 0 {
		return true
	}
	for _, card := range cards[1:] {
		if card.Suit != cards[0].Suit {
			return false
		}
	}
	return true
}

// chiOptions 返回所有能与翻牌/舍牌组成吃组合的两张手牌：
// 同大小写的相连列/二七十，或同点大小写混合（全相同属碰，不算吃）。
// 坎不可拆，手中成坎的牌不参与吃。按包含舍牌的合法吃形状反推，避免枚举全部两牌组合。
func chiOptions(hand []Card, d Card) [][2]Card {
	if !d.Valid() {
		return nil
	}
	counts := CountByFace(hand)
	var result [][2]Card
	addPair := func(a, b Card) {
		// 坎不可拆：手牌中同面三张（坎）不能拆出一张参与吃。
		if counts[a] >= 3 || counts[b] >= 3 {
			return
		}
		if a == b {
			if counts[a] < 2 {
				return
			}
		} else if counts[a] < 1 || counts[b] < 1 {
			return
		}
		result = append(result, [2]Card{a, b})
	}

	// 相连列/二七十：舍牌所在列的另外两张。
	for _, ranks := range runPatterns {
		contains := false
		for _, rank := range ranks {
			if rank == d.Rank {
				contains = true
				break
			}
		}
		if !contains {
			continue
		}
		var pair [2]Card
		pos := 0
		for _, rank := range ranks {
			if rank == d.Rank {
				continue
			}
			pair[pos] = Card{Suit: d.Suit, Rank: rank}
			pos++
		}
		addPair(pair[0], pair[1])
	}

	// 同点吃：补一张同点另一种大小写，或补两张对侧大小写。
	lower := Card{Suit: SuitLower, Rank: d.Rank}
	upper := Card{Suit: SuitUpper, Rank: d.Rank}
	addPair(lower, upper)
	opposite := upper
	if d.Suit == SuitUpper {
		opposite = lower
	}
	addPair(opposite, opposite)
	return result
}

func matchChiOption(options [][2]Card, chosen []Card) bool {
	return matchChiOptionIndex(options, chosen) >= 0
}

func matchChiOptionIndex(options [][2]Card, chosen []Card) int {
	if len(chosen) != 2 {
		return -1
	}
	want := [2]Card{chosen[0].Face(), chosen[1].Face()}
	for i, opt := range options {
		a, b := opt[0].Face(), opt[1].Face()
		if (a == want[0] && b == want[1]) || (a == want[1] && b == want[0]) {
			return i
		}
	}
	return -1
}

// chiOptionsWithCompare 为每种吃法计算可整列移入明牌的比牌候选。
func chiOptionsWithCompare(hand []Card, d Card) ([][2]Card, [][][3]Card) {
	pairs := chiOptions(hand, d)
	compares := make([][][3]Card, len(pairs))
	for i, pair := range pairs {
		compares[i] = compareColumns(hand, pair, d)
	}
	return pairs, compares
}

// compareColumns 枚举吃牌后手牌中“包含与舍牌同面牌”的完整列（3 张）。
// 相连列与同点吃都参与比牌；坎不算列，也不会为比牌拆坎。
func compareColumns(hand []Card, used [2]Card, d Card) [][3]Card {
	chi := []Card{used[0], used[1], d}
	if !isRun(chi) && !isSameRankChi(chi) {
		return nil
	}
	// 先扣掉吃牌用掉的两张，再按合法列形状反推，避免枚举 C(m,3) 组合。
	cnt, ok := buildHandCounts(hand)
	if !ok {
		return nil
	}
	for _, card := range used {
		s, r := suitIndex(card.Suit), int(card.Rank)
		if cnt[s][r] == 0 {
			return nil
		}
		cnt[s][r]--
	}

	var result [][3]Card
	appendTriple := func(triple [3]Card) {
		sortCards3(&triple)
		result = append(result, triple)
	}

	for _, ranks := range runPatterns {
		contains := false
		for _, rank := range ranks {
			if rank == d.Rank {
				contains = true
				break
			}
		}
		if !contains {
			continue
		}
		var triple [3]Card
		available := true
		for i, rank := range ranks {
			triple[i] = Card{Suit: d.Suit, Rank: rank}
			n := cnt[suitIndex(d.Suit)][int(rank)]
			// 坎不可拆：比牌整列同样不能使用手中成坎的牌。
			if n == 0 || n >= 3 {
				available = false
				break
			}
		}
		if available {
			appendTriple(triple)
		}
	}

	// 同点吃列：大小写混合，且必须包含与舍牌同面的一张；不拆坎。
	lower := Card{Suit: SuitLower, Rank: d.Rank}
	upper := Card{Suit: SuitUpper, Rank: d.Rank}
	lowerCount := cnt[suitIndex(SuitLower)][int(d.Rank)]
	upperCount := cnt[suitIndex(SuitUpper)][int(d.Rank)]
	if lowerCount == 2 && upperCount >= 1 && upperCount < 3 {
		appendTriple([3]Card{lower, lower, upper})
	}
	if lowerCount >= 1 && lowerCount < 3 && upperCount == 2 {
		appendTriple([3]Card{lower, upper, upper})
	}
	return result
}

// sameFaceRemains 判断扣除吃牌用掉的两张后，手中是否仍留有与舍牌同面的牌。
func sameFaceRemains(hand []Card, used [2]Card, d Card) bool {
	count := 0
	for _, card := range hand {
		if sameFace(card, d) {
			count++
		}
	}
	for _, card := range used {
		if sameFace(card, d) {
			count--
		}
	}
	return count > 0
}

func matchCompareOption(options [][3]Card, chosen []Card) ([3]Card, bool) {
	if len(chosen) != 3 {
		return [3]Card{}, false
	}
	key := [3]Card{chosen[0].Face(), chosen[1].Face(), chosen[2].Face()}
	sortCards3(&key)
	for _, opt := range options {
		norm := [3]Card{opt[0].Face(), opt[1].Face(), opt[2].Face()}
		if norm == key {
			return opt, true
		}
	}
	return [3]Card{}, false
}

func sortCards3(cards *[3]Card) {
	for i := 1; i < len(cards); i++ {
		for j := i; j > 0; j-- {
			a, b := cards[j-1], cards[j]
			if a.Suit > b.Suit || (a.Suit == b.Suit && a.Rank > b.Rank) {
				cards[j-1], cards[j] = b, a
				continue
			}
			break
		}
	}
}
