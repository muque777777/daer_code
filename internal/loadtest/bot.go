package loadtest

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"google.golang.org/protobuf/proto"

	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/game"
	"github.com/muque777777/daer_code/internal/protocol"
	"github.com/muque777777/daer_code/internal/protoconv"
)

const playersPerRoom = 3

// runRoom 模拟一个房间的完整生命周期：三人连接、建房、进房、准备、开局。
func runRoom(ctx context.Context, id int, wsURL string, tickets *ticketSource, metrics *loadMetrics) error {
	clients, closeAll, err := setupRoom(ctx, id, wsURL, tickets, metrics)
	defer closeAll()
	if err != nil {
		return err
	}
	_ = clients
	return nil
}

// setupRoom 完成建房、三人进房、全部准备并等到开局，返回仍保持连接的三个客户端。
func setupRoom(ctx context.Context, id int, wsURL string, tickets *ticketSource,
	metrics *loadMetrics) ([]*botClient, func(), error) {
	roomCtx, cancel := context.WithTimeout(ctx, metrics.roomTimeout)
	defer cancel()

	clients := make([]*botClient, playersPerRoom)
	dialErrs := make(chan error, playersPerRoom)
	var dialWG sync.WaitGroup
	for seat := 0; seat < playersPerRoom; seat++ {
		dialWG.Add(1)
		go func(seat int) {
			defer dialWG.Done()
			started := time.Now()
			// 读循环必须绑定压测主 ctx，否则房间超时取消会关闭仍在使用的连接。
			client, err := dialBot(ctx, wsURL, tickets, metrics,
				fmt.Sprintf("load-%d-%d", id, seat), fmt.Sprintf("sess-%d-%d", id, seat))
			if err != nil {
				dialErrs <- fmt.Errorf("seat %d: %w", seat, err)
				return
			}
			metrics.recordLatency("dial", time.Since(started))
			clients[seat] = client
		}(seat)
	}
	dialWG.Wait()
	close(dialErrs)
	closeAll := func() {
		for _, client := range clients {
			if client != nil {
				client.close()
			}
		}
	}
	if err := <-dialErrs; err != nil {
		return nil, closeAll, &stageError{stage: "dial", err: err}
	}

	creator := clients[0]
	started := time.Now()
	if err := creator.sendRoom(&daerapi.RoomCmd{Body: &daerapi.RoomCmd_Create{Create: &daerapi.CreateRoomRequest{
		GameMode: "classic",
		Rounds:   1,
		Rules:    protoconv.RuleConfigToProto(game.DefaultRuleConfig()),
	}}}); err != nil {
		return nil, closeAll, &stageError{stage: "create", err: err}
	}
	snapshot, err := creator.waitSnapshot(roomCtx)
	if err != nil {
		return nil, closeAll, &stageError{stage: "create", err: err}
	}
	metrics.recordLatency("create", time.Since(started))
	roomID := snapshot.GetRoom().GetRoomId()
	if roomID == "" {
		return nil, closeAll, &stageError{stage: "create", err: errors.New("empty room id")}
	}

	joinErrs := make(chan error, playersPerRoom-1)
	var joinWG sync.WaitGroup
	for seat := 1; seat < playersPerRoom; seat++ {
		joinWG.Add(1)
		go func(seat int) {
			defer joinWG.Done()
			started := time.Now()
			if err := clients[seat].sendRoom(&daerapi.RoomCmd{Body: &daerapi.RoomCmd_Join{
				Join: &daerapi.JoinRoomRequest{RoomId: roomID},
			}}); err != nil {
				joinErrs <- fmt.Errorf("seat %d: %w", seat, err)
				return
			}
			if _, err := clients[seat].waitSnapshot(roomCtx); err != nil {
				joinErrs <- fmt.Errorf("seat %d: %w", seat, err)
				return
			}
			metrics.recordLatency("join", time.Since(started))
		}(seat)
	}
	joinWG.Wait()
	close(joinErrs)
	if err := <-joinErrs; err != nil {
		return nil, closeAll, &stageError{stage: "join", err: err}
	}

	readyAt := time.Now()
	for _, client := range clients {
		if err := client.sendRoom(&daerapi.RoomCmd{Body: &daerapi.RoomCmd_Ready{
			Ready: &daerapi.ReadyRequest{Ready: true},
		}}); err != nil {
			return nil, closeAll, &stageError{stage: "start", err: err}
		}
	}
	for _, client := range clients {
		if err := client.waitStart(roomCtx); err != nil {
			return nil, closeAll, &stageError{stage: "start", err: err}
		}
	}
	metrics.recordLatency("start", time.Since(readyAt))
	return clients, closeAll, nil
}

