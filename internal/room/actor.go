package room

import (
	"context"
	"log/slog"
	"math/rand"
	"runtime/debug"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/protobuf/proto"

	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/alert"
	"github.com/muque777777/daer_code/internal/game"
	"github.com/muque777777/daer_code/internal/protocol"
	"github.com/muque777777/daer_code/internal/protoconv"
)

const (
	defaultMaxPlayers = 3
	// inactivityTimeout 房间内无任何有效行动多久后自动解散。
	inactivityTimeout = 30 * time.Minute
	// defaultReplayBufferSize 是每个房间保留的下行事件条数，用于断线增量重放。
	defaultReplayBufferSize = 256
	// actorCmdTimeout 是 do 等待 actor 执行的单条命令超时，超过即返回 ErrRoomBusy。
	actorCmdTimeout = 5 * time.Second
	// dedupTTL 是 client_msg_id 的房间内去重窗口。
	dedupTTL = 10 * time.Minute
	// dedupMaxEntries 是去重表上限，超过后清理过期项，防止无限增长。
	dedupMaxEntries = 1024
	// defaultOfflineGrace 是单个玩家掉线后的处理宽限：未开局移出房间，行牌中转为托管。
	defaultOfflineGrace = 10 * time.Second
	// responseTrusteeGrace 是响应/声明窗口内掉线转为托管的宽限，比常规掉线更短，
	// 避免其他玩家陪等完整的响应时限。
	responseTrusteeGrace = 5 * time.Second
	// defaultRecoveryGrace 是房间恢复后的宽限期，避免节点重启时批量踢人。
	defaultRecoveryGrace = 60 * time.Second
	// trusteeActMin/Max 是托管玩家每次操作的思考延迟，模拟真人节奏，避免连续瞬发。
	trusteeActMin = 1200 * time.Millisecond
	trusteeActMax = 2200 * time.Millisecond
	// dissolveVoteCooldown 是两轮解散投票之间的最小间隔。
	dissolveVoteCooldown = 10 * time.Second
)

// Options 是房间 actor 的可调参数；测试可缩短超时时间。
type Options struct {
	Log   *slog.Logger
	Now   func() time.Time
	NewID func() (string, error)
	// TickInterval 是推进声明/响应/出牌超时的轮询间隔。
	TickInterval time.Duration
	// ClaimTimeout / TurnTimeout 覆盖引擎默认时限。
	DeclareTimeout time.Duration
	ClaimTimeout   time.Duration
	TurnTimeout    time.Duration
	// OfflineTimeout 是房间内全员掉线后保留座位的时长；超时自动解散。
	OfflineTimeout time.Duration
	// OfflineGrace 是单个玩家掉线后的处理宽限期：未开局移出房间，行牌中转为托管。
	OfflineGrace time.Duration
	// RecoveryGrace 是房间从快照恢复后的宽限期，避免节点重启时批量踢人。
	RecoveryGrace time.Duration
	// Snapshots 为房间快照存储；为空时关闭持久化。
	Snapshots SnapshotStore
	// SnapshotInterval 是定期快照间隔。
	SnapshotInterval time.Duration
	// ReplayBufferSize 是每房间保留的下行事件条数；<=0 使用默认值。
	ReplayBufferSize int
	// ClaimRoom 在多节点启动恢复时决定本节点是否接管某房间；nil 表示全部接管。
	ClaimRoom func(ctx context.Context, roomID string) (bool, error)
	// ReserveRoom 在创建房间前预约房号；返回 false 表示房号已被占用。
	ReserveRoom func(roomID string) (bool, error)
	// NextEpoch 分配房间世代号；每个房间实例必须不同且非 0，避免同一连接先后进入
	// 两个房间时 epoch 相同、seq 回退而被客户端丢弃。
	NextEpoch func() (uint16, error)
	// OnRoomRemoved 在房间解散或快照被丢弃后回调，用于清理集群元数据。
	OnRoomRemoved func(roomID string)
	// OnMemberRemoved 在单个成员被移出房间后回调，用于清理 userRoom 映射。
	OnMemberRemoved func(userID, roomID string)
	// History 负责把每局结算与行牌记录落库；为空时关闭历史写入。
	History HistoryStore
	// TestDeals 提供测试比赛标记与测试房发牌配置；为空时关闭预设手牌。
	TestDeals TestDealStore
	// RoundDeals 保存每局开局牌堆，供后台按 round_id 复用；为空时跳过。
	RoundDeals RoundDealStore
	// RiskHistory 负责风控历史比对与提示落库；为空时只做本地 IP/位置评分。
	RiskHistory RiskHistory
	// VoiceValidate 在录音语音广播前校验 voice_key 的归属与状态；nil 时只做格式校验。
	VoiceValidate func(ctx context.Context, userID, roomID, voiceKey string) error
	// VoiceURL 生成录音语音的播放地址；nil 时 url 留空，客户端将无法播放。
	VoiceURL func(voiceKey string) string
	// Alert 用于房间 actor panic 等需要人工介入的事件；nil 时只写日志。
	Alert *alert.Notifier
	// NodeID 是本进程的集群节点 ID，写入匹配池供网关选择房间属主。
	NodeID string
	// MatchPool 用于发布匹配房摘要；为空时禁用匹配模式。
	MatchPool MatchPool
	// Bots 为机器人账号租约池；为空时禁用训练房与匹配房补位。
	Bots BotPool
	// DisableMatchBots 为真时匹配房不再补充机器人，训练房不受影响。
	DisableMatchBots bool
	// BotFillMin / BotFillMax 是最后一个真人进入后补位机器人的等待区间。
	BotFillMin time.Duration
	BotFillMax time.Duration
	// BotActMin / BotActMax 是匹配房机器人的出牌思考区间；训练房固定 1 秒。
	BotActMin time.Duration
	BotActMax time.Duration
}

