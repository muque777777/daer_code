package rpc

import (
	"context"
	"errors"
	"time"

	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/apperr"
	"github.com/muque777777/daer_code/internal/protoconv"
	"github.com/muque777777/daer_code/pkg/database"
)

const historyWindow = 30 * 24 * time.Hour

func (s *Server) handleHistoryList(ctx context.Context, userID string, body []byte) (protoMessage, error) {
	var req daerapi.GameHistoryListRequest
	if err := decode(body, &req); err != nil {
		return nil, err
	}
	now := time.Now()
	end := now
	if req.GetEndMs() > 0 {
		end = time.UnixMilli(req.GetEndMs())
		if end.After(now) {
			end = now
		}
	}
	start := end.Add(-historyWindow)
	if req.GetStartMs() > 0 {
		candidate := time.UnixMilli(req.GetStartMs())
		if candidate.After(start) {
			start = candidate
		}
	}
	if !start.Before(end) {
		start = end.Add(-historyWindow)
	}
	if req.GetCompetitionId() != "" {
		ok, err := s.store.IsCompetitionMember(ctx, req.GetCompetitionId(), userID)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, apperr.New(apperr.CodeCompetitionMemberRequired, "not a member of the competition")
		}
	}

	items, next, err := s.store.ListByUser(ctx, userID, int(req.GetLimit()), req.GetCursor(), database.HistoryFilter{
		Start: start, End: end, CompetitionID: req.GetCompetitionId(),
	})
	if err != nil {
		return nil, err
	}
	resp := &daerapi.GameHistoryListResponse{NextCursor: next}
	for _, item := range items {
		resp.Rounds = append(resp.Rounds, protoconv.RoundSummaryToProto(item))
	}
	return resp, nil
}

// handleSessionList 查询当前用户的场历史列表。
func (s *Server) handleSessionList(ctx context.Context, userID string, body []byte) (protoMessage, error) {
	var req daerapi.GameSessionListRequest
	if err := decode(body, &req); err != nil {
		return nil, err
	}
	now := time.Now()
	end := now
	if req.GetEndMs() > 0 {
		end = time.UnixMilli(req.GetEndMs())
		if end.After(now) {
			end = now
		}
	}
	start := end.Add(-historyWindow)
	if req.GetStartMs() > 0 {
		candidate := time.UnixMilli(req.GetStartMs())
		if candidate.After(start) {
			start = candidate
		}
	}
	if !start.Before(end) {
		start = end.Add(-historyWindow)
	}
	if req.GetCompetitionId() != "" {
		ok, err := s.store.IsCompetitionMember(ctx, req.GetCompetitionId(), userID)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, apperr.New(apperr.CodeCompetitionMemberRequired, "not a member of the competition")
		}
	}

	items, next, err := s.store.ListSessionsByUser(ctx, userID, int(req.GetLimit()), req.GetCursor(), database.HistoryFilter{
		Start: start, End: end, CompetitionID: req.GetCompetitionId(),
	})
	if err != nil {
		return nil, err
	}
	resp := &daerapi.GameSessionListResponse{NextCursor: next}
	for _, item := range items {
		resp.Sessions = append(resp.Sessions, protoconv.SessionSummaryToProto(item))
	}
	return resp, nil
}

// handleSessionGet 查询单场详情；仅参与者可见。
func (s *Server) handleSessionGet(ctx context.Context, userID string, body []byte) (protoMessage, error) {
	var req daerapi.GameSessionGetRequest
	if err := decode(body, &req); err != nil {
		return nil, err
	}
	if req.GetSessionId() == "" {
		return nil, apperr.New(apperr.CodeInvalidArgument, "session_id is required")
	}
	detail, err := s.store.GetSession(ctx, req.GetSessionId(), userID)
	if errors.Is(err, database.ErrNotFound) {
		return nil, apperr.New(apperr.CodeRoundNotFound, "session not found")
	}
	if err != nil {
		return nil, err
	}
	resp := &daerapi.GameSessionGetResponse{Summary: protoconv.SessionSummaryToProto(detail.SessionSummary)}
	for _, p := range detail.Players {
		resp.Players = append(resp.Players, protoconv.SessionPlayerToProto(p))
	}
	for _, r := range detail.Rounds {
		resp.Rounds = append(resp.Rounds, protoconv.RoundSummaryToProto(r))
	}
	return resp, nil
}

func (s *Server) handleHistoryGet(ctx context.Context, userID string, body []byte) (protoMessage, error) {
	var req daerapi.GameHistoryGetRequest
	if err := decode(body, &req); err != nil {
		return nil, err
	}
	if req.GetRoundId() == "" {
		return nil, apperr.New(apperr.CodeInvalidArgument, "round_id is required")
	}
	detail, err := s.store.GetRound(ctx, req.GetRoundId(), userID)
	if errors.Is(err, database.ErrNotFound) {
		return nil, apperr.New(apperr.CodeRoundNotFound, "round not found")
	}
	if err != nil {
		return nil, err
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
			Seat: int32(p.Seat), UserId: p.UserID, Nickname: p.Nickname, AvatarUrl: p.AvatarURL,
			Delta: int32(p.Delta), MatchTotal: int32(p.MatchTotal),
		})
	}
	for _, a := range detail.Actions {
		resp.Actions = append(resp.Actions, &daerapi.GameHistoryAction{
			Seq: int32(a.Seq), Type: a.Type, Seat: int32(a.Seat), SourceSeat: int32(a.SourceSeat),
			Cards: protoconv.DecodeHistoryCards(a.CardsJSON), Detail: a.Detail,
		})
	}
	return resp, nil
}
