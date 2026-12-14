package database

import (
	"context"
	"database/sql"
	"encoding/base64"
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

// migration 是一次版本化的 schema 变更，按 version 顺序执行且只执行一次。
// apply 用于需要按日期动态生成 DDL 的迁移，与 statements 二选一。
type migration struct {
	version    int
	statements []string
	apply      func(context.Context, *sql.Tx) error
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
			user_id BIGINT NOT NULL,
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
			owner_id BIGINT NOT NULL,
			created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
			ended_at TIMESTAMPTZ
		)`,
		`CREATE INDEX IF NOT EXISTS idx_daer_competitions_owner ON daer_competitions (owner_id)`,
		`CREATE TABLE IF NOT EXISTS daer_competition_members (
			competition_id TEXT NOT NULL,
			user_id BIGINT NOT NULL,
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
	{version: 5, statements: []string{
		`CREATE TABLE IF NOT EXISTS daer_group_codes (
			code TEXT PRIMARY KEY,
			group_id TEXT NOT NULL DEFAULT '',
			created_at TIMESTAMPTZ NOT NULL DEFAULT now()
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_daer_group_codes_group
			ON daer_group_codes (group_id) WHERE group_id <> ''`,
	}},
	shopItemIdempotencyMigration,
	userSchemaMigration,
	paymentOrderIdempotencyMigration,
	roundActionsBlobMigration,
	roundActionsDropLegacyMigration,
	adminMetricsMigration,
	adminQueryIndexMigration,
	compactSchemaMigration,
	roundHistoryPartitionMigration,
	userBanMigration,
	sessionSchemaMigration,
	botSchemaMigration,
	antiCheatSchemaMigration,
	voiceSchemaMigration,
}

// compactSchemaMigration 按目标体量（注册千万、日活五十万、同时在线五万）精简字段：
// 用户标识与金额统一为 INTEGER，小范围整数改为 SMALLINT，删除可关联或与 blob 头重复的冗余列，
// 并把只对比赛局生效的索引改为部分索引。
var compactSchemaMigration = migration{version: 13, statements: []string{
	// user_id 序列起点 1000 万，2^31 足够覆盖目标用户量；所有引用列同步收窄。
	`ALTER TABLE daer_refresh_tokens DROP CONSTRAINT IF EXISTS daer_refresh_tokens_user_id_fkey`,
	`ALTER TABLE daer_users ALTER COLUMN user_id TYPE INTEGER USING user_id::integer`,
	`ALTER TABLE daer_refresh_tokens ALTER COLUMN user_id TYPE INTEGER USING user_id::integer`,
	`ALTER TABLE daer_round_players ALTER COLUMN user_id TYPE INTEGER USING user_id::integer`,
	`ALTER TABLE daer_wallets ALTER COLUMN user_id TYPE INTEGER USING user_id::integer`,
	`ALTER TABLE daer_diamond_ledger ALTER COLUMN user_id TYPE INTEGER USING user_id::integer`,
	`ALTER TABLE daer_payment_orders ALTER COLUMN user_id TYPE INTEGER USING user_id::integer`,
	`ALTER TABLE daer_item_orders ALTER COLUMN user_id TYPE INTEGER USING user_id::integer`,
	`ALTER TABLE daer_user_items ALTER COLUMN user_id TYPE INTEGER USING user_id::integer`,
	`ALTER TABLE daer_competition_members ALTER COLUMN user_id TYPE INTEGER USING user_id::integer`,
	`ALTER TABLE daer_competitions ALTER COLUMN owner_id TYPE INTEGER USING owner_id::integer`,
	`ALTER TABLE daer_refresh_tokens ADD CONSTRAINT daer_refresh_tokens_user_id_fkey
		FOREIGN KEY (user_id) REFERENCES daer_users(user_id) ON DELETE CASCADE`,
	// refresh token 摘要是固定 32 字节 SHA-256，改 BYTEA 后主键索引体积减半。
	`ALTER TABLE daer_refresh_tokens ALTER COLUMN token_hash TYPE BYTEA USING decode(token_hash, 'hex')`,
	// 牌局表是写入量最大的表：小范围整数收窄；actions_codec 与 blob 头部编码重复，删除。
	`ALTER TABLE daer_rounds
		ALTER COLUMN round_no TYPE SMALLINT USING round_no::smallint,
		ALTER COLUMN rounds_total TYPE SMALLINT USING rounds_total::smallint,
		ALTER COLUMN dealer_seat TYPE SMALLINT USING dealer_seat::smallint,
		ALTER COLUMN winner_seat TYPE SMALLINT USING winner_seat::smallint,
		ALTER COLUMN discarder_seat TYPE SMALLINT USING discarder_seat::smallint,
		ALTER COLUMN hu_shu TYPE SMALLINT USING hu_shu::smallint,
		ALTER COLUMN actions_count TYPE SMALLINT USING actions_count::smallint,
		DROP COLUMN IF EXISTS actions_codec`,
	// 昵称从 daer_users 关联读取，不再按局、按座位重复存储。
	`ALTER TABLE daer_round_players
		ALTER COLUMN seat TYPE SMALLINT USING seat::smallint,
		DROP COLUMN IF EXISTS nickname`,
	// 比赛只使用 6 位 ID 标识，名称与备注协议已 reserved，库中同步删除。
	`ALTER TABLE daer_competitions DROP COLUMN IF EXISTS name, DROP COLUMN IF EXISTS note`,
	// 钻石与金额远小于 2^31，统一 INTEGER。
	`ALTER TABLE daer_wallets
		ALTER COLUMN diamonds TYPE INTEGER USING diamonds::integer,
		ALTER COLUMN total_recharged TYPE INTEGER USING total_recharged::integer`,
	`ALTER TABLE daer_diamond_ledger
		ALTER COLUMN delta TYPE INTEGER USING delta::integer,
		ALTER COLUMN balance_after TYPE INTEGER USING balance_after::integer`,
	`ALTER TABLE daer_payment_orders
		ALTER COLUMN diamonds TYPE INTEGER USING diamonds::integer,
		ALTER COLUMN bonus_diamonds TYPE INTEGER USING bonus_diamonds::integer`,
	`ALTER TABLE daer_item_orders
		ALTER COLUMN diamonds TYPE INTEGER USING diamonds::integer,
		ALTER COLUMN quantity TYPE SMALLINT USING quantity::smallint`,
	`ALTER TABLE daer_shop_products
		ALTER COLUMN diamonds TYPE INTEGER USING diamonds::integer,
		ALTER COLUMN bonus_diamonds TYPE INTEGER USING bonus_diamonds::integer,
		ALTER COLUMN sort_order TYPE SMALLINT USING sort_order::smallint`,
	// 绝大多数牌局不归属比赛，改为部分索引，避免空串占据索引。
	`DROP INDEX IF EXISTS idx_daer_rounds_competition`,
	`CREATE INDEX IF NOT EXISTS idx_daer_rounds_competition
		ON daer_rounds (competition_id, finished_at) WHERE competition_id <> ''`,
	// 主键 (bucket_at, metric) 已覆盖按时间范围扫描，冗余索引删除。
	`DROP INDEX IF EXISTS idx_daer_metric_buckets_time`,
}}

// roundActionsBlobMigration 把整局动作从 daer_round_actions 的多行合并为 daer_rounds 上的一条压缩 blob。
var roundActionsBlobMigration = migration{version: 8, statements: []string{
	`ALTER TABLE daer_rounds ADD COLUMN IF NOT EXISTS actions_blob BYTEA NOT NULL DEFAULT ''`,
	`ALTER TABLE daer_rounds ADD COLUMN IF NOT EXISTS actions_codec TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE daer_rounds ADD COLUMN IF NOT EXISTS actions_count INTEGER NOT NULL DEFAULT 0`,
}}

// roundActionsDropLegacyMigration 直接删除旧的逐行动作表，历史动作数据不再保留。
var roundActionsDropLegacyMigration = migration{version: 9, statements: []string{
	`DROP TABLE IF EXISTS daer_round_actions`,
}}

// schemaMigrationLockKey 是执行迁移时使用的 PostgreSQL advisory lock key。
const schemaMigrationLockKey int64 = 77700101

// sessionSchemaMigration 增加场（一场 = 房间内打满设定局数的一段牌局）汇总表，
// 并把 session_id 关联到局表，使历史与后台可以按场查询。
var sessionSchemaMigration = migration{version: 16, statements: []string{
	`CREATE TABLE IF NOT EXISTS daer_sessions (
		session_id TEXT PRIMARY KEY,
		room_id TEXT NOT NULL,
		competition_id TEXT NOT NULL DEFAULT '',
		game_mode TEXT NOT NULL DEFAULT '',
		rounds_total SMALLINT NOT NULL,
		completed_rounds SMALLINT NOT NULL,
		aborted BOOLEAN NOT NULL DEFAULT FALSE,
		end_reason TEXT NOT NULL DEFAULT '',
		started_at TIMESTAMPTZ NOT NULL,
		finished_at TIMESTAMPTZ NOT NULL
	)`,
	`CREATE INDEX IF NOT EXISTS idx_daer_sessions_finished ON daer_sessions (finished_at DESC)`,
	`CREATE INDEX IF NOT EXISTS idx_daer_sessions_competition
		ON daer_sessions (competition_id, finished_at) WHERE competition_id <> ''`,
	`CREATE TABLE IF NOT EXISTS daer_session_players (
		session_id TEXT NOT NULL REFERENCES daer_sessions(session_id) ON DELETE CASCADE,
		seat SMALLINT NOT NULL,
		user_id INTEGER NOT NULL,
		total_delta INTEGER NOT NULL DEFAULT 0,
		rank_no SMALLINT NOT NULL DEFAULT 0,
		PRIMARY KEY (session_id, seat)
	)`,
	`CREATE INDEX IF NOT EXISTS idx_daer_session_players_user
		ON daer_session_players (user_id, session_id)`,
	`ALTER TABLE daer_rounds ADD COLUMN IF NOT EXISTS session_id TEXT NOT NULL DEFAULT ''`,
	`CREATE INDEX IF NOT EXISTS idx_daer_rounds_session
		ON daer_rounds (session_id) WHERE session_id <> ''`,
}}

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
		if mig.apply != nil {
			if err = mig.apply(ctx, tx); err != nil {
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
// 在减少往返次数的同时避免超过 PostgreSQL 的参数上限（65535）。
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
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	result, err := tx.ExecContext(ctx, `INSERT INTO daer_rounds (
		round_id, room_id, session_id, competition_id, game_mode, round_no, rounds_total, dealer_seat, reason,
		winner_seat, discarder_seat, hu_shu, special, bao_type, final_round, started_at, finished_at,
		actions_count
	) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18)
	ON CONFLICT (round_id, finished_at) DO NOTHING`,
		rec.RoundID, rec.RoomID, rec.SessionID, rec.CompetitionID, rec.GameMode, rec.RoundNo, rec.RoundsTotal, rec.DealerSeat, rec.Reason,
		rec.WinnerSeat, rec.DiscarderSeat, rec.HuShu, rec.Special, rec.BaoType, rec.FinalRound,
		rec.StartedAt, rec.FinishedAt, actionCount)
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
			(round_id, finished_at, actions_blob) VALUES ($1, $2, $3)
			ON CONFLICT (round_id, finished_at) DO NOTHING`,
			rec.RoundID, rec.FinishedAt, blob); err != nil {
			return err
		}
	}
	return tx.Commit()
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
	) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
	ON CONFLICT (session_id) DO NOTHING`,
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
		for i, p := range batch {
			base := i * 5
			values = append(values, fmt.Sprintf("($%d,$%d,$%d,$%d,$%d)",
				base+1, base+2, base+3, base+4, base+5))
			args = append(args, rec.SessionID, p.Seat, p.UserID, p.TotalDelta, p.Rank)
		}
		query := `INSERT INTO daer_session_players (
			session_id, seat, user_id, total_delta, rank_no
		) VALUES ` + strings.Join(values, ",") + `
		ON CONFLICT (session_id, seat) DO NOTHING`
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
		for i, p := range batch {
			base := i * 7
			values = append(values, fmt.Sprintf("($%d,$%d,$%d,$%d,$%d,$%d,$%d)",
				base+1, base+2, base+3, base+4, base+5, base+6, base+7))
			args = append(args, roundID, p.Seat, p.UserID, p.Delta, p.MatchTotal, p.IsWinner, finishedAt)
		}
		query := `INSERT INTO daer_round_players (
			round_id, seat, user_id, delta, match_total, is_winner, finished_at
		) VALUES ` + strings.Join(values, ",") + `
		ON CONFLICT (round_id, seat, finished_at) DO NOTHING`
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
		JOIN daer_rounds r ON r.round_id = p.round_id AND r.finished_at = p.finished_at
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
		WHERE p.user_id = $1`
	args := []interface{}{userID}
	if !filter.Start.IsZero() {
		args = append(args, filter.Start)
		query += fmt.Sprintf(` AND s.finished_at >= $%d`, len(args))
	}
	if !filter.End.IsZero() {
		args = append(args, filter.End)
		query += fmt.Sprintf(` AND s.finished_at <= $%d`, len(args))
	}
	if filter.CompetitionID != "" {
		args = append(args, filter.CompetitionID)
		query += fmt.Sprintf(` AND s.competition_id = $%d`, len(args))
	}
	if cursor != "" {
		finishedAt, sessionID, ok := decodeCursor(cursor)
		if !ok {
			return nil, "", ErrInvalidCursor
		}
		args = append(args, finishedAt, sessionID)
		query += fmt.Sprintf(` AND (s.finished_at, s.session_id) < ($%d, $%d)`, len(args)-1, len(args))
	}
	args = append(args, limit+1)
	query += fmt.Sprintf(` ORDER BY s.finished_at DESC, s.session_id DESC LIMIT $%d`, len(args))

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
		WHERE s.session_id = $1 AND p.user_id = $2`, sessionID, userID).Scan(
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
		WHERE p.session_id = $1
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
		WHERE r.session_id = $1 AND p.user_id = $2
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
		WHERE p.round_id = $1 AND p.finished_at = $2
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
		WHERE round_id = $1 AND finished_at = $2`, roundID, finishedAt).Scan(&blob)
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
