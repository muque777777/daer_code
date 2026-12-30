package game

import (
	"time"
)

// beginClaiming 计算其他座位（翻牌时含翻牌人）对当前舍牌或翻牌的可用操作。
func (e *Engine) beginClaiming() {
	e.claim.pending = make(map[int]ClaimOptions)
	e.claim.claims = make(map[int]Claim)
	e.claim.responded = make(map[int]bool)
	d := e.claim.lastDiscard[0]
	for seat, p := range e.players {
		if p.Out {
			continue
		}
		// 普通打牌时打牌者本人不能响应；翻牌时翻牌人也可响应（先吃，或自己碰/砍/胡）。
		if seat == e.claim.lastDiscardSeat && !e.turn.lastCardIsDraw {
			continue
		}
		opts := e.claimOptionsFor(seat, d)
		if opts.CanHu || opts.CanZhao || opts.CanPeng || opts.CanChi {
			e.claim.pending[seat] = opts
		}
	}
	if len(e.claim.pending) == 0 {
		if e.turn.lastCardIsDraw {
			e.completeDraw()
		} else {
			e.advanceAfterDiscard()
		}
		return
	}
	e.autoClaimPengZhao()
	e.turn.phase = PhaseClaiming
	// 每人独立计时：先响应的人不会缩短其他人的倒计时；默认不设超时。
	e.claim.deadlines = make(map[int]time.Time, len(e.claim.pending))
	e.claim.renewals = 0
	if e.claim.timeout > 0 {
		deadline := time.Now().Add(e.claim.timeout)
		for seat := range e.claim.pending {
			if e.claim.responded[seat] {
				continue
			}
			e.claim.deadlines[seat] = deadline
		}
	}
	// 翻牌不可保留：翻牌人只有在仍可胡/碰/砍/吃时才需要表态；
	// 其余情况视为已放弃响应，待其他座位结算后直接进入打牌阶段打出翻牌。
	e.turn.drawerAck = true
	if e.turn.lastCardIsDraw {
		if _, ok := e.claim.pending[e.claim.lastDiscardSeat]; ok {
			e.turn.drawerAck = false
		}
	}
	e.turn.drawAckRequired = e.turn.lastCardIsDraw && !e.turn.drawerAck
	e.maybeResolveClaims()
	e.armTurnDeadline()
}

// autoClaimPengZhao 对舍牌/翻牌的碰与招直接由服务端执行，无需玩家确认。
// 可胡的座位保留选择权（胡优先于招/碰），吃优先级最低，存在招/碰时直接失去
// 本次机会且不承担“过张”惩罚。
func (e *Engine) autoClaimPengZhao() {
	hasMeld := false
	for seat, opts := range e.claim.pending {
		if opts.CanHu {
			continue
		}
		switch {
		case opts.CanZhao:
			e.claim.claims[seat] = Claim{Type: ClaimZhao}
			e.claim.responded[seat] = true
			hasMeld = true
		case opts.CanPeng:
			e.claim.claims[seat] = Claim{Type: ClaimPeng}
			e.claim.responded[seat] = true
			hasMeld = true
		}
	}
	if !hasMeld {
		return
	}
	for seat, opts := range e.claim.pending {
		if e.claim.responded[seat] || opts.CanHu {
			continue
		}
		// 仅有吃法的座位在招/碰面前没有优先级，直接放弃。
		e.claim.responded[seat] = true
	}
	for seat := range e.claim.responded {
		delete(e.claim.pending, seat)
	}
}

// claimWouldLeaveNoCard 判断完成一次吃/碰后，玩家是否会变成“手牌为空且已凑齐 7 列”。
// 这种状态若不能胡，就既不能打牌也不能声明招/垅，会形成死局。
// 按手牌数不变量，6 个明牌时手牌恰好剩 2 张：碰/吃会把手牌降到 0（需要过滤），
// 招只消耗 3 张手牌且需要手牌至少有 3 张，因此招不调用本函数。
// skipsDiscard 为 true 时不需要出牌，不算死局。
func claimWouldLeaveNoCard(p *PlayerState, total, consumed, addedMelds int, skipsDiscard bool) bool {
	if skipsDiscard || total > consumed {
		return false
	}
	return len(p.Melds)+addedMelds >= WinSlots
}

