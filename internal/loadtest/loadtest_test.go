package loadtest

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"
)

// TestHarnessSmoke 用较小规模验证压测工具本身可用，避免 make check 被大规模压测拖慢。
func TestHarnessSmoke(t *testing.T) {
	report, err := Run(context.Background(), Options{
		Rooms:       6,
		Parallel:    3,
		RoomTimeout: 10 * time.Second,
		Logger:      slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if report.Rooms != 6 {
		t.Fatalf("expected 6 rooms, got %d", report.Rooms)
	}
	if report.Failed != 0 {
		t.Fatalf("unexpected failures:\n%s", report)
	}
	for _, stage := range []string{"dial", "create", "join", "start"} {
		if _, ok := report.Latency[stage]; !ok {
			t.Fatalf("missing latency for stage %q", stage)
		}
	}
}
