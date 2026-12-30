package database

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// 比赛相关错误。
var (
	// ErrCompetitionNotFound 表示比赛不存在或已结束。
	ErrCompetitionNotFound = errors.New("competition not found")
	// ErrCompetitionForbidden 表示当前用户无权执行该操作。
	ErrCompetitionForbidden = errors.New("competition forbidden")
	// ErrCompetitionMembership 表示当前用户不是比赛的有效成员。
	ErrCompetitionMembership = errors.New("competition membership required")
	// ErrCompetitionState 表示比赛或申请状态不允许该操作。
	ErrCompetitionState = errors.New("competition state conflict")
)

// CompetitionMemberStatus 取值。
const (
	CompetitionStatusPending  = "pending"
	CompetitionStatusActive   = "active"
	CompetitionStatusLeft     = "left"
	CompetitionStatusRemoved  = "removed"
	CompetitionStatusRejected = "rejected"
)

// Competition 是一场比赛的摘要数据；比赛只用 6 位 ID 标识，不含名称与备注。
type Competition struct {
	CompetitionID string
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

// CompetitionDetail 是比赛详情，Pending 仅对 owner 返回。
type CompetitionDetail struct {
	Summary CompetitionSummary
	Members []CompetitionMember
	Pending []CompetitionMember
}

const competitionColumns = `competition_id, owner_id, created_at, ended_at`

func scanCompetition(row rowScanner) (Competition, error) {
	var c Competition
	var endedAt sql.NullTime
	err := row.Scan(&c.CompetitionID, &c.OwnerID, &c.CreatedAt, &endedAt)
	if endedAt.Valid {
		c.EndedAt = &endedAt.Time
	}
	return c, err
}

// GetCompetition 查询比赛；不存在时返回 ErrCompetitionNotFound。
func (s *Store) GetCompetition(ctx context.Context, competitionID string) (Competition, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+competitionColumns+`
		FROM daer_competitions WHERE competition_id = ?`, competitionID)
	c, err := scanCompetition(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Competition{}, ErrCompetitionNotFound
	}
	return c, err
}

// CreateCompetition 创建比赛并把创建者写入 active 成员。
// competition_id 冲突时返回 ErrCompetitionState，调用方应重新生成。
func (s *Store) CreateCompetition(ctx context.Context, competitionID, ownerID, nickname string) (CompetitionSummary, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return CompetitionSummary{}, err
	}
	defer func() { _ = tx.Rollback() }()

	result, err := tx.ExecContext(ctx, `INSERT INTO daer_competitions (competition_id, owner_id)
		VALUES (?, ?)
		ON DUPLICATE KEY UPDATE competition_id = competition_id`, competitionID, ownerID)
	if err != nil {
		return CompetitionSummary{}, err
	}
	if affected, err := result.RowsAffected(); err != nil {
		return CompetitionSummary{}, err
	} else if affected == 0 {
		return CompetitionSummary{}, ErrCompetitionState
	}

	var createdAt time.Time
	if err = tx.QueryRowContext(ctx, `SELECT created_at FROM daer_competitions
		WHERE competition_id = ?`, competitionID).Scan(&createdAt); err != nil {
		return CompetitionSummary{}, err
	}

	if _, err = tx.ExecContext(ctx, `INSERT INTO daer_competition_members
		(competition_id, user_id, nickname, status, applied_at, joined_at, updated_at)
		VALUES (?, ?, ?, ?, UTC_TIMESTAMP(6), UTC_TIMESTAMP(6), UTC_TIMESTAMP(6))`,
		competitionID, ownerID, nickname, CompetitionStatusActive); err != nil {
		return CompetitionSummary{}, err
	}
	if err = tx.Commit(); err != nil {
		return CompetitionSummary{}, err
	}
	return CompetitionSummary{
		Competition: Competition{CompetitionID: competitionID, OwnerID: ownerID, CreatedAt: createdAt},
		MyRole:      "owner", MemberCount: 1,
	}, nil
}

