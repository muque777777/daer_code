package game

import (
	"time"
)

// Discard 当前玩家打出一张手牌。
func (e *Engine) Discard(seat int, card Card) error {
	if e.turn.phase == PhaseFinished {
		return ErrGameFinished
	}
	if e.turn.phase != PhasePlaying || !e.turn.awaiting || e.turn.current != seat {
		return ErrNotYourTurn
	}
	p := e.players[seat]
	all := allCards(p)
	if len(quadCards(all)) > 0 {
		return ErrMustDeclareQuad
	}
	if indexOf(all, card) < 0 {
		return ErrCardNotFound
	}
	// 翻牌仍在明示区时，本轮只能打出翻牌；未被招/碰/吃/胡取走时不得改打手牌。
	if n := len(p.ExposedDraws); n > 0 && indexOf(p.ExposedDraws, card) < 0 {
		return ErrMustDiscardDraw
	}
	// 坎不可破只约束手牌：翻牌即使与手牌凑成三张也必须按规则处理。
	if countOf(p.Hand, card) >= 3 {
		return ErrCannotBreakKan
	}
	// 自摸能胡却选择打牌，视为放弃本次胡牌机会（贪大）。
	if (e.turn.justDrew || e.turn.opening) && !p.Out {
		if ok, _ := CanWin(all, p.Melds); ok {
			e.markTanDaPass(seat, Card{}, true)
		}
	}
	if index := lastIndexOf(p.ExposedDraws, card); index >= 0 {
		p.ExposedDraws = append(p.ExposedDraws[:index], p.ExposedDraws[index+1:]...)
	} else {
		removeOne(p, card)
	}
	p.Discards = append(p.Discards, card)
	p.DiscardTags = append(p.DiscardTags, DiscardTagNormal)
	e.turn.discardCount++
	p.lastDraw = Card{}
	p.baoNext = false
	e.turn.justDrew = false
	e.turn.dealerOpeningDraw = false
	e.turn.awaiting = false
	e.turn.opening = false
	e.claim.lastDiscard = []Card{card}
	e.claim.lastDiscardSeat = seat
	e.turn.lastCardIsDraw = false
	e.turn.lastDrawInHand = false
	e.turn.inPlayFirstWall = false
	e.turn.inPlayLastWall = false
	e.recordAction("discard", seat, []Card{card}, -1, "")
	e.beginClaiming()
	return nil
}

// DeclareQuad 声明手中四张相同的招或垅。
// 开局声明阶段示众垅：任意座位均可亮出，不补牌，也不占用行牌回合。
// 招不补牌：本局第一次招必须打出一张；第二次及以后、爆牌玩家的招免出，直接下家翻牌。
// 垅：第一个垅不补牌；第二个及以后每个补摸一张，补后按正常响应流程可自摸/继续成垅，
// 随后不出牌、下家翻牌；庄家第 21 张成垅时进入正常首回合，保留出牌权。
func (e *Engine) DeclareQuad(seat int, card Card) error {
	if e.turn.phase == PhaseFinished {
		return ErrGameFinished
	}
	if seat < 0 || seat >= len(e.players) {
		return ErrCannotClaim
	}
	p := e.players[seat]
	if e.turn.phase == PhaseDeclaring {
		if !p.dealtQuads[card.Face()] || countOf(allCards(p), card) != 4 {
			return ErrCannotClaim
		}
		// 起手垅已在 Start 时自动示众；这里保留兼容处理旧客户端的手动亮垅请求。
		e.revealLong(p, card)
		return nil
	}
	if e.turn.phase != PhasePlaying || !e.turn.awaiting || e.turn.current != seat {
		return ErrNotYourTurn
	}
	if !p.HasEntered {
		return ErrCannotClaim
	}
	if countOf(allCards(p), card) != 4 {
		return ErrCannotClaim
	}
	// 垅来自发牌时即凑齐的四张，或补牌恰好凑成的第 4 张；
	// 普通翻牌/他家舍牌凑成的第四张属招。
	kind := MeldZhao
	if p.dealtQuads[card.Face()] || p.longCandidates[card.Face()] {
		kind = MeldLong
	}
	if kind == MeldLong {
		delete(p.dealtQuads, card.Face())
		delete(p.longCandidates, card.Face())
	}
	hasQR := hasQRFace(allCards(p), card)
	removeNAny(p, card, 4)
	meldCards := buildMeldCards(card, 4, hasQR)
	p.Melds = append(p.Melds, Meld{Kind: kind, Cards: meldCards, FromSeat: -1})
	e.recordAction("quad", seat, append([]Card(nil), meldCards...), -1, kind.String())
	p.QuadActionCount++
	if kind == MeldZhao {
		p.ZhaoCount++
	}
	e.turn.awaiting = false
	e.turn.opening = false
	// 三招胡优先于出牌权判定。
	if e.cfg.Enabled(SpecialThreeZhaoWin) && p.ZhaoCount >= 3 {
		e.finishHu(seat, -1, WinSelfDraw, 0, SpecialWinThreeZhao, nil)
		return nil
	}
	if kind == MeldLong {
		e.finishLong(seat)
		return nil
	}
	e.finishZhao(seat)
	return nil
}

