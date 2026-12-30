package database

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// ErrNotFound 表示牌局不存在或当前用户不是该局参与者。
var ErrNotFound = errors.New("round not found")

// ErrInvalidCursor 表示翻页游标无效。
var ErrInvalidCursor = errors.New("invalid cursor")

// RoundRecord 是一局牌的结算主体。
type RoundRecord struct {
	RoundID       string    `json:"round_id"`
	RoomID        string    `json:"room_id"`
	SessionID     string    `json:"session_id"`
	CompetitionID string    `json:"competition_id"`
	GameMode      string    `json:"game_mode"`
	RoundNo       int       `json:"round_no"`
	RoundsTotal   int       `json:"rounds_total"`
	DealerSeat    int       `json:"dealer_seat"`
	Reason        string    `json:"reason"`
	WinnerSeat    int       `json:"winner_seat"`
	DiscarderSeat int       `json:"discarder_seat"`
	HuShu         int       `json:"hu_shu"`
	Special       string    `json:"special"`
	BaoType       string    `json:"bao_type"`
	FinalRound    bool      `json:"final_round"`
	StartedAt     time.Time `json:"started_at"`
	FinishedAt    time.Time `json:"finished_at"`
	// SettleJSON 是本局结算明细的 JSON 文本，仅由房间层写入，管理端解析后展示。
	SettleJSON string `json:"-"`
	// Rules 是本局开始时的房间设置快照，历史牌局可能为空。
	Rules *RoundRules `json:"rules,omitempty"`
}

// RoundRules 是牌局开始时的房间设置快照，供管理端还原当时的规则。
type RoundRules struct {
	GameMode       string `json:"game_mode"`
	Rounds         int    `json:"rounds"`
	Region         int    `json:"region"`
	MaxPlayers     int    `json:"max_players"`
	BaseMode       int    `json:"base_mode"`
	BaseScore      int    `json:"base_score"`
	Cap            int    `json:"cap"`
	QiaLuan        int    `json:"qia_luan"`
	SelfDrawDouble bool   `json:"self_draw_double"`
	DiscardPayAll  bool   `json:"discard_pay_all"`
	BottomReveal   int    `json:"bottom_reveal"`
	SpecialPlays   []int  `json:"special_plays"`
}

// RoundSettle 是一条结算明细：血战每胡一条，黄庄查叫一条。
type RoundSettle struct {
	Seq           int              `json:"seq"`
	Reason        string           `json:"reason"`
	WinType       string           `json:"win_type"`
	WinnerSeat    int              `json:"winner_seat"`
	DiscarderSeat int              `json:"discarder_seat"`
	DealerSeat    int              `json:"dealer_seat"`
	HuShu         int              `json:"hu_shu"`
	Tier          string           `json:"tier"`
	QiaHu         bool             `json:"qia_hu"`
	LuanHu        bool             `json:"luan_hu"`
	RedCount      int              `json:"red_count"`
	Special       string           `json:"special"`
	BaoType       string           `json:"bao_type"`
	Fan           int              `json:"fan"`
	Base          int              `json:"base"`
	Cap           int              `json:"cap"`
	Points        int              `json:"points"`
	DiscardPayAll bool             `json:"discard_pay_all"`
	FanDetails    []RoundFanItem   `json:"fan_details"`
	HuDetails     []RoundHuItem    `json:"hu_details"`
	ReadyDetails  []RoundReadyItem `json:"ready_details,omitempty"`
	Patterns      []string         `json:"patterns"`
	Deltas        []int            `json:"deltas"`
	TingSeats     []int            `json:"ting_seats,omitempty"`
	BaoSeats      []int            `json:"bao_seats,omitempty"`
}

// RoundFanItem 是名堂与对应番数，用于展示算分过程。
type RoundFanItem struct {
	Pattern string `json:"pattern"`
	Fan     int    `json:"fan"`
}

// RoundHuItem 是最终拆牌中一列的胡息明细，Cards 为卡片 JSON 文本。
type RoundHuItem struct {
	Kind  string `json:"kind"`
	Cards string `json:"cards"`
	Hu    int    `json:"hu"`
}

