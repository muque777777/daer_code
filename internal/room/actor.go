package room

import (
	"context"
	"log/slog"
	"runtime/debug"
	"sort"
	"sync"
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
	minPlayersToStart = 3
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
	// OnRoomRemoved 在房间解散或快照被丢弃后回调，用于清理集群元数据。
	OnRoomRemoved func(roomID string)
	// History 负责把每局结算与行牌记录落库；为空时关闭历史写入。
	History HistoryStore
	// Alert 用于房间 actor panic 等需要人工介入的事件；nil 时只写日志。
	Alert *alert.Notifier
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
	if o.TickInterval <= 0 {
		o.TickInterval = 200 * time.Millisecond
	}
	if o.DeclareTimeout <= 0 {
		o.DeclareTimeout = 15 * time.Second
	}
	if o.ClaimTimeout <= 0 {
		o.ClaimTimeout = 30 * time.Second
	}
	if o.TurnTimeout <= 0 {
		o.TurnTimeout = 30 * time.Second
	}
	if o.OfflineTimeout <= 0 {
		o.OfflineTimeout = 5 * time.Minute
	}
	if o.SnapshotInterval <= 0 {
		o.SnapshotInterval = 2 * time.Second
	}
	if o.ReplayBufferSize <= 0 {
		o.ReplayBufferSize = defaultReplayBufferSize
	}
}

type member struct {
	userID    string
	sessionID string
	nickname  string
	seat      int
	ready     bool
	conn      Conn
	// 位置相近校验：located 表示上报了合法坐标；confirmed 表示已接受当前冲突集合。
	lat        float64
	lng        float64
	located    bool
	confirmed  bool
	locationAt time.Time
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

	totalDeltas  []int
	roundSettled bool
	finalRound   bool
	lastResult   int
	roundID      string

	history        HistoryStore
	roundStartedAt time.Time
	roundPersisted bool

	lastActionAt time.Time
	// offlineSince 记录全员掉线的起始时间；为 0 表示仍有在线成员。
	offlineSince time.Time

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

	cmds     chan func()
	quit     chan struct{}
	stopOnce sync.Once
	stopping bool
	onStop   func(roomID string)

	opts Options
	log  *slog.Logger
}

