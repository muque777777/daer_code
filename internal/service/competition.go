package service

import (
	"context"
	"crypto/rand"
	"errors"
	"math/big"
	"strings"
	"time"

	"github.com/muque777777/daer_code/internal/apperr"
	"github.com/muque777777/daer_code/pkg/database"
)

const (
	competitionIDDigits  = 6
	competitionIDMin     = 100000
	competitionIDSpan    = 900000
	competitionIDRetries = 10
	// CompetitionQueryWindow 是历史与排行榜允许查询的最大时间窗口。
	CompetitionQueryWindow = 30 * 24 * time.Hour
)

// Competition 提供比赛的权限校验、ID 生成与查询窗口计算。
type Competition struct {
	store   *database.Store
	profile *Profile
}

func NewCompetition(store *database.Store, profile *Profile) *Competition {
	return &Competition{store: store, profile: profile}
}

// Create 创建比赛，拥有者自动成为 active 成员。比赛只使用 6 位 ID 标识，不接收名称或备注；
// name 列写入 ID 仅用于兼容历史表结构。
func (s *Competition) Create(ctx context.Context, ownerID string) (*database.Competition, error) {
	nickname := ""
	if s.profile != nil {
		if profile, _, err := s.profile.Get(ctx, ownerID); err == nil && profile != nil {
			nickname = profile.Nickname
		}
	}

	for i := 0; i < competitionIDRetries; i++ {
		id, err := randomCompetitionID()
		if err != nil {
			return nil, apperr.Errorf(apperr.CodeInternal, "生成比赛 ID 失败: %v", err)
		}
		inserted, err := s.store.CreateCompetition(ctx, database.Competition{
			CompetitionID: id,
			Name:          id,
			OwnerID:       ownerID,
		}, nickname)
		if err != nil {
			return nil, apperr.Errorf(apperr.CodeInternal, "创建比赛失败: %v", err)
		}
		if !inserted {
			continue
		}
		comp, err := s.store.GetActiveCompetition(ctx, id)
		if err != nil {
			return nil, apperr.Errorf(apperr.CodeInternal, "读取比赛失败: %v", err)
		}
		return comp, nil
	}
	return nil, apperr.New(apperr.CodeInternal, "比赛 ID 分配失败")
}

// End 结束比赛；仅拥有者可操作，结束后不可见。
func (s *Competition) End(ctx context.Context, ownerID, competitionID string) error {
	if strings.TrimSpace(competitionID) == "" {
		return apperr.New(apperr.CodeInvalidArgument, "competition_id is required")
	}
	comp, err := s.store.GetActiveCompetition(ctx, competitionID)
	if err != nil {
		return mapCompetitionError(err)
	}
	if comp.OwnerID != ownerID {
		return apperr.New(apperr.CodeCompetitionForbidden, "只有比赛拥有者可以结束比赛")
	}
	if _, err = s.store.EndCompetition(ctx, competitionID, ownerID); err != nil {
		return mapCompetitionError(err)
	}
	return nil
}

// Apply 申请加入比赛。
func (s *Competition) Apply(ctx context.Context, userID, competitionID string) (string, error) {
	if strings.TrimSpace(competitionID) == "" {
		return "", apperr.New(apperr.CodeInvalidArgument, "competition_id is required")
	}
	nickname := ""
	if s.profile != nil {
		if profile, _, err := s.profile.Get(ctx, userID); err == nil && profile != nil {
			nickname = profile.Nickname
		}
	}
	status, err := s.store.ApplyCompetitionMember(ctx, competitionID, userID, nickname)
	if err != nil {
		return "", mapCompetitionError(err)
	}
	return status, nil
}

// Review 拥有者同意或拒绝申请。
func (s *Competition) Review(ctx context.Context, ownerID, competitionID, userID string, approve bool) (string, error) {
	comp, err := s.store.GetActiveCompetition(ctx, competitionID)
	if err != nil {
		return "", mapCompetitionError(err)
	}
	if comp.OwnerID != ownerID {
		return "", apperr.New(apperr.CodeCompetitionForbidden, "只有比赛拥有者可以审批申请")
	}
	status, err := s.store.ReviewCompetitionMember(ctx, competitionID, ownerID, userID, approve)
	if err != nil {
		return "", mapCompetitionError(err)
	}
	return status, nil
}

// Leave 成员主动退出比赛。
func (s *Competition) Leave(ctx context.Context, userID, competitionID string) error {
	comp, err := s.store.GetActiveCompetition(ctx, competitionID)
	if err != nil {
		return mapCompetitionError(err)
	}
	if comp.OwnerID == userID {
		return apperr.New(apperr.CodeCompetitionForbidden, "拥有者不能退出比赛，只能结束比赛")
	}
	if err = s.store.LeaveCompetition(ctx, competitionID, userID); err != nil {
		return mapCompetitionError(err)
	}
	return nil
}

