package match

import (
	"context"
	"database/sql"
	"strings"
	"sync"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"

	"github.com/muque777777/daer_code/internal/game"
	roompkg "github.com/muque777777/daer_code/internal/room"
	"github.com/muque777777/daer_code/pkg/cache"
	"github.com/muque777777/daer_code/pkg/database"
)

type player struct {
	UserID    string
	SessionID string
	Username  string
	Nickname  string
	Location  *geoPoint
	Ready     bool
	Seat      int
	presence  runtime.Presence
}

type roomState struct {
	RoomID        string
	MatchID       string // Nakama match ID，用于释放房号时校验绑定归属
	OwnerID       string
	GameMode      string
	MaxPlayers    int
	BaseScore     int
	Rounds        int
	Status        string
	Rules         game.RuleConfig
	CompetitionID string
	Engine        *game.Engine
	emptyTicks    int
	lastResultSeq int
	Players       map[string]*player

	// 一场多局状态。局：从发牌到胡牌或黄牌结束的一次完整行牌；场：房间设定的一组局。
	Round        int   // 本场当前局序号，1 起；未开局为 0
	NextDealer   int   // 下一局庄家座位
	TotalDeltas  []int // 本场已结束各局累计净得分，下标为座位号
	RoundSettled bool  // 本局得失分是否已累计，避免重复计入
	FinalRound   bool  // 本局是否为本场最后一局

	// 单局历史落库状态。
	RoundID        string    // 当前局的唯一 ID（局级，不是场级）
	RoundStartedAt time.Time // 当前局开始时间
	RoundPersisted bool      // 当前局历史是否已成功落库（worker 回执成功后才置位）
	roundEnqueued  bool      // 当前局历史是否已加入落库队列，避免重复入队

	pendingHistory []*roundSaveTask // 尚未成功落库的局历史，按结束后顺序重试

	// reservedSeats 记录牌局中离场玩家的原座位（user_id -> seat），
	// 仅在本场牌局重置前有效，用于玩家重新进入时回到原座位并恢复牌局状态。
	reservedSeats map[string]int

	// SeenUsers 记录曾在本次房间出现过的玩家（user_id -> true），
	// 用于区分“首次进房的新玩家”和“离线后重连/刷新”的玩家。
	SeenUsers map[string]bool
	// PendingLocations 缓存在 MatchJoinAttempt 采集到的客户端经纬度（user_id -> 坐标），
	// 由 MatchJoin 消费后写入 player.Location。
	PendingLocations map[string]geoPoint
	// LocationConfirmed 记录本房间内已完成“位置相近”确认的玩家（user_id -> true）。
	// 该状态跨局、跨场保留，只有新房间才重新开始。
	LocationConfirmed map[string]bool

	lastActionAt time.Time // 最近一次有效行动时间，用于无行动解散

	// conflictPairsCache 缓存位置相近玩家对；玩家集合或坐标变化时置空重算。
	conflictPairsCache []locationConflictPair

	// terminateNextTick 由 MatchSignal 设置：下一 tick 让 MatchLoop 返回 nil 立即结束对局。
	terminateNextTick bool
}

// CompetitionMembers 是比赛成员校验的最小接口，便于测试替身。
type CompetitionMembers interface {
	IsActiveCompetitionMember(ctx context.Context, competitionID, userID string) (bool, error)
}

// nicknameProvider 提供玩家昵称查询，避免 match 直接依赖 service 包。
type nicknameProvider interface {
	Nickname(ctx context.Context, userID string) (string, error)
}

// RoomMatch 是房间对局的 Nakama 权威 Match。
type RoomMatch struct {
	store   *cache.RoomStore
	profile nicknameProvider
	history *database.Store
	members CompetitionMembers
	nk      runtime.NakamaModule
	logger  runtime.Logger

	// 单局历史串行落库 worker，避免数据库写入阻塞 MatchLoop。
	historyOnce   sync.Once
	historyWG     sync.WaitGroup
	workerCtx     context.Context
	workerCancel  context.CancelFunc
	saveCh        chan *roundSaveTask
	saveDone      chan roundSaveResult
	saveStop      chan struct{}
	stopOnce      sync.Once
	historyWarnAt time.Time // 上次输出落库积压告警的时间，用于限流
}

func NewRoomMatch(store *cache.RoomStore, profile nicknameProvider, history *database.Store, members CompetitionMembers, nk runtime.NakamaModule, logger runtime.Logger) *RoomMatch {
	return &RoomMatch{store: store, profile: profile, history: history, members: members, nk: nk, logger: logger}
}