func (o *Options) applyDefaults() {
	if o.Log == nil {
		o.Log = slog.Default()
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.NewID == nil {
		o.NewID = newRoomID
	}
	if o.NextEpoch == nil {
		o.NextEpoch = defaultNextEpoch
	}
	if o.TickInterval <= 0 {
		o.TickInterval = 200 * time.Millisecond
	}
	if o.DeclareTimeout <= 0 {
		o.DeclareTimeout = 20 * time.Second
	}
	if o.ClaimTimeout <= 0 {
		o.ClaimTimeout = 45 * time.Second
	}
	if o.TurnTimeout <= 0 {
		o.TurnTimeout = 30 * time.Second
	}
	if o.OfflineTimeout <= 0 {
		o.OfflineTimeout = 5 * time.Minute
	}
	if o.OfflineGrace <= 0 {
		o.OfflineGrace = defaultOfflineGrace
	}
	if o.RecoveryGrace <= 0 {
		o.RecoveryGrace = defaultRecoveryGrace
	}
	if o.SnapshotInterval <= 0 {
		o.SnapshotInterval = 2 * time.Second
	}
	if o.ReplayBufferSize <= 0 {
		o.ReplayBufferSize = defaultReplayBufferSize
	}
	if o.BotFillMin <= 0 {
		o.BotFillMin = 15 * time.Second
	}
	if o.BotFillMax < o.BotFillMin {
		o.BotFillMax = o.BotFillMin
	}
	if o.BotActMin <= 0 {
		o.BotActMin = 500 * time.Millisecond
	}
	if o.BotActMax < o.BotActMin {
		o.BotActMax = o.BotActMin
	}
}

type member struct {
	userID    string
	sessionID string
	// connID 是当前连接的连接级标识：同一账号重连后 sessionID 不变、connID 变化，
	// 断线回调据此忽略已被新连接顶替的旧连接。
	connID    string
	nickname  string
	avatarURL string
	// joinSource 记录首次进房来源，重连不改写；只用于展示。
	joinSource daerapi.JoinSource
	// inviterNickname 仅邀请链接进房时非空，只用于展示。
	inviterNickname string
	seat            int
	ready           bool
	conn            Conn
	// left 表示匹配房玩家已主动退出但座位保留：本场由服务端普通托管代打，
	// 本场结束前重新匹配可回到原座位；本场结算后座位释放。
	left   bool
	leftAt time.Time
	// 位置相近校验：located 表示上报了合法坐标；confirmed 表示已接受当前冲突集合。
	lat        float64
	lng        float64
	located    bool
	confirmed  bool
	locationAt time.Time
	// offlineSince 是本次掉线开始时间；零值表示在线。
	offlineSince time.Time
	// trusteeMode 是玩家手动选择的服务端托管模式：空/normal/smart。
	trusteeMode string
	// trusteeAuto 表示因掉线被服务端自动托管（普通托管）；重连后清除。
	trusteeAuto bool
	// trusteeActAt 是托管玩家下次允许行动的时间；零值表示尚未安排。
	trusteeActAt time.Time
	// isBot 表示该座位由机器人池账号占用；机器人无连接但视为在线。
	isBot bool
	// botActAt 是机器人本次行动的到期时间；零值表示尚未开始思考。
	botActAt time.Time
	// clientIP 是握手时网关解析的客户端 IP，仅用于风控提示。
	clientIP string
}

// trusteeActive 报告服务端是否应代该玩家出牌。
func (m *member) trusteeActive() bool {
	return m.trusteeMode != "" || m.trusteeAuto
}

// trusteeKind 返回实际生效的托管模式；自动托管固定为普通托管。
func (m *member) trusteeKind() string {
	if m.trusteeMode == trusteeModeSmart {
		return trusteeModeSmart
	}
	return trusteeModeNormal
}

const (
	trusteeModeNormal = "normal"
	trusteeModeSmart  = "smart"
)

// dissolveVote 是行牌中的解散投票状态。
type dissolveVote struct {
	initiatorSeat int
	agree         map[int]bool
}

// kickVote 是等待阶段的踢人投票状态；目标玩家没有投票权。
type kickVote struct {
	initiatorSeat int
	targetSeat    int
	targetUserID  string
	agree         map[int]bool
}

// Room 是一个串行执行的房间 actor：所有状态变更都通过命令队列进入 run 协程。
type Room struct {
	id       string
	ownerID  string
	gameMode string
	// competitionID 非空时，本房间的行牌计入该比赛。
	competitionID string
	rules         game.RuleConfig
	rounds        int

	maxPlayers int
	status     string
	epoch      uint16
	seq        uint32

	members  map[string]*member
	engine   *game.Engine
	round    int
	nextDeal int
	// roundDealer 是本局真实庄家座位；四人轮庄房每局只有庄家及其下两家上桌，庄家对家轮空。
	roundDealer int
	// circleIndex 是本场当前圈序下标（0=大贰）；circleStartDeal 是本圈起始庄座位。
	circleIndex     int
	circleStartDeal int

	totalDeltas  []int
	roundSettled bool
	finalRound   bool
	lastResult   int
	roundID      string
	// roundSettles 累积本局结算明细，落库时写入 daer_rounds.settle_json。
	roundSettles []roundSettle

	// training 表示训练房：1 真人 + 其余座位机器人（3 人房 2 个、2 人房 1 个），机器人明示身份并跨场次常驻。
	training bool
	// isTest 表示房间归属后台标记的测试比赛，可应用预设手牌。
	isTest bool
	// 匹配房：无房主，固定 3 人；一场结束后保留房间重新准备。
	isMatch          bool
	matchFingerprint string
	matchRequest     []byte
	createdAt        time.Time
	// lastMatchSync 是最近一次向匹配池写摘要的时间。
	lastMatchSync time.Time
	// botFillDeadline 是匹配房等待补位机器人的到期时间；零值表示不计时。
	botFillDeadline time.Time
	// waitDeadline 是匹配场结算后等待继续/换桌/退出的截止时间；零值表示不回收。
	waitDeadline time.Time

	// 场（一场 = 房间内打满设定局数的一段牌局）的状态。
	sessionID        string
	sessionStartedAt time.Time
	sessionSettled   bool
	// lastSession 保留最近一场的场结算，供重连/进房快照恢复；下一场开始时清空。
	lastSession *daerapi.SessionResult

	history        HistoryStore
	roundStartedAt time.Time
	roundPersisted bool

	lastActionAt time.Time
	// offlineSince 记录全员掉线的起始时间；为 0 表示仍有在线成员。
	offlineSince time.Time
	// dissolveVote 非空表示行牌中有解散投票进行中。
	dissolveVote *dissolveVote
	// voteCooldownUntil 是下一轮解散投票最早可发起时间。
	voteCooldownUntil time.Time
	// kickVote 非空表示等待阶段有踢人投票进行中。
	kickVote *kickVote
	// kicked 记录被投票踢出本房间的玩家；房间解散前禁止再次加入。
	kicked map[string]bool
	// recoveringUntil 是快照恢复后的宽限截止时间。
	recoveringUntil time.Time

	store         SnapshotStore
	persistEvery  time.Duration
	lastPersistAt time.Time
	// dirty 表示自上次落盘后房间状态是否变化；无变化的空闲房不再重复写快照。
	dirty bool
	// 快照异步落盘：actor 只做序列化，Redis 写入交给独立协程，避免结算期间阻塞指令转发。
	snapCh   chan []byte
	snapStop chan struct{}
	snapDone chan struct{}
	snapOnce sync.Once

	// replay 是最近的下行事件环形缓冲；replayLimit 为 0 时关闭重放。
	replay      []replayEvent
	replayLimit int
	// acks 记录每个座位已确认的最大 seq，用于裁剪 replay。
	acks map[int]uint32
	// dedup 记录最近执行过的 client_msg_id 及过期时间，窗口内重复提交直接拒绝。
	dedup map[string]time.Time
	// locationPairs 是当前在线玩家之间的位置相近关系。
	locationPairs []locationPair
	// risk 缓存每对玩家的风控评分与历史比对结果，仅用于提示。
	risk map[string]*riskEntry

	cmds     chan func()
	quit     chan struct{}
	stopOnce sync.Once
	stopping bool
	onStop   func(roomID string)

	opts Options
	log  *slog.Logger
}

// epochCounter 在未配置 NextEpoch 时提供进程内递增的世代号。
var epochCounter atomic.Uint32

// defaultNextEpoch 返回 1..65535 的进程内递增世代号；0 保留给“未指定”。
func defaultNextEpoch() (uint16, error) {
	return uint16(epochCounter.Add(1)%65535) + 1, nil
}

func newRoom(id string, epoch uint16, owner Conn, req *daerapi.CreateRoomRequest, rules game.RuleConfig, opts Options) *Room {
	gameMode := req.GetGameMode()
	if gameMode == "" {
		gameMode = "classic"
	}
	rounds := int(req.GetRounds())
	if rounds <= 0 {
		rounds = 4
	}

	now := opts.Now()
	// 人数由建房规则决定：2 人房只有两个座位，3 人房为默认。
	maxPlayers := rules.MaxPlayers
	if maxPlayers <= 0 {
		maxPlayers = defaultMaxPlayers
	}
	r := &Room{
		id:             id,
		epoch:          epoch,
		ownerID:        owner.UserID(),
		gameMode:       gameMode,
		competitionID:  req.GetCompetitionId(),
		rules:          rules,
		rounds:         rounds,
		maxPlayers:     maxPlayers,
		training:       req.GetTraining(),
		status:         StatusWaiting,
		members:        make(map[string]*member),
		totalDeltas:    make([]int, maxPlayers),
		lastActionAt:   now,
		store:          opts.Snapshots,
		persistEvery:   opts.SnapshotInterval,
		lastPersistAt:  now,
		dirty:          true,
		replayLimit:    opts.ReplayBufferSize,
		acks:           make(map[int]uint32),
		dedup:          make(map[string]time.Time),
		kicked:         make(map[string]bool),
		history:        opts.History,
		roundStartedAt: now,
		cmds:           make(chan func(), 128),
		quit:           make(chan struct{}),
		snapCh:         make(chan []byte, 1),
		snapStop:       make(chan struct{}),
		snapDone:       make(chan struct{}),
		opts:           opts,
		log:            opts.Log.With("room_id", id),
	}
	ownerMember := &member{
		userID:    owner.UserID(),
		sessionID: owner.SessionID(),
		connID:    connID(owner),
		nickname:  connNickname(owner),
		avatarURL: connAvatar(owner),
		clientIP:  connClientIP(owner),
		seat:      0,
		conn:      owner,
		confirmed: true,
	}
	if validCoords(req.GetLat(), req.GetLng()) {
		ownerMember.lat = req.GetLat()
		ownerMember.lng = req.GetLng()
		ownerMember.located = true
		ownerMember.locationAt = now
	}
	r.members[owner.UserID()] = ownerMember
	return r
}

func (r *Room) run() {
	if r.store != nil {
		go r.snapshotWriter()
	}
	ticker := time.NewTicker(r.opts.TickInterval)
	defer ticker.Stop()
	for {
		select {
		case fn := <-r.cmds:
			// 状态变更在 actor 内执行：一次引擎 panic 不能让整房协程永久死亡，
			// recover 后立刻解散房间并关闭 quit，让所有 do 调用方拿到 ErrRoomClosed 而不是无限阻塞。
			r.exec(fn)
			// 解散命令执行完再关闭 actor，保证调用方的 do 能先拿到结果。
			if r.stopping {
				r.stop()
			}
		case <-ticker.C:
			r.tick()
			if r.stopping {
				r.stop()
			}
		case <-r.quit:
			return
		}
	}
}

// exec 在 recover 保护下执行一条 actor 命令；panic 视为房间内部错误，终止房间。
func (r *Room) exec(fn func()) {
	defer func() {
		if rec := recover(); rec != nil {
			r.log.Error("room actor panic, closing room",
				"room_id", r.id, "panic", rec, "stack", string(debug.Stack()))
			r.opts.Alert.Fire("room_panic", "room actor panic, closing room",
				"room_id", r.id, "panic", rec)
			// 按解散流程清理：写入墓碑快照并清掉集群元数据，
			// 否则进程重启会把这条异常房间从旧快照里恢复出来。
			r.status = StatusDissolved
			r.persistTombstone()
			if r.opts.OnRoomRemoved != nil {
				r.opts.OnRoomRemoved(r.id)
			}
			r.stopping = true
			r.stop()
		}
	}()
	fn()
}

// do 把状态变更排入 actor；房间已关闭时返回 ErrRoomClosed。
// actorCmdTimeout 兜底：协程死亡或某条命令卡死时调用方不会永久阻塞。
func (r *Room) do(fn func()) error {
	done := make(chan struct{})
	select {
	case r.cmds <- func() {
		fn()
		close(done)
	}:
	case <-r.quit:
		return ErrRoomClosed
	}
	select {
	case <-done:
		return nil
	case <-r.quit:
		return ErrRoomClosed
	case <-time.After(actorCmdTimeout):
		return ErrRoomBusy
	}
}

// doOnce 在 do 的基础上按 client_msg_id 做房间内去重：窗口内重复提交不会再次执行 fn，
// 而是返回 ErrDuplicateRequest，避免网络重发导致重复出牌/重复结算。
func (r *Room) doOnce(clientMsgID string, fn func()) error {
	key := clientMsgID
	if key == "" {
		return r.do(fn)
	}
	duplicate := false
	err := r.do(func() {
		now := r.opts.Now()
		if expiry, ok := r.dedup[key]; ok && now.Before(expiry) {
			duplicate = true
			return
		}
		if len(r.dedup) >= dedupMaxEntries {
			for id, expiry := range r.dedup {
				if !now.Before(expiry) {
					delete(r.dedup, id)
				}
			}
			// 窗口内全是未过期条目时淘汰最早到期的一条，保证表大小有界。
			for len(r.dedup) >= dedupMaxEntries {
				oldestID, oldest := "", time.Time{}
				for id, expiry := range r.dedup {
					if oldestID == "" || expiry.Before(oldest) {
						oldestID, oldest = id, expiry
					}
				}
				delete(r.dedup, oldestID)
			}
		}
		r.dedup[key] = now.Add(dedupTTL)
		fn()
	})
	if err != nil {
		return err
	}
	if duplicate {
		return ErrDuplicateRequest
	}
	return nil
}

func (r *Room) stop() {
	r.stopOnce.Do(func() {
		if r.onStop != nil {
			r.onStop(r.id)
		}
		close(r.quit)
	})
}

// waitStopped 等待 actor 退出，并在有快照存储时等待后台写入结束。
func (r *Room) waitStopped() {
	<-r.quit
	if r.store != nil {
		<-r.snapDone
	}
}

// --- 下行 -------------------------------------------------------------------

func (r *Room) nextSeq() uint32 {
	r.seq++
	return r.seq
}

// broadcast 向所有在线成员广播同一条事件。
func (r *Room) broadcast(kind protocol.Kind, ev *daerapi.RoomEvent) {
	r.dirty = true
	payload, err := proto.Marshal(ev)
	if err != nil {
		r.log.Error("failed to marshal room event", "error", err)
		return
	}
	seq := r.nextSeq()
	r.recordReplay(replayEvent{seq: seq, kind: kind, broadcast: payload})
	for _, m := range r.members {
		r.push(m, kind, seq, payload)
	}
}

// sendTo 向单个成员发送事件。
func (r *Room) sendTo(m *member, kind protocol.Kind, ev *daerapi.RoomEvent) {
	if m == nil {
		return
	}
	r.dirty = true
	payload, err := proto.Marshal(ev)
	if err != nil {
		r.log.Error("failed to marshal room event", "seat", m.seat, "error", err)
		return
	}
	seq := r.nextSeq()
	r.recordReplay(replayEvent{seq: seq, kind: kind, private: map[int][]byte{m.seat: payload}})
	r.push(m, kind, seq, payload)
}

func (r *Room) push(m *member, kind protocol.Kind, seq uint32, payload []byte) {
	if m == nil || m.conn == nil {
		return
	}
	if err := m.conn.SendFrame(kind, r.epoch, seq, payload); err != nil {
		r.log.Warn("failed to send frame", "seat", m.seat, "error", err)
	}
}

func (r *Room) broadcastRoomState() {
	r.broadcast(protocol.KindRoom, &daerapi.RoomEvent{
		Body: &daerapi.RoomEvent_Room{Room: r.roomStateProto()},
	})
}

// broadcastGameState 按座位私发各自可见的牌局状态，公共快照只构建一次。
func (r *Room) broadcastGameState() {
	if r.engine == nil {
		return
	}
	base := r.engine.SnapshotCommon()
	for _, m := range r.members {
		// 四人房轮空座位的引擎座位为 -1，WithSeat 只下发公共快照（无手牌、无私有选项）。
		snap := r.engine.WithSeat(base, r.engineSeatOf(m.seat))
		r.sendTo(m, protocol.KindGame, &daerapi.RoomEvent{
			Body: &daerapi.RoomEvent_State{State: r.gameStateProto(snap)},
		})
	}
}

func (r *Room) sendSnapshot(m *member) {
	if m == nil {
		return
	}
	r.sendTo(m, protocol.KindRoom, &daerapi.RoomEvent{
		Body: &daerapi.RoomEvent_Snapshot{Snapshot: r.snapshotProto(m)},
	})
}

// --- 生活周期 ---------------------------------------------------------------

func (r *Room) joinLocked(conn Conn, lat, lng float64, info JoinInfo) error {
	userID := conn.UserID()
	if m, ok := r.members[userID]; ok {
		// 同一玩家重连：替换连接并补发全量快照，保留首次进房来源。
		m.conn = conn
		m.sessionID = conn.SessionID()
		m.connID = connID(conn)
		m.nickname = connNickname(conn)
		m.avatarURL = connAvatar(conn)
		if ip := connClientIP(conn); ip != "" {
			m.clientIP = ip
		}
		m.offlineSince = time.Time{}
		m.trusteeAuto = false
		// 匹配场退出后重新匹配：回到原座位并取消托管。
		if m.left {
			m.left = false
			m.leftAt = time.Time{}
			r.clearReserveLocked(userID)
		}
		r.lastActionAt = r.opts.Now()
		if r.applyLocationLocked(m, lat, lng) {
			r.refreshLocationLocked(true)
			r.assessAntiCheatLocked()
		}
		r.broadcastRoomState()
		r.sendSnapshot(m)
		r.syncMatchLocked()
		r.log.Debug("player reconnected",
			"user_id", userID, "seat", m.seat, "session_id", conn.SessionID())
		return nil
	}
	if r.status == StatusDissolved {
		return ErrRoomDissolved
	}
	if r.kicked[userID] {
		return ErrKickedFromRoom
	}
	if r.status != StatusWaiting && r.status != StatusBetweenRounds {
		return ErrRoomStarted
	}
	if len(r.members) >= r.maxPlayers {
		// 匹配房等待阶段允许真人顶替机器人，保持满员但不影响匹配体验。
		if !r.isMatch || !r.evictBotLocked() {
			return ErrRoomFull
		}
	}
	seat := r.nextSeat()
	if seat < 0 {
		return ErrRoomFull
	}
	info = normalizeJoinInfo(info)
	m := &member{
		userID:          userID,
		sessionID:       conn.SessionID(),
		connID:          connID(conn),
		nickname:        connNickname(conn),
		avatarURL:       connAvatar(conn),
		joinSource:      info.Source,
		inviterNickname: info.InviterNickname,
		clientIP:        connClientIP(conn),
		seat:            seat,
		conn:            conn,
		confirmed:       true,
	}
	r.members[userID] = m
	// 成员变化后旧投票作废，避免人数与目标变化导致误判。
	r.kickVote = nil
	r.log.Info("player joined",
		"user_id", userID, "seat", seat, "session_id", conn.SessionID())
	// 匹配房没有房主：不记录 owner，避免前端展示房主与单方解散。
	if r.ownerID == "" && !r.isMatch {
		r.ownerID = userID
	}
	r.lastActionAt = r.opts.Now()
	joined := false
	if r.applyLocationLocked(m, lat, lng) {
		joined = r.refreshLocationLocked(true)
	}
	r.broadcastRoomState()
	r.sendSnapshot(m)
	// 真人进入后重新计时补位：让新玩家有机会等到真人而不是立刻塞入机器人。
	r.scheduleBotFillLocked()
	r.syncMatchLocked()
	if joined {
		r.assessAntiCheatLocked()
	}
	return nil
}

// applyLocationLocked 记录玩家坐标；非法坐标或异常跳变会被忽略。返回是否更新了坐标。
func (r *Room) applyLocationLocked(m *member, lat, lng float64) bool {
	// 匹配房不做防作弊：不采集坐标、不做位置相近判定。
	if r.isMatch {
		return false
	}
	if !validCoords(lat, lng) {
		return false
	}
	now := r.opts.Now()
	if m.located && !m.locationAt.IsZero() && now.Sub(m.locationAt) < 30*time.Second &&
		haversineMeters(m.lat, m.lng, lat, lng) > locationMaxJumpMeters {
		r.log.Warn("ignore abnormal location jump", "user_id", m.userID, "seat", m.seat)
		return false
	}
	m.lat, m.lng = lat, lng
	m.located = true
	m.locationAt = now
	// 新坐标需要重新确认相邻关系。
	m.confirmed = false
	return true
}

// refreshLocationLocked 重新计算位置相近关系；reset 为 true 时会清空涉及玩家的确认状态。
// 返回当前是否存在新的冲突（用于决定是否广播提示）。
func (r *Room) refreshLocationLocked(reset bool) bool {
	// 匹配房不做防作弊，直接跳过位置相近计算。
	if r.isMatch {
		return false
	}
	members := r.membersBySeat()
	pairs := make([]locationPair, 0)
	involved := make(map[string]bool)
	for i := 0; i < len(members); i++ {
		for j := i + 1; j < len(members); j++ {
			a, b := members[i], members[j]
			if !a.located || !b.located {
				continue
			}
			if haversineMeters(a.lat, a.lng, b.lat, b.lng) > locationConflictMeters {
				continue
			}
			pairs = append(pairs, locationPair{a: a.userID, b: b.userID})
			involved[a.userID] = true
			involved[b.userID] = true
		}
	}
	changed := !sameLocationPairs(r.locationPairs, pairs)
	r.locationPairs = pairs
	if changed && reset {
		for userID := range involved {
			if m := r.members[userID]; m != nil {
				m.confirmed = false
			}
		}
	}
	return changed && len(pairs) > 0
}

func (r *Room) membersBySeat() []*member {
	members := make([]*member, 0, len(r.members))
	for _, m := range r.members {
		members = append(members, m)
	}
	sort.Slice(members, func(i, j int) bool { return members[i].seat < members[j].seat })
	return members
}

func sameLocationPairs(a, b []locationPair) bool {
	if len(a) != len(b) {
		return false
	}
	seen := make(map[locationPair]bool, len(a))
	for _, p := range a {
		seen[p] = true
	}
	for _, p := range b {
		if !seen[p] {
			return false
		}
	}
	return true
}

// locationInvolvedLocked 判断玩家是否处于任一位置相近关系中。
func (r *Room) locationInvolvedLocked(userID string) bool {
	for _, p := range r.locationPairs {
		if p.a == userID || p.b == userID {
			return true
		}
	}
	return false
}

// locationPendingLocked 返回仍需确认的在线玩家数。
func (r *Room) locationPendingLocked() int {
	pending := 0
	for _, m := range r.members {
		if m.located && r.locationInvolvedLocked(m.userID) && !m.confirmed {
			pending++
		}
	}
	return pending
}

// refreshProfileLocked 用最新昵称替换成员展示名；昵称未变化时不产生广播。
func (r *Room) refreshProfileLocked(userID, nickname string) {
	m := r.members[userID]
	if m == nil || m.nickname == nickname {
		return
	}
	m.nickname = nickname
	r.dirty = true
	r.broadcastRoomState()
}

func (r *Room) setReady(userID string, ready bool) error {
	m := r.members[userID]
	if m == nil {
		return ErrNotInRoom
	}
	switch r.status {
	case StatusDissolved:
		return ErrRoomDissolved
	case StatusPlaying:
		return ErrRoomStarted
	}
	m.ready = ready
	r.lastActionAt = r.opts.Now()
	r.broadcastRoomState()
	r.syncMatchLocked()
	if !r.allReady() {
		return nil
	}
	// 位置相近只做提示，不再阻塞开局。
	return r.startGame()
}

// setTrustee 设置玩家手动托管模式；托管后由服务端代打，直到关闭。
func (r *Room) setTrustee(userID string, req *daerapi.SetTrusteeRequest) error {
	m := r.members[userID]
	if m == nil {
		return ErrNotInRoom
	}
	if req.GetEnabled() {
		mode := req.GetMode()
		if mode == "" {
			mode = trusteeModeNormal
		}
		if mode != trusteeModeNormal && mode != trusteeModeSmart {
			return ErrInvalidTrusteeMode
		}
		m.trusteeMode = mode
	} else {
		m.trusteeMode = ""
		m.trusteeAuto = false
	}
	r.dirty = true
	r.broadcastRoomState()
	if r.status == StatusPlaying && r.engine != nil {
		r.applyTrusteeActions(r.opts.Now())
	}
	return nil
}

func (r *Room) startGame() error {
	r.round++
	r.roundSettled = false
	r.finalRound = false
	r.lastResult = 0
	r.status = StatusPlaying
	r.dissolveVote = nil
	r.kickVote = nil
	r.botFillDeadline = time.Time{}
	r.waitDeadline = time.Time{}
	for _, m := range r.members {
		m.ready = false
		m.botActAt = time.Time{}
	}
	now := r.opts.Now()
	r.resetOfflineTimersLocked(now)

	ids := r.userIDsBySeat()
	dealer := r.nextDeal
	if dealer < 0 || dealer >= len(ids) || ids[dealer] == "" {
		dealer = 0
		for seat, id := range ids {
			if id != "" {
				dealer = seat
				break
			}
		}
	}
	r.nextDeal = dealer
	r.roundDealer = dealer
	if r.round == 1 {
		// 新一场首圈固定大贰，起始庄为本场第一位庄家。
		r.circleIndex = 0
		r.circleStartDeal = dealer
	}
	engineIDs := ids
	engineRules := r.rules
	engineDealer := dealer
	if r.fourPlayerRoom() {
		// 四人轮庄：庄家、下家、上家上桌，庄家对家轮空。
		// 引擎仍按三人行牌，这里把上桌玩家压缩成引擎座位 0/1/2。
		engineIDs = make([]string, defaultMaxPlayers)
		engineIDs[0] = ids[dealer]
		engineIDs[1] = ids[(dealer+1)%r.maxPlayers]
		engineIDs[2] = ids[(dealer+3)%r.maxPlayers]
		engineRules.MaxPlayers = defaultMaxPlayers
		engineDealer = 0
	}
	engine := game.NewEngine(engineIDs, engineRules, engineDealer, now.UnixNano())
	engine.SetCircleCard(game.CircleCardAt(r.circleIndex))
	engine.SetDeclareTimeout(r.opts.DeclareTimeout)
	engine.SetClaimTimeout(r.opts.ClaimTimeout)
	engine.SetTurnTimeout(r.opts.TurnTimeout)
	// 测试房在发牌前注入后台配置的牌堆；无效配置回退随机发牌。
	dealPreset := ""
	if r.isTest {
		dealPreset = r.applyTestDeal(engine, dealer)
	}
	if err := engine.Start(); err != nil {
		r.round--
		r.status = StatusWaiting
		return err
	}
	r.engine = engine
	r.roundID = newRoundID()
	r.roundStartedAt = r.opts.Now()
	r.roundPersisted = false
	r.roundSettles = nil
	if r.round == 1 {
		// 新一场开始：场 ID 与开始时间在这里生成，上一场结算保留到此刻才清空。
		r.sessionID = newRoundID()
		r.sessionStartedAt = r.roundStartedAt
		r.sessionSettled = false
		r.lastSession = nil
	}
	r.recordRoundDeal(dealPreset)
	r.lastActionAt = r.opts.Now()
	r.log.Info("round started", "round", r.round, "dealer", r.nextDeal, "round_id", r.roundID)

	r.broadcastRoomState()
	r.broadcast(protocol.KindGame, &daerapi.RoomEvent{
		Body: &daerapi.RoomEvent_Start{Start: r.gameStartProto()},
	})
	r.broadcastGameState()
	r.syncMatchLocked()
	r.persist()
	return nil
}

func (r *Room) leaveLocked(userID string) error {
	m := r.members[userID]
	if m == nil {
		return ErrNotInRoom
	}
	if r.inSession() {
		// 匹配场允许行牌中退出：座位保留并转普通托管继续本场，
		// 本场结束前重新匹配可回到原座位；好友房仍禁止。
		if !r.isMatch {
			return ErrCannotLeaveDuringRound
		}
		now := r.opts.Now()
		m.left = true
		m.leftAt = now
		m.trusteeMode = ""
		m.trusteeAuto = true
		m.ready = false
		m.conn = nil
		m.offlineSince = now
		r.setReserveLocked(m)
		r.lastActionAt = now
		r.log.Info("player left match room, seat kept as trustee",
			"user_id", userID, "seat", m.seat)
		r.broadcastRoomState()
		r.syncMatchLocked()
		return nil
	}
	if userID == r.ownerID {
		r.dissolveLocked("dissolved")
		return nil
	}
	r.removeMemberLocked(userID)
	r.lastActionAt = r.opts.Now()
	if r.isMatch && r.realMemberCountLocked() == 0 {
		r.dissolveLocked("dissolved")
		return nil
	}
	// 真人离开后重新开始补位计时，避免空座无人补。
	r.scheduleBotFillLocked()
	r.broadcastRoomState()
	r.syncMatchLocked()
	return nil
}

// changeTableLocked 场结束后换桌：仅等待阶段且当前局为 0 时可离开当前牌桌。
// 先给请求者私发 reason=left 的关闭通知，再移除座位；匹配房由网关重新匹配。
func (r *Room) changeTableLocked(userID string) error {
	m := r.members[userID]
	if m == nil {
		return ErrNotInRoom
	}
	if r.status != StatusWaiting || r.round != 0 {
		return ErrCannotChangeTable
	}
	r.sendTo(m, protocol.KindRoom, &daerapi.RoomEvent{
		Body: &daerapi.RoomEvent_Closed{Closed: &daerapi.RoomClosed{
			RoomId: r.id,
			Reason: "left",
		}},
	})
	if userID == r.ownerID {
		r.dissolveLocked("dissolved")
		return nil
	}
	r.removeMemberLocked(userID)
	if r.realMemberCountLocked() == 0 {
		r.dissolveLocked("dissolved")
		return nil
	}
	r.lastActionAt = r.opts.Now()
	// 换桌离开后同样需要重新计时补位。
	r.scheduleBotFillLocked()
	r.broadcastRoomState()
	r.syncMatchLocked()
	return nil
}

func (r *Room) dissolve(userID string) error {
	if r.members[userID] == nil {
		return ErrNotInRoom
	}
	if r.isMatch {
		// 匹配房无房主，不支持任何玩家解散。
		return ErrNotOwner
	}
	if r.inSession() {
		if userID != r.ownerID {
			return ErrNotOwner
		}
		if r.onlineCount() <= 1 {
			r.dissolveLocked("dissolved")
			return nil
		}
		return ErrDissolveVoteRequired
	}
	if userID != r.ownerID {
		return ErrNotOwner
	}
	r.dissolveLocked("dissolved")
	return nil
}

// voteDissolve 处理牌局中的解散投票（行牌或局间）：agree=true 发起或同意，agree=false 拒绝。
func (r *Room) voteDissolve(userID string, agree bool) error {
	m := r.members[userID]
	if m == nil {
		return ErrNotInRoom
	}
	if r.isMatch {
		// 匹配房无房主，不支持解散投票。
		return ErrNotOwner
	}
	if !r.inSession() {
		return ErrRoomNotReady
	}
	now := r.opts.Now()
	if r.dissolveVote == nil && now.Before(r.voteCooldownUntil) {
		return ErrVoteCooldown
	}
	if !agree {
		if r.dissolveVote == nil {
			return ErrRoomNotReady
		}
		initiator := r.dissolveVote.initiatorSeat
		agreed := r.agreedSeatsLocked()
		r.dissolveVote = nil
		r.voteCooldownUntil = now.Add(dissolveVoteCooldown)
		r.broadcastRoomState()
		r.broadcastVoteResult(false, initiator, m.seat, agreed)
		return nil
	}

	// 只剩一个在线玩家：可以直接解散，不再进入投票。
	if r.onlineCount() <= 1 {
		initiator := m.seat
		if r.dissolveVote != nil {
			initiator = r.dissolveVote.initiatorSeat
		}
		agreed := r.agreedSeatsLocked()
		agreed = appendUniqueSeat(agreed, m.seat)
		r.dissolveVote = nil
		r.broadcastVoteResult(true, initiator, -1, agreed)
		r.dissolveLocked("voted")
		return nil
	}

	if r.dissolveVote == nil {
		r.dissolveVote = &dissolveVote{initiatorSeat: m.seat, agree: make(map[int]bool)}
	}
	r.dissolveVote.agree[m.seat] = true
	if r.allOnlineAgreedLocked() {
		initiator := r.dissolveVote.initiatorSeat
		agreed := r.agreedSeatsLocked()
		r.dissolveVote = nil
		r.broadcastVoteResult(true, initiator, -1, agreed)
		r.dissolveLocked("voted")
		return nil
	}
	r.lastActionAt = now
	r.broadcastRoomState()
	return nil
}

// voteKick 处理等待阶段的踢人投票：agree=true 发起或同意，agree=false 拒绝。
// 仅创建的房间可用；目标不能是房主或自己，且没有投票权；除目标外全员同意才踢出。
func (r *Room) voteKick(userID, targetUserID string, agree bool) error {
	m := r.members[userID]
	if m == nil {
		return ErrNotInRoom
	}
	// 匹配房与训练房不支持踢人。
	if r.isMatch || r.training {
		return ErrKickVoteUnavailable
	}
	// 行牌或局间一律禁止踢人。
	if r.status != StatusWaiting {
		return ErrKickVoteUnavailable
	}
	if !agree {
		if r.kickVote == nil {
			return ErrKickVoteUnavailable
		}
		if r.kickVote.targetUserID == userID {
			return ErrKickVoteUnavailable
		}
		initiator := r.kickVote.initiatorSeat
		targetSeat := r.kickVote.targetSeat
		targetID := r.kickVote.targetUserID
		agreed := r.kickAgreedSeatsLocked()
		r.kickVote = nil
		r.broadcastKickVoteResult(false, initiator, targetSeat, targetID, m.seat, agreed)
		r.broadcastRoomState()
		return nil
	}

	if targetUserID == "" && r.kickVote != nil {
		targetUserID = r.kickVote.targetUserID
	}
	if targetUserID == "" || targetUserID == userID {
		return ErrKickVoteUnavailable
	}
	if targetUserID == r.ownerID {
		return ErrCannotKickOwner
	}
	target := r.members[targetUserID]
	if target == nil {
		return ErrKickVoteUnavailable
	}
	// 除目标外至少还需要一名其他成员参与表决。
	if len(r.members) < r.maxPlayers {
		return ErrKickVoteUnavailable
	}
	if r.kickVote != nil && r.kickVote.targetUserID != targetUserID {
		return ErrKickVotePending
	}
	if r.kickVote == nil {
		r.kickVote = &kickVote{
			initiatorSeat: m.seat,
			targetSeat:    target.seat,
			targetUserID:  targetUserID,
			agree:         make(map[int]bool),
		}
	}
	r.kickVote.agree[m.seat] = true
	r.lastActionAt = r.opts.Now()
	if !r.allKickVotersAgreedLocked() {
		r.broadcastRoomState()
		return nil
	}

	initiator := r.kickVote.initiatorSeat
	targetSeat := r.kickVote.targetSeat
	agreed := r.kickAgreedSeatsLocked()
	r.kickVote = nil
	// 先广播结果与目标终态，再移除座位，确保被踢者能收到 room closed。
	r.broadcastKickVoteResult(true, initiator, targetSeat, targetUserID, -1, agreed)
	r.sendTo(target, protocol.KindRoom, &daerapi.RoomEvent{
		Body: &daerapi.RoomEvent_Closed{Closed: &daerapi.RoomClosed{
			RoomId: r.id,
			Reason: CloseReasonKicked,
		}},
	})
	r.kicked[targetUserID] = true
	r.removeMemberLocked(targetUserID)
	r.broadcastRoomState()
	r.syncMatchLocked()
	return nil
}

// kickAgreedSeatsLocked 返回本轮踢人投票中已同意的座位。
func (r *Room) kickAgreedSeatsLocked() []int {
	if r.kickVote == nil {
		return nil
	}
	seats := make([]int, 0, len(r.kickVote.agree))
	for seat, ok := range r.kickVote.agree {
		if ok {
			seats = append(seats, seat)
		}
	}
	sort.Ints(seats)
	return seats
}

// allKickVotersAgreedLocked 判断除目标外的所有成员是否都已同意。
func (r *Room) allKickVotersAgreedLocked() bool {
	if r.kickVote == nil {
		return false
	}
	voters := 0
	for _, m := range r.members {
		if m.userID == r.kickVote.targetUserID {
			continue
		}
		voters++
		if !r.kickVote.agree[m.seat] {
			return false
		}
	}
	return voters > 0
}

// broadcastKickVoteResult 广播一轮踢人投票的结果。
func (r *Room) broadcastKickVoteResult(passed bool, initiator, target int, targetUserID string, rejector int, agreed []int) {
	seats := make([]int32, 0, len(agreed))
	for _, seat := range agreed {
		seats = append(seats, int32(seat))
	}
	r.broadcast(protocol.KindRoom, &daerapi.RoomEvent{
		Body: &daerapi.RoomEvent_KickVoteResult{KickVoteResult: &daerapi.KickVoteResult{
			Passed:        passed,
			InitiatorSeat: int32(initiator),
			TargetSeat:    int32(target),
			TargetUserId:  targetUserID,
			RejectorSeat:  int32(rejector),
			AgreeSeats:    seats,
		}},
	})
}

// endForBanLocked 在被封禁玩家仍占用行牌/局间座位时终止整场。
// 等待阶段不解散房间，交由离线宽限移除座位，避免影响其他玩家继续等待。
func (r *Room) endForBanLocked(userID string) bool {
	if r.status != StatusPlaying && r.status != StatusBetweenRounds {
		return false
	}
	if _, ok := r.members[userID]; !ok {
		return false
	}
	r.log.Info("room ended for banned player",
		"room_id", r.id, "user_id", userID, "status", r.status)
	r.dissolveLocked(CloseReasonBanned)
	return true
}

func (r *Room) dissolveLocked(reason string) {
	if r.status == StatusDissolved {
		return
	}
	// 先结算当前场（不广播场结算事件，终态由 RoomClosed.summary 统一承载）。
	r.settleSessionLocked(reason, false)
	summary := r.buildSessionSummaryLocked(r.status)
	r.log.Info("room dissolved", "reason", reason)
	r.status = StatusDissolved
	r.dissolveVote = nil
	r.kickVote = nil
	r.voteCooldownUntil = time.Time{}
	r.broadcastRoomState()
	r.broadcast(protocol.KindRoom, &daerapi.RoomEvent{
		Body: &daerapi.RoomEvent_Closed{Closed: &daerapi.RoomClosed{
			RoomId:  r.id,
			Reason:  reason,
			Summary: summary,
		}},
	})
	r.saveAbortedRoundHistory()
	r.removeMatchLocked()
	// 房间解散时归还全部机器人租约，避免池内账号被长期占用。
	botIDs := make([]string, 0)
	for _, m := range r.members {
		if m.isBot {
			botIDs = append(botIDs, m.userID)
		}
	}
	if len(botIDs) > 0 && r.opts.Bots != nil {
		r.opts.Bots.Release(r.id, botIDs)
	}
	for _, m := range r.members {
		if !m.isBot {
			r.clearReserveLocked(m.userID)
		}
		m.conn = nil
	}
	r.members = make(map[string]*member)
	r.engine = nil
	r.persistTombstone()
	if r.opts.OnRoomRemoved != nil {
		r.opts.OnRoomRemoved(r.id)
	}
	r.stopping = true
}

// disconnect 在连接断开时保留成员关系：未开局宽限期后移出房间，行牌中转托管。
// connID 用于区分同一登录会话的多条连接：只有当前连接断开才影响成员状态。
func (r *Room) disconnect(userID, sessionID, connID string) {
	if connID == "" {
		connID = sessionID
	}
	_ = r.do(func() {
		m := r.members[userID]
		if m == nil {
			return
		}
		current := m.connID
		if current == "" {
			current = m.sessionID
		}
		if connID != "" && current != "" && current != connID {
			// 已被新连接顶替，旧连接断开不影响。
			return
		}
		now := r.opts.Now()
		m.conn = nil
		m.ready = false
		if m.offlineSince.IsZero() {
			m.offlineSince = now
		}
		// 匹配房行牌中断线立即转服务器普通托管，普通房间仍走 OfflineGrace。
		if r.isMatch && r.inSession() {
			m.trusteeAuto = true
		}
		r.broadcastRoomState()
		r.syncMatchLocked()
		if r.dissolveVote != nil {
			r.evaluateDissolveVoteLocked(now)
		}
	})
}

func (r *Room) onlineCount() int {
	online := 0
	for _, m := range r.members {
		if m.conn != nil {
			online++
		}
	}
	return online
}

// inSession 表示一场牌局已经开打（行牌中或局间），此时禁止自由退出与房主单方解散。
func (r *Room) inSession() bool {
	return r.status == StatusPlaying || r.status == StatusBetweenRounds
}

func (r *Room) agreedSeatsLocked() []int {
	if r.dissolveVote == nil {
		return nil
	}
	seats := make([]int, 0, len(r.dissolveVote.agree))
	for seat, ok := range r.dissolveVote.agree {
		if ok {
			seats = append(seats, seat)
		}
	}
	sort.Ints(seats)
	return seats
}

func (r *Room) allOnlineAgreedLocked() bool {
	if r.dissolveVote == nil {
		return false
	}
	online := 0
	for _, m := range r.members {
		if m.conn == nil {
			continue
		}
		online++
		if !r.dissolveVote.agree[m.seat] {
			return false
		}
	}
	return online > 0
}

// evaluateDissolveVoteLocked 在在线成员变化后重新判断投票是否已经满足。
func (r *Room) evaluateDissolveVoteLocked(now time.Time) {
	if !r.inSession() || r.dissolveVote == nil {
		return
	}
	if !r.allOnlineAgreedLocked() {
		return
	}
	initiator := r.dissolveVote.initiatorSeat
	agreed := r.agreedSeatsLocked()
	r.dissolveVote = nil
	r.broadcastVoteResult(true, initiator, -1, agreed)
	r.lastActionAt = now
	r.dissolveLocked("voted")
}

func (r *Room) broadcastVoteResult(passed bool, initiator, rejector int, agreed []int) {
	seats := make([]int32, 0, len(agreed))
	for _, seat := range agreed {
		seats = append(seats, int32(seat))
	}
	r.broadcast(protocol.KindRoom, &daerapi.RoomEvent{
		Body: &daerapi.RoomEvent_VoteResult{VoteResult: &daerapi.DissolveVoteResult{
			Passed:        passed,
			InitiatorSeat: int32(initiator),
			RejectorSeat:  int32(rejector),
			AgreeSeats:    seats,
		}},
	})
}

// removeMemberLocked 统一处理成员离开：清理位置关系、ACK、投票记录和外部映射。
func (r *Room) removeMemberLocked(userID string) {
	m := r.members[userID]
	if m == nil {
		return
	}
	delete(r.members, userID)
	delete(r.acks, m.seat)
	// 清理该玩家在本匹配房的座位预留；其他房间的预留不受影响。
	if !m.isBot {
		r.clearReserveLocked(userID)
	}
	pairs := r.locationPairs[:0]
	for _, pair := range r.locationPairs {
		if pair.a != userID && pair.b != userID {
			pairs = append(pairs, pair)
		}
	}
	r.locationPairs = pairs
	if r.dissolveVote != nil {
		delete(r.dissolveVote.agree, m.seat)
	}
	// 成员离开后踢人投票作废，避免剩余玩家替离开者表态。
	if r.kickVote != nil {
		r.kickVote = nil
	}
	r.dirty = true
	if m.isBot {
		// 机器人离开房间立即归还租约，供其他房间复用。
		if r.opts.Bots != nil {
			r.opts.Bots.Release(r.id, []string{userID})
		}
	} else {
		r.log.Info("player removed", "user_id", userID, "seat", m.seat, "status", r.status)
	}
	if !m.isBot && r.opts.OnMemberRemoved != nil {
		r.opts.OnMemberRemoved(userID, r.id)
	}
}

// buildSessionSummaryLocked 在清空成员前生成本场战绩。
func (r *Room) buildSessionSummaryLocked(prevStatus string) *daerapi.SessionSummary {
	completed, aborted := r.sessionProgressLocked(prevStatus)
	members := r.membersBySeat()
	scores := make([]*daerapi.PlayerScore, 0, len(members))
	for _, m := range members {
		delta := 0
		if m.seat >= 0 && m.seat < len(r.totalDeltas) {
			delta = r.totalDeltas[m.seat]
		}
		scores = append(scores, &daerapi.PlayerScore{
			Seat:     int32(m.seat),
			UserId:   m.userID,
			Nickname: m.nickname,
			Delta:    int32(delta),
		})
	}
	return &daerapi.SessionSummary{
		CompletedRounds: int32(completed),
		TotalRounds:     int32(r.rounds),
		Scores:          scores,
		Aborted:         aborted,
		SessionId:       r.sessionID,
	}
}

// sessionProgressLocked 返回本场已结算局数与是否中断；行牌中当前局未结算则不计入。
func (r *Room) sessionProgressLocked(status string) (int, bool) {
	switch status {
	case StatusPlaying:
		if r.roundSettled {
			return r.round, false
		}
		completed := r.round - 1
		if completed < 0 {
			completed = 0
		}
		return completed, true
	case StatusWaiting:
		return 0, false
	default:
		return r.round, false
	}
}

// settleSessionLocked 在场结束或终止时生成场结算：广播（可选）、保留最近一场并异步落库。
// 同一场只处理一次；本场尚未开始（sessionID 为空）时直接返回。
func (r *Room) settleSessionLocked(endReason string, broadcast bool) {
	if r.sessionSettled || r.sessionID == "" {
		return
	}
	completed, aborted := r.sessionProgressLocked(r.status)
	if endReason == "completed" {
		aborted = false
	}
	if endReason == "insufficient_players" {
		aborted = true
	}
	finishedAt := r.opts.Now()
	result := &daerapi.SessionResult{
		RoomId:          r.id,
		SessionId:       r.sessionID,
		CompletedRounds: int32(completed),
		TotalRounds:     int32(r.rounds),
		Aborted:         aborted,
		EndReason:       endReason,
		StartedAt:       r.sessionStartedAt.Unix(),
		FinishedAt:      finishedAt.Unix(),
		Ranks:           r.sessionRanksLocked(),
		ProtocolVersion: daerapi.ProtocolVersion,
	}
	for _, m := range r.membersBySeat() {
		delta := 0
		if m.seat >= 0 && m.seat < len(r.totalDeltas) {
			delta = r.totalDeltas[m.seat]
		}
		result.Scores = append(result.Scores, &daerapi.PlayerScore{
			Seat: int32(m.seat), UserId: m.userID, Nickname: m.nickname, Delta: int32(delta),
		})
	}
	r.sessionSettled = true
	r.lastSession = result
	r.log.Info("session settled", "session_id", r.sessionID, "reason", endReason,
		"completed", completed, "aborted", aborted)
	if broadcast {
		r.broadcast(protocol.KindRoom, &daerapi.RoomEvent{
			Body: &daerapi.RoomEvent_SessionResult{SessionResult: result},
		})
	}
	r.saveSessionHistory(result)
	r.dirty = true
}

// sessionRanksLocked 按本场累计净得分计算名次（1 起，并列同名次），下标为座位号。
func (r *Room) sessionRanksLocked() []int32 {
	ranks := make([]int32, len(r.totalDeltas))
	type entry struct {
		seat  int
		delta int
	}
	entries := make([]entry, 0, len(r.members))
	for _, m := range r.membersBySeat() {
		delta := 0
		if m.seat >= 0 && m.seat < len(r.totalDeltas) {
			delta = r.totalDeltas[m.seat]
		}
		entries = append(entries, entry{seat: m.seat, delta: delta})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].delta == entries[j].delta {
			return entries[i].seat < entries[j].seat
		}
		return entries[i].delta > entries[j].delta
	})
	rank, prev := 0, 0
	for i, e := range entries {
		if i == 0 || e.delta != prev {
			rank = i + 1
			prev = e.delta
		}
		if e.seat >= 0 && e.seat < len(ranks) {
			ranks[e.seat] = int32(rank)
		}
	}
	return ranks
}

