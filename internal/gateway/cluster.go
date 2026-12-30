package gateway

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/protobuf/proto"

	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/alert"
	"github.com/muque777777/daer_code/internal/cluster"
	"github.com/muque777777/daer_code/internal/matchpool"
	"github.com/muque777777/daer_code/internal/protocol"
	"github.com/muque777777/daer_code/internal/room"
)

const (
	remoteLookupTimeout = 2 * time.Second
	// ownerCacheTTL 缓存房间属主路由，避免每条指令都查一次 Redis。
	ownerCacheTTL = 3 * time.Second
	// outboundBuffer 是跨节点下行帧的异步队列长度。
	outboundBuffer = 1024
)

// frameSink 是下行帧的最终写入端，由 *Session 实现。
type frameSink interface {
	SendFrame(kind protocol.Kind, epoch uint16, seq uint32, payload []byte) error
}

// sessionDirectory 维护本节点 sessionID 到连接的映射，用于投递跨节点下行帧。
// conns 按连接级 ID 索引，同一登录会话的多条连接可分别定位。
type sessionDirectory struct {
	mu       sync.RWMutex
	sinks    map[string]frameSink
	sessions map[string]*Session
	conns    map[string]*Session
	users    map[string]string
}

func newSessionDirectory() *sessionDirectory {
	return &sessionDirectory{
		sinks:    make(map[string]frameSink),
		sessions: make(map[string]*Session),
		conns:    make(map[string]*Session),
		users:    make(map[string]string),
	}
}

// register 绑定 sessionID 到下行帧写入端，供跨节点路由投递使用。
func (d *sessionDirectory) register(sessionID string, sink frameSink) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.sinks[sessionID] = sink
}

// addSession 在 Hello 校验通过后登记会话，并维护 userID 到最新 sessionID 的索引。
func (d *sessionDirectory) addSession(session *Session) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.sinks[session.sessionID] = session
	d.sessions[session.sessionID] = session
	d.conns[session.connID] = session
	d.users[session.userID] = session.sessionID
}

// removeSession 注销会话；只有仍指向该连接时才清理，避免误删同账号的新连接。
func (d *sessionDirectory) removeSession(session *Session) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.sinks[session.sessionID] == session {
		delete(d.sinks, session.sessionID)
	}
	if d.sessions[session.sessionID] == session {
		delete(d.sessions, session.sessionID)
	}
	if d.conns[session.connID] == session {
		delete(d.conns, session.connID)
	}
	// 同一账号重连后 sessionID 不变，只有当前登记的会话已被移除时才清理用户索引，
	// 避免旧连接的清理误删新连接。
	if current, ok := d.sessions[d.users[session.userID]]; !ok || current == session {
		delete(d.users, session.userID)
	}
}

// getByUser 返回本节点该账号当前连接；账号不在线时返回 nil。
func (d *sessionDirectory) getByUser(userID string) *Session {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.sessions[d.users[userID]]
}

// allByUser 返回本节点该账号的全部连接；封禁广播需要关闭所有残留连接。
func (d *sessionDirectory) allByUser(userID string) []*Session {
	d.mu.RLock()
	defer d.mu.RUnlock()
	sessions := make([]*Session, 0, 1)
	for _, session := range d.sessions {
		if session.userID == userID {
			sessions = append(sessions, session)
		}
	}
	return sessions
}

// userIDs 返回本节点当前在线的去重账号 ID，供封禁兜底扫描。
func (d *sessionDirectory) userIDs() []string {
	d.mu.RLock()
	defer d.mu.RUnlock()
	seen := make(map[string]struct{}, len(d.sessions))
	userIDs := make([]string, 0, len(d.sessions))
	for _, session := range d.sessions {
		if _, ok := seen[session.userID]; ok {
			continue
		}
		seen[session.userID] = struct{}{}
		userIDs = append(userIDs, session.userID)
	}
	return userIDs
}

// get 返回本节点指定 sessionID 的会话；已断开时返回 nil。
func (d *sessionDirectory) get(sessionID string) *Session {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.sessions[sessionID]
}

// getConn 返回本节点指定连接级 ID 的会话；已断开时返回 nil。
func (d *sessionDirectory) getConn(connID string) *Session {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.conns[connID]
}

// all 返回本节点全部在线会话，供下线广播使用。
func (d *sessionDirectory) all() []*Session {
	d.mu.RLock()
	defer d.mu.RUnlock()
	sessions := make([]*Session, 0, len(d.sessions))
	for _, session := range d.sessions {
		sessions = append(sessions, session)
	}
	return sessions
}

// snapshot 返回本节点在线会话；roomLookup 用于补充用户当前房间。
func (d *sessionDirectory) snapshot(router Router) []SessionView {
	d.mu.RLock()
	sessions := make([]*Session, 0, len(d.sessions))
	for _, session := range d.sessions {
		sessions = append(sessions, session)
	}
	d.mu.RUnlock()

	lookup, _ := router.(interface{ RoomOf(string) string })
	views := make([]SessionView, 0, len(sessions))
	for _, session := range sessions {
		lastSeen := session.LastSeenAt()
		if lastSeen.IsZero() {
			lastSeen = session.ConnectedAt()
		}
		view := SessionView{
			UserID:      session.userID,
			Nickname:    session.Nickname(),
			SessionID:   session.sessionID,
			ConnectedAt: session.ConnectedAt(),
			LastSeenAt:  lastSeen,
		}
		if lookup != nil {
			view.RoomID = lookup.RoomOf(session.userID)
		}
		views = append(views, view)
	}
	return views
}

