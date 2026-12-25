package game

import (
	"fmt"
	"time"
)

// SelfDrawWin 声明自摸或起手特殊胡。摸牌有其他玩家待响应时，自摸优先。
func (e *Engine) SelfDrawWin(seat int) error {
	if e.turn.phase == PhaseFinished {
		return ErrGameFinished
	}
	if seat < 0 || seat >= len(e.players) || e.players[seat].Out {
		return ErrCannotWin
	}
	// 摆牌（黑摆 / 三拢四坎）只在开局声明阶段有效，且必须由待表态座位主动声明。
	if e.turn.phase == PhaseDeclaring {
		return e.DeclareSpecial(seat)
	}
	if e.turn.current != seat {
		return ErrNotYourTurn
	}
	drawClaim := e.turn.phase == PhaseClaiming && e.turn.lastCardIsDraw && e.claim.lastDiscardSeat == seat && !e.turn.drawerAck
	if !drawClaim && (e.turn.phase != PhasePlaying || !e.turn.awaiting) {
		return ErrNotYourTurn
	}

	p := e.players[seat]
	// 自摸必须发生在刚摸牌之后（含庄家起手、翻牌自响应）；碰/吃/招本身不摸牌，
	// 不能借上一轮残留状态直接自摸。三招胡不依赖摸牌，单独放行。
	threeZhao := e.cfg.Enabled(SpecialThreeZhaoWin) && p.ZhaoCount >= 3
	if !drawClaim && !e.turn.justDrew && !e.turn.opening && !threeZhao {
		return ErrCannotWin
	}
	analysis, shaped := AnalyzeWin(allCards(p), p.Melds)
	special := SpecialWinNormal
	if !shaped || analysis.HuShu < MinHuToWin {
		if e.cfg.Enabled(SpecialThreeZhaoWin) && p.ZhaoCount >= 3 {
			special = SpecialWinThreeZhao
		} else {
			return ErrCannotWin
		}
	}
	huShu := analysis.HuShu
	if special == SpecialWinNormal && e.tanDaBlocks(seat, Card{}, true) {
		return ErrTanDaTooSmall
	}
	e.finishHu(seat, -1, WinSelfDraw, huShu, special, analysisPtr(analysis, shaped))
	return nil
}

func (e *Engine) openingSpecial(seat int) (string, bool) {
	p := e.players[seat]
	if e.cfg.Enabled(SpecialBlackOpening) {
		// 手牌与已示众的起手垅都计入黑摆判定。
		allBlack := len(p.Hand)+len(p.Melds) > 0
		for _, card := range p.Hand {
			if card.IsRed() {
				allBlack = false
				break
			}
		}
		for _, meld := range p.Melds {
			for _, card := range meld.Cards {
				if card.IsRed() {
					allBlack = false
					break
				}
			}
		}
		if allBlack {
			return SpecialWinBlackOpening, true
		}
	}
	if e.cfg.Enabled(SpecialThreeLongFourKan) {
		quads, kans := 0, 0
		for _, count := range CountByFace(p.Hand) {
			switch count {
			case 4:
				quads++
			case 3:
				kans++
			}
		}
		// 声明阶段已示众的垅同样计入三垅。
		for _, meld := range p.Melds {
			if meld.Kind == MeldLong {
				quads++
			}
		}
		if quads >= 3 || kans >= 4 {
			return SpecialWinThreeLongKan, true
		}
	}
	return SpecialWinNormal, false
}

// analysisPtr 仅在已确认成型时返回分析结果指针，避免 finishHu 重复拆牌。
func analysisPtr(analysis HandAnalysis, shaped bool) *HandAnalysis {
	if !shaped {
		return nil
	}
	return &analysis
}

// huScoreContext 汇总一次胡牌的结算上下文。
// 正式结算与贪大的番数预判共用，保证“放弃时的番数”与“实际胡牌番数”口径一致。
type huScoreContext struct {
	Input     ScoreInput
	Groups    []Meld
	Shaped    bool
	SpecialHu []HuItem
}

