package room

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/game"
	"github.com/muque777777/daer_code/internal/protoconv"
)

// Manager 维护当前进程内的全部房间，并把用户路由到其所在房间。
type Manager struct {
	mu       sync.Mutex
	rooms    map[string]*Room
	userRoom map[string]string
	opts     Options
}

func NewManager(opts Options) *Manager {
	opts.applyDefaults()
	m := &Manager{
		rooms:    make(map[string]*Room),
		userRoom: make(map[string]string),
		opts:     opts,
	}
	// 单个成员被移出房间（未开局掉线超时）时同步清理用户到房间的映射。
	opts.OnMemberRemoved = m.clearUserRoom
	m.opts = opts
	return m
}

// SetMatchPool 注入匹配池；需在 Recover 与处理匹配房之前调用。
func (m *Manager) SetMatchPool(pool MatchPool) {
	m.mu.Lock()
	m.opts.MatchPool = pool
	m.mu.Unlock()
}

// Recover 加载归属本节点的房间快照并重建 actor。恢复后的房间 epoch+1、seq 归零，
// 客户端重连时通过全量快照丢弃旧世代状态。配置了 ClaimRoom 时只接管属主已失联的房间。
func (m *Manager) Recover(ctx context.Context) error {
	if m.opts.Snapshots == nil {
		return nil
	}
	items, err := m.opts.Snapshots.LoadAll(ctx)
	if err != nil {
		return fmt.Errorf("load room snapshots: %w", err)
	}
	recovered := 0
	for key, data := range items {
		if m.opts.ClaimRoom != nil {
			ok, claimErr := m.opts.ClaimRoom(ctx, key)
			if claimErr != nil {
				// 抢占失败可能只是 Redis 抖动，保留快照等待下次启动重试。
				m.opts.Log.Warn("claim room failed", "room_id", key, "error", claimErr)
				continue
			}
			if !ok {
				continue
			}
		}
		var snapshot roomSnapshot
		if err := json.Unmarshal(data, &snapshot); err != nil {
			m.opts.Log.Warn("discard corrupt room snapshot", "room_id", key, "error", err)
			_ = m.opts.Snapshots.Delete(ctx, key)
			m.notifyRemoved(key)
			continue
		}
		if snapshot.RoomID == "" {
			snapshot.RoomID = key
		}
		// 超过无操作时限的快照直接丢弃：此时座位恢复窗口早已过去，
		// 继续恢复只会变成后台可见的僵尸房间。
		if !snapshot.LastActionAt.IsZero() && m.opts.Now().Sub(snapshot.LastActionAt) > inactivityTimeout {
			m.opts.Log.Info("discard stale room snapshot",
				"room_id", key, "last_action_at", snapshot.LastActionAt)
			_ = m.opts.Snapshots.Delete(ctx, key)
			if snapshot.IsTest {
				m.removeTestRoom(snapshot.CompetitionID, key)
			}
			m.notifyRemoved(key)
			continue
		}
		room, err := restoreRoom(snapshot, m.opts)
		if err != nil {
			if !errors.Is(err, errDissolvedSnapshot) {
				m.opts.Log.Warn("discard invalid room snapshot", "room_id", key, "error", err)
			}
			_ = m.opts.Snapshots.Delete(ctx, key)
			if snapshot.IsTest {
				m.removeTestRoom(snapshot.CompetitionID, key)
			}
			m.notifyRemoved(key)
			continue
		}
		room.onStop = m.removeRoom

		m.mu.Lock()
		if _, exists := m.rooms[room.id]; exists {
			m.mu.Unlock()
			continue
		}
		m.rooms[room.id] = room
		for _, member := range room.members {
			if member.isBot {
				continue
			}
			m.userRoom[member.userID] = room.id
		}
		m.mu.Unlock()

		// 机器人账号随快照恢复：重新登记租约，匹配房等待阶段重新开始补位计时。
		if bots := room.botAccountsLocked(); len(bots) > 0 && m.opts.Bots != nil {
			m.opts.Bots.Adopt(room.id, bots)
		}
		if room.isMatch && room.status == StatusWaiting {
			room.scheduleBotFillLocked()
		}
		if room.isTest {
			m.addTestRoom(room.competitionID, room.id)
		}

		go room.run()
		recovered++
		m.opts.Log.Info("room recovered",
			"room_id", room.id, "status", room.status, "epoch", room.epoch, "round", room.round)
	}
	if recovered > 0 {
		m.opts.Log.Info("rooms recovered", "count", recovered)
	}
	return nil
}

