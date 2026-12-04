package database

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrNotFound 表示牌局不存在或当前用户不是该局参与者。
var ErrNotFound = errors.New("round not found")

// ErrInvalidCursor 表示翻页游标无效。
var ErrInvalidCursor = errors.New("invalid cursor")

// migration 是一次版本化的 schema 变更，按 version 顺序执行且只执行一次。
type migration struct {
	version    int
	statements []string
}

var migrations = []migration{
	{version: 1, statements: []string{
		`CREATE TABLE IF NOT EXISTS daer_rounds (
			round_id TEXT PRIMARY KEY,
			room_id TEXT NOT NULL,
			game_mode TEXT NOT NULL DEFAULT '',
			round_no INTEGER NOT NULL,
			rounds_total INTEGER NOT NULL,
			dealer_seat INTEGER NOT NULL,
			reason TEXT NOT NULL DEFAULT '',
			winner_seat INTEGER NOT NULL DEFAULT -1,
			discarder_seat INTEGER NOT NULL DEFAULT -1,
			hu_shu INTEGER NOT NULL DEFAULT 0,
			special TEXT NOT NULL DEFAULT '',
			bao_type TEXT NOT NULL DEFAULT '',
			final_round BOOLEAN NOT NULL DEFAULT FALSE,
			started_at TIMESTAMPTZ NOT NULL,
			finished_at TIMESTAMPTZ NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS daer_round_players (
			round_id TEXT NOT NULL REFERENCES daer_rounds(round_id) ON DELETE CASCADE,
			seat INTEGER NOT NULL,
			user_id TEXT NOT NULL,
			nickname TEXT NOT NULL DEFAULT '',
			delta INTEGER NOT NULL DEFAULT 0,
			match_total INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (round_id, seat)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_daer_round_players_user ON daer_round_players (user_id)`,
		`CREATE TABLE IF NOT EXISTS daer_round_actions (
			round_id TEXT NOT NULL REFERENCES daer_rounds(round_id) ON DELETE CASCADE,
			seq INTEGER NOT NULL,
			action_type TEXT NOT NULL,
			seat INTEGER NOT NULL DEFAULT -1,
			source_seat INTEGER NOT NULL DEFAULT -1,
			cards TEXT NOT NULL DEFAULT '[]',
			detail TEXT NOT NULL DEFAULT '',
			created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
			PRIMARY KEY (round_id, seq)
		)`,
		`CREATE TABLE IF NOT EXISTS daer_competitions (
			competition_id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			note TEXT NOT NULL DEFAULT '',
			owner_id TEXT NOT NULL,
			created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
			ended_at TIMESTAMPTZ
		)`,
		`CREATE INDEX IF NOT EXISTS idx_daer_competitions_owner ON daer_competitions (owner_id)`,
		`CREATE TABLE IF NOT EXISTS daer_competition_members (
			competition_id TEXT NOT NULL,
			user_id TEXT NOT NULL,
			nickname TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL,
			applied_at TIMESTAMPTZ NOT NULL DEFAULT now(),
			joined_at TIMESTAMPTZ,
			updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
			PRIMARY KEY (competition_id, user_id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_daer_competition_members_user ON daer_competition_members (user_id, status)`,
		`ALTER TABLE daer_rounds ADD COLUMN IF NOT EXISTS competition_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE daer_round_players ADD COLUMN IF NOT EXISTS is_winner BOOLEAN NOT NULL DEFAULT FALSE`,
		`CREATE INDEX IF NOT EXISTS idx_daer_rounds_competition ON daer_rounds (competition_id, finished_at)`,
	}},
	{version: 2, statements: []string{
		`CREATE INDEX IF NOT EXISTS idx_daer_competition_members_competition_status
			ON daer_competition_members (competition_id, status)`,
	}},
	shopSchemaMigration,
	shopItemSeedMigration,
}

// schemaMigrationLockKey 是执行迁移时使用的 PostgreSQL advisory lock key。
const schemaMigrationLockKey int64 = 77700101

