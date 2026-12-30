package game

import (
	"fmt"
	"math/rand"
	"sort"
	"time"
)

// PersistState 是 Engine 的可序列化快照，用于 Redis 房间定期快照与崩溃恢复。
// 字段均为导出类型，可直接 json.Marshal。
type PersistState struct {
	Config  RuleConfig
	Players []PlayerPersist
	Dealer  int
	Turn    TurnPersist
	Claim   ClaimPersist
	Declare DeclarePersist
	Settle  SettlePersist
}

type PlayerPersist struct {
	Seat             int
	UserID           string
	Hand             []Card
	Melds            []Meld
	ExposedDraws     []Card
	Discards         []Card
	DiscardTags      []string
	HasEntered       bool
	PassedChi        []CardFlag
	ZhaoCount        int
	QuadActionCount  int
	Out              bool
	Bao              bool
	DeclareResponded bool
	TanDaActive      bool
	TanDaMinFan      int

	LastDraw       Card
	DealtQuads     []CardFlag
	LongCandidates []CardFlag
	SkipDiscard    bool
	BaoNext        bool
}

type TurnPersist struct {
	Current             int
	Phase               Phase
	Awaiting            bool
	Opening             bool
	Wall                []Card
	LastCardIsDraw      bool
	DrawAckRequired     bool
	DrawerAck           bool
	LastDrawInHand      bool
	DealerFirstDrawDone bool
	DealerOpeningDraw   bool
	Opening21Discarded  bool
	DiscardCount        int
	PlayDrawSeq         int
	InPlayFirstWall     bool
	InPlayLastWall      bool
	JustDrew            bool
	DeadlineNano        int64
	TimeoutNano         int64
}

type ClaimPersist struct {
	LastDiscard     []Card
	LastDiscardSeat int
	Pending         []SeatClaimOptions
	Claims          []SeatClaim
	Responded       []SeatBool
	Deadlines       []SeatDeadline
	Renewals        int
	TimeoutNano     int64
}

type DeclarePersist struct {
	Stage            DeclareStage
	ExpiryNano       int64
	TimeoutNano      int64
	SpecialQueue     []int
	SpecialPending   []int
	BaoPending       []int
	BaoDeadlines     []SeatDeadline
	BaoRenewals      int
	BonusDue         []int
	DealerBaoPending bool
}

type SettlePersist struct {
	BottomCard  Card
	CircleCard  Card
	FirstWinner int
	Result      *RoundResult
	ResultSeq   int
	TotalDeltas []int
	ActionLogs  []ActionLog
	ActionSeq   int
}

type CardFlag struct {
	Card  Card
	Value bool
}

type SeatBool struct {
	Seat  int
	Value bool
}

type SeatClaimOptions struct {
	Seat    int
	Options ClaimOptions
}

type SeatClaim struct {
	Seat  int
	Claim Claim
}

// SeatDeadline 记录一个座位的独立截止时间，用于持久化每人的倒计时。
type SeatDeadline struct {
	Seat         int
	DeadlineNano int64
}