// botClient 是一条压测 WebSocket 连接，持续读取下行帧并唤醒等待中的步骤。
type botClient struct {
	conn *websocket.Conn

	snapshotCh chan *daerapi.RoomSnapshot
	startCh    chan struct{}
	welcomeCh  chan struct{}
	errCh      chan error
	stateCh    chan *daerapi.GameState
	resultCh   chan struct{}

	// pendingAt 记录上一次上行操作时间，用于统计动作到下一次状态广播的往返延迟。
	pendingMu sync.Mutex
	pendingAt time.Time
	msgSeq    atomic.Uint64

	metrics   *loadMetrics
	closeOnce sync.Once
}

func dialBot(ctx context.Context, wsURL string, tickets *ticketSource, metrics *loadMetrics, userID, sessionID string) (*botClient, error) {
	token := tickets.issue(userID, sessionID)
	conn, _, err := websocket.Dial(ctx, wsURL+"?ticket="+url.QueryEscape(token), nil)
	if err != nil {
		return nil, err
	}
	// 服务端可能把多帧拼进一条 WebSocket 消息，读上限需覆盖批量帧。
	conn.SetReadLimit(4 * protocol.MaxFrameSize)

	client := &botClient{
		conn:       conn,
		snapshotCh: make(chan *daerapi.RoomSnapshot, 4),
		startCh:    make(chan struct{}, 4),
		welcomeCh:  make(chan struct{}, 1),
		errCh:      make(chan error, 8),
		stateCh:    make(chan *daerapi.GameState, 32),
		resultCh:   make(chan struct{}, 1),
		metrics:    metrics,
	}
	go client.readLoop(ctx)

	if err := client.sendControl(&daerapi.Control{Body: &daerapi.Control_Hello{Hello: &daerapi.Hello{
		ProtocolVersion: uint32(protocol.Version),
		ClientVersion:   "daerload",
	}}}); err != nil {
		client.close()
		return nil, fmt.Errorf("hello: %w", err)
	}
	select {
	case <-client.welcomeCh:
		return client, nil
	case err := <-client.errCh:
		client.close()
		return nil, fmt.Errorf("welcome: %w", err)
	case <-ctx.Done():
		client.close()
		return nil, ctx.Err()
	}
}

func (c *botClient) readLoop(ctx context.Context) {
	defer c.close()
	for {
		typ, data, err := c.conn.Read(ctx)
		if err != nil {
			return
		}
		if typ != websocket.MessageBinary {
			continue
		}

		buffer := append([]byte(nil), data...)
		for len(buffer) > 0 {
			frame, consumed, err := protocol.DecodeFrame(buffer)
			if err != nil {
				if errors.Is(err, protocol.ErrShortFrame) {
					break
				}
				c.reportError(fmt.Errorf("decode frame: %w", err))
				return
			}
			buffer = buffer[consumed:]
			c.metrics.addFrame(int64(consumed))
			if err := c.handleFrame(frame); err != nil {
				c.reportError(err)
				return
			}
		}
	}
}

