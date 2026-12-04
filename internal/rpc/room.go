package rpc

import (
	"context"
	"database/sql"
	"errors"

	"github.com/heroiclabs/nakama-common/runtime"

	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/apperr"
	"github.com/muque777777/daer_code/internal/codec"
	"github.com/muque777777/daer_code/internal/protoconv"
	"github.com/muque777777/daer_code/internal/service"
)

// createRoom 创建房间并返回房间号与 match ID。
func (h *Handlers) createRoom(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
	userID, err := callerID(ctx)
	if err != nil {
		return "", err
	}

	req := &daerapi.CreateRoomRequest{}
	if err = codec.Decode(payload, req); err != nil {
		return "", apperr.Errorf(apperr.CodeInvalidArgument, "%v", err)
	}
	if err = h.competitions.RequireActiveMember(ctx, req.GetCompetitionId(), userID); err != nil {
		return "", err
	}

	info, err := h.room.Create(ctx, userID, service.CreateRoomInput{
		GameMode:      req.GetGameMode(),
		BaseScore:     int(req.GetBaseScore()),
		Rounds:        int(req.GetRounds()),
		Rules:         protoconv.RuleConfigFromProto(req.GetRules()),
		CompetitionID: req.GetCompetitionId(),
	})
	if err != nil {
		return "", err
	}

	return codec.Encode(&daerapi.CreateRoomResponse{
		RoomId:        info.RoomID,
		MatchId:       info.MatchID,
		GameMode:      info.GameMode,
		MaxPlayers:    int32(info.MaxPlayers),
		Status:        info.Status,
		Rules:         protoconv.RuleConfigToProto(info.Rules),
		CompetitionId: info.CompetitionID,
	})
}

// joinRoom 通过房间号查找可加入的房间。
func (h *Handlers) joinRoom(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
	userID, err := callerID(ctx)
	if err != nil {
		return "", err
	}

	req := &daerapi.JoinRoomRequest{}
	if err := codec.Decode(payload, req); err != nil {
		return "", apperr.Errorf(apperr.CodeInvalidArgument, "%v", err)
	}

	info, err := h.room.Join(ctx, req.GetRoomId())
	if err != nil {
		return "", err
	}
	if err = h.competitions.RequireActiveMember(ctx, info.CompetitionID, userID); err != nil {
		return "", err
	}

	return codec.Encode(&daerapi.JoinRoomResponse{
		RoomId:        info.RoomID,
		MatchId:       info.MatchID,
		GameMode:      info.GameMode,
		MaxPlayers:    int32(info.MaxPlayers),
		Status:        info.Status,
		Rules:         protoconv.RuleConfigToProto(info.Rules),
		CompetitionId: info.CompetitionID,
	})
}

// dissolveRoom 由房主主动解散房间；未打满设定局数的场也到此结束。
func (h *Handlers) dissolveRoom(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
	userID, err := callerID(ctx)
	if err != nil {
		return "", err
	}

	req := &daerapi.DissolveRoomRequest{}
	if err = codec.Decode(payload, req); err != nil {
		return "", apperr.Errorf(apperr.CodeInvalidArgument, "%v", err)
	}
	matchID, err := h.room.MatchID(ctx, req.GetRoomId())
	if err != nil {
		return "", err
	}

	result, err := nk.MatchSignal(ctx, matchID, "dissolve:"+userID)
	if err != nil {
		if errors.Is(err, runtime.ErrMatchNotFound) {
			return "", apperr.New(apperr.CodeRoomNotFound, "room not found")
		}
		return "", apperr.Errorf(apperr.CodeInternal, "signal match: %v", err)
	}
	switch result {
	case "OK":
	case "FORBIDDEN":
		return "", apperr.New(apperr.CodePermissionDenied, "只有房主可以解散房间")
	case "":
		return "", apperr.New(apperr.CodeInvalidArgument, "无效的解散信号")
	default:
		return "", apperr.Errorf(apperr.CodeInternal, "unexpected dissolve result: %s", result)
	}

	return codec.Encode(&daerapi.DissolveRoomResponse{
		Dissolved: true,
		RoomId:    req.GetRoomId(),
	})
}
