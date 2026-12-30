package database

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// AdminSessionFilter 是管理后台场查询条件；时间按场结束时间过滤。
type AdminSessionFilter struct {
	UserID    string
	RoomID    string
	GameMode  string
	EndReason string
	From      time.Time
	To        time.Time
	Page      int
	PageSize  int
}

// AdminSessionPlayer 是管理后台展示的场参与者战绩。
type AdminSessionPlayer struct {
	Seat       int    `json:"seat"`
	UserID     string `json:"user_id"`
	Nickname   string `json:"nickname"`
	TotalDelta int    `json:"total_delta"`
	Rank       int    `json:"rank"`
}

// AdminSessionSummary 是管理后台场列表中的一场摘要。
type AdminSessionSummary struct {
	SessionID       string               `json:"session_id"`
	RoomID          string               `json:"room_id"`
	CompetitionID   string               `json:"competition_id"`
	GameMode        string               `json:"game_mode"`
	RoundsTotal     int                  `json:"rounds_total"`
	CompletedRounds int                  `json:"completed_rounds"`
	Aborted         bool                 `json:"aborted"`
	EndReason       string               `json:"end_reason"`
	StartedAt       time.Time            `json:"started_at"`
	FinishedAt      time.Time            `json:"finished_at"`
	PlayerCount     int                  `json:"player_count"`
	Players         []AdminSessionPlayer `json:"players"`
}

// AdminSessionRound 是场详情中的一局摘要；点击可按 round_id 查看单局详情。
type AdminSessionRound struct {
	RoundID    string    `json:"round_id"`
	RoundNo    int       `json:"round_no"`
	Reason     string    `json:"reason"`
	WinnerSeat int       `json:"winner_seat"`
	FinalRound bool      `json:"final_round"`
	FinishedAt time.Time `json:"finished_at"`
}

// AdminSessionDetail 是管理后台单场详情。
type AdminSessionDetail struct {
	AdminSessionSummary
	Rounds []AdminSessionRound `json:"rounds"`
}

