package room

import (
	"context"
	"testing"
	"time"

	daerapi "github.com/muque777777/daer_code/api"
)

// startWaitingRoom 创建房间并加入三人，保持等待阶段。
func startWaitingRoom(t *testing.T) (*Manager, string, []*fakeConn) {
	t.Helper()
	manager := NewManager(snapshotOptions(nil))
	ctx := context.Background()
	conns := []*fakeConn{
		newFakeConn("user-1", "sess-1"),
		newFakeConn("user-2", "sess-2"),
		newFakeConn("user-3", "sess-3"),
	}
	if err := manager.Create(ctx, conns[0], &daerapi.CreateRoomRequest{Rules: testRules()}); err != nil {
		t.Fatalf("create: %v", err)
	}
	roomID := conns[0].find(func(ev *daerapi.RoomEvent) bool {
		return ev.GetSnapshot() != nil
	}).GetSnapshot().GetRoom().GetRoomId()
	for _, conn := range conns[1:] {
		if err := manager.Join(ctx, conn, roomID, 0, 0, JoinInfo{}); err != nil {
			t.Fatalf("join %s: %v", conn.userID, err)
		}
	}
	t.Cleanup(manager.Shutdown)
	return manager, roomID, conns
}

// TestKickVotePassRemovesTargetAndBansRejoin 除目标外全员同意后目标被移出并禁止再次加入。
func TestKickVotePassRemovesTargetAndBansRejoin(t *testing.T) {
	manager, roomID, conns := startWaitingRoom(t)
	ctx := context.Background()

	mark := conns[0].count()
	if err := manager.VoteKick(ctx, conns[0], roomID, "user-3", true, ""); err != nil {
		t.Fatalf("initiate kick vote: %v", err)
	}
	stateEv := conns[0].findAfter(mark, func(ev *daerapi.RoomEvent) bool {
		return ev.GetRoom().GetKickVote() != nil
	})
	if stateEv == nil {
		t.Fatal("kick vote state was not broadcast")
	}
	vote := stateEv.GetRoom().GetKickVote()
	if vote.GetInitiatorSeat() != 0 || vote.GetTargetSeat() != 2 || vote.GetTargetUserId() != "user-3" {
		t.Fatalf("unexpected kick vote: %+v", vote)
	}
	if conns[0].findAfter(mark, func(ev *daerapi.RoomEvent) bool {
		return ev.GetKickVoteResult() != nil
	}) != nil {
		t.Fatal("kick vote passed before all voters agreed")
	}

	// 投票进行中只需表态，目标由服务端当前投票决定。
	if err := manager.VoteKick(ctx, conns[1], roomID, "", true, ""); err != nil {
		t.Fatalf("agree kick vote: %v", err)
	}
	resultEv := conns[0].findAfter(mark, func(ev *daerapi.RoomEvent) bool {
		return ev.GetKickVoteResult() != nil
	})
	if resultEv == nil {
		t.Fatal("kick vote result not broadcast")
	}
	result := resultEv.GetKickVoteResult()
	if !result.GetPassed() || result.GetTargetUserId() != "user-3" || result.GetRejectorSeat() != -1 {
		t.Fatalf("unexpected kick result: %+v", result)
	}

	closed := conns[2].find(func(ev *daerapi.RoomEvent) bool { return ev.GetClosed() != nil })
	if closed == nil || closed.GetClosed().GetReason() != CloseReasonKicked {
		t.Fatalf("target closed event = %+v, want reason %q", closed, CloseReasonKicked)
	}

	if !waitFor(t, time.Second, func() bool {
		ev := conns[0].findAfter(mark, func(ev *daerapi.RoomEvent) bool {
			room := ev.GetRoom()
			return room != nil && room.GetKickVote() == nil && len(room.GetPlayers()) == 2
		})
		return ev != nil
	}) {
		t.Fatal("target was not removed after kick vote passed")
	}

	// 被踢者在本房间解散前不能再次加入。
	if err := manager.Join(ctx, conns[2], roomID, 0, 0, JoinInfo{}); err != ErrKickedFromRoom {
		t.Fatalf("rejoin after kick = %v, want ErrKickedFromRoom", err)
	}
}