func (d *sessionDirectory) deliver(sessionID string, kind protocol.Kind, epoch uint16, seq uint32, payload []byte) bool {
	d.mu.RLock()
	sink := d.sinks[sessionID]
	d.mu.RUnlock()
	if sink == nil {
		return false
	}
	_ = sink.SendFrame(kind, epoch, seq, payload)
	return true
}

// ClusterRouter 在本地房间与远端属主节点之间路由指令，并把跨节点下行帧交给本节点连接。
// local 为空表示纯路由网关：不承载房间 actor，建房与所有房间指令都转发给 room 节点。
type ClusterRouter struct {
	local *room.Manager
	node  *cluster.Node
	log   *slog.Logger

	mu        sync.Mutex
	userRooms map[string]string
	// owners 缓存 roomID -> 属主节点，减少跨节点指令的 Redis 查询。
	owners map[string]ownerEntry
	// outbox 把跨节点下行帧从房间 actor 中解耦，避免 Redis 抖动阻塞出牌指令。
	outbox    chan outboundFrame
	outboxRun sync.Once
	dir       *sessionDirectory
	// competitionCheck 校验建房者是否是比赛的有效成员；nil 表示不校验。
	competitionCheck func(ctx context.Context, competitionID, userID string) (bool, error)
	// roomNodes 是可选房间节点列表，建房按轮询选择；为空时使用本节点。
	roomNodes []string
	nextNode  atomic.Uint64
	// alert 用于转发失败、队列丢弃等需要人工关注的异常；nil 时只写日志。
	alert *alert.Notifier
	// pool 是跨节点匹配池；为空时匹配模式不可用。
	pool *matchpool.Pool
}

// SetMatchPool 注入匹配池，并同步给本节点房间管理器用于匹配房摘要更新。
func (r *ClusterRouter) SetMatchPool(pool *matchpool.Pool) {
	r.pool = pool
	if r.local != nil {
		r.local.SetMatchPool(pool)
	}
}

// SetAlertNotifier 设置关键异常告警器；未设置时只写日志。
func (r *ClusterRouter) SetAlertNotifier(notifier *alert.Notifier) {
	r.alert = notifier
}

func NewClusterRouter(local *room.Manager, node *cluster.Node, log *slog.Logger) *ClusterRouter {
	if log == nil {
		log = slog.Default()
	}
	return &ClusterRouter{
		local:     local,
		node:      node,
		log:       log,
		userRooms: make(map[string]string),
		owners:    make(map[string]ownerEntry),
		outbox:    make(chan outboundFrame, outboundBuffer),
	}
}

type ownerEntry struct {
	nodeID  string
	expires time.Time
}

type outboundFrame struct {
	target string
	frame  cluster.Frame
}

// BindSessions 由 gateway.Server 在构造时调用，完成帧投递回路。
func (r *ClusterRouter) BindSessions(dir *sessionDirectory) {
	r.dir = dir
	r.node.SetFrameHandler(func(frame cluster.Frame) {
		dir.deliver(frame.SessionID, protocol.Kind(frame.Kind), frame.Epoch, frame.Seq, frame.Payload)
	})
}

// SetCompetitionChecker 设置比赛成员校验；未设置时允许创建比赛房。
func (r *ClusterRouter) SetCompetitionChecker(check func(ctx context.Context, competitionID, userID string) (bool, error)) {
	r.competitionCheck = check
}

// SetRoomNodes 设置可承接建房与房间 actor 的节点列表；为空表示由本节点承载。
func (r *ClusterRouter) SetRoomNodes(nodes []string) {
	r.roomNodes = append([]string(nil), nodes...)
}

// localOwns 报告房间是否由本节点承载；纯路由网关 local 为空。
func (r *ClusterRouter) localOwns(roomID string) bool {
	return r.local != nil && r.local.Owns(roomID)
}

// pickRoomNode 为新房选择承载节点：未配置 roomNodes 时使用本节点。
// 从轮询起点开始跳过已失联节点，避免建房指令投递到停止或重启中的 room 进程后超时。
func (r *ClusterRouter) pickRoomNode(ctx context.Context) (string, error) {
	if len(r.roomNodes) == 0 {
		if r.local != nil {
			return r.node.ID(), nil
		}
		return "", &cluster.CodedError{
			ErrorCode: int32(daerapi.ErrorCode_ERROR_CODE_INTERNAL),
			Message:   "no room node available",
		}
	}
	n := r.nextNode.Add(1)
	start := int((n - 1) % uint64(len(r.roomNodes)))
	fallback := r.roomNodes[start]
	unknown := false
	for i := 0; i < len(r.roomNodes); i++ {
		candidate := r.roomNodes[(start+i)%len(r.roomNodes)]
		alive, err := r.node.Registry().NodeAlive(ctx, candidate)
		if err != nil {
			// 存活查询失败时保留原候选，交由后续发布报错，避免注册表抖动直接拒绝建房。
			unknown = true
			continue
		}
		if alive {
			return candidate, nil
		}
	}
	if unknown {
		return fallback, nil
	}
	return "", &cluster.CodedError{
		ErrorCode: int32(daerapi.ErrorCode_ERROR_CODE_INTERNAL),
		Message:   "no room node available",
	}
}