// finishZhao 处理招之后的出牌权：本局第一次招必须打出一张；
// 第二次及以后、爆牌玩家、已有垅之后的招均免出，直接下家翻牌。
func (e *Engine) finishZhao(seat int) {
	p := e.players[seat]
	p.skipDiscard = false
	p.baoNext = false
	p.lastDraw = Card{}
	e.turn.justDrew = false
	e.turn.opening = false
	if p.ZhaoCount == 1 && declaredLongCount(p) == 0 && !p.Bao {
		e.turn.current = seat
		e.turn.awaiting = true
		e.armTurnDeadline()
		return
	}
	e.startTurn(e.nextActive(seat))
}

// finishLong 处理垅之后的补牌与出牌权：第一个垅不补牌；累计第二个及以后
// 每个垅补摸一张，补牌结算后不出牌、下家翻牌。
// 庄家第 21 张成垅时视作正常首回合，保留出牌权可正常出牌。
func (e *Engine) finishLong(seat int) {
	p := e.players[seat]
	openingLong := seat == e.dealer && e.turn.dealerOpeningDraw && e.turn.justDrew
	p.skipDiscard = false
	if openingLong {
		e.turn.current = seat
		e.turn.awaiting = true
		e.armTurnDeadline()
		return
	}
	if declaredLongCount(p) >= 2 {
		// 补牌后不强制出牌：响应结算完毕即跳过出牌，由下家摸牌。
		p.skipDiscard = true
		e.drawInto(seat, true)
		return
	}
	e.startTurn(e.nextActive(seat))
}

func (e *Engine) advanceAfterDiscard() {
	from := e.claim.lastDiscardSeat
	next := e.nextActive(from)
	e.clearClaimState()
	// 庄家本局第一次弃牌后，若已下叫则提供一个补爆窗口；超时按过。
	if e.maybeOpenDealerBao(from) {
		return
	}
	e.startTurn(next)
}

// maybeOpenDealerBao 在庄家首舍结算完毕、轮到下家之前，判断庄家是否可补爆牌。
func (e *Engine) maybeOpenDealerBao(from int) bool {
	if from != e.dealer || e.turn.discardCount != 1 {
		return false
	}
	p := e.players[e.dealer]
	if p.Out || p.Bao {
		return false
	}
	e.turn.phase = PhaseDealerBao
	if !e.CanDeclareBao(e.dealer) {
		e.turn.phase = PhasePlaying
		return false
	}
	e.turn.current = e.dealer
	e.turn.awaiting = false
	e.turn.opening = false
	e.declare.dealerBaoPending = true
	if e.declare.timeout > 0 {
		e.declare.expiry = time.Now().Add(e.declare.timeout)
	} else {
		e.declare.expiry = time.Time{}
	}
	e.recordAction("dealer_bao", e.dealer, nil, -1, "庄家首舍后补爆窗口")
	return true
}