func (c *botClient) handleFrame(frame protocol.Frame) error {
	switch frame.Kind {
	case protocol.KindControl:
		control := &daerapi.Control{}
		if err := proto.Unmarshal(frame.Payload, control); err != nil {
			return fmt.Errorf("decode control: %w", err)
		}
		switch body := control.Body.(type) {
		case *daerapi.Control_Welcome:
			select {
			case c.welcomeCh <- struct{}{}:
			default:
			}
		case *daerapi.Control_Error:
			// 单个非法动作不应断开压测连接，仅记录后继续。
			c.reportError(fmt.Errorf("server error %d: %s",
				body.Error.GetCode(), body.Error.GetMessage()))
		}
	case protocol.KindRoom, protocol.KindGame:
		event := &daerapi.RoomEvent{}
		if err := proto.Unmarshal(frame.Payload, event); err != nil {
			return fmt.Errorf("decode room event: %w", err)
		}
		switch {
		case event.GetSnapshot() != nil:
			select {
			case c.snapshotCh <- event.GetSnapshot():
			default:
			}
		case event.GetStart() != nil:
			select {
			case c.startCh <- struct{}{}:
			default:
			}
		case event.GetState() != nil:
			c.recordActionLatency()
			select {
			case c.stateCh <- event.GetState():
			default:
			}
		case event.GetResult() != nil:
			select {
			case c.resultCh <- struct{}{}:
			default:
			}
		}
	}
	return nil
}

func (c *botClient) reportError(err error) {
	select {
	case c.errCh <- err:
	default:
	}
}

func (c *botClient) sendRoom(cmd *daerapi.RoomCmd) error {
	return c.send(protocol.KindRoom, cmd)
}

func (c *botClient) sendControl(control *daerapi.Control) error {
	return c.send(protocol.KindControl, control)
}

func (c *botClient) send(kind protocol.Kind, msg proto.Message) error {
	payload, err := proto.Marshal(msg)
	if err != nil {
		return err
	}
	frame, err := protocol.EncodeFrame(protocol.Header{Version: protocol.Version, Kind: kind}, payload)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return c.conn.Write(ctx, websocket.MessageBinary, frame)
}