// Create 创建房间并把创建者放入 0 号座位。
func (m *Manager) Create(ctx context.Context, conn Conn, req *daerapi.CreateRoomRequest) error {
	rules := game.DefaultRuleConfig()
	if req.GetRules() != nil {
		rules = protoconv.RuleConfigFromProto(req.GetRules())
	}
	if err := rules.Validate(); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidRules, err)
	}
	// 四人轮庄房仅在普通建房开放：匹配与比赛固定 3 人。
	if rules.MaxPlayers == 4 && req.GetCompetitionId() != "" {
		return fmt.Errorf("%w: 四人房不支持归属比赛", ErrInvalidRules)
	}
	// 房间是否属于测试比赛决定能否应用后台预设手牌。
	isTest := m.isTestCompetition(ctx, req.GetCompetitionId())

	userID := conn.UserID()
	// 每个房间实例分配独立世代号：同一连接解散后立刻新建房间时，客户端可据 epoch
	// 变化重置 seq 窗口，否则新房间 seq 从 1 开始会被判定为重复帧。
	// 分配可能访问 Redis，放在锁外避免阻塞其他房间操作。
	epoch, epochErr := m.opts.NextEpoch()
	if epochErr != nil {
		m.opts.Log.Warn("allocate room epoch failed, fallback to local counter", "error", epochErr)
		epoch, _ = defaultNextEpoch()
	}
	if epoch == 0 {
		epoch = 1
	}

	// 房号预约需要访问 Redis，放在 m.mu 之外完成；锁内只维护本地映射与房间表。
	const maxCreateAttempts = 5
	var (
		r      *Room
		roomID string
	)
	for attempt := 0; ; attempt++ {
		m.mu.Lock()
		if id, ok := m.userRoom[userID]; ok {
			if _, alive := m.rooms[id]; alive {
				m.mu.Unlock()
				return ErrAlreadyInRoom
			}
			delete(m.userRoom, userID)
		}
		m.mu.Unlock()

		id, err := m.reserveRoomID()
		if err != nil {
			return err
		}

		m.mu.Lock()
		if cur, ok := m.userRoom[userID]; ok {
			if _, alive := m.rooms[cur]; alive {
				m.mu.Unlock()
				// 预约期间并发连接已进入其他房间：释放刚预约的房号。
				m.notifyRemoved(id)
				return ErrAlreadyInRoom
			}
			delete(m.userRoom, userID)
		}
		if _, taken := m.rooms[id]; taken {
			// 本地已有同号房间时其属主键仍然有效，重新分配即可。
			m.mu.Unlock()
			if attempt >= maxCreateAttempts {
				return fmt.Errorf("create room: room id conflict")
			}
			continue
		}
		// 每个房间实例分配独立世代号，见上方 epoch 分配。
		r = newRoom(id, epoch, conn, req, rules, m.opts)
		r.isTest = isTest
		r.onStop = m.removeRoom
		m.rooms[id] = r
		m.userRoom[userID] = id
		m.mu.Unlock()
		roomID = id
		break
	}

	go r.run()
	var botErr error
	err := r.do(func() {
		// 训练房创建即坐满：租用固定数量的机器人并自动准备。
		if r.training && !r.seatTrainingBotsLocked() {
			botErr = ErrBotsUnavailable
			return
		}
		r.sendSnapshot(r.members[userID])
		r.persist()
	})
	if err == nil && botErr != nil {
		err = botErr
	}
	if err != nil {
		m.abortRoom(r, roomID)
		return err
	}
	if r.isTest {
		m.addTestRoom(r.competitionID, roomID)
	}
	m.opts.Log.Info("room created",
		"room_id", roomID, "owner_id", userID, "game_mode", r.gameMode, "training", r.training)
	return nil
}

