package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/muque777777/daer_code/internal/cluster"
	"github.com/muque777777/daer_code/internal/media"
	"github.com/muque777777/daer_code/internal/metrics"
	"github.com/muque777777/daer_code/internal/room"
)

const (
	defaultNodeTimeout    = 5 * time.Second
	defaultSampleInterval = 10 * time.Second
	metricRetention       = 7 * 24 * time.Hour
	// collectCacheTTL 让并发/高频的管理端请求共享同一次集群采集结果。
	collectCacheTTL = time.Second
)

// ClusterConfig 是聚合管理后台的启动参数。
type ClusterConfig struct {
	Token        string
	Store        Store
	MetricsStore MetricsStore
	BillingStore BillingStore
	Moderation   ModerationStore
	Bans         BanPublisher
	TestConfig   TestConfigStore
	Presets      PresetStore
	Snapshots    SnapshotLoader
	Media        *media.Service
	Registry     cluster.Registry
	Log          *slog.Logger
	// Timeout 是拉取单个节点状态的超时时间。
	Timeout time.Duration
	// SampleInterval 是全集群指标采样间隔，默认 10 秒。
	SampleInterval time.Duration
}

// ClusterServer 汇总所有存活节点的状态、房间与指标。
type ClusterServer struct {
	base   *Server
	cfg    ClusterConfig
	client *http.Client

	cacheMu sync.Mutex
	cache   [2]collectSlot
}

// collectSlot 保存一次采集结果及其并发合并状态，按 includeRooms 区分。
type collectSlot struct {
	result   *collectResult
	inflight chan struct{}
}

type collectResult struct {
	nodes []ClusterNodeStatus
	rooms []aggregatedRoom
	errs  []nodeError
	at    time.Time
}

func NewCluster(cfg ClusterConfig) (*ClusterServer, error) {
	if cfg.Registry == nil {
		return nil, errors.New("cluster registry is required")
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = defaultNodeTimeout
	}
	if cfg.SampleInterval <= 0 {
		cfg.SampleInterval = defaultSampleInterval
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	base, err := New(Config{
		Token:        cfg.Token,
		Store:        cfg.Store,
		Rooms:        nopRoomSource{},
		MetricsStore: cfg.MetricsStore,
		BillingStore: cfg.BillingStore,
		Moderation:   cfg.Moderation,
		Bans:         cfg.Bans,
		TestConfig:   cfg.TestConfig,
		Presets:      cfg.Presets,
		Snapshots:    cfg.Snapshots,
		Media:        cfg.Media,
		Log:          cfg.Log,
	})
	if err != nil {
		return nil, err
	}
	return &ClusterServer{
		base:   base,
		cfg:    cfg,
		client: &http.Client{Timeout: cfg.Timeout},
	}, nil
}

func (s *ClusterServer) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/nodes", s.base.auth(s.handleNodes))
	mux.HandleFunc("GET /api/rooms", s.base.auth(s.handleRooms))
	mux.HandleFunc("GET /api/stats", s.base.auth(s.handleStats))
	mux.HandleFunc("GET /api/online-users", s.base.auth(s.handleOnlineUsers))
	// 其余用户/牌局/时序/充值查询复用单节点后台的实现。
	mux.Handle("/", s.base.Handler())
	return mux
}

// StartSampler 启动全集群指标采样；MetricsStore 为空时直接返回。
func (s *ClusterServer) StartSampler(ctx context.Context) {
	if s.cfg.MetricsStore == nil {
		return
	}
	go s.sampleLoop(ctx)
}

func (s *ClusterServer) sampleLoop(ctx context.Context) {
	lastCleanup := time.Time{}
	s.cleanupMetrics(ctx)
	lastCleanup = time.Now()

	ticker := time.NewTicker(s.cfg.SampleInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.sampleOnce(ctx)
			if time.Since(lastCleanup) >= 6*time.Hour {
				s.cleanupMetrics(ctx)
				lastCleanup = time.Now()
			}
		}
	}
}

func (s *ClusterServer) sampleOnce(ctx context.Context) {
	// 任一节点暂不可达时重试一次，避免单次抖动造成指标空洞。
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(1100 * time.Millisecond):
			}
		}
		sampleCtx, cancel := context.WithTimeout(ctx, 2*s.cfg.Timeout)
		nodes, _, _ := s.collect(sampleCtx, false)
		stats := summarizeNodes(nodes)
		if !stats.Complete {
			cancel()
			continue
		}
		err := s.cfg.MetricsStore.RecordMetricSample(sampleCtx, time.Now(),
			int(stats.Summary.OnlineUsers), stats.LobbyUsers, stats.RoomUsers,
			stats.Summary.Rooms, stats.Summary.RequestsTotal)
		cancel()
		if err != nil {
			s.cfg.Log.Error("record metric sample failed", "error", err)
		}
		return
	}
}

