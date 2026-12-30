package media

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/muque777777/daer_code/internal/apperr"
	"github.com/muque777777/daer_code/internal/objectstore"
	"github.com/muque777777/daer_code/pkg/database"
)

// ErrTooLarge 表示文件超过对应素材类型的大小上限。
var ErrTooLarge = errors.New("media: file too large")

// 允许的内容类型与由服务端生成的扩展名。
var mediaTypes = map[string]struct {
	assetType string
	ext       string
}{
	"image/jpeg": {assetType: database.MediaTypeImage, ext: ".jpg"},
	"image/png":  {assetType: database.MediaTypeImage, ext: ".png"},
	"image/webp": {assetType: database.MediaTypeImage, ext: ".webp"},
	"image/gif":  {assetType: database.MediaTypeImage, ext: ".gif"},
	"video/mp4":  {assetType: database.MediaTypeVideo, ext: ".mp4"},
	"video/webm": {assetType: database.MediaTypeVideo, ext: ".webm"},
}

// Repo 是素材元数据的持久化能力，由 pkg/database.Store 实现。
type Repo interface {
	InsertMediaAsset(ctx context.Context, asset database.MediaAsset) error
	GetMediaAsset(ctx context.Context, id string) (database.MediaAsset, error)
	ListMediaAssets(ctx context.Context, assetType string, page, pageSize int) ([]database.MediaAsset, int, error)
	MarkMediaDeleting(ctx context.Context, id string) (bool, error)
	MarkMediaDeleted(ctx context.Context, id string) error
	ListMediaDeleting(ctx context.Context, limit int) ([]database.MediaAsset, error)
}

// Service 实现后台素材的上传、查询、删除与签名访问。
type Service struct {
	cfg    Config
	repo   Repo
	stores map[string]objectstore.ObjectStore
	log    *slog.Logger
	now    func() time.Time
}

// NewService 构造素材服务。stores 可以同时包含 local 与 cos，读取时按素材记录选择后端。
func NewService(cfg Config, repo Repo, stores map[string]objectstore.ObjectStore, log *slog.Logger) (*Service, error) {
	if repo == nil {
		return nil, fmt.Errorf("media: repo is required")
	}
	if len(cfg.SignSecret) == 0 {
		return nil, fmt.Errorf("media: signing secret is required")
	}
	if stores == nil || stores[cfg.StoreKind] == nil {
		return nil, fmt.Errorf("media: default object store %q is not configured", cfg.StoreKind)
	}
	if cfg.ImageMaxBytes <= 0 || cfg.VideoMaxBytes <= 0 || cfg.URLTTL <= 0 {
		return nil, fmt.Errorf("media: size limits and URL TTL must be positive")
	}
	if log == nil {
		log = slog.Default()
	}
	return &Service{cfg: cfg, repo: repo, stores: stores, log: log, now: time.Now}, nil
}

// MaxUploadBytes 返回 multipart 文件部分允许的最大字节数。
func (s *Service) MaxUploadBytes() int64 {
	if s.cfg.VideoMaxBytes > s.cfg.ImageMaxBytes {
		return s.cfg.VideoMaxBytes
	}
	return s.cfg.ImageMaxBytes
}

