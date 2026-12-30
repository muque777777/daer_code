package game

import (
	"errors"
	"fmt"
	"math/rand"
	"time"
)

// Phase 是牌局阶段。
type Phase int

const (
	PhasePlaying Phase = iota + 1
	PhaseClaiming
	PhaseFinished
	// PhaseDeclaring 是发牌后的开局声明阶段：先自动示众起手垅，再依次处理摆牌、
	// 双垅补牌与爆牌，全部结束后由庄家补摸第 21 张。
	PhaseDeclaring
	// PhaseDealerBao 是庄家打出本局第一张牌后的爆牌窗口：
	// 庄家此时若已下叫，可以补爆牌；超时或放弃则按过处理。
	PhaseDealerBao
)

// DeclareStage 是开局声明阶段内部的子阶段，按顺序推进：
// 示众垅（自动）→ 摆牌 → 双垅补牌 → 再摆牌循环 → 爆牌 → 庄家首摸。
type DeclareStage int

const (
	DeclareStageShowLongs DeclareStage = iota + 1
	DeclareStageSpecial
	DeclareStageLongBonus
	DeclareStageBao
	DeclareStageDone
)

func (s DeclareStage) String() string {
	switch s {
	case DeclareStageShowLongs:
		return "show_longs"
	case DeclareStageSpecial:
		return "special"
	case DeclareStageLongBonus:
		return "long_bonus"
	case DeclareStageBao:
		return "bao"
	case DeclareStageDone:
		return "done"
	default:
		return "unknown"
	}
}

func (p Phase) String() string {
	switch p {
	case PhasePlaying:
		return "playing"
	case PhaseClaiming:
		return "claiming"
	case PhaseFinished:
		return "finished"
	case PhaseDeclaring:
		return "declaring"
	case PhaseDealerBao:
		return "dealer_bao"
	default:
		return "unknown"
	}
}

var (
	ErrNotYourTurn     = errors.New("不是当前行动玩家")
	ErrWrongPhase      = errors.New("当前阶段不允许该操作")
	ErrCardNotFound    = errors.New("手牌中没有该牌")
	ErrInvalidCard     = errors.New("非法牌面")
	ErrCannotWin       = errors.New("不满足胡牌条件")
	ErrTanDaTooSmall   = errors.New("已贪大，只能胡番数更高的牌")
	ErrCannotClaim     = errors.New("当前无法进行该操作")
	ErrGameFinished    = errors.New("本局已结束")
	ErrMustClaim       = errors.New("对子必碰、有坎必招，不能放弃")
	ErrMustCompare     = errors.New("存在多种比牌列，请选择比牌")
	ErrMustDeclareQuad = errors.New("垅须示众，请先声明招或垅")
	ErrCannotBreakKan  = errors.New("坎不可破，不能打出坎牌")
	ErrMustDiscardDraw = errors.New("本轮只能打出翻牌，不能打手牌")
	ErrCannotBao       = errors.New("当前手牌不满足爆牌条件")
)

// 牌河标记，与 PlayerState.Discards 一一对应，用于前端区分翻牌和手动打牌。
const (
	// DiscardTagNormal 玩家主动打出的牌。
	DiscardTagNormal = "discard"
	// DiscardTagFlip 翻牌无人使用，由系统自动打入牌河。
	DiscardTagFlip = "flip"
)

