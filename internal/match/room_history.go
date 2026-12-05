package match

import (
	"context"
	"crypto/rand"
	"fmt"
	"strings"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"

	"github.com/muque777777/daer_code/internal/game"
	"github.com/muque777777/daer_code/internal/protoconv"
	"github.com/muque777777/daer_code/pkg/database"
)

// roundSaveTask 是一局待落库的完整快照，构建后与引擎状态解耦。
type roundSaveTask struct {
	roundID    string
	engine     *game.Engine
	record     database.RoundRecord
	players    []database.RoundPlayer
	actions    []database.RoundAction
	inFlight   bool
	attempts   int       // 已失败的落库次数
	nextRetry  time.Time // 下一次可重试时间（指数退避）
	enqueuedAt time.Time // 进入待落库队列的时间，用于观测积压时长
}

type roundSaveResult struct {
	task *roundSaveTask
	err  error
}

// buildRoundSaveTask 拷贝本局结算与行牌日志，供异步落库使用。
func (m *RoomMatch) buildRoundSaveTask(room *roomState) *roundSaveTask {
	if m.history == nil || room.Engine == nil || room.RoundID == "" {
		return nil
	}
	engine := room.Engine
	res := engine.Result()
	if res == nil {
		return nil
	}

	record := database.RoundRecord{
		RoundID: room.RoundID, RoomID: room.RoomID, CompetitionID: room.CompetitionID,
		GameMode: room.GameMode,
		RoundNo:  room.Round, RoundsTotal: room.Rounds, DealerSeat: engine.DealerSeat(),
		Reason: res.Reason, WinnerSeat: res.WinnerSeat, DiscarderSeat: res.DiscarderSeat,
		HuShu: res.HuShu, Special: res.Score.Special, BaoType: res.Score.BaoType,
		FinalRound: room.FinalRound, StartedAt: room.RoundStartedAt, FinishedAt: time.Now(),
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
		nickname := ps.UserID
		if pl, ok := room.Players[ps.UserID]; ok {
			if pl.Nickname != "" {
				nickname = pl.Nickname
			} else if pl.Username != "" {
				nickname = pl.Username
			}
		}
		delta, total := 0, 0
		if seat < len(res.TotalDeltas) {
			delta = res.TotalDeltas[seat]
		}
		if seat < len(room.TotalDeltas) {
			total = room.TotalDeltas[seat]
		}
		players = append(players, database.RoundPlayer{
			Seat: seat, UserID: ps.UserID, Nickname: nickname, Delta: delta, MatchTotal: total,
			IsWinner: huSeats[seat],
		})
	}

	actions := make([]database.RoundAction, 0, len(logs))
	for _, entry := range logs {
		actions = append(actions, database.RoundAction{
			Seq: entry.Seq, Type: entry.Type, Seat: entry.Seat, SourceSeat: entry.SourceSeat,
			CardsJSON: protoconv.CardsJSON(entry.Cards), Detail: entry.Detail,
		})
	}

	return &roundSaveTask{
		roundID: room.RoundID, engine: engine, record: record, players: players, actions: actions,
	}
}

// enqueueAbortedRound 在房间终止（全员掉线超时、无行动解散、服务端结束）时，
// 把仍在行牌中的当前局以 aborted 记录落库，避免整局数据完全丢失。
// 已结算或已入队的局不会重复写入。
func (m *RoomMatch) enqueueAbortedRound(logger runtime.Logger, room *roomState) {
	if m.history == nil || room.Engine == nil || room.RoundID == "" || room.roundEnqueued || room.RoundPersisted {
		return
	}
	task := m.buildAbortedRoundTask(room)
	if task == nil {
		return
	}
	room.roundEnqueued = true
	logger.Info("room %s round %s aborted, saving partial history", room.RoomID, room.RoundID)
	m.enqueueRoundSave(room, task)
}

