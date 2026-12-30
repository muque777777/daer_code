package rpc

import (
	"context"
	"errors"
	"time"

	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/apperr"
	"github.com/muque777777/daer_code/internal/game"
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
	resp.Deal = s.loadHistoryDeal(ctx, req.GetRoundId())
	return resp, nil
}

// loadHistoryDeal 读取本局开局发牌记录；没有记录时返回 nil（协议中不下发该字段）。
// 读取或解析失败只记日志，不影响行牌记录的正常返回。
func (s *Server) loadHistoryDeal(ctx context.Context, roundID string) *daerapi.GameHistoryDeal {
	record, err := s.store.GetRoundDeal(ctx, roundID)
	if errors.Is(err, database.ErrRoundDealNotFound) {
		return nil
	}
	if err != nil {
		s.log.Warn("load round deal failed", "round_id", roundID, "error", err)
		return nil
	}
	deal := historyDealFromRecord(record)
	if !deal.GetAvailable() {
		s.log.Warn("round deal unusable", "round_id", roundID, "dealer_seat", record.DealerSeat)
	}
	return deal
}

// historyDealFromRecord 把「庄家/下家/上家」相对排列的发牌记录拆成三家初始手牌与牌墙。
// 记录损坏或长度异常时返回 available=false。
func historyDealFromRecord(record database.RoundDeal) *daerapi.GameHistoryDeal {
	relative, err := game.DeckFromJSON(record.Cards)
	if err != nil {
		return &daerapi.GameHistoryDeal{Available: false}
	}
	hands, wall, ok := game.SplitRoundDeal(relative, record.DealerSeat)
	if !ok {
		return &daerapi.GameHistoryDeal{Available: false}
	}
	deal := &daerapi.GameHistoryDeal{
		Available: true,
		Wall:      protoconv.CardsToProto(wall),
		DeckHash:  record.DeckHash,
	}
	for seat := 0; seat < 3; seat++ {
		deal.Hands = append(deal.Hands, &daerapi.GameHistoryHand{
			Seat: int32(seat), Cards: protoconv.CardsToProto(hands[seat]),
		})
	}
	return deal
}