func (e *Engine) huScoreContext(winner int, extra Card, discarder int, wt WinType, huShu int, special string, pre *HandAnalysis) huScoreContext {
	p := e.players[winner]
	all := allCards(p)
	if extra.Valid() {
		// 弃牌胡在正式结算前尚未并入赢家手牌，预判时补入本次胡牌张。
		all = append(append([]Card(nil), all...), extra)
	}
	var analysis HandAnalysis
	shaped := pre != nil
	if shaped {
		analysis = *pre
	} else {
		analysis, shaped = AnalyzeWin(all, p.Melds)
	}
	if shaped {
		huShu = analysis.HuShu
	}
	groups := append([]Meld(nil), p.Melds...)
	if shaped {
		groups = analysis.Groups
	}
	cards := append([]Card(nil), all...)
	for _, meld := range p.Melds {
		cards = append(cards, meld.Cards...)
	}
	quadCount := 0
	for _, group := range groups {
		if group.Kind.IsQuad() {
			quadCount++
		}
	}
	if !shaped {
		for _, count := range CountByFace(all) {
			if count == 4 {
				quadCount++
			}
		}
	}
	// 黑摆不计胡息；三拢四坎/三招胡只统计牌型本身的胡息。
	var specialHuDetails []HuItem
	switch special {
	case SpecialWinBlackOpening:
		huShu = 0
	case SpecialWinThreeLongKan:
		huShu, specialHuDetails = threeLongFourKanHu(p.Hand, p.Melds)
	case SpecialWinThreeZhao:
		huShu, specialHuDetails = threeZhaoHu(p.Melds)
	}
	// 本局底牌：发牌时牌墙最后一张，红底与堂底归共用。
	bottom := e.settle.bottomCard
	active := make([]bool, len(e.players))
	baoCount := 0
	for i, player := range e.players {
		active[i] = !player.Out
		if player.Bao {
			baoCount++
		}
	}
	// 天胡仅限庄家第 21 张自摸胡（无论是否爆牌）。
	// 未爆庄家第 21 张胡算天胡，但不成立自摸名堂；已爆庄家第 21 张胡仍算自摸。
	noSelfDrawFan := wt == WinSelfDraw && winner == e.dealer && e.turn.dealerOpeningDraw && !p.Bao
	tianHu := wt == WinSelfDraw && winner == e.dealer && e.turn.dealerOpeningDraw
	// 地胡仅限庄家本局第一次手动弃牌被闲家胡；爆牌后第 21 张自动过出的牌不算。
	diHu := wt == WinDiscard && discarder == e.dealer && e.turn.discardCount == 1 && !e.turn.opening21Discarded
	return huScoreContext{
		Input: ScoreInput{
			Config: e.cfg, HuShu: huShu, WinnerSeat: winner, DiscarderSeat: discarder,
			WinType: wt, PlayerCount: len(e.players), DealerSeat: e.dealer,
			Cards: cards, Groups: groups, QuadCount: quadCount, SpecialWin: special,
			BottomCard: bottom, CircleCard: e.settle.circleCard, ActivePlayers: active,
			BaoCount: baoCount, NoSelfDrawFan: noSelfDrawFan,
			TianHu: tianHu, DiHu: diHu,
			BeforeFirstPlayDraw: e.turn.playDrawSeq == 0,
			WaterDrift:          e.turn.inPlayFirstWall,
			SeaBottom:           e.turn.inPlayLastWall,
			SeaBottomPao:        wt == WinDiscard && len(e.turn.wall) == 0 && !e.turn.inPlayLastWall,
		},
		Groups:    groups,
		Shaped:    shaped,
		SpecialHu: specialHuDetails,
	}
}

