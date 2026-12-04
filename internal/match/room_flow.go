package match

import (
	"time"

	"github.com/heroiclabs/nakama-common/runtime"
	"google.golang.org/protobuf/proto"

	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/game"
	"github.com/muque777777/daer_code/internal/protoconv"
	roompkg "github.com/muque777777/daer_code/internal/room"
)

// handleReady 处理等待阶段（新一场或同一场下一局）的准备/取消准备；
// 所有玩家准备就绪后自动开局。
func (m *RoomMatch) handleReady(logger runtime.Logger, dispatcher runtime.MatchDispatcher, room *roomState, p *player, data []byte) {
	req := &daerapi.ReadyRequest{}
	if err := proto.Unmarshal(data, req); err != nil {
		logger.Warn("invalid ready message (room %s, user %s): %v", room.RoomID, p.UserID, err)
		return
	}
	p.Ready = req.GetReady()
	room.lastActionAt = time.Now()
	m.broadcastState(dispatcher, logger, room)

	if room.allReady() {
		m.tryStartGame(logger, dispatcher, room)
	}
}

// handleLocationConfirm 处理“位置相近”的二次确认；可重复发送，幂等。
// 确认状态按房间 + user_id 保留，跨局/跨场不移除。
func (m *RoomMatch) handleLocationConfirm(logger runtime.Logger, dispatcher runtime.MatchDispatcher, room *roomState, p *player) {
	if room.LocationConfirmed == nil {
		room.LocationConfirmed = make(map[string]bool)
	}
	room.LocationConfirmed[p.UserID] = true
	room.lastActionAt = time.Now()
	m.broadcastState(dispatcher, logger, room)

	if room.allReady() {
		m.tryStartGame(logger, dispatcher, room)
	}
}

// tryStartGame 在所有人准备且位置确认门槛满足后才真正开局。
func (m *RoomMatch) tryStartGame(logger runtime.Logger, dispatcher runtime.MatchDispatcher, room *roomState) {
	if !room.locationGateSatisfied() {
		logger.Info("room %s waiting for location confirmation before start", room.RoomID)
		return
	}
	m.startGame(logger, dispatcher, room)
}

// afterGameAction 广播最新的按玩家牌局状态，并在本局结束时广播结算。
// 本场未打满时，结算后进入 between_rounds 准备阶段，所有人准备好后再开下一局。
func (m *RoomMatch) afterGameAction(dispatcher runtime.MatchDispatcher, logger runtime.Logger, room *roomState) {
	if room.Engine == nil {
		return
	}
	m.broadcastGameState(dispatcher, logger, room)

	res := room.Engine.Result()
	finished := room.Engine.Phase() == game.PhaseFinished
	if res != nil && res.Seq > room.lastResultSeq {
		room.lastResultSeq = res.Seq
		if finished && !room.RoundSettled {
			room.RoundSettled = true
			accumulateDeltas(room.TotalDeltas, res.TotalDeltas)
		}
		// 血战中间胡牌时本局尚未结束，不能标记为最后一局。
		room.FinalRound = finished && !room.canContinue()
		m.broadcastResult(dispatcher, logger, room, res)
	}
	if finished && !room.roundEnqueued {
		room.roundEnqueued = true
		if res != nil {
			logger.Info("room %s round %s finished: reason=%s winner=%d dealer=%d final=%v",
				room.RoomID, room.RoundID, res.Reason, res.WinnerSeat, res.NextDealerSeat, room.FinalRound)
		}
		m.enqueueRoundSave(room, m.buildRoundSaveTask(room))
	}
	if !finished {
		return
	}

	if room.FinalRound {
		// 打满设定局数：保留在场玩家，重置本场数据回到准备阶段，可再开一场。
		m.resetToWaiting(dispatcher, logger, room)
		return
	}

	// 一局结束：进入局间准备阶段，所有人重新准备后再开下一局。
	if res != nil {
		room.NextDealer = res.NextDealerSeat
	}
	room.Status = roompkg.StatusBetweenRounds
	for _, p := range room.Players {
		p.Ready = false
	}
	room.lastActionAt = time.Now()
	if err := dispatcher.MatchLabelUpdate(room.label()); err != nil {
		logger.Warn("failed to update match label for room %s: %v", room.RoomID, err)
	}
	m.broadcastState(dispatcher, logger, room)
}