// RoundReadyItem 是查叫中一个座位的最佳听口明细。
type RoundReadyItem struct {
	Seat       int            `json:"seat"`
	Out        bool           `json:"out"`
	Ting       bool           `json:"ting"`
	WinCard    string         `json:"win_card"`
	HuShu      int            `json:"hu_shu"`
	Fan        int            `json:"fan"`
	Points     int            `json:"points"`
	Delta      int            `json:"delta"`
	Patterns   []string       `json:"patterns"`
	FanDetails []RoundFanItem `json:"fan_details"`
	HuDetails  []RoundHuItem  `json:"hu_details"`
}

// RoundPlayer 是一局牌中单个玩家的得分；MatchTotal 为截至本局的场累计净得分。
type RoundPlayer struct {
	Seat       int    `json:"seat"`
	UserID     string `json:"user_id"`
	Nickname   string `json:"nickname"`
	AvatarURL  string `json:"avatar_url"`
	Delta      int    `json:"delta"`
	MatchTotal int    `json:"match_total"`
	IsWinner   bool   `json:"is_winner"`
}

// RoundAction 是一条行牌记录，CardsJSON 为 [{"suit":1,"rank":2}] 形式的 JSON 文本。
type RoundAction struct {
	Seq        int    `json:"seq"`
	Type       string `json:"type"`
	Seat       int    `json:"seat"`
	SourceSeat int    `json:"source_seat"`
	CardsJSON  string `json:"cards"`
	Detail     string `json:"detail"`
}

// RoundSummary 是历史列表中的一局摘要；RoundNo/RoundsTotal 描述该局在所属场内的进度。
type RoundSummary struct {
	RoundID       string
	RoomID        string
	CompetitionID string
	GameMode      string
	RoundNo       int
	RoundsTotal   int
	Reason        string
	WinnerSeat    int
	MySeat        int
	MyDelta       int
	MyMatchTot    int
	FinalRound    bool
	FinishedAt    time.Time
}

// RoundDetail 是单局完整详情。
type RoundDetail struct {
	RoundSummary
	DealerSeat int
	HuShu      int
	Special    string
	BaoType    string
	StartedAt  time.Time
	Players    []RoundPlayer
	Actions    []RoundAction
}

// SessionRecord 是一场牌的整体汇总；场 = 房间内从第 1 局打满设定局数的一段连续牌局。
type SessionRecord struct {
	SessionID       string    `json:"session_id"`
	RoomID          string    `json:"room_id"`
	CompetitionID   string    `json:"competition_id"`
	GameMode        string    `json:"game_mode"`
	RoundsTotal     int       `json:"rounds_total"`
	CompletedRounds int       `json:"completed_rounds"`
	Aborted         bool      `json:"aborted"`
	EndReason       string    `json:"end_reason"`
	StartedAt       time.Time `json:"started_at"`
	FinishedAt      time.Time `json:"finished_at"`
}

// SessionPlayer 是一场牌中单个玩家的总战绩。
type SessionPlayer struct {
	Seat       int    `json:"seat"`
	UserID     string `json:"user_id"`
	Nickname   string `json:"nickname"`
	AvatarURL  string `json:"avatar_url"`
	TotalDelta int    `json:"total_delta"`
	Rank       int    `json:"rank"`
}

// SessionSummary 是场历史列表中的一场摘要，含查看者本人的战绩。
type SessionSummary struct {
	SessionID       string
	RoomID          string
	CompetitionID   string
	GameMode        string
	RoundsTotal     int
	CompletedRounds int
	Aborted         bool
	EndReason       string
	MySeat          int
	MyTotal         int
	Rank            int
	StartedAt       time.Time
	FinishedAt      time.Time
}

// SessionDetail 是单场完整详情：场汇总、参与者与所属各局摘要。
type SessionDetail struct {
	SessionSummary
	Players []SessionPlayer
	Rounds  []RoundSummary
}

// Store 提供牌局历史读写。
type Store struct {
	db        *sql.DB
	retention HistoryRetention

	partitionMu    sync.Mutex
	partitionReady map[string]bool
}

func New(db *sql.DB) *Store {
	return &Store{
		db:             db,
		retention:      DefaultHistoryRetention(),
		partitionReady: make(map[string]bool),
	}
}