// ListCompetitions 返回用户可见的比赛：自己是 owner，或状态为 active / pending。
func (s *Store) ListCompetitions(ctx context.Context, userID string) ([]CompetitionSummary, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT c.competition_id, c.owner_id, c.created_at, COALESCE(m.status, ''),
			(SELECT COUNT(*) FROM daer_competition_members a
				WHERE a.competition_id = c.competition_id AND a.status = 'active'),
			(SELECT COUNT(*) FROM daer_competition_members p
				WHERE p.competition_id = c.competition_id AND p.status = 'pending')
		FROM daer_competitions c
		LEFT JOIN daer_competition_members m
			ON m.competition_id = c.competition_id AND m.user_id = ?
		WHERE c.ended_at IS NULL AND (c.owner_id = ? OR m.status IN ('active', 'pending'))
		ORDER BY c.created_at DESC`, userID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []CompetitionSummary
	for rows.Next() {
		var item CompetitionSummary
		var membership string
		if err = rows.Scan(&item.CompetitionID, &item.OwnerID, &item.CreatedAt, &membership,
			&item.MemberCount, &item.PendingCount); err != nil {
			return nil, err
		}
		switch {
		case item.OwnerID == userID:
			item.MyRole = "owner"
		case membership == CompetitionStatusActive:
			item.MyRole = "member"
		default:
			item.MyRole = "applicant"
		}
		if item.MyRole != "owner" {
			item.PendingCount = 0
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

// GetCompetitionDetail 查询比赛详情；仅 owner 与 active 成员可见。
func (s *Store) GetCompetitionDetail(ctx context.Context, competitionID, userID string) (*CompetitionDetail, error) {
	comp, err := s.GetCompetition(ctx, competitionID)
	if err != nil {
		return nil, err
	}
	if comp.EndedAt != nil {
		return nil, ErrCompetitionNotFound
	}

	var membership string
	err = s.db.QueryRowContext(ctx, `SELECT status FROM daer_competition_members
		WHERE competition_id = ? AND user_id = ?`, competitionID, userID).Scan(&membership)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	isOwner := comp.OwnerID == userID
	if !isOwner && membership != CompetitionStatusActive {
		return nil, ErrCompetitionMembership
	}

	detail := &CompetitionDetail{Summary: CompetitionSummary{
		Competition: comp,
		MyRole:      "member",
	}}
	if isOwner {
		detail.Summary.MyRole = "owner"
	}

	members, err := s.competitionMembers(ctx, competitionID, CompetitionStatusActive)
	if err != nil {
		return nil, err
	}
	detail.Members = members
	detail.Summary.MemberCount = len(members)
	if isOwner {
		pending, err := s.competitionMembers(ctx, competitionID, CompetitionStatusPending)
		if err != nil {
			return nil, err
		}
		detail.Pending = pending
		detail.Summary.PendingCount = len(pending)
	}
	return detail, nil
}

func (s *Store) competitionMembers(ctx context.Context, competitionID, status string) ([]CompetitionMember, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT user_id, nickname, joined_at
		FROM daer_competition_members
		WHERE competition_id = ? AND status = ?
		ORDER BY COALESCE(joined_at, applied_at), user_id`, competitionID, status)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	members := make([]CompetitionMember, 0, 8)
	for rows.Next() {
		var m CompetitionMember
		var joinedAt sql.NullTime
		if err = rows.Scan(&m.UserID, &m.Nickname, &joinedAt); err != nil {
			return nil, err
		}
		if joinedAt.Valid {
			m.JoinedAt = &joinedAt.Time
		}
		m.Status = status
		members = append(members, m)
	}
	return members, rows.Err()
}

// ApplyCompetition 申请加入比赛；已是成员时原样返回当前状态。
func (s *Store) ApplyCompetition(ctx context.Context, competitionID, userID string) (string, error) {
	comp, err := s.GetCompetition(ctx, competitionID)
	if err != nil {
		return "", err
	}
	if comp.EndedAt != nil {
		return "", ErrCompetitionNotFound
	}

	var status string
	err = s.db.QueryRowContext(ctx, `SELECT status FROM daer_competition_members
		WHERE competition_id = ? AND user_id = ?`, competitionID, userID).Scan(&status)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if status == CompetitionStatusActive || status == CompetitionStatusPending {
		return status, nil
	}

	var nickname string
	_ = s.db.QueryRowContext(ctx, `SELECT nickname FROM daer_users WHERE user_id = ?`, userID).Scan(&nickname)
	// MySQL 不支持 ON DUPLICATE KEY UPDATE 的 WHERE 过滤，用 IF 按旧状态保留 active/pending。
	// 赋值自左向右生效，status 必须最后赋值，前面的条件才能读到旧值。
	result, err := s.db.ExecContext(ctx, `INSERT INTO daer_competition_members
		(competition_id, user_id, nickname, status, applied_at, joined_at, updated_at)
		VALUES (?, ?, ?, ?, UTC_TIMESTAMP(6), NULL, UTC_TIMESTAMP(6)) AS new
		ON DUPLICATE KEY UPDATE
			nickname = IF(daer_competition_members.status IN ('left', 'removed', 'rejected'),
				new.nickname, daer_competition_members.nickname),
			applied_at = IF(daer_competition_members.status IN ('left', 'removed', 'rejected'),
				new.applied_at, daer_competition_members.applied_at),
			joined_at = IF(daer_competition_members.status IN ('left', 'removed', 'rejected'),
				NULL, daer_competition_members.joined_at),
			updated_at = IF(daer_competition_members.status IN ('left', 'removed', 'rejected'),
				new.updated_at, daer_competition_members.updated_at),
			status = IF(daer_competition_members.status IN ('left', 'removed', 'rejected'),
				new.status, daer_competition_members.status)`,
		competitionID, userID, nickname, CompetitionStatusPending)
	if err != nil {
		return "", err
	}
	if affected, err := result.RowsAffected(); err == nil && affected == 0 {
		return "", ErrCompetitionState
	}
	return CompetitionStatusPending, nil
}