// CreateMatch 创建匹配房并把创建者放入 0 号座位；匹配房无房主。
func (m *Manager) CreateMatch(_ context.Context, conn Conn, req *daerapi.MatchRoomRequest) error {
	userID := conn.UserID()
	epoch, epochErr := m.opts.NextEpoch()
	if epochErr != nil {
		m.opts.Log.Warn("allocate room epoch failed, fallback to local counter", "error", epochErr)
		epoch, _ = defaultNextEpoch()
	}
	if epoch == 0 {
		epoch = 1
	}

	// 与 Create 相同：房号预约在锁外完成，锁内复核用户与房号占用。
	const maxCreateAttempts = 5
	var (
		r      *Room
		roomID string
	)
	for attempt := 0; ; attempt++ {
		m.mu.Lock()
		if id, ok := m.userRoom[userID]; ok {
			if _, alive := m.rooms[id]; alive {
				m.mu.Unlock()
				return ErrAlreadyInRoom
			}
			delete(m.userRoom, userID)
		}
		m.mu.Unlock()

		id, err := m.reserveRoomID()
		if err != nil {
			return err
		}

		m.mu.Lock()
		if cur, ok := m.userRoom[userID]; ok {
			if _, alive := m.rooms[cur]; alive {
				m.mu.Unlock()
				m.notifyRemoved(id)
				return ErrAlreadyInRoom
			}
			delete(m.userRoom, userID)
		}
		if _, taken := m.rooms[id]; taken {
			m.mu.Unlock()
			if attempt >= maxCreateAttempts {
				return fmt.Errorf("create match room: room id conflict")
			}
			continue
		}
		matchRoom, err := newMatchRoom(id, epoch, conn, req, m.opts)
		if err != nil {
			m.mu.Unlock()
			m.notifyRemoved(id)
			return err
		}
		matchRoom.onStop = m.removeRoom
		m.rooms[id] = matchRoom
		m.userRoom[userID] = id
		m.mu.Unlock()
		r, roomID = matchRoom, id
		break
	}

	go r.run()
	if err := r.do(func() {
		r.sendSnapshot(r.members[userID])
		// 首个人类进入即开始补位倒计时：15~20 秒后仍缺人则补充机器人。
		r.scheduleBotFillLocked()
		r.syncMatchLocked()
		r.persist()
	}); err != nil {
		m.abortRoom(r, roomID)
		return err
	}
	m.opts.Log.Info("match room created",
		"room_id", roomID, "user_id", userID, "fingerprint", r.matchFingerprint)
	return nil
}