// resetOfflineTimersLocked 在房间状态切换时重置离线宽限，避免上一阶段的计时直接生效。
func (r *Room) resetOfflineTimersLocked(now time.Time) {
	for _, m := range r.members {
		if m.isBot {
			continue
		}
		m.trusteeAuto = false
		if m.conn == nil {
			m.offlineSince = now
			if r.isMatch && r.inSession() {
				m.trusteeAuto = true
			}
		}
	}
}

func appendUniqueSeat(seats []int, seat int) []int {
	for _, s := range seats {
		if s == seat {
			return seats
		}
	}
	return append(seats, seat)
}

func (r *Room) locationConfirm(userID string) error {
	m := r.members[userID]
	if m == nil {
		return ErrNotInRoom
	}
	m.confirmed = true
	r.lastActionAt = r.opts.Now()
	r.broadcastRoomState()
	return nil
}

// --- 计时 -------------------------------------------------------------------

func (r *Room) tick() {
	if r.status == StatusDissolved {
		return
	}
	now := r.opts.Now()
	r.handleMemberOffline(now)
	if r.status == StatusDissolved {
		return
	}
	r.fillBotsLocked(now)
	if r.status == StatusDissolved {
		return
	}
	r.applyBotActions(now)
	if r.status == StatusDissolved {
		return
	}
	r.applyTrusteeActions(now)
	if r.status == StatusDissolved {
		return
	}
	if r.engine != nil {
		changed := false
		switch r.engine.Phase() {
		case game.PhaseDeclaring:
			changed = r.engine.ExpireDeclare(now)
		case game.PhaseDealerBao:
			changed = r.engine.ExpireDealerBao(now)
		case game.PhaseClaiming:
			changed = r.engine.ExpireClaims(now)
		case game.PhasePlaying:
			changed = r.engine.ExpireTurn(now)
		}
		if changed {
			r.lastActionAt = now
			r.afterGameAction()
		}
	}
	if r.status == StatusDissolved {
		return
	}
	r.checkOffline(now)
	if r.status == StatusDissolved {
		return
	}
	r.checkInactivity()
	if r.status == StatusDissolved {
		return
	}
	r.checkMatchWaitDeadline(now)
	if r.status == StatusDissolved {
		return
	}
	// 匹配房定期刷新池内摘要，进程退出后条目会按 expires_at 过期。
	if r.isMatch && (r.lastMatchSync.IsZero() || now.Sub(r.lastMatchSync) >= matchMetaHeartbeat) {
		r.syncMatchLocked()
	}
	// 定期快照，把崩溃窗口限制在一个快照间隔内；无变化的空闲房跳过写放大。
	if r.store != nil && r.dirty && now.Sub(r.lastPersistAt) >= r.persistEvery {
		r.persist()
	}
}

