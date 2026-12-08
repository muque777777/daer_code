package room

import (
	"context"
	"math"
	"testing"
	"time"

	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/game"
)

func TestValidCoords(t *testing.T) {
	cases := []struct {
		lat, lng float64
		want     bool
	}{
		{30.5, 120.5, true},
		{0, 0, false},
		{math.NaN(), 120, false},
		{30, math.Inf(1), false},
		{91, 120, false},
		{30, 181, false},
	}
	for _, c := range cases {
		if got := validCoords(c.lat, c.lng); got != c.want {
			t.Fatalf("validCoords(%v,%v)=%v want %v", c.lat, c.lng, got, c.want)
		}
	}
}

func TestHaversineMeters(t *testing.T) {
	// 同一经线上 1 度纬度约 111.2km。
	if d := haversineMeters(30, 120, 31, 120); d < 110000 || d > 112500 {
		t.Fatalf("unexpected one-degree distance: %v", d)
	}
	// 相距 0.001 度约 111 米，应低于接近阈值。
	if d := haversineMeters(30, 120, 30.001, 120); d > locationConflictMeters {
		t.Fatalf("0.001 degree should be within conflict threshold: %v", d)
	}
}

func TestApplyLocationRejectsAbnormalJump(t *testing.T) {
	now := time.Unix(1700000000, 0)
	opts := Options{Now: func() time.Time { return now }}
	opts.applyDefaults()
	owner := newFakeConn("user-1", "sess-1")
	r := newRoom("000001", 1, owner, &daerapi.CreateRoomRequest{Lat: 30, Lng: 120}, game.DefaultRuleConfig(), opts)
	m := r.members["user-1"]
	if !m.located || !m.confirmed {
		t.Fatalf("owner location not initialized: %+v", m)
	}
	// 30 秒内跨越 100km，视为异常上报，坐标保持原值。
	if r.applyLocationLocked(m, 31, 121) {
		t.Fatal("abnormal jump should be ignored")
	}
	if m.lat != 30 || m.lng != 120 {
		t.Fatalf("coords changed by abnormal jump: %v,%v", m.lat, m.lng)
	}
	// 超过 30 秒后允许大范围移动（例如更换网络定位）。
	now = now.Add(31 * time.Second)
	if !r.applyLocationLocked(m, 31, 121) {
		t.Fatal("jump after cooldown should be accepted")
	}
	if m.confirmed {
		t.Fatal("new coords should require confirmation again")
	}
}

func TestLocationConflictBlocksStartUntilConfirmed(t *testing.T) {
	manager := NewManager(Options{
		TickInterval:   10 * time.Millisecond,
		DeclareTimeout: 40 * time.Millisecond,
		ClaimTimeout:   40 * time.Millisecond,
		TurnTimeout:    2 * time.Second,
	})
	ctx := context.Background()
	conns := []*fakeConn{
		newFakeConn("user-1", "sess-1"),
		newFakeConn("user-2", "sess-2"),
		newFakeConn("user-3", "sess-3"),
	}
	// 三人坐标相距约 111 米，全部处于位置相近关系。
	if err := manager.Create(ctx, conns[0], &daerapi.CreateRoomRequest{
		GameMode: "classic", Rounds: 1, Rules: testRules(), Lat: 30, Lng: 120,
	}); err != nil {
		t.Fatalf("create room: %v", err)
	}
	snapshot := conns[0].find(func(ev *daerapi.RoomEvent) bool { return ev.GetSnapshot() != nil })
	if snapshot == nil {
		t.Fatal("creator did not receive snapshot")
	}
	roomID := snapshot.GetSnapshot().GetRoom().GetRoomId()
	for i, conn := range conns[1:] {
		lat := 30 + float64(i+1)*0.001
		if err := manager.Join(ctx, conn, roomID, lat, 120); err != nil {
			t.Fatalf("join room: %v", err)
		}
	}
	if !waitFor(t, time.Second, func() bool {
		return conns[0].find(func(ev *daerapi.RoomEvent) bool { return ev.GetLocationConflict() != nil }) != nil
	}) {
		t.Fatal("owner did not receive location conflict event")
	}
	// 所有人已就绪，但位置相近尚未全部确认时不能开局。
	for _, conn := range conns {
		if err := manager.Ready(ctx, conn, true, ""); err != nil {
			t.Fatalf("ready %s: %v", conn.userID, err)
		}
	}
	time.Sleep(100 * time.Millisecond)
	if conns[0].find(func(ev *daerapi.RoomEvent) bool { return ev.GetStart() != nil }) != nil {
		t.Fatal("game started before location confirm")
	}
	for _, conn := range conns {
		if err := manager.LocationConfirm(ctx, conn, ""); err != nil {
			t.Fatalf("location confirm %s: %v", conn.userID, err)
		}
	}
	if !waitFor(t, 2*time.Second, func() bool {
		return conns[0].find(func(ev *daerapi.RoomEvent) bool { return ev.GetStart() != nil }) != nil
	}) {
		t.Fatal("game did not start after all players confirmed")
	}
}

// TestRoomStateIncludesAllLocations RoomState.locations 应包含所有已上报位置的玩家，
// 与是否处于位置相近关系无关。
func TestRoomStateIncludesAllLocations(t *testing.T) {
	manager := NewManager(Options{TickInterval: 10 * time.Millisecond})
	ctx := context.Background()
	owner := newFakeConn("user-1", "sess-1")
	guest := newFakeConn("user-2", "sess-2")

	if err := manager.Create(ctx, owner, &daerapi.CreateRoomRequest{
		GameMode: "classic", Rounds: 1, Rules: testRules(), Lat: 30, Lng: 120,
	}); err != nil {
		t.Fatalf("create room: %v", err)
	}
	roomID := manager.RoomOf("user-1")
	// 相距约 150 公里，不构成位置相近。
	if err := manager.Join(ctx, guest, roomID, 31, 121); err != nil {
		t.Fatalf("join room: %v", err)
	}
	frames := owner.events()
	var state *daerapi.RoomState
	for i := len(frames) - 1; i >= 0; i-- {
		if s := frames[i].ev.GetRoom(); s != nil {
			state = s
			break
		}
	}
	if state == nil {
		t.Fatal("owner did not receive room state")
	}
	if len(state.GetLocationConflicts()) != 0 || len(state.GetConflictLocations()) != 0 {
		t.Fatalf("unexpected conflicts: %v", state.GetLocationConflicts())
	}
	got := map[string]bool{}
	for _, loc := range state.GetLocations() {
		got[loc.GetUserId()] = true
	}
	if !got["user-1"] || !got["user-2"] {
		t.Fatalf("locations missing players: %v", state.GetLocations())
	}
}