// Match 是单节点模式下的匹配实现：优先已有房间，找不到则创建。
// 多节点网关使用 ClusterRouter.Match 走 Redis 匹配池。
func (m *Manager) Match(ctx context.Context, conn Conn, req *daerapi.MatchRoomRequest) error {
	if roomID := m.RoomOf(conn.UserID()); roomID != "" {
		return ErrAlreadyInRoom
	}
	// 匹配场退出后保留的座位优先：本场结束前重新匹配直接回到原房原座。
	if m.opts.MatchPool != nil {
		if reserve, ok, err := m.opts.MatchPool.GetReserve(ctx, conn.UserID()); err == nil && ok {
			joinErr := m.Join(ctx, conn, reserve.RoomID, 0, 0, JoinInfo{})
			_ = m.opts.MatchPool.ClearReserve(ctx, conn.UserID(), reserve.RoomID)
			if joinErr == nil {
				return nil
			}
			if errors.Is(joinErr, ErrAlreadyInRoom) {
				return joinErr
			}
		}
	}
	fingerprint := MatchFingerprint(req)
	m.mu.Lock()
	rooms := make([]*Room, 0, len(m.rooms))
	for _, r := range m.rooms {
		rooms = append(rooms, r)
	}
	m.mu.Unlock()

	type candidate struct {
		id      string
		ready   int
		members int
		created time.Time
	}
	candidates := make([]candidate, 0, len(rooms))
	for _, r := range rooms {
		if r.id == req.GetAvoidRoomId() {
			continue
		}
		var c candidate
		_ = r.do(func() {
			if !r.isMatch || r.matchFingerprint != fingerprint || r.status != StatusWaiting ||
				len(r.members) >= defaultMaxPlayers || r.hasBotLocked() {
				return
			}
			ready, online := 0, 0
			for _, member := range r.members {
				if member.ready {
					ready++
				}
				if member.conn != nil {
					online++
				}
			}
			if online != len(r.members) {
				return
			}
			c = candidate{id: r.id, ready: ready, members: len(r.members), created: r.createdAt}
		})
		if c.id != "" {
			candidates = append(candidates, c)
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].ready != candidates[j].ready {
			return candidates[i].ready > candidates[j].ready
		}
		if candidates[i].members != candidates[j].members {
			return candidates[i].members > candidates[j].members
		}
		return candidates[i].created.Before(candidates[j].created)
	})
	for _, c := range candidates {
		err := m.Join(ctx, conn, c.id, req.GetLat(), req.GetLng(), JoinInfo{})
		if err == nil {
			return nil
		}
		if errors.Is(err, ErrAlreadyInRoom) {
			return err
		}
		if !errors.Is(err, ErrRoomFull) && !errors.Is(err, ErrRoomStarted) &&
			!errors.Is(err, ErrRoomDissolved) && !errors.Is(err, ErrRoomNotFound) {
			return err
		}
	}
	return m.CreateMatch(ctx, conn, req)
}

// reserveRoomID 生成并预约一个本地未占用、集群内唯一的房号。
// 调用方不得持有 m.mu：预约需要访问 Redis，持有锁会阻塞其他房间操作。
func (m *Manager) reserveRoomID() (string, error) {
	for attempt := 0; attempt < 20; attempt++ {
		id, err := m.opts.NewID()
		if err != nil {
			return "", fmt.Errorf("allocate room id: %w", err)
		}
		if id == "" {
			continue
		}
		if m.Owns(id) {
			continue
		}
		if m.opts.ReserveRoom != nil {
			ok, err := m.opts.ReserveRoom(id)
			if err != nil {
				return "", fmt.Errorf("reserve room id: %w", err)
			}
			if !ok {
				continue
			}
		}
		return id, nil
	}
	return "", fmt.Errorf("allocate room id: no available id")
}

// JoinInfo 是进房请求中与座位无关的展示信息。
type JoinInfo struct {
	Source          daerapi.JoinSource
	InviterNickname string
}

// maxInviterNicknameRunes 限制邀请人昵称长度，避免超长内容撑大广播帧。
const maxInviterNicknameRunes = 32

// normalizeJoinInfo 归一化进房来源：未上报或未知值按房号处理；
// 非邀请链接一律清空邀请人昵称。
func normalizeJoinInfo(info JoinInfo) JoinInfo {
	if info.Source != daerapi.JoinSource_JOIN_SOURCE_INVITE_LINK {
		return JoinInfo{Source: daerapi.JoinSource_JOIN_SOURCE_ROOM_ID}
	}
	nickname := strings.TrimSpace(info.InviterNickname)
	if runes := []rune(nickname); len(runes) > maxInviterNicknameRunes {
		nickname = string(runes[:maxInviterNicknameRunes])
	}
	return JoinInfo{Source: daerapi.JoinSource_JOIN_SOURCE_INVITE_LINK, InviterNickname: nickname}
}

