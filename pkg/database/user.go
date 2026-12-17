package database

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// ErrUserNotFound 表示用户不存在。
var ErrUserNotFound = errors.New("user not found")

// ErrRefreshTokenInvalid 表示刷新令牌不存在、已过期或已被撤销。
var ErrRefreshTokenInvalid = errors.New("refresh token invalid")

// User 是登录用户。
type User struct {
	UserID      string     `json:"user_id"`
	OpenID      string     `json:"openid"`
	UnionID     string     `json:"union_id"`
	DeviceID    string     `json:"device_id"`
	Nickname    string     `json:"nickname"`
	AvatarURL   string     `json:"avatar_url"`
	BannedAt    *time.Time `json:"banned_at,omitempty"`
	BanUntil    *time.Time `json:"ban_until,omitempty"`
	BanReason   string     `json:"ban_reason,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	LastLoginAt time.Time  `json:"last_login_at"`
}

// BanActive 判断用户在 now 时刻是否仍处于封禁状态。
// banned_at 为空表示从未封禁；ban_until 为空表示永久封禁。
func (u User) BanActive(now time.Time) bool {
	if u.BannedAt == nil {
		return false
	}
	return u.BanUntil == nil || u.BanUntil.After(now)
}

// RefreshToken 是一条待写入的刷新令牌记录；TokenHash 是令牌明文 SHA-256 的十六进制串，
// 落库时转成 32 字节 VARBINARY。
type RefreshToken struct {
	TokenHash string
	UserID    string
	SessionID string
	Device    string
	ExpiresAt time.Time
}

const userColumns = `user_id, openid, unionid, device_id, nickname, avatar_url, created_at, last_login_at, banned_at, ban_until, ban_reason`

// nullableTime 把可空时间列转换为指针，供 JSON 序列化区分“未封禁”与“永久封禁”。
func nullableTime(t sql.NullTime) *time.Time {
	if !t.Valid {
		return nil
	}
	value := t.Time
	return &value
}

func scanUser(row interface{ Scan(...any) error }) (User, error) {
	var u User
	var bannedAt, banUntil sql.NullTime
	if err := row.Scan(&u.UserID, &u.OpenID, &u.UnionID, &u.DeviceID,
		&u.Nickname, &u.AvatarURL, &u.CreatedAt, &u.LastLoginAt,
		&bannedAt, &banUntil, &u.BanReason); err != nil {
		return User{}, err
	}
	u.BannedAt = nullableTime(bannedAt)
	u.BanUntil = nullableTime(banUntil)
	return u, nil
}

// UpsertUserByOpenID 按微信 openid 查找或创建用户，返回用户与是否为新建。
// 新用户的 user_id 由自增列生成；昵称与头像只在用户尚未填写时写入。
func (s *Store) UpsertUserByOpenID(ctx context.Context, openID, unionID, nickname, avatarURL string) (User, bool, error) {
	result, err := s.db.ExecContext(ctx, `INSERT INTO daer_users (openid, unionid, nickname, avatar_url)
		VALUES (?, ?, ?, ?) AS new
		ON DUPLICATE KEY UPDATE
			last_login_at = UTC_TIMESTAMP(6),
			unionid = CASE WHEN new.unionid <> '' THEN new.unionid ELSE daer_users.unionid END,
			nickname = CASE WHEN daer_users.nickname = '' AND new.nickname <> ''
				THEN new.nickname ELSE daer_users.nickname END,
			avatar_url = CASE WHEN daer_users.avatar_url = '' AND new.avatar_url <> ''
				THEN new.avatar_url ELSE daer_users.avatar_url END`,
		openID, unionID, nickname, avatarURL)
	if err != nil {
		return User{}, false, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return User{}, false, err
	}

	row := s.db.QueryRowContext(ctx, `SELECT `+userColumns+` FROM daer_users
		WHERE openid = ? ORDER BY user_id DESC LIMIT 1`, openID)
	u, err := scanUser(row)
	if err != nil {
		return User{}, false, err
	}
	return u, affected == 1, nil
}

// UpsertUserByDevice 按设备号查找或创建用户，返回用户与是否为新建。
func (s *Store) UpsertUserByDevice(ctx context.Context, deviceID string) (User, bool, error) {
	result, err := s.db.ExecContext(ctx, `INSERT INTO daer_users (device_id)
		VALUES (?)
		ON DUPLICATE KEY UPDATE last_login_at = UTC_TIMESTAMP(6)`, deviceID)
	if err != nil {
		return User{}, false, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return User{}, false, err
	}

	row := s.db.QueryRowContext(ctx, `SELECT `+userColumns+` FROM daer_users
		WHERE device_id = ? ORDER BY user_id DESC LIMIT 1`, deviceID)
	u, err := scanUser(row)
	if err != nil {
		return User{}, false, err
	}
	return u, affected == 1, nil
}

// GetUser 按 user_id 查询用户。
func (s *Store) GetUser(ctx context.Context, userID string) (User, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+userColumns+` FROM daer_users WHERE user_id = ?`, userID)
	u, err := scanUser(row)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrUserNotFound
	}
	return u, err
}

// UpdateUserProfile 更新昵称；avatarURL 非空时同时更新头像。
func (s *Store) UpdateUserProfile(ctx context.Context, userID, nickname, avatarURL string) error {
	if avatarURL == "" {
		_, err := s.db.ExecContext(ctx, `UPDATE daer_users SET nickname = ? WHERE user_id = ?`,
			nickname, userID)
		return err
	}
	_, err := s.db.ExecContext(ctx, `UPDATE daer_users SET nickname = ?, avatar_url = ? WHERE user_id = ?`,
		nickname, avatarURL, userID)
	return err
}

// InsertRefreshToken 写入一条刷新令牌记录。
func (s *Store) InsertRefreshToken(ctx context.Context, token RefreshToken) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO daer_refresh_tokens
		(token_hash, user_id, session_id, device, expires_at)
		VALUES (UNHEX(?), ?, ?, ?, ?)`,
		token.TokenHash, token.UserID, token.SessionID, token.Device, token.ExpiresAt)
	return err
}

