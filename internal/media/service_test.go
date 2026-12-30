package media

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"io"
	"log/slog"
	"net/url"
	"os"
	"sort"
	"testing"
	"time"

	"github.com/muque777777/daer_code/internal/objectstore"
	"github.com/muque777777/daer_code/pkg/database"
)

type fakeMediaRepo struct {
	assets     map[string]database.MediaAsset
	insertErr  error
	lastInsert database.MediaAsset
}

func newFakeMediaRepo() *fakeMediaRepo {
	return &fakeMediaRepo{assets: make(map[string]database.MediaAsset)}
}

func (r *fakeMediaRepo) InsertMediaAsset(_ context.Context, asset database.MediaAsset) error {
	r.lastInsert = asset
	if r.insertErr != nil {
		return r.insertErr
	}
	r.assets[asset.ID] = asset
	return nil
}

func (r *fakeMediaRepo) GetMediaAsset(_ context.Context, id string) (database.MediaAsset, error) {
	asset, ok := r.assets[id]
	if !ok {
		return database.MediaAsset{}, database.ErrMediaNotFound
	}
	return asset, nil
}

func (r *fakeMediaRepo) ListMediaAssets(_ context.Context, assetType string, page, pageSize int) ([]database.MediaAsset, int, error) {
	items := make([]database.MediaAsset, 0)
	for _, asset := range r.assets {
		if asset.Status == database.MediaStatusReady && (assetType == "" || asset.AssetType == assetType) {
			items = append(items, asset)
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].CreatedAt.After(items[j].CreatedAt) })
	total := len(items)
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = 20
	}
	start := (page - 1) * pageSize
	if start >= total {
		return []database.MediaAsset{}, total, nil
	}
	end := min(start+pageSize, total)
	return items[start:end], total, nil
}

func (r *fakeMediaRepo) MarkMediaDeleting(_ context.Context, id string) (bool, error) {
	asset, ok := r.assets[id]
	if !ok || asset.Status != database.MediaStatusReady {
		return false, nil
	}
	asset.Status = database.MediaStatusDeleting
	r.assets[id] = asset
	return true, nil
}

func (r *fakeMediaRepo) MarkMediaDeleted(_ context.Context, id string) error {
	asset := r.assets[id]
	asset.Status = database.MediaStatusDeleted
	r.assets[id] = asset
	return nil
}

func (r *fakeMediaRepo) ListMediaDeleting(_ context.Context, _ int) ([]database.MediaAsset, error) {
	items := make([]database.MediaAsset, 0)
	for _, asset := range r.assets {
		if asset.Status == database.MediaStatusDeleting {
			items = append(items, asset)
		}
	}
	return items, nil
}

func newTestMediaService(t *testing.T) (*Service, *fakeMediaRepo, *objectstore.LocalStore) {
	t.Helper()
	local, err := objectstore.NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatalf("new local store: %v", err)
	}
	repo := newFakeMediaRepo()
	cfg := Config{
		StoreKind: "local", ImageMaxBytes: 1 << 20, VideoMaxBytes: 2 << 20,
		URLTTL: time.Minute, SignSecret: []byte("media-test-secret"),
	}
	svc, err := NewService(cfg, repo, map[string]objectstore.ObjectStore{"local": local},
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("new media service: %v", err)
	}
	return svc, repo, local
}

