package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// ErrMediaNotFound 表示素材不存在。
var ErrMediaNotFound = errors.New("media asset not found")

const (
	MediaTypeImage = "image"
	MediaTypeVideo = "video"

	MediaStatusReady    = "ready"
	MediaStatusDeleting = "deleting"
	MediaStatusDeleted  = "deleted"
)

// MediaAsset 是后台上传的图片或视频元数据；文件本体位于对象存储。
type MediaAsset struct {
	ID           string     `json:"id"`
	AssetType    string     `json:"asset_type"`
	OriginalName string     `json:"original_name"`
	ObjectKey    string     `json:"object_key"`
	StorageKind  string     `json:"storage_kind"`
	ContentType  string     `json:"content_type"`
	SizeBytes    int64      `json:"size_bytes"`
	Width        int        `json:"width"`
	Height       int        `json:"height"`
	DurationMS   int64      `json:"duration_ms"`
	Status       string     `json:"status"`
	CreatedAt    time.Time  `json:"created_at"`
	DeletedAt    *time.Time `json:"deleted_at,omitempty"`
}

const mediaColumns = `id, asset_type, original_name, object_key, storage_kind, content_type,
	size_bytes, width, height, duration_ms, status, created_at, deleted_at`

func scanMediaAsset(row interface{ Scan(...any) error }) (MediaAsset, error) {
	var asset MediaAsset
	var deletedAt sql.NullTime
	if err := row.Scan(&asset.ID, &asset.AssetType, &asset.OriginalName, &asset.ObjectKey,
		&asset.StorageKind, &asset.ContentType, &asset.SizeBytes, &asset.Width, &asset.Height,
		&asset.DurationMS, &asset.Status, &asset.CreatedAt, &deletedAt); err != nil {
		return MediaAsset{}, err
	}
	asset.DeletedAt = nullableTime(deletedAt)
	return asset, nil
}

// InsertMediaAsset 写入一条素材元数据。
func (s *Store) InsertMediaAsset(ctx context.Context, asset MediaAsset) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO daer_media_assets
		(id, asset_type, original_name, object_key, storage_kind, content_type,
		 size_bytes, width, height, duration_ms, status, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		asset.ID, asset.AssetType, asset.OriginalName, asset.ObjectKey, asset.StorageKind,
		asset.ContentType, asset.SizeBytes, asset.Width, asset.Height, asset.DurationMS,
		asset.Status, asset.CreatedAt)
	if err != nil {
		return fmt.Errorf("insert media asset: %w", err)
	}
	return nil
}

// GetMediaAsset 按 ID 读取素材，包括删除处理中的记录。
func (s *Store) GetMediaAsset(ctx context.Context, id string) (MediaAsset, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+mediaColumns+`
		FROM daer_media_assets WHERE id = ?`, id)
	asset, err := scanMediaAsset(row)
	if errors.Is(err, sql.ErrNoRows) {
		return MediaAsset{}, ErrMediaNotFound
	}
	return asset, err
}

// ListMediaAssets 分页查询可用素材，按上传时间倒序。
func (s *Store) ListMediaAssets(ctx context.Context, assetType string, page, pageSize int) ([]MediaAsset, int, error) {
	page, pageSize = normalizePage(page, pageSize)
	where := "status = 'ready'"
	args := make([]any, 0, 3)
	if assetType != "" {
		where += " AND asset_type = ?"
		args = append(args, assetType)
	}
	var total int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM daer_media_assets WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	query := `SELECT ` + mediaColumns + ` FROM daer_media_assets WHERE ` + where +
		` ORDER BY created_at DESC, id DESC LIMIT ` + itoaInt(pageSize) + ` OFFSET ` + itoaInt((page-1)*pageSize)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	items := make([]MediaAsset, 0)
	for rows.Next() {
		asset, scanErr := scanMediaAsset(rows)
		if scanErr != nil {
			return nil, 0, scanErr
		}
		items = append(items, asset)
	}
	return items, total, rows.Err()
}

// MarkMediaDeleting 把可用素材标记为删除中；已有其他状态变化时返回 false。
func (s *Store) MarkMediaDeleting(ctx context.Context, id string) (bool, error) {
	result, err := s.db.ExecContext(ctx, `UPDATE daer_media_assets
		SET status = 'deleting' WHERE id = ? AND status = 'ready'`, id)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	return affected > 0, err
}

// MarkMediaDeleted 完成删除状态与删除时间写入。
func (s *Store) MarkMediaDeleted(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE daer_media_assets
		SET status = 'deleted', deleted_at = UTC_TIMESTAMP(6)
		WHERE id = ? AND status = 'deleting'`, id)
	return err
}

// ListMediaDeleting 返回物理删除尚未完成的素材，供后台任务重试。
func (s *Store) ListMediaDeleting(ctx context.Context, limit int) ([]MediaAsset, error) {
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+mediaColumns+`
		FROM daer_media_assets WHERE status = 'deleting'
		ORDER BY created_at LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]MediaAsset, 0)
	for rows.Next() {
		asset, scanErr := scanMediaAsset(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		items = append(items, asset)
	}
	return items, rows.Err()
}
