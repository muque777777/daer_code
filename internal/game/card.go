package game

import (
	"fmt"
	"math/rand"
)

// Suit 表示字牌的大小写。
type Suit int

const (
	// SuitLower 小写「一~十」。
	SuitLower Suit = 1
	// SuitUpper 大写「壹~拾」。
	SuitUpper Suit = 2
)

// Rank 是字牌点数，取值 1..10。
type Rank int

const (
	RankMin Rank = 1
	RankMax Rank = 10
)

// Card 是一张字牌，由大小写与点数唯一确定。物理上每种牌有 4 张。
// QR 标记该物理牌是否带二维码；牌面逻辑一律忽略该字段，只按 Suit/Rank 比较。
type Card struct {
	Suit Suit
	Rank Rank
	QR   bool
}

// Face 返回不带二维码标记的同面牌，用于所有按牌面的比较与统计。
func (c Card) Face() Card {
	c.QR = false
	return c
}

// IsRed 判断是否为红牌：大小写的 2、7、10。
func (c Card) IsRed() bool {
	return c.Rank == 2 || c.Rank == 7 || c.Rank == 10
}

// IsBlack 判断是否为黑牌。
func (c Card) IsBlack() bool { return !c.IsRed() }

// IsUpper 判断是否为大字。
func (c Card) IsUpper() bool { return c.Suit == SuitUpper }

// Valid 判断牌面是否合法。
func (c Card) Valid() bool {
	return (c.Suit == SuitLower || c.Suit == SuitUpper) && c.Rank >= RankMin && c.Rank <= RankMax
}

// String 返回便于日志阅读的牌面文本。
func (c Card) String() string {
	lower := []string{"一", "二", "三", "四", "五", "六", "七", "八", "九", "十"}
	upper := []string{"壹", "贰", "叁", "肆", "伍", "陆", "柒", "捌", "玖", "拾"}
	idx := int(c.Rank) - 1
	if idx < 0 || idx >= 10 {
		return fmt.Sprintf("?%d", c.Rank)
	}
	if c.Suit == SuitUpper {
		return upper[idx]
	}
	return lower[idx]
}

// DeckPerCard 是每种牌面的张数。
const DeckPerCard = 4

// TotalCards 是一副牌的牌数（20 种牌面 × 4 张 = 80）。
const TotalCards = 20 * DeckPerCard

// NewDeck 生成一副完整的 80 张牌。
func NewDeck() []Card {
	deck := make([]Card, 0, TotalCards)
	for _, suit := range []Suit{SuitLower, SuitUpper} {
		for r := RankMin; r <= RankMax; r++ {
			for i := 0; i < DeckPerCard; i++ {
				deck = append(deck, Card{Suit: suit, Rank: r})
			}
		}
	}
	return deck
}

// Shuffle 使用给定随机源原地洗牌。
func Shuffle(deck []Card, r *rand.Rand) {
	if r == nil {
		r = rand.New(rand.NewSource(1))
	}
	r.Shuffle(len(deck), func(i, j int) {
		deck[i], deck[j] = deck[j], deck[i]
	})
}

// CountByFace 统计每种牌面的数量，key 为 Suit*100+Rank；二维码标记不参与统计。
func CountByFace(cards []Card) map[Card]int {
	m := make(map[Card]int, len(cards))
	for _, c := range cards {
		m[c.Face()]++
	}
	return m
}

// EnsureQRCards 保证小一与大拾各有一张带二维码，同时保留预设牌堆已有的标记。
// 用于后台注入的牌堆：预设可能只标了其中一张。
func EnsureQRCards(deck []Card) {
	markedLower, markedUpper := false, false
	for _, card := range deck {
		if !card.QR {
			continue
		}
		if card.Suit == SuitLower && card.Rank == 1 {
			markedLower = true
		}
		if card.Suit == SuitUpper && card.Rank == 10 {
			markedUpper = true
		}
	}
	for i := range deck {
		card := &deck[i]
		if card.QR {
			continue
		}
		if !markedLower && card.Suit == SuitLower && card.Rank == 1 {
			card.QR = true
			markedLower = true
		} else if !markedUpper && card.Suit == SuitUpper && card.Rank == 10 {
			card.QR = true
			markedUpper = true
		}
		if markedLower && markedUpper {
			return
		}
	}
}

// MarkQRCards 为小一与大拾各指定一张带二维码的物理牌，用于二维码名堂。
// 应在洗牌后调用，使带码牌随机分布。
func MarkQRCards(deck []Card) {
	lowerOne, upperTen := false, false
	for i := range deck {
		c := &deck[i]
		if c.Suit == SuitLower && c.Rank == 1 && !lowerOne {
			c.QR = true
			lowerOne = true
		} else if c.Suit == SuitUpper && c.Rank == 10 && !upperTen {
			c.QR = true
			upperTen = true
		}
		if lowerOne && upperTen {
			return
		}
	}
}