func (s *ClusterServer) cleanupMetrics(ctx context.Context) {
	cleanupCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cutoff := time.Now().Add(-metricRetention)
	if _, err := s.cfg.MetricsStore.DeleteMetricBucketsBefore(cleanupCtx, cutoff); err != nil {
		s.cfg.Log.Error("clean metric buckets failed", "error", err)
	}
}

// ClusterNodeStatus 是单个节点的聚合状态。
type ClusterNodeStatus struct {
	cluster.NodeInfo
	Alive     bool               `json:"alive"`
	Reachable bool               `json:"reachable"`
	Rooms     int                `json:"rooms"`
	Stats     *cluster.NodeStats `json:"stats,omitempty"`
	Error     string             `json:"error,omitempty"`
}

type aggregatedRoom struct {
	room.RoomView
	NodeID string `json:"node_id"`
}

type nodeError struct {
	NodeID string `json:"node_id"`
	Error  string `json:"error"`
}

type nodeSnapshot struct {
	info   cluster.NodeInfo
	status ClusterNodeStatus
	rooms  []room.RoomView
	err    error
}

type clusterStats struct {
	Summary     metrics.Snapshot
	LobbyUsers  int
	RoomUsers   int
	Reachable   int
	StatsFailed int
	Complete    bool
}

func (s *ClusterServer) handleNodes(w http.ResponseWriter, r *http.Request) {
	nodes, _, errs := s.collect(r.Context(), false)
	writeJSON(w, http.StatusOK, map[string]any{
		"nodes":  nodes,
		"errors": errs,
		"time":   time.Now(),
	})
}

func (s *ClusterServer) handleStats(w http.ResponseWriter, r *http.Request) {
	nodes, _, _ := s.collect(r.Context(), false)
	stats := summarizeNodes(nodes)
	writeJSON(w, http.StatusOK, map[string]any{
		"time":                 stats.Summary.Time,
		"uptime_seconds":       stats.Summary.UptimeSeconds,
		"online_users":         stats.Summary.OnlineUsers,
		"lobby_users":          stats.LobbyUsers,
		"room_users":           stats.RoomUsers,
		"rooms":                stats.Summary.Rooms,
		"goroutines":           stats.Summary.Goroutines,
		"frames_total":         stats.Summary.FramesTotal,
		"commands_total":       stats.Summary.CommandsTotal,
		"requests_total":       stats.Summary.RequestsTotal,
		"node_count":           len(nodes),
		"reachable_nodes":      stats.Reachable,
		"stats_complete":       stats.Complete,
		"stats_failed_nodes":   stats.StatsFailed,
		"admin_requests_total": s.base.requests.Load(),
	})
}

func summarizeNodes(nodes []ClusterNodeStatus) clusterStats {
	stats := clusterStats{
		Summary:  metrics.Snapshot{Time: time.Now()},
		Complete: true,
	}
	for _, node := range nodes {
		if node.Reachable {
			stats.Reachable++
		}
		if node.Stats == nil {
			// 只有配置了管理地址的节点才应该返回统计；拉取失败时单独计数，
			// 避免把「部分节点无响应」误报成在线人数为 0。
			if strings.TrimSpace(node.AdminAddr) != "" {
				stats.StatsFailed++
				stats.Complete = false
			}
			continue
		}
		stats.Summary.OnlineUsers += node.Stats.OnlineUsers
		stats.Summary.Rooms += node.Stats.Rooms
		stats.LobbyUsers += node.Stats.LobbyUsers
		stats.RoomUsers += node.Stats.RoomUsers
		stats.Summary.Goroutines += node.Stats.Goroutines
		stats.Summary.FramesTotal += node.Stats.FramesTotal
		stats.Summary.CommandsTotal += node.Stats.CommandsTotal
		stats.Summary.RequestsTotal += node.Stats.RequestsTotal
		if node.Stats.UptimeSeconds > stats.Summary.UptimeSeconds {
			stats.Summary.UptimeSeconds = node.Stats.UptimeSeconds
		}
	}
	return stats
}