// buildAbortedRoundTask 拷贝中断局当前的手牌与行牌日志；未结算不计得失分。
func (m *RoomMatch) buildAbortedRoundTask(room *roomState) *roundSaveTask {
	engine := room.Engine
	if engine == nil {
		return nil
	}
	record := database.RoundRecord{
		RoundID: room.RoundID, RoomID: room.RoomID, CompetitionID: room.CompetitionID,
		GameMode: room.GameMode, RoundNo: room.Round, RoundsTotal: room.Rounds,
		DealerSeat:    engine.DealerSeat(),
		Reason:        roundReasonAborted,
		WinnerSeat:    -1,
		FinishedAt:    time.Now(),
		StartedAt:     room.RoundStartedAt,
		DiscarderSeat: -1,
	}

	players := make([]database.RoundPlayer, 0, engine.PlayerCount())
	for seat := 0; seat < engine.PlayerCount(); seat++ {
		ps := engine.Player(seat)
		if ps == nil {
			continue
		}
		nickname := ps.UserID
		if pl, ok := room.Players[ps.UserID]; ok {
			if pl.Nickname != "" {
				nickname = pl.Nickname
			} else if pl.Username != "" {
				nickname = pl.Username
			}
		}
		total := 0
		if seat < len(room.TotalDeltas) {
			total = room.TotalDeltas[seat]
		}
		players = append(players, database.RoundPlayer{
			Seat: seat, UserID: ps.UserID, Nickname: nickname, MatchTotal: total,
		})
	}

	logs := engine.ActionLogs()
	actions := make([]database.RoundAction, 0, len(logs))
	for _, entry := range logs {
		actions = append(actions, database.RoundAction{
			Seq: entry.Seq, Type: entry.Type, Seat: entry.Seat, SourceSeat: entry.SourceSeat,
			CardsJSON: protoconv.CardsJSON(entry.Cards), Detail: entry.Detail,
		})
	}

	return &roundSaveTask{
		roundID: room.RoundID, engine: engine, record: record, players: players, actions: actions,
	}
}

// enqueueRoundSave 把落库任务交给串行 worker，避免数据库写入阻塞 MatchLoop。
func (m *RoomMatch) enqueueRoundSave(room *roomState, task *roundSaveTask) {
	if task == nil {
		return
	}
	task.enqueuedAt = time.Now()
	room.pendingHistory = append(room.pendingHistory, task)
	m.flushHistory(room)
}

// flushHistory 尽量把待落库任务送入 worker；通道满时留待下个 tick 重试。
func (m *RoomMatch) flushHistory(room *roomState) {
	if m.history == nil || len(room.pendingHistory) == 0 {
		return
	}
	m.ensureHistoryWorker()
	now := time.Now()
	for _, task := range room.pendingHistory {
		if task.inFlight {
			continue
		}
		if now.Before(task.nextRetry) {
			continue
		}
		select {
		case m.saveCh <- task:
			task.inFlight = true
		default:
			return
		}
	}
}

// drainHistoryResults 回收 worker 结果：成功则清空日志并移除任务；
// 失败按指数退避重试，超过上限后放弃并记录明确告警，避免无限重试。
func (m *RoomMatch) drainHistoryResults(room *roomState, logger runtime.Logger) {
	if m.saveDone == nil {
		return
	}
	for {
		select {
		case result := <-m.saveDone:
			result.task.inFlight = false
			if result.err != nil {
				m.handleHistoryFailure(room, logger, result)
				continue
			}
			result.task.engine.ClearActionLogs()
			room.removePendingHistory(result.task)
			if result.task.roundID == room.RoundID {
				room.RoundPersisted = true
			}
		default:
			return
		}
	}
}

// handleHistoryFailure 处理落库失败：更新退避时间，超过重试上限后丢弃任务。
func (m *RoomMatch) handleHistoryFailure(room *roomState, logger runtime.Logger, result roundSaveResult) {
	task := result.task
	task.attempts++
	pending, oldest := historyBacklog(room)
	if task.attempts >= maxHistorySaveAttempts {
		logger.Error("dropping round history %s after %d attempts (room %s, pending %d, oldest %s): %v",
			task.roundID, task.attempts, room.RoomID, pending, oldest.Round(time.Second), result.err)
		room.removePendingHistory(task)
		return
	}
	task.nextRetry = time.Now().Add(historyRetryBaseDelay * time.Duration(1<<(task.attempts-1)))
	logger.Error("failed to save round history %s (attempt %d/%d, room %s, pending %d, oldest %s): %v",
		task.roundID, task.attempts, maxHistorySaveAttempts, room.RoomID, pending, oldest.Round(time.Second), result.err)
}

