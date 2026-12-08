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

	LastDraw    Card
	DealtQuads  []CardFlag
	SkipDiscard bool
	BaoNext     bool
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
	ExpiryNano      int64
	TimeoutNano     int64
}

type DeclarePersist struct {
	ExpiryNano  int64
	TimeoutNano int64
}

type SettlePersist struct {
	ExposedWall Card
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
			JustDrew:            e.turn.justDrew,
			DeadlineNano:        timeToNano(e.turn.deadline),
			TimeoutNano:         int64(e.turn.timeout),
		},
		Claim: ClaimPersist{
			LastDiscard:     cloneCards(e.claim.lastDiscard),
			LastDiscardSeat: e.claim.lastDiscardSeat,
			ExpiryNano:      timeToNano(e.claim.expiry),
			TimeoutNano:     int64(e.claim.timeout),
		},
		Declare: DeclarePersist{
			ExpiryNano:  timeToNano(e.declare.expiry),
			TimeoutNano: int64(e.declare.timeout),
		},
		Settle: SettlePersist{
			ExposedWall: e.settle.exposedWall,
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
			LastDraw:         p.lastDraw,
			DealtQuads:       cardFlags(p.dealtQuads),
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
			lastDraw:         persisted.LastDraw,
			dealtQuads:       flagMap(persisted.DealtQuads),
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
		expiry:          nanoToTime(state.Claim.ExpiryNano),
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
		expiry:  nanoToTime(state.Declare.ExpiryNano),
		timeout: time.Duration(state.Declare.TimeoutNano),
	}
	engine.settle = settleState{
		exposedWall: state.Settle.ExposedWall,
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
			e.claim.expiry = now.Add(e.claim.timeout)
		}
	case PhaseDeclaring:
		if e.declare.timeout > 0 {
			e.declare.expiry = now.Add(e.declare.timeout)
		}
	}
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
		flags = append(flags, CardFlag{Card: card, Value: value})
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
		values[flag.Card] = flag.Value
	}
	return values
}
