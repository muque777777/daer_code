package room

import (
	"context"
	"log/slog"
	"time"

	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/game"
	"github.com/muque777777/daer_code/internal/protoconv"
	"github.com/muque777777/daer_code/pkg/database"
)

// roundReasonAborted 表示一局因房间解散或全员离开而中断，没有产生结算结果。
const roundReasonAborted = "aborted"

const (
	historySaveTimeout    = 5 * time.Second
	historySaveAttempts   = 3
	historyRetryBaseDelay = 200 * time.Millisecond
)

// HistoryStore 持久化一局牌的结算与行牌记录；由 pkg/database.Store 实现。
type HistoryStore interface {
	SaveRound(ctx context.Context, record database.RoundRecord, players []database.RoundPlayer, actions []database.RoundAction) error
	SaveSession(ctx context.Context, record database.SessionRecord, players []database.SessionPlayer) error
}

// saveRoundHistory 在本局结算后异步落库；调用方保证每局只调用一次。
func (r *Room) saveRoundHistory(res *game.RoundResult) {
	if r.history == nil || r.engine == nil || res == nil {
		return
	}
	record, players, actions := r.buildRoundHistory(res.Reason, res, false)
	r.engine.ClearActionLogs()
	r.persistHistory(record, players, actions)
}

// saveAbortedRoundHistory 在行牌中的房间解散或终止时落库中断局，未结算不计得失分。
func (r *Room) saveAbortedRoundHistory() {
	if r.history == nil || r.engine == nil || r.roundID == "" || r.roundPersisted {
		return
	}
	record, players, actions := r.buildRoundHistory(roundReasonAborted, nil, true)
	r.persistHistory(record, players, actions)
}

// buildRoundHistory 把结算结果与行牌日志拷贝成与引擎解耦的落库数据。
func (r *Room) buildRoundHistory(reason string, res *game.RoundResult, aborted bool) (database.RoundRecord, []database.RoundPlayer, []database.RoundAction) {
	engine := r.engine
	finishedAt := r.opts.Now()
	record := database.RoundRecord{
		RoundID: r.roundID, RoomID: r.id, CompetitionID: r.competitionID, GameMode: r.gameMode,
		SessionID: r.sessionID,
		RoundNo:   r.round, RoundsTotal: r.rounds, DealerSeat: engine.DealerSeat(),
		Reason: reason, WinnerSeat: -1, DiscarderSeat: -1,
		FinalRound: r.finalRound, StartedAt: r.roundStartedAt, FinishedAt: finishedAt,
	}
	if record.StartedAt.IsZero() {
		record.StartedAt = finishedAt
	}
	if !aborted && res != nil {
		record.WinnerSeat = res.WinnerSeat
		record.DiscarderSeat = res.DiscarderSeat
		record.HuShu = res.HuShu
		record.Special = res.Score.Special
		record.BaoType = res.Score.BaoType
	}

	logs := engine.ActionLogs()
	huSeats := make(map[int]bool)
	for _, entry := range logs {
		if entry.Type == "hu" {
			huSeats[entry.Seat] = true
		}
	}

	players := make([]database.RoundPlayer, 0, engine.PlayerCount())
	for seat := 0; seat < engine.PlayerCount(); seat++ {
		ps := engine.Player(seat)
		if ps == nil {
			continue
		}
		delta, total := 0, 0
		if !aborted && res != nil && seat < len(res.TotalDeltas) {
			delta = res.TotalDeltas[seat]
		}
		if seat < len(r.totalDeltas) {
			total = r.totalDeltas[seat]
		}
		players = append(players, database.RoundPlayer{
			Seat: seat, UserID: ps.UserID,
			Delta: delta, MatchTotal: total, IsWinner: huSeats[seat],
		})
	}

	actions := make([]database.RoundAction, 0, len(logs))
	for _, entry := range logs {
		actions = append(actions, database.RoundAction{
			Seq: entry.Seq, Type: entry.Type, Seat: entry.Seat, SourceSeat: entry.SourceSeat,
			CardsJSON: protoconv.CardsJSON(entry.Cards), Detail: entry.Detail,
		})
	}
	return record, players, actions
}

// persistHistory 异步落库并做有限次指数退避重试，避免数据库抖动阻塞房间 actor。
func (r *Room) persistHistory(record database.RoundRecord, players []database.RoundPlayer, actions []database.RoundAction) {
	store := r.history
	if store == nil {
		return
	}
	log := r.log
	go func() {
		delay := historyRetryBaseDelay
		for attempt := 1; ; attempt++ {
			ctx, cancel := context.WithTimeout(context.Background(), historySaveTimeout)
			err := store.SaveRound(ctx, record, players, actions)
			cancel()
			if err == nil {
				return
			}
			if attempt >= historySaveAttempts {
				log.Error("dropping round history after retries",
					"round_id", record.RoundID, "attempts", attempt, "error", err)
				return
			}
			log.Warn("failed to save round history, retrying",
				"round_id", record.RoundID, "attempt", attempt, "error", err)
			time.Sleep(delay)
			delay *= 2
		}
	}()
}

// saveSessionHistory 在场结算后异步落库；调用方保证每场只调用一次。
func (r *Room) saveSessionHistory(result *daerapi.SessionResult) {
	if r.history == nil || result == nil {
		return
	}
	record := database.SessionRecord{
		SessionID:       result.GetSessionId(),
		RoomID:          result.GetRoomId(),
		CompetitionID:   r.competitionID,
		GameMode:        r.gameMode,
		RoundsTotal:     int(result.GetTotalRounds()),
		CompletedRounds: int(result.GetCompletedRounds()),
		Aborted:         result.GetAborted(),
		EndReason:       result.GetEndReason(),
		StartedAt:       time.Unix(result.GetStartedAt(), 0),
		FinishedAt:      time.Unix(result.GetFinishedAt(), 0),
	}
	players := make([]database.SessionPlayer, 0, len(result.GetScores()))
	for _, score := range result.GetScores() {
		rank := int32(0)
		if seat := int(score.GetSeat()); seat >= 0 && seat < len(result.GetRanks()) {
			rank = result.GetRanks()[seat]
		}
		players = append(players, database.SessionPlayer{
			Seat: int(score.GetSeat()), UserID: score.GetUserId(),
			TotalDelta: int(score.GetDelta()), Rank: int(rank),
		})
	}
	persistSession(r.history, r.log, record, players)
}

// persistSession 异步落库并做有限次指数退避重试，避免数据库抖动阻塞房间 actor。
func persistSession(store HistoryStore, log *slog.Logger, record database.SessionRecord, players []database.SessionPlayer) {
	go func() {
		delay := historyRetryBaseDelay
		for attempt := 1; ; attempt++ {
			ctx, cancel := context.WithTimeout(context.Background(), historySaveTimeout)
			err := store.SaveSession(ctx, record, players)
			cancel()
			if err == nil {
				return
			}
			if attempt >= historySaveAttempts {
				log.Error("dropping session history after retries",
					"session_id", record.SessionID, "attempts", attempt, "error", err)
				return
			}
			log.Warn("failed to save session history, retrying",
				"session_id", record.SessionID, "attempt", attempt, "error", err)
			time.Sleep(delay)
			delay *= 2
		}
	}()
}