// historyBacklog 返回待落库局数与最老任务已等待的时长；没有可观测任务时返回 0。
func historyBacklog(room *roomState) (int, time.Duration) {
	if len(room.pendingHistory) == 0 {
		return 0, 0
	}
	var oldest time.Time
	for _, task := range room.pendingHistory {
		if task.enqueuedAt.IsZero() {
			continue
		}
		if oldest.IsZero() || task.enqueuedAt.Before(oldest) {
			oldest = task.enqueuedAt
		}
	}
	if oldest.IsZero() {
		return len(room.pendingHistory), 0
	}
	return len(room.pendingHistory), time.Since(oldest)
}

// logHistoryBacklog 在积压超过阈值时按固定间隔输出告警，用于观测落库健康度。
func (m *RoomMatch) logHistoryBacklog(logger runtime.Logger, room *roomState) {
	pending, oldest := historyBacklog(room)
	if pending == 0 || oldest < historyBacklogWarnAge {
		return
	}
	if !m.historyWarnAt.IsZero() && time.Since(m.historyWarnAt) < historyBacklogWarnInterval {
		return
	}
	m.historyWarnAt = time.Now()
	logger.Warn("room %s has %d pending round history entries, oldest waiting %s",
		room.RoomID, pending, oldest.Round(time.Second))
}

func (m *RoomMatch) ensureHistoryWorker() {
	m.historyOnce.Do(func() {
		m.workerCtx, m.workerCancel = context.WithCancel(context.Background())
		m.saveCh = make(chan *roundSaveTask, historyQueueSize)
		m.saveDone = make(chan roundSaveResult, historyQueueSize)
		m.saveStop = make(chan struct{})
		m.historyWG.Add(1)
		go m.runHistoryWorker()
	})
}

func (m *RoomMatch) runHistoryWorker() {
	defer m.historyWG.Done()
	for {
		select {
		case <-m.saveStop:
			return
		case task := <-m.saveCh:
			ctx, cancel := context.WithTimeout(m.workerCtx, historySaveTimeout)
			err := m.history.SaveRound(ctx, task.record, task.players, task.actions)
			if err == nil {
				_, _ = WriteRoundHistory(ctx, m.nk, m.logger, task.record, task.players)
			}
			cancel()
			select {
			case m.saveDone <- roundSaveResult{task: task, err: err}:
			case <-m.saveStop:
				return
			}
		}
	}
}

// stopHistoryWorker 在 MatchTerminate 时尽量排空待落库任务，再停止 worker。
func (m *RoomMatch) stopHistoryWorker(logger runtime.Logger, room *roomState, wait time.Duration) {
	if m.saveStop == nil {
		return
	}
	// 终止时忽略退避窗口，立即做最后一次落库尝试。
	for _, task := range room.pendingHistory {
		task.nextRetry = time.Time{}
	}
	deadline := time.Now().Add(wait)
	for len(room.pendingHistory) > 0 && time.Now().Before(deadline) {
		m.flushHistory(room)
		m.drainHistoryResults(room, logger)
		if len(room.pendingHistory) == 0 {
			break
		}
		time.Sleep(historyDrainPollInterval)
	}
	if left := len(room.pendingHistory); left > 0 {
		ids := make([]string, 0, left)
		for _, task := range room.pendingHistory {
			ids = append(ids, task.roundID)
		}
		_, oldest := historyBacklog(room)
		logger.Warn("room %s terminated with %d unsaved round history entries (oldest %s): %s",
			room.RoomID, left, oldest.Round(time.Second), strings.Join(ids, ","))
	}
	m.stopOnce.Do(func() {
		close(m.saveStop)
		if m.workerCancel != nil {
			m.workerCancel()
		}
	})
	m.historyWG.Wait()
}

// newRoundID 生成一局的唯一 ID（UUID v4 格式）。
func newRoundID() string {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return fmt.Sprintf("round-%d", time.Now().UnixNano())
	}
	buf[6] = (buf[6] & 0x0f) | 0x40
	buf[8] = (buf[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", buf[0:4], buf[4:6], buf[6:8], buf[8:10], buf[10:16])
}

// removePendingHistory 移除已成功落库的任务。
func (s *roomState) removePendingHistory(task *roundSaveTask) {
	for i, pending := range s.pendingHistory {
		if pending == task {
			s.pendingHistory = append(s.pendingHistory[:i], s.pendingHistory[i+1:]...)
			return
		}
	}
}
