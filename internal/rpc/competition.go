package rpc

import (
	"context"
	"crypto/rand"
	"errors"
	"math/big"
	"strconv"
	"time"

	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/apperr"
	"github.com/muque777777/daer_code/pkg/database"
)

const competitionWindow = 30 * 24 * time.Hour

func (s *Server) handleCompetitionList(ctx context.Context, userID string, body []byte) (protoMessage, error) {
	var req daerapi.ListCompetitionsRequest
	if err := decode(body, &req); err != nil {
		return nil, err
	}
	items, err := s.store.ListCompetitions(ctx, userID)
	if err != nil {
		return nil, err
	}
	resp := &daerapi.ListCompetitionsResponse{}
	for _, item := range items {
		resp.Competitions = append(resp.Competitions, competitionSummaryProto(item))
	}
	return resp, nil
}

func (s *Server) handleCompetitionCreate(ctx context.Context, userID string, body []byte) (protoMessage, error) {
	var req daerapi.CreateCompetitionRequest
	if err := decode(body, &req); err != nil {
		return nil, err
	}
	nickname, err := s.nicknameOf(ctx, userID)
	if err != nil {
		return nil, err
	}
	var summary database.CompetitionSummary
	created := false
	for attempt := 0; attempt < 12; attempt++ {
		id, err := newCompetitionID()
		if err != nil {
			return nil, err
		}
		summary, err = s.store.CreateCompetition(ctx, id, userID, nickname)
		if errors.Is(err, database.ErrCompetitionState) {
			continue
		}
		if err != nil {
			return nil, err
		}
		created = true
		break
	}
	if !created {
		return nil, apperr.New(apperr.CodeInternal, "failed to allocate competition id")
	}
	return &daerapi.CreateCompetitionResponse{Competition: competitionSummaryProto(summary)}, nil
}

func (s *Server) handleCompetitionApply(ctx context.Context, userID string, body []byte) (protoMessage, error) {
	var req daerapi.ApplyCompetitionRequest
	if err := decode(body, &req); err != nil {
		return nil, err
	}
	status, err := s.store.ApplyCompetition(ctx, req.GetCompetitionId(), userID)
	if err != nil {
		return nil, competitionError(err)
	}
	return &daerapi.ApplyCompetitionResponse{Status: status}, nil
}

func (s *Server) handleCompetitionReview(ctx context.Context, userID string, body []byte) (protoMessage, error) {
	var req daerapi.ReviewCompetitionRequest
	if err := decode(body, &req); err != nil {
		return nil, err
	}
	status, err := s.store.ReviewCompetition(ctx, req.GetCompetitionId(), userID, req.GetUserId(), req.GetApprove())
	if err != nil {
		return nil, competitionError(err)
	}
	return &daerapi.ReviewCompetitionResponse{Status: status}, nil
}

func (s *Server) handleCompetitionLeave(ctx context.Context, userID string, body []byte) (protoMessage, error) {
	var req daerapi.LeaveCompetitionRequest
	if err := decode(body, &req); err != nil {
		return nil, err
	}
	if err := s.store.LeaveCompetition(ctx, req.GetCompetitionId(), userID); err != nil {
		return nil, competitionError(err)
	}
	return &daerapi.LeaveCompetitionResponse{Left: true}, nil
}

func (s *Server) handleCompetitionRemoveMember(ctx context.Context, userID string, body []byte) (protoMessage, error) {
	var req daerapi.RemoveCompetitionMemberRequest
	if err := decode(body, &req); err != nil {
		return nil, err
	}
	if err := s.store.RemoveCompetitionMember(ctx, req.GetCompetitionId(), userID, req.GetUserId()); err != nil {
		return nil, competitionError(err)
	}
	return &daerapi.RemoveCompetitionMemberResponse{Removed: true}, nil
}

func (s *Server) handleCompetitionEnd(ctx context.Context, userID string, body []byte) (protoMessage, error) {
	var req daerapi.EndCompetitionRequest
	if err := decode(body, &req); err != nil {
		return nil, err
	}
	if err := s.store.EndCompetition(ctx, req.GetCompetitionId(), userID); err != nil {
		return nil, competitionError(err)
	}
	return &daerapi.EndCompetitionResponse{Ended: true, CompetitionId: req.GetCompetitionId()}, nil
}

