package cluster

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	daerapi "github.com/muque777777/daer_code/api"
)

const (
	defaultHeartbeatInterval = 5 * time.Second
	defaultRequestTimeout    = 5 * time.Second
	// signatureWindow 是签名时间戳的容忍窗口，覆盖节点间的时钟偏差。
	signatureWindow = 2 * time.Minute
)

// Executor 在房间属主节点上执行其他网关节点转发来的指令。
// 返回值 roomID 用于建房场景回传新房号，其他指令返回空串。
type Executor interface {
	Execute(ctx context.Context, cmd Command) (roomID string, err error)
}

// Options 是 Node 的构造参数。
type Options struct {
	ID string
	// Role 标识节点角色：meta / gateway / room，用于管理后台聚合展示。
	Role string
	// AdminAddr 是本节点管理/状态 HTTP 的集群通告地址，供聚合 admin 拉取指标。
	// 它不必等于监听地址；跨主机部署时应填写聚合 admin 可访问的私网地址。
	AdminAddr string
	// WSAddr 是本节点对外 WebSocket 地址，仅用于展示。
	WSAddr    string
	Registry  Registry
	Transport Transport
	Log       *slog.Logger
	// Secret 是节点间消息的 HMAC 密钥；为空时不校验签名，仅用于本地开发。
	Secret []byte
	// HeartbeatInterval 是刷新节点存活键的间隔。
	HeartbeatInterval time.Duration
	// RequestTimeout 是跨节点指令的等待上限。
	RequestTimeout time.Duration
	// Stats 在每次心跳时生成指标快照，供聚合后台直接读取，避免轮询节点。
	Stats func() *NodeStats
}

// Node 是一个集群成员：维护存活心跳、订阅本节点消息、转发指令与下行帧。
type Node struct {
	id             string
	info           NodeInfo
	registry       Registry
	transport      Transport
	log            *slog.Logger
	heartbeatEvery time.Duration
	requestTimeout time.Duration
	secret         []byte
	unsignedOnce   sync.Once

	ctx      context.Context
	cancel   context.CancelFunc
	stopOnce sync.Once

	mu       sync.Mutex
	pending  map[string]chan envelope
	executor Executor
	onFrame  func(Frame)
	stats    func() *NodeStats
}

func NewNode(opts Options) *Node {
	if opts.ID == "" {
		opts.ID = randomID()
	}
	if opts.Log == nil {
		opts.Log = slog.Default()
	}
	if opts.HeartbeatInterval <= 0 {
		opts.HeartbeatInterval = defaultHeartbeatInterval
	}
	if opts.RequestTimeout <= 0 {
		opts.RequestTimeout = defaultRequestTimeout
	}
	return &Node{
		id: opts.ID,
		info: NodeInfo{
			ID:        opts.ID,
			Role:      opts.Role,
			AdminAddr: opts.AdminAddr,
			WSAddr:    opts.WSAddr,
			StartedAt: time.Now(),
		},
		registry:       opts.Registry,
		transport:      opts.Transport,
		log:            opts.Log,
		heartbeatEvery: opts.HeartbeatInterval,
		requestTimeout: opts.RequestTimeout,
		secret:         opts.Secret,
		pending:        make(map[string]chan envelope),
		stats:          opts.Stats,
	}
}

func (n *Node) ID() string { return n.id }

func (n *Node) Registry() Registry { return n.registry }

func (n *Node) SetExecutor(exec Executor) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.executor = exec
}

func (n *Node) SetFrameHandler(fn func(Frame)) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.onFrame = fn
}

// SetStatsProvider 设置心跳指标生成函数；传 nil 表示停止推送。
func (n *Node) SetStatsProvider(fn func() *NodeStats) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.stats = fn
}

// Start 注册存活心跳并订阅本节点消息；必须先于房间恢复调用。
func (n *Node) Start(parent context.Context) error {
	n.ctx, n.cancel = context.WithCancel(parent)
	info := n.info
	n.mu.Lock()
	if n.stats != nil {
		info.Stats = n.stats()
	}
	n.mu.Unlock()
	if err := n.registry.Heartbeat(n.ctx, info); err != nil {
		n.cancel()
		return fmt.Errorf("register node %s: %w", n.id, err)
	}
	go n.heartbeatLoop()
	go func() {
		if err := n.transport.Subscribe(n.ctx, n.id, n.handle); err != nil && n.ctx.Err() == nil {
			n.log.Error("node subscription stopped", "error", err)
		}
	}()
	n.log.Info("node started")
	return nil
}