// PlayerState 是单个玩家的牌局状态。
type PlayerState struct {
	Seat   int
	UserID string
	Hand   []Card
	Melds  []Meld
	// ExposedDraws 是翻牌：普通摸牌后明示、不可加入手牌的牌，按翻出顺序排列。
	// 招/垅补牌与庄家第一张摸牌会直接进入 Hand（手牌），不进入此列表。
	ExposedDraws []Card
	// Discards 是该玩家本局已打出且未被吃碰招胡取走的牌，按打牌顺序排列。
	Discards []Card
	// DiscardTags 与 Discards 一一对应：discard=主动打出，flip=翻牌自动过。
	DiscardTags []string

	HasEntered bool
	// PassedChi 记录本局主动过张（放弃可吃）的牌面。
	// 过张只禁止后续再吃这些牌面，不影响胡与碰。
	PassedChi       map[Card]bool
	ZhaoCount       int
	QuadActionCount int
	Out             bool
	// Bao 表示本局已爆牌（叫牌）：不能吃碰，有招必须招，招牌后免出牌。
	Bao bool
	// DeclareResponded 表示该座位已在发牌声明阶段表态（爆牌或放弃）。
	DeclareResponded bool
	// TanDaActive 表示本局已触发贪大：主动放弃过可胡牌，之后只能胡总倍数严格更高的牌。
	TanDaActive bool
	// TanDaMinFan 是贪大触发后必须超过的总倍数，取历次放弃时可胡牌的最高总倍数。
	TanDaMinFan int

	lastDraw       Card
	dealtQuads     map[Card]bool // 发牌时即已凑齐四张的牌面，仅这些可声明为垅
	longCandidates map[Card]bool // 补牌凑成第 4 张的牌面，声明时按垅处理
	skipDiscard    bool
	baoNext        bool
}

// ClaimType 是翻牌/舍牌的响应类型。
type ClaimType int

const (
	ClaimHu ClaimType = iota + 1
	ClaimZhao
	ClaimPeng
	ClaimChi
)

type Claim struct {
	Type    ClaimType
	Cards   []Card
	Compare []Card // 比牌整列，仅 ClaimChi 使用，3 张
}

type ClaimOptions struct {
	CanHu             bool
	CanZhao           bool
	CanPeng           bool
	CanChi            bool
	ChiOptions        [][2]Card
	ChiCompareOptions [][][3]Card // 与 ChiOptions 一一对应，为可整列移入明牌的比牌候选
	MustClaim         bool
}

// ActionLog 是一条公开行牌记录，用于牌局历史落库与回放。
type ActionLog struct {
	Seq        int
	Type       string // start/draw/discard/keep/quad/peng/zhao/chi/pass/hu/draw_result
	Seat       int
	Cards      []Card
	SourceSeat int
	Detail     string
}

// RoundResult 是一次胡牌或最终黄庄的结算结果。
type RoundResult struct {
	WinnerSeat     int
	DiscarderSeat  int
	WinType        WinType
	HuShu          int
	Score          ScoreResult
	Reason         string
	Seq            int
	NextDealerSeat int
	TotalDeltas    []int
	TingSeats      []int
	BaoSeats       []int
	// ReadyDetails 是黄庄/血战查叫的逐座位明细，仅查叫类结算填写。
	ReadyDetails []ReadyDetail
	// Awake 是四人房醒家（轮空者）的结算明细，仅兴文四人房填写。
	Awake *AwakeSettlement
}

// ReadyDetail 是查叫中一个座位的最佳听口明细。
type ReadyDetail struct {
	Seat       int
	Out        bool
	Ting       bool
	WinCard    Card
	HuShu      int
	Fan        int
	Points     int
	Delta      int
	Patterns   []string
	FanDetails []FanItem
	HuDetails  []HuItem
}

// turnState 聚合摸牌、出牌与回合推进相关状态。
type turnState struct {
	current         int
	phase           Phase
	awaiting        bool
	opening         bool
	wall            []Card
	lastCardIsDraw  bool
	drawAckRequired bool
	drawerAck       bool
	// lastDrawInHand 表示最近一次摸牌是否已加入手牌（招/垅补牌、庄家首摸为 true）。
	lastDrawInHand      bool
	dealerFirstDrawDone bool
	// dealerOpeningDraw 表示庄家尚未行动，当前仍可能用起手补摸的第 21 张自摸。
	dealerOpeningDraw bool
	// opening21Discarded 表示庄家已爆牌时把第 21 张公开打出（自动过），
	// 该牌被闲家胡属于点炮而不是地胡。
	opening21Discarded bool
	// discardCount 记录本局已产生的弃牌数（含翻牌自动过），用于地胡判定。
	discardCount int
	// playDrawSeq 记录行牌阶段的摸牌次数，用于水上漂（第一张摸牌）判定。
	playDrawSeq int
	// inPlayFirstWall / inPlayLastWall 标记当前待响应牌是否为行牌第一张或牌墙最后一张。
	inPlayFirstWall bool
	inPlayLastWall  bool
	// justDrew 表示当前回合在完成判定时刚摸过牌；碰/吃/招后不摸牌，不能直接自摸。
	justDrew bool
	// deadline 是当前自由行动玩家的出牌截止时间，超时由 ExpireTurn 自动代打。
	deadline time.Time
	timeout  time.Duration
}

