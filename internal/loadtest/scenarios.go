package loadtest

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/admin"
	"github.com/muque777777/daer_code/internal/cluster"
	"github.com/muque777777/daer_code/internal/gateway"
	"github.com/muque777777/daer_code/internal/metrics"
	"github.com/muque777777/daer_code/internal/protocol"
	"github.com/muque777777/daer_code/internal/room"
	"github.com/muque777777/daer_code/pkg/database"
)

// ActionReport 是单房间动作吞吐场景的结果。
type ActionReport struct {
	Actions  int64
	Duration time.Duration
	Frames   int64
	Bytes    int64
	Latency  LatencyStats
}

func (r *ActionReport) String() string {
	seconds := r.Duration.Seconds()
	rate := 0.0
	if seconds > 0 {
		rate = float64(r.Actions) / seconds
	}
	return fmt.Sprintf(
		"action load: actions=%d duration=%s rate=%.1f actions/s frames=%d bytes=%s\n"+
			"action latency n=%d p50=%s p95=%s p99=%s max=%s\n",
		r.Actions, r.Duration.Round(time.Millisecond), rate, r.Frames, formatBytes(r.Bytes),
		r.Latency.Count, r.Latency.P50.Round(time.Microsecond),
		r.Latency.P95.Round(time.Microsecond), r.Latency.P99.Round(time.Microsecond),
		r.Latency.Max.Round(time.Microsecond))
}

// RunActions 在单个房间内自动完成声明、响应与出牌，统计每动作往返延迟与吞吐。
func RunActions(ctx context.Context, opts Options) (*ActionReport, error) {
	opts.applyDefaults()
	harness := startHarness(opts, room.Options{})
	defer harness.close()

	metrics := newLoadMetrics(opts.RoomTimeout)
	clients, closeAll, err := setupRoom(ctx, 0, harness.wsURL, harness.tickets, metrics)
	if err != nil {
		return nil, err
	}
	defer closeAll()

	actCtx, cancel := context.WithTimeout(ctx, opts.RoomTimeout)
	defer cancel()
	var done, finished atomic.Int64
	var wg sync.WaitGroup
	for _, client := range clients {
		wg.Add(1)
		go func(client *botClient) {
			defer wg.Done()
			client.autoplay(actCtx, &done, &finished, int64(opts.Actions))
		}(client)
	}

	started := time.Now()
	deadline := started.Add(opts.RoomTimeout)
	for time.Now().Before(deadline) {
		if done.Load() >= int64(opts.Actions) || finished.Load() >= int64(playersPerRoom) {
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(20 * time.Millisecond):
		}
	}
	cancel()
	wg.Wait()

	report := metrics.report(time.Since(started))
	action := LatencyStats{}
	if stats, ok := report.Latency["action"]; ok {
		action = stats
	}
	return &ActionReport{
		Actions:  done.Load(),
		Duration: report.Duration,
		Frames:   report.Frames,
		Bytes:    report.Bytes,
		Latency:  action,
	}, nil
}

// SnapshotReport 是快照写放大场景的结果。
type SnapshotReport struct {
	Rooms       int
	Duration    time.Duration
	Writes      int64
	Bytes       int64
	WritesPerRS float64
	BytesPerSec int64
}

func (r *SnapshotReport) String() string {
	return fmt.Sprintf(
		"snapshot load: rooms=%d duration=%s writes=%d bytes=%s writes/room/s=%.2f throughput=%s/s\n",
		r.Rooms, r.Duration.Round(time.Millisecond), r.Writes, formatBytes(r.Bytes),
		r.WritesPerRS, formatBytes(r.BytesPerSec))
}

