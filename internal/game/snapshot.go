package game

import (
	"time"
)

// Snapshot 是发给某个玩家客户端的牌局快照。
type Snapshot struct {
	Phase             string
	CurrentSeat       int
	DealerSeat        int
	WallRemain        int
	LastDiscard       []Card
	LastDiscardSeat   int
	LastCardIsDraw    bool
	DrawAckRequired   bool
	SelfSeat          int
	SelfHand          []Card
	SelfQuadCards     []Card
	ObservedHand      *ObservedHandSnapshot
	SelfCanSpecialWin bool
	SelfCanDeclareBao bool
	Players           []PlayerSnapshot
	ClaimOptions      *ClaimOptions
	Recommendation    *Recommendation
	ClaimExpiry       time.Time
	ActionExpiry      time.Time
	DeclareExpiry     time.Time
	CircleCard        Card
	// BottomCard 为牌桌中央底牌位展示的牌：堂底归开局/结束翻出的底牌，或胡牌后的红底判定牌。
	BottomCard Card
	ResultSeq  int
	Result     *RoundResult
}

// ObservedHandSnapshot 是当前接收者额外获准查看的一家暗手。
// 目前仅用于四人房醒家在行牌中观察本局庄家。
type ObservedHandSnapshot struct {
	Seat  int
	Cards []Card
}

type PlayerSnapshot struct {
	Seat             int
	UserID           string
	HandCount        int
	Hand             []Card // 手牌；仅在本局结束公示时对外下发
	ExposedDraws     []Card // 翻牌：普通摸出的明示牌，所有玩家可见，不可加入手牌
	Melds            []Meld
	Discards         []Card   // 本局已打出且未被取走的牌
	DiscardTags      []string // 与 Discards 一一对应：discard=主动打出，flip=翻牌自动过
	IsDealer         bool
	HasEntered       bool
	NoChi            bool
	NoPeng           bool
	ZhaoCount        int
	QuadActionCount  int
	Out              bool
	Bao              bool
	DeclareResponded bool
}

// SnapshotCommon 构建与具体座位无关的公共牌局快照。
// 广播时按玩家分别下发私有字段，公共部分只构建一次即可复用。
func (e *Engine) SnapshotCommon() Snapshot {
	snap := Snapshot{
		Phase: e.turn.phase.String(), CurrentSeat: e.turn.current, DealerSeat: e.dealer,
		WallRemain: len(e.turn.wall), LastDiscard: append([]Card(nil), e.claim.lastDiscard...),
		LastDiscardSeat: e.claim.lastDiscardSeat, LastCardIsDraw: e.turn.lastCardIsDraw,
		ClaimExpiry: e.ClaimExpiry(), ActionExpiry: e.turn.deadline, DeclareExpiry: e.DeclareExpiry(),
		CircleCard: e.settle.circleCard, ResultSeq: e.settle.resultSeq,
		Result: cloneRoundResult(e.settle.result),
	}
	// 仅在本局结束时对外公示所有玩家手牌，避免行牌中经快照泄牌。
	showHands := e.turn.phase == PhaseFinished
	// 红底与堂底归共用底牌：开局翻整局展示，结束翻仅本局结束后展示。
	if (e.cfg.Enabled(SpecialRedBottom) || e.cfg.Enabled(SpecialHallBottomGui)) &&
		(e.cfg.BottomReveal == BottomRevealStart || showHands) {
		snap.BottomCard = e.settle.bottomCard
	}
	for _, p := range e.players {
		var hand []Card
		if showHands {
			hand = append([]Card(nil), p.Hand...)
		}
		snap.Players = append(snap.Players, PlayerSnapshot{
			Seat: p.Seat, UserID: p.UserID, HandCount: len(p.Hand),
			Hand:         hand,
			ExposedDraws: append([]Card(nil), p.ExposedDraws...),
			Melds:        cloneMelds(p.Melds), IsDealer: p.Seat == e.dealer,
			Discards:    append([]Card(nil), p.Discards...),
			DiscardTags: append([]string(nil), p.DiscardTags...),
			HasEntered:  p.HasEntered, NoChi: len(p.PassedChi) > 0, NoPeng: false,
			ZhaoCount: p.ZhaoCount, QuadActionCount: p.QuadActionCount, Out: p.Out,
			Bao: p.Bao, DeclareResponded: e.declareResponded(p.Seat),
		})
	}
	return snap
}

// declareResponded 按当前阶段折算座位是否已表态，供前端展示等待对象与按钮控制。
// 响应窗口内，仍有待响应选项且未表态的座位视为等待方。
func (e *Engine) declareResponded(seat int) bool {
	if e.turn.phase == PhaseDealerBao {
		return !e.declare.dealerBaoPending || seat != e.dealer
	}
	if e.turn.phase == PhaseClaiming {
		if _, ok := e.claim.pending[seat]; ok && !e.claim.responded[seat] {
			return false
		}
		return true
	}
	if e.turn.phase != PhaseDeclaring {
		return true
	}
	switch e.declare.stage {
	case DeclareStageSpecial:
		return !e.declare.specialPending[seat]
	case DeclareStageBao:
		return !e.declare.baoPending[seat]
	default:
		return true
	}
}