func (r *ClusterRouter) Create(ctx context.Context, conn room.Conn, req *daerapi.CreateRoomRequest) error {
	userID := conn.UserID()
	if compID := req.GetCompetitionId(); compID != "" && r.competitionCheck != nil {
		ok, err := r.competitionCheck(ctx, compID, userID)
		if err != nil {
			return err
		}
		if !ok {
			return room.ErrCompetitionRequired
		}
	}
	if roomID := r.roomOf(userID); roomID != "" {
		// 缓存可能指向已被移出的旧房间，先向属主确认成员关系。
		state, err := r.confirmRoom(ctx, userID, roomID)
		if err != nil {
			return err
		}
		if state == roomConfirmInRoom {
			return room.ErrAlreadyInRoom
		}
		r.forget(userID)
	}

	target, err := r.pickRoomNode(ctx)
	if err != nil {
		return err
	}
	if r.local != nil && target == r.node.ID() {
		if err := r.local.Create(ctx, conn, req); err != nil {
			return err
		}
		if roomID := r.local.RoomOf(userID); roomID != "" {
			r.remember(userID, roomID)
		}
		return nil
	}

	payload, err := proto.Marshal(req)
	if err != nil {
		return err
	}
	cmd := r.command(cluster.OpCreate, conn, "")
	cmd.Create = payload
	roomID, err := r.node.SendCommandRoom(ctx, target, cmd)
	if err != nil {
		return err
	}
	if roomID != "" {
		r.remember(userID, roomID)
	}
	return nil
}

// Match 在 Redis 匹配池中寻找可用匹配房；找不到时创建新房。
// 同配置的匹配决策由分布式锁串行化，避免并发把同一房间挤爆。
func (r *ClusterRouter) Match(ctx context.Context, conn room.Conn, req *daerapi.MatchRoomRequest) error {
	if r.pool == nil {
		return room.ErrMatchUnavailable
	}
	userID := conn.UserID()
	if cur := r.roomOf(userID); cur != "" {
		state, err := r.confirmRoom(ctx, userID, cur)
		if err != nil {
			return err
		}
		if state == roomConfirmInRoom {
			return room.ErrAlreadyInRoom
		}
		r.forget(userID)
	}
	// 匹配场退出后保留的座位优先：本场结束前重新匹配直接回原房原座并取消托管。
	if reserve, ok, err := r.pool.GetReserve(ctx, userID); err == nil && ok {
		joinErr := r.Join(ctx, conn, reserve.RoomID, 0, 0, room.JoinInfo{})
		_ = r.pool.ClearReserve(ctx, userID, reserve.RoomID)
		if joinErr == nil {
			return nil
		}
		if errors.Is(joinErr, room.ErrAlreadyInRoom) {
			return joinErr
		}
		// 原房间已结束或已解散：清理预留后继续正常匹配。
	}
	fingerprint := room.MatchFingerprint(req)
	err := r.pool.WithLock(ctx, fingerprint, func() error {
		candidates, err := r.pool.Candidates(ctx, fingerprint, req.GetAvoidRoomId())
		if err != nil {
			return room.ErrMatchUnavailable
		}
		var joinErr error
		for _, meta := range candidates {
			if meta.Status != room.StatusWaiting || meta.Members >= 3 || meta.Online != meta.Members || meta.Bots > 0 {
				continue
			}
			if meta.NodeID != "" {
				alive, aliveErr := r.node.Registry().NodeAlive(ctx, meta.NodeID)
				if aliveErr == nil && !alive {
					_ = r.pool.RemoveRoom(ctx, meta.RoomID)
					continue
				}
			}
			if err := r.Join(ctx, conn, meta.RoomID, req.GetLat(), req.GetLng(), room.JoinInfo{}); err == nil {
				return nil
			} else if errors.Is(err, room.ErrAlreadyInRoom) {
				return err
			} else if matchJoinGone(err) {
				_ = r.pool.RemoveRoom(ctx, meta.RoomID)
				continue
			} else if joinErr == nil {
				joinErr = err
			}
		}
		if joinErr != nil {
			return joinErr
		}
		return r.createMatchRoom(ctx, conn, req)
	})
	if err != nil {
		return err
	}
	return nil
}

// matchJoinGone 判断候选房间是否已不再可加入，需要从匹配池剔除后继续尝试。
// 跨节点错误只保留稳定错误码，需要同时识别 CodedError。
func matchJoinGone(err error) bool {
	if errors.Is(err, room.ErrRoomFull) ||
		errors.Is(err, room.ErrRoomStarted) ||
		errors.Is(err, room.ErrRoomDissolved) ||
		errors.Is(err, room.ErrRoomNotFound) {
		return true
	}
	code, ok := codedErrorCode(err)
	if !ok {
		return false
	}
	switch code {
	case daerapi.ErrorCode_ERROR_CODE_ROOM_FULL,
		daerapi.ErrorCode_ERROR_CODE_ROOM_NOT_READY,
		daerapi.ErrorCode_ERROR_CODE_ROOM_DISSOLVED,
		daerapi.ErrorCode_ERROR_CODE_ROOM_NOT_FOUND:
		return true
	default:
		return false
	}
}

// codedErrorCode 提取跨节点错误码；非 CodedError 返回 false。
func codedErrorCode(err error) (daerapi.ErrorCode, bool) {
	var coded *cluster.CodedError
	if errors.As(err, &coded) {
		return daerapi.ErrorCode(coded.ErrorCode), true
	}
	return daerapi.ErrorCode_ERROR_CODE_UNSPECIFIED, false
}

// isRoomNotFound 判断错误是否表示房间已不存在，本地错误与跨节点错误码都覆盖。
func isRoomNotFound(err error) bool {
	if errors.Is(err, room.ErrRoomNotFound) {
		return true
	}
	code, ok := codedErrorCode(err)
	return ok && code == daerapi.ErrorCode_ERROR_CODE_ROOM_NOT_FOUND
}