// handleMemberOffline 处理单个成员的离线宽限期：
// 未开局移出房间，行牌中转为托管；房主被移出时直接解散。
func (r *Room) handleMemberOffline(now time.Time) {
	if r.status == StatusDissolved {
		return
	}
	if !r.recoveringUntil.IsZero() {
		if now.Before(r.recoveringUntil) {
			return
		}
		// 恢复宽限结束，仍离线的成员从当前时间重新计时。
		for _, m := range r.members {
			if m.conn == nil && !m.isBot {
				m.offlineSince = now
			}
		}
		r.recoveringUntil = time.Time{}
	}
	changed := false
	remove := make([]*member, 0)
	for _, m := range r.membersBySeat() {
		// 机器人没有连接但始终在线，不参与掉线与托管判定。
		if m.isBot {
			continue
		}
		// 已主动退出匹配场的成员由普通托管代打，不再按掉线宽限处理。
		if m.left {
			continue
		}
		if m.conn != nil {
			if !m.offlineSince.IsZero() {
				m.offlineSince = time.Time{}
				changed = true
			}
			if m.trusteeAuto {
				m.trusteeAuto = false
				changed = true
			}
			continue
		}
		if m.offlineSince.IsZero() {
			m.offlineSince = now
			changed = true
			continue
		}
		if now.Sub(m.offlineSince) < r.offlineGrace() {
			continue
		}
		if r.inSession() {
			if !m.trusteeAuto {
				m.trusteeAuto = true
				changed = true
			}
			continue
		}
		remove = append(remove, m)
	}

	if len(remove) == 0 {
		if changed {
			r.broadcastRoomState()
			r.syncMatchLocked()
		}
		return
	}
	for _, m := range remove {
		if m.userID == r.ownerID {
			r.dissolveLocked("owner_offline")
			return
		}
	}
	for _, m := range remove {
		r.removeMemberLocked(m.userID)
	}
	if r.isMatch && r.realMemberCountLocked() == 0 {
		r.dissolveLocked("timeout")
		return
	}
	// 掉线宽限到期移除成员后重新补位，保持匹配房满员。
	r.scheduleBotFillLocked()
	r.broadcastRoomState()
	r.syncMatchLocked()
}

