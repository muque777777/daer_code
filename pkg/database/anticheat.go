package database

import (
	"context"
	"encoding/json"
	"strconv"
	"time"
)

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
		SELECT COUNT(*) FROM (
			SELECT sp.session_id
			FROM daer_session_players sp
			JOIN daer_sessions ss ON ss.session_id = sp.session_id
			WHERE ss.finished_at >= UTC_TIMESTAMP(6) - INTERVAL `+strconv.Itoa(days)+` DAY
			GROUP BY sp.session_id
			HAVING MAX(sp.user_id = ?) = 1 AND MAX(sp.user_id = ?) = 1
		) t`, a, b).Scan(&sameRooms)
	if err != nil {
		return 0, 0, err
	}
	err = s.db.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM daer_anti_cheat_events
		WHERE status = 2
			AND ((user_a = ? AND user_b = ?) OR (user_a = ? AND user_b = ?))
			AND created_at >= UTC_TIMESTAMP(6) - INTERVAL `+strconv.Itoa(days)+` DAY`,
		userA, userB, userB, userA).Scan(&confirmed)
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
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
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
		WHERE score >= ?
		ORDER BY created_at DESC
		LIMIT ?`, minScore, limit)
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
