package game

import "fmt"

// 推荐动作，与 proto ActionRecommendation.action 保持一致。
const (
	RecommendDiscard     = "discard"
	RecommendSelfDrawWin = "self_draw_win"
	RecommendDeclareQuad = "declare_quad"
	RecommendClaimHu     = "claim_hu"
	RecommendClaimZhao   = "claim_zhao"
	RecommendClaimPeng   = "claim_peng"
	RecommendClaimChi    = "claim_chi"
	RecommendPass        = "pass"
	RecommendDeclareBao  = "declare_bao"
)

// Recommendation 是服务端给某个座位的行牌建议。
// 该结构只用于展示与托管，不改变引擎的合法性判定。
type Recommendation struct {
	Action       string
	Card         Card
	Cards        []Card
	CompareCards []Card
	Reason       string
	Score        int
}

// recommendationEval 是纯手牌评估结果。
type recommendationEval struct {
	ready bool
	outs  int
	hu    int
	shape int
}

// score 用于比较两个候选动作；下叫永远优于未下叫。
func (v recommendationEval) score() int {
	if v.ready {
		return 100000 + v.outs*100 + v.hu*10
	}
	return v.shape
}

// RecommendationFor 计算指定座位当前应执行的推荐动作。
// 只在轮到自己出牌、或自己有待响应操作时返回，其余情况返回 nil。
func (e *Engine) RecommendationFor(seat int) *Recommendation {
	if seat < 0 || seat >= len(e.players) || e.turn.phase == PhaseFinished {
		return nil
	}
	p := e.players[seat]
	if p.Out {
		return nil
	}
	switch e.turn.phase {
	case PhaseDeclaring:
		switch e.declare.stage {
		case DeclareStageSpecial:
			if !e.declare.specialPending[seat] {
				return nil
			}
			return &Recommendation{
				Action: RecommendSelfDrawWin,
				Reason: "满足摆牌条件，建议摆牌结算",
				Score:  300000,
			}
		case DeclareStageBao:
			if !e.declare.baoPending[seat] || !e.CanDeclareBao(seat) {
				return nil
			}
			return &Recommendation{
				Action: RecommendDeclareBao,
				Reason: "手牌已下叫，建议爆牌（叫牌）",
				Score:  250000,
			}
		default:
			return nil
		}
	case PhaseDealerBao:
		if seat != e.dealer || !e.declare.dealerBaoPending || !e.CanDeclareBao(seat) {
			return nil
		}
		return &Recommendation{
			Action: RecommendDeclareBao,
			Reason: "首舍后已下叫，可以补爆牌",
			Score:  250000,
		}
	case PhaseClaiming:
		opts, ok := e.claim.pending[seat]
		if !ok || e.claim.responded[seat] || len(e.claim.lastDiscard) == 0 {
			return nil
		}
		return e.recommendClaim(p, opts)
	case PhasePlaying:
		if e.turn.current != seat || !e.turn.awaiting {
			return nil
		}
		return e.recommendPlay(p)
	default:
		return nil
	}
}

// NeedsAction 报告座位当前是否仍在等待操作：声明未表态、响应待处理或轮到自己出牌。
// 机器人据此决定是否需要按思考延迟执行托管动作。
func (e *Engine) NeedsAction(seat int) bool {
	if e == nil || seat < 0 || seat >= len(e.players) || e.turn.phase == PhaseFinished {
		return false
	}
	p := e.players[seat]
	if p.Out {
		return false
	}
	switch e.turn.phase {
	case PhaseDeclaring:
		return !e.declareResponded(seat)
	case PhaseDealerBao:
		return seat == e.dealer && e.declare.dealerBaoPending
	case PhaseClaiming:
		if _, ok := e.claim.pending[seat]; !ok {
			return false
		}
		return !e.claim.responded[seat]
	case PhasePlaying:
		return e.turn.awaiting && e.turn.current == seat
	default:
		return false
	}
}

