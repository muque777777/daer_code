package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/muque777777/daer_code/internal/media"
	"github.com/muque777777/daer_code/internal/objectstore"
	"github.com/muque777777/daer_code/pkg/database"
)

type adminMediaRepo struct {
	assets map[string]database.MediaAsset
}

func (r *adminMediaRepo) InsertMediaAsset(_ context.Context, asset database.MediaAsset) error {
	r.assets[asset.ID] = asset
	return nil
}

func (r *adminMediaRepo) GetMediaAsset(_ context.Context, id string) (database.MediaAsset, error) {
	asset, ok := r.assets[id]
	if !ok {
		return database.MediaAsset{}, database.ErrMediaNotFound
	}
	return asset, nil
}

func (r *adminMediaRepo) ListMediaAssets(_ context.Context, _ string, _, _ int) ([]database.MediaAsset, int, error) {
	items := make([]database.MediaAsset, 0, len(r.assets))
	for _, asset := range r.assets {
		if asset.Status == database.MediaStatusReady {
			items = append(items, asset)
		}
	}
	return items, len(items), nil
}

func (r *adminMediaRepo) MarkMediaDeleting(_ context.Context, id string) (bool, error) {
	asset := r.assets[id]
	asset.Status = database.MediaStatusDeleting
	r.assets[id] = asset
	return true, nil
}

func (r *adminMediaRepo) MarkMediaDeleted(_ context.Context, id string) error {
	asset := r.assets[id]
	asset.Status = database.MediaStatusDeleted
	r.assets[id] = asset
	return nil
}

func (r *adminMediaRepo) ListMediaDeleting(context.Context, int) ([]database.MediaAsset, error) {
	return nil, nil
}

func newAdminMediaService(t *testing.T) *media.Service {
	t.Helper()
	local, err := objectstore.NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatalf("new local store: %v", err)
	}
	cfg := media.Config{
		StoreKind: "local", ImageMaxBytes: 1 << 20, VideoMaxBytes: 2 << 20,
		URLTTL: time.Minute, SignSecret: []byte("admin-media-test"),
	}
	svc, err := media.NewService(cfg, &adminMediaRepo{assets: make(map[string]database.MediaAsset)},
		map[string]objectstore.ObjectStore{"local": local}, nil)
	if err != nil {
		t.Fatalf("new media service: %v", err)
	}
	return svc
}

func TestMediaUploadListContentRangeAndDelete(t *testing.T) {
	server, _ := newTestServer(t)
	server.cfg.Media = newAdminMediaService(t)
	handler := server.Handler()

	var imageBody bytes.Buffer
	if err := png.Encode(&imageBody, image.NewRGBA(image.Rect(0, 0, 2, 3))); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", "demo.png")
	if err != nil {
		t.Fatalf("create multipart file: %v", err)
	}
	_, _ = io.Copy(part, &imageBody)
	_ = writer.Close()

	req := httptest.NewRequest(http.MethodPost, "/api/media", &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("upload without token status = %d, want 401", rec.Code)
	}

	req = httptest.NewRequest(http.MethodPost, "/api/media", bytes.NewReader(body.Bytes()))
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+testToken)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("upload status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var uploaded struct {
		Asset mediaAssetView `json:"asset"`
	}
	if err = json.Unmarshal(rec.Body.Bytes(), &uploaded); err != nil {
		t.Fatalf("decode upload response: %v", err)
	}
	asset := uploaded.Asset
	if asset.ID == "" || asset.PreviewURL == "" || asset.Width != 2 || asset.Height != 3 {
		t.Fatalf("unexpected upload response: %+v", asset)
	}
	if asset.AccessURL != "http://example.com/media/"+asset.ID {
		t.Fatalf("access_url = %q", asset.AccessURL)
	}

	rec = request(t, handler, http.MethodGet, "/api/media?type=image", testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("list status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var listed struct {
		Items []mediaAssetView `json:"items"`
		Total int              `json:"total"`
	}
	if err = json.Unmarshal(rec.Body.Bytes(), &listed); err != nil || listed.Total != 1 || len(listed.Items) != 1 {
		t.Fatalf("unexpected list response: total=%d items=%d err=%v", listed.Total, len(listed.Items), err)
	}

	req = httptest.NewRequest(http.MethodGet, asset.PreviewURL, nil)
	req.Header.Set("Range", "bytes=0-3")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent || rec.Body.Len() != 4 || rec.Header().Get("Content-Range") == "" {
		t.Fatalf("range status = %d, bytes = %d, headers = %+v", rec.Code, rec.Body.Len(), rec.Header())
	}
	req = httptest.NewRequest(http.MethodHead, asset.PreviewURL, nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.Len() != 0 || rec.Header().Get("Content-Length") == "" {
		t.Fatalf("HEAD status = %d, bytes = %d, headers = %+v", rec.Code, rec.Body.Len(), rec.Header())
	}
	rec = request(t, handler, http.MethodGet, "/api/media/"+asset.ID+"/content", "")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("unsigned content status = %d, want 403", rec.Code)
	}
	// 公开访问地址不需要 Admin Token，也不带会过期的签名参数。
	rec = request(t, handler, http.MethodGet, "/media/"+asset.ID, "")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("public content status = %d, headers = %+v", rec.Code, rec.Header())
	}

	rec = request(t, handler, http.MethodDelete, "/api/media/"+asset.ID, testToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete status = %d, body = %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodGet, asset.PreviewURL, nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("deleted content status = %d, want 404", rec.Code)
	}
	rec = request(t, handler, http.MethodGet, "/media/"+asset.ID, "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("deleted public content status = %d, want 404", rec.Code)
	}
	if _, err = server.cfg.Media.Get(context.Background(), asset.ID); !errors.Is(err, database.ErrMediaNotFound) {
		t.Fatalf("deleted asset still visible: %v", err)
	}
}