// claimState 聚合翻牌/舍牌的响应窗口状态。
type claimState struct {
	lastDiscard     []Card
	lastDiscardSeat int
	pending         map[int]ClaimOptions
	claims          map[int]Claim
	responded       map[int]bool
	// deadlines 为每个待响应座位各自的截止时间，避免一人超时连带其他人兜底。
	deadlines map[int]time.Time
	// renewals 记录本响应窗口已使用的活动续期次数。
	renewals int
	timeout  time.Duration
}

// declareState 聚合发牌后的开局声明阶段状态。
// specialQueue 为按“庄家 → 下家”顺序排列的待摆牌座位，specialPending 只保留队头；
// baoPending 为等待“爆牌/过”的座位，baoDeadlines 为各自的截止时间；
// bonusDue 为本次需要补牌的座位（初始为累计垅数 ≥ 2 的玩家，补牌成垅后继续补）。
type declareState struct {
	stage            DeclareStage
	expiry           time.Time
	timeout          time.Duration
	specialQueue     []int
	specialPending   map[int]bool
	baoPending       map[int]bool
	baoDeadlines     map[int]time.Time
	baoRenewals      int
	bonusDue         map[int]bool
	dealerBaoPending bool
}

// settleState 聚合牌堆末尾牌、结算结果与行牌流水。
type settleState struct {
	// bottomCard 是发牌时牌堆最后一张，仅在牌墙摸空时作为红底判定兜底，不对外展示。
	bottomCard  Card
	circleCard  Card
	firstWinner int
	result      *RoundResult
	resultSeq   int
	totalDeltas []int
	actionLogs  []ActionLog
	actionSeq   int
}

// Engine 是二人/三人泸州大贰的权威行牌状态机。
type Engine struct {
	cfg     RuleConfig
	rng     *rand.Rand
	players []*PlayerState
	dealer  int
	// deck 是后台预设的完整牌堆；非空时 Start 不再洗牌。
	deck []Card
	// initialDeck 保存本局实际发出的完整牌堆，用于发牌记录与复盘。
	initialDeck []Card

	turn    turnState
	claim   claimState
	declare declareState
	settle  settleState
}

// NewEngine 创建一局尚未发牌的引擎。
func NewEngine(userIDs []string, cfg RuleConfig, dealerSeat int, seed int64) *Engine {
	if seed == 0 {
		seed = time.Now().UnixNano()
	}
	players := make([]*PlayerState, len(userIDs))
	for i, id := range userIDs {
		players[i] = &PlayerState{Seat: i, UserID: id}
	}
	return &Engine{
		cfg:     cfg,
		rng:     rand.New(rand.NewSource(seed)),
		players: players,
		dealer:  dealerSeat,
		claim: claimState{
			lastDiscardSeat: -1,
		},
		turn: turnState{
			timeout: 30 * time.Second,
		},
		declare: declareState{
			timeout: 15 * time.Second,
		},
		settle: settleState{
			firstWinner: -1,
			totalDeltas: make([]int, len(userIDs)),
		},
	}
}

// SetClaimTimeout 设置响应等待时限；传 0 表示不设超时，一直等待玩家操作。
func (e *Engine) SetClaimTimeout(d time.Duration) { e.claim.timeout = d }

