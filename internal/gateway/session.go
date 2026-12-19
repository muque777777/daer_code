package gateway

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"google.golang.org/protobuf/proto"

	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/cluster"
	"github.com/muque777777/daer_code/internal/metrics"
	"github.com/muque777777/daer_code/internal/protocol"
	"github.com/muque777777/daer_code/internal/room"
	"github.com/muque777777/daer_code/pkg/cache"
)

var errMalformedFrame = errors.New("malformed frame")

const (
	outboundQueueSize = 256
	// 下行批量：单条 WebSocket 消息最多拼接的帧数与字节数。
	maxBatchFrames = 8
	maxBatchBytes  = 32 * 1024
	// 上行帧限流：稳态 15 帧/秒，允许 45 帧突发。
	frameRatePerSecond = 15.0
	frameBurst         = 45.0
)

// closeCodeSessionReplaced 表示同一账号在别处建立了新连接，本连接被替换。
const closeCodeSessionReplaced websocket.StatusCode = 4001

// closeCodeAccountBanned 表示账号已被封禁，客户端不应自动重连。
const closeCodeAccountBanned websocket.StatusCode = 4003

// Session 是一条已完成票据校验的 WebSocket 会话。
// 读循环、写循环与心跳看门狗共同管理连接生命周期。
type Session struct {
	conn      *websocket.Conn
	userID    string
	sessionID string
	// connID 标识具体一条连接；同一 access token 重连时 sessionID 不变，但 connID 每次不同。
	connID string
	// nickMu 保护 nickname/avatar：资料变更通知会在连接存活期间改写展示资料。
	nickMu   sync.RWMutex
	nickname string
	avatar   string
	// clientIP 是握手时的真实客户端 IP，供房间层风控使用；不做展示。
	clientIP string
	cfg      Config
	router   Router
	dir      *sessionDirectory
	leases   *cache.SessionLeaseStore
	log      *slog.Logger
	metrics  *metrics.Registry

	ctx    context.Context
	cancel context.CancelFunc

	out      chan []byte
	lastSeen atomic.Int64
	// 上行帧令牌桶（仅读循环使用，无需加锁）：限制单连接指令速率并回背压错误。
	frameTokens float64
	frameLast   time.Time
	frameWarnAt time.Time
	// connectedAt 用于管理后台展示连接时长。
	connectedAt time.Time

	lease   cache.SessionLease
	leaseOK bool
	counted atomic.Bool
	closed  atomic.Bool
	// currentSeq 记录当前处理的上行帧序号，作为跨节点指令的 req_id 贯穿日志。
	currentSeq atomic.Uint32

	closeOnce sync.Once
}

var _ room.Conn = (*Session)(nil)

// newConnID 为一条 WS 连接生成连接级 ID，用于精确踢掉被替换的那条连接。
func newConnID(sessionID string) string {
	raw := make([]byte, 8)
	if _, err := rand.Read(raw); err != nil {
		return fmt.Sprintf("%s#%d", sessionID, time.Now().UnixNano())
	}
	return sessionID + "#" + hex.EncodeToString(raw)
}

func newSession(conn *websocket.Conn, ticket cache.Ticket, cfg Config, router Router,
	dir *sessionDirectory, leases *cache.SessionLeaseStore,
	log *slog.Logger, registry *metrics.Registry) *Session {
	return &Session{
		conn:        conn,
		userID:      ticket.UserID,
		sessionID:   ticket.SessionID,
		connID:      newConnID(ticket.SessionID),
		nickname:    ticket.Nickname,
		avatar:      ticket.AvatarURL,
		cfg:         cfg,
		router:      router,
		dir:         dir,
		leases:      leases,
		log:         log.With("user_id", ticket.UserID),
		metrics:     registry,
		out:         make(chan []byte, outboundQueueSize),
		frameTokens: frameBurst,
		frameLast:   time.Now(),
		connectedAt: time.Now(),
	}
}

func (s *Session) UserID() string { return s.userID }

func (s *Session) SessionID() string { return s.sessionID }

// ConnID 返回连接级标识；同一 access token 重连时不变的是 SessionID，ConnID 每次不同。
func (s *Session) ConnID() string { return s.connID }