// ExportState 导出当前引擎状态；导出过程不修改引擎。
func (e *Engine) ExportState() PersistState {
	state := PersistState{
		Config: e.cfg,
		Dealer: e.dealer,
		Turn: TurnPersist{
			Current:             e.turn.current,
			Phase:               e.turn.phase,
			Awaiting:            e.turn.awaiting,
			Opening:             e.turn.opening,
			Wall:                cloneCards(e.turn.wall),
			LastCardIsDraw:      e.turn.lastCardIsDraw,
			DrawAckRequired:     e.turn.drawAckRequired,
			DrawerAck:           e.turn.drawerAck,
			LastDrawInHand:      e.turn.lastDrawInHand,
			DealerFirstDrawDone: e.turn.dealerFirstDrawDone,
			DealerOpeningDraw:   e.turn.dealerOpeningDraw,
			Opening21Discarded:  e.turn.opening21Discarded,
			DiscardCount:        e.turn.discardCount,
			PlayDrawSeq:         e.turn.playDrawSeq,
			InPlayFirstWall:     e.turn.inPlayFirstWall,
			InPlayLastWall:      e.turn.inPlayLastWall,
			JustDrew:            e.turn.justDrew,
			DeadlineNano:        timeToNano(e.turn.deadline),
			TimeoutNano:         int64(e.turn.timeout),
		},
		Claim: ClaimPersist{
			LastDiscard:     cloneCards(e.claim.lastDiscard),
			LastDiscardSeat: e.claim.lastDiscardSeat,
			Deadlines:       seatDeadlines(e.claim.deadlines),
			Renewals:        e.claim.renewals,
			TimeoutNano:     int64(e.claim.timeout),
		},
		Declare: DeclarePersist{
			Stage:            e.declare.stage,
			ExpiryNano:       timeToNano(e.declare.expiry),
			TimeoutNano:      int64(e.declare.timeout),
			SpecialQueue:     append([]int(nil), e.declare.specialQueue...),
			SpecialPending:   seatList(e.declare.specialPending),
			BaoPending:       seatList(e.declare.baoPending),
			BaoDeadlines:     seatDeadlines(e.declare.baoDeadlines),
			BaoRenewals:      e.declare.baoRenewals,
			BonusDue:         seatList(e.declare.bonusDue),
			DealerBaoPending: e.declare.dealerBaoPending,
		},
		Settle: SettlePersist{
			BottomCard:  e.settle.bottomCard,
			CircleCard:  e.settle.circleCard,
			FirstWinner: e.settle.firstWinner,
			Result:      e.settle.result,
			ResultSeq:   e.settle.resultSeq,
			TotalDeltas: append([]int(nil), e.settle.totalDeltas...),
			ActionLogs:  append([]ActionLog(nil), e.settle.actionLogs...),
			ActionSeq:   e.settle.actionSeq,
		},
	}

	state.Players = make([]PlayerPersist, len(e.players))
	for i, p := range e.players {
		state.Players[i] = PlayerPersist{
			Seat:             p.Seat,
			UserID:           p.UserID,
			Hand:             cloneCards(p.Hand),
			Melds:            cloneMeldList(p.Melds),
			ExposedDraws:     cloneCards(p.ExposedDraws),
			Discards:         cloneCards(p.Discards),
			DiscardTags:      append([]string(nil), p.DiscardTags...),
			HasEntered:       p.HasEntered,
			PassedChi:        cardFlags(p.PassedChi),
			ZhaoCount:        p.ZhaoCount,
			QuadActionCount:  p.QuadActionCount,
			Out:              p.Out,
			Bao:              p.Bao,
			DeclareResponded: p.DeclareResponded,
			TanDaActive:      p.TanDaActive,
			TanDaMinFan:      p.TanDaMinFan,
			LastDraw:         p.lastDraw,
			DealtQuads:       cardFlags(p.dealtQuads),
			LongCandidates:   cardFlags(p.longCandidates),
			SkipDiscard:      p.skipDiscard,
			BaoNext:          p.baoNext,
		}
	}

	for seat, options := range e.claim.pending {
		state.Claim.Pending = append(state.Claim.Pending, SeatClaimOptions{Seat: seat, Options: options})
	}
	sort.Slice(state.Claim.Pending, func(i, j int) bool { return state.Claim.Pending[i].Seat < state.Claim.Pending[j].Seat })
	for seat, claim := range e.claim.claims {
		state.Claim.Claims = append(state.Claim.Claims, SeatClaim{Seat: seat, Claim: claim})
	}
	sort.Slice(state.Claim.Claims, func(i, j int) bool { return state.Claim.Claims[i].Seat < state.Claim.Claims[j].Seat })
	for seat, responded := range e.claim.responded {
		state.Claim.Responded = append(state.Claim.Responded, SeatBool{Seat: seat, Value: responded})
	}
	sort.Slice(state.Claim.Responded, func(i, j int) bool { return state.Claim.Responded[i].Seat < state.Claim.Responded[j].Seat })

	return state
}