// Upload 校验并流式保存一个图片或视频文件。
func (s *Service) Upload(ctx context.Context, originalName string, src io.ReadSeeker, size int64) (database.MediaAsset, error) {
	if src == nil || size <= 0 {
		return database.MediaAsset{}, apperr.New(apperr.CodeInvalidArgument, "file is required and must not be empty")
	}
	if size > s.MaxUploadBytes() {
		return database.MediaAsset{}, fmt.Errorf("%w: %d bytes", ErrTooLarge, size)
	}
	if _, err := src.Seek(0, io.SeekStart); err != nil {
		return database.MediaAsset{}, fmt.Errorf("media: seek upload: %w", err)
	}
	header, err := io.ReadAll(io.LimitReader(src, 512))
	if err != nil {
		return database.MediaAsset{}, fmt.Errorf("media: read upload header: %w", err)
	}
	contentType := detectContentType(header)
	typeInfo, ok := mediaTypes[contentType]
	if !ok {
		return database.MediaAsset{}, apperr.Errorf(apperr.CodeInvalidArgument,
			"unsupported media content type %q", contentType)
	}
	limit := s.cfg.ImageMaxBytes
	if typeInfo.assetType == database.MediaTypeVideo {
		limit = s.cfg.VideoMaxBytes
	}
	if size > limit {
		return database.MediaAsset{}, fmt.Errorf("%w: %s limit is %d bytes", ErrTooLarge, typeInfo.assetType, limit)
	}

	now := s.now()
	asset := database.MediaAsset{
		AssetType:    typeInfo.assetType,
		OriginalName: cleanOriginalName(originalName, typeInfo.ext),
		ContentType:  contentType,
		SizeBytes:    size,
		StorageKind:  s.cfg.StoreKind,
		Status:       database.MediaStatusReady,
		CreatedAt:    now,
	}
	if asset.AssetType == database.MediaTypeImage && contentType != "image/webp" {
		if _, err = src.Seek(0, io.SeekStart); err != nil {
			return database.MediaAsset{}, fmt.Errorf("media: seek image: %w", err)
		}
		config, _, decodeErr := image.DecodeConfig(src)
		if decodeErr != nil || config.Width <= 0 || config.Height <= 0 {
			return database.MediaAsset{}, apperr.New(apperr.CodeInvalidArgument, "invalid image content")
		}
		asset.Width, asset.Height = config.Width, config.Height
	}

	asset.ID, err = newMediaID()
	if err != nil {
		return database.MediaAsset{}, fmt.Errorf("media: generate id: %w", err)
	}
	asset.ObjectKey = fmt.Sprintf("media/%s/%s/%s%s", asset.AssetType,
		now.Format("200601"), asset.ID, typeInfo.ext)
	store := s.stores[asset.StorageKind]
	if _, err = src.Seek(0, io.SeekStart); err != nil {
		return database.MediaAsset{}, fmt.Errorf("media: rewind upload: %w", err)
	}
	if err = store.Put(ctx, asset.ObjectKey, src, asset.SizeBytes, asset.ContentType); err != nil {
		return database.MediaAsset{}, err
	}
	if err = s.repo.InsertMediaAsset(ctx, asset); err != nil {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if delErr := store.Delete(cleanupCtx, asset.ObjectKey); delErr != nil {
			s.log.Warn("cleanup orphan media object failed", "key", asset.ObjectKey, "error", delErr)
		}
		return database.MediaAsset{}, err
	}
	return asset, nil
}

func detectContentType(header []byte) string {
	// 某些 MP4 品牌不在 net/http 的嗅探表内，ftyp 是 ISO BMFF 的固定标识。
	if len(header) >= 12 && string(header[4:8]) == "ftyp" {
		return "video/mp4"
	}
	return strings.ToLower(strings.TrimSpace(http.DetectContentType(header)))
}

func cleanOriginalName(name, ext string) string {
	name = strings.ToValidUTF8(strings.TrimSpace(name), "")
	name = strings.ReplaceAll(name, "\x00", "")
	name = path.Base(strings.ReplaceAll(name, "\\", "/"))
	if name == "" || name == "." || name == "/" {
		return "untitled" + ext
	}
	if utf8.RuneCountInString(name) > 255 {
		runes := []rune(name)
		name = string(runes[:255])
	}
	return name
}

// List 分页查询可用素材。
func (s *Service) List(ctx context.Context, assetType string, page, pageSize int) ([]database.MediaAsset, int, error) {
	assetType = strings.ToLower(strings.TrimSpace(assetType))
	if assetType != "" && assetType != database.MediaTypeImage && assetType != database.MediaTypeVideo {
		return nil, 0, apperr.New(apperr.CodeInvalidArgument, "type must be image or video")
	}
	return s.repo.ListMediaAssets(ctx, assetType, page, pageSize)
}