// MatchInit 根据创建房间时传入的参数初始化对局状态。
func (m *RoomMatch) MatchInit(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, params map[string]interface{}) (interface{}, int, string) {
	rounds := paramInt(params, "rounds")
	if rounds <= 0 {
		rounds = 1
	}
	maxPlayers := paramInt(params, "max_players")
	matchID, _ := ctx.Value(runtime.RUNTIME_CTX_MATCH_ID).(string)
	state := &roomState{
		RoomID:        paramString(params, "room_id"),
		MatchID:       matchID,
		OwnerID:       paramString(params, "owner_id"),
		GameMode:      paramString(params, "game_mode"),
		MaxPlayers:    maxPlayers,
		BaseScore:     paramInt(params, "base_score"),
		Rounds:        rounds,
		Status:        roompkg.StatusWaiting,
		CompetitionID: paramString(params, "competition_id"),
		NextDealer:    dealerSeat,
		TotalDeltas:   make([]int, maxPlayers),
		lastActionAt:  time.Now(),
		Rules: game.RuleConfig{
			MaxPlayers:     maxPlayers,
			BaseMode:       game.BaseMode(paramInt(params, "base_mode")),
			BaseScore:      paramInt(params, "base_score"),
			Cap:            paramInt(params, "score_cap"),
			QiaLuan:        game.QiaLuanMode(paramInt(params, "qia_luan_mode")),
			SelfDrawDouble: paramBool(params, "self_draw_double"),
			DiscardPayAll:  paramBool(params, "discard_pay_all"),
			SpecialPlays:   paramSpecialPlays(params, "special_plays"),
		},
		Players:           make(map[string]*player),
		SeenUsers:         make(map[string]bool),
		PendingLocations:  make(map[string]geoPoint),
		LocationConfirmed: make(map[string]bool),
	}
	return state, tickRate, state.label()
}

// MatchJoinAttempt 校验人数与房间状态；同一玩家允许重连。
func (m *RoomMatch) MatchJoinAttempt(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, dispatcher runtime.MatchDispatcher, tick int64, state interface{}, presence runtime.Presence, metadata map[string]string) (interface{}, bool, string) {
	room, ok := state.(*roomState)
	if !ok {
		return state, false, "INTERNAL: invalid room state"
	}
	// 已解散房间不再接受任何加入/重连，避免保留座位把玩家带回僵尸房间。
	if room.Status == roompkg.StatusDissolved {
		return state, false, "ROOM_DISSOLVED: room has been dissolved"
	}

	// 记录本次进房携带的经纬度，供 MatchJoin 写入玩家并参与位置相近判定。
	// 普通加入、重连、牌局中回座都会刷新；未携带有效坐标时保留已有值。
	if loc, ok := locationFromMetadata(metadata); ok {
		if room.PendingLocations == nil {
			room.PendingLocations = make(map[string]geoPoint)
		}
		room.PendingLocations[presence.GetUserId()] = loc
	}

	if _, exists := room.Players[presence.GetUserId()]; exists {
		return state, true, ""
	}
	// 牌局中离场的玩家保留原座位，允许其重新进入房间恢复牌局。
	if _, reserved := room.reservedSeat(presence.GetUserId()); reserved {
		return state, true, ""
	}
	if room.Status != roompkg.StatusWaiting {
		return state, false, "ROOM_ALREADY_STARTED: game has started"
	}
	if len(room.Players) >= room.MaxPlayers {
		return state, false, "ROOM_FULL: room is full"
	}
	// 牌局中离场保留的座位同样占位；没有空闲座位时拒绝加入，避免生成 seat=-1 的幽灵玩家。
	// 已保留座位的玩家在上面提前放行，不会走到这里。
	if room.nextAvailableSeat() < 0 {
		return state, false, "ROOM_FULL: no available seat"
	}
	if room.CompetitionID != "" && m.members != nil {
		checkCtx, cancel := context.WithTimeout(ctx, roomCodeLookupTimeout)
		defer cancel()
		ok, err := m.members.IsActiveCompetitionMember(checkCtx, room.CompetitionID, presence.GetUserId())
		if err != nil {
			logger.Error("failed to check competition member %s/%s: %v", room.CompetitionID, presence.GetUserId(), err)
			return state, false, "COMPETITION_UNAVAILABLE: failed to verify competition member"
		}
		if !ok {
			return state, false, "COMPETITION_MEMBER_REQUIRED: not a member of the room's competition"
		}
	}
	return state, true, ""
}

