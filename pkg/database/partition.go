package database

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

const (
	// 摘要（局与玩家得分）默认保留 90 天，回放 blob 默认只保留 7 天。
	defaultSummaryRetentionDays = 90
	defaultReplayRetentionDays  = 7
	defaultPartitionAheadDays   = 3
	historyMaintenanceInterval  = time.Hour

	roundsParent  = "daer_rounds"
	playersParent = "daer_round_players"
	actionsParent = "daer_round_actions"

	partitionMetaTable = "daer_history_partitions"
)

// historyPartitionLockKey 串行化分区 DDL，避免多节点同时建/删分区。
const historyPartitionLockKey int64 = 0x4461657248706172

// 中国标准时间固定 UTC+8，不依赖运行环境时区数据库。
var historyCST = time.FixedZone("CST", 8*60*60)

// HistoryRetention 控制分层保留窗口；摘要按周分区，回放按天分区。
type HistoryRetention struct {
	SummaryDays int
	ReplayDays  int
	AheadDays   int
}

func DefaultHistoryRetention() HistoryRetention {
	return HistoryRetention{
		SummaryDays: defaultSummaryRetentionDays,
		ReplayDays:  defaultReplayRetentionDays,
		AheadDays:   defaultPartitionAheadDays,
	}
}

func (r HistoryRetention) normalized() HistoryRetention {
	if r.SummaryDays <= 0 {
		r.SummaryDays = defaultSummaryRetentionDays
	}
	if r.ReplayDays <= 0 {
		r.ReplayDays = defaultReplayRetentionDays
	}
	if r.AheadDays <= 0 {
		r.AheadDays = defaultPartitionAheadDays
	}
	if r.SummaryDays > 365 {
		r.SummaryDays = 365
	}
	if r.ReplayDays > r.SummaryDays {
		r.ReplayDays = r.SummaryDays
	}
	if r.AheadDays > 14 {
		r.AheadDays = 14
	}
	return r
}

// SetHistoryRetention 在开始写入前设置保留策略。
func (s *Store) SetHistoryRetention(r HistoryRetention) {
	s.retention = r.normalized()
}

// StartHistoryMaintenance 启动时同步补齐分区，之后每小时维护一次。
// 维护失败不阻塞服务启动，写路径仍会按需补建分区。
func (s *Store) StartHistoryMaintenance(ctx context.Context, onError func(error)) {
	if err := s.EnsureHistoryPartitions(ctx, time.Now()); err != nil && onError != nil {
		onError(err)
	}
	go func() {
		ticker := time.NewTicker(historyMaintenanceInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := s.EnsureHistoryPartitions(ctx, time.Now()); err != nil && onError != nil {
					onError(err)
				}
			}
		}
	}()
}

// EnsureHistoryPartitions 创建窗口内缺失的分区，并删除超过保留期的分区。
func (s *Store) EnsureHistoryPartitions(ctx context.Context, now time.Time) error {
	r := s.retention
	return s.withPartitionLock(ctx, func(tx *sql.Tx) error {
		if err := ensurePartitionMeta(ctx, tx); err != nil {
			return err
		}

		summaryStart := weekStartCST(now.AddDate(0, 0, -r.SummaryDays))
		summaryEnd := weekStartCST(now.AddDate(0, 0, r.AheadDays)).AddDate(0, 0, 7)
		for start := summaryStart; start.Before(summaryEnd); start = start.AddDate(0, 0, 7) {
			for _, parent := range []string{roundsParent, playersParent} {
				if err := ensurePartition(ctx, tx, parent, start, start.AddDate(0, 0, 7)); err != nil {
					return err
				}
			}
		}

		replayStart := dayStartCST(now.AddDate(0, 0, -r.ReplayDays))
		replayEnd := dayStartCST(now.AddDate(0, 0, r.AheadDays)).AddDate(0, 0, 1)
		for start := replayStart; start.Before(replayEnd); start = start.AddDate(0, 0, 1) {
			if err := ensurePartition(ctx, tx, actionsParent, start, start.AddDate(0, 0, 1)); err != nil {
				return err
			}
		}

		if err := dropExpiredPartitions(ctx, tx, roundsParent, now.AddDate(0, 0, -r.SummaryDays)); err != nil {
			return err
		}
		if err := dropExpiredPartitions(ctx, tx, playersParent, now.AddDate(0, 0, -r.SummaryDays)); err != nil {
			return err
		}
		return dropExpiredPartitions(ctx, tx, actionsParent, now.AddDate(0, 0, -r.ReplayDays))
	})
}

