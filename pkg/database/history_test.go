package database

import (
	"testing"
	"time"
)

func TestCursorRoundTrip(t *testing.T) {
	finishedAt := time.Date(2026, 12, 2, 10, 20, 30, 123456789, time.UTC)
	roundID := "0b2b0c1e-5f1a-4b8c-9d7e-2f3a4b5c6d7e"

	cursor := encodeCursor(finishedAt, roundID)
	gotTime, gotID, ok := decodeCursor(cursor)
	if !ok {
		t.Fatalf("游标解码失败: %s", cursor)
	}
	if !gotTime.Equal(finishedAt) || gotID != roundID {
		t.Fatalf("游标往返不一致: (%v, %s)", gotTime, gotID)
	}
}

func TestDecodeCursorInvalid(t *testing.T) {
	for _, cursor := range []string{"", "not-base64", "YWJj"} {
		if _, _, ok := decodeCursor(cursor); ok {
			t.Fatalf("非法游标 %q 不应解码成功", cursor)
		}
	}
}
