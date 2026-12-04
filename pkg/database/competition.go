package database

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// ErrCompetitionNotFound 表示比赛不存在、已结束或当前用户不可见。
var ErrCompetitionNotFound = errors.New("competition not found")

// ErrCompetitionForbidden 表示当前用户没有执行该比赛操作的权限。
var ErrCompetitionForbidden = errors.New("competition forbidden")

// ErrCompetitionMemberNotFound 表示目标用户不是该比赛的成员。
var ErrCompetitionMemberNotFound = errors.New("competition member not found")

// ErrCompetitionNotPending 表示目标申请已被处理，不能再审批。
var ErrCompetitionNotPending = errors.New("competition member not pending")

// Competition 是一场比赛。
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

// CreateCompetition 写入比赛与拥有者成员记录；ID 冲突时返回 inserted=false。
func (s *Store) CreateCompetition(ctx context.Context, comp Competition, ownerNickname string) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()

	result, err := tx.ExecContext(ctx, `INSERT INTO daer_competitions (
		competition_id, name, note, owner_id, created_at
	) VALUES ($1,$2,$3,$4,now()) ON CONFLICT (competition_id) DO NOTHING`,
		comp.CompetitionID, comp.Name, comp.Note, comp.OwnerID)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if affected == 0 {
		return false, nil
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO daer_competition_members (
		competition_id, user_id, nickname, status, applied_at, joined_at, updated_at
	) VALUES ($1,$2,$3,'active',now(),now(),now())
	ON CONFLICT (competition_id, user_id) DO UPDATE
	SET status='active', joined_at=now(), updated_at=now()`,
		comp.CompetitionID, comp.OwnerID, ownerNickname); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// GetActiveCompetition 查询未结束的比赛。
func (s *Store) GetActiveCompetition(ctx context.Context, competitionID string) (*Competition, error) {
	var comp Competition
	err := s.db.QueryRowContext(ctx, `SELECT competition_id, name, note, owner_id, created_at
		FROM daer_competitions WHERE competition_id = $1 AND ended_at IS NULL`, competitionID).
		Scan(&comp.CompetitionID, &comp.Name, &comp.Note, &comp.OwnerID, &comp.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrCompetitionNotFound
	}
	if err != nil {
		return nil, err
	}
	return &comp, nil
}

// EndCompetition 由拥有者结束比赛；重复结束返回 false。
func (s *Store) EndCompetition(ctx context.Context, competitionID, ownerID string) (bool, error) {
	result, err := s.db.ExecContext(ctx, `UPDATE daer_competitions
		SET ended_at = now()
		WHERE competition_id = $1 AND owner_id = $2 AND ended_at IS NULL`, competitionID, ownerID)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if affected == 0 {
		owner, _, _, stateErr := s.competitionMemberState(ctx, competitionID, "")
		if stateErr != nil {
			return false, stateErr
		}
		if owner != ownerID {
			return false, ErrCompetitionForbidden
		}
		// 已结束（含并发重复结束）：结束操作幂等，重复调用视为成功。
		return true, nil
	}
	return true, nil
}

// ApplyCompetitionMember 提交加入申请；已是成员返回 active，已有申请返回 pending。
func (s *Store) ApplyCompetitionMember(ctx context.Context, competitionID, userID, nickname string) (string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()

	var endedAt sql.NullTime
	err = tx.QueryRowContext(ctx, `SELECT ended_at FROM daer_competitions
		WHERE competition_id = $1 FOR UPDATE`, competitionID).Scan(&endedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrCompetitionNotFound
	}
	if err != nil {
		return "", err
	}
	if endedAt.Valid {
		return "", ErrCompetitionNotFound
	}

	var status string
	err = tx.QueryRowContext(ctx, `SELECT status FROM daer_competition_members
		WHERE competition_id = $1 AND user_id = $2`, competitionID, userID).Scan(&status)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if status == "active" || status == "pending" {
		return status, tx.Commit()
	}

	if _, err = tx.ExecContext(ctx, `INSERT INTO daer_competition_members (
		competition_id, user_id, nickname, status, applied_at, updated_at
	) VALUES ($1,$2,$3,'pending',now(),now())
	ON CONFLICT (competition_id, user_id) DO UPDATE
	SET status='pending', nickname=EXCLUDED.nickname, applied_at=now(), updated_at=now()`,
		competitionID, userID, nickname); err != nil {
		return "", err
	}
	return "pending", tx.Commit()
}

// ReviewCompetitionMember 由拥有者同意或拒绝一条 pending 申请。
func (s *Store) ReviewCompetitionMember(ctx context.Context, competitionID, ownerID, userID string, approve bool) (string, error) {
	status := "rejected"
	if approve {
		status = "active"
	}
	result, err := s.db.ExecContext(ctx, `UPDATE daer_competition_members m
		SET status = $4,
			joined_at = CASE WHEN $4 = 'active' THEN now() ELSE m.joined_at END,
			updated_at = now()
		WHERE m.competition_id = $1 AND m.user_id = $2 AND m.status = 'pending'
			AND EXISTS (SELECT 1 FROM daer_competitions c
				WHERE c.competition_id = $1 AND c.owner_id = $3 AND c.ended_at IS NULL)`,
		competitionID, userID, ownerID, status)
	if err != nil {
		return "", err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return "", err
	}
	if affected == 0 {
		owner, active, memberStatus, stateErr := s.competitionMemberState(ctx, competitionID, userID)
		if stateErr != nil {
			return "", stateErr
		}
		if !active {
			return "", ErrCompetitionNotFound
		}
		if owner != ownerID {
			return "", ErrCompetitionForbidden
		}
		if memberStatus == status {
			// 目标状态已生效，重复审批视为成功。
			return status, nil
		}
		if memberStatus == "" {
			return "", ErrCompetitionMemberNotFound
		}
		return "", ErrCompetitionNotPending
	}
	return status, nil
}

// LeaveCompetition 成员主动退出比赛；拥有者不能退出。
func (s *Store) LeaveCompetition(ctx context.Context, competitionID, userID string) error {
	result, err := s.db.ExecContext(ctx, `UPDATE daer_competition_members m
		SET status = 'left', updated_at = now()
		WHERE m.competition_id = $1 AND m.user_id = $2 AND m.status = 'active'
			AND EXISTS (SELECT 1 FROM daer_competitions c
				WHERE c.competition_id = $1 AND c.ended_at IS NULL AND c.owner_id <> $2)`,
		competitionID, userID)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		owner, active, memberStatus, stateErr := s.competitionMemberState(ctx, competitionID, userID)
		if stateErr != nil {
			return stateErr
		}
		if !active {
			return ErrCompetitionNotFound
		}
		if owner == userID {
			return ErrCompetitionForbidden
		}
		if memberStatus == "left" {
			// 已退出，重复退出视为成功。
			return nil
		}
		if memberStatus == "" {
			return ErrCompetitionMemberNotFound
		}
		return ErrCompetitionNotFound
	}
	return nil
}

// RemoveCompetitionMember 由拥有者移除成员。
func (s *Store) RemoveCompetitionMember(ctx context.Context, competitionID, ownerID, userID string) error {
	result, err := s.db.ExecContext(ctx, `UPDATE daer_competition_members m
		SET status = 'removed', updated_at = now()
		WHERE m.competition_id = $1 AND m.user_id = $2 AND m.status = 'active' AND m.user_id <> $3
			AND EXISTS (SELECT 1 FROM daer_competitions c
				WHERE c.competition_id = $1 AND c.owner_id = $3 AND c.ended_at IS NULL)`,
		competitionID, userID, ownerID)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		owner, active, memberStatus, stateErr := s.competitionMemberState(ctx, competitionID, userID)
		if stateErr != nil {
			return stateErr
		}
		if !active {
			return ErrCompetitionNotFound
		}
		if owner != ownerID || userID == ownerID {
			return ErrCompetitionForbidden
		}
		if memberStatus == "removed" {
			// 已被移除，重复移除视为成功。
			return nil
		}
		if memberStatus == "" {
			return ErrCompetitionMemberNotFound
		}
		return ErrCompetitionNotFound
	}
	return nil
}

// competitionMemberState 返回比赛的拥有者、是否未结束，以及目标成员的状态（不存在时为空）。
func (s *Store) competitionMemberState(ctx context.Context, competitionID, userID string) (ownerID string, active bool, status string, err error) {
	var endedAt sql.NullTime
	err = s.db.QueryRowContext(ctx, `SELECT owner_id, ended_at FROM daer_competitions
		WHERE competition_id = $1`, competitionID).Scan(&ownerID, &endedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, "", ErrCompetitionNotFound
	}
	if err != nil {
		return "", false, "", err
	}
	active = !endedAt.Valid
	if userID == "" {
		return ownerID, active, "", nil
	}
	err = s.db.QueryRowContext(ctx, `SELECT status FROM daer_competition_members
		WHERE competition_id = $1 AND user_id = $2`, competitionID, userID).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return ownerID, active, "", nil
	}
	if err != nil {
		return "", false, "", err
	}
	return ownerID, active, status, nil
}

// ListCompetitionsForUser 查询用户可见的比赛：拥有的、已加入的、待审批的；已结束不可见。
func (s *Store) ListCompetitionsForUser(ctx context.Context, userID string) ([]CompetitionSummary, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT c.competition_id, c.name, c.note, c.owner_id, c.created_at,
			CASE WHEN c.owner_id = $1 THEN 'owner'
				WHEN m.status = 'active' THEN 'member' ELSE 'applicant' END,
			COALESCE(cnt.active_count, 0),
			CASE WHEN c.owner_id = $1 THEN COALESCE(cnt.pending_count, 0) ELSE 0 END
		FROM daer_competitions c
		JOIN daer_competition_members m ON m.competition_id = c.competition_id
		LEFT JOIN (
			SELECT competition_id,
				COUNT(*) FILTER (WHERE status = 'active') AS active_count,
				COUNT(*) FILTER (WHERE status = 'pending') AS pending_count
			FROM daer_competition_members
			GROUP BY competition_id
		) cnt ON cnt.competition_id = c.competition_id
		WHERE m.user_id = $1 AND m.status IN ('active', 'pending') AND c.ended_at IS NULL
		ORDER BY c.created_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []CompetitionSummary
	for rows.Next() {
		var item CompetitionSummary
		if err = rows.Scan(&item.CompetitionID, &item.Name, &item.Note, &item.OwnerID, &item.CreatedAt,
			&item.MyRole, &item.MemberCount, &item.PendingCount); err != nil {
			return nil, err
		}
		list = append(list, item)
	}
	return list, rows.Err()
}

// GetCompetitionDetail 查询比赛详情；owner 或 active 成员可见。
func (s *Store) GetCompetitionDetail(ctx context.Context, competitionID, userID string) (*CompetitionSummary, []CompetitionMember, []CompetitionMember, error) {
	var summary CompetitionSummary
	err := s.db.QueryRowContext(ctx, `SELECT c.competition_id, c.name, c.note, c.owner_id, c.created_at,
			CASE WHEN c.owner_id = $2 THEN 'owner' ELSE 'member' END,
			COALESCE(cnt.active_count, 0),
			CASE WHEN c.owner_id = $2 THEN COALESCE(cnt.pending_count, 0) ELSE 0 END
		FROM daer_competitions c
		LEFT JOIN (
			SELECT competition_id,
				COUNT(*) FILTER (WHERE status = 'active') AS active_count,
				COUNT(*) FILTER (WHERE status = 'pending') AS pending_count
			FROM daer_competition_members
			GROUP BY competition_id
		) cnt ON cnt.competition_id = c.competition_id
		WHERE c.competition_id = $1 AND c.ended_at IS NULL
			AND EXISTS (SELECT 1 FROM daer_competition_members m
				WHERE m.competition_id = c.competition_id AND m.user_id = $2 AND m.status = 'active')`,
		competitionID, userID).Scan(&summary.CompetitionID, &summary.Name, &summary.Note, &summary.OwnerID,
		&summary.CreatedAt, &summary.MyRole, &summary.MemberCount, &summary.PendingCount)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, nil, ErrCompetitionNotFound
	}
	if err != nil {
		return nil, nil, nil, err
	}

	members, err := s.competitionMembers(ctx, competitionID, "active")
	if err != nil {
		return nil, nil, nil, err
	}
	var pending []CompetitionMember
	if summary.MyRole == "owner" {
		pending, err = s.competitionMembers(ctx, competitionID, "pending")
		if err != nil {
			return nil, nil, nil, err
		}
	}
	return &summary, members, pending, nil
}

func (s *Store) competitionMembers(ctx context.Context, competitionID, status string) ([]CompetitionMember, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT user_id, nickname, status, joined_at
		FROM daer_competition_members
		WHERE competition_id = $1 AND status = $2
		ORDER BY joined_at NULLS LAST, user_id`, competitionID, status)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var members []CompetitionMember
	for rows.Next() {
		var m CompetitionMember
		var joined sql.NullTime
		if err = rows.Scan(&m.UserID, &m.Nickname, &m.Status, &joined); err != nil {
			return nil, err
		}
		if joined.Valid {
			t := joined.Time
			m.JoinedAt = &t
		}
		members = append(members, m)
	}
	return members, rows.Err()
}

// IsCompetitionActive 判断比赛是否存在且未结束。
func (s *Store) IsCompetitionActive(ctx context.Context, competitionID string) (bool, error) {
	var ok bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM daer_competitions WHERE competition_id = $1 AND ended_at IS NULL)`,
		competitionID).Scan(&ok)
	return ok, err
}

// IsActiveCompetitionMember 判断用户是否为比赛的有效成员。
func (s *Store) IsActiveCompetitionMember(ctx context.Context, competitionID, userID string) (bool, error) {
	var ok bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM daer_competition_members m
		JOIN daer_competitions c ON c.competition_id = m.competition_id
		WHERE m.competition_id = $1 AND m.user_id = $2 AND m.status = 'active' AND c.ended_at IS NULL)`,
		competitionID, userID).Scan(&ok)
	return ok, err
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