// WithSeat 在公共快照基础上补全指定座位的私有字段。
// 非当前行动者的推荐位在 RecommendationFor 内部即快速返回 nil，避免额外搜索。
func (e *Engine) WithSeat(base Snapshot, seat int) Snapshot {
	snap := base
	snap.SelfSeat = seat
	// 观察手牌属于醒家私有权限，普通座位快照一律不携带。
	snap.ObservedHand = nil
	snap.DrawAckRequired = e.turn.lastCardIsDraw && e.claim.lastDiscardSeat == seat && e.turn.drawAckRequired
	if seat >= 0 && seat < len(e.players) {
		p := e.players[seat]
		snap.SelfHand = append([]Card(nil), p.Hand...)
		if e.turn.current == seat && e.turn.phase == PhasePlaying && e.turn.awaiting {
			snap.SelfQuadCards = quadCards(allCards(p))
		}
		// 开局声明阶段：起手垅已自动示众；此处保留兜底，避免恢复存档时漏亮。
		if e.turn.phase == PhaseDeclaring && len(p.dealtQuads) > 0 {
			cards := make([]Card, 0, len(p.dealtQuads))
			for card := range p.dealtQuads {
				cards = append(cards, card)
			}
			sortHand(cards)
			snap.SelfQuadCards = cards
		}
		// 摆牌只在庄家首摸之前、且当前正等待该座位表态时开放。
		if e.turn.phase == PhaseDeclaring && e.declare.stage == DeclareStageSpecial {
			snap.SelfCanSpecialWin = e.declare.specialPending[seat]
		}
		switch {
		case e.turn.phase == PhaseDeclaring && e.declare.stage == DeclareStageBao:
			snap.SelfCanDeclareBao = e.declare.baoPending[seat]
		case e.turn.phase == PhaseDealerBao:
			snap.SelfCanDeclareBao = e.declare.dealerBaoPending && seat == e.dealer
		}
		if opts, ok := e.claim.pending[seat]; ok && e.turn.phase == PhaseClaiming {
			snap.ClaimOptions = cloneClaimOptions(&opts)
		}
		snap.Recommendation = e.RecommendationFor(seat)
	}
	return snap
}

// WithAwake 在公共快照基础上补全四人房醒家的观察视角。
// 醒家本局没有自己的手牌和响应选项，只能在结束前查看庄家当前暗手；
// players[].hand 仍保持结束态才公示，不承载该私有权限。
func (e *Engine) WithAwake(base Snapshot) Snapshot {
	snap := e.WithSeat(base, -1)
	if e.turn.phase == PhaseFinished || e.dealer < 0 || e.dealer >= len(e.players) {
		return snap
	}
	cards := append([]Card(nil), e.players[e.dealer].Hand...)
	sortHand(cards)
	snap.ObservedHand = &ObservedHandSnapshot{Seat: e.dealer, Cards: cards}
	return snap
}

// cloneRoundResult 返回结算结果的深拷贝。
// 引擎内部会原地修改 Score.Deltas / TotalDeltas（如血战查叫合并），
// 快照必须脱离这些可变字段，保证下发过程中内容稳定。
func cloneRoundResult(res *RoundResult) *RoundResult {
	if res == nil {
		return nil
	}
	clone := *res
	clone.Score.Deltas = append([]int(nil), res.Score.Deltas...)
	clone.Score.Patterns = append([]string(nil), res.Score.Patterns...)
	clone.TotalDeltas = append([]int(nil), res.TotalDeltas...)
	clone.TingSeats = append([]int(nil), res.TingSeats...)
	clone.BaoSeats = append([]int(nil), res.BaoSeats...)
	clone.ReadyDetails = cloneReadyDetails(res.ReadyDetails)
	return &clone
}

// cloneReadyDetails 深拷贝查叫明细，避免快照与引擎内部切片共享底层数组。
func cloneReadyDetails(items []ReadyDetail) []ReadyDetail {
	if len(items) == 0 {
		return nil
	}
	clone := make([]ReadyDetail, len(items))
	for i, item := range items {
		clone[i] = item
		clone[i].Patterns = append([]string(nil), item.Patterns...)
		clone[i].FanDetails = append([]FanItem(nil), item.FanDetails...)
		clone[i].HuDetails = append([]HuItem(nil), item.HuDetails...)
	}
	return clone
}

// cloneMelds 深拷贝副露，避免 Meld.Cards 与引擎内部数组共享底层存储。
func cloneMelds(melds []Meld) []Meld {
	if len(melds) == 0 {
		return nil
	}
	clone := make([]Meld, len(melds))
	for i, meld := range melds {
		clone[i] = meld
		clone[i].Cards = append([]Card(nil), meld.Cards...)
	}
	return clone
}

// cloneClaimOptions 深拷贝响应选项，避免比牌候选切片与引擎内部状态共享底层数组。
func cloneClaimOptions(opts *ClaimOptions) *ClaimOptions {
	if opts == nil {
		return nil
	}
	clone := *opts
	clone.ChiOptions = append([][2]Card(nil), opts.ChiOptions...)
	if len(opts.ChiCompareOptions) > 0 {
		clone.ChiCompareOptions = make([][][3]Card, len(opts.ChiCompareOptions))
		for i, candidates := range opts.ChiCompareOptions {
			clone.ChiCompareOptions[i] = append([][3]Card(nil), candidates...)
		}
	}
	return &clone
}

func (e *Engine) SnapshotFor(seat int) Snapshot {
	return e.WithSeat(e.SnapshotCommon(), seat)
}