// Get 返回可用素材；删除中与已删除素材对外均视为不存在。
func (s *Service) Get(ctx context.Context, id string) (database.MediaAsset, error) {
	asset, err := s.repo.GetMediaAsset(ctx, strings.TrimSpace(id))
	if err != nil {
		return database.MediaAsset{}, err
	}
	if asset.Status != database.MediaStatusReady {
		return database.MediaAsset{}, database.ErrMediaNotFound
	}
	return asset, nil
}

// Delete 标记删除并移除对象；重复删除保持幂等。
func (s *Service) Delete(ctx context.Context, id string) error {
	asset, err := s.repo.GetMediaAsset(ctx, strings.TrimSpace(id))
	if errors.Is(err, database.ErrMediaNotFound) {
		return nil
	}
	if err != nil || asset.Status == database.MediaStatusDeleted {
		return err
	}
	if asset.Status == database.MediaStatusReady {
		changed, markErr := s.repo.MarkMediaDeleting(ctx, asset.ID)
		if markErr != nil {
			return markErr
		}
		if !changed {
			return nil
		}
		asset.Status = database.MediaStatusDeleting
	}
	if asset.Status != database.MediaStatusDeleting {
		return fmt.Errorf("media: invalid asset status %q", asset.Status)
	}
	return s.finishDelete(ctx, asset)
}

func (s *Service) finishDelete(ctx context.Context, asset database.MediaAsset) error {
	store := s.stores[asset.StorageKind]
	if store == nil {
		return fmt.Errorf("media: object store %q is not configured", asset.StorageKind)
	}
	if err := store.Delete(ctx, asset.ObjectKey); err != nil {
		return err
	}
	return s.repo.MarkMediaDeleted(ctx, asset.ID)
}

// StartJanitor 重试未完成的物理删除，避免删除失败后留下孤儿对象。
func (s *Service) StartJanitor(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 5 * time.Minute
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.retryDeletes(ctx)
			}
		}
	}()
}

func (s *Service) retryDeletes(ctx context.Context) {
	items, err := s.repo.ListMediaDeleting(ctx, 200)
	if err != nil {
		s.log.Warn("list deleting media failed", "error", err)
		return
	}
	for _, asset := range items {
		if err = s.finishDelete(ctx, asset); err != nil {
			s.log.Warn("retry media delete failed", "media_id", asset.ID, "error", err)
		}
	}
}

// SignedURL 生成素材临时内容地址。
func (s *Service) SignedURL(id string) string {
	exp := s.now().Add(s.cfg.URLTTL).Unix()
	return fmt.Sprintf("/api/media/%s/content?exp=%d&sig=%s",
		url.PathEscape(id), exp, s.sign(id, exp))
}

// VerifySignedURL 校验素材内容地址的签名与有效期。
func (s *Service) VerifySignedURL(id, expRaw, sig string) bool {
	exp, err := strconv.ParseInt(expRaw, 10, 64)
	if err != nil || s.now().Unix() > exp {
		return false
	}
	return hmac.Equal([]byte(s.sign(id, exp)), []byte(sig))
}

func (s *Service) sign(id string, exp int64) string {
	mac := hmac.New(sha256.New, s.cfg.SignSecret)
	_, _ = mac.Write([]byte("media|"))
	_, _ = mac.Write([]byte(id))
	_, _ = mac.Write([]byte("|"))
	_, _ = mac.Write([]byte(strconv.FormatInt(exp, 10)))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// Open 打开本地素材。返回的动态类型在本地存储下同时实现 io.Seeker。
func (s *Service) Open(ctx context.Context, asset database.MediaAsset) (io.ReadCloser, int64, error) {
	store := s.stores[asset.StorageKind]
	if store == nil {
		return nil, 0, fmt.Errorf("media: object store %q is not configured", asset.StorageKind)
	}
	return store.Open(ctx, asset.ObjectKey)
}

// Presign 返回 COS 素材的临时下载地址。
func (s *Service) Presign(ctx context.Context, asset database.MediaAsset) (string, error) {
	store := s.stores[asset.StorageKind]
	if store == nil {
		return "", fmt.Errorf("media: object store %q is not configured", asset.StorageKind)
	}
	return store.PresignGet(ctx, asset.ObjectKey, s.cfg.URLTTL)
}

func newMediaID() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}