// Join 通过房间号加入房间；同一玩家重复加入同一房间按重连处理。
// lat/lng 为可选坐标，用于服务端位置相近校验；info 携带进房来源与邀请人昵称。
func (m *Manager) Join(_ context.Context, conn Conn, roomID string, lat, lng float64, info JoinInfo) error {
	userID := conn.UserID()

	m.mu.Lock()
	if id, ok := m.userRoom[userID]; ok {
		r := m.rooms[id]
		if r != nil {
			m.mu.Unlock()
			if id != roomID {
				return ErrAlreadyInRoom
			}
			var joinErr error
			if err := r.do(func() { joinErr = r.joinLocked(conn, lat, lng, info) }); err != nil {
				return err
			}
			return joinErr
		}
		delete(m.userRoom, userID)
	}
	r := m.rooms[roomID]
	if r == nil {
		m.mu.Unlock()
		return ErrRoomNotFound
	}
	m.userRoom[userID] = roomID
	m.mu.Unlock()

	var joinErr error
	if err := r.do(func() { joinErr = r.joinLocked(conn, lat, lng, info) }); err != nil {
		// actor 仅忙碌时房间仍存活，保留映射便于客户端重试。
		if !errors.Is(err, ErrRoomBusy) {
			m.clearUserRoom(userID, roomID)
		}
		return err
	}
	// actor 忙碌时房间仍存活，保留映射让客户端稍后重试；其他失败才清理。
	if joinErr != nil && !errors.Is(joinErr, ErrRoomBusy) {
		m.clearUserRoom(userID, roomID)
	}
	return joinErr
}

// Leave 主动离开房间；房主离开等同解散。
func (m *Manager) Leave(_ context.Context, conn Conn, roomID, clientMsgID string) error {
	r := m.roomFor(conn.UserID(), roomID)
	if r == nil {
		return ErrRoomNotFound
	}
	var leaveErr error
	if err := r.doOnce(clientMsgID, func() { leaveErr = r.leaveLocked(conn.UserID()) }); err != nil {
		return err
	}
	if leaveErr == nil {
		m.clearUserRoom(conn.UserID(), r.id)
	}
	return leaveErr
}

// ChangeTable 在场结束后离开当前牌桌；匹配房由网关继续重新匹配。
func (m *Manager) ChangeTable(_ context.Context, conn Conn) error {
	r := m.roomFor(conn.UserID(), "")
	if r == nil {
		return ErrNotInRoom
	}
	var changeErr error
	if err := r.do(func() { changeErr = r.changeTableLocked(conn.UserID()) }); err != nil {
		return err
	}
	if changeErr == nil {
		m.clearUserRoom(conn.UserID(), r.id)
	}
	return changeErr
}

// SetTrustee 设置服务端托管模式。
func (m *Manager) SetTrustee(_ context.Context, conn Conn, req *daerapi.SetTrusteeRequest, clientMsgID string) error {
	r := m.roomFor(conn.UserID(), "")
	if r == nil {
		return ErrNotInRoom
	}
	var trusteeErr error
	if err := r.doOnce(clientMsgID, func() { trusteeErr = r.setTrustee(conn.UserID(), req) }); err != nil {
		return err
	}
	return trusteeErr
}

// Ready 设置准备状态，所有在线玩家准备后自动开局。
func (m *Manager) Ready(_ context.Context, conn Conn, ready bool, clientMsgID string) error {
	r := m.roomFor(conn.UserID(), "")
	if r == nil {
		return ErrNotInRoom
	}
	var readyErr error
	if err := r.doOnce(clientMsgID, func() { readyErr = r.setReady(conn.UserID(), ready) }); err != nil {
		return err
	}
	return readyErr
}

// Dissolve 由房主解散房间。
func (m *Manager) Dissolve(_ context.Context, conn Conn, roomID, clientMsgID string) error {
	r := m.roomFor(conn.UserID(), roomID)
	if r == nil {
		return ErrRoomNotFound
	}
	var err error
	if e := r.doOnce(clientMsgID, func() { err = r.dissolve(conn.UserID()) }); e != nil {
		return e
	}
	return err
}