// chiOptionsForClaim 生成吃法，并过滤掉会让玩家无牌可打的选项。
func chiOptionsForClaim(p *PlayerState, hand []Card, d Card, total, baseConsumed int) ([][2]Card, [][][3]Card) {
	pairs, compares := chiOptionsWithCompare(hand, d)
	keptPairs := make([][2]Card, 0, len(pairs))
	keptCompares := make([][][3]Card, 0, len(pairs))
	for i, pair := range pairs {
		// 合江严格口径：吃进后若手中仍留有与舍牌同面的牌却无法成列比出，
		// 则该吃法不成立；相连列与同点吃一致。
		if len(compares[i]) == 0 && sameFaceRemains(hand, pair, d) {
			continue
		}
		consumed := baseConsumed
		addedMelds := 1
		if len(compares[i]) > 0 {
			// 比牌整列必须一并移入明牌，额外消耗 3 张手牌并增加 1 列。
			consumed += 3
			addedMelds = 2
		}
		if claimWouldLeaveNoCard(p, total, consumed, addedMelds, false) {
			continue
		}
		keptPairs = append(keptPairs, pair)
		keptCompares = append(keptCompares, compares[i])
	}
	return keptPairs, keptCompares
}

func (e *Engine) claimOptionsFor(seat int, d Card) ClaimOptions {
	p := e.players[seat]
	var opts ClaimOptions
	// 翻牌人自己也参与翻牌响应：胡/碰/砍按手牌统计，吃仅翻牌人可先吃。
	// 翻牌在明示区时不能再次计入碰/砍的张数；补牌与庄家首摸会直接进手牌，
	// 此时 d 已包含在 count 中，需要减掉自己，避免把翻牌当成额外的同名手牌。
	if seat == e.claim.lastDiscardSeat && e.turn.lastCardIsDraw {
		if ok, _ := CanWin(allCards(p), p.Melds); ok && !e.tanDaBlocks(seat, Card{}, true) {
			opts.CanHu = true
		}
		count := countOf(p.Hand, d)
		hand := p.Hand
		if e.turn.lastDrawInHand {
			if idx := indexOf(p.Hand, d); idx >= 0 {
				count--
				// 补牌/庄家首摸时 d 已在手牌，吃的两张手牌不能再使用 d 自己。
				hand = append([]Card(nil), p.Hand...)
				hand = append(hand[:idx], hand[idx+1:]...)
			}
		}
		total := len(p.Hand) + len(p.ExposedDraws)
		// 有对必碰、有坎必招：翻牌是自己摸进的牌，碰/招不受此前过张影响；
		// 吃仍受同牌面过张限制（该牌面一旦过张，本局不能再吃）。
		// 补牌恰好凑成第 4 张时按垅处理，不自动招/碰，保留出牌权由玩家声明垅。
		if p.longCandidates[d.Face()] {
			opts.CanZhao = false
			opts.CanPeng = false
		} else {
			opts.CanZhao = count >= 3
			opts.CanPeng = count >= 2 && !claimWouldLeaveNoCard(p, total, 3, 1, false)
		}
		// 过张只禁吃被放弃的牌面，且不影响吃其他牌。
		if !p.passedChi(d) {
			opts.ChiOptions, opts.ChiCompareOptions = chiOptionsForClaim(p, hand, d, total, 3)
			opts.CanChi = len(opts.ChiOptions) > 0
		}
		opts.MustClaim = opts.CanZhao || opts.CanPeng
		applyBaoRestrictions(p, &opts)
		return opts
	}
	all := allCards(p)
	if ok, _ := CanWin(append(append([]Card(nil), all...), d), p.Melds); ok && !e.tanDaBlocks(seat, d, false) {
		opts.CanHu = true
	}
	count := countOf(all, d)
	total := len(all)
	// 招消耗 3 张手牌，凑成第 7 列时手牌仍可能保留将牌，不存在无牌可打；
	// 碰不补牌，凑成第 7 列会导致手牌归零，此时不提供碰，避免拆坎降级。
	opts.CanZhao = count >= 3
	opts.CanPeng = count >= 2 && !claimWouldLeaveNoCard(p, total, 2, 1, false)
	// 吃：翻牌只有翻牌人可先吃；翻牌被打出到出牌区后，才轮到下家吃。
	// 过张只禁吃被放弃的牌面，不影响碰与胡，也不影响吃其他牌。
	if !e.turn.lastCardIsDraw && seat == e.nextActive(e.claim.lastDiscardSeat) && !p.passedChi(d) {
		opts.ChiOptions, opts.ChiCompareOptions = chiOptionsForClaim(p, p.Hand, d, total, 2)
		opts.CanChi = len(opts.ChiOptions) > 0
	}
	opts.MustClaim = opts.CanZhao || opts.CanPeng
	applyBaoRestrictions(p, &opts)
	return opts
}

