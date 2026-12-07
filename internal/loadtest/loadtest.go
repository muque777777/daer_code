// Package loadtest 提供泸州大贰后端的进程内压测工具。
//
// 它在本地启动真实的 gateway.Server 与 room.Manager，用内存票据代替 Meta，
// 然后并发创建房间并让三名玩家完成进房、准备、开局，统计成功率、吞吐与延迟。
package loadtest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/muque777777/daer_code/internal/gateway"
	"github.com/muque777777/daer_code/internal/room"
	"github.com/muque777777/daer_code/pkg/cache"
)

// Options 控制压测规模与超时。
type Options struct {
	Rooms       int           // 房间总数
	Parallel    int           // 同时在途的房间数
	RoomTimeout time.Duration // 单个房间的完整生命周期超时
	// Actions 是单房间动作吞吐场景的目标动作数。
	Actions int
	// Duration 是快照写放大与后台扇出场景的持续时间。
	Duration time.Duration
	// AdminNodes / AdminWorkers / AdminRequests 控制后台扇出场景规模。
	AdminNodes    int
	AdminWorkers  int
	AdminRequests int
	Logger        *slog.Logger
}

// LatencyStats 是一组延迟样本的分位数。
type LatencyStats struct {
	Count int
	P50   time.Duration
	P95   time.Duration
	P99   time.Duration
	Max   time.Duration
}

// Report 是一次压测的汇总结果。
type Report struct {
	Rooms      int
	Failed     int
	Duration   time.Duration
	Frames     int64
	Bytes      int64
	Latency    map[string]LatencyStats
	Failures   map[string]int
	FirstError string
}

func (o *Options) applyDefaults() {
	if o.Rooms <= 0 {
		o.Rooms = 100
	}
	if o.Parallel <= 0 {
		o.Parallel = 16
	}
	if o.Parallel > o.Rooms {
		o.Parallel = o.Rooms
	}
	if o.RoomTimeout <= 0 {
		o.RoomTimeout = 20 * time.Second
	}
	if o.Actions <= 0 {
		o.Actions = 60
	}
	if o.Duration <= 0 {
		o.Duration = 3 * time.Second
	}
	if o.AdminNodes <= 0 {
		o.AdminNodes = 50
	}
	if o.AdminWorkers <= 0 {
		o.AdminWorkers = 10
	}
	if o.AdminRequests <= 0 {
		o.AdminRequests = 20
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
}

// Run 启动进程内网关并执行压测；ctx 取消时提前结束。
func Run(ctx context.Context, opts Options) (*Report, error) {
	opts.applyDefaults()

	manager := room.NewManager(room.Options{
		Log:            opts.Logger,
		TickInterval:   50 * time.Millisecond,
		DeclareTimeout: 200 * time.Millisecond,
		ClaimTimeout:   200 * time.Millisecond,
		TurnTimeout:    2 * time.Second,
	})
	defer manager.Shutdown()

	tickets := newTicketSource()
	server := gateway.NewServer(gateway.Config{
		HeartbeatInterval: 10 * time.Second,
		HelloTimeout:      5 * time.Second,
		ReadTimeout:       2 * time.Minute,
		WriteTimeout:      10 * time.Second,
		ResumeWindow:      time.Minute,
		AllowAllOrigins:   true,
	}, tickets, manager, opts.Logger)
	httpServer := httptest.NewServer(server.Handler())
	defer httpServer.Close()
	wsURL := "ws" + strings.TrimPrefix(httpServer.URL, "http") + "/ws"

	metrics := newLoadMetrics(opts.RoomTimeout)
	startedAt := time.Now()

	sem := make(chan struct{}, opts.Parallel)
	var wg sync.WaitGroup
	for i := 0; i < opts.Rooms; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			if err := runRoom(ctx, id, wsURL, tickets, metrics); err != nil {
				metrics.fail(err)
				return
			}
			metrics.succeed()
		}(i)
	}
	wg.Wait()

	report := metrics.report(time.Since(startedAt))
	if err := ctx.Err(); err != nil {
		return report, err
	}
	return report, nil
}

// stageError 标记房间生命周期中失败的阶段，便于汇总。
type stageError struct {
	stage string
	err   error
}

func (e *stageError) Error() string { return e.stage + ": " + e.err.Error() }

func (e *stageError) Unwrap() error { return e.err }

// ticketSource 是压测用的内存票据存储，避免依赖 Redis 与 Meta。
type ticketSource struct {
	mu      sync.Mutex
	counter atomic.Int64
	tickets map[string]cache.Ticket
}

func newTicketSource() *ticketSource {
	return &ticketSource{tickets: make(map[string]cache.Ticket)}
}

func (t *ticketSource) issue(userID, sessionID string) string {
	token := fmt.Sprintf("load-%d", t.counter.Add(1))
	t.mu.Lock()
	t.tickets[token] = cache.Ticket{UserID: userID, SessionID: sessionID}
	t.mu.Unlock()
	return token
}