// offlineGrace 返回当前阶段的掉线转托管宽限：响应/声明窗口更短，避免全员陪等。
func (r *Room) offlineGrace() time.Duration {
	if r.engine != nil && r.inSession() {
		switch r.engine.Phase() {
		case game.PhaseDeclaring, game.PhaseDealerBao, game.PhaseClaiming:
			if r.opts.OfflineGrace > responseTrusteeGrace {
				return responseTrusteeGrace
			}
		}
	}
	return r.opts.OfflineGrace
}

// applyTrusteeActions 让掉线托管玩家立即完成当前应执行的操作。
func (r *Room) applyTrusteeActions(now time.Time) {
	if r.status != StatusPlaying || r.engine == nil {
		return
	}
	for _, m := range r.membersBySeat() {
		if m.isBot || !m.trusteeActive() {
			continue
		}
		// 四人轮庄房轮空座位本局不上桌，不参与托管动作。
		engineSeat := r.engineSeatOf(m.seat)
		if engineSeat < 0 {
			m.trusteeActAt = time.Time{}
			continue
		}
		// 未轮到该座位时重置计时；轮到后先等一个思考延迟，避免一拍到底。
		if !r.engine.NeedsAction(engineSeat) {
			m.trusteeActAt = time.Time{}
			continue
		}
		if m.trusteeActAt.IsZero() {
			m.trusteeActAt = now.Add(r.trusteeActDelay())
			continue
		}
		if now.Before(m.trusteeActAt) {
			continue
		}
		m.trusteeActAt = time.Time{}
		var acted bool
		switch {
		case r.engine.Phase() == game.PhasePlaying:
			if m.trusteeKind() == trusteeModeSmart {
				acted = r.smartTrusteeAct(m.seat)
			} else {
				acted = r.engine.TrusteeAct(engineSeat)
			}
		case m.trusteeAuto:
			// 掉线兜底：响应/声明窗口只执行必碰/必招或必做声明，不自动胡、不主动吃。
			acted = r.engine.Abandon(engineSeat)
		case m.trusteeKind() == trusteeModeSmart:
			acted = r.smartTrusteeAct(m.seat)
		default:
			acted = r.engine.TrusteeAct(engineSeat)
		}
		if !acted {
			continue
		}
		r.lastActionAt = now
		r.afterGameAction()
		if r.status != StatusPlaying {
			return
		}
	}
}