// EnsureSchema 按版本顺序执行 schema 迁移：只执行未记录的版本，
// 通过 advisory lock 保证多节点并发启动时不会重复执行。
func EnsureSchema(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin schema migration: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, schemaMigrationLockKey); err != nil {
		return fmt.Errorf("acquire schema migration lock: %w", err)
	}
	if _, err = tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version INTEGER PRIMARY KEY,
		applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
	)`); err != nil {
		return fmt.Errorf("create schema_migrations: %w", err)
	}

	applied, err := appliedMigrationVersions(ctx, tx)
	if err != nil {
		return err
	}
	for _, mig := range migrations {
		if applied[mig.version] {
			continue
		}
		for _, statement := range mig.statements {
			if _, err = tx.ExecContext(ctx, statement); err != nil {
				return fmt.Errorf("apply schema migration %d: %w", mig.version, err)
			}
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO schema_migrations (version) VALUES ($1)`, mig.version); err != nil {
			return fmt.Errorf("record schema migration %d: %w", mig.version, err)
		}
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("commit schema migration: %w", err)
	}
	return nil
}

func appliedMigrationVersions(ctx context.Context, tx *sql.Tx) (map[int]bool, error) {
	rows, err := tx.QueryContext(ctx, `SELECT version FROM schema_migrations`)
	if err != nil {
		return nil, fmt.Errorf("query schema_migrations: %w", err)
	}
	defer rows.Close()
	applied := make(map[int]bool)
	for rows.Next() {
		var version int
		if err = rows.Scan(&version); err != nil {
			return nil, fmt.Errorf("scan schema_migrations: %w", err)
		}
		applied[version] = true
	}
	return applied, rows.Err()
}

// RoundRecord 是一局牌的整体结算。局：从发牌到胡牌或黄牌结束的一次完整行牌。
// RoundNo 为本场内的局序号，RoundsTotal 为本场设定的局数。
type RoundRecord struct {
	RoundID       string
	RoomID        string
	CompetitionID string
	GameMode      string
	RoundNo       int
	RoundsTotal   int
	DealerSeat    int
	Reason        string
	WinnerSeat    int
	DiscarderSeat int
	HuShu         int
	Special       string
	BaoType       string
	FinalRound    bool
	StartedAt     time.Time
	FinishedAt    time.Time
}

// RoundPlayer 是一局牌中单个玩家的得分；MatchTotal 为截至本局的场累计净得分。
type RoundPlayer struct {
	Seat       int
	UserID     string
	Nickname   string
	Delta      int
	MatchTotal int
	IsWinner   bool
}