func (e *Engine) finishHu(winner, discarder int, wt WinType, huShu int, special string, pre *HandAnalysis) {
	p := e.players[winner]
	hc := e.huScoreContext(winner, Card{}, discarder, wt, huShu, special, pre)
	huShu = hc.Input.HuShu
	score := ComputeScore(hc.Input)
	// 常规胡牌按最终拆牌给出逐列胡息；三拢四坎/三招胡给出对应特殊牌型构成。
	if hc.Shaped && special == SpecialWinNormal {
		score.HuDetails = HuBreakdown(hc.Groups)
	} else if hc.SpecialHu != nil {
		score.HuDetails = hc.SpecialHu
	}
	for seat, delta := range score.Deltas {
		e.settle.totalDeltas[seat] += delta
	}
	e.settle.resultSeq++
	// 换庄：庄家胡牌或荒庄时庄家不变；闲家胡牌时庄家顺移到下家。
	// 血战沿用「本局首个胡家坐庄」。
	nextDealer := e.dealer
	if e.cfg.Enabled(SpecialBloodBattle) {
		if e.settle.firstWinner >= 0 {
			nextDealer = e.settle.firstWinner
		} else {
			nextDealer = winner
		}
	} else if winner != e.dealer {
		nextDealer = (e.dealer + 1) % len(e.players)
	}
	e.settle.result = &RoundResult{
		WinnerSeat: winner, DiscarderSeat: discarder, WinType: wt, HuShu: huShu,
		Score: score, Reason: "hu", Seq: e.settle.resultSeq, NextDealerSeat: nextDealer,
		TotalDeltas: append([]int(nil), e.settle.totalDeltas...), BaoSeats: e.baoSeats(),
	}
	winDetail := "self_draw"
	if wt == WinDiscard {
		winDetail = "discard"
	}
	e.recordAction("hu", winner, hc.Input.Cards, discarder, winDetail)
	// 起手摆牌（黑摆/三拢四坎）是一次性特殊胡，立即结束本局；
	// 即使开启血战也不再让其余玩家继续，避免结算结果被后续黄庄覆盖。
	openingSpecial := special == SpecialWinBlackOpening || special == SpecialWinThreeLongKan
	if !e.cfg.Enabled(SpecialBloodBattle) || openingSpecial {
		e.turn.phase = PhaseFinished
		e.turn.awaiting = false
		return
	}
	if e.settle.firstWinner < 0 {
		e.settle.firstWinner = winner
	}
	p.Out = true
	e.clearClaimState()
	e.turn.awaiting = false
	e.turn.opening = false
	if e.activeCount() <= 1 {
		e.turn.phase = PhaseFinished
		return
	}
	if len(e.turn.wall) == 0 {
		e.finishHuWithReady()
		return
	}
	e.startTurn(e.nextActive(winner))
}

// candidateHuFan 计算某座位此刻胡牌的常规总番数。
// selfDraw 为 true 时按自摸口径；否则按胡 card（弃牌响应）口径。
// 返回 ok=false 表示不满足常规胡条件（未成型或胡息不足），不参与贪大比较。
func (e *Engine) candidateHuFan(seat int, card Card, selfDraw bool) (int, bool) {
	if seat < 0 || seat >= len(e.players) {
		return 0, false
	}
	p := e.players[seat]
	all := allCards(p)
	discarder := -1
	if selfDraw {
		if ok, _ := CanWin(all, p.Melds); !ok {
			return 0, false
		}
	} else {
		if !card.Valid() {
			return 0, false
		}
		all = append(append([]Card(nil), all...), card)
		if ok, _ := CanWin(all, p.Melds); !ok {
			return 0, false
		}
		discarder = e.claim.lastDiscardSeat
	}
	wt := WinSelfDraw
	if !selfDraw {
		wt = WinDiscard
	}
	hc := e.huScoreContext(seat, card, discarder, wt, 0, SpecialWinNormal, nil)
	fan, _, _, _, _ := EvaluateFan(hc.Input)
	return fan, true
}