// recommendClaim 按「胡 > 招 > 碰 > 吃 > 过」的顺序给出响应建议。
// 碰/招多数情况下已被服务端自动执行，这里主要处理可胡与可吃的选择。
func (e *Engine) recommendClaim(p *PlayerState, opts ClaimOptions) *Recommendation {
	d := e.claim.lastDiscard[0]
	if opts.CanHu {
		return &Recommendation{
			Action: RecommendClaimHu,
			Card:   d,
			Reason: fmt.Sprintf("可以胡%s，优先胡牌", cardLabel(d)),
			Score:  200000,
		}
	}
	if opts.CanZhao {
		return &Recommendation{
			Action: RecommendClaimZhao,
			Card:   d,
			Reason: fmt.Sprintf("建议招%s，保留进攻机会", cardLabel(d)),
			Score:  150000,
		}
	}
	if opts.CanPeng {
		return &Recommendation{
			Action: RecommendClaimPeng,
			Card:   d,
			Reason: fmt.Sprintf("建议碰%s，改善牌型", cardLabel(d)),
			Score:  120000,
		}
	}
	if opts.CanChi && len(opts.ChiOptions) > 0 {
		if rec := e.recommendChi(p, d, opts); rec != nil {
			return rec
		}
	}
	return &Recommendation{
		Action: RecommendPass,
		Reason: "没有明显收益，建议过牌保留牌型",
		Score:  0,
	}
}

// recommendChi 比较所有吃法（含比牌候选）与直接过牌的牌型收益。
func (e *Engine) recommendChi(p *PlayerState, d Card, opts ClaimOptions) *Recommendation {
	visible := e.visibleCards(p.Seat)
	passEval := e.evalReady(allCards(p), p.Melds, visible)
	var best *Recommendation
	var bestEval recommendationEval
	found := false
	for i, pair := range opts.ChiOptions {
		base := allCards(p)
		before := append([]Card(nil), base...)
		base = removeFace(base, pair[0], 1)
		base = removeFace(base, pair[1], 1)
		if base == nil || len(before)-len(base) != 2 {
			continue
		}
		melds := append([]Meld(nil), p.Melds...)
		melds = append(melds, Meld{
			Kind: MeldChi, Cards: []Card{pair[0], pair[1], d}, FromSeat: e.claim.lastDiscardSeat,
		})
		candidates := opts.ChiCompareOptions[i]
		if len(candidates) == 0 {
			ev := e.evalBestDiscard(base, melds, visible)
			if !found || ev.score() > bestEval.score() {
				found = true
				bestEval = ev
				best = &Recommendation{
					Action: RecommendClaimChi,
					Cards:  []Card{pair[0], pair[1]},
					Reason: fmt.Sprintf("建议吃%s，保持牌型", cardLabel(d)),
					Score:  ev.score(),
				}
			}
			continue
		}
		for _, compare := range candidates {
			concealed := append([]Card(nil), base...)
			ok := true
			for _, c := range compare[:] {
				concealed = removeFace(concealed, c, 1)
				if len(concealed) == len(base) {
					ok = false
					break
				}
			}
			if !ok {
				continue
			}
			cmelds := append([]Meld(nil), melds...)
			cmelds = append(cmelds, Meld{Kind: MeldChi, Cards: append([]Card(nil), compare[:]...), FromSeat: -1})
			ev := e.evalBestDiscard(concealed, cmelds, visible)
			if !found || ev.score() > bestEval.score() {
				found = true
				bestEval = ev
				best = &Recommendation{
					Action:       RecommendClaimChi,
					Cards:        []Card{pair[0], pair[1]},
					CompareCards: append([]Card(nil), compare[:]...),
					Reason:       fmt.Sprintf("建议吃%s并比牌，改善牌型", cardLabel(d)),
					Score:        ev.score(),
				}
			}
		}
	}
	if best == nil || !chiImproves(bestEval, passEval) {
		return nil
	}
	return best
}

// chiImproves 只有吃牌后下叫质量明确提升时才建议吃。
func chiImproves(chi, pass recommendationEval) bool {
	if !chi.ready {
		return false
	}
	if !pass.ready {
		return true
	}
	if chi.outs != pass.outs {
		return chi.outs > pass.outs
	}
	return chi.hu > pass.hu
}

