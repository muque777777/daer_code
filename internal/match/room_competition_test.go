package match

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/heroiclabs/nakama-common/runtime"

	roompkg "github.com/muque777777/daer_code/internal/room"
)

type fakePresence struct {
	userID string
}

func (p fakePresence) GetUserId() string                 { return p.userID }
func (p fakePresence) GetSessionId() string              { return "session-" + p.userID }
func (p fakePresence) GetNodeId() string                 { return "node-1" }
func (p fakePresence) GetHidden() bool                   { return false }
func (p fakePresence) GetPersistence() bool              { return false }
func (p fakePresence) GetUsername() string               { return p.userID }
func (p fakePresence) GetStatus() string                 { return "" }
func (p fakePresence) GetReason() runtime.PresenceReason { return runtime.PresenceReasonJoin }

type fakeCompetitionMembers struct {
	active bool
	err    error
	calls  int
}

func (f *fakeCompetitionMembers) IsActiveCompetitionMember(_ context.Context, _, _ string) (bool, error) {
	f.calls++
	return f.active, f.err
}

type fakeLogger struct{}

func (fakeLogger) Debug(string, ...interface{})                     {}
func (fakeLogger) Info(string, ...interface{})                      {}
func (fakeLogger) Warn(string, ...interface{})                      {}
func (fakeLogger) Error(string, ...interface{})                     {}
func (fakeLogger) WithField(string, interface{}) runtime.Logger     { return fakeLogger{} }
func (fakeLogger) WithFields(map[string]interface{}) runtime.Logger { return fakeLogger{} }
func (fakeLogger) Fields() map[string]interface{}                   { return nil }

func newCompetitionRoom(competitionID string) *roomState {
	return &roomState{
		RoomID:        "100001",
		Status:        roompkg.StatusWaiting,
		MaxPlayers:    3,
		CompetitionID: competitionID,
		Players:       map[string]*player{},
	}
}

func TestMatchJoinAttemptCompetitionMemberRequired(t *testing.T) {
	members := &fakeCompetitionMembers{active: false}
	room := newCompetitionRoom("123456")
	_, ok, reason := (&RoomMatch{members: members}).MatchJoinAttempt(
		context.Background(), fakeLogger{}, nil, nil, nil, 0, room, fakePresence{userID: "user-2"}, nil)

	if ok {
		t.Fatal("非成员加入比赛房间应被拒绝")
	}
	if !strings.Contains(reason, "COMPETITION_MEMBER_REQUIRED") {
		t.Fatalf("reason = %q, want COMPETITION_MEMBER_REQUIRED", reason)
	}
	if members.calls != 1 {
		t.Fatalf("membership calls = %d, want 1", members.calls)
	}
}

func TestMatchJoinAttemptCompetitionMemberAllowed(t *testing.T) {
	members := &fakeCompetitionMembers{active: true}
	room := newCompetitionRoom("123456")
	_, ok, reason := (&RoomMatch{members: members}).MatchJoinAttempt(
		context.Background(), fakeLogger{}, nil, nil, nil, 0, room, fakePresence{userID: "user-2"}, nil)

	if !ok {
		t.Fatalf("成员加入比赛房间应允许，reason = %q", reason)
	}
	if members.calls != 1 {
		t.Fatalf("membership calls = %d, want 1", members.calls)
	}
}

func TestMatchJoinAttemptCompetitionCheckError(t *testing.T) {
	members := &fakeCompetitionMembers{err: errors.New("db down")}
	room := newCompetitionRoom("123456")
	_, ok, reason := (&RoomMatch{members: members}).MatchJoinAttempt(
		context.Background(), fakeLogger{}, nil, nil, nil, 0, room, fakePresence{userID: "user-2"}, nil)

	if ok {
		t.Fatal("成员校验失败时应拒绝加入")
	}
	if !strings.Contains(reason, "COMPETITION_UNAVAILABLE") {
		t.Fatalf("reason = %q, want COMPETITION_UNAVAILABLE", reason)
	}
}

func TestMatchJoinAttemptCompetitionReconnect(t *testing.T) {
	members := &fakeCompetitionMembers{active: false}
	room := newCompetitionRoom("123456")
	room.Players["user-1"] = &player{UserID: "user-1"}
	_, ok, reason := (&RoomMatch{members: members}).MatchJoinAttempt(
		context.Background(), fakeLogger{}, nil, nil, nil, 0, room, fakePresence{userID: "user-1"}, nil)

	if !ok {
		t.Fatalf("已在房间内的玩家重连应允许，reason = %q", reason)
	}
	if members.calls != 0 {
		t.Fatalf("重连不应触发比赛成员校验，calls = %d", members.calls)
	}
}

func TestMatchJoinAttemptNoCompetition(t *testing.T) {
	members := &fakeCompetitionMembers{active: false}
	room := newCompetitionRoom("")
	_, ok, reason := (&RoomMatch{members: members}).MatchJoinAttempt(
		context.Background(), fakeLogger{}, nil, nil, nil, 0, room, fakePresence{userID: "user-2"}, nil)

	if !ok {
		t.Fatalf("普通房间应允许加入，reason = %q", reason)
	}
	if members.calls != 0 {
		t.Fatalf("普通房间不应触发比赛成员校验，calls = %d", members.calls)
	}
}
