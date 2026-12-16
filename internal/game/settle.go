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
	analysis, shaped := Analyze(allCards(p), p.Melds)
	special := SpecialWinNormal
	if !shaped || analysis.HuShu < MinHuToWin {
		if e.cfg.Enabled(SpecialThreeZhaoWin) && p.ZhaoCount >= 3 {
			special = SpecialWinThreeZhao
		} else {
			return ErrCannotWin
		}
	}
	huShu := analysis.HuShu
	// 庄家第 21 张自摸固定按“天胡”结算，不再叠加空中飞。
	if e.cfg.Enabled(SpecialAirFly) && !e.turn.dealerOpeningDraw &&
		(drawClaim || (e.turn.phase == PhasePlaying && p.lastDraw.Valid())) {
		special = SpecialWinAirFly
	}
	bao := p.baoNextBao()
	if special == SpecialWinAirFly {
		bao = "顶爆"
	}
	e.finishHu(seat, -1, WinSelfDraw, huShu, special, bao, analysisPtr(analysis, shaped))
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

func (e *Engine) finishHu(winner, discarder int, wt WinType, huShu int, special, bao string, pre *HandAnalysis) {
	p := e.players[winner]
	all := allCards(p)
	var analysis HandAnalysis
	shaped := pre != nil
	if shaped {
		analysis = *pre
	} else {
		analysis, shaped = Analyze(all, p.Melds)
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
	if bao == "" && p.baoNext && wt == WinSelfDraw {
		bao = "地爆"
	}
	// 黑摆是起手直接判定的固定分特殊胡：不计胡息，也不叠加天爆/地爆/爆牌名堂。
	if special == SpecialWinBlackOpening {
		huShu = 0
		bao = ""
	}
	// 红底判定牌：胡牌后取当前牌堆第一张，牌堆已空时取发牌时牌堆最后一张。
	bottom := e.redBottomCard()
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
	score := ComputeScore(ScoreInput{
		Config: e.cfg, HuShu: huShu, WinnerSeat: winner, DiscarderSeat: discarder,
		WinType: wt, PlayerCount: len(e.players), DealerSeat: e.dealer,
		Cards: cards, Groups: groups, QuadCount: quadCount, SpecialWin: special,
		BaoType: bao, BottomCard: bottom, CircleCard: e.settle.circleCard, ActivePlayers: active,
		BaoCount: baoCount, WinnerBao: p.Bao, NoSelfDrawFan: noSelfDrawFan,
		TianHu: tianHu, DiHu: diHu,
		WaterDrift:   e.turn.inPlayFirstWall,
		SeaBottom:    e.turn.inPlayLastWall,
		SeaBottomPao: wt == WinDiscard && len(e.turn.wall) == 0 && !e.turn.inPlayLastWall,
	})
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
	e.recordAction("hu", winner, cards, discarder, winDetail)
	if !e.cfg.Enabled(SpecialBloodBattle) {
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

// finishHuWithReady 血战最后一胡且牌墙耗尽：把查叫结果并入同一条胡牌结果，
// 避免 finishDraw 覆盖 WinnerSeat / WinType / HuShu 等胡牌信息。
func (e *Engine) finishHuWithReady() {
	deltas, ting := e.checkReadyScores()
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
		res.TotalDeltas = append([]int(nil), e.settle.totalDeltas...)
	}
	e.recordAction("draw_result", -1, nil, -1, fmt.Sprintf("血战查叫，下叫座位 %v", ting))
	e.clearClaimState()
	e.turn.phase = PhaseFinished
	e.turn.awaiting = false
	e.turn.deadline = time.Time{}
}

// finishDraw 黄庄查叫：未下叫者按已下叫者的最佳听口查双赔付。
func (e *Engine) finishDraw() {
	deltas, ting := e.checkReadyScores()
	// 荒庄庄家不变；血战无人胡牌时同样不换庄。
	nextDealer := e.dealer
	if e.cfg.Enabled(SpecialBloodBattle) && e.settle.firstWinner >= 0 {
		nextDealer = e.settle.firstWinner
	}
	for seat, delta := range deltas {
		e.settle.totalDeltas[seat] += delta
	}
	e.settle.resultSeq++
	e.settle.result = &RoundResult{
		WinnerSeat: -1, DiscarderSeat: -1, Reason: "draw", Seq: e.settle.resultSeq,
		Score: ScoreResult{Deltas: deltas}, NextDealerSeat: nextDealer,
		TotalDeltas: append([]int(nil), e.settle.totalDeltas...), TingSeats: ting, BaoSeats: e.baoSeats(),
	}
	e.recordAction("draw_result", -1, nil, -1, fmt.Sprintf("下叫座位 %v", ting))
	e.clearClaimState()
	e.turn.phase = PhaseFinished
	e.turn.awaiting = false
	e.turn.deadline = time.Time{}
}

func (e *Engine) checkReadyScores() ([]int, []int) {
	deltas := make([]int, len(e.players))
	ready := make([]bool, len(e.players))
	payments := make([]int, len(e.players))
	bottom := e.redBottomCard()
	var ting []int
	for seat, p := range e.players {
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
		extraFan := 1 + checkBottomBonus(e.cfg, p, bottom)
		for suit := SuitLower; suit <= SuitUpper; suit++ {
			for rank := RankMin; rank <= RankMax; rank++ {
				s, r := suitIndex(suit), int(rank)
				cnt[s][r]++
				if cnt[s][r] <= 3 {
					analysis, shaped := analyzeCounts(&cnt, len(base)+1, p.Melds)
					if shaped && analysis.HuShu >= MinHuToWin {
						ready[seat] = true
						card := Card{Suit: suit, Rank: rank}
						cards := make([]Card, 0, len(base)+1+meldCards)
						cards = append(cards, base...)
						cards = append(cards, card)
						for _, meld := range p.Melds {
							cards = append(cards, meld.Cards...)
						}
						points := SettlePoints(ScoreInput{
							Config: e.cfg, HuShu: analysis.HuShu, WinnerSeat: seat, WinType: WinDiscard,
							PlayerCount: len(e.players), DealerSeat: e.dealer, Cards: cards,
							Groups: analysis.Groups, BottomCard: bottom, CircleCard: e.settle.circleCard,
							// 查双及底牌名堂作为附加番，沿用胡牌同一套算分逻辑。
							ExtraFan: extraFan,
						})
						if points > payments[seat] {
							payments[seat] = points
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
	return deltas, ting
}

// redBottomCard 返回红底判定牌：胡牌后取当前牌堆第一张；牌堆为空时取发牌时牌堆最后一张。
func (e *Engine) redBottomCard() Card {
	if len(e.turn.wall) > 0 {
		return e.turn.wall[0]
	}
	return e.settle.bottomCard
}

func checkBottomBonus(cfg RuleConfig, p *PlayerState, bottom Card) int {
	bonus := 0
	if !bottom.Valid() {
		return 0
	}
	for _, meld := range p.Melds {
		if meld.Kind != MeldPeng && meld.Kind != MeldKan || !sameFace(meld.Face(), bottom) {
			continue
		}
		if cfg.Enabled(SpecialRedBottom) && bottom.IsRed() {
			bonus++ // 查叫时由普通续翻提升为归，两番合计
		}
	}
	return bonus
}

// IsTing 判断座位是否下叫；已退出的血战赢家返回 false。
func (e *Engine) IsTing(seat int) bool {
	if seat < 0 || seat >= len(e.players) || e.players[seat].Out {
		return false
	}
	p := e.players[seat]
	for suit := SuitLower; suit <= SuitUpper; suit++ {
		for rank := RankMin; rank <= RankMax; rank++ {
			hand := append(allCards(p), Card{Suit: suit, Rank: rank})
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

func (p *PlayerState) baoNextBao() string {
	if p.baoNext {
		return "地爆"
	}
	return ""
}