// applyBaoRestrictions 应用爆牌状态限制：禁吃碰、保留胡与招，有招必须招。
func applyBaoRestrictions(p *PlayerState, opts *ClaimOptions) {
	if !p.Bao {
		return
	}
	opts.CanChi = false
	opts.ChiOptions = nil
	opts.ChiCompareOptions = nil
	opts.CanPeng = false
	opts.MustClaim = opts.CanZhao
}

func (e *Engine) ClaimHu(seat int) error {
	return e.submitClaim(seat, Claim{Type: ClaimHu})
}

func (e *Engine) ClaimZhao(seat int) error {
	return e.submitClaim(seat, Claim{Type: ClaimZhao})
}

func (e *Engine) ClaimPeng(seat int) error {
	return e.submitClaim(seat, Claim{Type: ClaimPeng})
}

func (e *Engine) ClaimChi(seat int, cards [2]Card) error {
	return e.submitClaim(seat, Claim{Type: ClaimChi, Cards: []Card{cards[0], cards[1]}})
}

// ClaimChiWithCompare 吃牌时可一并提交比牌整列；存在多种比牌候选时必须指定。
func (e *Engine) ClaimChiWithCompare(seat int, cards [2]Card, compare []Card) error {
	return e.submitClaim(seat, Claim{Type: ClaimChi, Cards: []Card{cards[0], cards[1]}, Compare: append([]Card(nil), compare...)})
}