// ListAdminSessionsPage 分页查询场记录，按结束时间倒序。
func (s *Store) ListAdminSessionsPage(ctx context.Context, filter AdminSessionFilter) ([]AdminSessionSummary, int, error) {
	page, pageSize := normalizePage(filter.Page, filter.PageSize)
	where := []string{"1=1"}
	args := []interface{}{}
	if filter.UserID != "" {
		args = append(args, filter.UserID)
		where = append(where, `EXISTS (
			SELECT 1 FROM daer_session_players x WHERE x.session_id = s.session_id AND x.user_id = ?
		)`)
	}
	if filter.RoomID != "" {
		args = append(args, filter.RoomID)
		where = append(where, "s.room_id = ?")
	}
	if filter.GameMode != "" {
		args = append(args, filter.GameMode)
		where = append(where, "s.game_mode = ?")
	}
	if filter.EndReason != "" {
		args = append(args, filter.EndReason)
		where = append(where, "s.end_reason = ?")
	}
	if !filter.From.IsZero() {
		args = append(args, filter.From)
		where = append(where, "s.finished_at >= ?")
	}
	if !filter.To.IsZero() {
		args = append(args, filter.To)
		where = append(where, "s.finished_at <= ?")
	}
	clause := " WHERE " + strings.Join(where, " AND ")

	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM daer_sessions s`+clause, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	args = append(args, pageSize, (page-1)*pageSize)
	rows, err := s.db.QueryContext(ctx, `SELECT s.session_id, s.room_id, s.competition_id, s.game_mode,
			s.rounds_total, s.completed_rounds, s.aborted, s.end_reason, s.started_at, s.finished_at,
			(SELECT COUNT(*) FROM daer_session_players x WHERE x.session_id = s.session_id)
		FROM daer_sessions s`+clause+`
		ORDER BY s.finished_at DESC, s.session_id DESC
		LIMIT ? OFFSET ?`, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var items []AdminSessionSummary
	for rows.Next() {
		var item AdminSessionSummary
		if err = rows.Scan(&item.SessionID, &item.RoomID, &item.CompetitionID, &item.GameMode,
			&item.RoundsTotal, &item.CompletedRounds, &item.Aborted, &item.EndReason,
			&item.StartedAt, &item.FinishedAt, &item.PlayerCount); err != nil {
			return nil, 0, err
		}
		players, err := s.sessionPlayers(ctx, item.SessionID)
		if err != nil {
			return nil, 0, err
		}
		item.Players = players
		items = append(items, item)
	}
	return items, total, rows.Err()
}

// GetAdminSession 查询单场详情（不需要参与者身份，供管理后台使用）。
func (s *Store) GetAdminSession(ctx context.Context, sessionID string) (*AdminSessionDetail, error) {
	var detail AdminSessionDetail
	err := s.db.QueryRowContext(ctx, `SELECT session_id, room_id, competition_id, game_mode,
			rounds_total, completed_rounds, aborted, end_reason, started_at, finished_at
		FROM daer_sessions WHERE session_id = ?`, sessionID).Scan(
		&detail.SessionID, &detail.RoomID, &detail.CompetitionID, &detail.GameMode,
		&detail.RoundsTotal, &detail.CompletedRounds, &detail.Aborted, &detail.EndReason,
		&detail.StartedAt, &detail.FinishedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if detail.Players, err = s.sessionPlayers(ctx, sessionID); err != nil {
		return nil, err
	}
	detail.PlayerCount = len(detail.Players)

	rows, err := s.db.QueryContext(ctx, `SELECT round_id, round_no, reason, winner_seat, final_round, finished_at
		FROM daer_rounds WHERE session_id = ? ORDER BY round_no`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var item AdminSessionRound
		if err = rows.Scan(&item.RoundID, &item.RoundNo, &item.Reason, &item.WinnerSeat, &item.FinalRound, &item.FinishedAt); err != nil {
			return nil, err
		}
		detail.Rounds = append(detail.Rounds, item)
	}
	return &detail, rows.Err()
}

// sessionPlayers 返回一场的全部玩家战绩，按名次与座位排序。
func (s *Store) sessionPlayers(ctx context.Context, sessionID string) ([]AdminSessionPlayer, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT p.seat, p.user_id, COALESCE(u.nickname, ''), p.total_delta, p.rank_no
		FROM daer_session_players p
		LEFT JOIN daer_users u ON u.user_id = p.user_id
		WHERE p.session_id = ?
		ORDER BY p.rank_no, p.seat`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var players []AdminSessionPlayer
	for rows.Next() {
		var p AdminSessionPlayer
		if err = rows.Scan(&p.Seat, &p.UserID, &p.Nickname, &p.TotalDelta, &p.Rank); err != nil {
			return nil, err
		}
		players = append(players, p)
	}
	return players, rows.Err()
}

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
	// Settles 是解析后的结算明细，历史牌局为空数组。
	Settles []RoundSettle `json:"settles"`
}