// recommendPlay 给出自己回合的建议：胡 > 招/垅 > 打牌。
func (e *Engine) recommendPlay(p *PlayerState) *Recommendation {
	if e.turn.opening {
		if _, ok := e.openingSpecial(p.Seat); ok {
			return &Recommendation{Action: RecommendSelfDrawWin, Reason: "起手特殊牌型，建议胡牌", Score: 300000}
		}
	}
	all := allCards(p)
	if e.cfg.Enabled(SpecialThreeZhaoWin) && p.ZhaoCount >= 3 {
		return &Recommendation{Action: RecommendSelfDrawWin, Reason: "已三招，建议直接胡牌", Score: 300000}
	}
	if e.turn.justDrew || e.turn.opening {
		if ok, hu := CanWin(all, p.Melds); ok && !e.tanDaBlocks(p.Seat, Card{}, true) {
			return &Recommendation{
				Action: RecommendSelfDrawWin,
				Reason: fmt.Sprintf("已经成牌（%d 胡），建议自摸", hu),
				Score:  300000 + hu,
			}
		}
	}

	visible := e.visibleCards(p.Seat)
	if quads := quadCards(all); len(quads) > 0 {
		return e.recommendQuad(p, all, quads, visible)
	}

	candidates := e.discardCandidates(p, all)
	if len(candidates) == 0 {
		return nil
	}
	var best *Recommendation
	var bestEval recommendationEval
	for _, c := range candidates {
		rest := removeFace(all, c, 1)
		if len(rest) == len(all) {
			continue
		}
		ev := e.evalReady(rest, p.Melds, visible)
		better := best == nil || ev.score() > bestEval.score()
		if best != nil && ev.score() == bestEval.score() {
			// 同分时优先打红牌以外的牌，避免主动丢红。
			better = !c.IsRed() && best.Card.IsRed()
		}
		if better {
			bestEval = ev
			reason := fmt.Sprintf("建议打出%s，保留牌型", cardLabel(c))
			if ev.ready {
				reason = fmt.Sprintf("建议打出%s，下叫听 %d 张", cardLabel(c), ev.outs)
			}
			if len(p.ExposedDraws) > 0 {
				reason = fmt.Sprintf("翻牌必须打出，建议打出%s", cardLabel(c))
			}
			best = &Recommendation{
				Action: RecommendDiscard,
				Card:   c,
				Reason: reason,
				Score:  ev.score(),
			}
		}
	}
	return best
}

// recommendQuad 在多个可声明招/垅中选择对牌型最有利的一个。
func (e *Engine) recommendQuad(p *PlayerState, all []Card, quads []Card, visible map[Card]int) *Recommendation {
	dealt := dealtQuads(p.Hand)
	var best Card
	bestScore := 0
	for i, q := range quads {
		kind := MeldZhao
		if dealt[q] {
			kind = MeldLong
		}
		melds := append([]Meld(nil), p.Melds...)
		melds = append(melds, Meld{Kind: kind, Cards: repeatCards(q, 4), FromSeat: -1})
		ev := e.evalReady(removeFace(all, q, 4), melds, visible)
		if i == 0 || ev.score() > bestScore {
			best = q
			bestScore = ev.score()
		}
	}
	return &Recommendation{
		Action: RecommendDeclareQuad,
		Card:   best,
		Reason: fmt.Sprintf("有坎必须处理，建议对%s声明招/垅", cardLabel(best)),
		Score:  bestScore,
	}
}

// discardCandidates 返回当前合法可打出的牌面（同一牌面只出现一次）。
func (e *Engine) discardCandidates(p *PlayerState, all []Card) []Card {
	var source []Card
	if len(p.ExposedDraws) > 0 {
		source = p.ExposedDraws
	} else {
		source = p.Hand
	}
	counts := CountByFace(all)
	seen := make(map[Card]bool, len(source))
	var out []Card
	for _, c := range source {
		if !c.Valid() || seen[c.Face()] {
			continue
		}
		// 手牌中三张成坎不能拆；翻牌则必须打出，不受此限制。
		if len(p.ExposedDraws) == 0 && counts[c.Face()] >= 3 {
			continue
		}
		seen[c.Face()] = true
		out = append(out, c)
	}
	sortHand(out)
	return out
}

// evalBestDiscard 假定玩家还要再打一张，取所有合法弃牌中的最好结果。
func (e *Engine) evalBestDiscard(concealed []Card, melds []Meld, visible map[Card]int) recommendationEval {
	best := e.evalReady(concealed, melds, visible)
	counts := CountByFace(concealed)
	for _, c := range uniqueFaces(concealed) {
		if counts[c] >= 3 {
			continue
		}
		ev := e.evalReady(removeFace(concealed, c, 1), melds, visible)
		if ev.score() > best.score() {
			best = ev
		}
	}
	return best
}