// ConnectedAt 返回会话建立时间。
func (s *Session) ConnectedAt() time.Time { return s.connectedAt }

// LastSeenAt 返回最近一次收到客户端数据或心跳的时间。
func (s *Session) LastSeenAt() time.Time { return time.Unix(0, s.lastSeen.Load()) }

// Nickname 返回当前连接的展示昵称，房间成员展示使用。
func (s *Session) Nickname() string {
	s.nickMu.RLock()
	defer s.nickMu.RUnlock()
	return s.nickname
}

// Avatar 返回当前连接的展示头像 URL，可能为空。
func (s *Session) Avatar() string {
	s.nickMu.RLock()
	defer s.nickMu.RUnlock()
	return s.avatar
}

// ClientIP 返回握手时的客户端 IP，供房间层风控使用。
func (s *Session) ClientIP() string { return s.clientIP }

// setClientIP 在握手完成后记录客户端 IP。
func (s *Session) setClientIP(ip string) { s.clientIP = ip }

// setNickname 在资料变更后刷新展示昵称，后续 Join 指令携带新值。
func (s *Session) setNickname(nickname string) {
	s.nickMu.Lock()
	defer s.nickMu.Unlock()
	s.nickname = nickname
}

// ReqID 返回最近一条上行帧的序号，用于把客户端请求 ID 带入跨节点日志。
func (s *Session) ReqID() uint32 { return s.currentSeq.Load() }

func (s *Session) serve(parent context.Context) {
	s.ctx, s.cancel = context.WithCancel(parent)
	s.lastSeen.Store(time.Now().UnixNano())

	go s.writeLoop()
	go s.watchdog()

	leftover, err := s.handshake()
	if err != nil {
		s.log.Warn("ws handshake failed", "error", err)
		s.close()
		return
	}
	// 只有完成 Hello 校验的连接才登记为在线，避免未握手的连接虚增在线人数。
	s.activate()
	if s.ctx.Err() != nil {
		s.close()
		return
	}
	go s.pingLoop()
	s.readLoop(leftover)
	s.close()
}

// activate 在 Hello 成功后登记本地会话、发送 Welcome，并抢占账号级租约实现单端在线。
func (s *Session) activate() {
	s.dir.addSession(s)
	s.sendWelcome()
	if s.metrics != nil {
		s.metrics.SessionOpened()
		s.counted.Store(true)
	}
	if !s.cfg.SingleSession || s.leases == nil {
		return
	}

	ctx, cancel := context.WithTimeout(s.ctx, 2*time.Second)
	lease, prev, replaced, err := s.leases.Claim(ctx, cache.SessionLease{
		UserID:    s.userID,
		NodeID:    s.cfg.NodeID,
		SessionID: s.sessionID,
		ConnID:    s.connID,
	}, s.cfg.SessionLeaseTTL)
	cancel()
	if err != nil {
		// Redis 异常时降级为进程内单端，不影响连接可用性。
		s.log.Warn("claim session lease failed", "error", err)
		return
	}
	s.lease = lease
	s.leaseOK = true
	// 同一 access token 的多次连接共享登录级 session_id，不能据此判断是否是“同一条连接”；
	// 只要抢到了旧租约就说明本连接更新，必须踢掉旧连接。
	if replaced {
		s.replaceSession(prev)
	}
	go s.leaseLoop()
}

// replaceSession 立即通知旧连接下线；跨节点时通过 Redis 广播到目标节点。
func (s *Session) replaceSession(prev cache.SessionLease) {
	notice := cache.KickNotice{
		UserID:    s.userID,
		SessionID: prev.SessionID,
		ConnID:    prev.ConnID,
		Code:      int(closeCodeSessionReplaced),
		Reason:    "session replaced",
	}
	if old := s.dir.getConn(prev.ConnID); old != nil && old != s {
		go old.kick(closeCodeSessionReplaced, notice.Reason)
		return
	}
	if prev.NodeID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := s.leases.PublishKick(ctx, prev.NodeID, notice); err != nil {
		s.log.Warn("publish session kick failed", "peer_node_id", prev.NodeID, "error", err)
	}
}