// resetToWaiting 在一场打满后回到准备阶段：保留玩家，清空本场局数与累计分。
func (m *RoomMatch) resetToWaiting(dispatcher runtime.MatchDispatcher, logger runtime.Logger, room *roomState) {
	room.resetSessionState()
	if err := dispatcher.MatchLabelUpdate(room.label()); err != nil {
		logger.Warn("failed to update match label for room %s: %v", room.RoomID, err)
	}
	m.broadcastState(dispatcher, logger, room)
}

// pauseForMissingPlayers 局间缺员时回到准备阶段等待补位：
// 保留本场局序号与累计分，仅清空准备状态，补位后继续本场。
func (m *RoomMatch) pauseForMissingPlayers(dispatcher runtime.MatchDispatcher, logger runtime.Logger, room *roomState) {
	room.pauseMissingPlayers()
	if err := dispatcher.MatchLabelUpdate(room.label()); err != nil {
		logger.Warn("failed to update match label for room %s: %v", room.RoomID, err)
	}
	m.broadcastState(dispatcher, logger, room)
}

func (m *RoomMatch) startGame(logger runtime.Logger, dispatcher runtime.MatchDispatcher, room *roomState) {
	if !room.locationGateSatisfied() {
		logger.Warn("room %s start blocked: location confirmation pending", room.RoomID)
		return
	}
	room.Round++
	room.RoundSettled = false
	room.FinalRound = false
	room.lastResultSeq = 0
	room.Status = roompkg.StatusPlaying
	room.lastActionAt = time.Now()
	for _, p := range room.Players {
		p.Ready = false
	}

	userIDs := room.userIDsBySeat()
	engine := game.NewEngine(userIDs, room.Rules, room.NextDealer, time.Now().UnixNano())
	if err := engine.Start(); err != nil {
		logger.Error("failed to start game for room %s round %d: %v", room.RoomID, room.Round, err)
		room.Round--
		room.Status = roompkg.StatusWaiting
		return
	}
	room.Engine = engine
	room.RoundID = newRoundID()
	room.RoundStartedAt = time.Now()
	room.RoundPersisted = false
	room.roundEnqueued = false
	logger.Info("room %s round %s started (round %d, dealer %d, players %d)",
		room.RoomID, room.RoundID, room.Round, room.NextDealer, len(userIDs))

	if err := dispatcher.MatchLabelUpdate(room.label()); err != nil {
		logger.Warn("failed to update match label for room %s: %v", room.RoomID, err)
	}
	m.broadcastState(dispatcher, logger, room)

	event := &daerapi.GameStartEvent{
		RoomId:          room.RoomID,
		GameMode:        room.GameMode,
		BaseScore:       int32(room.BaseScore),
		Rounds:          int32(room.Rounds),
		Players:         room.playerList(),
		StartedAt:       time.Now().Unix(),
		Rules:           protoconv.RuleConfigToProto(room.Rules),
		CurrentRound:    int32(room.Round),
		TotalDeltas:     intsToInt32(room.TotalDeltas),
		RoundId:         room.RoundID,
		ProtocolVersion: daerapi.ProtocolVersion,
	}
	data, err := proto.Marshal(event)
	if err != nil {
		logger.Error("failed to marshal game start event for room %s: %v", room.RoomID, err)
		return
	}
	if err = dispatcher.BroadcastMessage(eventGameStart, data, nil, nil, true); err != nil {
		logger.Error("failed to broadcast game start for room %s: %v", room.RoomID, err)
	}

	m.broadcastGameState(dispatcher, logger, room)
}
