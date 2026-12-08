package database

import (
	"testing"
	"time"
)

func TestDayStartCST(t *testing.T) {
	in := time.Date(2026, 12, 8, 23, 59, 59, 0, time.UTC)
	got := dayStartCST(in)
	want := time.Date(2026, 12, 9, 0, 0, 0, 0, historyCST)
	if !got.Equal(want) {
		t.Fatalf("dayStartCST = %v, want %v", got, want)
	}
}

func TestWeekStartCST(t *testing.T) {
	cases := []struct {
		in   time.Time
		want string
	}{
		{time.Date(2026, 12, 7, 10, 0, 0, 0, historyCST), "2026-12-07"},
		{time.Date(2026, 12, 8, 10, 0, 0, 0, historyCST), "2026-12-07"},
		{time.Date(2026, 12, 13, 22, 0, 0, 0, historyCST), "2026-12-07"},
		{time.Date(2026, 12, 14, 1, 0, 0, 0, historyCST), "2026-12-14"},
	}
	for _, c := range cases {
		if got := weekStartCST(c.in).Format("2006-01-02"); got != c.want {
			t.Fatalf("weekStartCST(%v) = %s, want %s", c.in, got, c.want)
		}
	}
}

func TestPartitionName(t *testing.T) {
	start := time.Date(2026, 12, 7, 0, 0, 0, 0, historyCST)
	if got := partitionName(roundsParent, start); got != "daer_rounds_p20261207" {
		t.Fatalf("partitionName = %s", got)
	}
	if !validPartitionName(roundsParent, "daer_rounds_p20261207") {
		t.Fatal("合法分区名被拒绝")
	}
	for _, name := range []string{
		"daer_rounds_p2026127",
		"daer_rounds_20261207",
		"daer_rounds_p2026120a",
		"daer_rounds_p20261207;drop",
	} {
		if validPartitionName(roundsParent, name) {
			t.Fatalf("非法分区名 %q 被接受", name)
		}
	}
}

func TestHistoryRetentionNormalized(t *testing.T) {
	r := HistoryRetention{SummaryDays: 0, ReplayDays: 0, AheadDays: 0}.normalized()
	if r.SummaryDays != defaultSummaryRetentionDays || r.ReplayDays != defaultReplayRetentionDays || r.AheadDays != defaultPartitionAheadDays {
		t.Fatalf("默认值异常: %+v", r)
	}
	r = HistoryRetention{SummaryDays: 30, ReplayDays: 60, AheadDays: 30}.normalized()
	if r.ReplayDays != 30 || r.AheadDays != 14 {
		t.Fatalf("边界收敛异常: %+v", r)
	}
}
