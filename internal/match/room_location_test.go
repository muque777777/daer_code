package match

import (
	"context"
	"testing"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"
	"google.golang.org/protobuf/proto"

	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/game"
	roompkg "github.com/muque777777/daer_code/internal/room"
)

func TestLocationFromMetadata(t *testing.T) {
	cases := []struct {
		name     string
		metadata map[string]string
		wantOK   bool
		wantLat  float64
		wantLng  float64
	}{
		{"valid", map[string]string{"lat": "39.9087", "lng": "116.3975"}, true, 39.909, 116.398},
		{"trim", map[string]string{"lat": " 39.9087 ", "lng": " 116.3975 "}, true, 39.909, 116.398},
		{"missing", nil, false, 0, 0},
		{"no lat", map[string]string{"lng": "116.3975"}, false, 0, 0},
		{"not number", map[string]string{"lat": "abc", "lng": "116.3975"}, false, 0, 0},
		{"lat out of range", map[string]string{"lat": "91", "lng": "116.3975"}, false, 0, 0},
		{"lng out of range", map[string]string{"lat": "39.9", "lng": "181"}, false, 0, 0},
		{"zero point", map[string]string{"lat": "0", "lng": "0"}, false, 0, 0},
	}
	for _, c := range cases {
		got, ok := locationFromMetadata(c.metadata)
		if ok != c.wantOK {
			t.Fatalf("%s: ok = %v，期望 %v", c.name, ok, c.wantOK)
		}
		if ok && (got.Lat != c.wantLat || got.Lng != c.wantLng) {
			t.Fatalf("%s: 坐标 = %+v，期望 (%v, %v)", c.name, got, c.wantLat, c.wantLng)
		}
	}
}

func TestSameLocation(t *testing.T) {
	base := geoPoint{Lat: 39.9087, Lng: 116.3975}
	cases := []struct {
		name string
		b    geoPoint
		want bool
	}{
		{"same point", base, true},
		{"about 100m", geoPoint{Lat: 39.9096, Lng: 116.3975}, true},
		{"about 444m", geoPoint{Lat: 39.9127, Lng: 116.3975}, true},
		{"about 666m", geoPoint{Lat: 39.9147, Lng: 116.3975}, false},
		{"another city", geoPoint{Lat: 31.2304, Lng: 121.4737}, false},
	}
	for _, c := range cases {
		if got := sameLocation(base, c.b); got != c.want {
			t.Fatalf("%s: sameLocation = %v，期望 %v（距离 %.0fm）", c.name, got, c.want, distanceMeters(base, c.b))
		}
	}
}

func loc(lat, lng float64) *geoPoint {
	return &geoPoint{Lat: lat, Lng: lng}
}

func locationTestRoom(players map[string]*player) *roomState {
	room := &roomState{
		RoomID:            "room",
		Status:            roompkg.StatusWaiting,
		MaxPlayers:        3,
		Rounds:            1,
		Players:           players,
		Rules:             game.DefaultRuleConfig(),
		PendingLocations:  map[string]geoPoint{},
		LocationConfirmed: map[string]bool{},
	}
	room.TotalDeltas = make([]int, room.MaxPlayers)
	return room
}

func TestLocationGateRequiresAllConfirmed(t *testing.T) {
	room := locationTestRoom(map[string]*player{
		"a": {UserID: "a", Seat: 0, Location: loc(39.9087, 116.3975)},
		"b": {UserID: "b", Seat: 1, Location: loc(39.9096, 116.3975)},
		"c": {UserID: "c", Seat: 2, Location: loc(31.2304, 121.4737)},
	})
	if room.locationGateSatisfied() {
		t.Fatal("存在未确认冲突时不应满足开局门槛")
	}
	if got := room.locationPendingCount(); got != 2 {
		t.Fatalf("待确认人数 = %d，期望 2", got)
	}
	room.LocationConfirmed["a"] = true
	if room.locationGateSatisfied() {
		t.Fatal("只确认一方不应满足开局门槛")
	}
	if got := room.locationPendingCount(); got != 1 {
		t.Fatalf("待确认人数 = %d，期望 1", got)
	}
	room.LocationConfirmed["b"] = true
	if !room.locationGateSatisfied() {
		t.Fatal("冲突双方都确认后应满足开局门槛")
	}
	if got := room.locationPendingCount(); got != 0 {
		t.Fatalf("待确认人数 = %d，期望 0", got)
	}
}

