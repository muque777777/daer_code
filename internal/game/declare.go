package game

import "time"

// CanDeclareBao 判断座位在发牌声明阶段是否满足爆牌条件：
// 当前 20 张手牌再进任意 1 张即可成牌（下叫）。发牌时即凑齐的四张按垅计入。
func (e *Engine) CanDeclareBao(seat int) bool {
	if e.turn.phase != PhaseDeclaring || seat < 0 || seat >= len(e.players) {
		return false
	}
	p := e.players[seat]
	if p.Out || p.DeclareResponded {
		return false
	}
	hand, melds := declarationShape(p)
	counts := CountByFace(hand)
	for suit := SuitLower; suit <= SuitUpper; suit++ {
		for rank := RankMin; rank <= RankMax; rank++ {
			card := Card{Suit: suit, Rank: rank}
			if counts[card] >= DeckPerCard {
				continue
			}
			trial := append(append([]Card(nil), hand...), card)
			if ok, _ := CanWin(trial, melds); ok {
				return true
			}
		}
	}
	return false
}

// DeclareBao 在发牌声明阶段宣布爆牌（叫牌）。
func (e *Engine) DeclareBao(seat int) error {
	if e.turn.phase == PhaseFinished {
		return ErrGameFinished
	}
	if e.turn.phase != PhaseDeclaring {
		return ErrWrongPhase
	}
	if seat < 0 || seat >= len(e.players) {
		return ErrCannotClaim
	}
	p := e.players[seat]
	if p.DeclareResponded {
		return ErrCannotClaim
	}
	if !e.CanDeclareBao(seat) {
		return ErrCannotBao
	}
	p.Bao = true
	p.DeclareResponded = true
	e.recordAction("bao", seat, nil, -1, "爆牌")
	e.maybeFinishDeclaring()
	return nil
}

// DeclineBao 在发牌声明阶段放弃爆牌。
func (e *Engine) DeclineBao(seat int) error {
	if e.turn.phase == PhaseFinished {
		return ErrGameFinished
	}
	if e.turn.phase != PhaseDeclaring {
		return ErrWrongPhase
	}
	if seat < 0 || seat >= len(e.players) {
		return ErrCannotClaim
	}
	p := e.players[seat]
	if p.DeclareResponded {
		return ErrCannotClaim
	}
	p.DeclareResponded = true
	e.recordAction("pass", seat, nil, -1, "放弃爆牌")
	e.maybeFinishDeclaring()
	return nil
}

// ExpireDeclare 声明阶段超时：未示众的起手垅自动示众，未表态的座位视为放弃，并推进到行牌阶段。
func (e *Engine) ExpireDeclare(now time.Time) bool {
	if e.turn.phase != PhaseDeclaring || e.declare.expiry.IsZero() || now.Before(e.declare.expiry) {
		return false
	}
	for _, p := range e.players {
		e.revealRemainingLongs(p)
		if !p.DeclareResponded {
			p.DeclareResponded = true
			e.recordAction("pass", p.Seat, nil, -1, "声明超时放弃爆牌")
		}
	}
	e.finishDeclaring()
	return true
}

func (e *Engine) armDeclareDeadline() {
	if e.turn.phase == PhaseDeclaring && e.declare.timeout > 0 {
		e.declare.expiry = time.Now().Add(e.declare.timeout)
		return
	}
	e.declare.expiry = time.Time{}
}

func (e *Engine) maybeFinishDeclaring() {
	for _, p := range e.players {
		if p.Out {
			continue
		}
		// 表态完还不算结束：庄家首牌前所有起手垅必须示众。
		if !p.DeclareResponded || len(p.dealtQuads) > 0 {
			return
		}
	}
	e.finishDeclaring()
}

