package rpc

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"

	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/apperr"
	"github.com/muque777777/daer_code/internal/codec"
	"github.com/muque777777/daer_code/internal/protoconv"
	"github.com/muque777777/daer_code/internal/service"
)

// listGameHistory 分页查询当前用户参与过的牌局。
func (h *Handlers) listGameHistory(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
	userID, err := callerID(ctx)
	if err != nil {
		return "", err
	}

	req := &daerapi.GameHistoryListRequest{}
	if strings.TrimSpace(payload) != "" {
		if err = codec.Decode(payload, req); err != nil {
			return "", apperr.Errorf(apperr.CodeInvalidArgument, "%v", err)
		}
	}

	start, end, err := service.ClampQueryWindow(req.GetStartMs(), req.GetEndMs(), time.Now())
	if err != nil {
		return "", err
	}
	if err = h.competitions.RequireActiveMember(ctx, req.GetCompetitionId(), userID); err != nil {
		return "", err
	}

	summaries, next, err := h.history.ListByUser(ctx, userID, int(req.GetLimit()), req.GetCursor(), start, end, req.GetCompetitionId())
	if err != nil {
		if errors.Is(err, service.ErrInvalidCursor) {
			return "", apperr.New(apperr.CodeInvalidArgument, "invalid cursor")
		}
		logger.Error("failed to list game history for %s: %v", userID, err)
		return "", apperr.New(apperr.CodeInternal, "failed to query game history")
	}

	resp := &daerapi.GameHistoryListResponse{NextCursor: next}
	for _, summary := range summaries {
		resp.Rounds = append(resp.Rounds, protoconv.RoundSummaryToProto(summary))
	}
	return codec.Encode(resp)
}

// getGameHistory 查询单局详情；仅该局参与者可见。
func (h *Handlers) getGameHistory(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
	userID, err := callerID(ctx)
	if err != nil {
		return "", err
	}

	req := &daerapi.GameHistoryGetRequest{}
	if err = codec.Decode(payload, req); err != nil {
		return "", apperr.Errorf(apperr.CodeInvalidArgument, "%v", err)
	}
	if strings.TrimSpace(req.GetRoundId()) == "" {
		return "", apperr.New(apperr.CodeInvalidArgument, "round_id is required")
	}

	detail, err := h.history.GetRound(ctx, req.GetRoundId(), userID)
	if err != nil {
		if errors.Is(err, service.ErrRoundNotFound) {
			return "", apperr.New(apperr.CodeRoundNotFound, "round not found")
		}
		logger.Error("failed to get game history %s for %s: %v", req.GetRoundId(), userID, err)
		return "", apperr.New(apperr.CodeInternal, "failed to query game history")
	}

	resp := &daerapi.GameHistoryGetResponse{
		Summary:    protoconv.RoundSummaryToProto(detail.RoundSummary),
		DealerSeat: int32(detail.DealerSeat),
		HuShu:      int32(detail.HuShu),
		Special:    detail.Special,
		BaoType:    detail.BaoType,
		StartedAt:  detail.StartedAt.Unix(),
	}
	for _, p := range detail.Players {
		resp.Players = append(resp.Players, &daerapi.GameHistoryPlayer{
			Seat: int32(p.Seat), UserId: p.UserID, Nickname: p.Nickname,
			Delta: int32(p.Delta), MatchTotal: int32(p.MatchTotal),
		})
	}
	for _, a := range detail.Actions {
		resp.Actions = append(resp.Actions, &daerapi.GameHistoryAction{
			Seq: int32(a.Seq), Type: a.Type, Seat: int32(a.Seat),
			SourceSeat: int32(a.SourceSeat), Cards: protoconv.DecodeHistoryCards(a.CardsJSON), Detail: a.Detail,
		})
	}
	return codec.Encode(resp)
}
