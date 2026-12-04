package game

import "testing"

// 基准结果写入包级变量，避免编译器把被测调用优化掉。
var (
	benchAnalysis HandAnalysis
	benchShaped   bool
	benchDeltas   []int
	benchTing     []int
	benchSnapshot Snapshot
)

// benchHand 返回固定的 20 张手牌：小写四个黑坎各三张，外加一对小八。
func benchHand() []Card {
	var hand []Card
	for _, rank := range []Rank{1, 2, 3, 4, 5, 6} {
		hand = append(hand, analysisRepeat(analysisCard(SuitLower, rank), 3)...)
	}
	return append(hand, analysisRepeat(analysisCard(SuitLower, 8), 2)...)
}

func benchStartedEngine(b *testing.B) *Engine {
	b.Helper()
	e := NewEngine([]string{"u0", "u1", "u2"}, DefaultRuleConfig(), 0, 1)
	if err := e.Start(); err != nil {
		b.Fatalf("Start 失败: %v", err)
	}
	e.turn.phase = PhasePlaying
	return e
}

func BenchmarkAnalyze(b *testing.B) {
	p := &PlayerState{Seat: 0, Hand: benchHand()}
	// 20 张手牌本身不成型，补上唯一听口后走完整拆牌路径。
	cards := append(allCards(p), Card{Suit: SuitLower, Rank: 8})
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		benchAnalysis, benchShaped = Analyze(cards, p.Melds)
	}
}

func BenchmarkCheckReadyScores(b *testing.B) {
	e := benchStartedEngine(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		benchDeltas, benchTing = e.checkReadyScores()
	}
}

func BenchmarkSnapshotFor(b *testing.B) {
	e := benchStartedEngine(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		benchSnapshot = e.SnapshotFor(0)
	}
}
