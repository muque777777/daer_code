package database

import (
	"context"
	"sort"
	"time"
)

// adminMetricsMigration 建立管理后台的指标桶表与充值查询索引。
var adminMetricsMigration = migration{version: 10, statements: []string{
	`CREATE TABLE IF NOT EXISTS daer_metric_buckets (
		bucket_at TIMESTAMPTZ NOT NULL,
		metric TEXT NOT NULL,
		sample_count INTEGER NOT NULL DEFAULT 0,
		value_sum DOUBLE PRECISION NOT NULL DEFAULT 0,
		value_max DOUBLE PRECISION NOT NULL DEFAULT 0,
		counter_total BIGINT NOT NULL DEFAULT 0,
		PRIMARY KEY (bucket_at, metric)
	)`,
	`CREATE INDEX IF NOT EXISTS idx_daer_metric_buckets_time
		ON daer_metric_buckets (bucket_at)`,
	`CREATE INDEX IF NOT EXISTS idx_daer_payment_orders_paid_at
		ON daer_payment_orders (paid_at) WHERE status = 'paid'`,
	`CREATE INDEX IF NOT EXISTS idx_daer_payment_orders_user_paid
		ON daer_payment_orders (user_id, paid_at DESC)`,
	`CREATE INDEX IF NOT EXISTS idx_daer_diamond_ledger_created
		ON daer_diamond_ledger (created_at DESC)`,
}}

// adminQueryIndexMigration 为管理后台的列表与趋势查询补索引，并尽力启用昵称模糊搜索索引。
// pg_trgm 需要扩展权限；无权限时跳过，不影响其他迁移。
var adminQueryIndexMigration = migration{version: 12, statements: []string{
	`CREATE INDEX IF NOT EXISTS idx_daer_users_last_login
		ON daer_users (last_login_at DESC)`,
	`CREATE INDEX IF NOT EXISTS idx_daer_rounds_finished
		ON daer_rounds (finished_at DESC, round_id DESC)`,
	`DO $$ BEGIN
		CREATE EXTENSION IF NOT EXISTS pg_trgm;
	EXCEPTION WHEN insufficient_privilege THEN NULL; END $$`,
	`DO $$ BEGIN
		IF EXISTS (SELECT 1 FROM pg_extension WHERE extname = 'pg_trgm') THEN
			CREATE INDEX IF NOT EXISTS idx_daer_users_nickname_trgm
				ON daer_users USING gin (nickname gin_trgm_ops);
		END IF;
	EXCEPTION WHEN insufficient_privilege THEN NULL; END $$`,
}}

// MetricPoint 是管理后台趋势图上的一个聚合点。
type MetricPoint struct {
	Time        time.Time `json:"time"`
	OnlineUsers float64   `json:"online_users"`
	OnlinePeak  int64     `json:"online_peak"`
	// LobbyUsers/RoomUsers 为 null 表示该时间段没有拆分数据（功能上线前的历史桶）。
	LobbyUsers     *float64 `json:"lobby_users"`
	RoomUsers      *float64 `json:"room_users"`
	Rooms          float64  `json:"rooms"`
	RoomsPeak      int64    `json:"rooms_peak"`
	Requests       int64    `json:"requests"`
	RequestsPerMin float64  `json:"requests_per_min"`
	Samples        int      `json:"samples"`
}

// 指标名与 metricLocation 用于把桶对齐到运营所在的本地时区。
const (
	metricOnline   = "online_users"
	metricLobby    = "online_lobby"
	metricRoom     = "online_room"
	metricRooms    = "rooms"
	metricRequests = "requests"
)

var metricLocation = func() *time.Location {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return time.FixedZone("CST", 8*3600)
	}
	return loc
}()