func TestLocationConfirmSurvivesSecondSession(t *testing.T) {
	room := locationTestRoom(map[string]*player{
		"a": {UserID: "a", Seat: 0, Location: loc(39.9087, 116.3975), Ready: true},
		"b": {UserID: "b", Seat: 1, Location: loc(39.9096, 116.3975), Ready: true},
		"c": {UserID: "c", Seat: 2, Location: loc(31.2304, 121.4737), Ready: true},
	})
	room.LocationConfirmed["a"] = true
	room.LocationConfirmed["b"] = true

	room.resetSessionState()

	if !room.LocationConfirmed["a"] || !room.LocationConfirmed["b"] {
		t.Fatal("同一房间第二场不应清空位置确认状态")
	}
	if !room.locationGateSatisfied() {
		t.Fatal("第二场开局不应再次要求位置确认")
	}
}

func TestJoinWithLocationBroadcastsConflict(t *testing.T) {
	m := &RoomMatch{}
	room := locationTestRoom(map[string]*player{})
	dispatcher := &recordingDispatcher{}

	join := func(uid string, metadata map[string]string) {
		presence := fakePresence{userID: uid}
		if _, ok, reason := m.MatchJoinAttempt(context.Background(), fakeLogger{}, nil, nil, dispatcher, 0, room, presence, metadata); !ok {
			t.Fatalf("%s 加入失败: %s", uid, reason)
		}
		m.MatchJoin(context.Background(), fakeLogger{}, nil, nil, dispatcher, 0, room, []runtime.Presence{presence})
	}
	join("a", map[string]string{"lat": "39.9087", "lng": "116.3975"})
	join("b", map[string]string{"lat": "39.9096", "lng": "116.3975"})
	join("c", map[string]string{"lat": "31.2304", "lng": "121.4737"})

	if room.Players["b"].Location == nil {
		t.Fatal("玩家 b 的经纬度未被记录")
	}

	conflictIndex := -1
	for i, msg := range dispatcher.messages {
		if msg.opCode == eventLocationAlert {
			conflictIndex = i
		}
	}
	if conflictIndex < 1 {
		t.Fatalf("未广播 LocationConflictEvent，消息数 %d", len(dispatcher.messages))
	}
	if dispatcher.messages[conflictIndex-1].opCode != eventState {
		t.Fatal("LocationConflictEvent 之前应先广播 RoomState")
	}

	var state daerapi.RoomState
	if err := proto.Unmarshal(dispatcher.messages[conflictIndex-1].data, &state); err != nil {
		t.Fatalf("解析 RoomState 失败: %v", err)
	}
	if len(state.LocationConflicts) != 1 {
		t.Fatalf("冲突对数 = %d，期望 1", len(state.LocationConflicts))
	}
	if state.LocationConfirmPending != 2 {
		t.Fatalf("待确认人数 = %d，期望 2", state.LocationConfirmPending)
	}

	var event daerapi.LocationConflictEvent
	if err := proto.Unmarshal(dispatcher.messages[conflictIndex].data, &event); err != nil {
		t.Fatalf("解析 LocationConflictEvent 失败: %v", err)
	}
	if len(event.Nicknames) != 2 {
		t.Fatalf("提示昵称数 = %d，期望 2（a、b）", len(event.Nicknames))
	}
	for _, name := range event.Nicknames {
		if name != "a" && name != "b" {
			t.Fatalf("提示昵称中出现非冲突玩家: %q", name)
		}
	}
	if len(event.Players) != 2 {
		t.Fatalf("提示坐标数 = %d，期望 2", len(event.Players))
	}
	for _, pl := range event.Players {
		if pl.UserId == "a" && (pl.Lat != 39.909 || pl.Lng != 116.398) {
			t.Fatalf("玩家 a 坐标 = (%v, %v)，期望 (39.909, 116.398)", pl.Lat, pl.Lng)
		}
		if pl.UserId == "b" && (pl.Lat != 39.91 || pl.Lng != 116.398) {
			t.Fatalf("玩家 b 坐标 = (%v, %v)，期望 (39.91, 116.398)", pl.Lat, pl.Lng)
		}
	}
}