// MatchJoin 处理玩家加入并广播房间状态。
func (m *RoomMatch) MatchJoin(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, dispatcher runtime.MatchDispatcher, tick int64, state interface{}, presences []runtime.Presence) interface{} {
	room, ok := state.(*roomState)
	if !ok {
		return state
	}

	newPlayerJoined := false
	if room.SeenUsers == nil {
		room.SeenUsers = make(map[string]bool)
	}
	for _, presence := range presences {
		userID := presence.GetUserId()
		p, exists := room.Players[userID]
		if !exists {
			reservedSeat, reserved := room.reservedSeat(userID)
			seat := room.nextAvailableSeat()
			// 牌局中离场的玩家优先回到原座位，保证引擎内座位与玩家对应关系不变。
			if reserved {
				seat = reservedSeat
			}
			if seat < 0 {
				// 理论上 MatchJoinAttempt 已拒绝；仍做防御，避免把玩家放进无效座位。
				logger.Error("room %s has no available seat for user %s, kicking presence", room.RoomID, userID)
				if err := dispatcher.MatchKick([]runtime.Presence{presence}); err != nil {
					logger.Warn("failed to kick user %s from room %s: %v", userID, room.RoomID, err)
				}
				continue
			}
			if reserved {
				room.clearReservedSeat(userID)
			} else if !room.SeenUsers[userID] {
				// 仅首次出现在本房间的玩家视为“新玩家”；刷新/重连不重置确认。
				newPlayerJoined = true
			}
			p = &player{UserID: userID, Seat: seat}
			room.Players[userID] = p
		}
		room.SeenUsers[userID] = true
		p.SessionID = presence.GetSessionId()
		p.Username = presence.GetUsername()
		p.presence = presence

		// 消费 MatchJoinAttempt 采集的经纬度；重连/回座时刷新，避免使用过期坐标。
		if loc, ok := room.PendingLocations[userID]; ok {
			p.Location = &loc
			delete(room.PendingLocations, userID)
		}

		if p.Nickname == "" && m.profile != nil {
			if nickname, err := m.profile.Nickname(ctx, userID); err != nil {
				logger.Warn("failed to load profile for user %s: %v", userID, err)
			} else if nickname != "" {
				p.Nickname = nickname
			}
		}

		// 重连/重新进入时直接复用该 presence 对应的玩家记录，座位保持不变。
	}

	// 新玩家进房后，之前的确认作废，房间内所有人都需要重新确认。
	if newPlayerJoined {
		room.LocationConfirmed = make(map[string]bool)
	}
	// 玩家集合或坐标可能变化，位置冲突缓存需要重算。
	room.invalidateConflictPairs()

	// 新进房且未确认的玩家若与在场玩家位置相近，广播一次全房提示（只含昵称）。
	notify := make([]string, 0)
	if room.Status == roompkg.StatusWaiting || room.Status == roompkg.StatusBetweenRounds {
		for _, presence := range presences {
			userID := presence.GetUserId()
			if room.LocationConfirmed[userID] {
				continue
			}
			partners := room.locationConflictPartners(userID)
			if len(partners) == 0 {
				continue
			}
			notify = append(notify, userID)
			notify = append(notify, partners...)
		}
	}

	// 在场其他玩家仍收到 RoomState；本次进入的玩家只收到一份 RoomSnapshot，
	// 避免房间/牌局/结算多条消息到达顺序影响前端渲染。
	room.lastActionAt = time.Now()
	joining := make(map[string]bool, len(presences))
	for _, presence := range presences {
		joining[presence.GetUserId()] = true
	}
	others := make([]runtime.Presence, 0, len(room.Players))
	for _, p := range room.Players {
		if p.presence != nil && !joining[p.UserID] {
			others = append(others, p.presence)
		}
	}
	if len(others) > 0 {
		m.broadcastStateTo(dispatcher, logger, room, others)
	}

	// 再广播位置相近提示，保证在场玩家先拿到含 location_conflicts 的 RoomState。
	if len(notify) > 0 {
		m.broadcastLocationConflict(dispatcher, logger, room, notify)
	}

	// 本次加入/重连的玩家收到一条全量快照，用于一次性恢复前端状态。
	for _, presence := range presences {
		p, ok := room.Players[presence.GetUserId()]
		if !ok {
			continue
		}
		m.sendSnapshotTo(dispatcher, logger, room, p)
	}
	return state
}