// ReviewCompetition 由 owner 审批一条 pending 申请。
func (s *Store) ReviewCompetition(ctx context.Context, competitionID, ownerID, targetID string, approve bool) (string, error) {
	comp, err := s.GetCompetition(ctx, competitionID)
	if err != nil {
		return "", err
	}
	if comp.OwnerID != ownerID {
		return "", ErrCompetitionForbidden
	}
	if comp.EndedAt != nil {
		return "", ErrCompetitionNotFound
	}
	if targetID == "" || targetID == ownerID {
		return "", ErrCompetitionState
	}

	next := CompetitionStatusRejected
	if approve {
		next = CompetitionStatusActive
	}
	result, err := s.db.ExecContext(ctx, `UPDATE daer_competition_members
		SET status = ?, joined_at = CASE WHEN ? THEN UTC_TIMESTAMP(6) ELSE NULL END, updated_at = UTC_TIMESTAMP(6)
		WHERE competition_id = ? AND user_id = ? AND status = 'pending'`,
		next, approve, competitionID, targetID)
	if err != nil {
		return "", err
	}
	if affected, err := result.RowsAffected(); err == nil && affected == 0 {
		return "", ErrCompetitionState
	}
	return next, nil
}

// EndCompetition 结束比赛，仅 owner 可操作。
func (s *Store) EndCompetition(ctx context.Context, competitionID, ownerID string) error {
	result, err := s.db.ExecContext(ctx, `UPDATE daer_competitions SET ended_at = UTC_TIMESTAMP(6)
		WHERE competition_id = ? AND owner_id = ? AND ended_at IS NULL`, competitionID, ownerID)
	if err != nil {
		return err
	}
	if affected, err := result.RowsAffected(); err == nil && affected == 0 {
		comp, getErr := s.GetCompetition(ctx, competitionID)
		if getErr != nil {
			return getErr
		}
		if comp.OwnerID != ownerID {
			return ErrCompetitionForbidden
		}
		return ErrCompetitionState
	}
	return nil
}

// LeaveCompetition 成员主动退出；owner 不能退出。
func (s *Store) LeaveCompetition(ctx context.Context, competitionID, userID string) error {
	comp, err := s.GetCompetition(ctx, competitionID)
	if err != nil {
		return err
	}
	if comp.OwnerID == userID {
		return ErrCompetitionForbidden
	}
	result, err := s.db.ExecContext(ctx, `UPDATE daer_competition_members
		SET status = 'left', updated_at = UTC_TIMESTAMP(6)
		WHERE competition_id = ? AND user_id = ? AND status = 'active'`, competitionID, userID)
	if err != nil {
		return err
	}
	if affected, err := result.RowsAffected(); err == nil && affected == 0 {
		return ErrCompetitionMembership
	}
	return nil
}

// RemoveCompetitionMember 由 owner 移除一名成员。
func (s *Store) RemoveCompetitionMember(ctx context.Context, competitionID, ownerID, targetID string) error {
	comp, err := s.GetCompetition(ctx, competitionID)
	if err != nil {
		return err
	}
	if comp.OwnerID != ownerID {
		return ErrCompetitionForbidden
	}
	if targetID == "" || targetID == ownerID {
		return ErrCompetitionState
	}
	result, err := s.db.ExecContext(ctx, `UPDATE daer_competition_members
		SET status = 'removed', updated_at = UTC_TIMESTAMP(6)
		WHERE competition_id = ? AND user_id = ? AND status IN ('active', 'pending')`,
		competitionID, targetID)
	if err != nil {
		return err
	}
	if affected, err := result.RowsAffected(); err == nil && affected == 0 {
		return ErrCompetitionMembership
	}
	return nil
}

// IsCompetitionMember 报告用户是否是比赛的有效成员。
func (s *Store) IsCompetitionMember(ctx context.Context, competitionID, userID string) (bool, error) {
	var exists bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM daer_competition_members m
		JOIN daer_competitions c ON c.competition_id = m.competition_id
		WHERE m.competition_id = ? AND m.user_id = ?
			AND m.status = 'active' AND c.ended_at IS NULL)`, competitionID, userID).Scan(&exists)
	return exists, err
}

// IsCompetitionOwner 报告用户是否是比赛拥有者。
func (s *Store) IsCompetitionOwner(ctx context.Context, competitionID, userID string) (bool, error) {
	comp, err := s.GetCompetition(ctx, competitionID)
	if err != nil {
		return false, err
	}
	return comp.OwnerID == userID, nil
}

// CompetitionLeaderboard 按累计净得分统计比赛参与者在时间段内的表现。
func (s *Store) CompetitionLeaderboard(ctx context.Context, competitionID string, start, end time.Time) ([]CompetitionLeaderboardEntry, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT p.user_id, COALESCE(MAX(u.nickname), ''),
			COUNT(*), COUNT(CASE WHEN p.is_winner = 1 THEN 1 END), COALESCE(SUM(p.delta), 0)
		FROM daer_round_players p
		JOIN daer_rounds r ON r.round_id = p.round_id AND r.finished_at = p.finished_at
		LEFT JOIN daer_users u ON u.user_id = p.user_id
		WHERE r.competition_id = ? AND r.finished_at >= ? AND r.finished_at < ?
			AND COALESCE(u.is_bot, 0) = 0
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