// VoteDissolve 发起、同意或拒绝行牌中的解散投票。
func (m *Manager) VoteDissolve(_ context.Context, conn Conn, roomID string, agree bool, clientMsgID string) error {
	r := m.roomFor(conn.UserID(), roomID)
	if r == nil {
		return ErrNotInRoom
	}
	var err error
	if e := r.doOnce(clientMsgID, func() { err = r.voteDissolve(conn.UserID(), agree) }); e != nil {
		return e
	}
	return err
}

// VoteKick 发起、同意或拒绝等待阶段的踢人投票；通过后被踢者禁止再次加入本房间。
func (m *Manager) VoteKick(_ context.Context, conn Conn, roomID, targetUserID string, agree bool, clientMsgID string) error {
	r := m.roomFor(conn.UserID(), roomID)
	if r == nil {
		return ErrNotInRoom
	}
	var err error
	if e := r.doOnce(clientMsgID, func() {
		err = r.voteKick(conn.UserID(), targetUserID, agree)
	}); e != nil {
		return e
	}
	return err
}

// LocationConfirm 完成位置相近确认；M3 只做幂等确认，不做距离校验。
func (m *Manager) LocationConfirm(_ context.Context, conn Conn, clientMsgID string) error {
	r := m.roomFor(conn.UserID(), "")
	if r == nil {
		return ErrNotInRoom
	}
	var err error
	if e := r.doOnce(clientMsgID, func() { err = r.locationConfirm(conn.UserID()) }); e != nil {
		return e
	}
	return err
}

// Resync 处理断线重连：epoch 一致且缓冲可覆盖时补发增量，否则下发全量快照。
func (m *Manager) Resync(_ context.Context, conn Conn, roomID string, epoch, lastSeq uint32) error {
	r := m.roomFor(conn.UserID(), roomID)
	if r == nil {
		return ErrRoomNotFound
	}
	var err error
	if e := r.do(func() { err = r.resumeLocked(conn, epoch, lastSeq) }); e != nil {
		return e
	}
	return err
}

// Ack 记录客户端已确认的下行 seq，用于裁剪重放缓冲；不产生下行。
func (m *Manager) Ack(conn Conn, epoch, seq uint32) {
	r := m.roomFor(conn.UserID(), "")
	if r == nil {
		return
	}
	_ = r.do(func() { r.ackLocked(conn.UserID(), epoch, seq) })
}

// Game 处理行牌指令；clientMsgID 用于房间内幂等去重。
func (m *Manager) Game(ctx context.Context, conn Conn, cmd *daerapi.GameCmd) error {
	r := m.roomFor(conn.UserID(), "")
	if r == nil {
		return ErrNotInRoom
	}
	// 录音语音在广播前校验归属与状态，避免客户端伪造 voice_key。
	if voiceReq := cmd.GetVoice(); voiceReq != nil && voiceReq.GetVoiceKey() != "" && m.opts.VoiceValidate != nil {
		checkCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
		err := m.opts.VoiceValidate(checkCtx, conn.UserID(), r.id, voiceReq.GetVoiceKey())
		cancel()
		if err != nil {
			return err
		}
	}
	var err error
	if e := r.doOnce(cmd.GetClientMsgId(), func() { err = r.game(conn.UserID(), cmd) }); e != nil {
		return e
	}
	return err
}

// RefreshProfile 刷新房间内成员的展示昵称并全量广播房间状态。
// 用户不在本节点房间时静默返回 nil，资料变更不应影响其 lobby 状态。
func (m *Manager) RefreshProfile(_ context.Context, userID, nickname string) error {
	if nickname == "" {
		return nil
	}
	r := m.roomFor(userID, "")
	if r == nil {
		return nil
	}
	return r.do(func() { r.refreshProfileLocked(userID, nickname) })
}

