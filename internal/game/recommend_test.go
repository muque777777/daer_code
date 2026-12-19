package game

import "testing"

func tripleHand(ranks ...Rank) []Card {
	var out []Card
	for _, r := range ranks {
		out = append(out, repeatCards(Card{Suit: SuitLower, Rank: r}, 3)...)
	}
	return out
}

func TestRecommendSelfDrawWin(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	p := e.players[0]
	p.Hand = tripleHand(1, 2, 3, 4, 5, 6, 7)
	e.turn.justDrew = true

	rec := e.RecommendationFor(0)
	if rec == nil || rec.Action != RecommendSelfDrawWin {
		t.Fatalf("应推荐自摸，实际 %+v", rec)
	}
}

func TestRecommendDiscardKeepsReady(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	p := e.players[0]
	p.Hand = append(tripleHand(1, 2, 3, 4, 5, 6), repeatCards(Card{Suit: SuitLower, Rank: 7}, 2)...)
	p.Hand = append(p.Hand, Card{Suit: SuitLower, Rank: 8})
	e.turn.justDrew = true

	rec := e.RecommendationFor(0)
	if rec == nil || rec.Action != RecommendDiscard {
		t.Fatalf("应推荐打牌，实际 %+v", rec)
	}
	if rec.Card != (Card{Suit: SuitLower, Rank: 8}) {
		t.Fatalf("应打出孤张八，实际 %v", rec.Card)
	}
	if rec.Score < 100000 {
		t.Fatalf("打出孤张后应下叫，实际 score=%d", rec.Score)
	}
}

func TestRecommendDeclareQuadFirst(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	p := e.players[0]
	p.Hand = repeatCards(Card{Suit: SuitLower, Rank: 1}, 4)
	p.Hand = append(p.Hand, tripleHand(2, 3, 4, 5, 6)...)
	p.Hand = append(p.Hand, Card{Suit: SuitLower, Rank: 7}, Card{Suit: SuitLower, Rank: 8})
	e.turn.justDrew = true

	rec := e.RecommendationFor(0)
	if rec == nil || rec.Action != RecommendDeclareQuad {
		t.Fatalf("有坎时应优先推荐招/垅，实际 %+v", rec)
	}
	if rec.Card != (Card{Suit: SuitLower, Rank: 1}) {
		t.Fatalf("推荐招/垅牌错误: %v", rec.Card)
	}
}

func TestRecommendHuBeforeClaim(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	e.turn.phase = PhaseClaiming
	e.turn.current = 1
	e.turn.awaiting = false
	e.claim.lastDiscard = []Card{{Suit: SuitLower, Rank: 3}}
	e.claim.lastDiscardSeat = 1
	e.claim.pending = map[int]ClaimOptions{
		0: {CanHu: true, CanZhao: true, CanPeng: true},
	}
	e.claim.responded = map[int]bool{}

	rec := e.RecommendationFor(0)
	if rec == nil || rec.Action != RecommendClaimHu {
		t.Fatalf("能胡时应优先推荐胡，实际 %+v", rec)
	}
}

func TestRecommendChiWhenItMakesReady(t *testing.T) {
	e := controlledEngine(DefaultRuleConfig())
	e.turn.phase = PhaseClaiming
	e.turn.current = 1
	e.turn.awaiting = false
	e.claim.lastDiscard = []Card{{Suit: SuitLower, Rank: 3}}
	e.claim.lastDiscardSeat = 1
	e.claim.pending = map[int]ClaimOptions{
		0: {
			CanChi:            true,
			ChiOptions:        [][2]Card{{{Suit: SuitLower, Rank: 1}, {Suit: SuitLower, Rank: 2}}},
			ChiCompareOptions: make([][][3]Card, 1),
		},
	}
	e.claim.responded = map[int]bool{}
	p := e.players[0]
	p.Hand = tripleHand(4, 5, 6, 7, 8)
	p.Hand = append(p.Hand, repeatCards(Card{Suit: SuitLower, Rank: 9}, 2)...)
	p.Hand = append(p.Hand, Card{Suit: SuitLower, Rank: 10})
	p.Hand = append(p.Hand, Card{Suit: SuitLower, Rank: 1}, Card{Suit: SuitLower, Rank: 2})

	rec := e.RecommendationFor(0)
	if rec == nil || rec.Action != RecommendClaimChi {
		t.Fatalf("吃后能下叫时应推荐吃，实际 %+v", rec)
	}
	if len(rec.Cards) != 2 {
		t.Fatalf("吃牌推荐应带两张手牌: %+v", rec.Cards)
	}
}