func (e *Engine) completeDraw() {
	seat := e.claim.lastDiscardSeat
	p := e.players[seat]
	// 普通翻牌无人取走时，翻牌不可保留，由系统自动打入牌河，不再要求翻牌人手动出牌。
	// 招/垅补牌与庄家首摸已进入手牌，仍按正常流程等待玩家出牌。
	if !e.turn.lastDrawInHand {
		e.autoPassDraw(seat)
		return
	}
	// 垅补牌若恰好凑成新的第 4 张，保留出牌权让玩家先声明垅，不直接跳过。
	skip := p.skipDiscard && len(quadCards(allCards(p))) == 0
	shown := append([]Card(nil), e.claim.lastDiscard...)
	e.clearClaimState()
	// 无其他响应时仍保留刚翻出的翻牌，供所有客户端展示。
	e.claim.lastDiscard = shown
	e.claim.lastDiscardSeat = seat
	e.turn.lastCardIsDraw = true
	e.turn.current = seat
	e.turn.awaiting = true
	if skip {
		p.skipDiscard = false
		p.baoNext = false
		e.turn.awaiting = false
		e.startTurn(e.nextActive(seat))
		return
	}
	e.armTurnDeadline()
}

// autoPassDraw 把无人使用的翻牌自动打入牌河，并按普通舍牌再开一次响应窗口
// （下家可以吃）；整个过程不需要翻牌人手动点“打牌”。
func (e *Engine) autoPassDraw(seat int) {
	p := e.players[seat]
	// 庄家已爆牌时公开的第 21 张自动过出：标记为庄家弃牌，闲家胡算点炮而非地胡。
	opening21 := e.turn.dealerOpeningDraw
	if len(p.ExposedDraws) == 0 {
		e.clearClaimState()
		if opening21 {
			e.turn.opening21Discarded = true
			e.turn.dealerOpeningDraw = false
		}
		e.startTurn(e.nextActive(seat))
		return
	}
	cards := append([]Card(nil), p.ExposedDraws...)
	for _, c := range cards {
		p.Discards = append(p.Discards, c)
		p.DiscardTags = append(p.DiscardTags, DiscardTagFlip)
	}
	e.turn.discardCount += len(cards)
	p.ExposedDraws = nil
	p.lastDraw = Card{}
	p.baoNext = false
	p.skipDiscard = false

	card := cards[len(cards)-1]
	e.recordAction("discard", seat, []Card{card}, -1, "翻牌自动过")

	e.clearClaimState()
	e.claim.lastDiscard = []Card{card}
	e.claim.lastDiscardSeat = seat
	e.turn.current = seat
	e.turn.awaiting = false
	e.turn.opening = false
	e.turn.justDrew = false
	e.turn.lastCardIsDraw = false
	e.turn.lastDrawInHand = false
	if opening21 {
		e.turn.opening21Discarded = true
		e.turn.dealerOpeningDraw = false
	}
	e.beginClaiming()
}

func (e *Engine) startTurn(seat int) {
	if seat < 0 {
		e.finishDraw()
		return
	}
	p := e.players[seat]
	p.skipDiscard = false
	p.baoNext = false
	e.turn.awaiting = false
	e.clearStaleDraws(p)
	e.drawInto(seat, false)
}