// RunSnapshots 创建大量房间并持续触发状态变化，统计快照写入次数与字节数。
func RunSnapshots(ctx context.Context, opts Options) (*SnapshotReport, error) {
	opts.applyDefaults()
	store := &countingSnapshotStore{}
	manager := room.NewManager(room.Options{
		Log:              opts.Logger,
		TickInterval:     50 * time.Millisecond,
		SnapshotInterval: 50 * time.Millisecond,
		OfflineTimeout:   time.Hour,
		Snapshots:        store,
	})
	defer manager.Shutdown()

	rooms := make([]string, 0, opts.Rooms)
	guests := make([]*fakeMemberConn, 0, opts.Rooms)
	for i := 0; i < opts.Rooms; i++ {
		owner := &fakeMemberConn{userID: fmt.Sprintf("snap-%d-0", i)}
		request := &daerapi.CreateRoomRequest{GameMode: "classic", Rounds: 1}
		if err := manager.Create(ctx, owner, request); err != nil {
			return nil, fmt.Errorf("create room %d: %w", i, err)
		}
		roomID := manager.RoomOf(owner.userID)
		guest := &fakeMemberConn{userID: fmt.Sprintf("snap-%d-1", i)}
		if err := manager.Join(ctx, guest, roomID, 0, 0, room.JoinInfo{}); err != nil {
			return nil, fmt.Errorf("join room %d: %w", i, err)
		}
		rooms = append(rooms, roomID)
		guests = append(guests, guest)
	}

	stopAt := time.Now().Add(opts.Duration)
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	ready := false
	for time.Now().Before(stopAt) {
		select {
		case <-ctx.Done():
			stopAt = time.Now()
		case <-ticker.C:
			ready = !ready
			for i := range rooms {
				_ = manager.Ready(ctx, guests[i], ready, "")
			}
		}
	}
	// 等待异步写入把最后一次脏状态落盘。
	time.Sleep(200 * time.Millisecond)

	seconds := opts.Duration.Seconds()
	report := &SnapshotReport{
		Rooms:    len(rooms),
		Duration: opts.Duration,
		Writes:   store.writes.Load(),
		Bytes:    store.bytes.Load(),
	}
	if seconds > 0 && len(rooms) > 0 {
		report.WritesPerRS = float64(report.Writes) / (float64(len(rooms)) * seconds)
		report.BytesPerSec = int64(float64(report.Bytes) / seconds)
	}
	return report, nil
}

// FanoutReport 是后台 N 页面并发轮询场景的结果。
type FanoutReport struct {
	Requests    int64
	NodeFetches int64
	PushedNodes int
	Backend     int
	Duration    time.Duration
	Latency     LatencyStats
	Errors      int64
}

func (r *FanoutReport) String() string {
	return fmt.Sprintf(
		"admin fanout: pages=%d nodes=%d pushed=%d node_fetches=%d errors=%d duration=%s\n"+
			"fanout latency n=%d p50=%s p95=%s p99=%s max=%s\n",
		r.Requests, r.Backend, r.PushedNodes, r.NodeFetches, r.Errors,
		r.Duration.Round(time.Millisecond), r.Latency.Count,
		r.Latency.P50.Round(time.Microsecond), r.Latency.P95.Round(time.Microsecond),
		r.Latency.P99.Round(time.Microsecond), r.Latency.Max.Round(time.Microsecond))
}

// RunAdminFanout 启动聚合后台与多个模拟节点，统计 N 个并发页面轮询时的节点扇出次数。
func RunAdminFanout(ctx context.Context, opts Options) (*FanoutReport, error) {
	opts.applyDefaults()

	var nodeFetches atomic.Int64
	nodeServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		nodeFetches.Add(1)
		payload := cluster.NodeStats{Snapshot: metrics.Snapshot{
			Time: time.Now(), OnlineUsers: 3, Rooms: 1, Goroutines: 10,
		}, LobbyUsers: 1, RoomUsers: 2}
		_ = json.NewEncoder(w).Encode(payload)
	}))
	defer nodeServer.Close()

	nodes := make([]cluster.NodeInfo, 0, opts.AdminNodes)
	for i := 0; i < opts.AdminNodes; i++ {
		nodes = append(nodes, cluster.NodeInfo{
			ID: fmt.Sprintf("node-%03d", i), Role: "gateway", AdminAddr: nodeServer.URL,
		})
	}
	pushed := opts.AdminNodes / 2
	for i := 0; i < pushed; i++ {
		nodes[i].Stats = &cluster.NodeStats{Snapshot: metrics.Snapshot{
			Time: time.Now(), OnlineUsers: 1, Rooms: 1, Goroutines: 8,
		}, LobbyUsers: 1}
	}

	clusterServer, err := admin.NewCluster(admin.ClusterConfig{
		Token:    "load-test",
		Store:    stubAdminStore{},
		Registry: &fakeRegistry{nodes: nodes},
		Log:      opts.Logger,
		Timeout:  2 * time.Second,
	})
	if err != nil {
		return nil, err
	}
	adminServer := httptest.NewServer(clusterServer.Handler())
	defer adminServer.Close()

	var issued, errorsCount atomic.Int64
	var mu sync.Mutex
	latencies := make([]time.Duration, 0, opts.AdminRequests)
	client := adminServer.Client()
	started := time.Now()

	var wg sync.WaitGroup
	for worker := 0; worker < opts.AdminWorkers; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				if issued.Add(1) > int64(opts.AdminRequests) {
					return
				}
				begin := time.Now()
				request, err := http.NewRequestWithContext(ctx, http.MethodGet, adminServer.URL+"/api/stats", nil)
				if err == nil {
					request.Header.Set("Authorization", "Bearer load-test")
					var response *http.Response
					response, err = client.Do(request)
					if err == nil {
						_, _ = io.Copy(io.Discard, response.Body)
						_ = response.Body.Close()
						if response.StatusCode != http.StatusOK {
							errorsCount.Add(1)
						}
					}
				}
				if err != nil {
					errorsCount.Add(1)
				}
				mu.Lock()
				latencies = append(latencies, time.Since(begin))
				mu.Unlock()
				// 控制页面轮询频率，避免触发后台自身的 IP 限流。
				time.Sleep(40 * time.Millisecond)
			}
		}()
	}
	wg.Wait()

	sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
	return &FanoutReport{
		Requests:    issued.Load(),
		NodeFetches: nodeFetches.Load(),
		PushedNodes: pushed,
		Backend:     opts.AdminNodes,
		Duration:    time.Since(started),
		Latency:     summarize(latencies),
		Errors:      errorsCount.Load(),
	}, nil
}

