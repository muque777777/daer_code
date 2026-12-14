package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// ErrVoiceNotFound 表示语音消息不存在。
var ErrVoiceNotFound = errors.New("voice message not found")

// 语音消息状态。
const (
	// VoiceStatusPending 已上传、审核结果未返回；先发后审期间允许播放。
	VoiceStatusPending = "pending"
	// VoiceStatusApproved 微信内容安全审核通过。
	VoiceStatusApproved = "approved"
	// VoiceStatusReview 审核结果建议人工复核；音频保留到过期。
	VoiceStatusReview = "review"
	// VoiceStatusRevoked 举报或审核不通过，已撤回并删除音频。
	VoiceStatusRevoked = "revoked"
	// VoiceStatusDeleted 到期清理，音频已删除。
	VoiceStatusDeleted = "deleted"
)

// VoiceMessage 是一条录音语音的元数据；音频本体存放在对象存储中，24 小时后删除。
type VoiceMessage struct {
	ID           string     `json:"voice_key"`
	UserID       string     `json:"user_id"`
	RoomID       string     `json:"room_id"`
	ObjectKey    string     `json:"object_key"`
	ContentType  string     `json:"content_type"`
	DurationMS   int32      `json:"duration_ms"`
	SizeBytes    int        `json:"size_bytes"`
	Status       string     `json:"status"`
	TraceID      string     `json:"trace_id,omitempty"`
	RevokeReason string     `json:"revoke_reason,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	ExpiresAt    time.Time  `json:"expires_at"`
	CheckedAt    *time.Time `json:"checked_at,omitempty"`
	DeletedAt    *time.Time `json:"deleted_at,omitempty"`
}

// voiceSchemaMigration 建立录音语音元数据表。
// 音频保留 24 小时，元数据保留 90 天用于审计与举报追溯。
var voiceSchemaMigration = migration{version: 19, statements: []string{
	`CREATE TABLE IF NOT EXISTS daer_voice_messages (
		id TEXT PRIMARY KEY,
		user_id BIGINT NOT NULL,
		room_id TEXT NOT NULL DEFAULT '',
		object_key TEXT NOT NULL,
		content_type TEXT NOT NULL DEFAULT '',
		duration_ms INTEGER NOT NULL DEFAULT 0,
		size_bytes INTEGER NOT NULL DEFAULT 0,
		status TEXT NOT NULL DEFAULT 'pending',
		trace_id TEXT NOT NULL DEFAULT '',
		revoke_reason TEXT NOT NULL DEFAULT '',
		created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
		expires_at TIMESTAMPTZ NOT NULL,
		checked_at TIMESTAMPTZ,
		deleted_at TIMESTAMPTZ
	)`,
	`CREATE INDEX IF NOT EXISTS idx_daer_voice_messages_user
		ON daer_voice_messages (user_id, created_at DESC)`,
	`CREATE INDEX IF NOT EXISTS idx_daer_voice_messages_trace
		ON daer_voice_messages (trace_id) WHERE trace_id <> ''`,
	`CREATE INDEX IF NOT EXISTS idx_daer_voice_messages_expired
		ON daer_voice_messages (expires_at) WHERE deleted_at IS NULL`,
}}

const voiceColumns = `id, user_id, room_id, object_key, content_type, duration_ms, size_bytes,
	status, trace_id, revoke_reason, created_at, expires_at, checked_at, deleted_at`

func scanVoiceMessage(row interface{ Scan(...any) error }) (VoiceMessage, error) {
	var m VoiceMessage
	var checkedAt, deletedAt sql.NullTime
	if err := row.Scan(&m.ID, &m.UserID, &m.RoomID, &m.ObjectKey, &m.ContentType,
		&m.DurationMS, &m.SizeBytes, &m.Status, &m.TraceID, &m.RevokeReason,
		&m.CreatedAt, &m.ExpiresAt, &checkedAt, &deletedAt); err != nil {
		return VoiceMessage{}, err
	}
	m.CheckedAt = nullableTime(checkedAt)
	m.DeletedAt = nullableTime(deletedAt)
	return m, nil
}

// InsertVoiceMessage 写入一条语音元数据。
func (s *Store) InsertVoiceMessage(ctx context.Context, m VoiceMessage) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO daer_voice_messages
		(id, user_id, room_id, object_key, content_type, duration_ms, size_bytes,
		 status, created_at, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		m.ID, m.UserID, m.RoomID, m.ObjectKey, m.ContentType, m.DurationMS, m.SizeBytes,
		m.Status, m.CreatedAt, m.ExpiresAt)
	if err != nil {
		return fmt.Errorf("insert voice message: %w", err)
	}
	return nil
}

// GetVoiceMessage 按 ID 读取语音元数据。
func (s *Store) GetVoiceMessage(ctx context.Context, id string) (VoiceMessage, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+voiceColumns+`
		FROM daer_voice_messages WHERE id = $1`, id)
	m, err := scanVoiceMessage(row)
	if errors.Is(err, sql.ErrNoRows) {
		return VoiceMessage{}, ErrVoiceNotFound
	}
	return m, err
}

// GetVoiceMessageByTrace 按微信审核 trace_id 读取语音元数据。
func (s *Store) GetVoiceMessageByTrace(ctx context.Context, traceID string) (VoiceMessage, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+voiceColumns+`
		FROM daer_voice_messages WHERE trace_id = $1`, traceID)
	m, err := scanVoiceMessage(row)
	if errors.Is(err, sql.ErrNoRows) {
		return VoiceMessage{}, ErrVoiceNotFound
	}
	return m, err
}

// SetVoiceTrace 记录微信审核任务 ID。
func (s *Store) SetVoiceTrace(ctx context.Context, id, traceID string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE daer_voice_messages
		SET trace_id = $2 WHERE id = $1`, id, traceID)
	return err
}

