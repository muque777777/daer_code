package voice

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/url"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/muque777777/daer_code/pkg/database"
)

type fakeRepo struct {
	mu   sync.Mutex
	msgs map[string]database.VoiceMessage
}

func newFakeRepo() *fakeRepo { return &fakeRepo{msgs: map[string]database.VoiceMessage{}} }

func (r *fakeRepo) InsertVoiceMessage(_ context.Context, m database.VoiceMessage) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.msgs[m.ID] = m
	return nil
}

func (r *fakeRepo) GetVoiceMessage(_ context.Context, id string) (database.VoiceMessage, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	m, ok := r.msgs[id]
	if !ok {
		return database.VoiceMessage{}, database.ErrVoiceNotFound
	}
	return m, nil
}

func (r *fakeRepo) GetVoiceMessageByTrace(_ context.Context, traceID string) (database.VoiceMessage, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, m := range r.msgs {
		if m.TraceID == traceID {
			return m, nil
		}
	}
	return database.VoiceMessage{}, database.ErrVoiceNotFound
}

func (r *fakeRepo) SetVoiceTrace(_ context.Context, id, traceID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	m := r.msgs[id]
	m.TraceID = traceID
	r.msgs[id] = m
	return nil
}

func (r *fakeRepo) MarkVoiceChecked(_ context.Context, id, status, traceID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	m := r.msgs[id]
	m.Status = status
	if traceID != "" {
		m.TraceID = traceID
	}
	now := time.Now()
	m.CheckedAt = &now
	r.msgs[id] = m
	return nil
}

func (r *fakeRepo) MarkVoiceRevoked(_ context.Context, id, reason string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	m := r.msgs[id]
	m.Status = database.VoiceStatusRevoked
	m.RevokeReason = reason
	r.msgs[id] = m
	return nil
}

func (r *fakeRepo) MarkVoiceDeleted(_ context.Context, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	m := r.msgs[id]
	m.Status = database.VoiceStatusDeleted
	r.msgs[id] = m
	return nil
}

func (r *fakeRepo) ExpiredVoiceMessages(context.Context, int) ([]database.VoiceMessage, error) {
	return nil, nil
}

func (r *fakeRepo) CountUserVoiceSince(_ context.Context, userID string, since time.Time) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	count := 0
	for _, m := range r.msgs {
		if m.UserID == userID && !m.CreatedAt.Before(since) {
			count++
		}
	}
	return count, nil
}

func (r *fakeRepo) GetUserOpenID(context.Context, string) (string, error) {
	return "openid-test", nil
}

func (r *fakeRepo) PurgeVoiceMessagesBefore(context.Context, time.Time) (int64, error) {
	return 0, nil
}

type fakePublisher struct {
	mu      sync.Mutex
	notices []RevokeNotice
}

func (p *fakePublisher) Publish(_ context.Context, notice RevokeNotice) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.notices = append(p.notices, notice)
	return nil
}

func newTestService(t *testing.T) (*Service, *fakeRepo, *fakePublisher) {
	t.Helper()
	cfg := Config{
		StoreKind:     "local",
		LocalDir:      t.TempDir(),
		PublicBaseURL: "https://example.com",
		SignSecret:    []byte("test-secret"),
		TTL:           24 * time.Hour,
		MaxBytes:      256 << 10,
		MaxPerDay:     10,
		PlayTTL:       time.Hour,
		CheckTTL:      time.Hour,
	}
	store, err := NewLocalStore(cfg.LocalDir)
	if err != nil {
		t.Fatalf("new local store: %v", err)
	}
	repo := newFakeRepo()
	pub := &fakePublisher{}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	return NewService(cfg, store, repo, nil, pub, log), repo, pub
}

func TestSignedURLVerification(t *testing.T) {
	svc, _, _ := newTestService(t)
	signed := svc.SignedURL("voice-1", time.Hour)

	parsed, err := url.Parse(signed)
	if err != nil {
		t.Fatalf("parse signed url: %v", err)
	}
	query := parsed.Query()
	exp := query.Get("exp")
	sig := query.Get("sig")
	if !svc.VerifySignedURL("voice-1", exp, sig) {
		t.Fatal("valid signature rejected")
	}
	if svc.VerifySignedURL("voice-2", exp, sig) {
		t.Fatal("signature accepted for another voice key")
	}
	expired := strconv.FormatInt(time.Now().Add(-time.Minute).Unix(), 10)
	if svc.VerifySignedURL("voice-1", expired, sig) {
		t.Fatal("expired signature accepted")
	}
}