// tanDaBlocks 判断该座位本次胡牌是否低于贪大门槛。
// 三招胡等特殊胡不计算番数，由调用方单独放行，不走此判定。
func (e *Engine) tanDaBlocks(seat int, card Card, selfDraw bool) bool {
	p := e.players[seat]
	if !p.TanDaActive {
		return false
	}
	fan, ok := e.candidateHuFan(seat, card, selfDraw)
	return ok && fan <= p.TanDaMinFan
}

// markTanDaPass 记录一次主动放弃胡牌；门槛取历次放弃时可胡牌的最高番。
func (e *Engine) markTanDaPass(seat int, card Card, selfDraw bool) {
	fan, ok := e.candidateHuFan(seat, card, selfDraw)
	if !ok {
		return
	}
	p := e.players[seat]
	if !p.TanDaActive || fan > p.TanDaMinFan {
		p.TanDaActive = true
		p.TanDaMinFan = fan
	}
}

// finishHuWithReady 血战最后一胡且牌墙耗尽：把查叫结果并入同一条胡牌结果，
// 避免 finishDraw 覆盖 WinnerSeat / WinType / HuShu 等胡牌信息。
func (e *Engine) finishHuWithReady() {
	deltas, ting, details := e.checkReadyDetails()
	for seat, delta := range deltas {
		e.settle.totalDeltas[seat] += delta
	}
	if res := e.settle.result; res != nil {
		for seat, delta := range deltas {
			if seat < len(res.Score.Deltas) {
				res.Score.Deltas[seat] += delta
			}
		}
		res.TingSeats = ting
		res.ReadyDetails = details
		res.TotalDeltas = append([]int(nil), e.settle.totalDeltas...)
	}
	e.recordAction("draw_result", -1, nil, -1, fmt.Sprintf("血战查叫，下叫座位 %v", ting))
	e.clearClaimState()
	e.turn.phase = PhaseFinished
	e.turn.awaiting = false
	e.turn.deadline = time.Time{}
}

// finishDraw 黄庄：兴文开启查叫时，未下叫者按各下叫者的最佳听口赔付；泸州直接结束。
func (e *Engine) finishDraw() {
	deltas, ting, details := e.checkReadyDetails()
	// 荒庄换庄：血战沿用首个胡家坐庄（无人胡牌不换庄）；
	// 其余模式庄家已下叫则连庄，未下叫则顺移到下家（下叫判定自动执行，无需玩家操作）。
	nextDealer := e.dealer
	if e.cfg.Enabled(SpecialBloodBattle) {
		if e.settle.firstWinner >= 0 {
			nextDealer = e.settle.firstWinner
		}
	} else if !e.IsTing(e.dealer) {
		nextDealer = (e.dealer + 1) % len(e.players)
	}
	for seat, delta := range deltas {
		e.settle.totalDeltas[seat] += delta
	}
	e.settle.resultSeq++
	e.settle.result = &RoundResult{
		WinnerSeat: -1, DiscarderSeat: -1, Reason: "draw", Seq: e.settle.resultSeq,
		Score: ScoreResult{Deltas: deltas, BottomCard: e.settle.bottomCard}, NextDealerSeat: nextDealer,
		TotalDeltas: append([]int(nil), e.settle.totalDeltas...), TingSeats: ting, BaoSeats: e.baoSeats(),
		ReadyDetails: details,
	}
	e.recordAction("draw_result", -1, nil, -1, fmt.Sprintf("下叫座位 %v", ting))
	e.clearClaimState()
	e.turn.phase = PhaseFinished
	e.turn.awaiting = false
	e.turn.deadline = time.Time{}
}

func (e *Engine) checkReadyScores() ([]int, []int) {
	deltas, ting, _ := e.checkReadyDetails()
	return deltas, ting
}