// createMatchRoom 在选中的房间节点创建匹配房并登记用户路由。
func (r *ClusterRouter) createMatchRoom(ctx context.Context, conn room.Conn, req *daerapi.MatchRoomRequest) error {
	userID := conn.UserID()
	target, err := r.pickRoomNode(ctx)
	if err != nil {
		return err
	}
	if r.local != nil && target == r.node.ID() {
		if err := r.local.CreateMatch(ctx, conn, req); err != nil {
			return err
		}
		if roomID := r.local.RoomOf(userID); roomID != "" {
			r.remember(userID, roomID)
		}
		return nil
	}
	payload, err := proto.Marshal(req)
	if err != nil {
		return err
	}
	cmd := r.command(cluster.OpCreateMatch, conn, "")
	cmd.Match = payload
	roomID, err := r.node.SendCommandRoom(ctx, target, cmd)
	if err != nil {
		return err
	}
	if roomID != "" {
		r.remember(userID, roomID)
	}
	return nil
}

// ChangeTable 场结束后离开当前牌桌；匹配房会立即用原配置重新匹配。
func (r *ClusterRouter) ChangeTable(ctx context.Context, conn room.Conn) error {
	userID := conn.UserID()
	roomID := r.roomOf(userID)
	if roomID == "" {
		return room.ErrNotInRoom
	}
	var matchReq *daerapi.MatchRoomRequest
	if r.pool != nil {
		if meta, ok, err := r.pool.GetRoom(ctx, roomID); err == nil && ok && meta.Match {
			matchReq = &daerapi.MatchRoomRequest{}
			if len(meta.Request) > 0 {
				if proto.Unmarshal(meta.Request, matchReq) != nil {
					matchReq = &daerapi.MatchRoomRequest{}
				}
			}
			matchReq.AvoidRoomId = roomID
		}
	}
	if r.localOwns(roomID) {
		if err := r.local.ChangeTable(ctx, conn); err != nil {
			return err
		}
	} else {
		owner, err := r.ownerOf(ctx, roomID)
		if err != nil {
			return err
		}
		cmd := r.command(cluster.OpChangeTable, conn, roomID)
		if err := r.node.SendCommand(ctx, owner, cmd); err != nil {
			return err
		}
	}
	r.forget(userID)
	if matchReq == nil {
		return nil
	}
	return r.Match(ctx, conn, matchReq)
}

// SetTrustee 设置服务端托管模式。
func (r *ClusterRouter) SetTrustee(ctx context.Context, conn room.Conn, req *daerapi.SetTrusteeRequest, clientMsgID string) error {
	cmd := r.command(cluster.OpSetTrustee, conn, "")
	cmd.ClientMsgID = clientMsgID
	cmd.TrusteeEnabled = req.GetEnabled()
	cmd.TrusteeMode = req.GetMode()
	return r.dispatch(ctx, conn.UserID(), cmd)
}

func (r *ClusterRouter) Join(ctx context.Context, conn room.Conn, roomID string, lat, lng float64, info room.JoinInfo) error {
	// 已缓存其他房间时先确认成员关系，避免掉线移出后仍被旧映射阻塞。
	if cur := r.roomOf(conn.UserID()); cur != "" && cur != roomID {
		state, err := r.confirmRoom(ctx, conn.UserID(), cur)
		if err != nil {
			return err
		}
		if state == roomConfirmInRoom {
			return room.ErrAlreadyInRoom
		}
		r.forget(conn.UserID())
	}
	if r.localOwns(roomID) {
		if err := r.local.Join(ctx, conn, roomID, lat, lng, info); err != nil {
			if isRoomNotFound(err) {
				r.forget(conn.UserID())
			}
			return err
		}
		r.remember(conn.UserID(), roomID)
		return nil
	}
	owner, err := r.ownerOf(ctx, roomID)
	if err != nil {
		if isRoomNotFound(err) {
			r.forget(conn.UserID())
		}
		return err
	}
	cmd := r.command(cluster.OpJoin, conn, roomID)
	cmd.Lat = lat
	cmd.Lng = lng
	cmd.JoinSource = info.Source
	cmd.InviterNickname = info.InviterNickname
	if err := r.node.SendCommand(ctx, owner, cmd); err != nil {
		if isRoomNotFound(err) {
			r.forget(conn.UserID())
		}
		return err
	}
	r.remember(conn.UserID(), roomID)
	return nil
}

func (r *ClusterRouter) Leave(ctx context.Context, conn room.Conn, roomID, clientMsgID string) error {
	if r.localOwns(roomID) {
		err := r.local.Leave(ctx, conn, roomID, clientMsgID)
		if err == nil {
			r.forget(conn.UserID())
		}
		return err
	}
	owner, err := r.ownerOf(ctx, roomID)
	if err != nil {
		return err
	}
	cmd := r.command(cluster.OpLeave, conn, roomID)
	cmd.ClientMsgID = clientMsgID
	if err := r.node.SendCommand(ctx, owner, cmd); err != nil {
		return err
	}
	r.forget(conn.UserID())
	return nil
}

func (r *ClusterRouter) Ready(ctx context.Context, conn room.Conn, ready bool, clientMsgID string) error {
	cmd := r.command(cluster.OpReady, conn, "")
	cmd.Ready = ready
	cmd.ClientMsgID = clientMsgID
	return r.dispatch(ctx, conn.UserID(), cmd)
}