// trusteeActDelay 返回托管玩家本次操作的思考延迟。
func (r *Room) trusteeActDelay() time.Duration {
	span := trusteeActMax - trusteeActMin
	if span <= 0 {
		return trusteeActMin
	}
	return trusteeActMin + time.Duration(rand.Int63n(int64(span)))
}

// smartTrusteeAct 按服务端推荐执行托管动作；推荐动作失败时回退普通托管。
// 入参为房间座位，四人房内部换算成引擎座位，轮空座位直接跳过。
func (r *Room) smartTrusteeAct(roomSeat int) bool {
	seat := r.engineSeatOf(roomSeat)
	if seat < 0 {
		return false
	}
	rec := r.engine.RecommendationFor(seat)
	if rec == nil {
		return r.engine.TrusteeAct(seat)
	}
	var err error
	switch rec.Action {
	case game.RecommendDiscard:
		err = r.engine.Discard(seat, rec.Card)
	case game.RecommendSelfDrawWin:
		err = r.engine.SelfDrawWin(seat)
	case game.RecommendDeclareQuad:
		err = r.engine.DeclareQuad(seat, rec.Card)
	case game.RecommendClaimHu:
		err = r.engine.ClaimHu(seat)
	case game.RecommendClaimZhao:
		err = r.engine.ClaimZhao(seat)
	case game.RecommendClaimPeng:
		err = r.engine.ClaimPeng(seat)
	case game.RecommendClaimChi:
		if len(rec.Cards) != 2 {
			return r.engine.TrusteeAct(seat)
		}
		err = r.engine.ClaimChiWithCompare(seat, [2]game.Card{rec.Cards[0], rec.Cards[1]}, rec.CompareCards)
	case game.RecommendPass:
		err = r.engine.Pass(seat)
	case game.RecommendDeclareBao:
		err = r.engine.DeclareBao(seat)
	default:
		return r.engine.TrusteeAct(seat)
	}
	if err != nil {
		return r.engine.TrusteeAct(seat)
	}
	return true
}

