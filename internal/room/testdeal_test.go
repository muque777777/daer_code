package room

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/game"
	"github.com/muque777777/daer_code/internal/testcfg"
	"github.com/muque777777/daer_code/pkg/database"
)

type fakeTestDeals struct {
	cfg   *testcfg.DealConfig
	rooms []string
}

func (f *fakeTestDeals) IsTestCompetition(context.Context, string) bool      { return true }
func (f *fakeTestDeals) IsTestCompetitionFresh(context.Context, string) bool { return true }
func (f *fakeTestDeals) AddTestRoom(_ context.Context, _, roomID string) error {
	f.rooms = append(f.rooms, roomID)
	return nil
}
func (f *fakeTestDeals) RemoveTestRoom(context.Context, string, string) error { return nil }
func (f *fakeTestDeals) GetDeal(context.Context, string) (*testcfg.DealConfig, error) {
	return f.cfg, nil
}
func (f *fakeTestDeals) AppendDealLog(context.Context, string, testcfg.DealLogEntry) error {
	return nil
}

type fakeRoundDeals struct {
	deals chan database.RoundDeal
}

func (f *fakeRoundDeals) SaveRoundDeal(_ context.Context, deal database.RoundDeal) error {
	f.deals <- deal
	return nil
}

func TestTestRoomAppliesPresetDeal(t *testing.T) {
	deals := &fakeRoundDeals{deals: make(chan database.RoundDeal, 1)}
	manager := NewManager(Options{
		TickInterval:   10 * time.Millisecond,
		DeclareTimeout: 40 * time.Millisecond,
		ClaimTimeout:   40 * time.Millisecond,
		TurnTimeout:    2 * time.Second,
		TestDeals: &fakeTestDeals{cfg: &testcfg.DealConfig{
			Mode: "preset", Preset: "tianhu", Rotate: true,
		}},
		RoundDeals: deals,
	})
	ctx := context.Background()
	conns := []*fakeConn{
		newFakeConn("user-1", "sess-1"),
		newFakeConn("user-2", "sess-2"),
		newFakeConn("user-3", "sess-3"),
	}
	if err := manager.Create(ctx, conns[0], &daerapi.CreateRoomRequest{
		GameMode: "classic", Rounds: 1, Rules: testRules(), CompetitionId: "C123",
	}); err != nil {
		t.Fatalf("create room: %v", err)
	}
	roomID := manager.RoomOf("user-1")
	for _, conn := range conns[1:] {
		if err := manager.Join(ctx, conn, roomID, 0, 0, JoinInfo{}); err != nil {
			t.Fatalf("join room: %v", err)
		}
	}
	for _, conn := range conns {
		if err := manager.Ready(ctx, conn, true, ""); err != nil {
			t.Fatalf("ready %s: %v", conn.userID, err)
		}
	}

	var saved database.RoundDeal
	select {
	case saved = <-deals.deals:
	case <-time.After(2 * time.Second):
		t.Fatal("round deal was not recorded")
	}
	want, ok := game.DemoDeck("tianhu", 0)
	if !ok {
		t.Fatal("preset not built")
	}
	var got []game.Card
	if err := json.Unmarshal(saved.Cards, &got); err != nil {
		t.Fatalf("decode cards: %v", err)
	}
	if len(got) != len(want) {
		t.Fatalf("deck size = %d, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i].Face() != want[i].Face() {
			t.Fatalf("card %d = %v, want %v", i, got[i].Face(), want[i].Face())
		}
	}
}

func TestNonTestRoomSkipsDealStore(t *testing.T) {
	store := &fakeTestDeals{}
	if (&Manager{opts: Options{TestDeals: store}}).isTestCompetition(context.Background(), "") {
		t.Fatal("empty competition must not be test")
	}
}