// TestKickVoteRejectEndsVote 任一成员拒绝立即结束投票，目标留在房间。
func TestKickVoteRejectEndsVote(t *testing.T) {
	manager, roomID, conns := startWaitingRoom(t)
	ctx := context.Background()

	mark := conns[1].count()
	if err := manager.VoteKick(ctx, conns[1], roomID, "user-3", true, ""); err != nil {
		t.Fatalf("initiate kick vote: %v", err)
	}
	if err := manager.VoteKick(ctx, conns[0], roomID, "", false, ""); err != nil {
		t.Fatalf("reject kick vote: %v", err)
	}
	resultEv := conns[1].findAfter(mark, func(ev *daerapi.RoomEvent) bool {
		return ev.GetKickVoteResult() != nil
	})
	if resultEv == nil {
		t.Fatal("kick vote result not broadcast")
	}
	result := resultEv.GetKickVoteResult()
	if result.GetPassed() || result.GetRejectorSeat() != 0 || result.GetTargetSeat() != 2 {
		t.Fatalf("unexpected reject result: %+v", result)
	}
	if conns[2].find(func(ev *daerapi.RoomEvent) bool { return ev.GetClosed() != nil }) != nil {
		t.Fatal("target should stay in room after a rejected vote")
	}
	if !manager.Owns(roomID) {
		t.Fatal("room should stay alive after a rejected kick vote")
	}
}

// TestKickVoteRejectsIllegalTargets 目标不能是房主或自己，也不能是不存在的成员。
func TestKickVoteRejectsIllegalTargets(t *testing.T) {
	manager, roomID, conns := startWaitingRoom(t)
	ctx := context.Background()

	if err := manager.VoteKick(ctx, conns[0], roomID, "user-1", true, ""); err != ErrKickVoteUnavailable {
		t.Fatalf("kick self = %v, want ErrKickVoteUnavailable", err)
	}
	if err := manager.VoteKick(ctx, conns[1], roomID, "user-1", true, ""); err != ErrCannotKickOwner {
		t.Fatalf("kick owner = %v, want ErrCannotKickOwner", err)
	}
	if err := manager.VoteKick(ctx, conns[0], roomID, "user-404", true, ""); err != ErrKickVoteUnavailable {
		t.Fatalf("kick missing member = %v, want ErrKickVoteUnavailable", err)
	}
	outsider := newFakeConn("user-9", "sess-9")
	if err := manager.VoteKick(ctx, outsider, roomID, "user-3", true, ""); err != ErrNotInRoom {
		t.Fatalf("kick from outsider = %v, want ErrNotInRoom", err)
	}
}

// TestKickVoteRequiresWaitingStage 行牌中禁止踢人。
func TestKickVoteRequiresWaitingStage(t *testing.T) {
	manager := NewManager(snapshotOptions(nil))
	roomID, conns := startThreePlayerGame(t, manager)

	if err := manager.VoteKick(context.Background(), conns[0], roomID, "user-3", true, ""); err != ErrKickVoteUnavailable {
		t.Fatalf("kick during playing = %v, want ErrKickVoteUnavailable", err)
	}
}

// TestKickVoteRequiresThreeMembers 不足 3 人时不能发起踢人投票。
func TestKickVoteRequiresThreeMembers(t *testing.T) {
	manager := NewManager(snapshotOptions(nil))
	ctx := context.Background()
	owner := newFakeConn("user-1", "sess-1")
	guest := newFakeConn("user-2", "sess-2")
	if err := manager.Create(ctx, owner, &daerapi.CreateRoomRequest{Rules: testRules()}); err != nil {
		t.Fatalf("create: %v", err)
	}
	roomID := owner.find(func(ev *daerapi.RoomEvent) bool {
		return ev.GetSnapshot() != nil
	}).GetSnapshot().GetRoom().GetRoomId()
	if err := manager.Join(ctx, guest, roomID, 0, 0, JoinInfo{}); err != nil {
		t.Fatalf("join: %v", err)
	}
	t.Cleanup(manager.Shutdown)

	if err := manager.VoteKick(ctx, owner, roomID, "user-2", true, ""); err != ErrKickVoteUnavailable {
		t.Fatalf("kick with two members = %v, want ErrKickVoteUnavailable", err)
	}
}