// SetTurnTimeout 设置自由行动阶段的出牌时限；超时由 ExpireTurn 自动代打。
func (e *Engine) SetTurnTimeout(d time.Duration) { e.turn.timeout = d }

// SetDeclareTimeout 设置发牌后开局声明阶段的时限；超时未表态视为放弃，未示众的垅自动亮出。
// 传 0 表示不设超时，一直等待玩家操作。
func (e *Engine) SetDeclareTimeout(d time.Duration) { e.declare.timeout = d }

// SetCircleCard 设置本局圈牌；由房间按跨局圈序传入，未设置时默认首圈大贰。
func (e *Engine) SetCircleCard(card Card) { e.settle.circleCard = card }

// SetDeck 注入预设牌堆（80 张，已按座位与牌墙排列）；Start 时跳过洗牌。
// 牌堆非法时忽略注入并返回错误，由调用方决定是否回退随机发牌。
func (e *Engine) SetDeck(cards []Card) error {
	if err := ValidateDeck(cards); err != nil {
		return err
	}
	e.deck = append([]Card(nil), cards...)
	return nil
}

// InitialDeck 返回本局实际发出的完整牌堆（各家手牌 + 牌墙）；未发牌时为空。
func (e *Engine) InitialDeck() []Card {
	return append([]Card(nil), e.initialDeck...)
}

// Start 洗牌发牌：每家 20 张，剩余牌全部作为牌墙（3 人 20 张、2 人 40 张），
// 随后进入开局声明阶段。
// 有人可爆牌或持有起手垅时，必须先完成爆牌、垅示众与补牌；闲家全部完成后庄家才补第 21 张。
// 垅的补牌规则：累计第一个垅不补，第二垅起每个补摸一张。
func (e *Engine) Start() error {
	if len(e.players) != 2 && len(e.players) != 3 {
		return fmt.Errorf("当前引擎仅支持 2 或 3 人，当前 %d 人", len(e.players))
	}
	if err := e.cfg.Validate(); err != nil {
		return err
	}
	if e.cfg.MaxPlayers != len(e.players) {
		return fmt.Errorf("房间人数 %d 与引擎座位数 %d 不一致", e.cfg.MaxPlayers, len(e.players))
	}
	deck := NewDeck()
	if len(e.deck) == 80 {
		deck = append([]Card(nil), e.deck...)
		// 预设牌堆可能只标了其中一张码牌，补齐小一与大拾各一张。
		EnsureQRCards(deck)
	} else {
		Shuffle(deck, e.rng)
		// 每局小一、大拾各有一张带二维码，洗牌后指定，保证随机分布。
		MarkQRCards(deck)
	}
	e.initialDeck = append([]Card(nil), deck...)
	idx := 0
	for seat := range e.players {
		const count = 20
		e.players[seat].Hand = append([]Card(nil), deck[idx:idx+count]...)
		idx += count
		sortHand(e.players[seat].Hand)
		e.players[seat].dealtQuads = dealtQuads(e.players[seat].Hand)
		// 庄家视为已进牌；垅的示众不受进牌限制，声明阶段所有座位均可亮出起手垅。
		e.players[seat].HasEntered = seat == e.dealer
	}
	e.turn.wall = append([]Card(nil), deck[idx:]...)
	e.settle.bottomCard = e.turn.wall[len(e.turn.wall)-1]
	if !e.settle.circleCard.Valid() {
		e.settle.circleCard = CircleCardAt(0)
	}
	e.turn.phase = PhaseDeclaring
	e.turn.current = e.dealer
	e.turn.awaiting = false
	// 声明阶段仍属于“开局未行牌”，摆牌只在庄家摸第 21 张之前有效。
	e.turn.opening = true
	e.declare.stage = DeclareStageShowLongs
	e.recordAction("start", e.dealer, nil, -1, fmt.Sprintf("底牌 %d 张", len(e.turn.wall)))
	// 起手垅全部自动示众，且示众本身不补牌。
	for _, p := range e.players {
		e.revealRemainingLongs(p)
	}
	// 双垅及以上玩家进入补牌队列，补牌在首轮摆牌判定之后执行。
	e.declare.bonusDue = e.collectLongBonusSeats()
	// 首轮摆牌：黑摆 / 三拢四坎可在庄家首摸前声明。
	e.beginSpecialStage(nil)
	e.advanceDeclare()
	return nil
}

