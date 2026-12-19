package gateway_test

import (
	"context"
	"errors"
	"net"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"google.golang.org/protobuf/proto"

	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/game"
	"github.com/muque777777/daer_code/internal/gateway"
	"github.com/muque777777/daer_code/internal/protocol"
	"github.com/muque777777/daer_code/internal/protoconv"
	"github.com/muque777777/daer_code/internal/room"
	"github.com/muque777777/daer_code/pkg/cache"
)

type fakeTickets struct {
	mu      sync.Mutex
	tickets map[string]cache.Ticket
}

func (f *fakeTickets) Consume(_ context.Context, token string) (cache.Ticket, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ticket, ok := f.tickets[token]
	if !ok {
		return cache.Ticket{}, cache.ErrTicketInvalid
	}
	delete(f.tickets, token)
	return ticket, nil
}

type wsClient struct {
	t    *testing.T
	conn *websocket.Conn

	mu       sync.Mutex
	rooms    []*daerapi.RoomEvent
	controls []*daerapi.Control
}

func dialWS(t *testing.T, baseURL, ticket string) *wsClient {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, baseURL+"?ticket="+ticket, nil)
	if err != nil {
		t.Fatalf("dial ws: %v", err)
	}
	client := &wsClient{t: t, conn: conn}
	go client.readLoop()
	t.Cleanup(func() { _ = conn.CloseNow() })
	return client
}

func (c *wsClient) readLoop() {
	var buffer []byte
	for {
		typ, data, err := c.conn.Read(context.Background())
		if err != nil {
			return
		}
		if typ != websocket.MessageBinary {
			return
		}
		buffer = append(buffer, data...)
		for len(buffer) > 0 {
			frame, consumed, err := protocol.DecodeFrame(buffer)
			if err != nil {
				if errors.Is(err, protocol.ErrShortFrame) {
					break
				}
				return
			}
			buffer = buffer[consumed:]
			switch frame.Kind {
			case protocol.KindControl:
				control := &daerapi.Control{}
				if err := proto.Unmarshal(frame.Payload, control); err == nil {
					c.mu.Lock()
					c.controls = append(c.controls, control)
					c.mu.Unlock()
				}
			case protocol.KindRoom, protocol.KindGame:
				event := &daerapi.RoomEvent{}
				if err := proto.Unmarshal(frame.Payload, event); err == nil {
					c.mu.Lock()
					c.rooms = append(c.rooms, event)
					c.mu.Unlock()
				}
			}
		}
	}
}

func (c *wsClient) send(kind protocol.Kind, seq uint32, msg proto.Message) {
	c.t.Helper()
	payload, err := proto.Marshal(msg)
	if err != nil {
		c.t.Fatalf("marshal: %v", err)
	}
	frame, err := protocol.EncodeFrame(protocol.Header{Version: protocol.Version, Kind: kind, Seq: seq}, payload)
	if err != nil {
		c.t.Fatalf("encode frame: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := c.conn.Write(ctx, websocket.MessageBinary, frame); err != nil {
		c.t.Fatalf("write frame: %v", err)
	}
}

func (c *wsClient) sendControl(control *daerapi.Control) {
	c.send(protocol.KindControl, 1, control)
}

func (c *wsClient) sendRoom(cmd *daerapi.RoomCmd) {
	c.send(protocol.KindRoom, 1, cmd)
}

func (c *wsClient) sendGame(cmd *daerapi.GameCmd) {
	c.send(protocol.KindGame, 1, cmd)
}

func (c *wsClient) roomMark() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.rooms)
}

func (c *wsClient) waitRoomFrom(mark int, pred func(*daerapi.RoomEvent) bool) *daerapi.RoomEvent {
	c.t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		var found *daerapi.RoomEvent
		for i := mark; i < len(c.rooms); i++ {
			if pred(c.rooms[i]) {
				found = c.rooms[i]
				break
			}
		}
		c.mu.Unlock()
		if found != nil {
			return found
		}
		time.Sleep(5 * time.Millisecond)
	}
	return nil
}

func (c *wsClient) waitControl(pred func(*daerapi.Control) bool) *daerapi.Control {
	c.t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		var found *daerapi.Control
		for _, control := range c.controls {
			if pred(control) {
				found = control
				break
			}
		}
		c.mu.Unlock()
		if found != nil {
			return found
		}
		time.Sleep(5 * time.Millisecond)
	}
	return nil
}