// 新玩家进房后旧确认全部作废；已有玩家重连不重置确认。
func TestNewPlayerJoinResetsLocationConfirm(t *testing.T) {
	m := &RoomMatch{}
	room := locationTestRoom(map[string]*player{
		"a": {UserID: "a", Seat: 0, Location: loc(39.9087, 116.3975), presence: fakePresence{userID: "a"}},
		"b": {UserID: "b", Seat: 1, Location: loc(39.9096, 116.3975), presence: fakePresence{userID: "b"}},
	})
	room.LocationConfirmed["a"] = true
	room.LocationConfirmed["b"] = true
	dispatcher := &recordingDispatcher{}
	join := func(uid string, metadata map[string]string) {
		presence := fakePresence{userID: uid}
		if _, ok, reason := m.MatchJoinAttempt(context.Background(), fakeLogger{}, nil, nil, dispatcher, 0, room, presence, metadata); !ok {
			t.Fatalf("%s 加入失败: %s", uid, reason)
		}
		m.MatchJoin(context.Background(), fakeLogger{}, nil, nil, dispatcher, 0, room, []runtime.Presence{presence})
	}

	// 已有玩家重连（房间内已存在）不应重置确认。
	join("a", map[string]string{"lat": "39.9087", "lng": "116.3975"})
	if !room.LocationConfirmed["a"] || !room.LocationConfirmed["b"] {
		t.Fatal("已有玩家重连不应清空位置确认")
	}
	if !room.locationGateSatisfied() {
		t.Fatal("已有玩家重连后仍应满足开局门槛")
	}

	// 新玩家进房后所有人需要重新确认。
	join("c", map[string]string{"lat": "31.2304", "lng": "121.4737"})
	if len(room.LocationConfirmed) != 0 {
		t.Fatalf("新玩家进房后确认应全部清空，实际 %v", room.LocationConfirmed)
	}
	if room.locationGateSatisfied() {
		t.Fatal("新玩家进房后应重新阻止开局")
	}
	if got := room.locationPendingCount(); got != 2 {
		t.Fatalf("重新确认人数 = %d，期望 2", got)
	}
}

type fakeMatchData struct {
	fakePresence
	opCode int64
	data   []byte
}

func (d fakeMatchData) GetOpCode() int64      { return d.opCode }
func (d fakeMatchData) GetData() []byte       { return d.data }
func (d fakeMatchData) GetReliable() bool     { return true }
func (d fakeMatchData) GetReceiveTime() int64 { return time.Now().UnixNano() }

func TestReadyBlockedUntilLocationConfirmed(t *testing.T) {
	m := &RoomMatch{}
	room := locationTestRoom(map[string]*player{
		"a": {UserID: "a", Seat: 0, Location: loc(39.9087, 116.3975), presence: fakePresence{userID: "a"}},
		"b": {UserID: "b", Seat: 1, Location: loc(39.9096, 116.3975), presence: fakePresence{userID: "b"}},
		"c": {UserID: "c", Seat: 2, Location: loc(31.2304, 121.4737), presence: fakePresence{userID: "c"}},
	})
	dispatcher := &recordingDispatcher{}
	readyData, _ := proto.Marshal(&daerapi.ReadyRequest{Ready: true})

	loop := func(messages ...runtime.MatchData) {
		m.MatchLoop(context.Background(), fakeLogger{}, nil, nil, dispatcher, 0, room, messages)
	}
	for _, uid := range []string{"a", "b", "c"} {
		loop(fakeMatchData{fakePresence: fakePresence{userID: uid}, opCode: opReady, data: readyData})
	}
	if room.Engine != nil {
		t.Fatal("存在未确认的位置冲突时不应开局")
	}

	loop(fakeMatchData{fakePresence: fakePresence{userID: "a"}, opCode: opLocationConfirm})
	if room.Engine != nil {
		t.Fatal("只确认一方时不应开局")
	}

	loop(fakeMatchData{fakePresence: fakePresence{userID: "b"}, opCode: opLocationConfirm})
	if room.Engine == nil {
		t.Fatal("冲突双方都确认后应自动开局")
	}
}

func TestRoomLocationConflictClearedAfterLeave(t *testing.T) {
	m := &RoomMatch{}
	room := locationTestRoom(map[string]*player{
		"a": {UserID: "a", Seat: 0, Location: loc(39.9087, 116.3975)},
		"b": {UserID: "b", Seat: 1, Location: loc(39.9096, 116.3975)},
	})
	dispatcher := &recordingDispatcher{}
	m.MatchLeave(context.Background(), fakeLogger{}, nil, nil, dispatcher, 0, room, []runtime.Presence{fakePresence{userID: "b"}})

	if len(dispatcher.messages) == 0 {
		t.Fatal("玩家离开后应广播 RoomState")
	}
	var state daerapi.RoomState
	last := dispatcher.messages[len(dispatcher.messages)-1]
	if err := proto.Unmarshal(last.data, &state); err != nil {
		t.Fatalf("解析 RoomState 失败: %v", err)
	}
	if len(state.LocationConflicts) != 0 || state.LocationConfirmPending != 0 {
		t.Fatalf("冲突玩家离开后仍有待确认：conflicts=%d pending=%d", len(state.LocationConflicts), state.LocationConfirmPending)
	}
}