// SearchUsersPage 按 user_id / openid / device_id 精确匹配或昵称模糊匹配并分页。
// 关键字为空时按最近登录时间返回。
func (s *Store) SearchUsersPage(ctx context.Context, keyword string, page, pageSize int) ([]User, int, error) {
	page, pageSize = normalizePage(page, pageSize)
	keyword = strings.TrimSpace(keyword)
	pattern := "%" + escapeLike(keyword) + "%"

	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM daer_users
		WHERE is_bot = 0 AND (? = '' OR CAST(user_id AS CHAR) = ? OR openid = ? OR device_id = ?
			OR nickname LIKE ?)`, keyword, keyword, keyword, keyword, pattern).Scan(&total); err != nil {
		return nil, 0, err
	}

	rows, err := s.db.QueryContext(ctx, `SELECT `+userColumns+`
		FROM daer_users
		WHERE is_bot = 0 AND (? = '' OR CAST(user_id AS CHAR) = ? OR openid = ? OR device_id = ?
			OR nickname LIKE ?)
		ORDER BY last_login_at DESC
		LIMIT ? OFFSET ?`, keyword, keyword, keyword, keyword, pattern, pageSize, (page-1)*pageSize)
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
			(SELECT COUNT(*) FROM daer_round_players p
				WHERE p.round_id = r.round_id AND p.finished_at = r.finished_at)
		FROM daer_rounds r
		WHERE `+where+`
		ORDER BY r.finished_at DESC, r.round_id DESC
		LIMIT ? OFFSET ?`, queryArgs...)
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
	where := []string{"1=1"}
	args := make([]interface{}, 0, 8)
	if filter.RoomID != "" {
		args = append(args, filter.RoomID)
		where = append(where, "r.room_id = ?")
	}
	if filter.UserID != "" {
		args = append(args, filter.UserID)
		where = append(where, `EXISTS (
			SELECT 1 FROM daer_round_players p
			WHERE p.round_id = r.round_id AND p.finished_at = r.finished_at AND p.user_id = ?
		)`)
	}
	if filter.GameMode != "" {
		args = append(args, filter.GameMode)
		where = append(where, "r.game_mode = ?")
	}
	if filter.Reason != "" {
		args = append(args, filter.Reason)
		where = append(where, "r.reason = ?")
	}
	if !filter.From.IsZero() {
		args = append(args, filter.From)
		where = append(where, "r.finished_at >= ?")
	}
	if !filter.To.IsZero() {
		args = append(args, filter.To)
		where = append(where, "r.finished_at < ?")
	}
	return strings.Join(where, " AND "), args
}

// roundPlayersForRounds 一次查出当前页所有局的玩家，避免逐行查询。
func (s *Store) roundPlayersForRounds(ctx context.Context, roundIDs []string) (map[string][]RoundPlayer, error) {
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(roundIDs)), ",")
	args := make([]interface{}, len(roundIDs))
	for i, id := range roundIDs {
		args[i] = id
	}
	rows, err := s.db.QueryContext(ctx, `SELECT p.round_id, p.seat, p.user_id, COALESCE(u.nickname, ''),
		p.delta, p.match_total, p.is_winner
		FROM daer_round_players p
		LEFT JOIN daer_users u ON u.user_id = p.user_id
		WHERE p.round_id IN (`+placeholders+`)
		ORDER BY p.round_id, p.seat`, args...)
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
	var settleJSON, rulesJSON sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT round_id, room_id, competition_id, game_mode,
			round_no, rounds_total, dealer_seat, reason, winner_seat, discarder_seat,
			hu_shu, special, bao_type, final_round, started_at, finished_at, settle_json, rules_json
		FROM daer_rounds WHERE round_id = ?`, roundID).Scan(
		&detail.RoundID, &detail.RoomID, &detail.CompetitionID, &detail.GameMode,
		&detail.RoundNo, &detail.RoundsTotal, &detail.DealerSeat, &detail.Reason,
		&detail.WinnerSeat, &detail.DiscarderSeat, &detail.HuShu, &detail.Special,
		&detail.BaoType, &detail.FinalRound, &detail.StartedAt, &detail.FinishedAt, &settleJSON, &rulesJSON)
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
	detail.Settles = []RoundSettle{}
	if settleJSON.Valid && strings.TrimSpace(settleJSON.String) != "" {
		if err = json.Unmarshal([]byte(settleJSON.String), &detail.Settles); err != nil {
			// 明细解析失败不影响基础牌局信息展示。
			detail.Settles = []RoundSettle{}
		}
	}
	// 房间设置解析失败同样降级为空，不在详情页报错。
	if rulesJSON.Valid && strings.TrimSpace(rulesJSON.String) != "" {
		var rules RoundRules
		if err = json.Unmarshal([]byte(rulesJSON.String), &rules); err == nil {
			detail.Rules = &rules
		}
	}
	return &detail, nil
}

// escapeLike 转义 LIKE 通配符，避免用户输入被当作模式。
// MySQL 默认以反斜杠为转义符，这里同步转义反斜杠自身。
func escapeLike(value string) string {
	replacer := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return replacer.Replace(value)
}