func (r *ClusterRouter) Dissolve(ctx context.Context, conn room.Conn, roomID, clientMsgID string) error {
	cmd := r.command(cluster.OpDissolve, conn, roomID)
	cmd.ClientMsgID = clientMsgID
	if err := r.dispatch(ctx, conn.UserID(), cmd); err != nil {
		return err
	}
	r.forgetRoom(roomID)
	return nil
}

func (r *ClusterRouter) VoteDissolve(ctx context.Context, conn room.Conn, roomID string, agree bool, clientMsgID string) error {
	cmd := r.command(cluster.OpVoteDissolve, conn, roomID)
	cmd.Agree = agree
	cmd.ClientMsgID = clientMsgID
	return r.dispatch(ctx, conn.UserID(), cmd)
}

func (r *ClusterRouter) VoteKick(ctx context.Context, conn room.Conn, roomID, targetUserID string, agree bool, clientMsgID string) error {
	cmd := r.command(cluster.OpVoteKick, conn, roomID)
	cmd.TargetUserID = targetUserID
	cmd.Agree = agree
	cmd.ClientMsgID = clientMsgID
	return r.dispatch(ctx, conn.UserID(), cmd)
}

func (r *ClusterRouter) LocationConfirm(ctx context.Context, conn room.Conn, clientMsgID string) error {
	cmd := r.command(cluster.OpLocationConfirm, conn, "")
	cmd.ClientMsgID = clientMsgID
	return r.dispatch(ctx, conn.UserID(), cmd)
}

// RefreshProfile 把资料变更后的昵称推送到用户所在房间；
// 用户不在房间时返回 room.ErrNotInRoom，由调用方忽略。
func (r *ClusterRouter) RefreshProfile(ctx context.Context, userID, nickname string) error {
	cmd := cluster.Command{Op: cluster.OpProfileUpdate, UserID: userID, Nickname: nickname}
	return r.dispatch(ctx, userID, cmd)
}

func (r *ClusterRouter) Resync(ctx context.Context, conn room.Conn, roomID string, epoch, lastSeq uint32) error {
	cmd := r.command(cluster.OpResync, conn, roomID)
	cmd.Epoch = epoch
	cmd.Seq = lastSeq
	if r.localOwns(roomID) {
		if err := r.local.Resync(ctx, conn, roomID, epoch, lastSeq); err != nil {
			return err
		}
		r.remember(conn.UserID(), roomID)
		return nil
	}
	owner, err := r.ownerOf(ctx, roomID)
	if err != nil {
		return err
	}
	if err := r.node.SendCommand(ctx, owner, cmd); err != nil {
		return err
	}
	r.remember(conn.UserID(), roomID)
	return nil
}

func (r *ClusterRouter) Ack(conn room.Conn, epoch, seq uint32) {
	roomID := r.roomOf(conn.UserID())
	if roomID == "" {
		return
	}
	if r.localOwns(roomID) {
		r.local.Ack(conn, epoch, seq)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), remoteLookupTimeout)
	defer cancel()
	owner, err := r.ownerOf(ctx, roomID)
	if err != nil {
		return
	}
	cmd := r.command(cluster.OpAck, conn, roomID)
	cmd.Epoch = epoch
	cmd.Seq = seq
	if err := r.node.Send(ctx, owner, cmd); err != nil {
		r.log.Warn("forward ack failed", "room_id", roomID, "error", err)
	}
}

func (r *ClusterRouter) Game(ctx context.Context, conn room.Conn, cmd *daerapi.GameCmd) error {
	payload, err := proto.Marshal(cmd)
	if err != nil {
		return err
	}
	forward := r.command(cluster.OpGame, conn, "")
	forward.Game = payload
	return r.dispatch(ctx, conn.UserID(), forward)
}

func (r *ClusterRouter) Disconnect(conn room.Conn) {
	roomID := r.roomOf(conn.UserID())
	if roomID == "" {
		return
	}
	if r.localOwns(roomID) {
		r.local.Disconnect(conn)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), remoteLookupTimeout)
	defer cancel()
	owner, err := r.ownerOf(ctx, roomID)
	if err != nil {
		return
	}
	if err := r.node.Send(ctx, owner, r.command(cluster.OpDisconnect, conn, roomID)); err != nil {
		r.log.Warn("forward disconnect failed", "room_id", roomID, "error", err)
	}
}