// TestKickVoteTargetCannotVote 目标玩家既不能同意也不能拒绝。
func TestKickVoteTargetCannotVote(t *testing.T) {
	manager, roomID, conns := startWaitingRoom(t)
	ctx := context.Background()

	if err := manager.VoteKick(ctx, conns[0], roomID, "user-3", true, ""); err != nil {
		t.Fatalf("initiate kick vote: %v", err)
	}
	if err := manager.VoteKick(ctx, conns[2], roomID, "", true, ""); err != ErrKickVoteUnavailable {
		t.Fatalf("target agree = %v, want ErrKickVoteUnavailable", err)
	}
	if err := manager.VoteKick(ctx, conns[2], roomID, "", false, ""); err != ErrKickVoteUnavailable {
		t.Fatalf("target reject = %v, want ErrKickVoteUnavailable", err)
	}
	// 目标表态无效，其他成员同意后仍可正常通过。
	if err := manager.VoteKick(ctx, conns[1], roomID, "", true, ""); err != nil {
		t.Fatalf("other member agree: %v", err)
	}
}

// TestKickVoteCancelledOnLeave 成员离开时进行中的踢人投票作废。
func TestKickVoteCancelledOnLeave(t *testing.T) {
	manager, roomID, conns := startWaitingRoom(t)
	ctx := context.Background()

	mark := conns[0].count()
	if err := manager.VoteKick(ctx, conns[0], roomID, "user-3", true, ""); err != nil {
		t.Fatalf("initiate kick vote: %v", err)
	}
	if err := manager.Leave(ctx, conns[1], roomID, ""); err != nil {
		t.Fatalf("leave: %v", err)
	}
	if !waitFor(t, time.Second, func() bool {
		return conns[0].findAfter(mark, func(ev *daerapi.RoomEvent) bool {
			room := ev.GetRoom()
			return room != nil && room.GetKickVote() == nil && len(room.GetPlayers()) == 2
		}) != nil
	}) {
		t.Fatal("kick vote was not cancelled after a member left")
	}
	if err := manager.VoteKick(ctx, conns[0], roomID, "", true, ""); err != ErrKickVoteUnavailable {
		t.Fatalf("agree after vote cancelled = %v, want ErrKickVoteUnavailable", err)
	}
}

// TestKickVoteCancelledOnRoundStart 开局时进行中的踢人投票作废。
func TestKickVoteCancelledOnRoundStart(t *testing.T) {
	manager, roomID, conns := startWaitingRoom(t)
	ctx := context.Background()

	mark := conns[0].count()
	if err := manager.VoteKick(ctx, conns[0], roomID, "user-3", true, ""); err != nil {
		t.Fatalf("initiate kick vote: %v", err)
	}
	for _, conn := range conns {
		if err := manager.Ready(ctx, conn, true, ""); err != nil {
			t.Fatalf("ready %s: %v", conn.userID, err)
		}
	}
	ev := conns[0].findAfter(mark, func(ev *daerapi.RoomEvent) bool {
		room := ev.GetRoom()
		return room != nil && room.GetStatus() == StatusPlaying
	})
	if ev == nil {
		t.Fatal("room did not enter playing status")
	}
	if ev.GetRoom().GetKickVote() != nil {
		t.Fatal("kick vote should be cleared when the round starts")
	}
	if got := len(ev.GetRoom().GetPlayers()); got != 3 {
		t.Fatalf("players = %d, want 3", got)
	}
}
