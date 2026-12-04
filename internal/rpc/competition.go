package rpc

import (
	"context"
	"database/sql"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"

	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/apperr"
	"github.com/muque777777/daer_code/internal/codec"
	"github.com/muque777777/daer_code/internal/protoconv"
	"github.com/muque777777/daer_code/internal/service"
)

// createCompetition 创建比赛，拥有者自动成为成员。
func (h *Handlers) createCompetition(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
	userID, err := callerID(ctx)
	if err != nil {
		return "", err
	}
	req := &daerapi.CreateCompetitionRequest{}
	if err = codec.Decode(payload, req); err != nil {
		return "", apperr.Errorf(apperr.CodeInvalidArgument, "%v", err)
	}
	comp, err := h.competitions.Create(ctx, userID)
	if err != nil {
		return "", err
	}
	return codec.Encode(&daerapi.CreateCompetitionResponse{
		Competition: &daerapi.CompetitionSummary{
			CompetitionId: comp.CompetitionID,
			OwnerId:       comp.OwnerID,
			CreatedAt:     comp.CreatedAt.Unix(),
			MyRole:        "owner",
			MemberCount:   1,
		},
	})
}

// endCompetition 由拥有者结束比赛。
func (h *Handlers) endCompetition(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
	userID, err := callerID(ctx)
	if err != nil {
		return "", err
	}
	req := &daerapi.EndCompetitionRequest{}
	if err = codec.Decode(payload, req); err != nil {
		return "", apperr.Errorf(apperr.CodeInvalidArgument, "%v", err)
	}
	if err = h.competitions.End(ctx, userID, req.GetCompetitionId()); err != nil {
		return "", err
	}
	return codec.Encode(&daerapi.EndCompetitionResponse{
		Ended:         true,
		CompetitionId: req.GetCompetitionId(),
	})
}

// applyCompetition 提交加入比赛申请。
func (h *Handlers) applyCompetition(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
	userID, err := callerID(ctx)
	if err != nil {
		return "", err
	}
	req := &daerapi.ApplyCompetitionRequest{}
	if err = codec.Decode(payload, req); err != nil {
		return "", apperr.Errorf(apperr.CodeInvalidArgument, "%v", err)
	}
	status, err := h.competitions.Apply(ctx, userID, req.GetCompetitionId())
	if err != nil {
		return "", err
	}
	return codec.Encode(&daerapi.ApplyCompetitionResponse{Status: status})
}

// reviewCompetition 拥有者同意或拒绝申请。
func (h *Handlers) reviewCompetition(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
	userID, err := callerID(ctx)
	if err != nil {
		return "", err
	}
	req := &daerapi.ReviewCompetitionRequest{}
	if err = codec.Decode(payload, req); err != nil {
		return "", apperr.Errorf(apperr.CodeInvalidArgument, "%v", err)
	}
	if req.GetUserId() == "" {
		return "", apperr.New(apperr.CodeInvalidArgument, "user_id is required")
	}
	status, err := h.competitions.Review(ctx, userID, req.GetCompetitionId(), req.GetUserId(), req.GetApprove())
	if err != nil {
		return "", err
	}
	return codec.Encode(&daerapi.ReviewCompetitionResponse{Status: status})
}

// leaveCompetition 成员主动退出比赛。
func (h *Handlers) leaveCompetition(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
	userID, err := callerID(ctx)
	if err != nil {
		return "", err
	}
	req := &daerapi.LeaveCompetitionRequest{}
	if err = codec.Decode(payload, req); err != nil {
		return "", apperr.Errorf(apperr.CodeInvalidArgument, "%v", err)
	}
	if err = h.competitions.Leave(ctx, userID, req.GetCompetitionId()); err != nil {
		return "", err
	}
	return codec.Encode(&daerapi.LeaveCompetitionResponse{Left: true})
}

// removeCompetitionMember 拥有者移除成员。
func (h *Handlers) removeCompetitionMember(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
	userID, err := callerID(ctx)
	if err != nil {
		return "", err
	}
	req := &daerapi.RemoveCompetitionMemberRequest{}
	if err = codec.Decode(payload, req); err != nil {
		return "", apperr.Errorf(apperr.CodeInvalidArgument, "%v", err)
	}
	if err = h.competitions.RemoveMember(ctx, userID, req.GetCompetitionId(), req.GetUserId()); err != nil {
		return "", err
	}
	return codec.Encode(&daerapi.RemoveCompetitionMemberResponse{Removed: true})
}

// listCompetitions 查询当前用户可见的比赛。
func (h *Handlers) listCompetitions(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
	userID, err := callerID(ctx)
	if err != nil {
		return "", err
	}
	list, err := h.competitions.List(ctx, userID)
	if err != nil {
		return "", err
	}
	out := make([]*daerapi.CompetitionSummary, 0, len(list))
	for _, item := range list {
		out = append(out, protoconv.CompetitionSummaryToProto(item))
	}
	return codec.Encode(&daerapi.ListCompetitionsResponse{Competitions: out})
}

// getCompetition 查询比赛详情。
func (h *Handlers) getCompetition(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
	userID, err := callerID(ctx)
	if err != nil {
		return "", err
	}
	req := &daerapi.GetCompetitionRequest{}
	if err = codec.Decode(payload, req); err != nil {
		return "", apperr.Errorf(apperr.CodeInvalidArgument, "%v", err)
	}
	summary, members, pending, err := h.competitions.Detail(ctx, userID, req.GetCompetitionId())
	if err != nil {
		return "", err
	}
	return codec.Encode(&daerapi.GetCompetitionResponse{
		Detail: &daerapi.CompetitionDetail{
			Summary: protoconv.CompetitionSummaryToProto(*summary),
			Members: protoconv.CompetitionMembersToProto(members),
			Pending: protoconv.CompetitionMembersToProto(pending),
		},
	})
}

// competitionLeaderboard 查询比赛排行榜，仅拥有者可调用。
func (h *Handlers) competitionLeaderboard(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
	userID, err := callerID(ctx)
	if err != nil {
		return "", err
	}
	req := &daerapi.CompetitionLeaderboardRequest{}
	if err = codec.Decode(payload, req); err != nil {
		return "", apperr.Errorf(apperr.CodeInvalidArgument, "%v", err)
	}
	start, end, err := service.ClampQueryWindow(req.GetStartMs(), req.GetEndMs(), time.Now())
	if err != nil {
		return "", err
	}
	entries, err := h.competitions.Leaderboard(ctx, userID, req.GetCompetitionId(), start, end)
	if err != nil {
		return "", err
	}
	out := make([]*daerapi.CompetitionLeaderboardEntry, 0, len(entries))
	for i, entry := range entries {
		out = append(out, &daerapi.CompetitionLeaderboardEntry{
			Rank:     int32(i + 1),
			UserId:   entry.UserID,
			Nickname: entry.Nickname,
			Rounds:   int32(entry.Rounds),
			Wins:     int32(entry.Wins),
			NetScore: int32(entry.NetScore),
		})
	}
	return codec.Encode(&daerapi.CompetitionLeaderboardResponse{
		Entries: out,
		StartMs: start.UnixMilli(),
		EndMs:   end.UnixMilli(),
	})
}