// Execute 在房间属主节点上执行远程指令；实现 cluster.Executor。
// 建房成功时返回新房号，供网关记录用户与房间的绑定。
func (r *ClusterRouter) Execute(ctx context.Context, cmd cluster.Command) (string, error) {
	if r.log != nil {
		r.log.Debug("room command",
			"op", cmd.Op, "room_id", cmd.RoomID, "user_id", cmd.UserID,
			"session_id", cmd.SessionID, "req_id", cmd.Seq)
	}
	if r.local == nil {
		return "", &cluster.CodedError{
			ErrorCode: int32(daerapi.ErrorCode_ERROR_CODE_INTERNAL),
			Message:   "node has no local room manager",
		}
	}
	conn := &remoteConn{router: r, node: r.node, userID: cmd.UserID, sessionID: cmd.SessionID, connID: cmd.ConnID, nickname: cmd.Nickname, avatar: cmd.AvatarURL, clientIP: cmd.ClientIP, nodeID: cmd.From}
	var (
		roomID string
		err    error
	)
	switch cmd.Op {
	case cluster.OpCreate:
		create := &daerapi.CreateRoomRequest{}
		if decodeErr := proto.Unmarshal(cmd.Create, create); decodeErr != nil {
			return "", &cluster.CodedError{
				ErrorCode: int32(daerapi.ErrorCode_ERROR_CODE_ILLEGAL_ACTION),
				Message:   "invalid create room request",
			}
		}
		if err = r.local.Create(ctx, conn, create); err == nil {
			roomID = r.local.RoomOf(cmd.UserID)
		}
	case cluster.OpCreateMatch:
		match := &daerapi.MatchRoomRequest{}
		if decodeErr := proto.Unmarshal(cmd.Match, match); decodeErr != nil {
			return "", &cluster.CodedError{
				ErrorCode: int32(daerapi.ErrorCode_ERROR_CODE_ILLEGAL_ACTION),
				Message:   "invalid match room request",
			}
		}
		if err = r.local.CreateMatch(ctx, conn, match); err == nil {
			roomID = r.local.RoomOf(cmd.UserID)
		}
	case cluster.OpChangeTable:
		err = r.local.ChangeTable(ctx, conn)
	case cluster.OpSetTrustee:
		err = r.local.SetTrustee(ctx, conn, &daerapi.SetTrusteeRequest{
			Enabled: cmd.TrusteeEnabled,
			Mode:    cmd.TrusteeMode,
		}, cmd.ClientMsgID)
	case cluster.OpJoin:
		err = r.local.Join(ctx, conn, cmd.RoomID, cmd.Lat, cmd.Lng, room.JoinInfo{
			Source:          cmd.JoinSource,
			InviterNickname: cmd.InviterNickname,
		})
	case cluster.OpLeave:
		err = r.local.Leave(ctx, conn, cmd.RoomID, cmd.ClientMsgID)
	case cluster.OpReady:
		err = r.local.Ready(ctx, conn, cmd.Ready, cmd.ClientMsgID)
	case cluster.OpDissolve:
		err = r.local.Dissolve(ctx, conn, cmd.RoomID, cmd.ClientMsgID)
	case cluster.OpVoteDissolve:
		err = r.local.VoteDissolve(ctx, conn, cmd.RoomID, cmd.Agree, cmd.ClientMsgID)
	case cluster.OpVoteKick:
		err = r.local.VoteKick(ctx, conn, cmd.RoomID, cmd.TargetUserID, cmd.Agree, cmd.ClientMsgID)
	case cluster.OpLocationConfirm:
		err = r.local.LocationConfirm(ctx, conn, cmd.ClientMsgID)
	case cluster.OpResync:
		err = r.local.Resync(ctx, conn, cmd.RoomID, cmd.Epoch, cmd.Seq)
	case cluster.OpGame:
		game := &daerapi.GameCmd{}
		if decodeErr := proto.Unmarshal(cmd.Game, game); decodeErr != nil {
			return "", &cluster.CodedError{
				ErrorCode: int32(daerapi.ErrorCode_ERROR_CODE_ILLEGAL_ACTION),
				Message:   "invalid game command",
			}
		}
		err = r.local.Game(ctx, conn, game)
	case cluster.OpDisconnect:
		r.local.Disconnect(conn)
	case cluster.OpAck:
		r.local.Ack(conn, cmd.Epoch, cmd.Seq)
	case cluster.OpUserRoom:
		roomID = r.local.RoomOf(cmd.UserID)
	case cluster.OpProfileUpdate:
		err = r.local.RefreshProfile(ctx, cmd.UserID, cmd.Nickname)
	default:
		return "", &cluster.CodedError{
			ErrorCode: int32(daerapi.ErrorCode_ERROR_CODE_ILLEGAL_ACTION),
			Message:   "unsupported remote command",
		}
	}
	if err != nil {
		return "", &cluster.CodedError{ErrorCode: int32(room.Code(err)), Message: err.Error()}
	}
	return roomID, nil
}

// dispatch 对用户所在房间执行指令：本地直接执行，远端转发并等待结果。
func (r *ClusterRouter) dispatch(ctx context.Context, userID string, cmd cluster.Command) error {
	roomID := cmd.RoomID
	if roomID == "" {
		roomID = r.roomOf(userID)
		if roomID == "" {
			return room.ErrNotInRoom
		}
		cmd.RoomID = roomID
	}
	if r.localOwns(roomID) {
		if err := r.localCommand(ctx, cmd); err != nil {
			if isRoomNotFound(err) {
				r.forget(userID)
			}
			return err
		}
		return nil
	}
	owner, err := r.ownerOf(ctx, roomID)
	if err != nil {
		if isRoomNotFound(err) {
			r.forget(userID)
		}
		return err
	}
	if err := r.node.SendCommand(ctx, owner, cmd); err != nil {
		if isRoomNotFound(err) {
			r.forget(userID)
		}
		return err
	}
	return nil
}