func (s *ClusterServer) handleRooms(w http.ResponseWriter, r *http.Request) {
	_, rooms, errs := s.collect(r.Context(), true)

	status := strings.TrimSpace(r.URL.Query().Get("status"))
	query := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	nodeID := strings.TrimSpace(r.URL.Query().Get("node_id"))
	filtered := make([]aggregatedRoom, 0, len(rooms))
	for _, item := range rooms {
		if status != "" && item.Status != status {
			continue
		}
		if nodeID != "" && item.NodeID != nodeID {
			continue
		}
		if query != "" && !strings.Contains(strings.ToLower(item.RoomID), query) &&
			!strings.Contains(strings.ToLower(item.OwnerID), query) {
			continue
		}
		filtered = append(filtered, item)
	}
	sort.Slice(filtered, func(i, j int) bool { return filtered[i].RoomID < filtered[j].RoomID })
	page, pageSize := pageQuery(r)
	items, total := paginate(filtered, page, pageSize)
	writeJSON(w, http.StatusOK, map[string]any{
		"rooms":     items,
		"total":     total,
		"page":      page,
		"page_size": pageSize,
		"errors":    errs,
		"time":      time.Now(),
	})
}

// onlineUser 是按 user_id 去重后的在线用户视图。
type onlineUser struct {
	UserID       string    `json:"user_id"`
	Nickname     string    `json:"nickname"`
	SessionID    string    `json:"session_id"`
	RoomID       string    `json:"room_id"`
	RoomStatus   string    `json:"room_status"`
	Status       string    `json:"status"`
	NodeIDs      []string  `json:"node_ids"`
	SessionCount int       `json:"session_count"`
	ConnectedAt  time.Time `json:"connected_at"`
	LastSeenAt   time.Time `json:"last_seen_at"`
}

type nodeSession struct {
	SessionView
	NodeID string
}

func (s *ClusterServer) handleOnlineUsers(w http.ResponseWriter, r *http.Request) {
	nodes, rooms, roomErrs := s.collect(r.Context(), true)
	sessions, sessionErrs := s.collectSessions(r.Context(), nodes)
	errs := append(roomErrs, sessionErrs...)

	roomStatus := make(map[string]string, len(rooms))
	for _, item := range rooms {
		roomStatus[item.RoomID] = item.Status
	}

	index := make(map[string]*onlineUser, len(sessions))
	for _, item := range sessions {
		current := index[item.UserID]
		if current == nil {
			current = &onlineUser{
				UserID:      item.UserID,
				Nickname:    item.Nickname,
				SessionID:   item.SessionID,
				RoomID:      item.RoomID,
				ConnectedAt: item.ConnectedAt,
				LastSeenAt:  item.LastSeenAt,
			}
			index[item.UserID] = current
		}
		current.SessionCount++
		current.NodeIDs = appendUnique(current.NodeIDs, item.NodeID)
		if item.LastSeenAt.After(current.LastSeenAt) {
			current.LastSeenAt = item.LastSeenAt
			current.SessionID = item.SessionID
			if item.Nickname != "" {
				current.Nickname = item.Nickname
			}
			if item.ConnectedAt.After(current.ConnectedAt) {
				current.ConnectedAt = item.ConnectedAt
			}
		}
		if current.RoomID == "" && item.RoomID != "" {
			current.RoomID = item.RoomID
		}
	}

	status := strings.TrimSpace(r.URL.Query().Get("status"))
	nodeID := strings.TrimSpace(r.URL.Query().Get("node_id"))
	roomID := strings.TrimSpace(r.URL.Query().Get("room_id"))
	query := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))

	// 汇总按去重后的全量在线用户计算，不受筛选与分页影响。
	summary := map[string]int{"lobby": 0, "room": 0, "playing": 0}
	for _, user := range index {
		switch onlineStatus(user.RoomID, roomStatus[user.RoomID]) {
		case "idle":
			summary["lobby"]++
		case "playing":
			summary["playing"]++
			summary["room"]++
		default:
			summary["room"]++
		}
	}

	users := make([]onlineUser, 0, len(index))
	for _, user := range index {
		user.RoomStatus = roomStatus[user.RoomID]
		user.Status = onlineStatus(user.RoomID, user.RoomStatus)
		if status != "" && user.Status != status {
			continue
		}
		if nodeID != "" && !containsString(user.NodeIDs, nodeID) {
			continue
		}
		if roomID != "" && user.RoomID != roomID {
			continue
		}
		if query != "" && !strings.Contains(strings.ToLower(user.UserID), query) &&
			!strings.Contains(strings.ToLower(user.Nickname), query) {
			continue
		}
		users = append(users, *user)
	}
	sort.Slice(users, func(i, j int) bool {
		if users[i].LastSeenAt.Equal(users[j].LastSeenAt) {
			return users[i].UserID < users[j].UserID
		}
		return users[i].LastSeenAt.After(users[j].LastSeenAt)
	})
	page, pageSize := pageQuery(r)
	items, total := paginate(users, page, pageSize)

	writeJSON(w, http.StatusOK, map[string]any{
		"users":     items,
		"total":     total,
		"summary":   summary,
		"page":      page,
		"page_size": pageSize,
		"errors":    errs,
		"time":      time.Now(),
	})
}