// checkReadyDetails 在查叫算分的同时输出逐座位明细，供结算展示复用；
// 每个座位只保留分值最高的一个听口，与赔付口径一致。
func (e *Engine) checkReadyDetails() ([]int, []int, []ReadyDetail) {
	deltas := make([]int, len(e.players))
	if !e.cfg.IsXingwen() || !e.cfg.Enabled(SpecialCheckReady) {
		return deltas, nil, nil
	}
	ready := make([]bool, len(e.players))
	payments := make([]int, len(e.players))
	details := make([]ReadyDetail, len(e.players))
	var ting []int
	for seat, p := range e.players {
		details[seat] = ReadyDetail{Seat: seat, Out: p.Out}
		if p.Out {
			continue
		}
		// 每个座位只构建一次牌面计数，20 张候选牌用 +1/-1 增量复用。
		base := allCards(p)
		cnt, ok := buildHandCounts(base)
		if !ok {
			continue
		}
		meldCards := 0
		for _, meld := range p.Melds {
			meldCards += len(meld.Cards)
		}
		for suit := SuitLower; suit <= SuitUpper; suit++ {
			for rank := RankMin; rank <= RankMax; rank++ {
				s, r := suitIndex(suit), int(rank)
				cnt[s][r]++
				if cnt[s][r] <= DeckPerCard {
					analysis, shaped := analyzeWinCounts(&cnt, len(base)+1, p.Melds)
					if shaped && analysis.HuShu >= MinHuToWin {
						ready[seat] = true
						card := Card{Suit: suit, Rank: rank}
						cards := make([]Card, 0, len(base)+1+meldCards)
						cards = append(cards, base...)
						cards = append(cards, card)
						for _, meld := range p.Melds {
							cards = append(cards, meld.Cards...)
						}
						score := evaluateScore(ScoreInput{
							Config: e.cfg, HuShu: analysis.HuShu, WinnerSeat: seat, WinType: WinDiscard,
							PlayerCount: len(e.players), DealerSeat: e.dealer, Cards: cards,
							Groups: analysis.Groups, BottomCard: e.settle.bottomCard,
							CircleCard: e.settle.circleCard,
						})
						if score.Points > payments[seat] {
							payments[seat] = score.Points
							details[seat].Ting = true
							details[seat].WinCard = card
							details[seat].HuShu = analysis.HuShu
							details[seat].Fan = score.Fan
							details[seat].Points = score.Points
							details[seat].Patterns = append([]string(nil), score.Patterns...)
							details[seat].FanDetails = append([]FanItem(nil), score.FanDetails...)
							details[seat].HuDetails = HuBreakdown(analysis.Groups)
						}
					}
				}
				cnt[s][r]--
			}
		}
		if ready[seat] {
			ting = append(ting, seat)
		}
	}
	for from := range e.players {
		if e.players[from].Out || ready[from] {
			continue
		}
		for _, to := range ting {
			deltas[from] -= payments[to]
			deltas[to] += payments[to]
		}
	}
	for seat := range details {
		details[seat].Delta = deltas[seat]
	}
	return deltas, ting, details
}

// IsTing 判断座位是否下叫；已退出的血战赢家返回 false。
func (e *Engine) IsTing(seat int) bool {
	if seat < 0 || seat >= len(e.players) || e.players[seat].Out {
		return false
	}
	p := e.players[seat]
	base := allCards(p)
	counts := CountByFace(base)
	for suit := SuitLower; suit <= SuitUpper; suit++ {
		for rank := RankMin; rank <= RankMax; rank++ {
			card := Card{Suit: suit, Rank: rank}
			// 同牌面已满四张时无法再补入该牌，跳过避免五张同面误判下叫。
			if counts[card.Face()] >= DeckPerCard {
				continue
			}
			hand := append(append([]Card(nil), base...), card)
			if ok, _ := CanWin(hand, p.Melds); ok {
				return true
			}
		}
	}
	return false
}

// baoSeats 返回本局爆牌座位列表，按座位号升序。
func (e *Engine) baoSeats() []int {
	var seats []int
	for _, p := range e.players {
		if p.Bao {
			seats = append(seats, p.Seat)
		}
	}
	return seats
}
