package meta

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestSignerRoundTrip(t *testing.T) {
	signer := NewSigner([]byte("0123456789abcdef0123456789abcdef"), 15*time.Minute)

	token, claims, err := signer.Sign("user-1", "session-1")
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	if claims.UserID != "user-1" || claims.SessionID != "session-1" {
		t.Fatalf("claims = %+v", claims)
	}

	got, err := signer.Verify(token)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if got.UserID != claims.UserID || got.SessionID != claims.SessionID || got.ExpiresAt != claims.ExpiresAt {
		t.Fatalf("verified claims = %+v, want %+v", got, claims)
	}
}

func TestSignerRejectsTamperedToken(t *testing.T) {
	signer := NewSigner([]byte("0123456789abcdef0123456789abcdef"), time.Minute)
	token, _, err := signer.Sign("user-1", "session-1")
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}

	parts := strings.Split(token, ".")
	signature := parts[2]
	last := byte('A')
	if signature[len(signature)-1] == last {
		last = 'B'
	}
	forged := parts[0] + "." + parts[1] + "." + signature[:len(signature)-1] + string(last)
	if _, err = signer.Verify(forged); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("tampered signature err = %v, want ErrInvalidToken", err)
	}
	if _, err = signer.Verify("not-a-token"); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("malformed token err = %v, want ErrInvalidToken", err)
	}
}

func TestSignerRejectsOtherSecret(t *testing.T) {
	first := NewSigner([]byte("secret-one-secret-one-secret-111"), time.Minute)
	second := NewSigner([]byte("secret-two-secret-two-secret-222"), time.Minute)

	token, _, err := first.Sign("user-1", "session-1")
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	if _, err = second.Verify(token); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("err = %v, want ErrInvalidToken", err)
	}
}

func TestSignerRejectsExpiredToken(t *testing.T) {
	signer := NewSigner([]byte("0123456789abcdef0123456789abcdef"), time.Minute)
	base := time.Now()
	signer.now = func() time.Time { return base }

	token, _, err := signer.Sign("user-1", "session-1")
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}

	signer.now = func() time.Time { return base.Add(2 * time.Minute) }
	if _, err = signer.Verify(token); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expired token err = %v, want ErrInvalidToken", err)
	}
}