// leaseLoop 定期续约；续约失败说明账号已在别处登录，主动以 4001 关闭本连接。
func (s *Session) leaseLoop() {
	interval := s.cfg.SessionLeaseTTL / 3
	if interval < time.Second {
		interval = time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(s.ctx, 2*time.Second)
			ok, err := s.leases.Renew(ctx, s.userID, s.lease.LeaseID, s.cfg.SessionLeaseTTL)
			cancel()
			if err != nil {
				s.log.Warn("renew session lease failed", "error", err)
				continue
			}
			if !ok {
				s.log.Info("session replaced by another connection")
				s.kick(closeCodeSessionReplaced, "session replaced")
				return
			}
		}
	}
}

func (s *Session) sendWelcome() {
	// 新端登录后据此发现旧端仍在房间，提示用户恢复，避免换设备后丢失牌局。
	roomID := ""
	if lookup, ok := s.router.(interface{ RecoverRoom(string) string }); ok {
		roomID = lookup.RecoverRoom(s.userID)
	}
	s.sendControl(&daerapi.Control{Body: &daerapi.Control_Welcome{Welcome: &daerapi.Welcome{
		ProtocolVersion:     uint32(protocol.Version),
		SessionId:           s.sessionID,
		ServerMs:            time.Now().UnixMilli(),
		HeartbeatIntervalMs: uint32(s.cfg.HeartbeatInterval / time.Millisecond),
		ResumeWindowMs:      uint32(s.cfg.ResumeWindow / time.Millisecond),
		RoomId:              roomID,
	}}})
}

// handshake 等待首帧 Control.Hello，校验协议版本。
// 返回同一 WebSocket 消息中 Hello 之后的剩余字节，交给读循环继续解析。
func (s *Session) handshake() ([]byte, error) {
	timer := time.AfterFunc(s.cfg.HelloTimeout, func() {
		s.log.Warn("hello timeout")
		s.close()
	})
	defer timer.Stop()

	typ, data, err := s.conn.Read(s.ctx)
	if err != nil {
		return nil, err
	}
	if typ != websocket.MessageBinary {
		return nil, errMalformedFrame
	}
	s.lastSeen.Store(time.Now().UnixNano())

	frame, consumed, err := protocol.DecodeFrame(data)
	if err != nil {
		return nil, err
	}
	if frame.Kind != protocol.KindControl {
		return nil, errMalformedFrame
	}
	control := &daerapi.Control{}
	if err := proto.Unmarshal(frame.Payload, control); err != nil {
		return nil, err
	}
	hello := control.GetHello()
	if hello == nil {
		return nil, errMalformedFrame
	}
	if hello.GetProtocolVersion() > uint32(protocol.Version) {
		s.sendWireError(daerapi.ErrorCode_ERROR_CODE_UNSUPPORTED_VERSION,
			"server supports protocol version 1", frame.Seq)
		return nil, errMalformedFrame
	}

	// Read 返回的切片在下一次 Read 后失效；粘包剩余部分需要复制保留。
	return append([]byte(nil), data[consumed:]...), nil
}

// allowFrame 是按连接的上行帧令牌桶，仅由读循环调用，无需加锁。
func (s *Session) allowFrame(now time.Time) bool {
	s.frameTokens += now.Sub(s.frameLast).Seconds() * frameRatePerSecond
	if s.frameTokens > frameBurst {
		s.frameTokens = frameBurst
	}
	s.frameLast = now
	if s.frameTokens < 1 {
		return false
	}
	s.frameTokens--
	return true
}