// Stop 停止心跳与订阅，并立即移除存活键，方便其他节点接管房间。
func (n *Node) Stop() {
	n.stopOnce.Do(func() {
		if n.cancel != nil {
			n.cancel()
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = n.registry.RemoveNode(ctx, n.id)
		n.log.Info("node stopped")
	})
}

func (n *Node) heartbeatLoop() {
	ticker := time.NewTicker(n.heartbeatEvery)
	defer ticker.Stop()
	for {
		select {
		case <-n.ctx.Done():
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(n.ctx, n.heartbeatEvery)
			n.mu.Lock()
			provider := n.stats
			n.mu.Unlock()
			info := n.info
			if provider != nil {
				info.Stats = provider()
			}
			err := n.registry.Heartbeat(ctx, info)
			cancel()
			if err != nil {
				n.log.Warn("node heartbeat failed", "error", err)
			}
		}
	}
}

func (n *Node) handle(data []byte) {
	var msg envelope
	if err := json.Unmarshal(data, &msg); err != nil {
		n.log.Warn("discard malformed cluster message", "error", err)
		return
	}
	if err := n.verify(msg); err != nil {
		n.log.Warn("discard unauthenticated cluster message",
			"type", msg.Type, "from", msg.From, "error", err)
		return
	}
	switch msg.Type {
	case msgCommand:
		// 丢弃已失联节点的指令，避免其重启前的残留消息触发房间操作。
		aliveCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		alive, aliveErr := n.registry.NodeAlive(aliveCtx, msg.From)
		cancel()
		if aliveErr == nil && !alive {
			n.log.Warn("discard command from dead node", "from", msg.From)
			return
		}
		// 指令可能触发房间 actor 等待，放到独立协程避免阻塞下行帧投递。
		go n.execute(msg)
	case msgReply:
		n.mu.Lock()
		waiter := n.pending[msg.ID]
		n.mu.Unlock()
		if waiter != nil {
			select {
			case waiter <- msg:
			default:
			}
		}
	case msgFrame:
		n.mu.Lock()
		handler := n.onFrame
		n.mu.Unlock()
		if handler != nil {
			handler(Frame{
				SessionID: msg.SessionID,
				Kind:      msg.Kind,
				Epoch:     msg.FrameEpoch,
				Seq:       msg.FrameSeq,
				Payload:   msg.Payload,
			})
		}
	default:
		n.log.Warn("discard unknown cluster message", "type", msg.Type)
	}
}

// verify 校验跨节点消息的签名与新鲜度。未配置密钥时跳过校验，兼容本地开发；
// 未签名消息仅在滚动升级期间放行，并提示一次。
func (n *Node) verify(msg envelope) error {
	if len(n.secret) == 0 {
		return nil
	}
	if msg.Signature == "" {
		n.unsignedOnce.Do(func() {
			n.log.Warn("accepted unsigned cluster message; upgrade all nodes and configure DAER_CLUSTER_SECRET")
		})
		return nil
	}
	now := time.Now()
	sentAt := time.Unix(msg.Timestamp, 0)
	if now.Sub(sentAt) > signatureWindow || sentAt.Sub(now) > signatureWindow {
		return errors.New("message timestamp outside allowed window")
	}
	if !hmac.Equal([]byte(msg.Signature), []byte(signEnvelope(n.secret, msg))) {
		return errors.New("message signature mismatch")
	}
	return nil
}

// sign 为消息补充时间戳与签名；未配置密钥时保持原样。
func (n *Node) sign(msg *envelope) {
	if len(n.secret) == 0 {
		return
	}
	msg.Timestamp = time.Now().Unix()
	msg.Signature = signEnvelope(n.secret, *msg)
}

// signEnvelope 对除 signature 外的完整消息做 HMAC-SHA256。
// 结构体序列化字段顺序固定，收发双方重新序列化可得到一致字节。
func signEnvelope(secret []byte, msg envelope) string {
	msg.Signature = ""
	raw, err := json.Marshal(msg)
	if err != nil {
		return ""
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write(raw)
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (n *Node) execute(msg envelope) {
	n.mu.Lock()
	exec := n.executor
	n.mu.Unlock()

	reply := envelope{Type: msgReply, ID: msg.ID, From: n.id}
	if exec == nil {
		reply.Code = int32(daerapi.ErrorCode_ERROR_CODE_INTERNAL)
		reply.Error = "node has no executor"
	} else {
		ctx, cancel := context.WithTimeout(n.ctx, n.requestTimeout)
		roomID, err := exec.Execute(ctx, Command{
			ID:              msg.ID,
			From:            msg.From,
			UserID:          msg.UserID,
			SessionID:       msg.SessionID,
			ConnID:          msg.ConnID,
			Nickname:        msg.Nickname,
			AvatarURL:       msg.AvatarURL,
			ClientMsgID:     msg.ClientMsg,
			RoomID:          msg.RoomID,
			Lat:             msg.Lat,
			Lng:             msg.Lng,
			JoinSource:      daerapi.JoinSource(msg.JoinSource),
			InviterNickname: msg.InviterNickname,
			ClientIP:        msg.ClientIP,
			Op:              msg.Op,
			Ready:           msg.Ready,
			Agree:           msg.Agree,
			Epoch:           msg.Epoch,
			Seq:             msg.Seq,
			Game:            msg.Game,
			Create:          msg.Create,
			Match:           msg.Match,
			TrusteeEnabled:  msg.TrusteeEnabled,
			TrusteeMode:     msg.TrusteeMode,
			TargetUserID:    msg.TargetUserID,
		})
		cancel()
		if err != nil {
			reply.Code = codeOf(err)
			reply.Error = err.Error()
		} else {
			reply.RoomID = roomID
		}
	}
	n.publish(msg.From, reply)
}

// SendCommand 把指令转发给目标节点并等待执行结果。
func (n *Node) SendCommand(ctx context.Context, target string, cmd Command) error {
	_, err := n.SendCommandRoom(ctx, target, cmd)
	return err
}

// SendCommandRoom 与 SendCommand 相同，并返回执行节点回传的房号；建房时使用。
func (n *Node) SendCommandRoom(ctx context.Context, target string, cmd Command) (string, error) {
	msg := commandEnvelope(n.id, cmd)
	msg.ID = randomID()

	waiter := make(chan envelope, 1)
	n.mu.Lock()
	n.pending[msg.ID] = waiter
	n.mu.Unlock()
	defer func() {
		n.mu.Lock()
		delete(n.pending, msg.ID)
		n.mu.Unlock()
	}()

	if err := n.publishContext(ctx, target, msg); err != nil {
		return "", err
	}
	timer := time.NewTimer(n.requestTimeout)
	defer timer.Stop()
	select {
	case reply := <-waiter:
		if reply.Code != 0 {
			message := reply.Error
			if message == "" {
				message = "remote command failed"
			}
			return "", &CodedError{ErrorCode: reply.Code, Message: message}
		}
		return reply.RoomID, nil
	case <-ctx.Done():
		return "", &CodedError{
			ErrorCode: int32(daerapi.ErrorCode_ERROR_CODE_INTERNAL),
			Message:   "remote command canceled",
		}
	case <-timer.C:
		return "", &CodedError{
			ErrorCode: int32(daerapi.ErrorCode_ERROR_CODE_INTERNAL),
			Message:   "remote command timeout",
		}
	}
}

// Send 转发指令但不等待结果，用于 Ack/Disconnect 这类无下行回复的指令。
func (n *Node) Send(ctx context.Context, target string, cmd Command) error {
	return n.publishContext(ctx, target, commandEnvelope(n.id, cmd))
}

// PublishFrame 把下行帧投递到成员所在网关节点。
func (n *Node) PublishFrame(ctx context.Context, target string, frame Frame) error {
	msg := envelope{
		Type:       msgFrame,
		From:       n.id,
		SessionID:  frame.SessionID,
		Kind:       frame.Kind,
		FrameEpoch: frame.Epoch,
		FrameSeq:   frame.Seq,
		Payload:    frame.Payload,
	}
	n.sign(&msg)
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, n.requestTimeout)
	defer cancel()
	return n.transport.Publish(ctx, target, data)
}

func (n *Node) publish(target string, msg envelope) error {
	return n.publishContext(n.ctx, target, msg)
}

func (n *Node) publishContext(ctx context.Context, target string, msg envelope) error {
	n.sign(&msg)
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, n.requestTimeout)
	defer cancel()
	if err := n.transport.Publish(ctx, target, data); err != nil {
		n.log.Warn("cluster publish failed", "target", target, "type", msg.Type, "error", err)
		return &CodedError{
			ErrorCode: int32(daerapi.ErrorCode_ERROR_CODE_INTERNAL),
			Message:   "cluster publish failed",
		}
	}
	return nil
}

func commandEnvelope(from string, cmd Command) envelope {
	return envelope{
		Type:            msgCommand,
		From:            from,
		UserID:          cmd.UserID,
		SessionID:       cmd.SessionID,
		ConnID:          cmd.ConnID,
		Nickname:        cmd.Nickname,
		AvatarURL:       cmd.AvatarURL,
		ClientMsg:       cmd.ClientMsgID,
		RoomID:          cmd.RoomID,
		Lat:             cmd.Lat,
		Lng:             cmd.Lng,
		JoinSource:      int32(cmd.JoinSource),
		InviterNickname: cmd.InviterNickname,
		ClientIP:        cmd.ClientIP,
		Op:              cmd.Op,
		Ready:           cmd.Ready,
		Agree:           cmd.Agree,
		Epoch:           cmd.Epoch,
		Seq:             cmd.Seq,
		Game:            cmd.Game,
		Create:          cmd.Create,
		Match:           cmd.Match,
		// 托管指令跨节点转发时必须保留模式，否则对端会按“关闭托管”处理。
		TrusteeEnabled: cmd.TrusteeEnabled,
		TrusteeMode:    cmd.TrusteeMode,
		TargetUserID:   cmd.TargetUserID,
	}
}

func randomID() string {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf[:])
}