// RevokeUserRefreshTokens 撤销某个用户的全部有效刷新令牌，用于单设备登录与安全下线。
func (s *Store) RevokeUserRefreshTokens(ctx context.Context, userID string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE daer_refresh_tokens
		SET revoked_at = UTC_TIMESTAMP(6)
		WHERE user_id = ? AND revoked_at IS NULL`, userID)
	return err
}

// RotateRefreshToken 在一个事务内校验旧令牌、撤销旧令牌并写入新令牌。
// 返回旧令牌绑定的 user_id、session_id 与 device；令牌无效时返回 ErrRefreshTokenInvalid。
func (s *Store) RotateRefreshToken(ctx context.Context, oldHash string, next RefreshToken) (string, string, string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", "", "", err
	}
	defer func() { _ = tx.Rollback() }()

	var userID, sessionID, device string
	var expiresAt time.Time
	var revokedAt sql.NullTime
	err = tx.QueryRowContext(ctx, `SELECT user_id, session_id, device, expires_at, revoked_at
		FROM daer_refresh_tokens WHERE token_hash = UNHEX(?) FOR UPDATE`, oldHash).
		Scan(&userID, &sessionID, &device, &expiresAt, &revokedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", "", ErrRefreshTokenInvalid
	}
	if err != nil {
		return "", "", "", err
	}
	if revokedAt.Valid || !expiresAt.After(time.Now()) {
		return "", "", "", ErrRefreshTokenInvalid
	}

	if _, err = tx.ExecContext(ctx, `UPDATE daer_refresh_tokens
		SET revoked_at = UTC_TIMESTAMP(6) WHERE token_hash = UNHEX(?)`, oldHash); err != nil {
		return "", "", "", err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO daer_refresh_tokens
		(token_hash, user_id, session_id, device, expires_at)
		VALUES (UNHEX(?), ?, ?, ?, ?)`,
		next.TokenHash, userID, sessionID, device, next.ExpiresAt); err != nil {
		return "", "", "", err
	}
	if err = tx.Commit(); err != nil {
		return "", "", "", err
	}
	return userID, sessionID, device, nil
}
