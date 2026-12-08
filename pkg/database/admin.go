package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// AdminRoundFilter 是管理端牌局列表的筛选条件；空值表示不筛选。
type AdminRoundFilter struct {
	UserID   string
	RoomID   string
	GameMode string
	Reason   string
	From     time.Time
	To       time.Time
	Page     int
	PageSize int
}

// AdminRoundSummary 是管理端牌局列表项，一行代表一局。
type AdminRoundSummary struct {
	RoundID       string        `json:"round_id"`
	RoomID        string        `json:"room_id"`
	CompetitionID string        `json:"competition_id"`
	GameMode      string        `json:"game_mode"`
	RoundNo       int           `json:"round_no"`
	RoundsTotal   int           `json:"rounds_total"`
	Reason        string        `json:"reason"`
	WinnerSeat    int           `json:"winner_seat"`
	FinalRound    bool          `json:"final_round"`
	FinishedAt    time.Time     `json:"finished_at"`
	PlayerCount   int           `json:"player_count"`
	ActionCount   int           `json:"action_count"`
	Players       []RoundPlayer `json:"players"`
}

// AdminRoundDetail 是管理端单局详情，不限制查询者是否为参与者。
type AdminRoundDetail struct {
	RoundRecord
	Players []RoundPlayer `json:"players"`
	Actions []RoundAction `json:"actions"`
}

// SearchUsersPage 按 user_id / openid / device_id 精确匹配或昵称模糊匹配并分页。
// 关键字为空时按最近登录时间返回。
func (s *Store) SearchUsersPage(ctx context.Context, keyword string, page, pageSize int) ([]User, int, error) {
	page, pageSize = normalizePage(page, pageSize)
	keyword = strings.TrimSpace(keyword)
	pattern := "%" + escapeLike(keyword) + "%"

	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM daer_users
		WHERE $1 = '' OR user_id::text = $1 OR openid = $1 OR device_id = $1
			OR nickname ILIKE $2 ESCAPE '\'`, keyword, pattern).Scan(&total); err != nil {
		return nil, 0, err
	}

	rows, err := s.db.QueryContext(ctx, `SELECT `+userColumns+`
		FROM daer_users
		WHERE $1 = '' OR user_id::text = $1 OR openid = $1 OR device_id = $1
			OR nickname ILIKE $2 ESCAPE '\'
		ORDER BY last_login_at DESC
		LIMIT $3 OFFSET $4`, keyword, pattern, pageSize, (page-1)*pageSize)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	users := make([]User, 0, pageSize)
	for rows.Next() {
		u, scanErr := scanUser(rows)
		if scanErr != nil {
			return nil, 0, scanErr
		}
		users = append(users, u)
	}
	return users, total, rows.Err()
}