// anyCanDeclareBao 判断当前是否有任何座位满足爆牌条件。
func (e *Engine) anyCanDeclareBao() bool {
	for seat := range e.players {
		if e.CanDeclareBao(seat) {
			return true
		}
	}
	return false
}

// anyDealtQuads 判断当前是否有任何座位持有尚未示众的起手垅。
func (e *Engine) anyDealtQuads() bool {
	for _, p := range e.players {
		if len(p.dealtQuads) > 0 {
			return true
		}
	}
	return false
}

func (e *Engine) Phase() Phase { return e.turn.phase }

func (e *Engine) CurrentSeat() int { return e.turn.current }

func (e *Engine) DealerSeat() int { return e.dealer }

func (e *Engine) WallRemain() int { return len(e.turn.wall) }

func (e *Engine) Result() *RoundResult { return e.settle.result }

func (e *Engine) ResultSeq() int { return e.settle.resultSeq }

// DeclareExpiry 返回开局声明阶段最早的截止时间；未设超时或不在声明阶段时为零值。
func (e *Engine) DeclareExpiry() time.Time {
	switch e.turn.phase {
	case PhaseDealerBao, PhaseDeclaring:
		if e.turn.phase == PhaseDeclaring && e.declare.stage == DeclareStageBao {
			// 爆牌窗口每个座位独立计时，取最早到期时间供前端倒计时。
			var earliest time.Time
			for seat := range e.declare.baoPending {
				deadline, ok := e.declare.baoDeadlines[seat]
				if !ok {
					continue
				}
				if earliest.IsZero() || deadline.Before(earliest) {
					earliest = deadline
				}
			}
			return earliest
		}
		return e.declare.expiry
	default:
		return time.Time{}
	}
}

// DeclareStage 返回开局声明阶段的当前子阶段，便于房间层与前端区分摆牌/爆牌。
func (e *Engine) DeclareStage() DeclareStage { return e.declare.stage }

func (e *Engine) CircleCard() Card { return e.settle.circleCard }

// DrainActionLogs 取走并清空当前累积的行牌记录，供房间层落库。
func (e *Engine) DrainActionLogs() []ActionLog {
	logs := e.settle.actionLogs
	e.settle.actionLogs = nil
	return logs
}

// ActionLogs 返回当前行牌记录的快照，不清空引擎状态，供异步落库安全读取。
func (e *Engine) ActionLogs() []ActionLog {
	return append([]ActionLog(nil), e.settle.actionLogs...)
}

// ClearActionLogs 在行牌记录成功落库后清空，避免重复持有。
func (e *Engine) ClearActionLogs() { e.settle.actionLogs = nil }

func (e *Engine) recordAction(typ string, seat int, cards []Card, source int, detail string) {
	e.settle.actionSeq++
	e.settle.actionLogs = append(e.settle.actionLogs, ActionLog{
		Seq: e.settle.actionSeq, Type: typ, Seat: seat, Cards: append([]Card(nil), cards...),
		SourceSeat: source, Detail: detail,
	})
}

func (e *Engine) Player(seat int) *PlayerState {
	if seat < 0 || seat >= len(e.players) {
		return nil
	}
	return e.players[seat]
}

func (e *Engine) PlayerCount() int { return len(e.players) }

func (e *Engine) PendingClaim() map[int]ClaimOptions {
	if e.turn.phase != PhaseClaiming {
		return nil
	}
	return e.claim.pending
}

func (e *Engine) LastDiscard() ([]Card, int) { return e.claim.lastDiscard, e.claim.lastDiscardSeat }
