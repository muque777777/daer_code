package game

import "time"

// CanDeclareBao 判断座位在发牌声明阶段是否满足爆牌条件：
// 当前全部牌再进任意 1 张即可成牌（下叫）。已示众的垅照常计入成型。
func (e *Engine) CanDeclareBao(seat int) bool {
	if e.turn.phase != PhaseDeclaring && e.turn.phase != PhaseDealerBao {
		return false
	}
	if seat < 0 || seat >= len(e.players) {
		return false
	}
	p := e.players[seat]
	if p.Out || p.Bao {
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

// canDeclareSpecial 判断座位当前是否可以摆牌（黑摆 / 三拢四坎）。
// 摆牌只在庄家摸第 21 张之前有效。
func (e *Engine) canDeclareSpecial(seat int) bool {
	if e.turn.phase != PhaseDeclaring || !e.turn.opening {
		return false
	}
	if seat < 0 || seat >= len(e.players) {
		return false
	}
	p := e.players[seat]
	if p.Out {
		return false
	}
	_, ok := e.openingSpecial(seat)
	return ok
}

// DeclareSpecial 声明摆牌（黑摆 / 三拢四坎），立即按起手特殊胡结算。
func (e *Engine) DeclareSpecial(seat int) error {
	if e.turn.phase == PhaseFinished {
		return ErrGameFinished
	}
	if e.turn.phase != PhaseDeclaring || e.declare.stage != DeclareStageSpecial {
		return ErrWrongPhase
	}
	if seat < 0 || seat >= len(e.players) || !e.declare.specialPending[seat] {
		return ErrCannotClaim
	}
	special, ok := e.openingSpecial(seat)
	if !ok {
		return ErrCannotWin
	}
	delete(e.declare.specialPending, seat)
	e.players[seat].DeclareResponded = true
	e.recordAction("special", seat, nil, -1, "摆牌")
	// 黑摆按封顶固定分结算，不挂天爆等爆牌名堂；三拢四坎仍按天爆计番。
	bao := "天爆"
	if special == SpecialWinBlackOpening {
		bao = ""
	}
	e.finishHu(seat, -1, WinSelfDraw, 0, special, bao, nil)
	return nil
}

// DeclineSpecial 放弃摆牌，继续补牌/爆牌流程。
func (e *Engine) DeclineSpecial(seat int) error {
	if e.turn.phase == PhaseFinished {
		return ErrGameFinished
	}
	if e.turn.phase != PhaseDeclaring || e.declare.stage != DeclareStageSpecial {
		return ErrWrongPhase
	}
	if seat < 0 || seat >= len(e.players) || !e.declare.specialPending[seat] {
		return ErrCannotClaim
	}
	delete(e.declare.specialPending, seat)
	e.players[seat].DeclareResponded = true
	e.recordAction("pass", seat, nil, -1, "放弃摆牌")
	e.advanceDeclare()
	return nil
}

// DeclareBao 宣布爆牌（叫牌）。
// 开局声明阶段的爆牌窗口与庄家首舍后的补爆窗口都走这里。
func (e *Engine) DeclareBao(seat int) error {
	if e.turn.phase == PhaseFinished {
		return ErrGameFinished
	}
	if e.turn.phase == PhaseDealerBao {
		if seat != e.dealer || !e.declare.dealerBaoPending {
			return ErrCannotClaim
		}
		if !e.CanDeclareBao(seat) {
			return ErrCannotBao
		}
		e.declare.dealerBaoPending = false
		e.declare.expiry = time.Time{}
		e.players[seat].Bao = true
		e.recordAction("bao", seat, nil, -1, "爆牌")
		e.startTurn(e.nextActive(e.dealer))
		return nil
	}
	if e.turn.phase != PhaseDeclaring || e.declare.stage != DeclareStageBao {
		return ErrWrongPhase
	}
	if seat < 0 || seat >= len(e.players) {
		return ErrCannotClaim
	}
	if !e.CanDeclareBao(seat) {
		return ErrCannotBao
	}
	if !e.declare.baoPending[seat] {
		return ErrCannotClaim
	}
	p := e.players[seat]
	p.Bao = true
	p.DeclareResponded = true
	delete(e.declare.baoPending, seat)
	e.recordAction("bao", seat, nil, -1, "爆牌")
	e.advanceDeclare()
	return nil
}

// DeclineBao 放弃爆牌；超时统一按放弃处理。
func (e *Engine) DeclineBao(seat int) error {
	if e.turn.phase == PhaseFinished {
		return ErrGameFinished
	}
	if e.turn.phase == PhaseDealerBao {
		if seat != e.dealer || !e.declare.dealerBaoPending {
			return ErrCannotClaim
		}
		e.declare.dealerBaoPending = false
		e.declare.expiry = time.Time{}
		e.recordAction("pass", seat, nil, -1, "放弃爆牌")
		e.startTurn(e.nextActive(e.dealer))
		return nil
	}
	if e.turn.phase != PhaseDeclaring || e.declare.stage != DeclareStageBao {
		return ErrWrongPhase
	}
	if seat < 0 || seat >= len(e.players) || !e.declare.baoPending[seat] {
		return ErrCannotClaim
	}
	p := e.players[seat]
	p.DeclareResponded = true
	delete(e.declare.baoPending, seat)
	e.recordAction("pass", seat, nil, -1, "放弃爆牌")
	e.advanceDeclare()
	return nil
}

// ExpireDeclare 声明阶段超时：等待中的座位统一按“过”处理，并推进到下一子阶段。
func (e *Engine) ExpireDeclare(now time.Time) bool {
	if e.turn.phase != PhaseDeclaring || e.declare.expiry.IsZero() || now.Before(e.declare.expiry) {
		return false
	}
	switch e.declare.stage {
	case DeclareStageSpecial:
		for seat := range e.declare.specialPending {
			e.recordAction("pass", seat, nil, -1, "摆牌超时按过")
			delete(e.declare.specialPending, seat)
		}
	case DeclareStageBao:
		for seat := range e.declare.baoPending {
			e.players[seat].DeclareResponded = true
			e.recordAction("pass", seat, nil, -1, "爆牌超时按过")
			delete(e.declare.baoPending, seat)
		}
	default:
		return false
	}
	e.advanceDeclare()
	return true
}

// ExpireDealerBao 庄家首舍后的补爆窗口超时：按过处理，直接轮到下家。
func (e *Engine) ExpireDealerBao(now time.Time) bool {
	if e.turn.phase != PhaseDealerBao || !e.declare.dealerBaoPending {
		return false
	}
	if e.declare.expiry.IsZero() || now.Before(e.declare.expiry) {
		return false
	}
	e.declare.dealerBaoPending = false
	e.declare.expiry = time.Time{}
	e.recordAction("pass", e.dealer, nil, -1, "补爆超时按过")
	e.startTurn(e.nextActive(e.dealer))
	return true
}

// collectLongBonusSeats 返回已示众垅数 ≥ 2、需要补摸一张的座位。
func (e *Engine) collectLongBonusSeats() map[int]bool {
	due := make(map[int]bool)
	for _, p := range e.players {
		if !p.Out && declaredLongCount(p) >= 2 {
			due[p.Seat] = true
		}
	}
	return due
}

// beginSpecialStage 进入摆牌子阶段；seats 为 nil 时检查全部座位，
// 否则只复判指定座位（双垅补牌后的玩家）。返回是否存在待表态座位。
func (e *Engine) beginSpecialStage(seats map[int]bool) bool {
	pending := make(map[int]bool)
	for _, p := range e.players {
		if p.Out {
			continue
		}
		if seats != nil && !seats[p.Seat] {
			continue
		}
		if e.canDeclareSpecial(p.Seat) {
			pending[p.Seat] = true
		}
	}
	e.declare.stage = DeclareStageSpecial
	e.declare.specialPending = pending
	return len(pending) > 0
}

// beginBaoStage 进入爆牌子阶段，只对已下叫且尚未爆牌的座位发起询问。
func (e *Engine) beginBaoStage() {
	e.declare.stage = DeclareStageBao
	e.declare.specialPending = nil
	pending := make(map[int]bool)
	for _, p := range e.players {
		if p.Out || p.Bao {
			continue
		}
		if e.CanDeclareBao(p.Seat) {
			pending[p.Seat] = true
		}
	}
	e.declare.baoPending = pending
}

// runLongBonus 对 bonusDue 中的玩家各补摸一张。
// 补牌恰好凑成第 4 张时自动示众为垅，并进入下一轮补牌与摆牌复判。
func (e *Engine) runLongBonus() {
	next := make(map[int]bool)
	for seat := range e.declare.bonusDue {
		p := e.players[seat]
		if p.Out || len(e.turn.wall) == 0 {
			continue
		}
		card, _ := e.drawFromWall()
		p.Hand = insertHand(p.Hand, card)
		p.HasEntered = true
		e.recordAction("draw", seat, []Card{card}, -1, "双垅补牌")
		if countOf(allCards(p), card) != DeckPerCard {
			continue
		}
		if p.dealtQuads == nil {
			p.dealtQuads = make(map[Card]bool)
		}
		p.dealtQuads[card.Face()] = true
		e.revealLong(p, card)
		e.recordAction("quad", seat, repeatCards(card, DeckPerCard), -1, "补牌成垅")
		next[seat] = true
	}
	e.declare.bonusDue = next
}

// advanceDeclare 按 摆牌 → 双垅补牌 → 再摆牌 → 爆牌 的顺序推进，
// 直到出现需要玩家表态的座位或进入庄家首摸。
func (e *Engine) advanceDeclare() {
	for {
		switch e.declare.stage {
		case DeclareStageSpecial:
			if len(e.declare.specialPending) > 0 {
				e.armDeclareDeadline()
				return
			}
			if len(e.declare.bonusDue) > 0 {
				e.declare.stage = DeclareStageLongBonus
				continue
			}
			e.beginBaoStage()
			continue
		case DeclareStageLongBonus:
			e.runLongBonus()
			if len(e.declare.bonusDue) > 0 {
				// 补牌形成新垅：先示众（runLongBonus 已完成），再复判摆牌；
				// 若无人可摆牌，则继续为这些玩家补牌。
				e.beginSpecialStage(e.declare.bonusDue)
				continue
			}
			e.beginBaoStage()
			continue
		case DeclareStageBao:
			if len(e.declare.baoPending) > 0 {
				e.armDeclareDeadline()
				return
			}
			e.finishDeclaring()
			return
		default:
			return
		}
	}
}

func (e *Engine) armDeclareDeadline() {
	if e.turn.phase == PhaseDeclaring && e.declare.timeout > 0 &&
		(e.declare.stage == DeclareStageSpecial || e.declare.stage == DeclareStageBao) {
		e.declare.expiry = time.Now().Add(e.declare.timeout)
		return
	}
	e.declare.expiry = time.Time{}
}

// finishDeclaring 结束开局声明：庄家未爆牌时补摸第 21 张进入手牌；
// 庄家已爆牌时第 21 张公开示众，按庄家打出的牌进入响应窗口。
func (e *Engine) finishDeclaring() {
	if e.turn.phase != PhaseDeclaring {
		return
	}
	e.declare.stage = DeclareStageDone
	e.declare.expiry = time.Time{}
	e.declare.specialPending = nil
	e.declare.baoPending = nil
	e.declare.bonusDue = nil
	for _, p := range e.players {
		e.revealRemainingLongs(p)
		p.DeclareResponded = true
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
	if e.players[e.dealer].Bao {
		e.dealDealerDrawPublic()
		return
	}
	e.dealDealerDraw()
}

// dealDealerDraw 庄家未爆牌：第 21 张直接进入手牌，不公示也不进入响应窗口。
// 此时自摸成立天胡，但不计自摸名堂。
func (e *Engine) dealDealerDraw() {
	if len(e.turn.wall) == 0 {
		e.finishDraw()
		return
	}
	card, _ := e.drawFromWall()
	// 庄家第 21 张不计水上漂；牌墙见底时仍可能有海底捞。
	e.turn.inPlayFirstWall = false
	e.turn.inPlayLastWall = len(e.turn.wall) == 0
	p := e.players[e.dealer]
	p.Hand = insertHand(p.Hand, card)
	p.lastDraw = card
	p.HasEntered = true
	p.baoNext = false
	e.turn.dealerFirstDrawDone = true
	e.turn.dealerOpeningDraw = true
	e.turn.lastDrawInHand = true
	e.turn.justDrew = true
	e.turn.awaiting = true
	e.turn.current = e.dealer
	e.recordAction("draw", e.dealer, []Card{card}, -1, "开局补牌")
	e.armTurnDeadline()
}

// dealDealerDrawPublic 庄家已爆牌：第 21 张公开示众，所有玩家可见并可响应。
// 庄家自摸时计自摸+天胡+爆胡；闲家胡该牌按庄家点炮结算。
func (e *Engine) dealDealerDrawPublic() {
	if len(e.turn.wall) == 0 {
		e.finishDraw()
		return
	}
	card, _ := e.drawFromWall()
	e.turn.inPlayFirstWall = false
	e.turn.inPlayLastWall = len(e.turn.wall) == 0
	p := e.players[e.dealer]
	e.clearStaleDraws(p)
	p.ExposedDraws = append(p.ExposedDraws, card)
	p.HasEntered = true
	p.lastDraw = card
	p.baoNext = false
	e.turn.dealerFirstDrawDone = true
	e.turn.dealerOpeningDraw = true
	e.turn.lastDrawInHand = false
	e.turn.justDrew = true
	e.turn.current = e.dealer
	e.turn.awaiting = false
	e.claim.lastDiscard = []Card{card}
	e.claim.lastDiscardSeat = e.dealer
	e.turn.lastCardIsDraw = true
	e.recordAction("draw", e.dealer, []Card{card}, -1, "开局补牌（爆牌公示）")
	e.turn.phase = PhasePlaying
	e.beginClaiming()
}

// revealLong 把一组起手垅移入明牌并清掉待示众标记。
// 起手垅不补牌，也不计入八块免出的招/垅次数。
func (e *Engine) revealLong(p *PlayerState, card Card) {
	if !p.dealtQuads[card.Face()] || countOf(allCards(p), card) != DeckPerCard {
		delete(p.dealtQuads, card.Face())
		return
	}
	hasQR := hasQRFace(allCards(p), card)
	removeNAny(p, card, DeckPerCard)
	meldCards := buildMeldCards(card, DeckPerCard, hasQR)
	p.Melds = append(p.Melds, Meld{Kind: MeldLong, Cards: meldCards, FromSeat: -1})
	delete(p.dealtQuads, card.Face())
	e.recordAction("quad", p.Seat, append([]Card(nil), meldCards...), -1, MeldLong.String())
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