// ListAdminRoundsPage 按结束时间倒序分页查询牌局，一行代表一局。
func (s *Store) ListAdminRoundsPage(ctx context.Context, filter AdminRoundFilter) ([]AdminRoundSummary, int, error) {
	page, pageSize := normalizePage(filter.Page, filter.PageSize)
	where, args := roundWhere(filter)

	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM daer_rounds r WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	queryArgs := append(append([]interface{}{}, args...), pageSize, (page-1)*pageSize)
	rows, err := s.db.QueryContext(ctx, `SELECT r.round_id, r.room_id, r.competition_id, r.game_mode,
			r.round_no, r.rounds_total, r.reason, r.winner_seat, r.final_round, r.finished_at,
			r.actions_count,
			(SELECT count(*) FROM daer_round_players p
				WHERE p.round_id = r.round_id AND p.finished_at = r.finished_at)
		FROM daer_rounds r
		WHERE `+where+`
		ORDER BY r.finished_at DESC, r.round_id DESC
		LIMIT $`+fmt.Sprint(len(queryArgs)-1)+` OFFSET $`+fmt.Sprint(len(queryArgs)), queryArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	rounds := make([]AdminRoundSummary, 0, pageSize)
	roundIDs := make([]string, 0, pageSize)
	for rows.Next() {
		var item AdminRoundSummary
		var finishedAt sql.NullTime
		if err = rows.Scan(&item.RoundID, &item.RoomID, &item.CompetitionID, &item.GameMode,
			&item.RoundNo, &item.RoundsTotal, &item.Reason, &item.WinnerSeat, &item.FinalRound,
			&finishedAt, &item.ActionCount, &item.PlayerCount); err != nil {
			return nil, 0, err
		}
		if finishedAt.Valid {
			item.FinishedAt = finishedAt.Time
		}
		item.Players = []RoundPlayer{}
		rounds = append(rounds, item)
		roundIDs = append(roundIDs, item.RoundID)
	}
	if err = rows.Err(); err != nil {
		return nil, 0, err
	}
	if len(roundIDs) == 0 {
		return rounds, total, nil
	}

	players, err := s.roundPlayersForRounds(ctx, roundIDs)
	if err != nil {
		return nil, 0, err
	}
	for i := range rounds {
		if items, ok := players[rounds[i].RoundID]; ok {
			rounds[i].Players = items
		}
	}
	return rounds, total, nil
}

func roundWhere(filter AdminRoundFilter) (string, []interface{}) {
	where := []string{"TRUE"}
	args := make([]interface{}, 0, 8)
	if filter.RoomID != "" {
		args = append(args, filter.RoomID)
		where = append(where, fmt.Sprintf("r.room_id = $%d", len(args)))
	}
	if filter.UserID != "" {
		args = append(args, filter.UserID)
		where = append(where, fmt.Sprintf(`EXISTS (
			SELECT 1 FROM daer_round_players p
			WHERE p.round_id = r.round_id AND p.finished_at = r.finished_at AND p.user_id = $%d
		)`, len(args)))
	}
	if filter.GameMode != "" {
		args = append(args, filter.GameMode)
		where = append(where, fmt.Sprintf("r.game_mode = $%d", len(args)))
	}
	if filter.Reason != "" {
		args = append(args, filter.Reason)
		where = append(where, fmt.Sprintf("r.reason = $%d", len(args)))
	}
	if !filter.From.IsZero() {
		args = append(args, filter.From)
		where = append(where, fmt.Sprintf("r.finished_at >= $%d", len(args)))
	}
	if !filter.To.IsZero() {
		args = append(args, filter.To)
		where = append(where, fmt.Sprintf("r.finished_at < $%d", len(args)))
	}
	return strings.Join(where, " AND "), args
}

// roundPlayersForRounds 一次查出当前页所有局的玩家，避免逐行查询。
func (s *Store) roundPlayersForRounds(ctx context.Context, roundIDs []string) (map[string][]RoundPlayer, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT p.round_id, p.seat, p.user_id, COALESCE(u.nickname, ''),
		p.delta, p.match_total, p.is_winner
		FROM daer_round_players p
		LEFT JOIN daer_users u ON u.user_id = p.user_id
		WHERE p.round_id = ANY($1)
		ORDER BY p.round_id, p.seat`, roundIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	result := make(map[string][]RoundPlayer, len(roundIDs))
	for rows.Next() {
		var roundID string
		var player RoundPlayer
		if err = rows.Scan(&roundID, &player.Seat, &player.UserID, &player.Nickname,
			&player.Delta, &player.MatchTotal, &player.IsWinner); err != nil {
			return nil, err
		}
		result[roundID] = append(result[roundID], player)
	}
	return result, rows.Err()
}

// GetAdminRound 查询任意一局详情，不校验查询者是否为参与者。
func (s *Store) GetAdminRound(ctx context.Context, roundID string) (*AdminRoundDetail, error) {
	var detail AdminRoundDetail
	err := s.db.QueryRowContext(ctx, `SELECT round_id, room_id, competition_id, game_mode,
			round_no, rounds_total, dealer_seat, reason, winner_seat, discarder_seat,
			hu_shu, special, bao_type, final_round, started_at, finished_at
		FROM daer_rounds WHERE round_id = $1`, roundID).Scan(
		&detail.RoundID, &detail.RoomID, &detail.CompetitionID, &detail.GameMode,
		&detail.RoundNo, &detail.RoundsTotal, &detail.DealerSeat, &detail.Reason,
		&detail.WinnerSeat, &detail.DiscarderSeat, &detail.HuShu, &detail.Special,
		&detail.BaoType, &detail.FinalRound, &detail.StartedAt, &detail.FinishedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}

	players, err := s.roundPlayers(ctx, roundID, detail.FinishedAt)
	if err != nil {
		return nil, err
	}
	actions, err := s.roundActions(ctx, roundID, detail.FinishedAt)
	if err != nil {
		return nil, err
	}
	detail.Players = players
	detail.Actions = actions
	return &detail, nil
}

// escapeLike 转义 ILIKE 通配符，避免用户输入被当作模式。
func escapeLike(value string) string {
	replacer := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return replacer.Replace(value)
}