// MatchLeave 处理玩家离开，房主离开时转移房主；房间无人时保留一段宽限期供重连。
func (m *RoomMatch) MatchLeave(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, dispatcher runtime.MatchDispatcher, tick int64, state interface{}, presences []runtime.Presence) interface{} {
	room, ok := state.(*roomState)
	if !ok {
		return state
	}

	leftSeats := make([]int, 0, len(presences))
	for _, presence := range presences {
		userID := presence.GetUserId()
		p, exists := room.Players[userID]
		if !exists {
			continue
		}
		// 同一玩家重连后旧会话离场，忽略旧会话。
		if p.SessionID != "" && p.SessionID != presence.GetSessionId() {
			continue
		}
		// 仅在牌局进行中离场才保留座位；局间缺员等待补位时释放座位，允许他人补位。
		if room.Engine != nil && room.Status == roompkg.StatusPlaying {
			room.reserveSeat(userID, p.Seat)
			leftSeats = append(leftSeats, p.Seat)
		}
		delete(room.Players, userID)
	}
	room.lastActionAt = time.Now()
	// 玩家集合变化，位置冲突缓存需要重算。
	room.invalidateConflictPairs()

	if len(room.Players) == 0 {
		// 全部玩家被动离线时保留对局一段时间，允许重连/刷新后恢复；
		// 超过空房间宽限期由 MatchLoop 结束对局。
		if room.Status == roompkg.StatusDissolved {
			return nil
		}
		return state
	}

	// 离场玩家若正处在行动或响应位，立即代打/放弃，避免其余玩家无限等待。
	acted := false
	if room.Engine != nil {
		for _, seat := range leftSeats {
			if room.Engine.Abandon(seat) {
				acted = true
			}
		}
	}
	if acted {
		m.afterGameAction(dispatcher, logger, room)
	}
	if _, exists := room.Players[room.OwnerID]; !exists {
		room.OwnerID = room.firstUserID()
	}

	m.broadcastState(dispatcher, logger, room)
	return state
}

// MatchLoop 处理 WebSocket 消息：等待阶段处理准备，开局后处理牌局动作。
func (m *RoomMatch) MatchLoop(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, dispatcher runtime.MatchDispatcher, tick int64, state interface{}, messages []runtime.MatchData) interface{} {
	room, ok := state.(*roomState)
	if !ok {
		return state
	}

	// 服务端要求立即结束（如建房时房号绑定失败），交给 MatchTerminate 释放资源。
	if room.terminateNextTick {
		return nil
	}

	// 推进异步落库：即使房间暂时无人，也要把最后一局历史落库，避免丢局。
	m.flushHistory(room)
	m.drainHistoryResults(room, logger)
	m.logHistoryBacklog(logger, room)

	if len(room.Players) == 0 {
		room.emptyTicks++
		if room.emptyTicks >= emptyRoomTimeoutTicks {
			return nil
		}
		return state
	}
	room.emptyTicks = 0

	// 所有玩家长时间无有效行动，自动解散房间。
	if !room.lastActionAt.IsZero() && time.Now().Sub(room.lastActionAt) >= inactivityTimeout {
		m.dissolve(ctx, logger, dispatcher, room)
		return nil
	}

	// 局间缺员：保留本场局序号与累计分，回到等待阶段等待补位后继续本场。
	if room.Status == roompkg.StatusBetweenRounds && len(room.Players) < minPlayersToStart {
		m.pauseForMissingPlayers(dispatcher, logger, room)
		return state
	}

	// 爆牌声明超时：未表态视为放弃，庄家按是否爆牌决定补牌并进入行牌。
	if room.Engine != nil && room.Engine.Phase() == game.PhaseDeclaring {
		if room.Engine.ExpireDeclare(time.Now()) {
			room.lastActionAt = time.Now()
			m.afterGameAction(dispatcher, logger, room)
		}
	}

	// 舍牌响应超时，视为放弃并推进牌局。
	if room.Engine != nil && room.Engine.Phase() == game.PhaseClaiming {
		if room.Engine.ExpireClaims(time.Now()) {
			m.afterGameAction(dispatcher, logger, room)
		}
	}

	// 自由出牌超时：自动执行安全动作，避免玩家掉线或卡死导致整局永久停住。
	if room.Engine != nil && room.Engine.Phase() == game.PhasePlaying {
		if room.Engine.ExpireTurn(time.Now()) {
			room.lastActionAt = time.Now()
			m.afterGameAction(dispatcher, logger, room)
		}
	}

	for _, message := range messages {
		p, exists := room.Players[message.GetUserId()]
		if !exists {
			continue
		}

		// 预设语音不改变牌局状态，任何房间阶段都可以直接广播。
		if message.GetOpCode() == opGameVoice {
			m.handleVoiceMessage(logger, dispatcher, room, p, message.GetData())
			continue
		}

		// waiting：新一场的准备阶段；between_rounds：同一场下一局的准备阶段。
		if room.Status == roompkg.StatusWaiting || room.Status == roompkg.StatusBetweenRounds {
			if message.GetOpCode() == opLocationConfirm {
				m.handleLocationConfirm(logger, dispatcher, room, p)
			} else if message.GetOpCode() == opReady {
				m.handleReady(logger, dispatcher, room, p, message.GetData())
			}
			continue
		}

		if room.Status == roompkg.StatusPlaying {
			m.handleGameMessage(logger, dispatcher, room, p, message.GetOpCode(), message.GetData())
		}
	}

	return state
}