func (c *wsClient) latestState() *daerapi.GameState {
	c.mu.Lock()
	defer c.mu.Unlock()
	var latest *daerapi.GameState
	for _, event := range c.rooms {
		if state := event.GetState(); state != nil {
			latest = state
		}
	}
	return latest
}

func (c *wsClient) hello(version uint32) *daerapi.Control {
	c.t.Helper()
	c.sendControl(&daerapi.Control{Body: &daerapi.Control_Hello{Hello: &daerapi.Hello{
		ProtocolVersion: version,
		ClientVersion:   "test",
	}}})
	welcome := c.waitControl(func(control *daerapi.Control) bool { return control.GetWelcome() != nil })
	if welcome == nil {
		c.t.Fatal("no welcome received")
	}
	return welcome
}

// 客户端不发任何应用层心跳时，服务端 Ping/Pong 应维持空闲连接不被 ReadTimeout 误杀。
func TestServerPingKeepsIdleConnectionAlive(t *testing.T) {
	tickets := &fakeTickets{tickets: map[string]cache.Ticket{
		"t1": {UserID: "user-1", SessionID: "sess-1"},
	}}
	manager := room.NewManager(room.Options{
		TickInterval:   10 * time.Millisecond,
		DeclareTimeout: 40 * time.Millisecond,
		ClaimTimeout:   40 * time.Millisecond,
		TurnTimeout:    3 * time.Second,
	})
	cfg := gateway.Config{
		HeartbeatInterval: 0,
		PingInterval:      100 * time.Millisecond,
		PingTimeout:       300 * time.Millisecond,
		HelloTimeout:      2 * time.Second,
		ReadTimeout:       500 * time.Millisecond,
		WriteTimeout:      2 * time.Second,
		ResumeWindow:      time.Minute,
		AllowAllOrigins:   true,
	}
	server := httptest.NewServer(gateway.NewServer(cfg, tickets, manager, nil).Handler())
	defer server.Close()
	baseURL := "ws" + strings.TrimPrefix(server.URL, "http") + "/ws"

	c := dialWS(t, baseURL, "t1")
	welcome := c.hello(uint32(protocol.Version))
	if got := welcome.GetWelcome().GetHeartbeatIntervalMs(); got != 0 {
		t.Fatalf("客户端心跳间隔应为 0，实际 %d", got)
	}

	// 空闲超过 ReadTimeout，仅靠协议层 Pong 保活。
	time.Sleep(2 * time.Second)

	c.sendControl(&daerapi.Control{Body: &daerapi.Control_Heartbeat{Heartbeat: &daerapi.Heartbeat{ClientMs: 42}}})
	echo := c.waitControl(func(control *daerapi.Control) bool {
		hb := control.GetHeartbeat()
		return hb != nil && hb.GetClientMs() == 42
	})
	if echo == nil {
		t.Fatal("空闲连接被误判超时：服务端 Ping 未起到保活作用")
	}
}

// 网关退出前应向在线会话广播 go_away，客户端据此立即改连其他实例。
func TestServeBroadcastsGoAwayOnShutdown(t *testing.T) {
	tickets := &fakeTickets{tickets: map[string]cache.Ticket{
		"t1": {UserID: "user-1", SessionID: "sess-1"},
	}}
	manager := room.NewManager(room.Options{
		TickInterval:   10 * time.Millisecond,
		DeclareTimeout: time.Second,
		ClaimTimeout:   time.Second,
		TurnTimeout:    time.Minute,
	})

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve port: %v", err)
	}
	addr := listener.Addr().String()
	_ = listener.Close()

	cfg := gateway.Config{
		Addr:              addr,
		HeartbeatInterval: 0,
		PingInterval:      time.Second,
		PingTimeout:       3 * time.Second,
		HelloTimeout:      2 * time.Second,
		ReadTimeout:       5 * time.Second,
		WriteTimeout:      2 * time.Second,
		ResumeWindow:      time.Minute,
		AllowAllOrigins:   true,
	}
	server := gateway.NewServer(cfg, tickets, manager, nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.Serve(ctx) }()

	deadline := time.Now().Add(3 * time.Second)
	for {
		conn, dialErr := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if dialErr == nil {
			_ = conn.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("gateway 未开始监听: %v", dialErr)
		}
		time.Sleep(10 * time.Millisecond)
	}

	c := dialWS(t, "ws://"+addr+"/ws", "t1")
	c.hello(uint32(protocol.Version))
	cancel()

	control := c.waitControl(func(control *daerapi.Control) bool { return control.GetGoAway() != nil })
	if control == nil {
		t.Fatal("关闭时未收到 go_away")
	}
	if reason := control.GetGoAway().GetReason(); reason != daerapi.GoAwayReason_GO_AWAY_SHUTDOWN {
		t.Fatalf("go_away reason = %v, want GO_AWAY_SHUTDOWN", reason)
	}

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve 未在关闭后退出")
	}
}