// RestoreEngine 从快照重建引擎。
func RestoreEngine(state PersistState) (*Engine, error) {
	if len(state.Players) != 3 {
		return nil, fmt.Errorf("invalid engine snapshot: %d players", len(state.Players))
	}
	// 引擎以切片下标作为座位号，恢复前必须校验座位、庄家与当前行动人，
	// 否则损坏或旧格式快照会在后续结算/出牌时越界 panic。
	for i, p := range state.Players {
		if p.Seat != i {
			return nil, fmt.Errorf("invalid engine snapshot: player %d has seat %d", i, p.Seat)
		}
	}
	if state.Dealer < 0 || state.Dealer >= len(state.Players) {
		return nil, fmt.Errorf("invalid engine snapshot: dealer %d", state.Dealer)
	}
	if state.Turn.Current < 0 || state.Turn.Current >= len(state.Players) {
		return nil, fmt.Errorf("invalid engine snapshot: current seat %d", state.Turn.Current)
	}
	if len(state.Settle.TotalDeltas) == 0 {
		// 旧快照缺少累计分时补齐为 0，避免结算时按座位索引越界。
		state.Settle.TotalDeltas = make([]int, len(state.Players))
	} else if len(state.Settle.TotalDeltas) != len(state.Players) {
		return nil, fmt.Errorf("invalid engine snapshot: %d total deltas", len(state.Settle.TotalDeltas))
	}
	engine := &Engine{
		cfg:     state.Config,
		rng:     rand.New(rand.NewSource(time.Now().UnixNano())),
		dealer:  state.Dealer,
		players: make([]*PlayerState, len(state.Players)),
	}
	for i, persisted := range state.Players {
		player := &PlayerState{
			Seat:             persisted.Seat,
			UserID:           persisted.UserID,
			Hand:             cloneCards(persisted.Hand),
			Melds:            cloneMeldList(persisted.Melds),
			ExposedDraws:     cloneCards(persisted.ExposedDraws),
			Discards:         cloneCards(persisted.Discards),
			DiscardTags:      append([]string(nil), persisted.DiscardTags...),
			HasEntered:       persisted.HasEntered,
			PassedChi:        flagMap(persisted.PassedChi),
			ZhaoCount:        persisted.ZhaoCount,
			QuadActionCount:  persisted.QuadActionCount,
			Out:              persisted.Out,
			Bao:              persisted.Bao,
			DeclareResponded: persisted.DeclareResponded,
			TanDaActive:      persisted.TanDaActive,
			TanDaMinFan:      persisted.TanDaMinFan,
			lastDraw:         persisted.LastDraw,
			dealtQuads:       flagMap(persisted.DealtQuads),
			longCandidates:   flagMap(persisted.LongCandidates),
			skipDiscard:      persisted.SkipDiscard,
			baoNext:          persisted.BaoNext,
		}
		engine.players[i] = player
	}

	engine.turn = turnState{
		current:             state.Turn.Current,
		phase:               state.Turn.Phase,
		awaiting:            state.Turn.Awaiting,
		opening:             state.Turn.Opening,
		wall:                cloneCards(state.Turn.Wall),
		lastCardIsDraw:      state.Turn.LastCardIsDraw,
		drawAckRequired:     state.Turn.DrawAckRequired,
		drawerAck:           state.Turn.DrawerAck,
		lastDrawInHand:      state.Turn.LastDrawInHand,
		dealerFirstDrawDone: state.Turn.DealerFirstDrawDone,
		dealerOpeningDraw:   state.Turn.DealerOpeningDraw,
		opening21Discarded:  state.Turn.Opening21Discarded,
		discardCount:        state.Turn.DiscardCount,
		playDrawSeq:         state.Turn.PlayDrawSeq,
		inPlayFirstWall:     state.Turn.InPlayFirstWall,
		inPlayLastWall:      state.Turn.InPlayLastWall,
		justDrew:            state.Turn.JustDrew,
		deadline:            nanoToTime(state.Turn.DeadlineNano),
		timeout:             time.Duration(state.Turn.TimeoutNano),
	}
	engine.claim = claimState{
		lastDiscard:     cloneCards(state.Claim.LastDiscard),
		lastDiscardSeat: state.Claim.LastDiscardSeat,
		pending:         make(map[int]ClaimOptions, len(state.Claim.Pending)),
		claims:          make(map[int]Claim, len(state.Claim.Claims)),
		responded:       make(map[int]bool, len(state.Claim.Responded)),
		deadlines:       deadlineMap(state.Claim.Deadlines),
		renewals:        state.Claim.Renewals,
		timeout:         time.Duration(state.Claim.TimeoutNano),
	}
	for _, item := range state.Claim.Pending {
		engine.claim.pending[item.Seat] = item.Options
	}
	for _, item := range state.Claim.Claims {
		engine.claim.claims[item.Seat] = item.Claim
	}
	for _, item := range state.Claim.Responded {
		engine.claim.responded[item.Seat] = item.Value
	}
	engine.declare = declareState{
		stage:            state.Declare.Stage,
		expiry:           nanoToTime(state.Declare.ExpiryNano),
		timeout:          time.Duration(state.Declare.TimeoutNano),
		specialQueue:     append([]int(nil), state.Declare.SpecialQueue...),
		specialPending:   seatSet(state.Declare.SpecialPending),
		baoPending:       seatSet(state.Declare.BaoPending),
		baoDeadlines:     deadlineMap(state.Declare.BaoDeadlines),
		baoRenewals:      state.Declare.BaoRenewals,
		bonusDue:         seatSet(state.Declare.BonusDue),
		dealerBaoPending: state.Declare.DealerBaoPending,
	}
	// 兼容旧快照：摆牌改为串行后，缺少队列时按庄家顺序补齐并只保留队头待表态。
	if engine.declare.stage == DeclareStageSpecial && len(engine.declare.specialQueue) == 0 && len(engine.declare.specialPending) > 0 {
		queue := make([]int, 0, len(engine.declare.specialPending))
		seat := engine.dealer
		for range engine.players {
			if engine.declare.specialPending[seat] {
				queue = append(queue, seat)
			}
			seat = engine.nextActive(seat)
			if seat < 0 {
				break
			}
		}
		engine.declare.specialQueue = queue
		if len(queue) > 0 {
			engine.declare.specialPending = map[int]bool{queue[0]: true}
		}
	}
	// 兼容旧快照：缺少每人独立倒计时时按当前时限重新武装。
	if engine.turn.phase == PhaseClaiming && engine.claim.timeout > 0 && len(engine.claim.deadlines) == 0 {
		deadline := time.Now().Add(engine.claim.timeout)
		engine.claim.deadlines = make(map[int]time.Time, len(engine.claim.pending))
		for seat := range engine.claim.pending {
			if !engine.claim.responded[seat] {
				engine.claim.deadlines[seat] = deadline
			}
		}
	}
	if engine.turn.phase == PhaseDeclaring && engine.declare.stage == DeclareStageBao &&
		engine.declare.timeout > 0 && len(engine.declare.baoDeadlines) == 0 {
		deadline := time.Now().Add(engine.declare.timeout)
		engine.declare.baoDeadlines = make(map[int]time.Time, len(engine.declare.baoPending))
		for seat := range engine.declare.baoPending {
			engine.declare.baoDeadlines[seat] = deadline
		}
	}
	engine.settle = settleState{
		bottomCard:  state.Settle.BottomCard,
		circleCard:  state.Settle.CircleCard,
		firstWinner: state.Settle.FirstWinner,
		result:      state.Settle.Result,
		resultSeq:   state.Settle.ResultSeq,
		totalDeltas: append([]int(nil), state.Settle.TotalDeltas...),
		actionLogs:  append([]ActionLog(nil), state.Settle.ActionLogs...),
		actionSeq:   state.Settle.ActionSeq,
	}
	return engine, nil
}

