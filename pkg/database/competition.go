package database

import (
	"context"
	"time"
)

// Competition 是一场比赛的摘要数据；比赛本身以 Nakama Group 为准。
type Competition struct {
	CompetitionID string
	Name          string
	Note          string
	OwnerID       string
	CreatedAt     time.Time
	EndedAt       *time.Time
}

// CompetitionMember 是比赛成员或申请人。
type CompetitionMember struct {
	UserID   string
	Nickname string
	Status   string
	JoinedAt *time.Time
}

// CompetitionSummary 是比赛列表摘要。
type CompetitionSummary struct {
	Competition
	MyRole       string // owner / member / applicant
	MemberCount  int
	PendingCount int
}

// CompetitionLeaderboardEntry 是排行榜中的一行。
type CompetitionLeaderboardEntry struct {
	UserID   string
	Nickname string
	Rounds   int
	Wins     int
	NetScore int
}

// CompetitionLeaderboard 按累计净得分统计比赛参与者在时间段内的表现。
func (s *Store) CompetitionLeaderboard(ctx context.Context, competitionID string, start, end time.Time) ([]CompetitionLeaderboardEntry, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT p.user_id, MAX(p.nickname),
			COUNT(*), COUNT(*) FILTER (WHERE p.is_winner), COALESCE(SUM(p.delta), 0)
		FROM daer_round_players p
		JOIN daer_rounds r ON r.round_id = p.round_id
		WHERE r.competition_id = $1 AND r.finished_at >= $2 AND r.finished_at < $3
		GROUP BY p.user_id
		ORDER BY 5 DESC, 4 DESC, 3 ASC, p.user_id
		LIMIT 200`, competitionID, start, end)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var entries []CompetitionLeaderboardEntry
	for rows.Next() {
		var e CompetitionLeaderboardEntry
		if err = rows.Scan(&e.UserID, &e.Nickname, &e.Rounds, &e.Wins, &e.NetScore); err != nil {
			return nil, err
		}
		entries = append(entries, e)
	}
	return entries, rows.Err()
}