func onlineStatus(roomID, roomStatus string) string {
	if roomID == "" {
		return "idle"
	}
	switch roomStatus {
	case room.StatusPlaying:
		return "playing"
	case room.StatusWaiting:
		return "waiting"
	case room.StatusBetweenRounds:
		return "between_rounds"
	default:
		return "in_room"
	}
}

func (s *ClusterServer) collectSessions(ctx context.Context, nodes []ClusterNodeStatus) ([]nodeSession, []nodeError) {
	type result struct {
		node     ClusterNodeStatus
		sessions []SessionView
		err      error
	}
	targets := make([]ClusterNodeStatus, 0, len(nodes))
	for _, node := range nodes {
		if node.Role == "gateway" && strings.TrimSpace(node.AdminAddr) != "" {
			targets = append(targets, node)
		}
	}
	results := make([]result, len(targets))
	var wg sync.WaitGroup
	for i, node := range targets {
		wg.Add(1)
		go func(index int, node ClusterNodeStatus) {
			defer wg.Done()
			sessions, err := s.getSessions(ctx, node.AdminAddr)
			results[index] = result{node: node, sessions: sessions, err: err}
		}(i, node)
	}
	wg.Wait()

	all := make([]nodeSession, 0)
	errs := make([]nodeError, 0)
	for _, item := range results {
		if item.err != nil {
			errs = append(errs, nodeError{NodeID: item.node.ID, Error: item.err.Error()})
			continue
		}
		for _, session := range item.sessions {
			all = append(all, nodeSession{SessionView: session, NodeID: item.node.ID})
		}
	}
	return all, errs
}

func (s *ClusterServer) getSessions(ctx context.Context, addr string) ([]SessionView, error) {
	var payload struct {
		Sessions []SessionView `json:"sessions"`
	}
	if err := s.getJSON(ctx, addr, "/api/sessions", &payload); err != nil {
		return nil, err
	}
	return payload.Sessions, nil
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func appendUnique(values []string, value string) []string {
	if value == "" || containsString(values, value) {
		return values
	}
	return append(values, value)
}

// collect 在短 TTL 内复用采集结果，并合并并发请求，避免管理端刷新放大节点压力。
// includeRooms 为 true 时同时汇总房间明细。
func (s *ClusterServer) collect(ctx context.Context, includeRooms bool) ([]ClusterNodeStatus, []aggregatedRoom, []nodeError) {
	slot := &s.cache[boolIndex(includeRooms)]
	s.cacheMu.Lock()
	if slot.result != nil && time.Since(slot.result.at) < collectCacheTTL {
		cached := slot.result
		s.cacheMu.Unlock()
		return cached.nodes, cached.rooms, cached.errs
	}
	if slot.inflight != nil {
		wait := slot.inflight
		s.cacheMu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
			return []ClusterNodeStatus{}, nil, []nodeError{{Error: ctx.Err().Error()}}
		}
		s.cacheMu.Lock()
		cached := slot.result
		s.cacheMu.Unlock()
		if cached != nil {
			return cached.nodes, cached.rooms, cached.errs
		}
		return s.collect(ctx, includeRooms)
	}

	done := make(chan struct{})
	slot.inflight = done
	s.cacheMu.Unlock()

	// 采集与调用方请求解耦：首个请求断开不应影响其他等待者拿到结果。
	fetchCtx, cancel := context.WithTimeout(context.Background(), 2*s.cfg.Timeout)
	nodes, rooms, errs := s.doCollect(fetchCtx, includeRooms)
	cancel()
	result := &collectResult{nodes: nodes, rooms: rooms, errs: errs, at: time.Now()}

	s.cacheMu.Lock()
	slot.result = result
	slot.inflight = nil
	close(done)
	s.cacheMu.Unlock()
	return nodes, rooms, errs
}

func boolIndex(value bool) int {
	if value {
		return 1
	}
	return 0
}