// Pass 放弃可选响应；过张只禁止本局再吃被放弃的牌面，不影响胡与碰。
// 必碰/必招不能放弃。
// 翻牌人过牌即放弃自摸/自吃/自碰，翻牌随后由系统自动打入牌河，不需要手动出牌。
func (e *Engine) Pass(seat int) error {
	if e.turn.phase == PhaseDeclaring {
		if e.declare.stage == DeclareStageSpecial {
			return e.DeclineSpecial(seat)
		}
		return e.DeclineBao(seat)
	}
	if e.turn.phase == PhaseDealerBao {
		return e.DeclineBao(seat)
	}
	if e.turn.phase == PhaseClaiming && e.turn.lastCardIsDraw && seat == e.claim.lastDiscardSeat {
		if e.turn.drawerAck {
			return ErrWrongPhase
		}
		// 可胡且同时可碰/招时仍必须表态，不能靠过牌跳过必碰/必招；
		// 不胡则超时自动执行招/碰。翻牌人过牌不承担过张惩罚（翻牌不是过张）。
		if opts, ok := e.claim.pending[seat]; ok && !e.claim.responded[seat] && opts.MustClaim {
			return ErrMustClaim
		}
		// 放弃翻牌自摸同样触发贪大。
		if opts, ok := e.claim.pending[seat]; ok && !e.claim.responded[seat] && opts.CanHu {
			e.markTanDaPass(seat, Card{}, true)
		}
		e.turn.drawerAck = true
		e.turn.drawAckRequired = false
		// 过牌即放弃本次自摸机会，翻牌由系统自动打入牌河。
		e.turn.justDrew = false
		e.players[seat].lastDraw = Card{}
		if _, ok := e.claim.pending[seat]; ok {
			e.claim.responded[seat] = true
			delete(e.claim.pending, seat)
			delete(e.claim.deadlines, seat)
			e.renewClaimDeadlines(seat)
		}
		e.recordAction("pass", seat, append([]Card(nil), e.claim.lastDiscard...), -1, "翻牌")
		e.maybeResolveClaims()
		return nil
	}
	if e.turn.phase != PhaseClaiming {
		return ErrWrongPhase
	}
	opts, ok := e.claim.pending[seat]
	if !ok || e.claim.responded[seat] {
		return ErrCannotClaim
	}
	if opts.MustClaim {
		return ErrMustClaim
	}
	// 放弃可胡的舍牌即触发贪大，本局之后只能胡番数更高的牌。
	if opts.CanHu && len(e.claim.lastDiscard) > 0 {
		e.markTanDaPass(seat, e.claim.lastDiscard[0], false)
	}
	e.claim.responded[seat] = true
	e.recordAction("pass", seat, nil, -1, "")
	delete(e.claim.deadlines, seat)
	e.renewClaimDeadlines(seat)
	if opts.CanChi {
		e.players[seat].markPassedChi(e.claim.lastDiscard)
	}
	e.maybeResolveClaims()
	return nil
}

// markPassedChi 记录本局主动过张的牌面；仅影响这些牌面后续能否再吃。
func (p *PlayerState) markPassedChi(cards []Card) {
	for _, card := range cards {
		if !card.Valid() {
			continue
		}
		if p.PassedChi == nil {
			p.PassedChi = make(map[Card]bool, len(cards))
		}
		p.PassedChi[card.Face()] = true
	}
}

// passedChi 判断该牌面是否已被主动过张。
func (p *PlayerState) passedChi(card Card) bool {
	return p.PassedChi[card.Face()]
}

func (e *Engine) submitClaim(seat int, claim Claim) error {
	if e.turn.phase != PhaseClaiming {
		return ErrWrongPhase
	}
	opts, ok := e.claim.pending[seat]
	if !ok || e.claim.responded[seat] {
		return ErrCannotClaim
	}
	switch claim.Type {
	case ClaimHu:
		if !opts.CanHu {
			return ErrCannotClaim
		}
	case ClaimZhao:
		if !opts.CanZhao {
			return ErrCannotClaim
		}
	case ClaimPeng:
		if !opts.CanPeng || opts.CanZhao {
			return ErrCannotClaim
		}
	case ClaimChi:
		idx := matchChiOptionIndex(opts.ChiOptions, claim.Cards)
		if !opts.CanChi || idx < 0 {
			return ErrCannotClaim
		}
		candidates := opts.ChiCompareOptions[idx]
		switch {
		case len(candidates) == 0:
			if len(claim.Compare) != 0 {
				return ErrCannotClaim
			}
			claim.Compare = nil
		case len(candidates) == 1:
			if len(claim.Compare) == 0 {
				claim.Compare = append([]Card(nil), candidates[0][:]...)
			} else {
				chosen, ok := matchCompareOption(candidates, claim.Compare)
				if !ok {
					// 比牌无法完成时不能吃，该牌面视为已过张。
					e.players[seat].markPassedChi(e.claim.lastDiscard)
					return ErrCannotClaim
				}
				claim.Compare = append([]Card(nil), chosen[:]...)
			}
		default:
			if len(claim.Compare) == 0 {
				return ErrMustCompare
			}
			chosen, ok := matchCompareOption(candidates, claim.Compare)
			if !ok {
				// 比牌无法完成时不能吃，该牌面视为已过张。
				e.players[seat].markPassedChi(e.claim.lastDiscard)
				return ErrCannotClaim
			}
			claim.Compare = append([]Card(nil), chosen[:]...)
		}
	default:
		return ErrCannotClaim
	}
	// 能胡却选择碰/招/吃，同样视为主动放弃本次胡牌机会（贪大）。
	if claim.Type != ClaimHu && opts.CanHu {
		selfDraw := e.turn.lastCardIsDraw && seat == e.claim.lastDiscardSeat
		card := Card{}
		if !selfDraw && len(e.claim.lastDiscard) > 0 {
			card = e.claim.lastDiscard[0]
		}
		e.markTanDaPass(seat, card, selfDraw)
	}
	e.claim.claims[seat] = claim
	e.claim.responded[seat] = true
	delete(e.claim.deadlines, seat)
	e.renewClaimDeadlines(seat)
	// 翻牌人自己响应翻牌时，同时视为已完成翻牌确认。
	if e.turn.lastCardIsDraw && seat == e.claim.lastDiscardSeat {
		e.turn.drawerAck = true
		e.turn.drawAckRequired = false
	}
	e.maybeResolveClaims()
	return nil
}

