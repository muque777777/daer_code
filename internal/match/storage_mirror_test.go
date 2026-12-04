package match

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/heroiclabs/nakama-common/api"
	"github.com/heroiclabs/nakama-common/runtime"

	"github.com/muque777777/daer_code/pkg/database"
)

type fakeStorageNakama struct {
	runtime.NakamaModule
	writes []*runtime.StorageWrite
}

func (f *fakeStorageNakama) StorageWrite(_ context.Context, writes []*runtime.StorageWrite) ([]*api.StorageObjectAck, error) {
	f.writes = append(f.writes, writes...)
	return nil, nil
}

func TestMirrorRoundToStorageWritesPerPlayer(t *testing.T) {
	nk := &fakeStorageNakama{}
	record := database.RoundRecord{
		RoundID: "round-1", RoomID: "100001", GameMode: "classic",
		RoundNo: 2, RoundsTotal: 3, DealerSeat: 0, Reason: "zimo",
		WinnerSeat: 1, HuShu: 8, Special: "self_draw",
		StartedAt: time.Now().Add(-time.Minute), FinishedAt: time.Now(),
	}
	players := []database.RoundPlayer{
		{Seat: 0, UserID: "u1", Nickname: "甲", Delta: -8, MatchTotal: -8},
		{Seat: 1, UserID: "u2", Nickname: "乙", Delta: 8, MatchTotal: 8, IsWinner: true},
	}

	written, err := WriteRoundHistory(context.Background(), nk, fakeLogger{}, record, players)
	if err != nil || written != 2 {
		t.Fatalf("写入结果 = (%d, %v)，期望 (2, nil)", written, err)
	}

	if len(nk.writes) != 2 {
		t.Fatalf("期望为 2 名玩家写入 Storage，实际 %d", len(nk.writes))
	}
	for i, write := range nk.writes {
		if write.Collection != StorageCollectionRoundHistory || write.Key != "round-1" {
			t.Fatalf("Storage 标识不符: %+v", write)
		}
		if write.UserID != players[i].UserID {
			t.Fatalf("第 %d 个写入用户 = %q，期望 %q", i, write.UserID, players[i].UserID)
		}
		var stored StoredRound
		if err := json.Unmarshal([]byte(write.Value), &stored); err != nil {
			t.Fatalf("解析 Storage 值失败: %v", err)
		}
		if stored.Seat != players[i].Seat || stored.Delta != players[i].Delta || stored.MatchTotal != players[i].MatchTotal {
			t.Fatalf("第 %d 个玩家得分视角不符: %+v", i, stored)
		}
		if len(stored.Players) != 2 || stored.Players[1].Nickname != "乙" {
			t.Fatalf("玩家列表不符: %+v", stored.Players)
		}
	}
}

func TestMirrorRoundToStorageWithoutNakamaIsNoop(t *testing.T) {
	written, err := WriteRoundHistory(context.Background(), nil, fakeLogger{},
		database.RoundRecord{RoundID: "round-1"},
		[]database.RoundPlayer{{UserID: "u1"}})
	if err != nil || written != 0 {
		t.Fatalf("nil NakamaModule 应无操作，实际 (%d, %v)", written, err)
	}
}
