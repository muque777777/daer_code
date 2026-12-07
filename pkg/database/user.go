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
	UserID      string    `json:"user_id"`
	OpenID      string    `json:"openid"`
	UnionID     string    `json:"union_id"`
	DeviceID    string    `json:"device_id"`
	Nickname    string    `json:"nickname"`
	AvatarURL   string    `json:"avatar_url"`
	CreatedAt   time.Time `json:"created_at"`
	LastLoginAt time.Time `json:"last_login_at"`
}

// RefreshToken 是一条待写入的刷新令牌记录；TokenHash 是令牌明文的 SHA-256。
type RefreshToken struct {
	TokenHash string
	UserID    string
	SessionID string
	Device    string
	ExpiresAt time.Time
}

// userSchemaMigration 建立自有账号体系：用户表与刷新令牌表。
// openid / device_id 用部分唯一索引容忍空值。
var userSchemaMigration = migration{version: 7, statements: []string{
	`CREATE TABLE IF NOT EXISTS daer_users (
		user_id TEXT PRIMARY KEY,
		openid TEXT NOT NULL DEFAULT '',
		unionid TEXT NOT NULL DEFAULT '',
		device_id TEXT NOT NULL DEFAULT '',
		nickname TEXT NOT NULL DEFAULT '',
		avatar_url TEXT NOT NULL DEFAULT '',
		created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
		last_login_at TIMESTAMPTZ NOT NULL DEFAULT now()
	)`,
	`CREATE UNIQUE INDEX IF NOT EXISTS idx_daer_users_openid
		ON daer_users (openid) WHERE openid <> ''`,
	`CREATE UNIQUE INDEX IF NOT EXISTS idx_daer_users_device
		ON daer_users (device_id) WHERE device_id <> ''`,
	`CREATE TABLE IF NOT EXISTS daer_refresh_tokens (
		token_hash TEXT PRIMARY KEY,
		user_id TEXT NOT NULL REFERENCES daer_users(user_id) ON DELETE CASCADE,
		session_id TEXT NOT NULL,
		device TEXT NOT NULL DEFAULT '',
		created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
		expires_at TIMESTAMPTZ NOT NULL,
		revoked_at TIMESTAMPTZ
	)`,
	`CREATE INDEX IF NOT EXISTS idx_daer_refresh_tokens_user
		ON daer_refresh_tokens (user_id) WHERE revoked_at IS NULL`,
}}

const userColumns = `user_id, openid, unionid, device_id, nickname, avatar_url, created_at, last_login_at`

func scanUser(row interface{ Scan(...any) error }) (User, error) {
	var u User
	if err := row.Scan(&u.UserID, &u.OpenID, &u.UnionID, &u.DeviceID,
		&u.Nickname, &u.AvatarURL, &u.CreatedAt, &u.LastLoginAt); err != nil {
		return User{}, err
	}
	return u, nil
}

// UpsertUserByOpenID 按微信 openid 查找或创建用户，返回用户与是否为新建。
// 昵称与头像只在用户尚未填写时写入，避免覆盖玩家自己设置的资料。
func (s *Store) UpsertUserByOpenID(ctx context.Context, userID, openID, unionID, nickname, avatarURL string) (User, bool, error) {
	row := s.db.QueryRowContext(ctx, `INSERT INTO daer_users (user_id, openid, unionid, nickname, avatar_url)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (openid) WHERE openid <> '' DO UPDATE SET
			last_login_at = now(),
			unionid = CASE WHEN EXCLUDED.unionid <> '' THEN EXCLUDED.unionid ELSE daer_users.unionid END,
			nickname = CASE WHEN daer_users.nickname = '' AND EXCLUDED.nickname <> ''
				THEN EXCLUDED.nickname ELSE daer_users.nickname END,
			avatar_url = CASE WHEN daer_users.avatar_url = '' AND EXCLUDED.avatar_url <> ''
				THEN EXCLUDED.avatar_url ELSE daer_users.avatar_url END
		RETURNING `+userColumns+`, (xmax = 0)`,
		userID, openID, unionID, nickname, avatarURL)

	var u User
	var created bool
	if err := row.Scan(&u.UserID, &u.OpenID, &u.UnionID, &u.DeviceID,
		&u.Nickname, &u.AvatarURL, &u.CreatedAt, &u.LastLoginAt, &created); err != nil {
		return User{}, false, err
	}
	return u, created, nil
}

// UpsertUserByDevice 按设备号查找或创建用户，返回用户与是否为新建。
func (s *Store) UpsertUserByDevice(ctx context.Context, userID, deviceID string) (User, bool, error) {
	row := s.db.QueryRowContext(ctx, `INSERT INTO daer_users (user_id, device_id)
		VALUES ($1, $2)
		ON CONFLICT (device_id) WHERE device_id <> '' DO UPDATE SET last_login_at = now()
		RETURNING `+userColumns+`, (xmax = 0)`,
		userID, deviceID)

	var u User
	var created bool
	if err := row.Scan(&u.UserID, &u.OpenID, &u.UnionID, &u.DeviceID,
		&u.Nickname, &u.AvatarURL, &u.CreatedAt, &u.LastLoginAt, &created); err != nil {
		return User{}, false, err
	}
	return u, created, nil
}

// GetUser 按 user_id 查询用户。
func (s *Store) GetUser(ctx context.Context, userID string) (User, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+userColumns+` FROM daer_users WHERE user_id = $1`, userID)
	u, err := scanUser(row)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrUserNotFound
	}
	return u, err
}

// UpdateUserProfile 更新昵称；avatarURL 非空时同时更新头像。
func (s *Store) UpdateUserProfile(ctx context.Context, userID, nickname, avatarURL string) error {
	if avatarURL == "" {
		_, err := s.db.ExecContext(ctx, `UPDATE daer_users SET nickname = $2 WHERE user_id = $1`,
			userID, nickname)
		return err
	}
	_, err := s.db.ExecContext(ctx, `UPDATE daer_users SET nickname = $2, avatar_url = $3 WHERE user_id = $1`,
		userID, nickname, avatarURL)
	return err
}

// InsertRefreshToken 写入一条刷新令牌记录。
func (s *Store) InsertRefreshToken(ctx context.Context, token RefreshToken) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO daer_refresh_tokens
		(token_hash, user_id, session_id, device, expires_at)
		VALUES ($1, $2, $3, $4, $5)`,
		token.TokenHash, token.UserID, token.SessionID, token.Device, token.ExpiresAt)
	return err
}

// RevokeUserRefreshTokens 撤销某个用户的全部有效刷新令牌，用于单设备登录与安全下线。
func (s *Store) RevokeUserRefreshTokens(ctx context.Context, userID string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE daer_refresh_tokens
		SET revoked_at = now()
		WHERE user_id = $1 AND revoked_at IS NULL`, userID)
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
		FROM daer_refresh_tokens WHERE token_hash = $1 FOR UPDATE`, oldHash).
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
		SET revoked_at = now() WHERE token_hash = $1`, oldHash); err != nil {
		return "", "", "", err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO daer_refresh_tokens
		(token_hash, user_id, session_id, device, expires_at)
		VALUES ($1, $2, $3, $4, $5)`,
		next.TokenHash, userID, sessionID, device, next.ExpiresAt); err != nil {
		return "", "", "", err
	}
	if err = tx.Commit(); err != nil {
		return "", "", "", err
	}
	return userID, sessionID, device, nil
}