func (e *Engine) maybeResolveClaims() {
	if e.turn.lastCardIsDraw && !e.turn.drawerAck {
		return
	}
	for seat := range e.claim.pending {
		if !e.claim.responded[seat] {
			return
		}
	}
	e.resolveClaims()
}

// ExpireClaims 在配置了响应时限时，只处理各自已到期的座位：必碰/必招自动执行，其余可选响应视为放弃。
// 其他仍在倒计时的座位继续等待，不再被某一人的超时连带兜底。
func (e *Engine) ExpireClaims(now time.Time) bool {
	if e.turn.phase != PhaseClaiming || len(e.claim.deadlines) == 0 {
		return false
	}
	expired := false
	drawerExpired := false
	for seat, opts := range e.claim.pending {
		if e.claim.responded[seat] {
			continue
		}
		deadline, ok := e.claim.deadlines[seat]
		if !ok || now.Before(deadline) {
			continue
		}
		switch {
		case opts.CanZhao:
			e.claim.claims[seat] = Claim{Type: ClaimZhao}
		case opts.CanPeng:
			e.claim.claims[seat] = Claim{Type: ClaimPeng}
		}
		e.claim.responded[seat] = true
		delete(e.claim.deadlines, seat)
		expired = true
		if e.turn.lastCardIsDraw && seat == e.claim.lastDiscardSeat {
			drawerExpired = true
		}
	}
	if !expired {
		return false
	}
	// 翻牌人自己超时视为放弃：未执行胡/招/碰的翻牌人不得在随后直接自摸。
	if drawerExpired {
		e.turn.drawerAck = true
		e.turn.drawAckRequired = false
		if claim, ok := e.claim.claims[e.claim.lastDiscardSeat]; !ok || claim.Type != ClaimHu {
			e.turn.justDrew = false
			e.players[e.claim.lastDiscardSeat].lastDraw = Card{}
		}
	}
	e.maybeResolveClaims()
	return true
}

// ClaimExpiry 返回当前响应窗口中最早的座位截止时间，供前端倒计时。
func (e *Engine) ClaimExpiry() time.Time {
	if e.turn.phase != PhaseClaiming {
		return time.Time{}
	}
	var earliest time.Time
	for seat := range e.claim.pending {
		if e.claim.responded[seat] {
			continue
		}
		deadline, ok := e.claim.deadlines[seat]
		if !ok {
			continue
		}
		if earliest.IsZero() || deadline.Before(earliest) {
			earliest = deadline
		}
	}
	return earliest
}

const (
	// responseRenewGrace 为窗口内有人响应后，给未响应座位保留的最短剩余时间。
	responseRenewGrace = 10 * time.Second
	// maxResponseRenewals 限制同一响应窗口的活动续期次数，避免无限拖延。
	maxResponseRenewals = 2
)