// MarkVoiceChecked 写入审核结果；review 表示建议人工复核。
func (s *Store) MarkVoiceChecked(ctx context.Context, id, status, traceID string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE daer_voice_messages
		SET status = $2, trace_id = CASE WHEN $3 <> '' THEN $3 ELSE trace_id END,
			checked_at = now()
		WHERE id = $1`, id, status, traceID)
	return err
}

// MarkVoiceRevoked 标记语音已撤回；音频由调用方删除。
func (s *Store) MarkVoiceRevoked(ctx context.Context, id, reason string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE daer_voice_messages
		SET status = 'revoked', revoke_reason = $2,
			checked_at = COALESCE(checked_at, now()), deleted_at = now()
		WHERE id = $1`, id, reason)
	return err
}

// MarkVoiceDeleted 标记到期清理完成。
func (s *Store) MarkVoiceDeleted(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE daer_voice_messages
		SET status = 'deleted', deleted_at = now()
		WHERE id = $1`, id)
	return err
}

// ExpiredVoiceMessages 返回已过期但尚未删除的语音，供本地清理任务使用。
// COS 由生命周期规则兜底，这里主要用于本地存储与异常补偿。
func (s *Store) ExpiredVoiceMessages(ctx context.Context, limit int) ([]VoiceMessage, error) {
	if limit <= 0 {
		limit = 200
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+voiceColumns+`
		FROM daer_voice_messages
		WHERE deleted_at IS NULL AND expires_at <= now()
		ORDER BY expires_at
		LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var result []VoiceMessage
	for rows.Next() {
		m, err := scanVoiceMessage(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, m)
	}
	return result, rows.Err()
}

// CountUserVoiceSince 统计用户在指定时间之后上传的语音条数，用于每日限流。
func (s *Store) CountUserVoiceSince(ctx context.Context, userID string, since time.Time) (int, error) {
	var count int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM daer_voice_messages
		WHERE user_id = $1 AND created_at >= $2`, userID, since).Scan(&count)
	return count, err
}

// GetUserOpenID 读取用户的微信 openid，用于提交内容安全审核。
// 用户不存在或未绑定微信时返回空串，不视为错误。
func (s *Store) GetUserOpenID(ctx context.Context, userID string) (string, error) {
	var openID string
	err := s.db.QueryRowContext(ctx,
		`SELECT openid FROM daer_users WHERE user_id = $1`, userID).Scan(&openID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return openID, err
}

// ListVoiceMessages 分页查询语音元数据，供后台审计；status 为空时不过滤。
func (s *Store) ListVoiceMessages(ctx context.Context, status string, limit, offset int) ([]VoiceMessage, int, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	where := ""
	var args []any
	if status != "" {
		where = " WHERE status = $1"
		args = append(args, status)
	}

	var total int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM daer_voice_messages`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	query := `SELECT ` + voiceColumns + ` FROM daer_voice_messages` + where +
		` ORDER BY created_at DESC LIMIT ` + itoaInt(limit) + ` OFFSET ` + itoaInt(offset)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var result []VoiceMessage
	for rows.Next() {
		m, err := scanVoiceMessage(rows)
		if err != nil {
			return nil, 0, err
		}
		result = append(result, m)
	}
	return result, total, rows.Err()
}

// PurgeVoiceMessagesBefore 删除指定时间之前的语音元数据（默认保留 90 天）。
func (s *Store) PurgeVoiceMessagesBefore(ctx context.Context, before time.Time) (int64, error) {
	result, err := s.db.ExecContext(ctx,
		`DELETE FROM daer_voice_messages WHERE created_at < $1`, before)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

func itoaInt(value int) string {
	if value == 0 {
		return "0"
	}
	var buf [20]byte
	pos := len(buf)
	for value > 0 {
		pos--
		buf[pos] = byte('0' + value%10)
		value /= 10
	}
	return string(buf[pos:])
}