func (r *Room) checkInactivity() {
	if !r.lastActionAt.IsZero() && r.opts.Now().Sub(r.lastActionAt) >= inactivityTimeout {
		r.dissolveLocked("timeout")
	}
}

// checkMatchWaitDeadline 在匹配场结算后的等待期到点或真人全部离开时回收房间。
func (r *Room) checkMatchWaitDeadline(now time.Time) {
	if !r.isMatch || r.status != StatusWaiting {
		return
	}
	if !r.waitDeadline.IsZero() && !now.Before(r.waitDeadline) {
		r.log.Info("match room wait deadline reached, dissolving")
		r.dissolveLocked("timeout")
		return
	}
	if r.realMemberCountLocked() == 0 {
		r.dissolveLocked("timeout")
	}
}

// checkOffline 在全员掉线超过保留时长后解散房间。
// 等待、局间与行牌阶段都保留 OfflineTimeout，供玩家重连恢复。
func (r *Room) checkOffline(now time.Time) {
	online := 0
	for _, m := range r.members {
		if m.conn != nil {
			online++
		}
	}
	if online > 0 {
		r.offlineSince = time.Time{}
		return
	}
	if r.offlineSince.IsZero() {
		r.offlineSince = now
		return
	}
	if now.Sub(r.offlineSince) >= r.opts.OfflineTimeout {
		r.log.Info("room dissolved after all members stayed offline", "offline_for", now.Sub(r.offlineSince))
		r.dissolveLocked("timeout")
	}
}

// --- 行牌 -------------------------------------------------------------------

func (r *Room) game(userID string, cmd *daerapi.GameCmd) error {
	m := r.members[userID]
	if m == nil {
		return ErrNotInRoom
	}
	// 预设语音不改变牌局状态，任何阶段都可以广播。
	if voice := cmd.GetVoice(); voice != nil {
		r.broadcastVoice(m, voice)
		return nil
	}
	if r.engine == nil || r.status != StatusPlaying {
		return ErrRoomStarted
	}
	if err := r.applyGameCmd(m, cmd); err != nil {
		return err
	}
	r.lastActionAt = r.opts.Now()
	r.afterGameAction()
	return nil
}

func (r *Room) applyGameCmd(m *member, cmd *daerapi.GameCmd) error {
	seat := r.engineSeatOf(m.seat)
	if seat < 0 {
		// 四人轮庄房的轮空玩家不参与本局行牌。
		return ErrUnsupported
	}
	switch body := cmd.Body.(type) {
	case *daerapi.GameCmd_Discard:
		return r.engine.Discard(seat, protoconv.CardFromProto(body.Discard.GetCard()))
	case *daerapi.GameCmd_SelfDrawWin:
		return r.engine.SelfDrawWin(seat)
	case *daerapi.GameCmd_DeclareQuad:
		return r.engine.DeclareQuad(seat, protoconv.CardFromProto(body.DeclareQuad.GetCard()))
	case *daerapi.GameCmd_ClaimHu:
		return r.engine.ClaimHu(seat)
	case *daerapi.GameCmd_ClaimPeng:
		return r.engine.ClaimPeng(seat)
	case *daerapi.GameCmd_ClaimChi:
		cards := body.ClaimChi.GetCards()
		if len(cards) != 2 {
			return ErrUnsupported
		}
		compare := make([]game.Card, 0, len(body.ClaimChi.GetCompareCards()))
		for _, card := range body.ClaimChi.GetCompareCards() {
			compare = append(compare, protoconv.CardFromProto(card))
		}
		return r.engine.ClaimChiWithCompare(seat, [2]game.Card{
			protoconv.CardFromProto(cards[0]),
			protoconv.CardFromProto(cards[1]),
		}, compare)
	case *daerapi.GameCmd_ClaimZhao:
		return r.engine.ClaimZhao(seat)
	case *daerapi.GameCmd_Pass:
		return r.engine.Pass(seat)
	case *daerapi.GameCmd_DeclareBao:
		return r.engine.DeclareBao(seat)
	default:
		return ErrUnsupported
	}
}