// localCommand 在本地房间执行无 Conn 契约变化的指令；Ack 不返回错误。
func (r *ClusterRouter) localCommand(ctx context.Context, cmd cluster.Command) error {
	conn := identityConn{userID: cmd.UserID, sessionID: cmd.SessionID, nickname: cmd.Nickname, avatar: cmd.AvatarURL, clientIP: cmd.ClientIP}
	switch cmd.Op {
	case cluster.OpReady:
		return r.local.Ready(ctx, conn, cmd.Ready, cmd.ClientMsgID)
	case cluster.OpLocationConfirm:
		return r.local.LocationConfirm(ctx, conn, cmd.ClientMsgID)
	case cluster.OpDissolve:
		return r.local.Dissolve(ctx, conn, cmd.RoomID, cmd.ClientMsgID)
	case cluster.OpVoteDissolve:
		return r.local.VoteDissolve(ctx, conn, cmd.RoomID, cmd.Agree, cmd.ClientMsgID)
	case cluster.OpVoteKick:
		return r.local.VoteKick(ctx, conn, cmd.RoomID, cmd.TargetUserID, cmd.Agree, cmd.ClientMsgID)
	case cluster.OpGame:
		game := &daerapi.GameCmd{}
		if err := proto.Unmarshal(cmd.Game, game); err != nil {
			return &cluster.CodedError{
				ErrorCode: int32(daerapi.ErrorCode_ERROR_CODE_ILLEGAL_ACTION),
				Message:   "invalid game command",
			}
		}
		return r.local.Game(ctx, conn, game)
	case cluster.OpSetTrustee:
		return r.local.SetTrustee(ctx, conn, &daerapi.SetTrusteeRequest{
			Enabled: cmd.TrusteeEnabled,
			Mode:    cmd.TrusteeMode,
		}, cmd.ClientMsgID)
	case cluster.OpAck:
		r.local.Ack(conn, cmd.Epoch, cmd.Seq)
		return nil
	case cluster.OpProfileUpdate:
		return r.local.RefreshProfile(ctx, cmd.UserID, cmd.Nickname)
	default:
		return &cluster.CodedError{
			ErrorCode: int32(daerapi.ErrorCode_ERROR_CODE_ILLEGAL_ACTION),
			Message:   "unsupported local command",
		}
	}
}

// ownerOf 查询并校验房间属主节点；属主失联时视为房间不存在。
// 查询结果按 ownerCacheTTL 缓存，避免高频指令每次都访问 Redis。
func (r *ClusterRouter) ownerOf(ctx context.Context, roomID string) (string, error) {
	if owner, ok := r.cachedOwner(roomID); ok {
		return owner, nil
	}
	owner, err := r.node.Registry().RoomOwner(ctx, roomID)
	if err != nil {
		return "", &cluster.CodedError{
			ErrorCode: int32(daerapi.ErrorCode_ERROR_CODE_INTERNAL),
			Message:   "room routing lookup failed",
		}
	}
	if owner == "" || owner == r.node.ID() {
		return "", room.ErrRoomNotFound
	}
	alive, err := r.node.Registry().NodeAlive(ctx, owner)
	if err != nil {
		return "", &cluster.CodedError{
			ErrorCode: int32(daerapi.ErrorCode_ERROR_CODE_INTERNAL),
			Message:   "room owner lookup failed",
		}
	}
	if !alive {
		return "", room.ErrRoomNotFound
	}
	r.cacheOwner(roomID, owner)
	return owner, nil
}

func (r *ClusterRouter) cachedOwner(roomID string) (string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, ok := r.owners[roomID]
	if !ok || time.Now().After(entry.expires) {
		if ok {
			delete(r.owners, roomID)
		}
		return "", false
	}
	return entry.nodeID, true
}

func (r *ClusterRouter) cacheOwner(roomID, owner string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.owners[roomID] = ownerEntry{nodeID: owner, expires: time.Now().Add(ownerCacheTTL)}
}

// enqueueFrame 把下行帧放入异步队列；队列拥塞时直接丢弃该帧，
// 客户端会因 seq 缺口触发 resync。非阻塞入队避免拖慢房间 actor。
func (r *ClusterRouter) enqueueFrame(target string, frame cluster.Frame) {
	r.outboxRun.Do(func() { go r.outboxLoop() })
	select {
	case r.outbox <- outboundFrame{target: target, frame: frame}:
	default:
		r.log.Warn("outbound queue congested, dropping frame",
			"target", target, "session_id", frame.SessionID, "seq", frame.Seq)
		r.alert.Fire("queue_drop", "outbound queue congested, dropping frame",
			"target", target, "session_id", frame.SessionID, "seq", frame.Seq)
	}
}

func (r *ClusterRouter) outboxLoop() {
	for item := range r.outbox {
		ctx, cancel := context.WithTimeout(context.Background(), remoteLookupTimeout)
		if err := r.node.PublishFrame(ctx, item.target, item.frame); err != nil {
			r.log.Warn("publish frame failed",
				"target", item.target, "session_id", item.frame.SessionID, "error", err)
			r.alert.Fire("forward_failed", "publish frame failed",
				"target", item.target, "session_id", item.frame.SessionID, "error", err)
		}
		cancel()
	}
}

func (r *ClusterRouter) command(op string, conn room.Conn, roomID string) cluster.Command {
	cmd := cluster.Command{
		Op:        op,
		UserID:    conn.UserID(),
		SessionID: conn.SessionID(),
		ConnID:    connIDOf(conn),
		Nickname:  nicknameOf(conn),
		AvatarURL: avatarOf(conn),
		RoomID:    roomID,
	}
	if c, ok := conn.(interface{ ClientIP() string }); ok {
		cmd.ClientIP = c.ClientIP()
	}
	if c, ok := conn.(interface{ ReqID() uint32 }); ok {
		cmd.Seq = c.ReqID()
	}
	return cmd
}

// connIDer 由携带连接级 ID 的连接实现，如 gateway.Session。
type connIDer interface{ ConnID() string }

func connIDOf(conn room.Conn) string {
	if c, ok := conn.(connIDer); ok {
		return c.ConnID()
	}
	return ""
}

// nicknamer 由携带展示昵称的连接实现，如 gateway.Session。
type nicknamer interface{ Nickname() string }

