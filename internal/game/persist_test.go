package game

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"
)

func TestPersistStateRoundTrip(t *testing.T) {
	engine := NewEngine([]string{"user-1", "user-2", "user-3"}, DefaultRuleConfig(), 0, 20260305)
	if err := engine.Start(); err != nil {
		t.Fatalf("start engine: %v", err)
	}
	if engine.Phase() == PhaseDeclaring {
		engine.ExpireDeclare(time.Now().Add(time.Hour))
	}

	engine.Player(0).TanDaActive = true
	engine.Player(0).TanDaMinFan = 3

	exported := engine.ExportState()
	data, err := json.Marshal(exported)
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	var decoded PersistState
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("unmarshal snapshot: %v", err)
	}

	restored, err := RestoreEngine(decoded)
	if err != nil {
		t.Fatalf("restore engine: %v", err)
	}
	if got := restored.Phase(); got != engine.Phase() {
		t.Fatalf("phase mismatch: got %v want %v", got, engine.Phase())
	}
	if got := restored.CurrentSeat(); got != engine.CurrentSeat() {
		t.Fatalf("current seat mismatch: got %d want %d", got, engine.CurrentSeat())
	}
	if got := restored.WallRemain(); got != engine.WallRemain() {
		t.Fatalf("wall mismatch: got %d want %d", got, engine.WallRemain())
	}
	if !reflect.DeepEqual(exported, restored.ExportState()) {
		t.Fatal("restored engine state differs from snapshot")
	}
	for seat := 0; seat < engine.PlayerCount(); seat++ {
		if !snapshotsEqual(engine.SnapshotFor(seat), restored.SnapshotFor(seat)) {
			t.Fatalf("seat %d snapshot differs after restore", seat)
		}
	}
}

// snapshotsEqual 比较两个快照，忽略 time.Time 的单调时钟读数。
// 原始引擎的截止时间来自 time.Now()（带 monotonic），恢复后由快照纳秒重建（无
// monotonic），两者 reflect.DeepEqual 不相等，但同一时刻的语义一致。
// 恢复后的引擎必须显式初始化所有可写 map，避免旧快照缺字段时写入 nil map 导致 panic。
func TestRestoreEngineInitializesMaps(t *testing.T) {
	engine := NewEngine([]string{"a", "b", "c"}, DefaultRuleConfig(), 0, 11)
	if err := engine.Start(); err != nil {
		t.Fatalf("start engine: %v", err)
	}
	if engine.Phase() == PhaseDeclaring {
		engine.ExpireDeclare(time.Now().Add(time.Hour))
	}

	restored, err := RestoreEngine(engine.ExportState())
	if err != nil {
		t.Fatalf("restore engine: %v", err)
	}
	for seat, player := range restored.players {
		if player.PassedChi == nil {
			t.Fatalf("seat %d PassedChi map is nil", seat)
		}
		if player.dealtQuads == nil {
			t.Fatalf("seat %d dealtQuads map is nil", seat)
		}
	}
	if restored.claim.pending == nil || restored.claim.claims == nil || restored.claim.responded == nil {
		t.Fatalf("claim maps are nil after restore: %+v", restored.claim)
	}

	card := Card{Suit: SuitLower, Rank: 1}
	restored.players[0].markPassedChi([]Card{card})
	if !restored.players[0].passedChi(card) {
		t.Fatal("passed chi not recorded after restore")
	}
}

func snapshotsEqual(a, b Snapshot) bool {
	a.ClaimExpiry = a.ClaimExpiry.Round(0)
	b.ClaimExpiry = b.ClaimExpiry.Round(0)
	a.ActionExpiry = a.ActionExpiry.Round(0)
	b.ActionExpiry = b.ActionExpiry.Round(0)
	a.DeclareExpiry = a.DeclareExpiry.Round(0)
	b.DeclareExpiry = b.DeclareExpiry.Round(0)
	return reflect.DeepEqual(a, b)
}

func TestRestoreEngineRejectsInvalidPlayers(t *testing.T) {
	if _, err := RestoreEngine(PersistState{}); err == nil {
		t.Fatal("expected error for empty snapshot")
	}
}

func TestResumeAfterRecoveryExtendsDeadline(t *testing.T) {
	engine := NewEngine([]string{"a", "b", "c"}, DefaultRuleConfig(), 0, 7)
	if err := engine.Start(); err != nil {
		t.Fatalf("start engine: %v", err)
	}
	engine.SetTurnTimeout(time.Minute)
	if engine.Phase() == PhaseDeclaring {
		engine.ExpireDeclare(time.Now().Add(time.Hour))
	}

	restored, err := RestoreEngine(engine.ExportState())
	if err != nil {
		t.Fatalf("restore engine: %v", err)
	}
	now := time.Now()
	restored.ResumeAfterRecovery(now)
	if restored.Phase() != PhasePlaying {
		t.Skipf("engine is in %v, deadline extension not applicable", restored.Phase())
	}
	if restored.turn.deadline.Before(now) {
		t.Fatalf("deadline %v was not extended past %v", restored.turn.deadline, now)
	}
}