func (s *Session) readLoop(pending []byte) {
	buffer := pending
	for {
		typ, data, err := s.conn.Read(s.ctx)
		if err != nil {
			return
		}
		s.lastSeen.Store(time.Now().UnixNano())
		if typ != websocket.MessageBinary {
			s.log.Warn("unexpected websocket message type", "type", typ)
			return
		}

		buffer = append(buffer, data...)
		for len(buffer) > 0 {
			frame, consumed, err := protocol.DecodeFrame(buffer)
			if err != nil {
				if errors.Is(err, protocol.ErrShortFrame) {
					break
				}
				s.log.Warn("invalid frame", "error", err)
				s.sendWireError(daerapi.ErrorCode_ERROR_CODE_MALFORMED_FRAME, err.Error(), 0)
				return
			}
			buffer = buffer[consumed:]
			if s.metrics != nil {
				s.metrics.FrameReceived()
			}
			if !s.allowFrame(time.Now()) {
				// 超出速率的帧直接丢弃并回背压错误；每秒最多提示一次，避免放大流量。
				if time.Since(s.frameWarnAt) >= time.Second {
					s.frameWarnAt = time.Now()
					s.sendWireError(daerapi.ErrorCode_ERROR_CODE_RATE_LIMITED, "too many frames, slow down", frame.Seq)
				}
				continue
			}
			// 记录当前帧序号，dispatch 内部转发到远端节点时作为 req_id。
			s.currentSeq.Store(frame.Seq)
			if err := s.dispatch(frame); err != nil {
				s.log.Warn("malformed message",
					"req_id", frame.Seq, "kind", frame.Kind, "error", err)
				s.sendWireError(daerapi.ErrorCode_ERROR_CODE_MALFORMED_FRAME, "malformed message", frame.Seq)
				return
			}
		}
		if len(buffer) > protocol.MaxFrameSize {
			s.sendWireError(daerapi.ErrorCode_ERROR_CODE_MALFORMED_FRAME, "frame too large", 0)
			return
		}
	}
}

func (s *Session) dispatch(frame protocol.Frame) error {
	if s.metrics != nil {
		s.metrics.CommandDispatched()
	}
	switch frame.Kind {
	case protocol.KindControl:
		return s.dispatchControl(frame)
	case protocol.KindRoom:
		return s.dispatchRoom(frame)
	case protocol.KindGame:
		return s.dispatchGame(frame)
	default:
		return errMalformedFrame
	}
}

func (s *Session) dispatchControl(frame protocol.Frame) error {
	control := &daerapi.Control{}
	if err := proto.Unmarshal(frame.Payload, control); err != nil {
		return err
	}
	switch body := control.Body.(type) {
	case *daerapi.Control_Heartbeat:
		if body.Heartbeat == nil {
			return errMalformedFrame
		}
		s.sendControl(&daerapi.Control{Body: &daerapi.Control_Heartbeat{Heartbeat: &daerapi.Heartbeat{
			ClientMs: body.Heartbeat.GetClientMs(),
			ServerMs: time.Now().UnixMilli(),
		}}})
	case *daerapi.Control_Resume:
		if body.Resume == nil {
			return errMalformedFrame
		}
		if body.Resume.GetRoomId() == "" {
			return nil
		}
		s.replyError(frame.Seq, s.router.Resync(s.ctx, s, body.Resume.GetRoomId(),
			body.Resume.GetEpoch(), body.Resume.GetLastSeq()))
	case *daerapi.Control_Ack:
		if body.Ack != nil {
			s.router.Ack(s, body.Ack.GetEpoch(), body.Ack.GetSeq())
		}
	case *daerapi.Control_Hello:
		// 重复 Hello 幂等忽略。
	default:
		// 收到下行控制消息类型时忽略，保持连接可用。
	}
	return nil
}