func newRoom(id string, owner Conn, req *daerapi.CreateRoomRequest, rules game.RuleConfig, opts Options) *Room {
	gameMode := req.GetGameMode()
	if gameMode == "" {
		gameMode = "classic"
	}
	rounds := int(req.GetRounds())
	if rounds <= 0 {
		rounds = 1
	}

	now := opts.Now()
	r := &Room{
		id:             id,
		ownerID:        owner.UserID(),
		gameMode:       gameMode,
		competitionID:  req.GetCompetitionId(),
		rules:          rules,
		rounds:         rounds,
		maxPlayers:     defaultMaxPlayers,
		status:         StatusWaiting,
		members:        make(map[string]*member),
		totalDeltas:    make([]int, defaultMaxPlayers),
		lastActionAt:   now,
		store:          opts.Snapshots,
		persistEvery:   opts.SnapshotInterval,
		lastPersistAt:  now,
		dirty:          true,
		replayLimit:    opts.ReplayBufferSize,
		acks:           make(map[int]uint32),
		dedup:          make(map[string]time.Time),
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
		nickname:  connNickname(owner),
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
		snap := r.engine.WithSeat(base, m.seat)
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

func (r *Room) joinLocked(conn Conn, lat, lng float64) error {
	userID := conn.UserID()
	if m, ok := r.members[userID]; ok {
		// 同一玩家重连：替换连接并补发全量快照。
		m.conn = conn
		m.sessionID = conn.SessionID()
		m.nickname = connNickname(conn)
		r.lastActionAt = r.opts.Now()
		if r.applyLocationLocked(m, lat, lng) {
			r.refreshLocationLocked(true)
		}
		r.broadcastRoomState()
		r.sendSnapshot(m)
		r.log.Debug("player reconnected",
			"user_id", userID, "seat", m.seat, "session_id", conn.SessionID())
		return nil
	}
	if r.status == StatusDissolved {
		return ErrRoomDissolved
	}
	if r.status != StatusWaiting && r.status != StatusBetweenRounds {
		return ErrRoomStarted
	}
	if len(r.members) >= r.maxPlayers {
		return ErrRoomFull
	}
	seat := r.nextSeat()
	if seat < 0 {
		return ErrRoomFull
	}
	m := &member{userID: userID, sessionID: conn.SessionID(), nickname: connNickname(conn), seat: seat, conn: conn, confirmed: true}
	r.members[userID] = m
	r.log.Info("player joined",
		"user_id", userID, "seat", seat, "session_id", conn.SessionID())
	if r.ownerID == "" {
		r.ownerID = userID
	}
	r.lastActionAt = r.opts.Now()
	joined := false
	if r.applyLocationLocked(m, lat, lng) {
		joined = r.refreshLocationLocked(true)
	}
	r.broadcastRoomState()
	r.sendSnapshot(m)
	if joined {
		r.broadcastLocationConflict()
	}
	return nil
}

// applyLocationLocked 记录玩家坐标；非法坐标或异常跳变会被忽略。返回是否更新了坐标。
func (r *Room) applyLocationLocked(m *member, lat, lng float64) bool {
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

// broadcastLocationConflict 向全房提示位置相近玩家（仅昵称与坐标）。
func (r *Room) broadcastLocationConflict() {
	if len(r.locationPairs) == 0 {
		return
	}
	involved := make(map[string]*member)
	for _, p := range r.locationPairs {
		if m := r.members[p.a]; m != nil {
			involved[p.a] = m
		}
		if m := r.members[p.b]; m != nil {
			involved[p.b] = m
		}
	}
	members := r.membersBySeat()
	nicknames := make([]string, 0, len(involved))
	locations := make([]*daerapi.PlayerLocation, 0, len(involved))
	seen := make(map[string]bool)
	for _, m := range members {
		if _, ok := involved[m.userID]; !ok || seen[m.userID] {
			continue
		}
		seen[m.userID] = true
		nicknames = append(nicknames, m.nickname)
		if m.located {
			locations = append(locations, &daerapi.PlayerLocation{UserId: m.userID, Lat: m.lat, Lng: m.lng})
		}
	}
	r.broadcast(protocol.KindRoom, &daerapi.RoomEvent{
		Body: &daerapi.RoomEvent_LocationConflict{LocationConflict: &daerapi.LocationConflictEvent{
			Nicknames: nicknames,
			Players:   locations,
		}},
	})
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
	if !r.allReady() {
		return nil
	}
	// 存在位置相近但未确认的玩家时暂缓开局，待其确认后由 locationConfirm 推进。
	if r.locationPendingLocked() > 0 {
		return nil
	}
	return r.startGame()
}

func (r *Room) startGame() error {
	r.round++
	r.roundSettled = false
	r.finalRound = false
	r.lastResult = 0
	r.status = StatusPlaying
	for _, m := range r.members {
		m.ready = false
	}

	engine := game.NewEngine(r.userIDsBySeat(), r.rules, r.nextDeal, r.opts.Now().UnixNano())
	engine.SetDeclareTimeout(r.opts.DeclareTimeout)
	engine.SetClaimTimeout(r.opts.ClaimTimeout)
	engine.SetTurnTimeout(r.opts.TurnTimeout)
	if err := engine.Start(); err != nil {
		r.round--
		r.status = StatusWaiting
		return err
	}
	r.engine = engine
	r.roundID = newRoundID()
	r.roundStartedAt = r.opts.Now()
	r.roundPersisted = false
	r.lastActionAt = r.opts.Now()
	r.log.Info("round started", "round", r.round, "dealer", r.nextDeal, "round_id", r.roundID)

	r.broadcastRoomState()
	r.broadcast(protocol.KindGame, &daerapi.RoomEvent{
		Body: &daerapi.RoomEvent_Start{Start: r.gameStartProto()},
	})
	r.broadcastGameState()
	r.persist()
	return nil
}

func (r *Room) leaveLocked(userID string) error {
	m := r.members[userID]
	if m == nil {
		return ErrNotInRoom
	}
	if userID == r.ownerID {
		r.dissolveLocked("dissolved")
		return nil
	}
	delete(r.members, userID)
	r.log.Info("player left", "user_id", userID, "seat", m.seat)
	r.lastActionAt = r.opts.Now()
	if r.engine != nil && r.status == StatusPlaying {
		r.engine.Abandon(m.seat)
		r.afterGameAction()
		return nil
	}
	r.broadcastRoomState()
	return nil
}

func (r *Room) dissolve(userID string) error {
	if userID != r.ownerID {
		return ErrNotOwner
	}
	r.dissolveLocked("dissolved")
	return nil
}

func (r *Room) dissolveLocked(reason string) {
	if r.status == StatusDissolved {
		return
	}
	r.log.Info("room dissolved", "reason", reason)
	r.status = StatusDissolved
	r.broadcastRoomState()
	r.broadcast(protocol.KindRoom, &daerapi.RoomEvent{
		Body: &daerapi.RoomEvent_Closed{Closed: &daerapi.RoomClosed{
			RoomId: r.id,
			Reason: reason,
		}},
	})
	r.saveAbortedRoundHistory()
	for _, m := range r.members {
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

// disconnect 在连接断开时保留座位与房间成员关系，等待重连恢复。
func (r *Room) disconnect(userID, sessionID string) {
	_ = r.do(func() {
		m := r.members[userID]
		if m == nil {
			return
		}
		if sessionID != "" && m.sessionID != sessionID {
			// 已被新会话顶替，旧连接断开不影响。
			return
		}
		m.conn = nil
		m.ready = false
		r.broadcastRoomState()
	})
}

func (r *Room) locationConfirm(userID string) error {
	m := r.members[userID]
	if m == nil {
		return ErrNotInRoom
	}
	m.confirmed = true
	r.lastActionAt = r.opts.Now()
	r.broadcastRoomState()
	// 所有玩家均已就位且无待确认冲突时，继续推进开局。
	if r.allReady() && r.locationPendingLocked() == 0 {
		return r.startGame()
	}
	return nil
}

// --- 计时 -------------------------------------------------------------------

func (r *Room) tick() {
	if r.status == StatusDissolved {
		return
	}
	now := r.opts.Now()
	if r.engine != nil {
		changed := false
		switch r.engine.Phase() {
		case game.PhaseDeclaring:
			changed = r.engine.ExpireDeclare(now)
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
	// 定期快照，把崩溃窗口限制在一个快照间隔内；无变化的空闲房跳过写放大。
	if r.store != nil && r.dirty && now.Sub(r.lastPersistAt) >= r.persistEvery {
		r.persist()
	}
}

func (r *Room) checkInactivity() {
	if !r.lastActionAt.IsZero() && r.opts.Now().Sub(r.lastActionAt) >= inactivityTimeout {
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
	switch body := cmd.Body.(type) {
	case *daerapi.GameCmd_Discard:
		return r.engine.Discard(m.seat, protoconv.CardFromProto(body.Discard.GetCard()))
	case *daerapi.GameCmd_SelfDrawWin:
		return r.engine.SelfDrawWin(m.seat)
	case *daerapi.GameCmd_DeclareQuad:
		return r.engine.DeclareQuad(m.seat, protoconv.CardFromProto(body.DeclareQuad.GetCard()))
	case *daerapi.GameCmd_ClaimHu:
		return r.engine.ClaimHu(m.seat)
	case *daerapi.GameCmd_ClaimPeng:
		return r.engine.ClaimPeng(m.seat)
	case *daerapi.GameCmd_ClaimChi:
		cards := body.ClaimChi.GetCards()
		if len(cards) != 2 {
			return ErrUnsupported
		}
		compare := make([]game.Card, 0, len(body.ClaimChi.GetCompareCards()))
		for _, card := range body.ClaimChi.GetCompareCards() {
			compare = append(compare, protoconv.CardFromProto(card))
		}
		return r.engine.ClaimChiWithCompare(m.seat, [2]game.Card{
			protoconv.CardFromProto(cards[0]),
			protoconv.CardFromProto(cards[1]),
		}, compare)
	case *daerapi.GameCmd_ClaimZhao:
		return r.engine.ClaimZhao(m.seat)
	case *daerapi.GameCmd_Pass:
		return r.engine.Pass(m.seat)
	case *daerapi.GameCmd_DeclareBao:
		return r.engine.DeclareBao(m.seat)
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
		r.lastResult = res.Seq
		if finished && !r.roundSettled {
			r.roundSettled = true
			accumulateDeltas(r.totalDeltas, res.TotalDeltas)
		}
		r.finalRound = finished && !r.canContinue()
		r.broadcast(protocol.KindGame, &daerapi.RoomEvent{
			Body: &daerapi.RoomEvent_Result{Result: r.gameResultProto(res)},
		})
		if finished && !r.roundPersisted {
			r.roundPersisted = true
			r.saveRoundHistory(res)
		}
	}
	if finished {
		r.finishRound()
	}
}

func (r *Room) finishRound() {
	res := r.engine.Result()
	if res != nil {
		r.nextDeal = res.NextDealerSeat
	}
	r.log.Info("round finished",
		"round", r.round, "round_id", r.roundID, "continued", r.canContinue())
	if !r.canContinue() {
		// 本场已打完（或人数不足）：留在原房间回到准备阶段，
		// 所有人重新准备后直接开始下一场，无需退出大厅重新建房。
		r.resetSession()
	} else {
		r.status = StatusBetweenRounds
		for _, m := range r.members {
			m.ready = false
		}
		r.lastActionAt = r.opts.Now()
	}
	r.broadcastRoomState()
	r.persist()
}

// resetSession 清空本场局数与累计分，回到等待阶段，可再开一场。
func (r *Room) resetSession() {
	r.round = 0
	r.nextDeal = 0
	r.finalRound = false
	r.roundSettled = false
	r.lastResult = 0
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
	r.status = StatusWaiting
	r.lastActionAt = r.opts.Now()
}

func (r *Room) canContinue() bool {
	return r.round < r.rounds && len(r.members) >= minPlayersToStart
}

func (r *Room) allReady() bool {
	if len(r.members) < minPlayersToStart {
		return false
	}
	for _, m := range r.members {
		if !m.ready || m.conn == nil {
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
	text, ok := voicePresets[req.GetVoiceId()]
	if !ok {
		return
	}
	nickname := m.nickname
	if nickname == "" {
		nickname = m.userID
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