// afterGameAction 广播最新牌局状态，并在本局结束时广播结算。
func (r *Room) afterGameAction() {
	if r.engine == nil {
		return
	}
	r.broadcastGameState()

	res := r.engine.Result()
	finished := r.engine.Phase() == game.PhaseFinished
	if res != nil && res.Seq > r.lastResult {
		// 四人房把引擎座位视角的结算换算成房间座位视角；兴文再并入醒家得分，泸州轮空座位为 0。
		view := r.resultView(res)
		r.lastResult = res.Seq
		r.recordRoundSettle(view)
		if finished && !r.roundSettled {
			r.roundSettled = true
			accumulateDeltas(r.totalDeltas, view.TotalDeltas)
		}
		r.finalRound = finished && !r.canContinue()
		r.broadcast(protocol.KindGame, &daerapi.RoomEvent{
			Body: &daerapi.RoomEvent_Result{Result: r.gameResultProto(view)},
		})
		if finished && !r.roundPersisted {
			r.roundPersisted = true
			r.saveRoundHistory(view)
		}
	}
	if finished {
		r.finishRound()
	}
}

// advanceCircle 在庄家移动且回到本圈起始庄时切到下一张圈牌；连庄不换圈。
func (r *Room) advanceCircle(prevDealer, nextDealer int) {
	if nextDealer != prevDealer && nextDealer == r.circleStartDeal {
		r.circleIndex = (r.circleIndex + 1) % len(game.CircleCards)
	}
}

func (r *Room) finishRound() {
	res := r.engine.Result()
	if res != nil {
		// 四人房换庄与三人房一致：庄家胡牌/荒庄下叫连庄，闲家胡牌/荒庄未下叫顺移下家。
		nextDealer := res.NextDealerSeat
		if r.fourPlayerRoom() {
			nextDealer = r.roomSeatOf(nextDealer)
		}
		r.advanceCircle(r.roundDealer, nextDealer)
		r.nextDeal = nextDealer
	}
	r.dissolveVote = nil
	r.log.Info("round finished",
		"round", r.round, "round_id", r.roundID, "continued", r.canContinue())
	if !r.canContinue() {
		// 本场已打完（或人数不足）：先广播场结算，再留在原房间回到准备阶段；
		// 所有人重新准备后直接开始下一场，无需退出大厅重新建房。
		endReason := "completed"
		if r.round < r.rounds {
			endReason = "insufficient_players"
		}
		r.settleSessionLocked(endReason, true)
		if r.isMatch {
			// 匹配房一场结束后机器人退出，真人留在房内等待下一场。
			r.removeBotsLocked()
			// 已主动退出的成员本场结束即释放座位与预留，不再保留。
			r.removeLeftMembersLocked()
		}
		r.resetSession()
		// 训练房机器人跨场次常驻，场结算后立即重新准备。
		r.readyBotsLocked()
		if r.isMatch {
			if r.realMemberCountLocked() == 0 {
				r.dissolveLocked("timeout")
				return
			}
			r.scheduleBotFillLocked()
		}
	} else {
		r.status = StatusBetweenRounds
		for _, m := range r.members {
			m.ready = false
			m.botActAt = time.Time{}
		}
		r.readyBotsLocked()
		r.lastActionAt = r.opts.Now()
		r.resetOfflineTimersLocked(r.lastActionAt)
	}
	r.broadcastRoomState()
	r.syncMatchLocked()
	r.persist()
}

// removeLeftMembersLocked 在匹配场结算后清理已主动退出的成员并释放座位预留。
func (r *Room) removeLeftMembersLocked() {
	for _, m := range r.membersBySeat() {
		if m.left {
			r.removeMemberLocked(m.userID)
		}
	}
}

// resetSession 清空本场局数与累计分，回到等待阶段，可再开一场。
func (r *Room) resetSession() {
	r.round = 0
	r.nextDeal = 0
	r.roundDealer = 0
	r.circleIndex = 0
	r.circleStartDeal = 0
	r.finalRound = false
	r.roundSettled = false
	r.lastResult = 0
	r.sessionID = ""
	r.sessionStartedAt = time.Time{}
	r.sessionSettled = false
	for seat := range r.totalDeltas {
		r.totalDeltas[seat] = 0
	}
	for _, m := range r.members {
		m.ready = false
	}
	r.engine = nil
	r.roundID = ""
	r.roundStartedAt = time.Time{}
	r.roundPersisted = false
	r.roundSettles = nil
	r.dissolveVote = nil
	r.voteCooldownUntil = time.Time{}
	r.status = StatusWaiting
	now := r.opts.Now()
	r.lastActionAt = now
	// 匹配场结算后保留房间等待玩家选择继续/换桌/退出，最长 5 分钟。
	if r.isMatch {
		r.waitDeadline = now.Add(matchWaitTimeout)
	} else {
		r.waitDeadline = time.Time{}
	}
	r.resetOfflineTimersLocked(now)
}

func (r *Room) canContinue() bool {
	return r.round < r.rounds && len(r.members) >= r.maxPlayers
}

func (r *Room) allReady() bool {
	if len(r.members) < r.maxPlayers {
		return false
	}
	for _, m := range r.members {
		// 机器人没有连接但始终视为在线，只需检查准备状态。
		if !m.ready || (m.conn == nil && !m.isBot) {
			return false
		}
	}
	return true
}

func (r *Room) nextSeat() int {
	used := make(map[int]bool, len(r.members))
	for _, m := range r.members {
		used[m.seat] = true
	}
	for seat := 0; seat < r.maxPlayers; seat++ {
		if !used[seat] {
			return seat
		}
	}
	return -1
}

func (r *Room) userIDsBySeat() []string {
	ids := make([]string, r.maxPlayers)
	for _, m := range r.members {
		if m.seat >= 0 && m.seat < len(ids) {
			ids[m.seat] = m.userID
		}
	}
	return ids
}

// fourPlayerRoom 报告是否为四人轮庄房：每局庄家、下家、上家上桌，庄家对家轮空。
func (r *Room) fourPlayerRoom() bool { return r.maxPlayers == 4 }

// engineSeatOf 把房间座位换算成引擎座位；四人房的轮空座位（庄家对家）返回 -1。
// 四人房引擎仍按三人行牌：引擎座位 0/1/2 依次对应庄家、下家、上家。
func (r *Room) engineSeatOf(roomSeat int) int {
	if !r.fourPlayerRoom() {
		return roomSeat
	}
	if roomSeat < 0 || roomSeat >= r.maxPlayers {
		return -1
	}
	switch (roomSeat - r.roundDealer + r.maxPlayers) % r.maxPlayers {
	case 0:
		return 0
	case 1:
		return 1
	case 2:
		// 庄家对家轮空。
		return -1
	default:
		return 2
	}
}

// roomSeatOf 把引擎座位换算回房间座位；非四人房原样返回，负值保持 -1。
func (r *Room) roomSeatOf(engineSeat int) int {
	if !r.fourPlayerRoom() {
		return engineSeat
	}
	switch engineSeat {
	case 0:
		return r.roundDealer % r.maxPlayers
	case 1:
		return (r.roundDealer + 1) % r.maxPlayers
	case 2:
		return (r.roundDealer + 3) % r.maxPlayers
	default:
		return -1
	}
}

// --- 语音 -------------------------------------------------------------------

var voicePresets = map[int32]string{
	1: "快点吧，我等到花儿都谢了",
	2: "不好意思，我又胡了",
	3: "你的牌打得也太好了吧",
	4: "大家不要走，决战到天亮",
	5: "手气真差，一张好牌都没有",
	6: "碰！",
	7: "胡了！",
	8: "老板，给点力啊",
}

func (r *Room) broadcastVoice(m *member, req *daerapi.VoiceRequest) {
	nickname := m.nickname
	if nickname == "" {
		nickname = m.userID
	}
	// 录音语音：voice_key 由 /api/v1/rpc/voice_upload 生成，播放地址带时效签名。
	if key := req.GetVoiceKey(); key != "" {
		url := ""
		if r.opts.VoiceURL != nil {
			url = r.opts.VoiceURL(key)
		}
		r.broadcast(protocol.KindGame, &daerapi.RoomEvent{
			Body: &daerapi.RoomEvent_Voice{Voice: &daerapi.VoiceEvent{
				Seat:       int32(m.seat),
				UserId:     m.userID,
				Nickname:   nickname,
				VoiceKey:   key,
				DurationMs: req.GetDurationMs(),
				Url:        url,
			}},
		})
		return
	}

	text, ok := voicePresets[req.GetVoiceId()]
	if !ok {
		return
	}
	r.broadcast(protocol.KindGame, &daerapi.RoomEvent{
		Body: &daerapi.RoomEvent_Voice{Voice: &daerapi.VoiceEvent{
			Seat:     int32(m.seat),
			UserId:   m.userID,
			Nickname: nickname,
			VoiceId:  req.GetVoiceId(),
			Text:     text,
		}},
	})
}