// RoundAction 是一条行牌记录，CardsJSON 为 [{"suit":1,"rank":2}] 形式的 JSON 文本。
type RoundAction struct {
	Seq        int
	Type       string
	Seat       int
	SourceSeat int
	CardsJSON  string
	Detail     string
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

// Store 提供牌局历史读写。
type Store struct {
	db *sql.DB
}

func New(db *sql.DB) *Store { return &Store{db: db} }

// historyInsertBatchSize 控制单条 INSERT 携带的最大行数，
// 在减少往返次数的同时避免超过 PostgreSQL 的参数上限（65535）。
const historyInsertBatchSize = 200

// SaveRound 保存一局结算与全部行牌记录；重复保存同一 round_id 时保持幂等。
// 玩家与行牌记录按批次合并为多行 INSERT，全部在同一事务内完成。
func (s *Store) SaveRound(ctx context.Context, rec RoundRecord, players []RoundPlayer, actions []RoundAction) error {
	if rec.RoundID == "" {
		return errors.New("empty round id")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	result, err := tx.ExecContext(ctx, `INSERT INTO daer_rounds (
		round_id, room_id, competition_id, game_mode, round_no, rounds_total, dealer_seat, reason,
		winner_seat, discarder_seat, hu_shu, special, bao_type, final_round, started_at, finished_at
	) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16)
	ON CONFLICT (round_id) DO NOTHING`,
		rec.RoundID, rec.RoomID, rec.CompetitionID, rec.GameMode, rec.RoundNo, rec.RoundsTotal, rec.DealerSeat, rec.Reason,
		rec.WinnerSeat, rec.DiscarderSeat, rec.HuShu, rec.Special, rec.BaoType, rec.FinalRound,
		rec.StartedAt, rec.FinishedAt)
	if err != nil {
		return err
	}
	if affected, err := result.RowsAffected(); err != nil {
		return err
	} else if affected == 0 {
		return tx.Commit()
	}

	if err = insertRoundPlayers(ctx, tx, rec.RoundID, players); err != nil {
		return err
	}
	if err = insertRoundActions(ctx, tx, rec.RoundID, actions); err != nil {
		return err
	}
	return tx.Commit()
}

// RoundHistoryEntry 是一局历史及其全部玩家，供控制台 Storage 回填使用。
type RoundHistoryEntry struct {
	Record  RoundRecord
	Players []RoundPlayer
}

// ListRoundHistory 按完成时间顺序分页读取全部对局及其玩家，用于一次性回填控制台 Storage。
func (s *Store) ListRoundHistory(ctx context.Context, offset, limit int) ([]RoundHistoryEntry, error) {
	if limit <= 0 {
		limit = 200
	}
	if limit > 1000 {
		limit = 1000
	}
	rows, err := s.db.QueryContext(ctx, `SELECT round_id, room_id, competition_id, game_mode,
		round_no, rounds_total, dealer_seat, reason, winner_seat, discarder_seat, hu_shu,
		special, bao_type, final_round, started_at, finished_at
		FROM daer_rounds ORDER BY finished_at, round_id OFFSET $1 LIMIT $2`, offset, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	entries := make([]RoundHistoryEntry, 0, limit)
	index := make(map[string]int, limit)
	for rows.Next() {
		var entry RoundHistoryEntry
		if err = rows.Scan(&entry.Record.RoundID, &entry.Record.RoomID, &entry.Record.CompetitionID,
			&entry.Record.GameMode, &entry.Record.RoundNo, &entry.Record.RoundsTotal,
			&entry.Record.DealerSeat, &entry.Record.Reason, &entry.Record.WinnerSeat,
			&entry.Record.DiscarderSeat, &entry.Record.HuShu, &entry.Record.Special,
			&entry.Record.BaoType, &entry.Record.FinalRound, &entry.Record.StartedAt,
			&entry.Record.FinishedAt); err != nil {
			return nil, err
		}
		index[entry.Record.RoundID] = len(entries)
		entries = append(entries, entry)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return entries, nil
	}

	placeholders := make([]string, 0, len(entries))
	args := make([]interface{}, 0, len(entries))
	for i, entry := range entries {
		placeholders = append(placeholders, fmt.Sprintf("$%d", i+1))
		args = append(args, entry.Record.RoundID)
	}
	playerRows, err := s.db.QueryContext(ctx, `SELECT round_id, seat, user_id, nickname, delta, match_total, is_winner
		FROM daer_round_players WHERE round_id IN (`+strings.Join(placeholders, ",")+`)
		ORDER BY round_id, seat`, args...)
	if err != nil {
		return nil, err
	}
	defer playerRows.Close()
	for playerRows.Next() {
		var roundID string
		var player RoundPlayer
		if err = playerRows.Scan(&roundID, &player.Seat, &player.UserID, &player.Nickname,
			&player.Delta, &player.MatchTotal, &player.IsWinner); err != nil {
			return nil, err
		}
		if idx, ok := index[roundID]; ok {
			entries[idx].Players = append(entries[idx].Players, player)
		}
	}
	if err = playerRows.Err(); err != nil {
		return nil, err
	}
	return entries, nil
}

// insertRoundPlayers 按批次写入玩家得分。
func insertRoundPlayers(ctx context.Context, tx *sql.Tx, roundID string, players []RoundPlayer) error {
	for start := 0; start < len(players); start += historyInsertBatchSize {
		end := start + historyInsertBatchSize
		if end > len(players) {
			end = len(players)
		}
		batch := players[start:end]
		values := make([]string, 0, len(batch))
		args := make([]interface{}, 0, len(batch)*7)
		for i, p := range batch {
			base := i * 7
			values = append(values, fmt.Sprintf("($%d,$%d,$%d,$%d,$%d,$%d,$%d)",
				base+1, base+2, base+3, base+4, base+5, base+6, base+7))
			args = append(args, roundID, p.Seat, p.UserID, p.Nickname, p.Delta, p.MatchTotal, p.IsWinner)
		}
		query := `INSERT INTO daer_round_players (
			round_id, seat, user_id, nickname, delta, match_total, is_winner
		) VALUES ` + strings.Join(values, ",") + ` ON CONFLICT (round_id, seat) DO NOTHING`
		if _, err := tx.ExecContext(ctx, query, args...); err != nil {
			return err
		}
	}
	return nil
}

// insertRoundActions 按批次写入行牌记录。
func insertRoundActions(ctx context.Context, tx *sql.Tx, roundID string, actions []RoundAction) error {
	for start := 0; start < len(actions); start += historyInsertBatchSize {
		end := start + historyInsertBatchSize
		if end > len(actions) {
			end = len(actions)
		}
		batch := actions[start:end]
		values := make([]string, 0, len(batch))
		args := make([]interface{}, 0, len(batch)*7)
		for i, a := range batch {
			base := i * 7
			values = append(values, fmt.Sprintf("($%d,$%d,$%d,$%d,$%d,$%d,$%d)",
				base+1, base+2, base+3, base+4, base+5, base+6, base+7))
			cards := a.CardsJSON
			if strings.TrimSpace(cards) == "" {
				cards = "[]"
			}
			args = append(args, roundID, a.Seq, a.Type, a.Seat, a.SourceSeat, cards, a.Detail)
		}
		query := `INSERT INTO daer_round_actions (
			round_id, seq, action_type, seat, source_seat, cards, detail
		) VALUES ` + strings.Join(values, ",") + ` ON CONFLICT (round_id, seq) DO NOTHING`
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
		JOIN daer_rounds r ON r.round_id = p.round_id
		WHERE p.user_id = $1`
	args := []interface{}{userID}
	if !filter.Start.IsZero() {
		args = append(args, filter.Start)
		query += fmt.Sprintf(` AND r.finished_at >= $%d`, len(args))
	}
	if !filter.End.IsZero() {
		args = append(args, filter.End)
		query += fmt.Sprintf(` AND r.finished_at <= $%d`, len(args))
	}
	if filter.CompetitionID != "" {
		args = append(args, filter.CompetitionID)
		query += fmt.Sprintf(` AND r.competition_id = $%d`, len(args))
	}
	if cursor != "" {
		finishedAt, roundID, ok := decodeCursor(cursor)
		if !ok {
			return nil, "", ErrInvalidCursor
		}
		args = append(args, finishedAt, roundID)
		query += fmt.Sprintf(` AND (r.finished_at, r.round_id) < ($%d, $%d)`, len(args)-1, len(args))
	}
	args = append(args, limit+1)
	query += fmt.Sprintf(` ORDER BY r.finished_at DESC, r.round_id DESC LIMIT $%d`, len(args))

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
		JOIN daer_rounds r ON r.round_id = p.round_id
		WHERE r.round_id = $1 AND p.user_id = $2`, roundID, userID).Scan(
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

	players, err := s.roundPlayers(ctx, roundID)
	if err != nil {
		return nil, err
	}
	actions, err := s.roundActions(ctx, roundID)
	if err != nil {
		return nil, err
	}
	detail.Players = players
	detail.Actions = actions
	return &detail, nil
}

func (s *Store) roundPlayers(ctx context.Context, roundID string) ([]RoundPlayer, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT seat, user_id, nickname, delta, match_total
		FROM daer_round_players WHERE round_id = $1 ORDER BY seat`, roundID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var players []RoundPlayer
	for rows.Next() {
		var p RoundPlayer
		if err = rows.Scan(&p.Seat, &p.UserID, &p.Nickname, &p.Delta, &p.MatchTotal); err != nil {
			return nil, err
		}
		players = append(players, p)
	}
	return players, rows.Err()
}

func (s *Store) roundActions(ctx context.Context, roundID string) ([]RoundAction, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT seq, action_type, seat, source_seat, cards, detail
		FROM daer_round_actions WHERE round_id = $1 ORDER BY seq`, roundID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var actions []RoundAction
	for rows.Next() {
		var a RoundAction
		if err = rows.Scan(&a.Seq, &a.Type, &a.Seat, &a.SourceSeat, &a.CardsJSON, &a.Detail); err != nil {
			return nil, err
		}
		actions = append(actions, a)
	}
	return actions, rows.Err()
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
