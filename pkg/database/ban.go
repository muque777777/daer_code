package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// userBanMigration 记录账号封禁状态并保留封禁/解封审计。
// daer_users 上的 banned_at/ban_until 是实时鉴权依据，daer_user_bans 只用于追溯。
var userBanMigration = migration{version: 15, statements: []string{
	`ALTER TABLE daer_users
		ADD COLUMN IF NOT EXISTS banned_at TIMESTAMPTZ,
		ADD COLUMN IF NOT EXISTS ban_until TIMESTAMPTZ,
		ADD COLUMN IF NOT EXISTS ban_reason TEXT NOT NULL DEFAULT ''`,
	`CREATE TABLE IF NOT EXISTS daer_user_bans (
		id BIGSERIAL PRIMARY KEY,
		user_id INTEGER NOT NULL REFERENCES daer_users(user_id) ON DELETE CASCADE,
		action TEXT NOT NULL,
		reason TEXT NOT NULL DEFAULT '',
		operator TEXT NOT NULL DEFAULT '',
		source_ip TEXT NOT NULL DEFAULT '',
		expires_at TIMESTAMPTZ,
		created_at TIMESTAMPTZ NOT NULL DEFAULT now()
	)`,
	`CREATE INDEX IF NOT EXISTS idx_daer_user_bans_user
		ON daer_user_bans (user_id, created_at DESC)`,
}}

// UserBanRecord 是一条封禁/解封审计记录。
type UserBanRecord struct {
	ID        int64      `json:"id"`
	UserID    string     `json:"user_id"`
	Action    string     `json:"action"`
	Reason    string     `json:"reason"`
	Operator  string     `json:"operator"`
	SourceIP  string     `json:"source_ip"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
}

// BanUser 在事务内更新封禁状态、写入审计并撤销该用户全部刷新令牌。
// until 为空表示永久封禁。
func (s *Store) BanUser(ctx context.Context, userID, reason, operator, sourceIP string, until *time.Time) (User, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return User{}, err
	}
	defer func() { _ = tx.Rollback() }()

	row := tx.QueryRowContext(ctx, `UPDATE daer_users
		SET banned_at = now(), ban_until = $2, ban_reason = $3
		WHERE user_id = $1
		RETURNING `+userColumns, userID, until, reason)
	user, err := scanUser(row)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrUserNotFound
	}
	if err != nil {
		return User{}, err
	}

	if _, err = tx.ExecContext(ctx, `INSERT INTO daer_user_bans
		(user_id, action, reason, operator, source_ip, expires_at)
		VALUES ($1, 'ban', $2, $3, $4, $5)`,
		userID, reason, operator, sourceIP, until); err != nil {
		return User{}, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE daer_refresh_tokens
		SET revoked_at = now()
		WHERE user_id = $1 AND revoked_at IS NULL`, userID); err != nil {
		return User{}, err
	}
	if err = tx.Commit(); err != nil {
		return User{}, err
	}
	return user, nil
}

// UnbanUser 清除封禁状态并写入解封审计。
func (s *Store) UnbanUser(ctx context.Context, userID, reason, operator, sourceIP string) (User, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return User{}, err
	}
	defer func() { _ = tx.Rollback() }()

	row := tx.QueryRowContext(ctx, `UPDATE daer_users
		SET banned_at = NULL, ban_until = NULL, ban_reason = ''
		WHERE user_id = $1
		RETURNING `+userColumns, userID)
	user, err := scanUser(row)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrUserNotFound
	}
	if err != nil {
		return User{}, err
	}

	if _, err = tx.ExecContext(ctx, `INSERT INTO daer_user_bans
		(user_id, action, reason, operator, source_ip)
		VALUES ($1, 'unban', $2, $3, $4)`,
		userID, reason, operator, sourceIP); err != nil {
		return User{}, err
	}
	if err = tx.Commit(); err != nil {
		return User{}, err
	}
	return user, nil
}

// IsUserBanned 判断账号当前是否处于封禁期，供网关握手前复核。
func (s *Store) IsUserBanned(ctx context.Context, userID string) (bool, error) {
	var banned bool
	err := s.db.QueryRowContext(ctx, `SELECT banned_at IS NOT NULL AND (ban_until IS NULL OR ban_until > now())
		FROM daer_users WHERE user_id = $1`, userID).Scan(&banned)
	if errors.Is(err, sql.ErrNoRows) {
		return false, ErrUserNotFound
	}
	if err != nil {
		return false, err
	}
	return banned, nil
}

// BannedUserIDs 批量返回给定用户中仍处于封禁期的 ID，供网关定期兜底扫描。
func (s *Store) BannedUserIDs(ctx context.Context, userIDs []string) ([]string, error) {
	if len(userIDs) == 0 {
		return nil, nil
	}
	placeholders := make([]string, len(userIDs))
	args := make([]any, len(userIDs))
	for i, userID := range userIDs {
		placeholders[i] = fmt.Sprintf("$%d", i+1)
		args[i] = userID
	}
	rows, err := s.db.QueryContext(ctx, `SELECT user_id
		FROM daer_users
		WHERE user_id IN (`+strings.Join(placeholders, ", ")+`)
			AND banned_at IS NOT NULL
			AND (ban_until IS NULL OR ban_until > now())`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	banned := make([]string, 0, len(userIDs))
	for rows.Next() {
		var userID string
		if err := rows.Scan(&userID); err != nil {
			return nil, err
		}
		banned = append(banned, userID)
	}
	return banned, rows.Err()
}

// ListUserBans 按时间倒序分页查询某个用户的封禁审计。
func (s *Store) ListUserBans(ctx context.Context, userID string, page, pageSize int) ([]UserBanRecord, int, error) {
	page, pageSize = normalizePage(page, pageSize)
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM daer_user_bans WHERE user_id = $1`, userID).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, user_id, action, reason, operator, source_ip, expires_at, created_at
		FROM daer_user_bans
		WHERE user_id = $1
		ORDER BY created_at DESC, id DESC
		LIMIT $2 OFFSET $3`, userID, pageSize, (page-1)*pageSize)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	records := make([]UserBanRecord, 0, pageSize)
	for rows.Next() {
		var record UserBanRecord
		var expiresAt sql.NullTime
		if err := rows.Scan(&record.ID, &record.UserID, &record.Action, &record.Reason,
			&record.Operator, &record.SourceIP, &expiresAt, &record.CreatedAt); err != nil {
			return nil, 0, err
		}
		record.ExpiresAt = nullableTime(expiresAt)
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	return records, total, nil
}