// ensurePartitionsForTime 保证落库时刻对应的摘要周分区和回放日分区存在。
func (s *Store) ensurePartitionsForTime(ctx context.Context, finishedAt time.Time) error {
	week := weekStartCST(finishedAt)
	day := dayStartCST(finishedAt)
	keys := []string{
		partitionName(roundsParent, week),
		partitionName(playersParent, week),
		partitionName(actionsParent, day),
	}

	s.partitionMu.Lock()
	defer s.partitionMu.Unlock()
	missing := false
	for _, key := range keys {
		if !s.partitionReady[key] {
			missing = true
			break
		}
	}
	if !missing {
		return nil
	}

	err := s.withPartitionLock(ctx, func(tx *sql.Tx) error {
		if err := ensurePartitionMeta(ctx, tx); err != nil {
			return err
		}
		if err := ensurePartition(ctx, tx, roundsParent, week, week.AddDate(0, 0, 7)); err != nil {
			return err
		}
		if err := ensurePartition(ctx, tx, playersParent, week, week.AddDate(0, 0, 7)); err != nil {
			return err
		}
		return ensurePartition(ctx, tx, actionsParent, day, day.AddDate(0, 0, 1))
	})
	if err != nil {
		return err
	}
	for _, key := range keys {
		s.partitionReady[key] = true
	}
	return nil
}

func (s *Store) withPartitionLock(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, historyPartitionLockKey); err != nil {
		return err
	}
	if err = fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func ensurePartitionMeta(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS `+partitionMetaTable+` (
		partition_name TEXT PRIMARY KEY,
		parent_table TEXT NOT NULL,
		period_start TIMESTAMPTZ NOT NULL,
		period_end TIMESTAMPTZ NOT NULL,
		created_at TIMESTAMPTZ NOT NULL DEFAULT now()
	)`); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_daer_history_partitions_parent_end
		ON `+partitionMetaTable+` (parent_table, period_end)`)
	return err
}

func ensurePartition(ctx context.Context, tx *sql.Tx, parent string, start, end time.Time) error {
	name := partitionName(parent, start)
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM `+partitionMetaTable+` WHERE partition_name = $1
	)`, name).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return nil
	}
	ddl := fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s PARTITION OF %s FOR VALUES FROM (%s) TO (%s)`,
		name, parent, partitionLiteral(start), partitionLiteral(end))
	if _, err := tx.ExecContext(ctx, ddl); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO `+partitionMetaTable+`
		(partition_name, parent_table, period_start, period_end)
		VALUES ($1, $2, $3, $4) ON CONFLICT (partition_name) DO NOTHING`,
		name, parent, start, end)
	return err
}

func dropExpiredPartitions(ctx context.Context, tx *sql.Tx, parent string, cutoff time.Time) error {
	rows, err := tx.QueryContext(ctx, `SELECT partition_name FROM `+partitionMetaTable+`
		WHERE parent_table = $1 AND period_end <= $2`, parent, cutoff)
	if err != nil {
		return err
	}
	var names []string
	for rows.Next() {
		var name string
		if err = rows.Scan(&name); err != nil {
			rows.Close()
			return err
		}
		names = append(names, name)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	for _, name := range names {
		if !validPartitionName(parent, name) {
			continue
		}
		if _, err = tx.ExecContext(ctx, `DROP TABLE IF EXISTS `+name); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM `+partitionMetaTable+` WHERE partition_name = $1`, name); err != nil {
			return err
		}
	}
	return nil
}

func validPartitionName(parent, name string) bool {
	prefix := parent + "_p"
	if !strings.HasPrefix(name, prefix) {
		return false
	}
	suffix := strings.TrimPrefix(name, prefix)
	if len(suffix) != 8 {
		return false
	}
	for _, ch := range suffix {
		if ch < '0' || ch > '9' {
			return false
		}
	}
	return true
}

func partitionName(parent string, start time.Time) string {
	return fmt.Sprintf("%s_p%s", parent, start.In(historyCST).Format("20060102"))
}

func partitionLiteral(t time.Time) string {
	return "'" + t.In(historyCST).Format("2006-01-02 15:04:05-07:00") + "'"
}

func dayStartCST(t time.Time) time.Time {
	t = t.In(historyCST)
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, historyCST)
}

func weekStartCST(t time.Time) time.Time {
	day := dayStartCST(t)
	offset := (int(day.Weekday()) + 6) % 7 // Monday 为 0
	return day.AddDate(0, 0, -offset)
}

// roundHistoryPartitionMigration 把牌局历史拆成三张按 finished_at 分区的表：
// daer_rounds / daer_round_players 摘要按周分区保留 90 天，
// daer_round_actions 回放 blob 按天分区保留 7 天。
// 迁移只保留默认窗口内的数据，更早的摘要与回放在本次迁移中丢弃。
var roundHistoryPartitionMigration = migration{
	version: 14,
	apply:   applyRoundHistoryPartitionMigration,
}