// historyInsertBatchSize 控制单条 INSERT 携带的最大行数，
// 在减少往返次数的同时避免超过 MySQL 的占位符上限（65535）。
const historyInsertBatchSize = 200

// SaveRound 保存一局结算与全部行牌记录；重复保存同一 round_id 时保持幂等。
// 玩家与行牌记录按批次合并为多行 INSERT，全部在同一事务内完成。
func (s *Store) SaveRound(ctx context.Context, rec RoundRecord, players []RoundPlayer, actions []RoundAction) error {
	if rec.RoundID == "" {
		return errors.New("empty round id")
	}
	blob, actionCount, err := EncodeActions(actions)
	if err != nil {
		return err
	}
	if err = s.ensurePartitionsForTime(ctx, rec.FinishedAt); err != nil {
		return fmt.Errorf("ensure history partitions: %w", err)
	}
	// 房间设置快照随局落库；历史牌局或旧调用方未提供时写入 NULL。
	rulesJSON := ""
	if rec.Rules != nil {
		encoded, marshalErr := json.Marshal(rec.Rules)
		if marshalErr != nil {
			return fmt.Errorf("encode round rules: %w", marshalErr)
		}
		rulesJSON = string(encoded)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	result, err := tx.ExecContext(ctx, `INSERT INTO daer_rounds (
		round_id, room_id, session_id, competition_id, game_mode, round_no, rounds_total, dealer_seat, reason,
		winner_seat, discarder_seat, hu_shu, special, bao_type, final_round, started_at, finished_at,
		actions_count, settle_json, rules_json
	) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
	ON DUPLICATE KEY UPDATE round_id = round_id`,
		rec.RoundID, rec.RoomID, rec.SessionID, rec.CompetitionID, rec.GameMode, rec.RoundNo, rec.RoundsTotal, rec.DealerSeat, rec.Reason,
		rec.WinnerSeat, rec.DiscarderSeat, rec.HuShu, rec.Special, rec.BaoType, rec.FinalRound,
		rec.StartedAt, rec.FinishedAt, actionCount, nullIfEmpty(rec.SettleJSON), nullIfEmpty(rulesJSON))
	if err != nil {
		return err
	}
	if affected, err := result.RowsAffected(); err != nil {
		return err
	} else if affected == 0 {
		return tx.Commit()
	}

	if err = insertRoundPlayers(ctx, tx, rec.RoundID, rec.FinishedAt, players); err != nil {
		return err
	}
	if len(blob) > 0 {
		if _, err = tx.ExecContext(ctx, `INSERT INTO daer_round_actions
			(round_id, finished_at, actions_blob) VALUES (?, ?, ?)
			ON DUPLICATE KEY UPDATE round_id = round_id`,
			rec.RoundID, rec.FinishedAt, blob); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// nullIfEmpty 把空串转成 NULL，避免可选大文本列写入空字符串。
func nullIfEmpty(value string) interface{} {
	if value == "" {
		return nil
	}
	return value
}

// SaveSession 保存一场牌的汇总与玩家战绩；重复保存同一 session_id 时保持幂等。
func (s *Store) SaveSession(ctx context.Context, rec SessionRecord, players []SessionPlayer) error {
	if rec.SessionID == "" {
		return errors.New("empty session id")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	result, err := tx.ExecContext(ctx, `INSERT INTO daer_sessions (
		session_id, room_id, competition_id, game_mode, rounds_total, completed_rounds,
		aborted, end_reason, started_at, finished_at
	) VALUES (?,?,?,?,?,?,?,?,?,?)
	ON DUPLICATE KEY UPDATE session_id = session_id`,
		rec.SessionID, rec.RoomID, rec.CompetitionID, rec.GameMode, rec.RoundsTotal, rec.CompletedRounds,
		rec.Aborted, rec.EndReason, rec.StartedAt, rec.FinishedAt)
	if err != nil {
		return err
	}
	if affected, err := result.RowsAffected(); err != nil {
		return err
	} else if affected == 0 {
		return tx.Commit()
	}

	for start := 0; start < len(players); start += historyInsertBatchSize {
		end := start + historyInsertBatchSize
		if end > len(players) {
			end = len(players)
		}
		batch := players[start:end]
		values := make([]string, 0, len(batch))
		args := make([]interface{}, 0, len(batch)*5)
		for _, p := range batch {
			values = append(values, "(?,?,?,?,?)")
			args = append(args, rec.SessionID, p.Seat, p.UserID, p.TotalDelta, p.Rank)
		}
		query := `INSERT INTO daer_session_players (
			session_id, seat, user_id, total_delta, rank_no
		) VALUES ` + strings.Join(values, ",") + `
		ON DUPLICATE KEY UPDATE session_id = session_id`
		if _, err = tx.ExecContext(ctx, query, args...); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// insertRoundPlayers 按批次写入玩家得分。
func insertRoundPlayers(ctx context.Context, tx *sql.Tx, roundID string, finishedAt time.Time, players []RoundPlayer) error {
	for start := 0; start < len(players); start += historyInsertBatchSize {
		end := start + historyInsertBatchSize
		if end > len(players) {
			end = len(players)
		}
		batch := players[start:end]
		values := make([]string, 0, len(batch))
		args := make([]interface{}, 0, len(batch)*7)
		for _, p := range batch {
			values = append(values, "(?,?,?,?,?,?,?)")
			args = append(args, roundID, p.Seat, p.UserID, p.Delta, p.MatchTotal, p.IsWinner, finishedAt)
		}
		query := `INSERT INTO daer_round_players (
			round_id, seat, user_id, delta, match_total, is_winner, finished_at
		) VALUES ` + strings.Join(values, ",") + `
		ON DUPLICATE KEY UPDATE round_id = round_id`
		if _, err := tx.ExecContext(ctx, query, args...); err != nil {
			return err
		}
	}
	return nil
}

const roundSummaryColumns = `r.round_id, r.room_id, r.competition_id, r.game_mode, r.round_no, r.rounds_total,
	r.reason, r.winner_seat, r.final_round, r.finished_at, p.seat, p.delta, p.match_total`

// HistoryFilter 是历史列表的可选筛选条件；零值表示不筛选。
type HistoryFilter struct {
	Start         time.Time
	End           time.Time
	CompetitionID string
}

// ListByUser 按结束时间倒序查询用户参与过的牌局，limit 上限 50。
func (s *Store) ListByUser(ctx context.Context, userID string, limit int, cursor string, filter HistoryFilter) ([]RoundSummary, string, error) {
	if limit <= 0 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}

	query := `SELECT ` + roundSummaryColumns + `
		FROM daer_round_players p
		JOIN daer_rounds r ON r.round_id = p.round_id AND r.finished_at = p.finished_at
		WHERE p.user_id = ?`
	args := []interface{}{userID}
	if !filter.Start.IsZero() {
		args = append(args, filter.Start)
		query += ` AND r.finished_at >= ?`
	}
	if !filter.End.IsZero() {
		args = append(args, filter.End)
		query += ` AND r.finished_at <= ?`
	}
	if filter.CompetitionID != "" {
		args = append(args, filter.CompetitionID)
		query += ` AND r.competition_id = ?`
	}
	if cursor != "" {
		finishedAt, roundID, ok := decodeCursor(cursor)
		if !ok {
			return nil, "", ErrInvalidCursor
		}
		args = append(args, finishedAt, roundID)
		query += ` AND (r.finished_at, r.round_id) < (?, ?)`
	}
	args = append(args, limit+1)
	query += ` ORDER BY r.finished_at DESC, r.round_id DESC LIMIT ?`

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()

	var summaries []RoundSummary
	for rows.Next() {
		var item RoundSummary
		if err = rows.Scan(&item.RoundID, &item.RoomID, &item.CompetitionID, &item.GameMode, &item.RoundNo, &item.RoundsTotal,
			&item.Reason, &item.WinnerSeat, &item.FinalRound, &item.FinishedAt,
			&item.MySeat, &item.MyDelta, &item.MyMatchTot); err != nil {
			return nil, "", err
		}
		summaries = append(summaries, item)
	}
	if err = rows.Err(); err != nil {
		return nil, "", err
	}

	var nextCursor string
	if len(summaries) > limit {
		summaries = summaries[:limit]
		last := summaries[len(summaries)-1]
		nextCursor = encodeCursor(last.FinishedAt, last.RoundID)
	}
	return summaries, nextCursor, nil
}

// GetRound 查询单局详情；仅参与者可见。
func (s *Store) GetRound(ctx context.Context, roundID, userID string) (*RoundDetail, error) {
	var detail RoundDetail
	err := s.db.QueryRowContext(ctx, `SELECT `+roundSummaryColumns+`, r.dealer_seat, r.hu_shu,
			r.special, r.bao_type, r.started_at
		FROM daer_round_players p
		JOIN daer_rounds r ON r.round_id = p.round_id AND r.finished_at = p.finished_at
		WHERE r.round_id = ? AND p.user_id = ?`, roundID, userID).Scan(
		&detail.RoundID, &detail.RoomID, &detail.CompetitionID, &detail.GameMode, &detail.RoundNo, &detail.RoundsTotal,
		&detail.Reason, &detail.WinnerSeat, &detail.FinalRound, &detail.FinishedAt,
		&detail.MySeat, &detail.MyDelta, &detail.MyMatchTot,
		&detail.DealerSeat, &detail.HuShu, &detail.Special, &detail.BaoType, &detail.StartedAt)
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

const sessionSummaryColumns = `s.session_id, s.room_id, s.competition_id, s.game_mode, s.rounds_total,
	s.completed_rounds, s.aborted, s.end_reason, s.started_at, s.finished_at, p.seat, p.total_delta, p.rank_no`

// ListSessionsByUser 按结束时间倒序查询用户参与过的场，limit 上限 50。
func (s *Store) ListSessionsByUser(ctx context.Context, userID string, limit int, cursor string, filter HistoryFilter) ([]SessionSummary, string, error) {
	if limit <= 0 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}

	query := `SELECT ` + sessionSummaryColumns + `
		FROM daer_session_players p
		JOIN daer_sessions s ON s.session_id = p.session_id
		WHERE p.user_id = ?`
	args := []interface{}{userID}
	if !filter.Start.IsZero() {
		args = append(args, filter.Start)
		query += ` AND s.finished_at >= ?`
	}
	if !filter.End.IsZero() {
		args = append(args, filter.End)
		query += ` AND s.finished_at <= ?`
	}
	if filter.CompetitionID != "" {
		args = append(args, filter.CompetitionID)
		query += ` AND s.competition_id = ?`
	}
	if cursor != "" {
		finishedAt, sessionID, ok := decodeCursor(cursor)
		if !ok {
			return nil, "", ErrInvalidCursor
		}
		args = append(args, finishedAt, sessionID)
		query += ` AND (s.finished_at, s.session_id) < (?, ?)`
	}
	args = append(args, limit+1)
	query += ` ORDER BY s.finished_at DESC, s.session_id DESC LIMIT ?`

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()

	var summaries []SessionSummary
	for rows.Next() {
		var item SessionSummary
		if err = rows.Scan(&item.SessionID, &item.RoomID, &item.CompetitionID, &item.GameMode,
			&item.RoundsTotal, &item.CompletedRounds, &item.Aborted, &item.EndReason,
			&item.StartedAt, &item.FinishedAt, &item.MySeat, &item.MyTotal, &item.Rank); err != nil {
			return nil, "", err
		}
		summaries = append(summaries, item)
	}
	if err = rows.Err(); err != nil {
		return nil, "", err
	}

	var nextCursor string
	if len(summaries) > limit {
		summaries = summaries[:limit]
		last := summaries[len(summaries)-1]
		nextCursor = encodeCursor(last.FinishedAt, last.SessionID)
	}
	return summaries, nextCursor, nil
}

// GetSession 查询单场详情；仅参与者可见。
func (s *Store) GetSession(ctx context.Context, sessionID, userID string) (*SessionDetail, error) {
	var detail SessionDetail
	err := s.db.QueryRowContext(ctx, `SELECT `+sessionSummaryColumns+`
		FROM daer_session_players p
		JOIN daer_sessions s ON s.session_id = p.session_id
		WHERE s.session_id = ? AND p.user_id = ?`, sessionID, userID).Scan(
		&detail.SessionID, &detail.RoomID, &detail.CompetitionID, &detail.GameMode,
		&detail.RoundsTotal, &detail.CompletedRounds, &detail.Aborted, &detail.EndReason,
		&detail.StartedAt, &detail.FinishedAt, &detail.MySeat, &detail.MyTotal, &detail.Rank)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}

	rows, err := s.db.QueryContext(ctx, `SELECT p.seat, p.user_id, COALESCE(u.nickname, ''), COALESCE(u.avatar_url, ''),
		p.total_delta, p.rank_no
		FROM daer_session_players p
		LEFT JOIN daer_users u ON u.user_id = p.user_id
		WHERE p.session_id = ?
		ORDER BY p.rank_no, p.seat`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var p SessionPlayer
		if err = rows.Scan(&p.Seat, &p.UserID, &p.Nickname, &p.AvatarURL, &p.TotalDelta, &p.Rank); err != nil {
			return nil, err
		}
		detail.Players = append(detail.Players, p)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}

	rounds, err := s.sessionRounds(ctx, sessionID, userID)
	if err != nil {
		return nil, err
	}
	detail.Rounds = rounds
	return &detail, nil
}

// sessionRounds 返回某场各局摘要（含查看者本人得分），按局序号升序。
func (s *Store) sessionRounds(ctx context.Context, sessionID, userID string) ([]RoundSummary, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+roundSummaryColumns+`
		FROM daer_round_players p
		JOIN daer_rounds r ON r.round_id = p.round_id AND r.finished_at = p.finished_at
		WHERE r.session_id = ? AND p.user_id = ?
		ORDER BY r.round_no`, sessionID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var summaries []RoundSummary
	for rows.Next() {
		var item RoundSummary
		if err = rows.Scan(&item.RoundID, &item.RoomID, &item.CompetitionID, &item.GameMode, &item.RoundNo, &item.RoundsTotal,
			&item.Reason, &item.WinnerSeat, &item.FinalRound, &item.FinishedAt,
			&item.MySeat, &item.MyDelta, &item.MyMatchTot); err != nil {
			return nil, err
		}
		summaries = append(summaries, item)
	}
	return summaries, rows.Err()
}

func (s *Store) roundPlayers(ctx context.Context, roundID string, finishedAt time.Time) ([]RoundPlayer, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT p.seat, p.user_id, COALESCE(u.nickname, ''), COALESCE(u.avatar_url, ''),
		p.delta, p.match_total
		FROM daer_round_players p
		LEFT JOIN daer_users u ON u.user_id = p.user_id
		WHERE p.round_id = ? AND p.finished_at = ?
		ORDER BY p.seat`, roundID, finishedAt)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var players []RoundPlayer
	for rows.Next() {
		var p RoundPlayer
		if err = rows.Scan(&p.Seat, &p.UserID, &p.Nickname, &p.AvatarURL, &p.Delta, &p.MatchTotal); err != nil {
			return nil, err
		}
		players = append(players, p)
	}
	return players, rows.Err()
}

// roundActions 读取整局压缩 blob；超过回放保留期后返回空动作。
func (s *Store) roundActions(ctx context.Context, roundID string, finishedAt time.Time) ([]RoundAction, error) {
	var blob []byte
	err := s.db.QueryRowContext(ctx, `SELECT actions_blob FROM daer_round_actions
		WHERE round_id = ? AND finished_at = ?`, roundID, finishedAt).Scan(&blob)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return DecodeActions(blob)
}

func encodeCursor(finishedAt time.Time, roundID string) string {
	raw := finishedAt.UTC().Format(time.RFC3339Nano) + "|" + roundID
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func decodeCursor(cursor string) (time.Time, string, bool) {
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return time.Time{}, "", false
	}
	parts := strings.SplitN(string(raw), "|", 2)
	if len(parts) != 2 {
		return time.Time{}, "", false
	}
	finishedAt, err := time.Parse(time.RFC3339Nano, parts[0])
	if err != nil {
		return time.Time{}, "", false
	}
	return finishedAt, parts[1], true
}