func TestWebSocketHandshakeAndRoomFlow(t *testing.T) {
	tickets := &fakeTickets{tickets: map[string]cache.Ticket{
		"t1": {UserID: "user-1", SessionID: "sess-1", AvatarURL: "https://example.com/avatar-1.png"},
		"t2": {UserID: "user-2", SessionID: "sess-2"},
		"t3": {UserID: "user-3", SessionID: "sess-3"},
	}}

	manager := room.NewManager(room.Options{
		TickInterval:   10 * time.Millisecond,
		DeclareTimeout: 40 * time.Millisecond,
		ClaimTimeout:   40 * time.Millisecond,
		TurnTimeout:    3 * time.Second,
	})
	cfg := gateway.Config{
		HeartbeatInterval: 2 * time.Second,
		HelloTimeout:      2 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      2 * time.Second,
		ResumeWindow:      time.Minute,
		AllowAllOrigins:   true,
	}
	server := httptest.NewServer(gateway.NewServer(cfg, tickets, manager, nil).Handler())
	defer server.Close()
	baseURL := "ws" + strings.TrimPrefix(server.URL, "http") + "/ws"

	// 无效票据必须在升级前被拒绝。
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	_, resp, err := websocket.Dial(ctx, baseURL+"?ticket=bad", nil)
	cancel()
	if err == nil {
		t.Fatal("dial with invalid ticket should fail")
	}
	if resp != nil && resp.StatusCode != 401 {
		t.Fatalf("unexpected status for invalid ticket: %d", resp.StatusCode)
	}

	c1 := dialWS(t, baseURL, "t1")
	welcome := c1.hello(uint32(protocol.Version))
	if got := welcome.GetWelcome().GetSessionId(); got != "sess-1" {
		t.Fatalf("unexpected session id %q", got)
	}

	// 心跳应原样回传 client_ms 并带上服务端时间。
	c1.sendControl(&daerapi.Control{Body: &daerapi.Control_Heartbeat{Heartbeat: &daerapi.Heartbeat{ClientMs: 12345}}})
	echo := c1.waitControl(func(control *daerapi.Control) bool {
		hb := control.GetHeartbeat()
		return hb != nil && hb.GetClientMs() == 12345
	})
	if echo == nil {
		t.Fatal("heartbeat was not echoed")
	}
	if echo.GetHeartbeat().GetServerMs() == 0 {
		t.Fatal("heartbeat echo missing server time")
	}

	rules := protoconv.RuleConfigToProto(game.DefaultRuleConfig())
	c1.sendRoom(&daerapi.RoomCmd{Body: &daerapi.RoomCmd_Create{Create: &daerapi.CreateRoomRequest{
		GameMode: "classic",
		Rounds:   1,
		Rules:    rules,
	}}})
	snapshot := c1.waitRoomFrom(0, func(event *daerapi.RoomEvent) bool { return event.GetSnapshot() != nil })
	if snapshot == nil {
		t.Fatal("creator did not receive snapshot")
	}
	roomID := snapshot.GetSnapshot().GetRoom().GetRoomId()
	if len(roomID) != 6 {
		t.Fatalf("unexpected room id %q", roomID)
	}
	players := snapshot.GetSnapshot().GetRoom().GetPlayers()
	if len(players) != 1 || players[0].GetAvatarUrl() != "https://example.com/avatar-1.png" {
		t.Fatalf("room state missing ticket avatar: %v", players)
	}

	c2 := dialWS(t, baseURL, "t2")
	c2.hello(uint32(protocol.Version))
	c3 := dialWS(t, baseURL, "t3")
	c3.hello(uint32(protocol.Version))

	c2.sendRoom(&daerapi.RoomCmd{Body: &daerapi.RoomCmd_Join{Join: &daerapi.JoinRoomRequest{
		RoomId:          roomID,
		JoinSource:      daerapi.JoinSource_JOIN_SOURCE_INVITE_LINK,
		InviterNickname: "user-1",
	}}})
	if c2.waitRoomFrom(0, func(event *daerapi.RoomEvent) bool { return event.GetSnapshot() != nil }) == nil {
		t.Fatal("joiner did not receive snapshot")
	}
	c3.sendRoom(&daerapi.RoomCmd{Body: &daerapi.RoomCmd_Join{Join: &daerapi.JoinRoomRequest{RoomId: roomID}}})
	if c3.waitRoomFrom(0, func(event *daerapi.RoomEvent) bool { return event.GetSnapshot() != nil }) == nil {
		t.Fatal("joiner did not receive snapshot")
	}

	// 进房来源经 WS → 房间 → RoomState 广播给全房。
	if c1.waitRoomFrom(0, func(event *daerapi.RoomEvent) bool {
		for _, p := range event.GetRoom().GetPlayers() {
			if p.GetUserId() == "user-2" {
				return p.GetJoinSource() == daerapi.JoinSource_JOIN_SOURCE_INVITE_LINK && p.GetInviterNickname() == "user-1"
			}
		}
		return false
	}) == nil {
		t.Fatal("invite join source was not broadcast")
	}
	if c1.waitRoomFrom(0, func(event *daerapi.RoomEvent) bool {
		for _, p := range event.GetRoom().GetPlayers() {
			if p.GetUserId() == "user-3" {
				return p.GetJoinSource() == daerapi.JoinSource_JOIN_SOURCE_ROOM_ID
			}
		}
		return false
	}) == nil {
		t.Fatal("room id join source was not broadcast")
	}

	for _, client := range []*wsClient{c1, c2, c3} {
		client.sendRoom(&daerapi.RoomCmd{Body: &daerapi.RoomCmd_Ready{Ready: &daerapi.ReadyRequest{Ready: true}}})
	}

	for _, client := range []*wsClient{c1, c2, c3} {
		if client.waitRoomFrom(0, func(event *daerapi.RoomEvent) bool { return event.GetStart() != nil }) == nil {
			t.Fatal("game start was not broadcast")
		}
	}

	if c1.waitRoomFrom(0, func(event *daerapi.RoomEvent) bool {
		state := event.GetState()
		return state != nil && state.GetPhase() == game.PhasePlaying.String()
	}) == nil {
		t.Fatal("game did not reach playing phase")
	}

	state := c1.latestState()
	clients := map[string]*wsClient{"user-1": c1, "user-2": c2, "user-3": c3}
	seat := int(state.GetCurrentSeat())
	actor := clients[state.GetPlayers()[seat].GetUserId()]
	if actor == nil {
		t.Fatalf("no connection for seat %d", seat)
	}
	actorState := actor.latestState()
	mark := actor.roomMark()

	if quads := actorState.GetSelfQuadCards(); len(quads) > 0 {
		actor.sendGame(&daerapi.GameCmd{Body: &daerapi.GameCmd_DeclareQuad{
			DeclareQuad: &daerapi.DeclareQuadRequest{Card: quads[0]},
		}})
	} else {
		card := legalDiscard(t, actorState.GetSelfHand())
		actor.sendGame(&daerapi.GameCmd{Body: &daerapi.GameCmd_Discard{
			Discard: &daerapi.DiscardRequest{Card: card},
		}})
	}

	if actor.waitRoomFrom(mark, func(event *daerapi.RoomEvent) bool {
		return event.GetState() != nil || event.GetResult() != nil
	}) == nil {
		t.Fatal("no state broadcast after action")
	}
}