// renewClaimDeadlines 在响应窗口内有人操作后，给仍未响应的座位续期，
// 避免“其他人刚操作完，我的倒计时只剩一两秒”。
func (e *Engine) renewClaimDeadlines(actor int) {
	if e.claim.renewals >= maxResponseRenewals || len(e.claim.deadlines) == 0 {
		return
	}
	now := time.Now()
	renewed := false
	for seat := range e.claim.pending {
		if seat == actor || e.claim.responded[seat] {
			continue
		}
		deadline, ok := e.claim.deadlines[seat]
		if !ok {
			continue
		}
		if next := now.Add(responseRenewGrace); deadline.Before(next) {
			e.claim.deadlines[seat] = next
			renewed = true
		}
	}
	if renewed {
		e.claim.renewals++
	}
}

// Abandon 在玩家离线/离场时立即处理其待执行操作，避免其他玩家无限等待。
// 自由出牌阶段复用 ExpireTurn 的代打策略；响应阶段与超时口径一致，
// 只执行必碰/必招，不自动胡，其余可选响应视为放弃。该玩家当前没有待执行操作时返回 false。
func (e *Engine) Abandon(seat int) bool {
	if seat < 0 || seat >= len(e.players) {
		return false
	}
	switch e.turn.phase {
	case PhaseDeclaring:
		if e.declare.stage == DeclareStageSpecial {
			return e.DeclineSpecial(seat) == nil
		}
		return e.DeclineBao(seat) == nil
	case PhaseDealerBao:
		return e.DeclineBao(seat) == nil
	case PhasePlaying:
		if !e.turn.awaiting || e.turn.current != seat {
			return false
		}
		// 立即触发代打，无需等待行动截止时间。
		e.turn.deadline = time.Now()
		return e.ExpireTurn(time.Now())
	case PhaseClaiming:
		opts, ok := e.claim.pending[seat]
		if !ok || e.claim.responded[seat] {
			return false
		}
		switch {
		case opts.CanZhao:
			e.claim.claims[seat] = Claim{Type: ClaimZhao}
		case opts.CanPeng:
			e.claim.claims[seat] = Claim{Type: ClaimPeng}
		}
		e.claim.responded[seat] = true
		// 翻牌人离线时同步完成翻牌确认；掉线不自动胡，清除刚摸牌状态，防止后续直接自摸。
		if e.turn.lastCardIsDraw && seat == e.claim.lastDiscardSeat {
			e.turn.drawerAck = true
			e.turn.drawAckRequired = false
			e.turn.justDrew = false
			e.players[seat].lastDraw = Card{}
		}
		e.maybeResolveClaims()
		return true
	default:
		return false
	}
}

// TrusteeAct 是掉线托管专用代打策略：能胡优先胡，不主动吃；
// 碰/招按规则中的必碰必招执行。与 Abandon 的区别只在响应阶段优先胡且不提交吃牌。
// 该玩家当前没有待执行操作时返回 false。
func (e *Engine) TrusteeAct(seat int) bool {
	if seat < 0 || seat >= len(e.players) {
		return false
	}
	switch e.turn.phase {
	case PhaseDeclaring:
		if e.declare.stage == DeclareStageSpecial {
			return e.DeclineSpecial(seat) == nil
		}
		return e.DeclineBao(seat) == nil
	case PhaseDealerBao:
		return e.DeclineBao(seat) == nil
	case PhasePlaying:
		if !e.turn.awaiting || e.turn.current != seat {
			return false
		}
		e.turn.deadline = time.Now()
		return e.ExpireTurn(time.Now())
	case PhaseClaiming:
		opts, ok := e.claim.pending[seat]
		if !ok || e.claim.responded[seat] {
			return false
		}
		switch {
		case opts.CanHu:
			e.claim.claims[seat] = Claim{Type: ClaimHu}
		case opts.CanZhao:
			e.claim.claims[seat] = Claim{Type: ClaimZhao}
		case opts.CanPeng:
			e.claim.claims[seat] = Claim{Type: ClaimPeng}
		}
		e.claim.responded[seat] = true
		// 与超时口径一致：翻牌人离线时完成翻牌确认；未胡则清除刚摸牌状态，防止后续直接自摸。
		if e.turn.lastCardIsDraw && seat == e.claim.lastDiscardSeat {
			e.turn.drawerAck = true
			e.turn.drawAckRequired = false
			e.turn.justDrew = false
			e.players[seat].lastDraw = Card{}
		}
		e.maybeResolveClaims()
		return true
	default:
		return false
	}
}

