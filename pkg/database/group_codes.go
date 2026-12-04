package database

import (
	"context"
	"database/sql"
	"errors"
)

// ErrGroupCodeNotFound 表示 6 位比赛码未分配或尚未绑定群组。
var ErrGroupCodeNotFound = errors.New("group code not found")

// ReserveGroupCode 预占一个 6 位比赛码；已被占用时返回 false。
func (s *Store) ReserveGroupCode(ctx context.Context, code string) (bool, error) {
	result, err := s.db.ExecContext(ctx,
		`INSERT INTO daer_group_codes (code) VALUES ($1) ON CONFLICT (code) DO NOTHING`, code)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	return affected > 0, nil
}

// SetGroupCodeGroupID 把预占的比赛码绑定到 Nakama 群组。
func (s *Store) SetGroupCodeGroupID(ctx context.Context, code, groupID string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE daer_group_codes SET group_id = $2 WHERE code = $1`, code, groupID)
	return err
}

// ReleaseGroupCode 释放比赛码，用于群组创建失败后的回滚。
func (s *Store) ReleaseGroupCode(ctx context.Context, code string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM daer_group_codes WHERE code = $1`, code)
	return err
}

// GroupIDByCode 按 6 位比赛码查询群组 ID。
func (s *Store) GroupIDByCode(ctx context.Context, code string) (string, error) {
	var groupID string
	err := s.db.QueryRowContext(ctx,
		`SELECT group_id FROM daer_group_codes WHERE code = $1`, code).Scan(&groupID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrGroupCodeNotFound
	}
	if err != nil {
		return "", err
	}
	if groupID == "" {
		return "", ErrGroupCodeNotFound
	}
	return groupID, nil
}
