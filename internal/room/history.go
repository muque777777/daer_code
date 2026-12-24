package room

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/game"
	"github.com/muque777777/daer_code/internal/protoconv"
	"github.com/muque777777/daer_code/pkg/database"
)

// roundSettle 是本局一条结算明细：血战每胡一条，黄庄查叫一条。
type roundSettle struct {
	Seq           int
	Reason        string
	WinType       string
	WinnerSeat    int
	DiscarderSeat int
	DealerSeat    int
	HuShu         int
	Tier          string
	QiaHu         bool
	LuanHu        bool
	RedCount      int
	Special       string
	BaoType       string
	Fan           int
	Base          int
	Cap           int
	Points        int
	DiscardPayAll bool
	FanDetails    []game.FanItem
	HuDetails     []game.HuItem
	ReadyDetails  []game.ReadyDetail
	Patterns      []string
	Deltas        []int
	TingSeats     []int
	BaoSeats      []int
}

// recordRoundSettle 记录一条结算明细；分数尽在 game 侧算出，这里只做拷贝。
func (r *Room) recordRoundSettle(res *game.RoundResult) {
	if res == nil {
		return
	}
	entry := roundSettle{
		Seq:           res.Seq,
		Reason:        res.Reason,
		WinnerSeat:    res.WinnerSeat,
		DiscarderSeat: res.DiscarderSeat,
		DealerSeat:    r.roundDealer,
		HuShu:         res.HuShu,
		Tier:          res.Score.Tier,
		QiaHu:         res.Score.QiaHu,
		LuanHu:        res.Score.LuanHu,
		RedCount:      res.Score.RedCount,
		Special:       res.Score.Special,
		Fan:           res.Score.Fan,
		Points:        res.Score.Points,
		DiscardPayAll: r.rules.DiscardPayAll,
		FanDetails:    append([]game.FanItem(nil), res.Score.FanDetails...),
		HuDetails:     append([]game.HuItem(nil), res.Score.HuDetails...),
		ReadyDetails:  append([]game.ReadyDetail(nil), res.ReadyDetails...),
		Patterns:      append([]string(nil), res.Score.Patterns...),
		Deltas:        append([]int(nil), res.Score.Deltas...),
		TingSeats:     append([]int(nil), res.TingSeats...),
		BaoSeats:      append([]int(nil), res.BaoSeats...),
	}
	switch res.WinType {
	case game.WinSelfDraw:
		entry.WinType = "self_draw"
	case game.WinDiscard:
		entry.WinType = "discard"
	}
	// 黄庄查叫没有番数与封顶，Base/Cap 置零，前端按得失分展示。
	if res.Reason == "hu" {
		entry.Base = game.EffectiveBase(r.rules, res.HuShu)
		entry.Cap = r.rules.Cap
	}
	r.roundSettles = append(r.roundSettles, entry)
}

