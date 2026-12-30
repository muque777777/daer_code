package game

import (
	"math/rand"
	"testing"
)

// analyzeLegacy 是重构前基于 map 的拆牌实现，仅作为对拍基准保留在测试中。
func analyzeLegacy(concealed []Card, melds []Meld) (HandAnalysis, bool) {
	needSlots := WinSlots - len(melds)
	if needSlots < 0 {
		return HandAnalysis{}, false
	}
	hasFourCardMeld := false
	for _, m := range melds {
		if m.Kind.IsQuad() || (m.Kind == MeldChi && len(m.Cards) == 4) {
			hasFourCardMeld = true
			break
		}
	}

	expected := needSlots * 3
	pairNeeded := false
	switch len(concealed) {
	case expected:
	case expected - 1:
		if !hasFourCardMeld {
			return HandAnalysis{}, false
		}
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
		ok              bool
		handScore       int
		concealedGroups []Meld
	)
	if pairNeeded {
		ok, handScore, concealedGroups = decomposeWithPairLegacy(concealed, needSlots)
	} else {
		ok, handScore, concealedGroups = decomposeMaxLegacy(concealed, needSlots)
	}
	if !ok {
		return HandAnalysis{}, false
	}
	groups = append(groups, concealedGroups...)
	return HandAnalysis{HuShu: meldScore + handScore, Groups: groups}, true
}

func decomposeMaxLegacy(cards []Card, need int) (bool, int, []Meld) {
	cnt := make(map[Card]int, len(cards))
	for _, c := range cards {
		if !c.Valid() {
			return false, 0, nil
		}
		cnt[c]++
		if cnt[c] > 3 {
			return false, 0, nil
		}
	}
	return recDecomposeLegacy(cnt, need)
}

func decomposeWithPairLegacy(cards []Card, need int) (bool, int, []Meld) {
	if need < 1 || len(cards) != need*3-1 {
		return false, 0, nil
	}
	cnt := make(map[Card]int, len(cards))
	for _, c := range cards {
		if !c.Valid() {
			return false, 0, nil
		}
		cnt[c]++
		if cnt[c] > 3 {
			return false, 0, nil
		}
	}

	faces := make([]Card, 0, len(cnt))
	for card := range cnt {
		faces = append(faces, card)
	}
	sortCards(faces)

	best := -1
	var bestGroups []Meld
	for _, card := range faces {
		if cnt[card] != 2 {
			continue
		}
		cnt[card] -= 2
		ok, score, groups := recDecomposeLegacy(cnt, need-1)
		cnt[card] += 2
		if !ok || score <= best {
			continue
		}
		best = score
		bestGroups = append([]Meld{{Kind: MeldPair, Cards: []Card{card, card}}}, groups...)
	}
	if best < 0 {
		return false, 0, nil
	}
	return true, best, bestGroups
}

func recDecomposeLegacy(cnt map[Card]int, need int) (bool, int, []Meld) {
	if need == 0 {
		for _, v := range cnt {
			if v != 0 {
				return false, 0, nil
			}
		}
		return true, 0, nil
	}

	min, found := minCardLegacy(cnt)
	if !found {
		return false, 0, nil
	}

	if cnt[min] >= 3 {
		cnt[min] -= 3
		ok, rest, restGroups := recDecomposeLegacy(cnt, need-1)
		cnt[min] += 3
		if !ok {
			return false, 0, nil
		}
		groups := append([]Meld{{Kind: MeldKan, Cards: []Card{min, min, min}}}, restGroups...)
		return true, meldHu(MeldKan, min) + rest, groups
	}

	best := -1
	var bestGroups []Meld
	tryGroup := func(group []Card) {
		for _, card := range group {
			if cnt[card] >= 3 {
				return
			}
		}
		for _, card := range group {
			cnt[card]--
		}
		ok, rest, restGroups := recDecomposeLegacy(cnt, need-1)
		for _, card := range group {
			cnt[card]++
		}
		if !ok {
			return
		}
		hu := runHu(group) + rest
		if hu > best {
			best = hu
			bestGroups = append([]Meld{{Kind: MeldChi, Cards: group}}, restGroups...)
		}
	}

	forEachRunWithCardLegacy(min, tryGroup)

	lower := Card{Suit: SuitLower, Rank: min.Rank}
	upper := Card{Suit: SuitUpper, Rank: min.Rank}
	for _, needCounts := range [][2]int{{2, 1}, {1, 2}} {
		if cnt[lower] < needCounts[0] || cnt[upper] < needCounts[1] {
			continue
		}
		group := make([]Card, 0, 3)
		for i := 0; i < needCounts[0]; i++ {
			group = append(group, lower)
		}
		for i := 0; i < needCounts[1]; i++ {
			group = append(group, upper)
		}
		tryGroup(group)
	}

	if best < 0 {
		return false, 0, nil
	}
	return true, best, bestGroups
}

