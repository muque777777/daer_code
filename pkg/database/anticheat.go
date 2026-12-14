package database

import (
	"context"
	"encoding/json"
	"strconv"
	"time"
)

// antiCheatSchemaMigration 增加风控提示事件表：仅记录提示，不代表任何处置。
var antiCheatSchemaMigration = migration{version: 18, statements: []string{
	`CREATE TABLE IF NOT EXISTS daer_anti_cheat_events (
		id BIGSERIAL PRIMARY KEY,
		room_id TEXT NOT NULL DEFAULT '',
		session_id TEXT NOT NULL DEFAULT '',
		user_a TEXT NOT NULL,
		user_b TEXT NOT NULL,
		score SMALLINT NOT NULL DEFAULT 0,
		level SMALLINT NOT NULL DEFAULT 0,
		reasons JSONB NOT NULL DEFAULT '[]',
		distance_m DOUBLE PRECISION NOT NULL DEFAULT 0,
		same_ip BOOLEAN NOT NULL DEFAULT FALSE,
		ip_a_masked TEXT NOT NULL DEFAULT '',
		ip_b_masked TEXT NOT NULL DEFAULT '',
		status SMALLINT NOT NULL DEFAULT 0,
		created_at TIMESTAMPTZ NOT NULL DEFAULT now()
	)`,
	`CREATE INDEX IF NOT EXISTS idx_daer_anti_cheat_events_pair
		ON daer_anti_cheat_events (user_a, user_b, created_at DESC)`,
	`CREATE INDEX IF NOT EXISTS idx_daer_anti_cheat_events_created
		ON daer_anti_cheat_events (created_at DESC)`,
}}

// AntiCheatEvent 是一条风控提示记录。
type AntiCheatEvent struct {
	RoomID    string    `json:"room_id"`
	SessionID string    `json:"session_id"`
	UserA     string    `json:"user_a"`
	UserB     string    `json:"user_b"`
	Score     int       `json:"score"`
	Level     int       `json:"level"`
	Reasons   []string  `json:"reasons"`
	DistanceM float64   `json:"distance_m"`
	SameIP    bool      `json:"same_ip"`
	IPAMasked string    `json:"ip_a_masked"`
	IPBMasked string    `json:"ip_b_masked"`
	Status    int       `json:"status"`
	CreatedAt time.Time `json:"created_at"`
}

// PairRiskStats 返回两名玩家最近 days 天内的同桌场次数与被确认作弊次数。
// 非数字用户 ID 直接返回零值，避免风控查询影响房间流程。
func (s *Store) PairRiskStats(ctx context.Context, userA, userB string, days int) (sameRooms, confirmed int, err error) {
	a, errA := strconv.ParseInt(userA, 10, 64)
	b, errB := strconv.ParseInt(userB, 10, 64)
	if errA != nil || errB != nil {
		return 0, 0, nil
	}
	if days <= 0 {
		days = 7
	}
	err = s.db.QueryRowContext(ctx, `
		SELECT count(*) FROM (
			SELECT sp.session_id
			FROM daer_session_players sp
			JOIN daer_sessions ss ON ss.session_id = sp.session_id
			WHERE ss.finished_at >= now() - make_interval(days => $3)
			GROUP BY sp.session_id
			HAVING bool_or(sp.user_id = $1) AND bool_or(sp.user_id = $2)
		) t`, a, b, days).Scan(&sameRooms)
	if err != nil {
		return 0, 0, err
	}
	err = s.db.QueryRowContext(ctx, `
		SELECT count(*)
		FROM daer_anti_cheat_events
		WHERE status = 2
			AND ((user_a = $1 AND user_b = $2) OR (user_a = $2 AND user_b = $1))
			AND created_at >= now() - make_interval(days => $3)`, userA, userB, days).Scan(&confirmed)
	if err != nil {
		return 0, 0, err
	}
	return sameRooms, confirmed, nil
}

// RecordAntiCheatEvent 写入一条风控提示记录。
func (s *Store) RecordAntiCheatEvent(ctx context.Context, ev AntiCheatEvent) error {
	reasons, err := json.Marshal(ev.Reasons)
	if err != nil {
		reasons = []byte("[]")
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO daer_anti_cheat_events
			(room_id, session_id, user_a, user_b, score, level, reasons, distance_m, same_ip, ip_a_masked, ip_b_masked, status)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)`,
		ev.RoomID, ev.SessionID, ev.UserA, ev.UserB, ev.Score, ev.Level, reasons,
		ev.DistanceM, ev.SameIP, ev.IPAMasked, ev.IPBMasked, ev.Status)
	return err
}

// ListAntiCheatEvents 返回最近的风控提示记录，供管理后台查看。
func (s *Store) ListAntiCheatEvents(ctx context.Context, minScore, limit int) ([]AntiCheatEvent, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT room_id, session_id, user_a, user_b, score, level, reasons, distance_m,
			same_ip, ip_a_masked, ip_b_masked, status, created_at
		FROM daer_anti_cheat_events
		WHERE score >= $1
		ORDER BY created_at DESC
		LIMIT $2`, minScore, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	events := make([]AntiCheatEvent, 0, limit)
	for rows.Next() {
		var ev AntiCheatEvent
		var reasons []byte
		if err := rows.Scan(&ev.RoomID, &ev.SessionID, &ev.UserA, &ev.UserB, &ev.Score, &ev.Level,
			&reasons, &ev.DistanceM, &ev.SameIP, &ev.IPAMasked, &ev.IPBMasked, &ev.Status, &ev.CreatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(reasons, &ev.Reasons)
		events = append(events, ev)
	}
	return events, rows.Err()
}
