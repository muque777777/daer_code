package game

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
)

// DemoPresets 是后台可选的预设牌堆名称。
var DemoPresets = []string{"tianhu", "black", "three", "kun", "red", "circle", "qr"}

// ValidateDeck 校验一副完整牌堆：80 张、每种牌面不超过 4 张、牌面合法。
func ValidateDeck(cards []Card) error {
	if len(cards) != 80 {
		return fmt.Errorf("牌堆应为 80 张，当前 %d 张", len(cards))
	}
	counts := make(map[Card]int, 20)
	for _, card := range cards {
		if !card.Valid() {
			return fmt.Errorf("非法牌面: %+v", card)
		}
		face := card.Face()
		counts[face]++
		if counts[face] > DeckPerCard {
			return fmt.Errorf("牌面 %s 超过 %d 张", face.String(), DeckPerCard)
		}
	}
	return nil
}

// DeckCards 解析后台保存的 80 张牌堆 JSON。
func DeckCards(raw []byte) ([]Card, error) {
	var cards []Card
	if err := json.Unmarshal(raw, &cards); err != nil {
		return nil, err
	}
	if err := ValidateDeck(cards); err != nil {
		return nil, err
	}
	return cards, nil
}

// DeckFromJSON 是 DeckCards 的便捷包装。
func DeckFromJSON(raw json.RawMessage) ([]Card, error) { return DeckCards([]byte(raw)) }

// RelativeDeck 把按实际座位排列的牌堆转成「庄家/下家/上家」相对排列，
// 供后台按 round_id 复用某局手牌；牌墙保持不动。
func RelativeDeck(cards []Card, dealer int) []Card {
	dealer %= 3
	if dealer < 0 {
		dealer += 3
	}
	return RotateDeck(cards, (3-dealer)%3)
}

// SplitRoundDeal 把按「庄家/下家/上家」相对排列的 80 张发牌记录还原为
// 实际座位的三家初始手牌与牌墙摸牌顺序；牌墙 wall[0] 先摸，最后一张为海底。
func SplitRoundDeal(relative []Card, dealer int) (hands [3][]Card, wall []Card, ok bool) {
	if len(relative) != 80 || dealer < 0 || dealer >= 3 {
		return hands, nil, false
	}
	cards := RotateDeck(relative, dealer)
	for seat := 0; seat < 3; seat++ {
		hands[seat] = append([]Card(nil), cards[seat*20:(seat+1)*20]...)
	}
	wall = append([]Card(nil), cards[60:]...)
	return hands, wall, true
}

// RotateDeck 把以“庄家/下家/上家”排列的牌堆旋转到实际庄家座位。
// cards 前 60 张按每 20 张一个座位排列，后 20 张为牌墙。
func RotateDeck(cards []Card, dealer int) []Card {
	if len(cards) != 80 {
		return cards
	}
	if dealer < 0 || dealer >= 3 {
		dealer = 0
	}
	out := make([]Card, 80)
	for i := 0; i < 3; i++ {
		dst := (dealer + i) % 3
		copy(out[dst*20:(dst+1)*20], cards[i*20:(i+1)*20])
	}
	copy(out[60:], cards[60:])
	return out
}

// DemoDeck 按预设名生成牌堆，并按实际庄家旋转座位块。
// 预设以庄家为座位 0 排列：前 20 张庄家、20 张下家、20 张上家，后 20 张牌墙。
func DemoDeck(preset string, dealer int) ([]Card, bool) {
	base, ok := buildDemoDeck(preset)
	if !ok {
		return nil, false
	}
	return RotateDeck(base, dealer), true
}

// DeckHash 返回牌堆的稳定摘要，用于发牌记录去重与核对。
func DeckHash(cards []Card) string {
	data, _ := json.Marshal(cards)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:8])
}