func (s *Server) handleCompetitionDetail(ctx context.Context, userID string, body []byte) (protoMessage, error) {
	var req daerapi.GetCompetitionRequest
	if err := decode(body, &req); err != nil {
		return nil, err
	}
	detail, err := s.store.GetCompetitionDetail(ctx, req.GetCompetitionId(), userID)
	if err != nil {
		return nil, competitionError(err)
	}
	resp := &daerapi.CompetitionDetail{Summary: competitionSummaryProto(detail.Summary)}
	for _, m := range detail.Members {
		resp.Members = append(resp.Members, competitionMemberProto(m))
	}
	for _, m := range detail.Pending {
		resp.Pending = append(resp.Pending, competitionMemberProto(m))
	}
	return &daerapi.GetCompetitionResponse{Detail: resp}, nil
}

func (s *Server) handleCompetitionLeaderboard(ctx context.Context, userID string, body []byte) (protoMessage, error) {
	var req daerapi.CompetitionLeaderboardRequest
	if err := decode(body, &req); err != nil {
		return nil, err
	}
	owner, err := s.store.IsCompetitionOwner(ctx, req.GetCompetitionId(), userID)
	if err != nil {
		return nil, competitionError(err)
	}
	if !owner {
		return nil, apperr.New(apperr.CodeCompetitionForbidden, "only the owner can view the leaderboard")
	}

	now := time.Now()
	end := now
	if req.GetEndMs() > 0 {
		end = time.UnixMilli(req.GetEndMs())
		if end.After(now) {
			end = now
		}
	}
	start := end.Add(-competitionWindow)
	if req.GetStartMs() > 0 {
		candidate := time.UnixMilli(req.GetStartMs())
		if candidate.After(start) {
			start = candidate
		}
	}
	if !start.Before(end) {
		start = end.Add(-competitionWindow)
	}
	limit := 50

	entries, err := s.store.CompetitionLeaderboard(ctx, req.GetCompetitionId(), start, end)
	if err != nil {
		return nil, err
	}
	if len(entries) > limit {
		entries = entries[:limit]
	}
	resp := &daerapi.CompetitionLeaderboardResponse{StartMs: start.UnixMilli(), EndMs: end.UnixMilli()}
	for i, entry := range entries {
		resp.Entries = append(resp.Entries, &daerapi.CompetitionLeaderboardEntry{
			Rank: int32(i + 1), UserId: entry.UserID, Nickname: entry.Nickname,
			Rounds: int32(entry.Rounds), Wins: int32(entry.Wins), NetScore: int32(entry.NetScore),
		})
	}
	return resp, nil
}

func (s *Server) nicknameOf(ctx context.Context, userID string) (string, error) {
	user, err := s.store.GetUser(ctx, userID)
	if errors.Is(err, database.ErrUserNotFound) {
		return "", apperr.New(apperr.CodeUnauthenticated, "user not found")
	}
	if err != nil {
		return "", err
	}
	return user.Nickname, nil
}

func competitionSummaryProto(item database.CompetitionSummary) *daerapi.CompetitionSummary {
	return &daerapi.CompetitionSummary{
		CompetitionId: item.CompetitionID,
		OwnerId:       item.OwnerID,
		CreatedAt:     item.CreatedAt.Unix(),
		MyRole:        item.MyRole,
		MemberCount:   int32(item.MemberCount),
		PendingCount:  int32(item.PendingCount),
	}
}

func competitionMemberProto(m database.CompetitionMember) *daerapi.CompetitionMember {
	out := &daerapi.CompetitionMember{
		UserId: m.UserID, Nickname: m.Nickname, Status: m.Status,
	}
	if m.JoinedAt != nil {
		out.JoinedAt = m.JoinedAt.Unix()
	}
	return out
}

func competitionError(err error) error {
	switch {
	case errors.Is(err, database.ErrCompetitionNotFound):
		return apperr.New(apperr.CodeCompetitionNotFound, "competition not found")
	case errors.Is(err, database.ErrCompetitionForbidden):
		return apperr.New(apperr.CodeCompetitionForbidden, "competition permission denied")
	case errors.Is(err, database.ErrCompetitionMembership):
		return apperr.New(apperr.CodeCompetitionMemberRequired, "not a competition member")
	case errors.Is(err, database.ErrCompetitionState):
		return apperr.New(apperr.CodeInvalidArgument, "competition state does not allow this action")
	default:
		return err
	}
}

func newCompetitionID() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(900000))
	if err != nil {
		return "", err
	}
	return strconv.FormatInt(n.Int64()+100000, 10), nil
}