// buildSettleJSON 把结算明细序列化为落库文本；无明细时返回空串。
func buildSettleJSON(items []roundSettle) string {
	if len(items) == 0 {
		return ""
	}
	settles := make([]database.RoundSettle, 0, len(items))
	for _, item := range items {
		details := make([]database.RoundFanItem, 0, len(item.FanDetails))
		for _, detail := range item.FanDetails {
			details = append(details, database.RoundFanItem{Pattern: detail.Pattern, Fan: detail.Fan})
		}
		huItems := make([]database.RoundHuItem, 0, len(item.HuDetails))
		for _, detail := range item.HuDetails {
			huItems = append(huItems, database.RoundHuItem{
				Kind: detail.Kind.String(), Cards: protoconv.CardsJSON(detail.Cards), Hu: detail.Hu,
			})
		}
		readyItems := make([]database.RoundReadyItem, 0, len(item.ReadyDetails))
		for _, ready := range item.ReadyDetails {
			readyFan := make([]database.RoundFanItem, 0, len(ready.FanDetails))
			for _, fan := range ready.FanDetails {
				readyFan = append(readyFan, database.RoundFanItem{Pattern: fan.Pattern, Fan: fan.Fan})
			}
			readyHu := make([]database.RoundHuItem, 0, len(ready.HuDetails))
			for _, hu := range ready.HuDetails {
				readyHu = append(readyHu, database.RoundHuItem{
					Kind: hu.Kind.String(), Cards: protoconv.CardsJSON(hu.Cards), Hu: hu.Hu,
				})
			}
			winCard := ""
			if ready.WinCard.Valid() {
				winCard = protoconv.CardsJSON([]game.Card{ready.WinCard})
			}
			readyItems = append(readyItems, database.RoundReadyItem{
				Seat: ready.Seat, Out: ready.Out, Ting: ready.Ting, WinCard: winCard,
				HuShu: ready.HuShu, Fan: ready.Fan, Points: ready.Points, Delta: ready.Delta,
				Patterns: ready.Patterns, FanDetails: readyFan, HuDetails: readyHu,
			})
		}
		settles = append(settles, database.RoundSettle{
			Seq: item.Seq, Reason: item.Reason, WinType: item.WinType,
			WinnerSeat: item.WinnerSeat, DiscarderSeat: item.DiscarderSeat, DealerSeat: item.DealerSeat,
			HuShu: item.HuShu, Tier: item.Tier, QiaHu: item.QiaHu, LuanHu: item.LuanHu,
			RedCount: item.RedCount, Special: item.Special, BaoType: item.BaoType,
			Fan: item.Fan, Base: item.Base, Cap: item.Cap, Points: item.Points,
			DiscardPayAll: item.DiscardPayAll,
			FanDetails:    details, HuDetails: huItems, ReadyDetails: readyItems,
			Patterns: item.Patterns, Deltas: item.Deltas,
			TingSeats: item.TingSeats, BaoSeats: item.BaoSeats,
		})
	}
	blob, err := json.Marshal(settles)
	if err != nil {
		return ""
	}
	return string(blob)
}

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
		RoundNo:   r.round, RoundsTotal: r.rounds, DealerSeat: r.roundDealer,
		Reason: reason, WinnerSeat: -1, DiscarderSeat: -1,
		FinalRound: r.finalRound, StartedAt: r.roundStartedAt, FinishedAt: finishedAt,
		Rules: buildRoundRules(r),
	}
	if record.StartedAt.IsZero() {
		record.StartedAt = finishedAt
	}
	if !aborted && res != nil {
		record.WinnerSeat = res.WinnerSeat
		record.DiscarderSeat = res.DiscarderSeat
		record.HuShu = res.HuShu
		record.Special = res.Score.Special
	}

	logs := engine.ActionLogs()
	huSeats := make(map[int]bool)
	for _, entry := range logs {
		if entry.Type == "hu" {
			huSeats[r.roomSeatOf(entry.Seat)] = true
		}
	}

	// 按房间座位落库：四人房包含轮空座位，非四人房与引擎座位一致。
	ids := r.userIDsBySeat()
	players := make([]database.RoundPlayer, 0, r.maxPlayers)
	for seat := 0; seat < r.maxPlayers; seat++ {
		userID := ""
		if seat < len(ids) {
			userID = ids[seat]
		}
		if userID == "" {
			// 成员可能已离开，回收引擎内保留的 userID。
			if engineSeat := r.engineSeatOf(seat); engineSeat >= 0 {
				if ps := engine.Player(engineSeat); ps != nil {
					userID = ps.UserID
				}
			}
		}
		if userID == "" {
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
			Seat: seat, UserID: userID,
			Delta: delta, MatchTotal: total, IsWinner: huSeats[seat],
		})
	}

	actions := make([]database.RoundAction, 0, len(logs))
	for _, entry := range logs {
		actions = append(actions, database.RoundAction{
			Seq: entry.Seq, Type: entry.Type, Seat: r.roomSeatOf(entry.Seat),
			SourceSeat: r.roomSeatOf(entry.SourceSeat),
			CardsJSON:  protoconv.CardsJSON(entry.Cards), Detail: entry.Detail,
		})
	}
	record.SettleJSON = buildSettleJSON(r.roundSettles)
	return record, players, actions
}

// buildRoundRules 把本局开始时的房间设置固化为落库快照，供管理端还原规则。
func buildRoundRules(r *Room) *database.RoundRules {
	specials := make([]int, 0, len(r.rules.SpecialPlays))
	for _, play := range r.rules.SpecialPlays {
		specials = append(specials, int(play))
	}
	maxPlayers := r.rules.MaxPlayers
	if maxPlayers == 0 {
		maxPlayers = r.maxPlayers
	}
	return &database.RoundRules{
		GameMode:       r.gameMode,
		Rounds:         r.rounds,
		Region:         int(r.rules.Region),
		MaxPlayers:     maxPlayers,
		BaseMode:       int(r.rules.BaseMode),
		BaseScore:      r.rules.BaseScore,
		Cap:            r.rules.Cap,
		QiaLuan:        int(r.rules.QiaLuan),
		SelfDrawDouble: r.rules.SelfDrawDouble,
		DiscardPayAll:  r.rules.DiscardPayAll,
		BottomReveal:   int(r.rules.BottomReveal),
		SpecialPlays:   specials,
	}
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