func (c *botClient) waitSnapshot(ctx context.Context) (*daerapi.RoomSnapshot, error) {
	select {
	case snapshot := <-c.snapshotCh:
		return snapshot, nil
	case err := <-c.errCh:
		return nil, err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (c *botClient) waitStart(ctx context.Context) error {
	select {
	case <-c.startCh:
		return nil
	case err := <-c.errCh:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *botClient) close() {
	c.closeOnce.Do(func() {
		_ = c.conn.CloseNow()
	})
}

// markAction 记录一次上行动作的发出时间。
func (c *botClient) markAction() {
	c.pendingMu.Lock()
	c.pendingAt = time.Now()
	c.pendingMu.Unlock()
}

// recordActionLatency 在收到下一次状态广播时结算动作往返延迟。
func (c *botClient) recordActionLatency() {
	c.pendingMu.Lock()
	at := c.pendingAt
	c.pendingAt = time.Time{}
	c.pendingMu.Unlock()
	if !at.IsZero() {
		c.metrics.recordLatency("action", time.Since(at))
	}
}

func (c *botClient) act(cmd *daerapi.GameCmd) bool {
	cmd.ClientMsgId = fmt.Sprintf("act-%d-%d", time.Now().UnixNano(), c.msgSeq.Add(1))
	if err := c.send(protocol.KindGame, cmd); err != nil {
		c.reportError(err)
		return false
	}
	c.markAction()
	return true
}

// autoplay 自动完成声明、响应与出牌，直到达到动作上限、本局结束或超时。
func (c *botClient) autoplay(ctx context.Context, done, finished *atomic.Int64, limit int64) {
	var lastDeclare int64 = -1
	for {
		if limit > 0 && done.Load() >= limit {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-c.resultCh:
			finished.Add(1)
			return
		case state := <-c.stateCh:
			c.step(state, &lastDeclare, done, limit)
		}
	}
}

func (c *botClient) step(st *daerapi.GameState, lastDeclare *int64, done *atomic.Int64, limit int64) {
	if limit > 0 && done.Load() >= limit {
		return
	}
	self := st.GetSelfSeat()
	switch st.GetPhase() {
	case game.PhaseDeclaring.String():
		// 放弃爆牌声明；同一倒计时只发一次。
		deadline := st.GetDeclareDeadlineMs()
		if deadline == *lastDeclare {
			return
		}
		*lastDeclare = deadline
		if c.act(&daerapi.GameCmd{Body: &daerapi.GameCmd_Pass{Pass: &daerapi.PassRequest{}}}) {
			done.Add(1)
		}
	case game.PhaseDealerBao.String():
		// 庄家首舍后的补爆窗口：机器人按过处理，同一倒计时只发一次。
		deadline := st.GetDeclareDeadlineMs()
		if deadline == *lastDeclare {
			return
		}
		*lastDeclare = deadline
		if c.act(&daerapi.GameCmd{Body: &daerapi.GameCmd_Pass{Pass: &daerapi.PassRequest{}}}) {
			done.Add(1)
		}
	case game.PhaseClaiming.String():
		if opts := st.GetClaimOptions(); opts != nil {
			if c.act(claimCommand(opts)) {
				done.Add(1)
			}
			return
		}
		// 翻牌人需要先确认才能出牌。
		if st.GetDrawAckRequired() && st.GetCurrentSeat() == self {
			if c.act(&daerapi.GameCmd{Body: &daerapi.GameCmd_Pass{Pass: &daerapi.PassRequest{}}}) {
				done.Add(1)
			}
		}
	case game.PhasePlaying.String():
		if st.GetCurrentSeat() != self {
			return
		}
		if quads := st.GetSelfQuadCards(); len(quads) > 0 {
			if c.act(&daerapi.GameCmd{Body: &daerapi.GameCmd_DeclareQuad{
				DeclareQuad: &daerapi.DeclareQuadRequest{Card: quads[0]},
			}}) {
				done.Add(1)
			}
			return
		}
		card := chooseDiscard(st)
		if card == nil {
			return
		}
		if c.act(&daerapi.GameCmd{Body: &daerapi.GameCmd_Discard{
			Discard: &daerapi.DiscardRequest{Card: card},
		}}) {
			done.Add(1)
		}
	}
}

// claimCommand 在必碰/必招约束下选择可执行且最简单的响应。
func claimCommand(opts *daerapi.ClaimOptions) *daerapi.GameCmd {
	if opts.GetCanHu() {
		return &daerapi.GameCmd{Body: &daerapi.GameCmd_ClaimHu{ClaimHu: &daerapi.ClaimHuRequest{}}}
	}
	if opts.GetCanPeng() {
		return &daerapi.GameCmd{Body: &daerapi.GameCmd_ClaimPeng{ClaimPeng: &daerapi.ClaimPengRequest{}}}
	}
	if opts.GetCanZhao() {
		return &daerapi.GameCmd{Body: &daerapi.GameCmd_ClaimZhao{ClaimZhao: &daerapi.ClaimZhaoRequest{}}}
	}
	if opts.GetMustClaim() && opts.GetCanChi() && len(opts.GetChiOptions()) > 0 {
		option := opts.GetChiOptions()[0]
		request := &daerapi.ClaimChiRequest{
			Cards: []*daerapi.Card{option.GetFirst(), option.GetSecond()},
		}
		if compares := option.GetCompareOptions(); len(compares) > 0 {
			request.CompareCards = compares[0].GetCards()
		}
		return &daerapi.GameCmd{Body: &daerapi.GameCmd_ClaimChi{ClaimChi: request}}
	}
	return &daerapi.GameCmd{Body: &daerapi.GameCmd_Pass{Pass: &daerapi.PassRequest{}}}
}

// chooseDiscard 优先打出翻牌；否则选择不会拆散坎的普通手牌。
func chooseDiscard(st *daerapi.GameState) *daerapi.Card {
	if draws := selfSeatTable(st).GetExposedDraws(); len(draws) > 0 {
		return draws[0]
	}
	hand := st.GetSelfHand()
	if len(hand) == 0 {
		return nil
	}
	counts := make(map[game.Card]int, len(hand))
	for _, card := range hand {
		counts[protoconv.CardFromProto(card)]++
	}
	for _, card := range hand {
		if counts[protoconv.CardFromProto(card)] < 3 {
			return card
		}
	}
	return hand[0]
}

// selfSeatTable 返回当前座位在公共牌桌上的明牌信息。
func selfSeatTable(st *daerapi.GameState) *daerapi.GameSeatTable {
	for _, seat := range st.GetTable().GetSeats() {
		if seat.GetSeat() == st.GetSelfSeat() {
			return seat
		}
	}
	return nil
}