func (s *Session) dispatchRoom(frame protocol.Frame) error {
	cmd := &daerapi.RoomCmd{}
	if err := proto.Unmarshal(frame.Payload, cmd); err != nil {
		return err
	}
	var err error
	switch body := cmd.Body.(type) {
	case *daerapi.RoomCmd_Create:
		if body.Create == nil {
			return errMalformedFrame
		}
		err = s.router.Create(s.ctx, s, body.Create)
	case *daerapi.RoomCmd_Match:
		if body.Match == nil {
			return errMalformedFrame
		}
		// 匹配房参数全部由服务端设置（3 人 / 一场 1 局 / 默认规则），忽略客户端传参。
		err = s.router.Match(s.ctx, s, &daerapi.MatchRoomRequest{})
	case *daerapi.RoomCmd_ChangeTable:
		err = s.router.ChangeTable(s.ctx, s)
	case *daerapi.RoomCmd_SetTrustee:
		if body.SetTrustee == nil {
			return errMalformedFrame
		}
		err = s.router.SetTrustee(s.ctx, s, body.SetTrustee, cmd.GetClientMsgId())
	case *daerapi.RoomCmd_Join:
		if body.Join == nil {
			return errMalformedFrame
		}
		err = s.router.Join(s.ctx, s, body.Join.GetRoomId(), body.Join.GetLat(), body.Join.GetLng(), room.JoinInfo{
			Source:          body.Join.GetJoinSource(),
			InviterNickname: body.Join.GetInviterNickname(),
		})
	case *daerapi.RoomCmd_Leave:
		if body.Leave == nil {
			return errMalformedFrame
		}
		err = s.router.Leave(s.ctx, s, body.Leave.GetRoomId(), cmd.GetClientMsgId())
	case *daerapi.RoomCmd_Ready:
		if body.Ready == nil {
			return errMalformedFrame
		}
		err = s.router.Ready(s.ctx, s, body.Ready.GetReady(), cmd.GetClientMsgId())
	case *daerapi.RoomCmd_Dissolve:
		if body.Dissolve == nil {
			return errMalformedFrame
		}
		err = s.router.Dissolve(s.ctx, s, body.Dissolve.GetRoomId(), cmd.GetClientMsgId())
	case *daerapi.RoomCmd_VoteDissolve:
		if body.VoteDissolve == nil {
			return errMalformedFrame
		}
		err = s.router.VoteDissolve(s.ctx, s, body.VoteDissolve.GetRoomId(),
			body.VoteDissolve.GetAgree(), cmd.GetClientMsgId())
	case *daerapi.RoomCmd_VoteKick:
		if body.VoteKick == nil {
			return errMalformedFrame
		}
		err = s.router.VoteKick(s.ctx, s, body.VoteKick.GetRoomId(),
			body.VoteKick.GetTargetUserId(), body.VoteKick.GetAgree(), cmd.GetClientMsgId())
	case *daerapi.RoomCmd_LocationConfirm:
		err = s.router.LocationConfirm(s.ctx, s, cmd.GetClientMsgId())
	case *daerapi.RoomCmd_Resync:
		if body.Resync == nil {
			return errMalformedFrame
		}
		err = s.router.Resync(s.ctx, s, body.Resync.GetRoomId(),
			body.Resync.GetEpoch(), body.Resync.GetLastSeq())
	default:
		err = room.ErrUnsupported
	}
	s.replyError(frame.Seq, err)
	return nil
}

func (s *Session) dispatchGame(frame protocol.Frame) error {
	cmd := &daerapi.GameCmd{}
	if err := proto.Unmarshal(frame.Payload, cmd); err != nil {
		return err
	}
	s.replyError(frame.Seq, s.router.Game(s.ctx, s, cmd))
	return nil
}

func (s *Session) replyError(reqID uint32, err error) {
	if err == nil {
		return
	}
	code := room.Code(err)
	message := err.Error()
	var coded *cluster.CodedError
	if errors.As(err, &coded) {
		code = daerapi.ErrorCode(coded.ErrorCode)
		message = coded.Message
	}
	if code == daerapi.ErrorCode_ERROR_CODE_INTERNAL {
		s.log.Error("internal command error", "req_id", reqID, "error", err)
		message = "internal error"
	}
	s.sendWireError(code, message, reqID)
}

// sendWireError 直接尽力发送一个错误控制帧；用于断开前需要立即送达的场景。
func (s *Session) sendWireErrorNow(code daerapi.ErrorCode, message string) {
	payload, err := proto.Marshal(&daerapi.Control{Body: &daerapi.Control_Error{Error: &daerapi.WireError{
		Code:    code,
		Message: message,
	}}})
	if err != nil {
		return
	}
	frame, err := protocol.EncodeFrame(protocol.Header{Version: protocol.Version, Kind: protocol.KindControl}, payload)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_ = s.conn.Write(ctx, websocket.MessageBinary, frame)
}

func (s *Session) sendWireError(code daerapi.ErrorCode, message string, reqID uint32) {
	s.sendControl(&daerapi.Control{Body: &daerapi.Control_Error{Error: &daerapi.WireError{
		Code:      code,
		Message:   message,
		ReqId:     reqID,
		Retryable: code == daerapi.ErrorCode_ERROR_CODE_INTERNAL,
	}}})
}

func (s *Session) sendControl(control *daerapi.Control) {
	payload, err := proto.Marshal(control)
	if err != nil {
		s.log.Error("failed to marshal control", "error", err)
		return
	}
	_ = s.SendFrame(protocol.KindControl, 0, 0, payload)
}