// startHarness 启动进程内 gateway 与真实 room.Manager。
func startHarness(opts Options, roomOpts room.Options) *harness {
	roomOpts.Log = opts.Logger
	roomOpts.TickInterval = 50 * time.Millisecond
	if roomOpts.DeclareTimeout == 0 {
		roomOpts.DeclareTimeout = 200 * time.Millisecond
	}
	if roomOpts.ClaimTimeout == 0 {
		roomOpts.ClaimTimeout = 200 * time.Millisecond
	}
	if roomOpts.TurnTimeout == 0 {
		roomOpts.TurnTimeout = 2 * time.Second
	}
	manager := room.NewManager(roomOpts)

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
	return &harness{
		manager: manager,
		http:    httpServer,
		wsURL:   "ws" + strings.TrimPrefix(httpServer.URL, "http") + "/ws",
		tickets: tickets,
	}
}

type harness struct {
	manager *room.Manager
	http    *httptest.Server
	wsURL   string
	tickets *ticketSource
}

func (h *harness) close() {
	h.http.Close()
	h.manager.Shutdown()
}

// fakeMemberConn 是快照场景使用的无连接成员，只满足 room.Conn 接口。
type fakeMemberConn struct {
	userID string
}

func (c *fakeMemberConn) UserID() string    { return c.userID }
func (c *fakeMemberConn) SessionID() string { return "sess-" + c.userID }
func (c *fakeMemberConn) SendFrame(protocol.Kind, uint16, uint32, []byte) error {
	return nil
}

// countingSnapshotStore 统计快照写入次数与字节数。
type countingSnapshotStore struct {
	writes atomic.Int64
	bytes  atomic.Int64
}

func (s *countingSnapshotStore) Save(_ context.Context, _ string, data []byte) error {
	s.writes.Add(1)
	s.bytes.Add(int64(len(data)))
	return nil
}

func (s *countingSnapshotStore) Delete(context.Context, string) error { return nil }

func (s *countingSnapshotStore) LoadAll(context.Context) (map[string][]byte, error) {
	return map[string][]byte{}, nil
}

// fakeRegistry 是后台扇出场景使用的静态节点注册表。
type fakeRegistry struct {
	nodes []cluster.NodeInfo
}

func (r *fakeRegistry) Heartbeat(context.Context, cluster.NodeInfo) error { return nil }

func (r *fakeRegistry) ListNodes(context.Context) ([]cluster.NodeInfo, error) {
	return r.nodes, nil
}

func (r *fakeRegistry) RemoveNode(context.Context, string) error { return nil }

func (r *fakeRegistry) NodeAlive(context.Context, string) (bool, error) { return true, nil }

func (r *fakeRegistry) ReserveRoom(context.Context, string, string) (bool, error) {
	return true, nil
}

func (r *fakeRegistry) RoomOwner(context.Context, string) (string, error) { return "", nil }

func (r *fakeRegistry) ClearRoomOwner(context.Context, string) error { return nil }

func (r *fakeRegistry) ClaimRoom(context.Context, string, string) (bool, error) {
	return true, nil
}

// stubAdminStore 满足聚合后台构造所需的只读查询接口。
type stubAdminStore struct{}

func (stubAdminStore) GetUser(context.Context, string) (database.User, error) {
	return database.User{}, nil
}

func (stubAdminStore) SearchUsersPage(context.Context, string, int, int) ([]database.User, int, error) {
	return nil, 0, nil
}

func (stubAdminStore) ListAdminRoundsPage(context.Context, database.AdminRoundFilter) ([]database.AdminRoundSummary, int, error) {
	return nil, 0, nil
}

func (stubAdminStore) GetAdminRound(context.Context, string) (*database.AdminRoundDetail, error) {
	return nil, nil
}

func (stubAdminStore) ListAdminSessionsPage(context.Context, database.AdminSessionFilter) ([]database.AdminSessionSummary, int, error) {
	return nil, 0, nil
}

func (stubAdminStore) GetAdminSession(context.Context, string) (*database.AdminSessionDetail, error) {
	return nil, nil
}

func (stubAdminStore) ListAntiCheatEvents(context.Context, int, int) ([]database.AntiCheatEvent, error) {
	return nil, nil
}