// evalReady 判断当前手牌是否下叫，并估算听牌张数与最高胡数。
func (e *Engine) evalReady(concealed []Card, melds []Meld, visible map[Card]int) recommendationEval {
	ev := recommendationEval{shape: e.shapeScore(concealed, melds)}
	if ok, hu := CanWin(concealed, melds); ok {
		ev.ready = true
		ev.hu = hu
		ev.outs = 1
		return ev
	}
	counts := CountByFace(concealed)
	for suit := SuitLower; suit <= SuitUpper; suit++ {
		for rank := RankMin; rank <= RankMax; rank++ {
			c := Card{Suit: suit, Rank: rank}
			if counts[c] >= DeckPerCard {
				continue
			}
			left := DeckPerCard - visible[c]
			if left <= 0 {
				continue
			}
			trial := append(append([]Card(nil), concealed...), c)
			if ok, hu := CanWin(trial, melds); ok {
				ev.ready = true
				ev.outs += left
				if hu > ev.hu {
					ev.hu = hu
				}
			}
		}
	}
	return ev
}

// shapeScore 对未下叫的牌型做结构评估，用于选择弃牌。
func (e *Engine) shapeScore(concealed []Card, melds []Meld) int {
	score := len(melds) * 80
	var cnt [2][11]int
	for _, c := range concealed {
		if !c.Valid() {
			continue
		}
		idx := 0
		if c.Suit == SuitUpper {
			idx = 1
		}
		cnt[idx][int(c.Rank)]++
	}
	// 刻子。
	for s := 0; s < 2; s++ {
		for r := 1; r <= 10; r++ {
			if cnt[s][r] >= 3 {
				score += 40
				cnt[s][r] -= 3
			}
		}
	}
	// 顺列。
	for _, pat := range runPatterns {
		for s := 0; s < 2; s++ {
			for cnt[s][int(pat[0])] > 0 && cnt[s][int(pat[1])] > 0 && cnt[s][int(pat[2])] > 0 {
				score += 32
				cnt[s][int(pat[0])]--
				cnt[s][int(pat[1])]--
				cnt[s][int(pat[2])]--
			}
		}
	}
	// 对子。
	for s := 0; s < 2; s++ {
		for r := 1; r <= 10; r++ {
			if cnt[s][r] == 2 {
				score += 14
				cnt[s][r] = 0
			}
		}
	}
	// 相邻搭子。
	for s := 0; s < 2; s++ {
		for r := 1; r < 10; r++ {
			for cnt[s][r] > 0 && cnt[s][r+1] > 0 {
				score += 6
				cnt[s][r]--
				cnt[s][r+1]--
			}
		}
	}
	for _, c := range concealed {
		if c.IsRed() {
			score += 3
		}
	}
	return score
}

// visibleCards 统计该座位可见的牌面（公开牌 + 自己手牌），用于估算剩余可胡张数。
// 不统计其他玩家的暗手，避免推荐理由间接泄露对手手牌信息。
func (e *Engine) visibleCards(seat int) map[Card]int {
	visible := make(map[Card]int)
	add := func(cards []Card) {
		for _, c := range cards {
			visible[c.Face()]++
		}
	}
	for _, p := range e.players {
		add(p.ExposedDraws)
		add(p.Discards)
		for _, m := range p.Melds {
			add(m.Cards)
		}
		if seat >= 0 && p.Seat == seat {
			add(p.Hand)
		}
	}
	add(e.claim.lastDiscard)
	if e.settle.circleCard.Valid() {
		visible[e.settle.circleCard.Face()]++
	}
	return visible
}

// removeFace 从切片中移除 n 张指定牌面；不足时不继续移除。
func removeFace(cards []Card, c Card, n int) []Card {
	out := append([]Card(nil), cards...)
	for i := 0; i < n; i++ {
		pos := lastIndexOf(out, c)
		if pos < 0 {
			break
		}
		out = append(out[:pos], out[pos+1:]...)
	}
	return out
}

// uniqueFaces 返回去重并排序后的牌面。
func uniqueFaces(cards []Card) []Card {
	seen := make(map[Card]bool, len(cards))
	var out []Card
	for _, c := range cards {
		if !c.Valid() || seen[c.Face()] {
			continue
		}
		seen[c.Face()] = true
		out = append(out, c.Face())
	}
	sortHand(out)
	return out
}

// cardLabel 返回「大/小 + 点数」的可读牌面。
func cardLabel(c Card) string {
	prefix := "小"
	if c.Suit == SuitUpper {
		prefix = "大"
	}
	return prefix + c.String()
}