// RemoveMember 拥有者移除成员。
func (s *Competition) RemoveMember(ctx context.Context, ownerID, competitionID, userID string) error {
	comp, err := s.store.GetActiveCompetition(ctx, competitionID)
	if err != nil {
		return mapCompetitionError(err)
	}
	if comp.OwnerID != ownerID {
		return apperr.New(apperr.CodeCompetitionForbidden, "只有比赛拥有者可以移除成员")
	}
	if userID == ownerID {
		return apperr.New(apperr.CodeInvalidArgument, "不能移除自己")
	}
	if err = s.store.RemoveCompetitionMember(ctx, competitionID, ownerID, userID); err != nil {
		return mapCompetitionError(err)
	}
	return nil
}

// List 查询当前用户可见的比赛。
func (s *Competition) List(ctx context.Context, userID string) ([]database.CompetitionSummary, error) {
	list, err := s.store.ListCompetitionsForUser(ctx, userID)
	if err != nil {
		return nil, apperr.Errorf(apperr.CodeInternal, "查询比赛失败: %v", err)
	}
	return list, nil
}

// Detail 查询比赛详情；owner 额外获得待审批申请。
func (s *Competition) Detail(ctx context.Context, userID, competitionID string) (*database.CompetitionSummary, []database.CompetitionMember, []database.CompetitionMember, error) {
	summary, members, pending, err := s.store.GetCompetitionDetail(ctx, competitionID, userID)
	if err != nil {
		return nil, nil, nil, mapCompetitionError(err)
	}
	return summary, members, pending, nil
}

// Leaderboard 查询比赛排行榜；仅拥有者可见且比赛未结束。
func (s *Competition) Leaderboard(ctx context.Context, ownerID, competitionID string, start, end time.Time) ([]database.CompetitionLeaderboardEntry, error) {
	comp, err := s.store.GetActiveCompetition(ctx, competitionID)
	if err != nil {
		return nil, mapCompetitionError(err)
	}
	if comp.OwnerID != ownerID {
		return nil, apperr.New(apperr.CodeCompetitionForbidden, "只有比赛拥有者可以查看排行榜")
	}
	entries, err := s.store.CompetitionLeaderboard(ctx, competitionID, start, end)
	if err != nil {
		return nil, apperr.Errorf(apperr.CodeInternal, "查询排行榜失败: %v", err)
	}
	return entries, nil
}

// RequireActiveMember 校验用户是未结束比赛的有效成员，供建房与进房使用。
func (s *Competition) RequireActiveMember(ctx context.Context, competitionID, userID string) error {
	if strings.TrimSpace(competitionID) == "" {
		return nil
	}
	ok, err := s.store.IsActiveCompetitionMember(ctx, competitionID, userID)
	if err != nil {
		return apperr.Errorf(apperr.CodeInternal, "校验比赛成员失败: %v", err)
	}
	if !ok {
		return apperr.New(apperr.CodeCompetitionMemberRequired, "尚未加入该房间所属的比赛")
	}
	return nil
}

// ClampQueryWindow 把查询时间限制在最近 30 天内，返回实际生效的起止时间。
func ClampQueryWindow(startMs, endMs int64, now time.Time) (time.Time, time.Time, error) {
	end := now
	if endMs > 0 {
		end = time.UnixMilli(endMs)
	}
	if end.After(now) {
		end = now
	}
	earliest := end.Add(-CompetitionQueryWindow)
	start := earliest
	if startMs > 0 {
		start = time.UnixMilli(startMs)
	}
	if start.Before(earliest) {
		start = earliest
	}
	if !start.Before(end) {
		return time.Time{}, time.Time{}, apperr.New(apperr.CodeInvalidArgument, "时间范围无效")
	}
	return start, end, nil
}

func randomCompetitionID() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(competitionIDSpan))
	if err != nil {
		return "", err
	}
	value := int64(competitionIDMin) + n.Int64()
	digits := make([]byte, competitionIDDigits)
	for i := competitionIDDigits - 1; i >= 0; i-- {
		digits[i] = byte('0' + value%10)
		value /= 10
	}
	return string(digits), nil
}

func mapCompetitionError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, database.ErrCompetitionNotFound):
		return apperr.New(apperr.CodeCompetitionNotFound, "比赛不存在或已结束")
	case errors.Is(err, database.ErrCompetitionForbidden):
		return apperr.New(apperr.CodeCompetitionForbidden, "没有权限执行该操作")
	case errors.Is(err, database.ErrCompetitionMemberNotFound):
		return apperr.New(apperr.CodeCompetitionMemberRequired, "该用户不是比赛成员")
	case errors.Is(err, database.ErrCompetitionNotPending):
		return apperr.New(apperr.CodeInvalidArgument, "该申请已被处理")
	default:
		return apperr.Errorf(apperr.CodeInternal, "比赛操作失败: %v", err)
	}
}