// removeLastDiscard 在舍牌被吃碰招胡取走时，将其从打牌者的牌河中移除。
func (e *Engine) removeLastDiscard(seat int) {
	if seat < 0 || seat >= len(e.players) {
		return
	}
	p := e.players[seat]
	if n := len(p.Discards); n > 0 {
		p.Discards = p.Discards[:n-1]
	}
	if n := len(p.DiscardTags); n > 0 {
		p.DiscardTags = p.DiscardTags[:n-1]
	}
}

func (e *Engine) resolveClaims() {
	d := e.claim.lastDiscard[0]
	source := e.claim.lastDiscardSeat
	isDraw := e.turn.lastCardIsDraw
	if winner, ok := e.pickClaim(ClaimHu); ok {
		if isDraw {
			e.takeDrawnCard(source, d)
		} else {
			e.removeLastDiscard(source)
		}
		p := e.players[winner]
		p.Hand = insertHand(p.Hand, d)
		analysis, shaped := AnalyzeWin(allCards(p), p.Melds)
		pre := analysisPtr(analysis, shaped)
		// 翻牌人胡自己的翻牌按自摸结算，保留自摸与空中飞等番型。
		if isDraw && winner == source {
			e.finishHu(winner, -1, WinSelfDraw, analysis.HuShu, SpecialWinNormal, pre)
			return
		}
		e.finishHu(winner, source, WinDiscard, analysis.HuShu, SpecialWinNormal, pre)
		return
	}
	if winner, ok := e.pickClaim(ClaimZhao); ok {
		if isDraw {
			e.takeDrawnCard(source, d)
			// 翻牌被招走后不再存在“第 21 张”，天胡窗口立即关闭。
			e.turn.dealerOpeningDraw = false
		} else {
			e.removeLastDiscard(source)
		}
		e.applyZhao(winner, source, d)
		return
	}
	if winner, ok := e.pickClaim(ClaimPeng); ok {
		if isDraw {
			e.takeDrawnCard(source, d)
			e.turn.dealerOpeningDraw = false
		} else {
			e.removeLastDiscard(source)
		}
		e.applyPeng(winner, source, d)
		return
	}
	if winner, ok := e.pickClaim(ClaimChi); ok {
		if isDraw {
			e.takeDrawnCard(source, d)
			e.turn.dealerOpeningDraw = false
		} else {
			e.removeLastDiscard(source)
		}
		e.applyChi(winner, source, d)
		return
	}
	if isDraw {
		e.completeDraw()
	} else {
		e.advanceAfterDiscard()
	}
}

// pickClaim 同类冲突取距来源最近的一家，即出牌者下家优先（逆时针顺序）。
func (e *Engine) pickClaim(t ClaimType) (int, bool) {
	best, bestDist := -1, len(e.players)+1
	for seat, claim := range e.claim.claims {
		if claim.Type != t {
			continue
		}
		dist := (seat - e.claim.lastDiscardSeat + len(e.players)) % len(e.players)
		if dist < bestDist {
			best, bestDist = seat, dist
		}
	}
	return best, best >= 0
}

func (e *Engine) applyPeng(seat, source int, d Card) {
	p := e.players[seat]
	hasQR := d.QR || hasQRFace(allCards(p), d)
	removeNAny(p, d, 2)
	cards := buildMeldCards(d, 3, hasQR)
	p.Melds = append(p.Melds, Meld{Kind: MeldPeng, Cards: cards, FromSeat: source})
	e.recordAction("peng", seat, append([]Card(nil), cards...), source, "")
	// 碰同样占用一次进牌，避免闲家起手有垅时因必须先碰而无法示众。
	p.HasEntered = true
	// 碰没有摸牌，清空上一轮残留的摸牌标记，避免误判空中飞或直接自摸。
	p.lastDraw = Card{}
	p.baoNext = false
	e.turn.justDrew = false
	e.clearClaimState()
	e.turn.inPlayFirstWall = false
	e.turn.inPlayLastWall = false
	e.turn.current = seat
	e.turn.awaiting = true
	e.turn.opening = false
	e.armTurnDeadline()
}