func legalDiscard(t *testing.T, hand []*daerapi.Card) *daerapi.Card {
	t.Helper()
	counts := make(map[int32]int, len(hand))
	for _, card := range hand {
		counts[int32(card.GetSuit())*100+int32(card.GetRank())]++
	}
	for _, card := range hand {
		if counts[int32(card.GetSuit())*100+int32(card.GetRank())] < 3 {
			return card
		}
	}
	t.Fatal("no legal discard candidate")
	return nil
}

// TestWebSocketKickVoteFlow 验证踢人投票从网关路由到房间、再广播结果的完整链路。
func TestWebSocketKickVoteFlow(t *testing.T) {
	tickets := &fakeTickets{tickets: map[string]cache.Ticket{
		"t1": {UserID: "user-1", SessionID: "sess-1"},
		"t2": {UserID: "user-2", SessionID: "sess-2"},
		"t3": {UserID: "user-3", SessionID: "sess-3"},
	}}
	manager := room.NewManager(room.Options{
		TickInterval:   10 * time.Millisecond,
		DeclareTimeout: time.Second,
		ClaimTimeout:   time.Second,
		TurnTimeout:    time.Minute,
	})
	cfg := gateway.Config{
		HeartbeatInterval: 0,
		HelloTimeout:      2 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      2 * time.Second,
		ResumeWindow:      time.Minute,
		AllowAllOrigins:   true,
	}
	server := httptest.NewServer(gateway.NewServer(cfg, tickets, manager, nil).Handler())
	defer server.Close()
	baseURL := "ws" + strings.TrimPrefix(server.URL, "http") + "/ws"

	c1 := dialWS(t, baseURL, "t1")
	c1.hello(uint32(protocol.Version))
	c1.sendRoom(&daerapi.RoomCmd{Body: &daerapi.RoomCmd_Create{Create: &daerapi.CreateRoomRequest{
		GameMode: "classic",
		Rounds:   1,
		Rules:    protoconv.RuleConfigToProto(game.DefaultRuleConfig()),
	}}})
	snapshot := c1.waitRoomFrom(0, func(event *daerapi.RoomEvent) bool { return event.GetSnapshot() != nil })
	if snapshot == nil {
		t.Fatal("creator did not receive snapshot")
	}
	roomID := snapshot.GetSnapshot().GetRoom().GetRoomId()

	c2 := dialWS(t, baseURL, "t2")
	c2.hello(uint32(protocol.Version))
	c3 := dialWS(t, baseURL, "t3")
	c3.hello(uint32(protocol.Version))
	for _, client := range []*wsClient{c2, c3} {
		client.sendRoom(&daerapi.RoomCmd{Body: &daerapi.RoomCmd_Join{Join: &daerapi.JoinRoomRequest{RoomId: roomID}}})
		if client.waitRoomFrom(0, func(event *daerapi.RoomEvent) bool { return event.GetSnapshot() != nil }) == nil {
			t.Fatal("joiner did not receive snapshot")
		}
	}

	mark := c1.roomMark()
	c1.sendRoom(&daerapi.RoomCmd{Body: &daerapi.RoomCmd_VoteKick{VoteKick: &daerapi.VoteKickRequest{
		RoomId:       roomID,
		TargetUserId: "user-3",
		Agree:        true,
	}}})
	pending := c1.waitRoomFrom(mark, func(event *daerapi.RoomEvent) bool {
		return event.GetRoom().GetKickVote() != nil
	})
	if pending == nil {
		t.Fatal("kick vote state was not broadcast")
	}
	vote := pending.GetRoom().GetKickVote()
	if vote.GetInitiatorSeat() != 0 || vote.GetTargetSeat() != 2 || vote.GetTargetUserId() != "user-3" {
		t.Fatalf("unexpected kick vote: %+v", vote)
	}

	c2.sendRoom(&daerapi.RoomCmd{Body: &daerapi.RoomCmd_VoteKick{VoteKick: &daerapi.VoteKickRequest{
		RoomId: roomID,
		Agree:  true,
	}}})
	resultEvent := c1.waitRoomFrom(mark, func(event *daerapi.RoomEvent) bool {
		return event.GetKickVoteResult() != nil
	})
	if resultEvent == nil {
		t.Fatal("kick vote result was not broadcast")
	}
	result := resultEvent.GetKickVoteResult()
	if !result.GetPassed() || result.GetTargetUserId() != "user-3" || result.GetRejectorSeat() != -1 {
		t.Fatalf("unexpected kick result: %+v", result)
	}

	closed := c3.waitRoomFrom(0, func(event *daerapi.RoomEvent) bool { return event.GetClosed() != nil })
	if closed == nil || closed.GetClosed().GetReason() != room.CloseReasonKicked {
		t.Fatalf("target closed event = %+v, want reason %q", closed, room.CloseReasonKicked)
	}
	if c1.waitRoomFrom(mark, func(event *daerapi.RoomEvent) bool {
		roomState := event.GetRoom()
		return roomState != nil && roomState.GetKickVote() == nil && len(roomState.GetPlayers()) == 2
	}) == nil {
		t.Fatal("target was not removed from room state")
	}
}
