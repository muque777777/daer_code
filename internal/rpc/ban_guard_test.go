package rpc

import (
	"context"
	"errors"
	"testing"
	"time"
)

type fakeBanChecker struct {
	banned bool
	err    error
	calls  int
}

func (f *fakeBanChecker) IsUserBanned(context.Context, string) (bool, error) {
	f.calls++
	return f.banned, f.err
}

func TestBanGuardCachesResult(t *testing.T) {
	checker := &fakeBanChecker{banned: true}
	guard := newBanGuard(checker)
	now := time.Now()
	guard.now = func() time.Time { return now }
	guard.ttl = time.Minute

	banned, err := guard.isBanned(context.Background(), "u-1")
	if err != nil || !banned {
		t.Fatalf("first check = (%v, %v), want (true, nil)", banned, err)
	}
	if banned, err = guard.isBanned(context.Background(), "u-1"); err != nil || !banned {
		t.Fatalf("cached check = (%v, %v), want (true, nil)", banned, err)
	}
	if checker.calls != 1 {
		t.Fatalf("checker calls = %d, want 1", checker.calls)
	}

	now = now.Add(2 * time.Minute)
	if _, err = guard.isBanned(context.Background(), "u-1"); err != nil {
		t.Fatalf("expired check: %v", err)
	}
	if checker.calls != 2 {
		t.Fatalf("checker calls after expiry = %d, want 2", checker.calls)
	}
}

func TestBanGuardFailsOpenOnError(t *testing.T) {
	checker := &fakeBanChecker{err: errors.New("database unavailable")}
	guard := newBanGuard(checker)

	banned, err := guard.isBanned(context.Background(), "u-1")
	if err == nil {
		t.Fatal("expected ban check error")
	}
	if banned {
		t.Fatal("ban check failure should not mark user as banned")
	}
}
