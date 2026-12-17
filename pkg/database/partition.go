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

	// pmaxPartition 是兜底分区；新分区通过 REORGANIZE pmax 分裂出来。
	pmaxPartition = "pmax"
)

// historyPartitionLockName 串行化分区 DDL，避免多节点同时建/删分区。
const historyPartitionLockName = "daer_history_partition"

// 中国标准时间固定 UTC+8，用于把“天/周”边界对齐到北京时间；
// DATETIME 存 UTC，分区边界在落库前统一转换为 UTC。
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
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	return withNamedLock(ctx, conn, historyPartitionLockName, func() error {
		return ensurePartitionWindow(ctx, conn, s.retention, now)
	})
}

// ensurePartitionWindow 按保留窗口预建周/日分区并清理过期分区。
// exec 需已持有 daer_history_partition 命名锁。
func ensurePartitionWindow(ctx context.Context, exec sqlExecer, r HistoryRetention, now time.Time) error {
	r = r.normalized()
	if err := ensurePartitionMeta(ctx, exec); err != nil {
		return err
	}

	summaryStart := weekStartCST(now.AddDate(0, 0, -r.SummaryDays))
	summaryEnd := weekStartCST(now.AddDate(0, 0, r.AheadDays)).AddDate(0, 0, 7)
	for start := summaryStart; start.Before(summaryEnd); start = start.AddDate(0, 0, 7) {
		for _, parent := range []string{roundsParent, playersParent} {
			if err := ensureRangePartition(ctx, exec, parent, start, start.AddDate(0, 0, 7)); err != nil {
				return err
			}
		}
	}

	replayStart := dayStartCST(now.AddDate(0, 0, -r.ReplayDays))
	replayEnd := dayStartCST(now.AddDate(0, 0, r.AheadDays)).AddDate(0, 0, 1)
	for start := replayStart; start.Before(replayEnd); start = start.AddDate(0, 0, 1) {
		if err := ensureRangePartition(ctx, exec, actionsParent, start, start.AddDate(0, 0, 1)); err != nil {
			return err
		}
	}

	// 开局牌堆只用于后台按 round_id 复用，保留期与摘要一致。
	if _, err := exec.ExecContext(ctx, `DELETE FROM daer_round_deals WHERE created_at < ?`,
		now.AddDate(0, 0, -r.SummaryDays)); err != nil {
		return err
	}

	if err := dropExpiredPartitions(ctx, exec, roundsParent, now.AddDate(0, 0, -r.SummaryDays)); err != nil {
		return err
	}
	if err := dropExpiredPartitions(ctx, exec, playersParent, now.AddDate(0, 0, -r.SummaryDays)); err != nil {
		return err
	}
	return dropExpiredPartitions(ctx, exec, actionsParent, now.AddDate(0, 0, -r.ReplayDays))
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
	missing := false
	for _, key := range keys {
		if !s.partitionReady[key] {
			missing = true
			break
		}
	}
	s.partitionMu.Unlock()
	if !missing {
		return nil
	}

	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()

	err = withNamedLock(ctx, conn, historyPartitionLockName, func() error {
		if err := ensurePartitionMeta(ctx, conn); err != nil {
			return err
		}
		if err := ensureRangePartition(ctx, conn, roundsParent, week, week.AddDate(0, 0, 7)); err != nil {
			return err
		}
		if err := ensureRangePartition(ctx, conn, playersParent, week, week.AddDate(0, 0, 7)); err != nil {
			return err
		}
		return ensureRangePartition(ctx, conn, actionsParent, day, day.AddDate(0, 0, 1))
	})
	if err != nil {
		return err
	}

	s.partitionMu.Lock()
	for _, key := range keys {
		s.partitionReady[key] = true
	}
	s.partitionMu.Unlock()
	return nil
}

func ensurePartitionMeta(ctx context.Context, exec sqlExecer) error {
	if _, err := exec.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS `+partitionMetaTable+` (
		partition_name VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
		parent_table VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
		period_start DATETIME(6) NOT NULL,
		period_end DATETIME(6) NOT NULL,
		created_at DATETIME(6) NOT NULL DEFAULT (UTC_TIMESTAMP(6)),
		PRIMARY KEY (partition_name)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`); err != nil {
		return err
	}
	return ensureIndex(ctx, exec, indexSpec{
		table: partitionMetaTable,
		name:  "idx_daer_history_partitions_parent_end",
		ddl:   `CREATE INDEX idx_daer_history_partitions_parent_end ON ` + partitionMetaTable + ` (parent_table, period_end)`,
	})
}

// ensureRangePartition 在表的高端分裂 pmax，补出一个 [start, end) 分区。
// MySQL 只能从最后一个分区向上追加，因此早于已有分区的区间直接跳过。
func ensureRangePartition(ctx context.Context, exec sqlExecer, parent string, start, end time.Time) error {
	name := partitionName(parent, start)
	var exists int
	if err := exec.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM `+partitionMetaTable+` WHERE partition_name = ?`, name).Scan(&exists); err != nil {
		return err
	}
	if exists > 0 {
		return nil
	}

	var maxEnd sql.NullTime
	if err := exec.QueryRowContext(ctx,
		`SELECT MAX(period_end) FROM `+partitionMetaTable+` WHERE parent_table = ?`, parent).Scan(&maxEnd); err != nil {
		return err
	}
	// 已有分区已覆盖到 end 之后，说明该区间落在历史缺口或更早窗口，跳过。
	if maxEnd.Valid && !end.After(maxEnd.Time) {
		return nil
	}

	ddl := fmt.Sprintf(`ALTER TABLE %s REORGANIZE PARTITION %s INTO (
		PARTITION %s VALUES LESS THAN ('%s'),
		PARTITION %s VALUES LESS THAN (MAXVALUE)
	)`, parent, pmaxPartition, name, partitionBoundary(end), pmaxPartition)
	if _, err := exec.ExecContext(ctx, ddl); err != nil {
		return err
	}
	_, err := exec.ExecContext(ctx, `INSERT INTO `+partitionMetaTable+`
		(partition_name, parent_table, period_start, period_end)
		VALUES (?, ?, ?, ?) ON DUPLICATE KEY UPDATE partition_name = partition_name`,
		name, parent, start.UTC(), end.UTC())
	return err
}

func dropExpiredPartitions(ctx context.Context, exec sqlExecer, parent string, cutoff time.Time) error {
	rows, err := exec.QueryContext(ctx, `SELECT partition_name FROM `+partitionMetaTable+`
		WHERE parent_table = ? AND period_end <= ?`, parent, cutoff)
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
		if _, err = exec.ExecContext(ctx, `ALTER TABLE `+parent+` DROP PARTITION `+name); err != nil {
			return err
		}
		if _, err = exec.ExecContext(ctx,
			`DELETE FROM `+partitionMetaTable+` WHERE partition_name = ?`, name); err != nil {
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

// partitionBoundary 把分界时刻格式化为 UTC 的 DATETIME 字面量；
// finished_at 列存 UTC，边界必须与之同一时区。
func partitionBoundary(t time.Time) string {
	return t.UTC().Format("2006-01-02 15:04:05")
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