func buildDemoDeck(preset string) ([]Card, bool) {
	switch preset {
	case "tianhu", "black":
		hand := concat(
			repeatCard(lower(1), 3), repeatCard(lower(3), 3), repeatCard(lower(4), 3),
			repeatCard(lower(5), 3), repeatCard(lower(6), 3), repeatCard(lower(8), 3),
			repeatCard(lower(9), 2),
		)
		return buildDeck(hand, []Card{lower(9)})
	case "red":
		hand := concat(
			repeatCard(lower(1), 3), repeatCard(lower(3), 3), repeatCard(lower(4), 3),
			repeatCard(lower(5), 3), repeatCard(lower(6), 3), repeatCard(lower(8), 3),
			repeatCard(lower(9), 2),
		)
		// 庄家首摸胡牌后，墙头变为大贰，红底判定命中。
		return buildDeck(hand, []Card{lower(9), upper(2)})
	case "three":
		hand := concat(
			repeatCard(lower(1), 4), repeatCard(lower(3), 4), repeatCard(lower(4), 4),
			repeatCard(lower(5), 2), repeatCard(lower(6), 2), repeatCard(lower(9), 2), repeatCard(upper(1), 2),
		)
		return buildDeck(hand, nil)
	case "kun":
		hand := concat(
			repeatCard(lower(1), 3), repeatCard(lower(3), 3), repeatCard(lower(5), 3),
			repeatCard(upper(1), 3), repeatCard(upper(3), 3), repeatCard(upper(4), 3),
			repeatCard(lower(6), 2),
		)
		return buildDeck(hand, []Card{lower(6)})
	case "circle":
		hand := concat(
			repeatCard(upper(2), 3), repeatCard(lower(1), 3), repeatCard(lower(3), 3),
			repeatCard(lower(5), 3), repeatCard(upper(4), 3), repeatCard(upper(6), 3),
			repeatCard(lower(9), 2),
		)
		return buildDeck(hand, []Card{lower(9)})
	case "qr":
		qrCard := lower(1)
		qrCard.QR = true
		hand := concat(
			[]Card{qrCard}, repeatCard(lower(1), 2),
			repeatCard(lower(3), 3), repeatCard(lower(5), 3),
			repeatCard(upper(1), 3), repeatCard(upper(4), 3), repeatCard(upper(6), 3),
			repeatCard(lower(9), 2),
		)
		return buildDeck(hand, []Card{lower(9)})
	default:
		return nil, false
	}
}

// buildDeck 用庄家手牌与墙头构造完整牌堆；另外两家与剩余牌墙从剩余牌中按顺序补齐。
// 墙头牌从剩余牌中扣除，因此整副牌仍为 80 张。
func buildDeck(dealerHand []Card, wallHead []Card) ([]Card, bool) {
	if len(dealerHand) != 20 || len(wallHead) > 20 {
		return nil, false
	}
	handCounts := make(map[Card]int, 24)
	for _, card := range dealerHand {
		if !card.Valid() {
			return nil, false
		}
		handCounts[card.Face()]++
		if handCounts[card.Face()] > DeckPerCard {
			return nil, false
		}
	}
	remaining := make([]Card, 0, 60)
	for _, card := range NewDeck() {
		face := card.Face()
		if handCounts[face] > 0 {
			handCounts[face]--
			continue
		}
		remaining = append(remaining, card)
	}
	// 墙头按顺序从剩余牌中取出，保证每种牌面不超过 4 张。
	for _, card := range wallHead {
		if !card.Valid() {
			return nil, false
		}
		found := -1
		for i, avail := range remaining {
			if avail.Face() == card.Face() {
				found = i
				break
			}
		}
		if found < 0 {
			return nil, false
		}
		remaining = append(remaining[:found], remaining[found+1:]...)
	}
	if len(remaining) != 60-len(wallHead) {
		return nil, false
	}
	hand1 := append([]Card(nil), remaining[:20]...)
	hand2 := append([]Card(nil), remaining[20:40]...)
	rest := remaining[40:]
	wall := append([]Card(nil), wallHead...)
	wall = append(wall, rest...)
	out := concat(dealerHand, hand1, hand2, wall)
	if ValidateDeck(out) != nil {
		return nil, false
	}
	return out, true
}

func lower(rank Rank) Card { return Card{Suit: SuitLower, Rank: rank} }
func upper(rank Rank) Card { return Card{Suit: SuitUpper, Rank: rank} }

func repeatCard(card Card, n int) []Card {
	out := make([]Card, n)
	for i := range out {
		out[i] = card
	}
	return out
}

func concat(groups ...[]Card) []Card {
	total := 0
	for _, group := range groups {
		total += len(group)
	}
	out := make([]Card, 0, total)
	for _, group := range groups {
		out = append(out, group...)
	}
	return out
}
