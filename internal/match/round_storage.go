package match

import (
	"context"
	"encoding/json"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"

	"github.com/muque777777/daer_code/pkg/database"
)

// StorageCollectionRoundHistory 是写入 Nakama Storage 的对局历史集合，
// 仅供控制台按用户查看；业务数据仍以 daer_rounds 等自定义表为准。
const StorageCollectionRoundHistory = "daer_rounds"

// StoredRoundPlayer 是控制台中一局对局内的玩家摘要。
type StoredRoundPlayer struct {
	Seat       int    `json:"seat"`
	Nickname   string `json:"nickname"`
	Delta      int    `json:"delta"`
	MatchTotal int    `json:"match_total"`
	IsWinner   bool   `json:"is_winner"`
}

// StoredRound 是写入单个玩家 Storage 的一局对局快照，包含该玩家的得分视角。
type StoredRound struct {
	RoundID       string              `json:"round_id"`
	RoomID        string              `json:"room_id"`
	CompetitionID string              `json:"competition_id,omitempty"`
	GameMode      string              `json:"game_mode"`
	RoundNo       int                 `json:"round_no"`
	RoundsTotal   int                 `json:"rounds_total"`
	DealerSeat    int                 `json:"dealer_seat"`
	Reason        string              `json:"reason"`
	WinnerSeat    int                 `json:"winner_seat"`
	DiscarderSeat int                 `json:"discarder_seat"`
	HuShu         int                 `json:"hu_shu"`
	Special       string              `json:"special,omitempty"`
	BaoType       string              `json:"bao_type,omitempty"`
	FinalRound    bool                `json:"final_round"`
	StartedAt     time.Time           `json:"started_at"`
	FinishedAt    time.Time           `json:"finished_at"`
	Seat          int                 `json:"seat"`
	Nickname      string              `json:"nickname"`
	Delta         int                 `json:"delta"`
	MatchTotal    int                 `json:"match_total"`
	Players       []StoredRoundPlayer `json:"players"`
}

// WriteRoundHistory 把一局对局按玩家写入 Nakama Storage，返回写入的玩家数量。
// key 使用 round_id，同一局重复写入是幂等覆盖；失败时返回错误供调用方记录。
func WriteRoundHistory(ctx context.Context, nk runtime.NakamaModule, logger runtime.Logger,
	rec database.RoundRecord, players []database.RoundPlayer) (int, error) {
	if nk == nil || rec.RoundID == "" {
		return 0, nil
	}
	writes := make([]*runtime.StorageWrite, 0, len(players))
	for _, self := range players {
		if self.UserID == "" {
			continue
		}
		stored := StoredRound{
			RoundID:       rec.RoundID,
			RoomID:        rec.RoomID,
			CompetitionID: rec.CompetitionID,
			GameMode:      rec.GameMode,
			RoundNo:       rec.RoundNo,
			RoundsTotal:   rec.RoundsTotal,
			DealerSeat:    rec.DealerSeat,
			Reason:        rec.Reason,
			WinnerSeat:    rec.WinnerSeat,
			DiscarderSeat: rec.DiscarderSeat,
			HuShu:         rec.HuShu,
			Special:       rec.Special,
			BaoType:       rec.BaoType,
			FinalRound:    rec.FinalRound,
			StartedAt:     rec.StartedAt,
			FinishedAt:    rec.FinishedAt,
			Seat:          self.Seat,
			Nickname:      self.Nickname,
			Delta:         self.Delta,
			MatchTotal:    self.MatchTotal,
			Players:       make([]StoredRoundPlayer, 0, len(players)),
		}
		for _, player := range players {
			stored.Players = append(stored.Players, StoredRoundPlayer{
				Seat:       player.Seat,
				Nickname:   player.Nickname,
				Delta:      player.Delta,
				MatchTotal: player.MatchTotal,
				IsWinner:   player.IsWinner,
			})
		}
		value, err := json.Marshal(stored)
		if err != nil {
			continue
		}
		writes = append(writes, &runtime.StorageWrite{
			Collection: StorageCollectionRoundHistory,
			Key:        rec.RoundID,
			UserID:     self.UserID,
			Value:      string(value),
		})
	}
	if len(writes) == 0 {
		return 0, nil
	}
	if _, err := nk.StorageWrite(ctx, writes); err != nil {
		if logger != nil {
			logger.Warn("mirror round %s to storage failed: %v", rec.RoundID, err)
		}
		return 0, err
	}
	return len(writes), nil
}