// MatchTerminate 结束时排空待落库历史并清理房间号映射。
func (m *RoomMatch) MatchTerminate(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, dispatcher runtime.MatchDispatcher, tick int64, state interface{}, graceSeconds int) interface{} {
	room, ok := state.(*roomState)
	if !ok {
		return state
	}
	// 进行中的一局若因全员掉线或服务端结束而中断，先快照落库再排空队列。
	m.enqueueAbortedRound(logger, room)
	m.stopHistoryWorker(logger, room, historyDrainTimeout)
	if m.store == nil || room.RoomID == "" {
		return state
	}
	if room.MatchID == "" {
		logger.Warn("room %s has no match id, skip releasing room code", room.RoomID)
		return state
	}
	if _, err := m.store.ReleaseRoomBinding(ctx, room.RoomID, room.MatchID); err != nil {
		logger.Error("failed to release room %s: %v", room.RoomID, err)
	}
	return state
}

// MatchSignal 处理外部信号：目前支持房主主动解散房间。
// 未打满设定局数即解散时，本场仍视为一场并到此结束。
func (m *RoomMatch) MatchSignal(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, dispatcher runtime.MatchDispatcher, tick int64, state interface{}, data string) (interface{}, string) {
	room, ok := state.(*roomState)
	if !ok {
		return state, "INVALID_STATE"
	}
	// 服务端内部信号：立即结束对局（如建房时房号绑定失败），释放房间号。
	if data == signalTerminate {
		room.terminateNextTick = true
		return state, "OK"
	}
	userID, ok := parseDissolveSignal(data)
	if !ok {
		return state, ""
	}
	if userID != room.OwnerID {
		return state, "FORBIDDEN"
	}
	if room.Status != roompkg.StatusDissolved {
		logger.Info("room %s dissolved by owner %s", room.RoomID, userID)
		m.dissolve(ctx, logger, dispatcher, room)
	}
	return state, "OK"
}

// parseDissolveSignal 解析 "dissolve:<user_id>" 形式的解散信号。
func parseDissolveSignal(data string) (string, bool) {
	const prefix = "dissolve:"
	if !strings.HasPrefix(data, prefix) {
		return "", false
	}
	userID := strings.TrimPrefix(data, prefix)
	return userID, userID != ""
}

// dissolve 解散长时间无行动的房间：广播最终状态、踢出所有玩家并释放房间号。
func (m *RoomMatch) dissolve(ctx context.Context, logger runtime.Logger, dispatcher runtime.MatchDispatcher, room *roomState) {
	// 解散时本局可能仍在行牌中，先落库为未完成记录，避免整局数据丢失。
	m.enqueueAbortedRound(logger, room)
	room.Status = roompkg.StatusDissolved
	m.broadcastState(dispatcher, logger, room)

	presences := make([]runtime.Presence, 0, len(room.Players))
	for _, p := range room.Players {
		if p.presence != nil {
			presences = append(presences, p.presence)
		}
	}
	if len(presences) > 0 {
		if err := dispatcher.MatchKick(presences); err != nil {
			logger.Warn("failed to kick players when dissolving room %s: %v", room.RoomID, err)
		}
	}
	if m.store != nil && room.RoomID != "" && room.MatchID != "" {
		if _, err := m.store.ReleaseRoomBinding(ctx, room.RoomID, room.MatchID); err != nil {
			logger.Error("failed to release room %s: %v", room.RoomID, err)
		}
	}
	// 清空成员与全部临时状态，防止解散后通过保留座位或旧确认记录重新进入。
	room.Players = make(map[string]*player)
	room.clearReservations()
	room.SeenUsers = make(map[string]bool)
	room.PendingLocations = make(map[string]geoPoint)
	room.LocationConfirmed = make(map[string]bool)
	room.Engine = nil
	room.invalidateConflictPairs()
	logger.Info("room %s dissolved after %s without action", room.RoomID, inactivityTimeout)
}
