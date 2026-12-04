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

// ExpireDeclare 声明阶段超时：未表态的座位视为放弃，并推进到行牌阶段。
func (e *Engine) ExpireDeclare(now time.Time) bool {
	if e.turn.phase != PhaseDeclaring || e.declare.expiry.IsZero() || now.Before(e.declare.expiry) {
		return false
	}
	for _, p := range e.players {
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
		if !p.Out && !p.DeclareResponded {
			return
		}
	}
	e.finishDeclaring()
}

// finishDeclaring 结束声明阶段：庄家未爆牌则补摸第 21 张，否则直接进入庄家出牌。
func (e *Engine) finishDeclaring() {
	if e.turn.phase != PhaseDeclaring {
		return
	}
	e.declare.expiry = time.Time{}
	e.turn.phase = PhasePlaying
	e.turn.current = e.dealer
	e.turn.awaiting = true
	e.turn.opening = true
	e.turn.justDrew = false
	e.turn.lastCardIsDraw = false
	e.turn.lastDrawInHand = false
	e.claim.lastDiscard = nil
	e.claim.lastDiscardSeat = -1
	if e.players[e.dealer].Bao {
		// 庄家已爆牌：不再补摸，直接进入庄家首舍。
		e.armTurnDeadline()
		return
	}
	e.dealDealerDraw()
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
