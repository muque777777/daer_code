package service

import (
	"errors"
	"testing"
	"time"

	"github.com/muque777777/daer_code/internal/apperr"
)

func TestClampQueryWindowDefault(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)

	start, end, err := ClampQueryWindow(0, 0, now)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !end.Equal(now) {
		t.Fatalf("end = %v, want %v", end, now)
	}
	if want := now.Add(-CompetitionQueryWindow); !start.Equal(want) {
		t.Fatalf("start = %v, want %v", start, want)
	}
}

func TestClampQueryWindowClampsFutureEnd(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	future := now.Add(48 * time.Hour).UnixMilli()

	_, end, err := ClampQueryWindow(0, future, now)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !end.Equal(now) {
		t.Fatalf("end = %v, want clamped to now %v", end, now)
	}
}

func TestClampQueryWindowClampsOldStart(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	old := now.Add(-31 * 24 * time.Hour).UnixMilli()

	start, end, err := ClampQueryWindow(old, 0, now)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if want := end.Add(-CompetitionQueryWindow); !start.Equal(want) {
		t.Fatalf("start = %v, want clamped to %v", start, want)
	}
}

func TestClampQueryWindowInvalidRange(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	startMs := now.UnixMilli()
	endMs := now.Add(-time.Hour).UnixMilli()

	_, _, err := ClampQueryWindow(startMs, endMs, now)
	var appErr *apperr.Error
	if !errors.As(err, &appErr) || appErr.Code != apperr.CodeInvalidArgument {
		t.Fatalf("err = %v, want INVALID_ARGUMENT", err)
	}
}

func TestClampQueryWindowKeepsValidRange(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	startMs := now.Add(-48 * time.Hour).UnixMilli()
	endMs := now.Add(-24 * time.Hour).UnixMilli()

	start, end, err := ClampQueryWindow(startMs, endMs, now)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !start.Equal(time.UnixMilli(startMs)) || !end.Equal(time.UnixMilli(endMs)) {
		t.Fatalf("range = %v ~ %v, want %v ~ %v", start, end, time.UnixMilli(startMs), time.UnixMilli(endMs))
	}
}

func TestRandomCompetitionID(t *testing.T) {
	for i := 0; i < 200; i++ {
		id, err := randomCompetitionID()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(id) != competitionIDDigits {
			t.Fatalf("id = %q, want %d digits", id, competitionIDDigits)
		}
		for _, c := range id {
			if c < '0' || c > '9' {
				t.Fatalf("id = %q, want numeric only", id)
			}
		}
		if id[0] == '0' {
			t.Fatalf("id = %q, want 6 位且非 0 开头", id)
		}
	}
}