// RecordMetricSample 把一次全集群采样累加到当前分钟桶。
// framesTotal 是各节点上行帧累计值之和，查询时用相邻桶差值得到请求速率。
func (s *Store) RecordMetricSample(ctx context.Context, at time.Time,
	onlineUsers, lobbyUsers, roomUsers, rooms int, framesTotal uint64) error {
	bucket := at.UTC().Truncate(time.Minute)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	gauges := []struct {
		metric string
		value  float64
	}{
		{metricOnline, float64(onlineUsers)},
		{metricLobby, float64(lobbyUsers)},
		{metricRoom, float64(roomUsers)},
		{metricRooms, float64(rooms)},
	}
	for _, gauge := range gauges {
		if _, err = tx.ExecContext(ctx, `INSERT INTO daer_metric_buckets
			(bucket_at, metric, sample_count, value_sum, value_max, counter_total)
			VALUES ($1, $2, 1, $3, $3, 0)
			ON CONFLICT (bucket_at, metric) DO UPDATE SET
				sample_count = daer_metric_buckets.sample_count + 1,
				value_sum = daer_metric_buckets.value_sum + EXCLUDED.value_sum,
				value_max = GREATEST(daer_metric_buckets.value_max, EXCLUDED.value_max)`,
			bucket, gauge.metric, gauge.value); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO daer_metric_buckets
		(bucket_at, metric, sample_count, value_sum, value_max, counter_total)
		VALUES ($1, $2, 1, 0, 0, $3)
		ON CONFLICT (bucket_at, metric) DO UPDATE SET
			sample_count = daer_metric_buckets.sample_count + 1,
			counter_total = EXCLUDED.counter_total`,
		bucket, metricRequests, int64(framesTotal)); err != nil {
		return err
	}
	return tx.Commit()
}

// DeleteMetricBucketsBefore 分批清理保留期之外的指标桶，避免单条大 DELETE 长时间持锁。
func (s *Store) DeleteMetricBucketsBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	const batchSize = 5000
	var total int64
	for {
		result, err := s.db.ExecContext(ctx, `DELETE FROM daer_metric_buckets
			WHERE ctid IN (
				SELECT ctid FROM daer_metric_buckets WHERE bucket_at < $1 LIMIT $2
			)`, cutoff, batchSize)
		if err != nil {
			return total, err
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return total, err
		}
		total += affected
		if affected < batchSize {
			return total, nil
		}
		if err := ctx.Err(); err != nil {
			return total, err
		}
	}
}

type rawMetricRow struct {
	at      time.Time
	metric  string
	samples int
	sum     float64
	max     float64
	counter int64
}

// QueryMetricSeries 查询 [from, to) 的指标趋势，并按 granularity 聚合。
// 基础数据是 1 分钟桶；请求数用相邻桶累计值差值计算，节点重启导致计数回退时按 0 处理。
func (s *Store) QueryMetricSeries(ctx context.Context, granularity time.Duration, from, to time.Time) ([]MetricPoint, error) {
	if granularity <= 0 {
		granularity = time.Minute
	}
	if !to.After(from) {
		return []MetricPoint{}, nil
	}
	rawFrom := from.Add(-time.Minute)
	rows, err := s.db.QueryContext(ctx, `SELECT bucket_at, metric, sample_count, value_sum, value_max, counter_total
		FROM daer_metric_buckets
		WHERE bucket_at >= $1 AND bucket_at < $2
		ORDER BY bucket_at, metric`, rawFrom, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	raw := make([]rawMetricRow, 0, 256)
	for rows.Next() {
		var item rawMetricRow
		if err = rows.Scan(&item.at, &item.metric, &item.samples, &item.sum, &item.max, &item.counter); err != nil {
			return nil, err
		}
		raw = append(raw, item)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return aggregateMetricRows(raw, granularity, from, to), nil
}

type metricBucket struct {
	at             time.Time
	onlineSum      float64
	onlineSamples  int
	onlinePeak     float64
	lobbySum       float64
	lobbySamples   int
	roomSum        float64
	roomSamples    int
	roomsSum       float64
	roomsSamples   int
	roomsPeak      float64
	requests       int64
	requestSamples int
}

func aggregateMetricRows(raw []rawMetricRow, granularity time.Duration, from, to time.Time) []MetricPoint {
	buckets := make(map[int64]*metricBucket)
	var prevCounter int64
	var haveCounter bool

	for _, row := range raw {
		at := bucketStart(row.at, granularity)
		if at.Before(bucketStart(from, granularity)) {
			// 仅用于给请求数提供基线，不进入结果。
			if row.metric == metricRequests {
				prevCounter, haveCounter = row.counter, true
			}
			continue
		}
		bucket := buckets[at.UnixNano()]
		if bucket == nil {
			bucket = &metricBucket{at: at}
			buckets[at.UnixNano()] = bucket
		}
		switch row.metric {
		case metricOnline:
			bucket.onlineSum += row.sum
			bucket.onlineSamples += row.samples
			bucket.onlinePeak = maxFloat(bucket.onlinePeak, row.max)
		case metricLobby:
			bucket.lobbySum += row.sum
			bucket.lobbySamples += row.samples
		case metricRoom:
			bucket.roomSum += row.sum
			bucket.roomSamples += row.samples
		case metricRooms:
			bucket.roomsSum += row.sum
			bucket.roomsSamples += row.samples
			bucket.roomsPeak = maxFloat(bucket.roomsPeak, row.max)
		case metricRequests:
			delta := int64(0)
			if haveCounter {
				if row.counter >= prevCounter {
					delta = row.counter - prevCounter
				} else {
					// 节点重启后累计值归零，本次采样整体计为增量。
					delta = row.counter
				}
			}
			prevCounter, haveCounter = row.counter, true
			bucket.requests += delta
			bucket.requestSamples += row.samples
		}
	}

	points := make([]MetricPoint, 0, len(buckets))
	for _, bucket := range buckets {
		point := MetricPoint{
			Time:       bucket.at,
			OnlinePeak: int64(bucket.onlinePeak),
			RoomsPeak:  int64(bucket.roomsPeak),
			Samples:    maxInt(bucket.onlineSamples, maxInt(bucket.roomsSamples, bucket.requestSamples)),
		}
		if bucket.onlineSamples > 0 {
			point.OnlineUsers = bucket.onlineSum / float64(bucket.onlineSamples)
		}
		if bucket.lobbySamples > 0 {
			value := bucket.lobbySum / float64(bucket.lobbySamples)
			point.LobbyUsers = &value
		}
		if bucket.roomSamples > 0 {
			value := bucket.roomSum / float64(bucket.roomSamples)
			point.RoomUsers = &value
		}
		if bucket.roomsSamples > 0 {
			point.Rooms = bucket.roomsSum / float64(bucket.roomsSamples)
		}
		point.Requests = bucket.requests
		if minutes := bucketMinutes(bucket.at, granularity, to); minutes > 0 {
			point.RequestsPerMin = float64(bucket.requests) / minutes
		}
		points = append(points, point)
	}
	sort.Slice(points, func(i, j int) bool { return points[i].Time.Before(points[j].Time) })
	return points
}

// bucketStart 把时间对齐到桶起点；日为单位的桶按本地零点对齐。
func bucketStart(at time.Time, granularity time.Duration) time.Time {
	if granularity >= 24*time.Hour {
		local := at.In(metricLocation)
		return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, metricLocation)
	}
	return at.UTC().Truncate(granularity)
}

// bucketMinutes 返回当前桶的有效分钟数；末尾未写满的桶按已覆盖时长计算。
func bucketMinutes(at time.Time, granularity time.Duration, to time.Time) float64 {
	minutes := granularity.Minutes()
	if end := at.Add(granularity); end.After(to) {
		if covered := to.Sub(at).Minutes(); covered > 0.1 {
			minutes = covered
		}
	}
	return minutes
}

func maxFloat(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