// doCollect 并行拉取所有存活节点。
func (s *ClusterServer) doCollect(ctx context.Context, includeRooms bool) ([]ClusterNodeStatus, []aggregatedRoom, []nodeError) {
	infos, err := s.cfg.Registry.ListNodes(ctx)
	if err != nil {
		return []ClusterNodeStatus{}, nil, []nodeError{{Error: "list nodes: " + err.Error()}}
	}

	snapshots := make([]nodeSnapshot, len(infos))
	var wg sync.WaitGroup
	for i, info := range infos {
		wg.Add(1)
		go func(index int, info cluster.NodeInfo) {
			defer wg.Done()
			snapshots[index] = s.fetchNode(ctx, info, includeRooms)
		}(i, info)
	}
	wg.Wait()

	nodes := make([]ClusterNodeStatus, 0, len(snapshots))
	rooms := make([]aggregatedRoom, 0)
	errs := make([]nodeError, 0)
	for _, snapshot := range snapshots {
		nodes = append(nodes, snapshot.status)
		if snapshot.err != nil {
			errs = append(errs, nodeError{NodeID: snapshot.info.ID, Error: snapshot.err.Error()})
		}
		for _, view := range snapshot.rooms {
			rooms = append(rooms, aggregatedRoom{RoomView: view, NodeID: snapshot.info.ID})
		}
	}
	return nodes, rooms, errs
}

func (s *ClusterServer) fetchNode(ctx context.Context, info cluster.NodeInfo, includeRooms bool) nodeSnapshot {
	status := ClusterNodeStatus{NodeInfo: info, Alive: true, Reachable: true}
	// 没有 admin 地址的节点（例如 meta）只能通过心跳判断存活。
	if strings.TrimSpace(info.AdminAddr) == "" {
		return nodeSnapshot{info: info, status: status}
	}

	// 心跳已推送指标时直接复用，周期性采样不再逐节点拉取 /api/stats。
	if info.Stats != nil {
		status.Stats = info.Stats
		status.Rooms = info.Stats.Rooms
		var rooms []room.RoomView
		var err error
		if includeRooms && roomNodeRole(info.Role) {
			rooms, err = s.getRooms(ctx, info.AdminAddr)
			if err != nil {
				status.Error = err.Error()
			} else if status.Rooms == 0 {
				status.Rooms = len(rooms)
			}
		}
		return nodeSnapshot{info: info, status: status, rooms: rooms, err: err}
	}

	stats, err := s.getStats(ctx, info.AdminAddr)
	if err != nil {
		status.Reachable = false
		status.Error = err.Error()
		return nodeSnapshot{info: info, status: status, err: err}
	}
	status.Stats = stats
	if stats.Time.IsZero() {
		stats.Time = time.Now()
	}
	if stats.UptimeSeconds == 0 && !info.StartedAt.IsZero() {
		stats.UptimeSeconds = int64(time.Since(info.StartedAt).Seconds())
	}
	status.Rooms = stats.Rooms

	var rooms []room.RoomView
	if includeRooms && roomNodeRole(info.Role) {
		rooms, err = s.getRooms(ctx, info.AdminAddr)
		if err != nil {
			status.Error = err.Error()
		} else if status.Rooms == 0 {
			status.Rooms = len(rooms)
		}
	}
	return nodeSnapshot{info: info, status: status, rooms: rooms, err: err}
}

// roomNodeRole 判断节点角色是否承载房间列表。
func roomNodeRole(role string) bool {
	return role == "room" || role == "gateway" || role == ""
}

func (s *ClusterServer) getStats(ctx context.Context, addr string) (*cluster.NodeStats, error) {
	var payload cluster.NodeStats
	if err := s.getJSON(ctx, addr, "/api/stats", &payload); err != nil {
		return nil, err
	}
	return &payload, nil
}

func (s *ClusterServer) getRooms(ctx context.Context, addr string) ([]room.RoomView, error) {
	var payload struct {
		Rooms []room.RoomView `json:"rooms"`
	}
	if err := s.getJSON(ctx, addr, "/api/rooms?all=1", &payload); err != nil {
		return nil, err
	}
	return payload.Rooms, nil
}

func (s *ClusterServer) getJSON(ctx context.Context, addr, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.endpoint(addr, path), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+s.cfg.Token)
	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
		return fmt.Errorf("%s: HTTP %d %s", path, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("%s: decode: %w", path, err)
	}
	return nil
}

func (s *ClusterServer) endpoint(addr, path string) string {
	if strings.HasPrefix(addr, "http://") || strings.HasPrefix(addr, "https://") {
		return strings.TrimRight(addr, "/") + path
	}
	return "http://" + strings.TrimRight(addr, "/") + path
}