func TestUploadAndReport(t *testing.T) {
	svc, repo, pub := newTestService(t)
	ctx := context.Background()

	result, err := svc.Upload(ctx, "1001", "room-1", bytes.Repeat([]byte{1}, 1024), 5000, "audio/aac")
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	if result.VoiceKey == "" {
		t.Fatal("empty voice key")
	}
	if _, err = repo.GetVoiceMessage(ctx, result.VoiceKey); err != nil {
		t.Fatalf("voice message not persisted: %v", err)
	}

	if _, err = svc.Upload(ctx, "1001", "room-1", nil, 5000, "audio/aac"); err == nil {
		t.Fatal("empty audio accepted")
	}
	if _, err = svc.Upload(ctx, "1001", "room-1", bytes.Repeat([]byte{1}, 16), 0, "audio/aac"); err == nil {
		t.Fatal("zero duration accepted")
	}
	if _, err = svc.Upload(ctx, "1001", "room-1", bytes.Repeat([]byte{1}, 16), 1000, "text/html"); err == nil {
		t.Fatal("unsupported content type accepted")
	}
	if err = svc.ValidateForRoom(ctx, "1002", "room-1", result.VoiceKey); err == nil {
		t.Fatal("validate accepted another user's voice")
	}
	if err = svc.ValidateForRoom(ctx, "1001", "room-1", result.VoiceKey); err != nil {
		t.Fatalf("validate rejected owner: %v", err)
	}

	revoked, err := svc.Report(ctx, "1002", result.VoiceKey, "abuse")
	if err != nil {
		t.Fatalf("report: %v", err)
	}
	if !revoked {
		t.Fatal("report did not revoke")
	}
	msg, err := repo.GetVoiceMessage(ctx, result.VoiceKey)
	if err != nil {
		t.Fatalf("get revoked: %v", err)
	}
	if msg.Status != database.VoiceStatusRevoked {
		t.Fatalf("status = %s, want revoked", msg.Status)
	}
	pub.mu.Lock()
	noticeCount := len(pub.notices)
	pub.mu.Unlock()
	if noticeCount != 1 {
		t.Fatalf("published %d notices, want 1", noticeCount)
	}
}

func TestHandleMediaCheckRisky(t *testing.T) {
	svc, repo, pub := newTestService(t)
	ctx := context.Background()

	result, err := svc.Upload(ctx, "1001", "room-1", bytes.Repeat([]byte{2}, 512), 3000, "audio/aac")
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	if err = repo.SetVoiceTrace(ctx, result.VoiceKey, "trace-1"); err != nil {
		t.Fatalf("set trace: %v", err)
	}

	if err = svc.HandleMediaCheck(ctx, MediaCheckPayload{
		Event:   "wxa_media_check",
		TraceID: "trace-1",
		Result:  &MediaCheckResult{Suggest: "risky", Label: 20001},
	}); err != nil {
		t.Fatalf("handle risky: %v", err)
	}
	msg, err := repo.GetVoiceMessage(ctx, result.VoiceKey)
	if err != nil {
		t.Fatalf("get message: %v", err)
	}
	if msg.Status != database.VoiceStatusRevoked {
		t.Fatalf("status = %s, want revoked", msg.Status)
	}
	pub.mu.Lock()
	defer pub.mu.Unlock()
	if len(pub.notices) != 1 {
		t.Fatalf("published %d notices, want 1", len(pub.notices))
	}
}

func TestLocalStoreRejectsTraversal(t *testing.T) {
	store, err := NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	if err = store.Put(context.Background(), "../escape.aac", bytes.NewReader([]byte{1}), 1, "audio/aac"); err == nil {
		t.Fatal("path traversal accepted")
	}
	if _, _, err = store.Open(context.Background(), "../escape.aac"); err == nil {
		t.Fatal("path traversal open accepted")
	}
}