// SendFrame 把已编码帧放入发送队列；队列满时断开连接，避免静默丢状态。
func (s *Session) SendFrame(kind protocol.Kind, epoch uint16, seq uint32, payload []byte) error {
	frame, err := protocol.EncodeFrame(protocol.Header{
		Version: protocol.Version,
		Kind:    kind,
		Epoch:   epoch,
		Seq:     seq,
	}, payload)
	if err != nil {
		return err
	}
	select {
	case <-s.ctx.Done():
		return errors.New("session closed")
	default:
	}
	select {
	case s.out <- frame:
		return nil
	default:
		s.log.Warn("send queue full, closing session")
		go s.close()
		return errors.New("send queue full")
	}
}

func (s *Session) writeLoop() {
	var deferred []byte
	for {
		var first []byte
		if deferred != nil {
			first, deferred = deferred, nil
		} else {
			select {
			case <-s.ctx.Done():
				return
			case first = <-s.out:
			}
		}

		payload, next := collectBatch(first, s.out)
		deferred = next

		ctx, cancel := context.WithTimeout(s.ctx, s.cfg.WriteTimeout)
		err := s.conn.Write(ctx, websocket.MessageBinary, payload)
		cancel()
		if err != nil {
			s.close()
			return
		}
	}
}

// collectBatch 把发送队列中已就绪的帧拼成一条 WebSocket 消息。
// 超出字节预算的帧通过 deferred 返回，留到下一批发送，避免饥饿。
func collectBatch(first []byte, out <-chan []byte) (payload, deferred []byte) {
	batch := [][]byte{first}
	size := len(first)
collect:
	for len(batch) < maxBatchFrames && size < maxBatchBytes {
		select {
		case next := <-out:
			if size+len(next) > maxBatchBytes {
				deferred = next
				break collect
			}
			batch = append(batch, next)
			size += len(next)
		default:
			break collect
		}
	}
	if len(batch) == 1 {
		return first, deferred
	}
	return bytes.Join(batch, nil), deferred
}

func (s *Session) watchdog() {
	interval := s.cfg.PingInterval / 2
	if interval <= 0 {
		interval = time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case now := <-ticker.C:
			last := time.Unix(0, s.lastSeen.Load())
			if now.Sub(last) > s.cfg.ReadTimeout {
				s.log.Warn("ws read timeout")
				s.close()
				return
			}
		}
	}
}

// pingLoop 用 WebSocket 协议层 Ping/Pong 探活。
// 浏览器与微信小程序的网络栈会自动回 Pong，不依赖页面 JS 定时器，
// 因此后台标签页被节流时连接仍可保持。
func (s *Session) pingLoop() {
	if s.cfg.PingInterval <= 0 {
		return
	}
	ticker := time.NewTicker(s.cfg.PingInterval)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(s.ctx, s.cfg.PingTimeout)
			err := s.conn.Ping(ctx)
			cancel()
			if err != nil {
				s.log.Warn("ws ping timeout", "error", err)
				s.close()
				return
			}
			s.lastSeen.Store(time.Now().UnixNano())
		}
	}
}

func (s *Session) close() {
	s.closeOnce.Do(func() {
		s.cancel()
		_ = s.conn.CloseNow()
		s.cleanup()
	})
}

// kick 以下线语义关闭连接：客户端收到指定关闭码后不应自动重连。
func (s *Session) kick(code websocket.StatusCode, reason string) {
	s.closeOnce.Do(func() {
		s.cancel()
		if err := s.conn.Close(code, reason); err != nil {
			s.log.Warn("kick close frame failed", "code", int(code), "error", err)
		}
		s.cleanup()
	})
}

// cleanup 统一回收会话资源：本地登记、指标、账号租约与房间绑定。
func (s *Session) cleanup() {
	if s.closed.Swap(true) {
		return
	}
	s.dir.removeSession(s)
	if s.counted.Swap(false) && s.metrics != nil {
		s.metrics.SessionClosed()
	}
	if s.leaseOK && s.leases != nil {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		s.leases.Release(ctx, s.userID, s.lease.LeaseID)
		cancel()
	}
	s.router.Disconnect(s)
}