// finishDeclaring 结束声明阶段：先示众所有剩余垅，再给双垅及以上玩家补摸 1 张；
// 庄家未爆牌则补摸第 21 张，否则直接进入庄家出牌。
func (e *Engine) finishDeclaring() {
	if e.turn.phase != PhaseDeclaring {
		return
	}
	e.declare.expiry = time.Time{}
	for _, p := range e.players {
		e.revealRemainingLongs(p)
	}
	e.turn.phase = PhasePlaying
	e.turn.current = e.dealer
	e.turn.awaiting = true
	e.turn.opening = true
	e.turn.justDrew = false
	e.turn.lastCardIsDraw = false
	e.turn.lastDrawInHand = false
	e.claim.lastDiscard = nil
	e.claim.lastDiscardSeat = -1
	// 有 2 个及以上垅的玩家在声明结束时从底牌补摸 1 张。
	for _, p := range e.players {
		if declaredLongCount(p) >= 2 {
			e.drawLongBonus(p)
		}
	}
	if e.players[e.dealer].Bao {
		// 庄家已爆牌：不再补摸，直接进入庄家首舍。
		e.armTurnDeadline()
		return
	}
	e.dealDealerDraw()
}

// revealLong 把一组起手垅移入明牌并清掉待示众标记。
// 起手垅不补牌，也不计入八块免出的招/垅次数。
func (e *Engine) revealLong(p *PlayerState, card Card) {
	if !p.dealtQuads[card] || countOf(allCards(p), card) != 4 {
		delete(p.dealtQuads, card)
		return
	}
	removeNAny(p, card, 4)
	p.Melds = append(p.Melds, Meld{Kind: MeldLong, Cards: repeatCards(card, 4), FromSeat: -1})
	delete(p.dealtQuads, card)
	e.recordAction("quad", p.Seat, repeatCards(card, 4), -1, MeldLong.String())
}

// revealRemainingLongs 在声明结束时兜底示众玩家尚未亮出的起手垅。
func (e *Engine) revealRemainingLongs(p *PlayerState) {
	if len(p.dealtQuads) == 0 {
		return
	}
	cards := make([]Card, 0, len(p.dealtQuads))
	for card := range p.dealtQuads {
		cards = append(cards, card)
	}
	sortHand(cards)
	for _, card := range cards {
		e.revealLong(p, card)
	}
}

// declaredLongCount 统计玩家已示众的垅数。
func declaredLongCount(p *PlayerState) int {
	count := 0
	for _, meld := range p.Melds {
		if meld.Kind == MeldLong {
			count++
		}
	}
	return count
}

// drawLongBonus 双垅及以上补摸 1 张，直接进入手牌。
func (e *Engine) drawLongBonus(p *PlayerState) {
	if len(e.turn.wall) == 0 {
		return
	}
	card, _ := e.drawFromWall()
	p.Hand = insertHand(p.Hand, card)
	p.HasEntered = true
	e.recordAction("draw", p.Seat, []Card{card}, -1, "双拢补牌")
}

// dealDealerDraw 庄家补摸第 21 张。该牌属于发牌的一部分，不进入翻牌响应窗口。
func (e *Engine) dealDealerDraw() {
	if len(e.turn.wall) == 0 {
		e.finishDraw()
		return
	}
	card, _ := e.drawFromWall()
	p := e.players[e.dealer]
	p.Hand = insertHand(p.Hand, card)
	p.lastDraw = card
	p.HasEntered = true
	p.baoNext = false
	e.turn.dealerFirstDrawDone = true
	e.turn.lastDrawInHand = true
	e.turn.justDrew = true
	e.recordAction("draw", e.dealer, []Card{card}, -1, "开局补牌")
	e.armTurnDeadline()
}

// declarationShape 把发牌时即凑齐的四张按垅移出，得到声明判定用的手牌与明牌。
func declarationShape(p *PlayerState) ([]Card, []Meld) {
	counts := CountByFace(p.Hand)
	melds := append([]Meld(nil), p.Melds...)
	hand := make([]Card, 0, len(p.Hand))
	for _, card := range p.Hand {
		if counts[card] >= DeckPerCard {
			continue
		}
		hand = append(hand, card)
	}
	for face, n := range counts {
		if n >= DeckPerCard {
			melds = append(melds, Meld{Kind: MeldLong, Cards: repeatCards(face, DeckPerCard), FromSeat: -1})
		}
	}
	return hand, melds
}