func applyRoundHistoryPartitionMigration(ctx context.Context, tx *sql.Tx) error {
	now := time.Now()
	summaryCutoff := now.AddDate(0, 0, -defaultSummaryRetentionDays)
	replayCutoff := now.AddDate(0, 0, -defaultReplayRetentionDays)

	for _, statement := range []string{
		`ALTER TABLE daer_round_players DROP CONSTRAINT IF EXISTS daer_round_players_round_id_fkey`,
		`ALTER TABLE daer_rounds RENAME TO daer_rounds_old`,
		`ALTER TABLE daer_round_players RENAME TO daer_round_players_old`,
		`CREATE TABLE daer_rounds (
			round_id TEXT NOT NULL,
			room_id TEXT NOT NULL,
			game_mode TEXT NOT NULL DEFAULT '',
			round_no SMALLINT NOT NULL,
			rounds_total SMALLINT NOT NULL,
			dealer_seat SMALLINT NOT NULL,
			reason TEXT NOT NULL DEFAULT '',
			winner_seat SMALLINT NOT NULL DEFAULT -1,
			discarder_seat SMALLINT NOT NULL DEFAULT -1,
			hu_shu SMALLINT NOT NULL DEFAULT 0,
			special TEXT NOT NULL DEFAULT '',
			bao_type TEXT NOT NULL DEFAULT '',
			final_round BOOLEAN NOT NULL DEFAULT FALSE,
			started_at TIMESTAMPTZ NOT NULL,
			finished_at TIMESTAMPTZ NOT NULL,
			competition_id TEXT NOT NULL DEFAULT '',
			actions_count SMALLINT NOT NULL DEFAULT 0
		) PARTITION BY RANGE (finished_at)`,
		`CREATE TABLE daer_round_players (
			round_id TEXT NOT NULL,
			seat SMALLINT NOT NULL,
			user_id INTEGER NOT NULL,
			delta INTEGER NOT NULL DEFAULT 0,
			match_total INTEGER NOT NULL DEFAULT 0,
			is_winner BOOLEAN NOT NULL DEFAULT FALSE,
			finished_at TIMESTAMPTZ NOT NULL
		) PARTITION BY RANGE (finished_at)`,
		`CREATE TABLE daer_round_actions (
			round_id TEXT NOT NULL,
			finished_at TIMESTAMPTZ NOT NULL,
			actions_blob BYTEA NOT NULL
		) PARTITION BY RANGE (finished_at)`,
	} {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return err
		}
	}

	if err := ensurePartitionMeta(ctx, tx); err != nil {
		return err
	}

	summaryStart := weekStartCST(summaryCutoff)
	summaryEnd := weekStartCST(now.AddDate(0, 0, defaultPartitionAheadDays)).AddDate(0, 0, 7)
	for start := summaryStart; start.Before(summaryEnd); start = start.AddDate(0, 0, 7) {
		for _, parent := range []string{roundsParent, playersParent} {
			if err := ensurePartition(ctx, tx, parent, start, start.AddDate(0, 0, 7)); err != nil {
				return err
			}
		}
	}
	replayStart := dayStartCST(replayCutoff)
	replayEnd := dayStartCST(now.AddDate(0, 0, defaultPartitionAheadDays)).AddDate(0, 0, 1)
	for start := replayStart; start.Before(replayEnd); start = start.AddDate(0, 0, 1) {
		if err := ensurePartition(ctx, tx, actionsParent, start, start.AddDate(0, 0, 1)); err != nil {
			return err
		}
	}

	if _, err := tx.ExecContext(ctx, `INSERT INTO daer_rounds (
		round_id, room_id, game_mode, round_no, rounds_total, dealer_seat, reason,
		winner_seat, discarder_seat, hu_shu, special, bao_type, final_round,
		started_at, finished_at, competition_id, actions_count
	) SELECT round_id, room_id, game_mode, round_no, rounds_total, dealer_seat, reason,
		winner_seat, discarder_seat, hu_shu, special, bao_type, final_round,
		started_at, finished_at, competition_id, actions_count
	FROM daer_rounds_old WHERE finished_at >= $1`, summaryCutoff); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO daer_round_players (
		round_id, seat, user_id, delta, match_total, is_winner, finished_at
	) SELECT p.round_id, p.seat, p.user_id, p.delta, p.match_total, p.is_winner, r.finished_at
	FROM daer_round_players_old p
	JOIN daer_rounds_old r ON r.round_id = p.round_id
	WHERE r.finished_at >= $1`, summaryCutoff); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO daer_round_actions (round_id, finished_at, actions_blob)
		SELECT round_id, finished_at, actions_blob FROM daer_rounds_old
		WHERE finished_at >= $1 AND octet_length(actions_blob) > 0`, replayCutoff); err != nil {
		return err
	}

	for _, statement := range []string{
		`DROP TABLE daer_round_players_old`,
		`DROP TABLE daer_rounds_old`,
		`ALTER TABLE daer_rounds ADD PRIMARY KEY (round_id, finished_at)`,
		`CREATE INDEX idx_daer_rounds_finished ON daer_rounds (finished_at DESC)`,
		`CREATE INDEX idx_daer_rounds_room ON daer_rounds (room_id, finished_at DESC)`,
		`CREATE INDEX idx_daer_rounds_competition ON daer_rounds (competition_id, finished_at)
			WHERE competition_id <> ''`,
		`ALTER TABLE daer_round_players ADD PRIMARY KEY (round_id, seat, finished_at)`,
		`CREATE INDEX idx_daer_round_players_user ON daer_round_players (user_id, finished_at DESC)`,
		`ALTER TABLE daer_round_actions ADD PRIMARY KEY (round_id, finished_at)`,
	} {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return err
		}
	}
	return nil
}