// Disconnect 在连接断开时保留房间座位，等待玩家重连。
func (m *Manager) Disconnect(conn Conn) {
	r := m.roomFor(conn.UserID(), "")
	if r == nil {
		return
	}
	r.disconnect(conn.UserID(), conn.SessionID(), connID(conn))
}

// ForceEndForBan 终止被封禁玩家所在的行牌/局间房间，返回是否触发解散。
// 等待中的房间不处理；重复调用由 dissolveLocked 的幂等保护。
func (m *Manager) ForceEndForBan(userID string) bool {
	r := m.roomFor(userID, "")
	if r == nil {
		return false
	}
	ended := false
	err := r.do(func() {
		ended = r.endForBanLocked(userID)
	})
	return err == nil && ended
}

// MemberIDs 返回当前占用房间座位的用户 ID（含离线托管、待重连）。
func (m *Manager) MemberIDs() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	userIDs := make([]string, 0, len(m.userRoom))
	for userID := range m.userRoom {
		userIDs = append(userIDs, userID)
	}
	return userIDs
}

// Shutdown 停止全部房间 actor，但保留 Redis 快照，供下次启动恢复。
// 与解散不同，Shutdown 不写 tombstone、不删除快照。
func (m *Manager) Shutdown() {
	m.mu.Lock()
	rooms := make([]*Room, 0, len(m.rooms))
	for _, r := range m.rooms {
		rooms = append(rooms, r)
	}
	m.mu.Unlock()
	for _, r := range rooms {
		_ = r.do(func() { r.stopping = true })
		// 等待 actor 退出并刷完最后一次快照，避免优雅停机时丢失最新状态。
		r.waitStopped()
	}
}

// Owns 报告房间是否由本进程承载。
func (m *Manager) Owns(roomID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.rooms[roomID]
	return ok
}

// RoomOf 返回用户当前所在房间；不在任何房间时返回空字符串。
func (m *Manager) RoomOf(userID string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.userRoom[userID]
}

func (m *Manager) roomFor(userID, roomID string) *Room {
	m.mu.Lock()
	defer m.mu.Unlock()
	id, ok := m.userRoom[userID]
	if !ok || (roomID != "" && roomID != id) {
		return nil
	}
	return m.rooms[id]
}

func (m *Manager) clearUserRoom(userID, roomID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.userRoom[userID] == roomID {
		delete(m.userRoom, userID)
	}
}

// removeRoom 是房间解散后的回调，清理房号、用户映射与测试房登记。
func (m *Manager) removeRoom(roomID string) {
	m.mu.Lock()
	r := m.rooms[roomID]
	delete(m.rooms, roomID)
	for userID, id := range m.userRoom {
		if id == roomID {
			delete(m.userRoom, userID)
		}
	}
	m.mu.Unlock()
	if r != nil && r.isTest {
		m.removeTestRoom(r.competitionID, roomID)
	}
}

// abortRoom 在建房失败时终止已启动的 actor 并写入墓碑快照，
// 避免协程泄漏，也避免重启后把创建失败的房间从快照里恢复出来。
func (m *Manager) abortRoom(r *Room, roomID string) {
	if stopErr := r.do(func() {
		r.persistTombstone()
		r.stopping = true
	}); stopErr != nil {
		// actor 已退出（例如发生 panic）时兜底清理本地映射。
		m.removeRoom(roomID)
	}
	m.notifyRemoved(roomID)
}

// notifyRemoved 在房间彻底消失后清理集群元数据。
func (m *Manager) notifyRemoved(roomID string) {
	if m.opts.OnRoomRemoved != nil {
		m.opts.OnRoomRemoved(roomID)
	}
}

// newRoomID 生成 6 位数字房号。
func newRoomID() (string, error) {
	var buf [4]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	n := binary.BigEndian.Uint32(buf[:])%900000 + 100000
	return strconv.FormatUint(uint64(n), 10), nil
}