// ResumeAfterRecovery 在崩溃恢复后重置当前阶段截止时间，
// 给重连玩家留出恢复窗口，避免恢复瞬间被超时自动代打。
func (e *Engine) ResumeAfterRecovery(now time.Time) {
	switch e.turn.phase {
	case PhasePlaying:
		if e.turn.awaiting && e.turn.timeout > 0 {
			e.turn.deadline = now.Add(e.turn.timeout)
		}
	case PhaseClaiming:
		if e.claim.timeout > 0 {
			deadline := now.Add(e.claim.timeout)
			e.claim.deadlines = make(map[int]time.Time, len(e.claim.pending))
			for seat := range e.claim.pending {
				if e.claim.responded[seat] {
					continue
				}
				e.claim.deadlines[seat] = deadline
			}
			e.claim.renewals = 0
		}
	case PhaseDeclaring:
		if e.declare.timeout > 0 {
			switch e.declare.stage {
			case DeclareStageSpecial:
				e.declare.expiry = now.Add(e.declare.timeout)
			case DeclareStageBao:
				deadline := now.Add(e.declare.timeout)
				e.declare.baoDeadlines = make(map[int]time.Time, len(e.declare.baoPending))
				for seat := range e.declare.baoPending {
					e.declare.baoDeadlines[seat] = deadline
				}
				e.declare.baoRenewals = 0
			}
		}
	case PhaseDealerBao:
		if e.declare.timeout > 0 {
			e.declare.expiry = now.Add(e.declare.timeout)
		}
	}
}

