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
	if index := lastIndexOf(p.ExposedDraws, card); index >= 0 {
		p.ExposedDraws = append(p.ExposedDraws[:index], p.ExposedDraws[index+1:]...)
	} else {
		removeOne(p, card)
	}
	p.Discards = append(p.Discards, card)
	p.DiscardTags = append(p.DiscardTags, DiscardTagNormal)
	p.lastDraw = Card{}
	p.baoNext = false
	e.turn.justDrew = false
	e.turn.awaiting = false
	e.turn.opening = false
	e.claim.lastDiscard = []Card{card}
	e.claim.lastDiscardSeat = seat
	e.turn.lastCardIsDraw = false
	e.turn.lastDrawInHand = false
	e.recordAction("discard", seat, []Card{card}, -1, "")
	e.beginClaiming()
	return nil
}

// DeclareQuad 声明手中四张相同的招或垅。
// 开局声明阶段示众垅：任意座位均可亮出，不补牌，也不占用行牌回合。
// 行牌阶段的招补摸一张；垅不补牌并保留出牌权。第二次及以后招/垅触发八块免出。
func (e *Engine) DeclareQuad(seat int, card Card) error {
	if e.turn.phase == PhaseFinished {
		return ErrGameFinished
	}
	if seat < 0 || seat >= len(e.players) {
		return ErrCannotClaim
	}
	p := e.players[seat]
	if e.turn.phase == PhaseDeclaring {
		if !p.dealtQuads[card] || countOf(allCards(p), card) != 4 {
			return ErrCannotClaim
		}
		e.revealLong(p, card)
		e.maybeFinishDeclaring()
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
	// 垅仅限发牌时四张全在手牌中的组合；行牌中摸进或吃碰凑成的第四张属招。
	kind := MeldZhao
	if p.dealtQuads[card] {
		kind = MeldLong
	}
	removeNAny(p, card, 4)
	p.Melds = append(p.Melds, Meld{Kind: kind, Cards: repeatCards(card, 4), FromSeat: -1})
	e.recordAction("quad", seat, repeatCards(card, 4), -1, kind.String())
	p.QuadActionCount++
	if kind == MeldZhao {
		p.ZhaoCount++
	}
	// 爆牌玩家招牌后免出牌；八块免出逻辑保持不变。
	p.skipDiscard = p.Bao || p.QuadActionCount > 1
	e.turn.awaiting = false
	e.turn.opening = false
	if e.cfg.Enabled(SpecialThreeZhaoWin) && p.ZhaoCount >= 3 {
		e.finishHu(seat, -1, WinSelfDraw, 0, SpecialWinThreeZhao, "顶爆", nil)
		return nil
	}
	if kind == MeldLong {
		// 垅不补牌，玩家保留出牌权继续打牌。
		delete(p.dealtQuads, card)
		p.skipDiscard = false
		e.turn.awaiting = true
		e.armTurnDeadline()
		return nil
	}
	e.drawInto(seat, true)
	return nil
}

func (e *Engine) advanceAfterDiscard() {
	next := e.nextActive(e.claim.lastDiscardSeat)
	e.clearClaimState()
	e.startTurn(next)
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
	skip := p.skipDiscard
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
	if len(p.ExposedDraws) == 0 {
		e.clearClaimState()
		e.startTurn(e.nextActive(seat))
		return
	}
	cards := append([]Card(nil), p.ExposedDraws...)
	for _, c := range cards {
		p.Discards = append(p.Discards, c)
		p.DiscardTags = append(p.DiscardTags, DiscardTagFlip)
	}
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
	p := e.players[seat]
	firstDealerDraw := seat == e.dealer && !e.turn.dealerFirstDrawDone
	if seat == e.dealer {
		e.turn.dealerFirstDrawDone = true
	}
	e.turn.lastDrawInHand = replacement || firstDealerDraw
	if e.turn.lastDrawInHand {
		p.Hand = insertHand(p.Hand, card)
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