func (t *ticketSource) Consume(_ context.Context, token string) (cache.Ticket, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	ticket, ok := t.tickets[token]
	if !ok {
		return cache.Ticket{}, errors.New("unknown ticket")
	}
	delete(t.tickets, token)
	return ticket, nil
}

type loadMetrics struct {
	mu          sync.Mutex
	latencies   map[string][]time.Duration
	failures    map[string]int
	firstError  string
	ok          int
	failed      int
	frames      atomic.Int64
	bytes       atomic.Int64
	roomTimeout time.Duration
}

func newLoadMetrics(roomTimeout time.Duration) *loadMetrics {
	return &loadMetrics{
		latencies:   make(map[string][]time.Duration),
		failures:    make(map[string]int),
		roomTimeout: roomTimeout,
	}
}

func (m *loadMetrics) addFrame(size int64) {
	m.frames.Add(1)
	m.bytes.Add(size)
}

func (m *loadMetrics) recordLatency(stage string, d time.Duration) {
	m.mu.Lock()
	m.latencies[stage] = append(m.latencies[stage], d)
	m.mu.Unlock()
}

func (m *loadMetrics) succeed() {
	m.mu.Lock()
	m.ok++
	m.mu.Unlock()
}

func (m *loadMetrics) fail(err error) {
	stage := "room"
	var staged *stageError
	if errors.As(err, &staged) {
		stage = staged.stage
	}
	m.mu.Lock()
	m.failed++
	m.failures[stage]++
	if m.firstError == "" {
		m.firstError = err.Error()
	}
	m.mu.Unlock()
}

func (m *loadMetrics) report(duration time.Duration) *Report {
	m.mu.Lock()
	defer m.mu.Unlock()

	report := &Report{
		Rooms:      m.ok + m.failed,
		Failed:     m.failed,
		Duration:   duration,
		Frames:     m.frames.Load(),
		Bytes:      m.bytes.Load(),
		Latency:    make(map[string]LatencyStats, len(m.latencies)),
		Failures:   make(map[string]int, len(m.failures)),
		FirstError: m.firstError,
	}
	for stage, samples := range m.latencies {
		report.Latency[stage] = summarize(samples)
	}
	for stage, count := range m.failures {
		if count > 0 {
			report.Failures[stage] = count
		}
	}
	return report
}

func summarize(samples []time.Duration) LatencyStats {
	sorted := append([]time.Duration(nil), samples...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	return LatencyStats{
		Count: len(sorted),
		P50:   percentile(sorted, 0.50),
		P95:   percentile(sorted, 0.95),
		P99:   percentile(sorted, 0.99),
		Max:   sorted[len(sorted)-1],
	}
}

func percentile(sorted []time.Duration, p float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	index := int(math.Ceil(p*float64(len(sorted)))) - 1
	if index < 0 {
		index = 0
	}
	if index >= len(sorted) {
		index = len(sorted) - 1
	}
	return sorted[index]
}

func (r *Report) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "load test: rooms=%d ok=%d failed=%d duration=%s\n",
		r.Rooms, r.Rooms-r.Failed, r.Failed, r.Duration.Round(time.Millisecond))
	if seconds := r.Duration.Seconds(); seconds > 0 {
		fmt.Fprintf(&b, "throughput: %.1f rooms/s, %d frames (%s, %s/s)\n",
			float64(r.Rooms)/seconds, r.Frames,
			formatBytes(r.Bytes), formatBytes(int64(float64(r.Bytes)/seconds)))
	}
	for _, stage := range []string{"dial", "create", "join", "start"} {
		stats, ok := r.Latency[stage]
		if !ok {
			continue
		}
		fmt.Fprintf(&b, "latency %-6s n=%d p50=%s p95=%s p99=%s max=%s\n",
			stage, stats.Count, stats.P50.Round(time.Microsecond),
			stats.P95.Round(time.Microsecond), stats.P99.Round(time.Microsecond),
			stats.Max.Round(time.Microsecond))
	}
	if len(r.Failures) == 0 {
		b.WriteString("failures: none\n")
	} else {
		stages := make([]string, 0, len(r.Failures))
		for stage := range r.Failures {
			stages = append(stages, stage)
		}
		sort.Strings(stages)
		parts := make([]string, 0, len(stages))
		for _, stage := range stages {
			parts = append(parts, fmt.Sprintf("%s=%d", stage, r.Failures[stage]))
		}
		fmt.Fprintf(&b, "failures: %s\n", strings.Join(parts, " "))
		if r.FirstError != "" {
			fmt.Fprintf(&b, "first error: %s\n", r.FirstError)
		}
	}
	return b.String()
}

func formatBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for value := n / unit; value >= unit; value /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