func seatList(values map[int]bool) []int {
	if len(values) == 0 {
		return nil
	}
	seats := make([]int, 0, len(values))
	for seat, value := range values {
		if value {
			seats = append(seats, seat)
		}
	}
	sort.Ints(seats)
	return seats
}

func seatSet(seats []int) map[int]bool {
	values := make(map[int]bool, len(seats))
	for _, seat := range seats {
		values[seat] = true
	}
	return values
}

func seatDeadlines(values map[int]time.Time) []SeatDeadline {
	if len(values) == 0 {
		return nil
	}
	list := make([]SeatDeadline, 0, len(values))
	for seat, deadline := range values {
		list = append(list, SeatDeadline{Seat: seat, DeadlineNano: timeToNano(deadline)})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Seat < list[j].Seat })
	return list
}

func deadlineMap(values []SeatDeadline) map[int]time.Time {
	if len(values) == 0 {
		return nil
	}
	deadlines := make(map[int]time.Time, len(values))
	for _, item := range values {
		deadlines[item.Seat] = nanoToTime(item.DeadlineNano)
	}
	return deadlines
}

func timeToNano(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixNano()
}

func nanoToTime(nano int64) time.Time {
	if nano == 0 {
		return time.Time{}
	}
	return time.Unix(0, nano)
}

func cloneCards(cards []Card) []Card {
	return append([]Card(nil), cards...)
}

func cloneMeldList(melds []Meld) []Meld {
	if melds == nil {
		return nil
	}
	result := make([]Meld, len(melds))
	for i, meld := range melds {
		result[i] = Meld{Kind: meld.Kind, Cards: cloneCards(meld.Cards), FromSeat: meld.FromSeat}
	}
	return result
}

func cardFlags(values map[Card]bool) []CardFlag {
	if len(values) == 0 {
		return nil
	}
	flags := make([]CardFlag, 0, len(values))
	for card, value := range values {
		flags = append(flags, CardFlag{Card: card.Face(), Value: value})
	}
	sort.Slice(flags, func(i, j int) bool {
		if flags[i].Card.Suit != flags[j].Card.Suit {
			return flags[i].Card.Suit < flags[j].Card.Suit
		}
		return flags[i].Card.Rank < flags[j].Card.Rank
	})
	return flags
}

func flagMap(flags []CardFlag) map[Card]bool {
	if len(flags) == 0 {
		// 返回空 map 而非 nil，保证恢复后的牌局状态可以直接写入而不会 panic。
		return make(map[Card]bool)
	}
	values := make(map[Card]bool, len(flags))
	for _, flag := range flags {
		values[flag.Card.Face()] = flag.Value
	}
	return values
}