func (e *Engine) applyZhao(seat, source int, d Card) {
	p := e.players[seat]
	hasQR := d.QR || hasQRFace(allCards(p), d)
	removeNAny(p, d, 3)
	cards := buildMeldCards(d, 4, hasQR)
	p.Melds = append(p.Melds, Meld{Kind: MeldZhao, Cards: cards, FromSeat: source})
	e.recordAction("zhao", seat, append([]Card(nil), cards...), source, "")
	p.ZhaoCount++
	p.QuadActionCount++
	p.HasEntered = true
	e.clearClaimState()
	e.turn.inPlayFirstWall = false
	e.turn.inPlayLastWall = false
	e.turn.current = seat
	e.turn.awaiting = false
	e.turn.opening = false
	if e.cfg.Enabled(SpecialThreeZhaoWin) && p.ZhaoCount >= 3 {
		e.finishHu(seat, -1, WinSelfDraw, 0, SpecialWinThreeZhao, nil)
		return
	}
	// 招不补牌：第一次招必须出牌，其余情况免出并直接下家翻牌。
	e.finishZhao(seat)
}

func (e *Engine) applyChi(seat, source int, d Card) {
	p := e.players[seat]
	claim := e.claim.claims[seat]
	c1, c2 := claim.Cards[0].Face(), claim.Cards[1].Face()
	hasQR := d.QR || hasQRFace(p.Hand, c1) || hasQRFace(p.Hand, c2)
	removeOne(p, c1)
	removeOne(p, c2)
	cards := []Card{c1, c2, d.Face()}
	if hasQR {
		cards[0].QR = true
	}
	meld := Meld{Kind: MeldChi, Cards: cards, FromSeat: source}
	p.Melds = append(p.Melds, meld)
	e.recordAction("chi", seat, append([]Card(nil), meld.Cards...), source, "")
	// 比牌：吃牌（相连列或同点吃）后，手牌中与舍牌同面的牌若能与另两张手牌组成一列，
	// 则整列移入明牌。
	if len(claim.Compare) == 3 {
		compare := make([]Card, 0, 3)
		compareQR := false
		for _, card := range claim.Compare {
			face := card.Face()
			if !compareQR && hasQRFace(p.Hand, face) {
				compareQR = true
			}
			compare = append(compare, face)
		}
		for _, card := range claim.Compare {
			removeOne(p, card)
		}
		if compareQR {
			compare[0].QR = true
		}
		p.Melds = append(p.Melds, Meld{Kind: MeldChi, Cards: compare, FromSeat: -1})
		e.recordAction("chi", seat, compare, -1, "比牌")
	}
	p.HasEntered = true
	// 吃同样没有摸牌，清理上一轮残留的摸牌标记。
	p.lastDraw = Card{}
	p.baoNext = false
	e.turn.justDrew = false
	e.clearClaimState()
	e.turn.inPlayFirstWall = false
	e.turn.inPlayLastWall = false
	e.turn.current = seat
	e.turn.awaiting = true
	e.turn.opening = false
	e.armTurnDeadline()
}

func (e *Engine) clearClaimState() {
	e.claim.pending = nil
	e.claim.claims = nil
	e.claim.responded = nil
	e.claim.deadlines = nil
	e.claim.renewals = 0
	e.claim.lastDiscard = nil
	e.claim.lastDiscardSeat = -1
	e.turn.lastCardIsDraw = false
	e.turn.drawAckRequired = false
	e.turn.drawerAck = false
	e.turn.phase = PhasePlaying
}
