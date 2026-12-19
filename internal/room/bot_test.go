package room

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"testing"
	"time"

	daerapi "github.com/muque777777/daer_code/api"
)

type fakeBotPool struct {
	next int
}

func (p *fakeBotPool) Lease(_ context.Context, _ string, _ string) (BotAccount, error) {
	p.next++
	id := fmt.Sprintf("bot-%d", p.next)
	return BotAccount{UserID: id, Nickname: "机器人" + id, AvatarURL: "data:image/svg+xml,x"}, nil
}

func (p *fakeBotPool) Release(_ string, _ []string)   {}
func (p *fakeBotPool) Adopt(_ string, _ []BotAccount) {}

func newTestMatchRoom(t *testing.T, opts Options) (*Room, []*fakeConn) {
	t.Helper()
	if opts.Log == nil {
		opts.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	opts.applyDefaults()
	conns := []*fakeConn{
		newFakeConn("user-1", "sess-1"),
		newFakeConn("user-2", "sess-2"),
		newFakeConn("user-3", "sess-3"),
	}
	room, err := newMatchRoom("room-match", 1, conns[0], &daerapi.MatchRoomRequest{GameMode: "classic", Rounds: 4}, opts)
	if err != nil {
		t.Fatalf("new match room: %v", err)
	}
	for _, conn := range conns[1:] {
		if err := room.joinLocked(conn, 0, 0, JoinInfo{}); err != nil {
			t.Fatalf("join %s: %v", conn.userID, err)
		}
	}
	return room, conns
}

// 匹配房没有房主，也不允许任何玩家解散或发起解散投票。
func TestMatchRoomHasNoOwner(t *testing.T) {
	room, _ := newTestMatchRoom(t, Options{})

	if room.ownerID != "" {
		t.Fatalf("match room ownerID = %q, want empty", room.ownerID)
	}
	if err := room.dissolve("user-1"); err != ErrNotOwner {
		t.Fatalf("dissolve err = %v, want %v", err, ErrNotOwner)
	}
	if err := room.voteDissolve("user-1", true); err != ErrNotOwner {
		t.Fatalf("voteDissolve err = %v, want %v", err, ErrNotOwner)
	}
}

// 匹配场行牌中退出：座位保留、转普通托管并写入预留；本场结束前重新进房恢复原座位。
func TestMatchRoomLeaveKeepsSeatAndRejoinRestores(t *testing.T) {
	now := time.Now()
	pool := &fakeMatchPool{}
	room, conns := newTestMatchRoom(t, Options{
		Now:       func() time.Time { return now },
		MatchPool: pool,
		NodeID:    "room-1",
	})
	room.status = StatusPlaying
	room.sessionID = "sess-1"

	if err := room.leaveLocked("user-2"); err != nil {
		t.Fatalf("leave during round: %v", err)
	}
	m := room.members["user-2"]
	if m == nil || !m.left || !m.trusteeAuto || m.conn != nil {
		t.Fatalf("seat not kept as trustee: %+v", m)
	}
	if _, ok := pool.reserves["user-2"]; !ok {
		t.Fatal("reserve not written on leave")
	}

	if err := room.joinLocked(conns[1], 0, 0, JoinInfo{}); err != nil {
		t.Fatalf("rejoin: %v", err)
	}
	if m.left || m.trusteeAuto || m.conn == nil {
		t.Fatalf("rejoin did not restore seat: %+v", m)
	}
	if _, ok := pool.reserves["user-2"]; ok {
		t.Fatal("reserve not cleared on rejoin")
	}
}

// 匹配场结算后等待截止时间到点应回收房间。
func TestMatchRoomWaitDeadlineDissolves(t *testing.T) {
	now := time.Now()
	pool := &fakeMatchPool{}
	room, _ := newTestMatchRoom(t, Options{
		Now:       func() time.Time { return now },
		MatchPool: pool,
	})
	room.status = StatusWaiting
	room.waitDeadline = now.Add(-time.Second)

	room.checkMatchWaitDeadline(now)
	if room.status != StatusDissolved {
		t.Fatalf("status = %q, want dissolved", room.status)
	}
	for userID := range pool.reserves {
		t.Fatalf("reserve %s not cleared on dissolve", userID)
	}
}

type fakeMatchPool struct {
	upserts  map[string]MatchRoomMeta
	reserves map[string]MatchReserve
}

func (p *fakeMatchPool) UpsertRoom(_ context.Context, meta MatchRoomMeta) error {
	if p.upserts == nil {
		p.upserts = make(map[string]MatchRoomMeta)
	}
	p.upserts[meta.RoomID] = meta
	return nil
}

func (p *fakeMatchPool) RemoveRoom(_ context.Context, roomID string) error {
	delete(p.upserts, roomID)
	return nil
}

func (p *fakeMatchPool) SetReserve(_ context.Context, userID string, reserve MatchReserve, _ time.Duration) error {
	if p.reserves == nil {
		p.reserves = make(map[string]MatchReserve)
	}
	p.reserves[userID] = reserve
	return nil
}

func (p *fakeMatchPool) GetReserve(_ context.Context, userID string) (MatchReserve, bool, error) {
	reserve, ok := p.reserves[userID]
	return reserve, ok, nil
}

func (p *fakeMatchPool) ClearReserve(_ context.Context, userID, roomID string) error {
	if reserve, ok := p.reserves[userID]; ok && (roomID == "" || reserve.RoomID == roomID) {
		delete(p.reserves, userID)
	}
	return nil
}

// 一场结束后有真人离开时，应重新开始补位计时并最终补入机器人。
func TestMatchRoomReschedulesBotFillAfterLeave(t *testing.T) {
	now := time.Now()
	pool := &fakeBotPool{}
	room, _ := newTestMatchRoom(t, Options{
		Now:        func() time.Time { return now },
		Bots:       pool,
		BotFillMin: 5 * time.Second,
		BotFillMax: 5 * time.Second,
	})

	// 模拟一场结束：机器人已退出、真人满员，补位计时被清零。
	room.status = StatusWaiting
	room.removeBotsLocked()
	room.scheduleBotFillLocked()
	if !room.botFillDeadline.IsZero() {
		t.Fatalf("deadline should be cleared while full, got %v", room.botFillDeadline)
	}

	if err := room.leaveLocked("user-2"); err != nil {
		t.Fatalf("leave: %v", err)
	}
	if room.botFillDeadline.IsZero() {
		t.Fatal("bot fill deadline not rescheduled after player left")
	}

	now = now.Add(6 * time.Second)
	room.fillBotsLocked(now)
	if len(room.members) != room.maxPlayers {
		t.Fatalf("members = %d, want %d", len(room.members), room.maxPlayers)
	}
	if !room.hasBotLocked() {
		t.Fatal("no bot joined after fill deadline")
	}
}
