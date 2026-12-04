package service

import (
	"context"
	"time"

	"github.com/muque777777/daer_code/pkg/database"
)

// 历史查询相关的领域类型与错误别名，避免 rpc 直接依赖 pkg/database。
type (
	RoundSummary = database.RoundSummary
	RoundDetail  = database.RoundDetail
)

var (
	// ErrInvalidCursor 表示分页游标非法。
	ErrInvalidCursor = database.ErrInvalidCursor
	// ErrRoundNotFound 表示牌局记录不存在或当前用户不可见。
	ErrRoundNotFound = database.ErrNotFound
)

// History 提供牌局历史查询能力。
type History struct {
	store *database.Store
}

func NewHistory(store *database.Store) *History {
	return &History{store: store}
}

// ListByUser 分页查询用户参与过的牌局。
func (h *History) ListByUser(ctx context.Context, userID string, limit int, cursor string, start, end time.Time, competitionID string) ([]RoundSummary, string, error) {
	return h.store.ListByUser(ctx, userID, limit, cursor, database.HistoryFilter{
		Start:         start,
		End:           end,
		CompetitionID: competitionID,
	})
}

// GetRound 查询单局详情；仅该局参与者可见。
func (h *History) GetRound(ctx context.Context, roundID, userID string) (*RoundDetail, error) {
	return h.store.GetRound(ctx, roundID, userID)
}
