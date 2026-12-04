package match

import (
	"github.com/heroiclabs/nakama-common/runtime"
	"google.golang.org/protobuf/proto"

	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/game"
	"github.com/muque777777/daer_code/internal/protoconv"
)

// broadcastGameState 按玩家私发各自可见的牌局状态。
// 公共快照只构建一次，避免为每个玩家重复遍历座位公共信息。
func (m *RoomMatch) broadcastGameState(dispatcher runtime.MatchDispatcher, logger runtime.Logger, room *roomState) {
	if room.Engine == nil {
		return
	}
	base := room.Engine.SnapshotCommon()
	for _, p := range room.Players {
		snap := room.Engine.WithSeat(base, p.Seat)
		m.sendGameStateProto(dispatcher, logger, room, p, snap)
	}
}

func (m *RoomMatch) sendGameStateTo(dispatcher runtime.MatchDispatcher, logger runtime.Logger, room *roomState, p *player) {
	if room.Engine == nil || p.presence == nil {
		return
	}
	m.sendGameStateProto(dispatcher, logger, room, p, room.Engine.SnapshotFor(p.Seat))
}

func (m *RoomMatch) sendGameStateProto(dispatcher runtime.MatchDispatcher, logger runtime.Logger, room *roomState, p *player, snap game.Snapshot) {
	if p.presence == nil {
		return
	}
	data, err := proto.Marshal(buildGameStateProto(room, snap))
	if err != nil {
		logger.Error("failed to marshal game state for seat %d: %v", p.Seat, err)
		return
	}
	if err = dispatcher.BroadcastMessage(eventGameState, data, []runtime.Presence{p.presence}, nil, true); err != nil {
		logger.Error("failed to send game state to seat %d: %v", p.Seat, err)
	}
}

// sendResultTo 向单个玩家补发最近一次结算，用于重新进入时恢复结算界面。
func (m *RoomMatch) sendResultTo(dispatcher runtime.MatchDispatcher, logger runtime.Logger, room *roomState, p *player) {
	if room.Engine == nil || p.presence == nil || room.Engine.Phase() != game.PhaseFinished {
		return
	}
	res := room.Engine.Result()
	if res == nil {
		return
	}
	data, err := proto.Marshal(buildGameResultProto(room, res))
	if err != nil {
		logger.Error("failed to marshal game result for room %s: %v", room.RoomID, err)
		return
	}
	if err = dispatcher.BroadcastMessage(eventGameResult, data, []runtime.Presence{p.presence}, nil, true); err != nil {
		logger.Error("failed to send game result to seat %d: %v", p.Seat, err)
	}
}

func (m *RoomMatch) broadcastResult(dispatcher runtime.MatchDispatcher, logger runtime.Logger, room *roomState, res *game.RoundResult) {
	data, err := proto.Marshal(buildGameResultProto(room, res))
	if err != nil {
		logger.Error("failed to marshal game result for room %s: %v", room.RoomID, err)
		return
	}
	if err = dispatcher.BroadcastMessage(eventGameResult, data, nil, nil, true); err != nil {
		logger.Error("failed to broadcast game result for room %s: %v", room.RoomID, err)
	}
}

// broadcastLocationConflict 向全房播报位置相近的玩家，附带冲突参与者坐标供弹窗展示。
func (m *RoomMatch) broadcastLocationConflict(dispatcher runtime.MatchDispatcher, logger runtime.Logger, room *roomState, userIDs []string) {
	names := room.locationConflictNicknames(userIDs...)
	if len(names) == 0 {
		return
	}
	data, err := proto.Marshal(&daerapi.LocationConflictEvent{
		Nicknames: names,
		Players:   room.conflictLocationsProto(),
	})
	if err != nil {
		logger.Error("failed to marshal location conflict event for room %s: %v", room.RoomID, err)
		return
	}
	if err = dispatcher.BroadcastMessage(eventLocationAlert, data, nil, nil, true); err != nil {
		logger.Error("failed to broadcast location conflict for room %s: %v", room.RoomID, err)
	}
}

func buildRoomStateProto(room *roomState) *daerapi.RoomState {
	return &daerapi.RoomState{
		RoomId:                 room.RoomID,
		OwnerId:                room.OwnerID,
		GameMode:               room.GameMode,
		MaxPlayers:             int32(room.MaxPlayers),
		BaseScore:              int32(room.BaseScore),
		Rounds:                 int32(room.Rounds),
		Status:                 room.Status,
		Players:                room.playerList(),
		Rules:                  protoconv.RuleConfigToProto(room.Rules),
		CurrentRound:           int32(room.Round),
		TotalDeltas:            intsToInt32(room.TotalDeltas),
		ActionDeadlineAt:       room.actionDeadline().Unix(),
		LocationConflicts:      room.locationConflictsProto(),
		LocationConfirmPending: room.locationPendingCount(),
		ConflictLocations:      room.conflictLocationsProto(),
		ProtocolVersion:        daerapi.ProtocolVersion,
	}
}

func (m *RoomMatch) broadcastState(dispatcher runtime.MatchDispatcher, logger runtime.Logger, room *roomState) {
	m.broadcastStateTo(dispatcher, logger, room, nil)
}

// broadcastStateTo 向指定 presences 广播房间全量状态；presences 为空表示全房广播。
func (m *RoomMatch) broadcastStateTo(dispatcher runtime.MatchDispatcher, logger runtime.Logger, room *roomState, presences []runtime.Presence) {
	data, err := proto.Marshal(buildRoomStateProto(room))
	if err != nil {
		logger.Error("failed to marshal room state for room %s: %v", room.RoomID, err)
		return
	}
	if err = dispatcher.BroadcastMessage(eventState, data, presences, nil, true); err != nil {
		logger.Error("failed to broadcast room state for room %s: %v", room.RoomID, err)
	}
}

// sendSnapshotTo 向单个进房/重连玩家发送一条全量快照（房间 + 牌局 + 最近结算），
// 避免多条消息到达顺序影响前端渲染。
func (m *RoomMatch) sendSnapshotTo(dispatcher runtime.MatchDispatcher, logger runtime.Logger, room *roomState, p *player) {
	if p.presence == nil {
		return
	}
	snapshot := &daerapi.RoomSnapshot{
		Room:            buildRoomStateProto(room),
		ProtocolVersion: daerapi.ProtocolVersion,
	}
	if room.Engine != nil {
		snapshot.HasGame = true
		snapshot.Game = buildGameStateProto(room, room.Engine.SnapshotFor(p.Seat))
		if room.Engine.Phase() == game.PhaseFinished {
			if res := room.Engine.Result(); res != nil {
				snapshot.HasResult = true
				snapshot.Result = buildGameResultProto(room, res)
			}
		}
	}
	data, err := proto.Marshal(snapshot)
	if err != nil {
		logger.Error("failed to marshal room snapshot for room %s: %v", room.RoomID, err)
		return
	}
	if err = dispatcher.BroadcastMessage(eventSnapshot, data, []runtime.Presence{p.presence}, nil, true); err != nil {
		logger.Error("failed to send room snapshot to seat %d: %v", p.Seat, err)
	}
}