func nicknameOf(conn room.Conn) string {
	if n, ok := conn.(nicknamer); ok {
		return n.Nickname()
	}
	return ""
}

// avatarer 由携带展示头像的连接实现，如 gateway.Session。
type avatarer interface{ Avatar() string }

func avatarOf(conn room.Conn) string {
	if a, ok := conn.(avatarer); ok {
		return a.Avatar()
	}
	return ""
}

func (r *ClusterRouter) remember(userID, roomID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.userRooms[userID] = roomID
}

func (r *ClusterRouter) forget(userID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.userRooms, userID)
}

func (r *ClusterRouter) forgetRoom(roomID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.owners, roomID)
	for userID, id := range r.userRooms {
		if id == roomID {
			delete(r.userRooms, userID)
		}
	}
}

func (r *ClusterRouter) roomOf(userID string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.userRooms[userID]
}

// RoomOf 返回用户当前绑定的房间，供管理后台展示在线状态。
func (r *ClusterRouter) RoomOf(userID string) string {
	return r.roomOf(userID)
}

// RecoverRoom 返回用户当前所在的房间：先校验本地绑定，再向房间节点查询。
// 用于换端登录时在 Welcome 中带上房间号，触发客户端断线恢复。
func (r *ClusterRouter) RecoverRoom(userID string) string {
	ctx, cancel := context.WithTimeout(context.Background(), remoteLookupTimeout)
	defer cancel()
	if roomID := r.roomOf(userID); roomID != "" {
		// 缓存绑定可能指向已解散或随房间节点重启丢失的房间，必须先确认再下发，
		// 否则客户端会收到无效房间号并弹出恢复失败的错误。
		state, _ := r.confirmRoom(ctx, userID, roomID)
		if state != roomConfirmNotInRoom {
			// 明确不在房间时才清理缓存；查询异常时保留绑定，避免误清。
			return roomID
		}
		r.forget(userID)
	}
	if r.local != nil {
		if roomID := r.local.RoomOf(userID); roomID != "" {
			r.remember(userID, roomID)
			return roomID
		}
	}
	for _, target := range r.roomNodes {
		if alive, err := r.node.Registry().NodeAlive(ctx, target); err != nil || !alive {
			continue
		}
		roomID, err := r.node.SendCommandRoom(ctx, target, cluster.Command{
			Op:     cluster.OpUserRoom,
			UserID: userID,
		})
		if err == nil && roomID != "" {
			r.remember(userID, roomID)
			return roomID
		}
	}
	return ""
}

// roomConfirm 是缓存绑定的确认结果。unknown 表示暂时无法判断（Redis/网络异常），
// 此时不能清理缓存，否则会把仍在房间的玩家当成未入房，导致重复建房或重复入房。
type roomConfirm int

const (
	roomConfirmUnknown roomConfirm = iota
	roomConfirmInRoom
	roomConfirmNotInRoom
)

// confirmRoom 向房间属主确认缓存绑定仍然有效。
func (r *ClusterRouter) confirmRoom(ctx context.Context, userID, roomID string) (roomConfirm, error) {
	if r.localOwns(roomID) {
		if r.local.RoomOf(userID) == roomID {
			return roomConfirmInRoom, nil
		}
		return roomConfirmNotInRoom, nil
	}
	owner, err := r.ownerOf(ctx, roomID)
	if err != nil {
		if isRoomNotFound(err) {
			return roomConfirmNotInRoom, nil
		}
		return roomConfirmUnknown, err
	}
	got, err := r.node.SendCommandRoom(ctx, owner, cluster.Command{
		Op:     cluster.OpUserRoom,
		UserID: userID,
	})
	if err != nil {
		return roomConfirmUnknown, err
	}
	if got == roomID {
		return roomConfirmInRoom, nil
	}
	return roomConfirmNotInRoom, nil
}

// identityConn 只携带身份信息，用于本地无下行需求的指令。
type identityConn struct {
	userID    string
	sessionID string
	nickname  string
	avatar    string
	clientIP  string
}

func (c identityConn) UserID() string { return c.userID }

func (c identityConn) SessionID() string { return c.sessionID }

func (c identityConn) Nickname() string { return c.nickname }

func (c identityConn) Avatar() string { return c.avatar }

func (c identityConn) ClientIP() string { return c.clientIP }

func (c identityConn) SendFrame(protocol.Kind, uint16, uint32, []byte) error { return nil }

// remoteConn 代表位于其他网关节点上的成员；下行帧通过集群通道投递。
type remoteConn struct {
	router    *ClusterRouter
	node      *cluster.Node
	userID    string
	sessionID string
	connID    string
	nickname  string
	avatar    string
	clientIP  string
	nodeID    string
}

func (c *remoteConn) UserID() string { return c.userID }

func (c *remoteConn) SessionID() string { return c.sessionID }

func (c *remoteConn) ConnID() string { return c.connID }

func (c *remoteConn) ClientIP() string { return c.clientIP }

func (c *remoteConn) Nickname() string { return c.nickname }

func (c *remoteConn) Avatar() string { return c.avatar }

func (c *remoteConn) SendFrame(kind protocol.Kind, epoch uint16, seq uint32, payload []byte) error {
	frame := cluster.Frame{
		SessionID: c.sessionID,
		Kind:      uint8(kind),
		Epoch:     epoch,
		Seq:       seq,
		Payload:   payload,
	}
	if c.router != nil {
		c.router.enqueueFrame(c.nodeID, frame)
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), remoteLookupTimeout)
	defer cancel()
	return c.node.PublishFrame(ctx, c.nodeID, frame)
}