// drawInto 摸牌分流：普通摸牌成为翻牌并明示；只有招/垅补牌和庄家第一张摸牌
// 直接加入手牌，其余摸牌进入 ExposedDraws，由玩家判断操作或打出。
func (e *Engine) drawInto(seat int, replacement bool) {
	if len(e.turn.wall) == 0 {
		e.finishDraw()
		return
	}
	card, _ := e.drawFromWall()
	// 行牌阶段第一张摸牌计水上漂；摸完牌墙为空即海底捞候选。
	e.turn.playDrawSeq++
	e.turn.inPlayFirstWall = e.turn.playDrawSeq == 1
	e.turn.inPlayLastWall = len(e.turn.wall) == 0
	p := e.players[seat]
	firstDealerDraw := seat == e.dealer && !e.turn.dealerFirstDrawDone
	if seat == e.dealer {
		e.turn.dealerFirstDrawDone = true
		// 只有庄家起手补摸的第 21 张算天胡窗口；后续摸牌立即关闭。
		e.turn.dealerOpeningDraw = firstDealerDraw
	}
	e.turn.lastDrawInHand = replacement || firstDealerDraw
	if e.turn.lastDrawInHand {
		p.Hand = insertHand(p.Hand, card)
		// 补牌（含庄家第 21 张）恰好凑成第 4 张时，后续声明按垅处理。
		if countOf(p.Hand, card) == DeckPerCard {
			if p.longCandidates == nil {
				p.longCandidates = make(map[Card]bool)
			}
			p.longCandidates[card.Face()] = true
		}
	} else {
		// 一次只允许存在一张未处理翻牌；清理历史残留，避免翻牌永久卡在手牌之外。
		e.clearStaleDraws(p)
		p.ExposedDraws = append(p.ExposedDraws, card)
	}
	p.HasEntered = true
	p.lastDraw = card
	p.baoNext = replacement
	e.turn.justDrew = true
	e.turn.current = seat
	e.claim.lastDiscard = []Card{card}
	e.claim.lastDiscardSeat = seat
	e.turn.lastCardIsDraw = true
	detail := ""
	if replacement {
		detail = "补牌"
	}
	e.recordAction("draw", seat, []Card{card}, -1, detail)
	e.turn.phase = PhasePlaying
	e.beginClaiming()
}

func (e *Engine) drawFromWall() (Card, bool) {
	if len(e.turn.wall) == 0 {
		return Card{}, false
	}
	card := e.turn.wall[0]
	e.turn.wall = e.turn.wall[1:]
	return card, true
}

func (e *Engine) activeCount() int {
	count := 0
	for _, p := range e.players {
		if !p.Out {
			count++
		}
	}
	return count
}

func (e *Engine) nextActive(seat int) int {
	for step := 1; step <= len(e.players); step++ {
		next := (seat + step) % len(e.players)
		if !e.players[next].Out {
			return next
		}
	}
	return -1
}

// armTurnDeadline 在轮到某个玩家自由行动时刷新行动截止时间；其他阶段清空。
func (e *Engine) armTurnDeadline() {
	if e.turn.phase == PhasePlaying && e.turn.awaiting && e.turn.current >= 0 && e.turn.timeout > 0 {
		e.turn.deadline = time.Now().Add(e.turn.timeout)
		return
	}
	e.turn.deadline = time.Time{}
}

// clearStaleDraws 清理回合开始前遗留的翻牌：正常流程不会出现，一旦出现则
// 转入牌河，避免旧翻牌永久残留且无法打出。
func (e *Engine) clearStaleDraws(p *PlayerState) {
	if len(p.ExposedDraws) == 0 {
		return
	}
	for _, c := range p.ExposedDraws {
		p.Discards = append(p.Discards, c)
		p.DiscardTags = append(p.DiscardTags, DiscardTagFlip)
	}
	p.ExposedDraws = nil
}

// ExpireTurn 自由行动阶段的出牌超时：能胡则胡，否则按“招/垅 → 翻牌 → 非坎手牌”
// 的顺序自动执行一个合法动作；确实无合法动作时按黄庄结束，避免牌局永久停住。
func (e *Engine) ExpireTurn(now time.Time) bool {
	if e.turn.phase != PhasePlaying || !e.turn.awaiting || e.turn.deadline.IsZero() || now.Before(e.turn.deadline) {
		return false
	}
	seat := e.turn.current
	if seat < 0 || seat >= len(e.players) {
		return false
	}
	p := e.players[seat]
	if err := e.SelfDrawWin(seat); err == nil {
		return true
	}
	if quads := quadCards(allCards(p)); len(quads) > 0 {
		if err := e.DeclareQuad(seat, quads[0]); err == nil {
			return true
		}
	}
	if n := len(p.ExposedDraws); n > 0 {
		if err := e.Discard(seat, p.ExposedDraws[n-1]); err == nil {
			return true
		}
	}
	for _, card := range p.Hand {
		if countOf(p.Hand, card) >= 3 {
			continue
		}
		if err := e.Discard(seat, card); err == nil {
			return true
		}
	}
	e.finishDraw()
	return true
}