func forEachRunWithCardLegacy(min Card, visit func([]Card)) {
	tryPattern := func(r0, r1, r2 Rank) {
		ranks := [3]Rank{r0, r1, r2}
		minPos := -1
		for i, rank := range ranks {
			if rank == min.Rank {
				minPos = i
				break
			}
		}
		if minPos < 0 {
			return
		}
		run := make([]Card, 3)
		for i, rank := range ranks {
			run[i] = Card{Suit: min.Suit, Rank: rank}
		}
		run[minPos] = min
		visit(run)
	}

	for start := RankMin; start+2 <= RankMax; start++ {
		tryPattern(start, start+1, start+2)
	}
	tryPattern(2, 7, 10)
}

func minCardLegacy(cnt map[Card]int) (Card, bool) {
	var (
		found bool
		best  Card
	)
	for card, n := range cnt {
		if n <= 0 {
			continue
		}
		if !found || card.Suit < best.Suit || (card.Suit == best.Suit && card.Rank < best.Rank) {
			best = card
			found = true
		}
	}
	return best, found
}

func sortCards(cards []Card) {
	for i := 1; i < len(cards); i++ {
		for j := i; j > 0; j-- {
			if cards[j].Suit > cards[j-1].Suit ||
				(cards[j].Suit == cards[j-1].Suit && cards[j].Rank >= cards[j-1].Rank) {
				break
			}
			cards[j], cards[j-1] = cards[j-1], cards[j]
		}
	}
}

// TestAnalyzeMatchesLegacy 用随机手牌对拍新旧拆牌实现，确保 ok 与胡数完全一致。
func TestAnalyzeMatchesLegacy(t *testing.T) {
	rng := rand.New(rand.NewSource(20261202))

	const structured = 100000
	for i := 0; i < structured; i++ {
		hand := randomStructuredHand(rng, 21)
		compareAnalyze(t, hand, nil)
	}

	const meldCases = 5000
	for i := 0; i < meldCases; i++ {
		meld := randomMeld(rng)
		// 四张列多带的一张不计入 21 张槽位：手牌仍可为 6 组，或 5 组 + 将牌。
		remaining := 3 * (WinSlots - 1)
		if len(meld.Cards) == 4 && rng.Intn(2) == 0 {
			remaining--
		}
		hand := randomStructuredHand(rng, remaining)
		compareAnalyze(t, hand, []Meld{meld})
	}

	const arbitrary = 20000
	for i := 0; i < arbitrary; i++ {
		hand := randomArbitraryHand(rng, 21)
		compareAnalyze(t, hand, nil)
	}
}

func compareAnalyze(t *testing.T, hand []Card, melds []Meld) {
	t.Helper()
	want, wantOK := analyzeLegacy(hand, melds)
	got, gotOK := Analyze(hand, melds)
	if gotOK != wantOK || (gotOK && got.HuShu != want.HuShu) {
		t.Fatalf("拆牌不一致 hand=%v melds=%v: got=(%d,%v) want=(%d,%v)", hand, melds, got.HuShu, gotOK, want.HuShu, wantOK)
	}
}