func testPNG(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 3))); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func TestUploadImageSignListAndDelete(t *testing.T) {
	svc, _, local := newTestMediaService(t)
	ctx := context.Background()
	content := testPNG(t)
	asset, err := svc.Upload(ctx, "demo.png", bytes.NewReader(content), int64(len(content)))
	if err != nil {
		t.Fatalf("upload image: %v", err)
	}
	if asset.AssetType != database.MediaTypeImage || asset.ContentType != "image/png" {
		t.Fatalf("unexpected image metadata: %+v", asset)
	}
	if asset.Width != 2 || asset.Height != 3 || asset.StorageKind != "local" {
		t.Fatalf("unexpected dimensions or storage: %+v", asset)
	}
	reader, size, err := local.Open(ctx, asset.ObjectKey)
	if err != nil {
		t.Fatalf("open stored image: %v", err)
	}
	stored, err := io.ReadAll(reader)
	_ = reader.Close()
	if err != nil || size != int64(len(content)) || !bytes.Equal(stored, content) {
		t.Fatalf("stored content mismatch: size=%d err=%v", size, err)
	}

	parsed, err := url.Parse(svc.SignedURL(asset.ID))
	if err != nil {
		t.Fatalf("parse signed URL: %v", err)
	}
	query := parsed.Query()
	if !svc.VerifySignedURL(asset.ID, query.Get("exp"), query.Get("sig")) {
		t.Fatal("valid media signature rejected")
	}
	if svc.VerifySignedURL("another-id", query.Get("exp"), query.Get("sig")) {
		t.Fatal("signature accepted for another asset")
	}
	items, total, err := svc.List(ctx, database.MediaTypeImage, 1, 20)
	if err != nil || total != 1 || len(items) != 1 {
		t.Fatalf("list images: items=%d total=%d err=%v", len(items), total, err)
	}
	if _, _, err = svc.List(ctx, "audio", 1, 20); err == nil {
		t.Fatal("invalid media type accepted")
	}

	if err = svc.Delete(ctx, asset.ID); err != nil {
		t.Fatalf("delete image: %v", err)
	}
	if _, err = svc.Get(ctx, asset.ID); !errors.Is(err, database.ErrMediaNotFound) {
		t.Fatalf("deleted asset still visible: %v", err)
	}
	if _, _, err = local.Open(ctx, asset.ObjectKey); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("deleted object still exists: %v", err)
	}
	if err = svc.Delete(ctx, asset.ID); err != nil {
		t.Fatalf("repeated delete is not idempotent: %v", err)
	}
}

func TestUploadRejectsInvalidAndOversizedFiles(t *testing.T) {
	svc, _, _ := newTestMediaService(t)
	ctx := context.Background()
	html := []byte("<html><body>not an image</body></html>")
	if _, err := svc.Upload(ctx, "fake.png", bytes.NewReader(html), int64(len(html))); err == nil {
		t.Fatal("HTML disguised as PNG accepted")
	}
	brokenPNG := []byte("\x89PNG\r\n\x1a\nbroken")
	if _, err := svc.Upload(ctx, "broken.png", bytes.NewReader(brokenPNG), int64(len(brokenPNG))); err == nil {
		t.Fatal("broken PNG accepted")
	}
	content := testPNG(t)
	svc.cfg.ImageMaxBytes = int64(len(content) - 1)
	if _, err := svc.Upload(ctx, "large.png", bytes.NewReader(content), int64(len(content))); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("oversized image error = %v, want ErrTooLarge", err)
	}
}

func TestUploadMetadataFailureRemovesObject(t *testing.T) {
	svc, repo, local := newTestMediaService(t)
	repo.insertErr = errors.New("database unavailable")
	content := testPNG(t)
	_, err := svc.Upload(context.Background(), "demo.png", bytes.NewReader(content), int64(len(content)))
	if !errors.Is(err, repo.insertErr) {
		t.Fatalf("upload error = %v, want insert error", err)
	}
	if _, _, openErr := local.Open(context.Background(), repo.lastInsert.ObjectKey); !errors.Is(openErr, os.ErrNotExist) {
		t.Fatalf("orphan object was not removed: %v", openErr)
	}
}

func TestDetectMP4ByFileTypeBox(t *testing.T) {
	header := []byte{0, 0, 0, 24, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm'}
	if got := detectContentType(header); got != "video/mp4" {
		t.Fatalf("detectContentType = %q, want video/mp4", got)
	}
}

func TestUploadVideoUsesVideoLimitAndObjectPrefix(t *testing.T) {
	svc, _, local := newTestMediaService(t)
	content := []byte{0, 0, 0, 24, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm', 0, 0, 0, 0}
	asset, err := svc.Upload(context.Background(), "demo.mp4", bytes.NewReader(content), int64(len(content)))
	if err != nil {
		t.Fatalf("upload mp4: %v", err)
	}
	if asset.AssetType != database.MediaTypeVideo || asset.ContentType != "video/mp4" {
		t.Fatalf("unexpected video metadata: %+v", asset)
	}
	if len(asset.ObjectKey) < 12 || asset.ObjectKey[:12] != "media/video/" {
		t.Fatalf("unexpected video object key: %q", asset.ObjectKey)
	}
	reader, _, err := local.Open(context.Background(), asset.ObjectKey)
	if err != nil {
		t.Fatalf("open stored video: %v", err)
	}
	_ = reader.Close()
}