// randomStructuredHand 生成由合法列/坎/同点吃拼成的手牌，便于覆盖成型路径。
func randomStructuredHand(rng *rand.Rand, size int) []Card {
	var cnt [2][11]int
	place := func(cards [3]Card) bool {
		for _, card := range cards {
			s, r := suitIndex(card.Suit), int(card.Rank)
			if cnt[s][r] >= 3 {
				return false
			}
		}
		for _, card := range cards {
			cnt[suitIndex(card.Suit)][int(card.Rank)]++
		}
		return true
	}

	groups := size / 3
	paired := size%3 == 2

	for attempt := 0; attempt < 200; attempt++ {
		cnt = [2][11]int{}
		ok := true
		for g := 0; g < groups; g++ {
			placed := false
			for tries := 0; tries < 30 && !placed; tries++ {
				placed = place(randomGroup(rng))
			}
			if !placed {
				ok = false
				break
			}
		}
		if !ok {
			continue
		}
		if paired {
			placed := false
			for tries := 0; tries < 30 && !placed; tries++ {
				face := randomFace(rng)
				s, r := suitIndex(face.Suit), int(face.Rank)
				if cnt[s][r] <= 1 {
					cnt[s][r] += 2
					placed = true
				}
			}
			if !placed {
				continue
			}
		}
		return flattenCounts(&cnt)
	}
	return flattenCounts(&cnt)
}

func randomGroup(rng *rand.Rand) [3]Card {
	switch rng.Intn(3) {
	case 0:
		face := randomFace(rng)
		return [3]Card{face, face, face}
	case 1:
		suit := randomSuit(rng)
		pattern := runPatterns[rng.Intn(len(runPatterns))]
		return [3]Card{{Suit: suit, Rank: pattern[0]}, {Suit: suit, Rank: pattern[1]}, {Suit: suit, Rank: pattern[2]}}
	default:
		rank := randomRank(rng)
		lower := Card{Suit: SuitLower, Rank: rank}
		upper := Card{Suit: SuitUpper, Rank: rank}
		if rng.Intn(2) == 0 {
			return [3]Card{lower, lower, upper}
		}
		return [3]Card{lower, upper, upper}
	}
}

func randomMeld(rng *rand.Rand) Meld {
	switch rng.Intn(3) {
	case 0:
		face := randomFace(rng)
		return Meld{Kind: MeldPeng, Cards: []Card{face, face, face}}
	case 1:
		face := randomFace(rng)
		return Meld{Kind: MeldKan, Cards: []Card{face, face, face, face}}
	default:
		group := randomGroup(rng)
		// 三张相同的组不是合法吃，换成顺子。
		if group[0] == group[1] && group[1] == group[2] {
			suit := randomSuit(rng)
			pattern := runPatterns[rng.Intn(8)]
			group = [3]Card{{Suit: suit, Rank: pattern[0]}, {Suit: suit, Rank: pattern[1]}, {Suit: suit, Rank: pattern[2]}}
		}
		return Meld{Kind: MeldChi, Cards: group[:]}
	}
}

func randomFace(rng *rand.Rand) Card {
	return Card{Suit: randomSuit(rng), Rank: randomRank(rng)}
}

func randomSuit(rng *rand.Rand) Suit {
	if rng.Intn(2) == 0 {
		return SuitLower
	}
	return SuitUpper
}

func randomRank(rng *rand.Rand) Rank {
	return Rank(int(RankMin) + rng.Intn(int(RankMax-RankMin+1)))
}

func randomArbitraryHand(rng *rand.Rand, size int) []Card {
	var cnt [2][11]int
	hand := make([]Card, 0, size)
	for len(hand) < size {
		card := randomFace(rng)
		s, r := suitIndex(card.Suit), int(card.Rank)
		if cnt[s][r] >= 4 {
			continue
		}
		cnt[s][r]++
		hand = append(hand, card)
	}
	return hand
}

func flattenCounts(cnt *[2][11]int) []Card {
	hand := make([]Card, 0, 21)
	for s := 0; s < len(cnt); s++ {
		for r := int(RankMin); r <= int(RankMax); r++ {
			for i := 0; i < cnt[s][r]; i++ {
				hand = append(hand, Card{Suit: Suit(s + int(SuitLower)), Rank: Rank(r)})
			}
		}
	}
	return hand
}
