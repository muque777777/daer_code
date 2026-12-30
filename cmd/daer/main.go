// Command daer 是泸州大贰自有后端进程入口。
//
// 通过 -mode 选择进程角色：
//   - meta：仅 HTTP 登录/票据服务；
//   - gateway：WebSocket 网关，可只做接入与路由，也可同时承载本节点房间 actor；
//   - room：仅房间 actor，负责建房、行牌与快照恢复；
//   - admin：聚合管理后台，汇总所有节点的状态、房间与指标；
//   - all：同一进程同时提供 meta、gateway 与 room，便于本地联调。
package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	_ "github.com/go-sql-driver/mysql"

	"github.com/muque777777/daer_code/internal/admin"
	"github.com/muque777777/daer_code/internal/alert"
	"github.com/muque777777/daer_code/internal/botpool"
	"github.com/muque777777/daer_code/internal/cluster"
	"github.com/muque777777/daer_code/internal/gateway"
	"github.com/muque777777/daer_code/internal/logging"
	"github.com/muque777777/daer_code/internal/matchpool"
	"github.com/muque777777/daer_code/internal/media"
	"github.com/muque777777/daer_code/internal/meta"
	"github.com/muque777777/daer_code/internal/metrics"
	"github.com/muque777777/daer_code/internal/objectstore"
	"github.com/muque777777/daer_code/internal/room"
	"github.com/muque777777/daer_code/internal/rpc"
	"github.com/muque777777/daer_code/internal/testcfg"
	"github.com/muque777777/daer_code/internal/voice"
	"github.com/muque777777/daer_code/internal/wechat"
	"github.com/muque777777/daer_code/pkg/cache"
	"github.com/muque777777/daer_code/pkg/database"
)

func main() {
	mode := flag.String("mode", "all", "进程角色：meta | gateway | room | admin | all")
	flag.Parse()

	log := logging.New(*mode)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, log, *mode); err != nil {
		log.Error("daer exited with error", "mode", *mode, "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, log *slog.Logger, mode string) error {
	switch mode {
	case "meta":
		return runMeta(ctx, log)
	case "gateway":
		return runGateway(ctx, log, nil, nil, nil, nil, false, nil)
	case "room":
		return runRoom(ctx, log)
	case "admin":
		return runAdmin(ctx, log)
	case "all":
		return runAll(ctx, log)
	default:
		return fmt.Errorf("unsupported mode %q: use meta, gateway, room, admin or all", mode)
	}
}

// clusterSecret 返回跨节点消息签名密钥：优先专用密钥，回退 JWT 密钥；
// 两者都未配置时返回 nil，由节点跳过校验（仅适合本地开发）。
func clusterSecret() []byte {
	for _, key := range []string{"DAER_CLUSTER_SECRET", "META_JWT_SECRET"} {
		if value := strings.TrimSpace(os.Getenv(key)); value != "" {
			return []byte(value)
		}
	}
	return nil
}

func runMeta(ctx context.Context, log *slog.Logger) error {
	cfg, err := meta.LoadConfig()
	if err != nil {
		return err
	}
	if cfg.Production && cfg.DeviceLogin {
		log.Warn("device login is enabled in production", "env", "DAER_DEVICE_LOGIN")
	}

	db, err := openDatabase(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer db.Close()

	if err = ensureSchema(ctx, db); err != nil {
		return err
	}

	tickets, err := openTickets(ctx, cfg.Redis)
	if err != nil {
		return err
	}
	defer tickets.Close()

	// 资料变更广播：rpc 写库后通知网关刷新在线会话与房间成员昵称。
	profiles := cache.NewProfileNotifier(cfg.Redis.Address, cfg.Redis.Password, cfg.Redis.DB)
	defer profiles.Close()

	// meta 也注册心跳，便于聚合管理后台发现所有实例。
	backend := cluster.NewRedisBackend(cfg.Redis.Address, cfg.Redis.Password, cfg.Redis.DB)
	defer backend.Close()
	node := cluster.NewNode(cluster.Options{
		ID:        os.Getenv("DAER_NODE_ID"),
		Role:      "meta",
		Registry:  backend,
		Transport: backend,
		Log:       log,
		Secret:    clusterSecret(),
	})
	if err := node.Start(ctx); err != nil {
		return fmt.Errorf("start cluster node: %w", err)
	}
	defer node.Stop()

	handler, err := newMetaHandler(ctx, cfg, db, tickets, profiles, log)
	if err != nil {
		return err
	}
	return serveHTTP(ctx, log, cfg.HTTPAddr, handler)
}

// runAll 在单进程内同时运行 meta 与 gateway，共享数据库和票据存储。
func runAll(ctx context.Context, log *slog.Logger) error {
	cfg, err := meta.LoadConfig()
	if err != nil {
		return err
	}
	if cfg.Production && cfg.DeviceLogin {
		log.Warn("device login is enabled in production", "env", "DAER_DEVICE_LOGIN")
	}

	db, err := openDatabase(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer db.Close()

	if err = ensureSchema(ctx, db); err != nil {
		return err
	}

	tickets, err := openTickets(ctx, cfg.Redis)
	if err != nil {
		return err
	}
	defer tickets.Close()

	snapshots, err := openSnapshots(ctx, cfg.Redis)
	if err != nil {
		return err
	}
	defer snapshots.Close()

	metaLog := logging.New("meta")
	gatewayLog := logging.New("gateway")
	profiles := cache.NewProfileNotifier(cfg.Redis.Address, cfg.Redis.Password, cfg.Redis.DB)
	defer profiles.Close()
	handler, err := newMetaHandler(ctx, cfg, db, tickets, profiles, metaLog)
	if err != nil {
		return err
	}
	history := database.New(db)
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	errCh := make(chan error, 2)
	go func() { errCh <- serveHTTP(runCtx, metaLog, cfg.HTTPAddr, handler) }()
	go func() { errCh <- runGateway(runCtx, gatewayLog, tickets, snapshots, history, db, true, profiles) }()

	received := 0
	var firstErr error
	select {
	case <-ctx.Done():
	case firstErr = <-errCh:
		received = 1
	}
	cancel()
	for received < 2 {
		if err := <-errCh; err != nil && firstErr == nil {
			firstErr = err
		}
		received++
	}
	return firstErr
}

// runGateway 启动 WebSocket 网关。DAER_GATEWAY_LOCAL_ROOMS 为真时同时承载本节点房间 actor；
// 关闭后网关只做接入与路由，建房与房间指令转发给 DAER_ROOM_NODES 指定的 room 进程。
// forceLocalRooms 供 -mode all 使用，确保单进程联调始终承载房间。
// tickets / snapshots / history 为 nil 时按环境变量自行连接 Redis 与 MySQL。
func runGateway(ctx context.Context, log *slog.Logger, tickets *cache.TicketStore, snapshots *cache.RoomSnapshotStore,
	history room.HistoryStore, db *sql.DB, forceLocalRooms bool, profiles *cache.ProfileNotifier) error {
	alerts := alert.New(log, "gateway", os.Getenv("DAER_ALERT_WEBHOOK"))
	redisCfg := loadRedisConfig()
	if tickets == nil {
		var err error
		tickets, err = openTickets(ctx, redisCfg)
		if err != nil {
			return err
		}
		defer tickets.Close()
	}
	// 独立网关进程自行订阅资料变更；-mode all 复用 meta 侧创建的订阅器。
	if profiles == nil {
		profiles = cache.NewProfileNotifier(redisCfg.Address, redisCfg.Password, redisCfg.DB)
		defer profiles.Close()
	}
	localRooms := forceLocalRooms || boolEnv("DAER_GATEWAY_LOCAL_ROOMS", true)
	if localRooms && snapshots == nil {
		var err error
		snapshots, err = openSnapshots(ctx, redisCfg)
		if err != nil {
			return err
		}
		defer snapshots.Close()
	}
	if db == nil {
		var err error
		db, err = openDatabase(ctx, envOr("DAER_DATABASE_URL", defaultDatabaseURL))
		if err != nil {
			return fmt.Errorf("open mysql for gateway: %w", err)
		}
		defer db.Close()
		if err = ensureSchema(ctx, db); err != nil {
			return err
		}
	}
	store := database.New(db)
	if localRooms && history == nil {
		history = store
	}
	// 测试比赛与预设手牌：测试比赛仅存 Redis，不建表。
	testDeals := testcfg.New(redisCfg.Address, redisCfg.Password, redisCfg.DB)
	defer testDeals.Close()

	backend := cluster.NewRedisBackend(redisCfg.Address, redisCfg.Password, redisCfg.DB)
	defer backend.Close()
	pingCtx, cancelPing := context.WithTimeout(ctx, 3*time.Second)
	if err := backend.Ping(pingCtx); err != nil {
		cancelPing()
		return fmt.Errorf("ping redis for cluster: %w", err)
	}
	cancelPing()

	node := cluster.NewNode(cluster.Options{
		ID:        os.Getenv("DAER_NODE_ID"),
		Role:      "gateway",
		AdminAddr: adminAdvertiseAddr(),
		Registry:  backend,
		Transport: backend,
		Log:       log,
		Secret:    clusterSecret(),
	})
	// 匹配池独立连接，房间节点发布摘要、网关查询候选并加分布式锁。
	matchPool := matchpool.New(redisCfg.Address, redisCfg.Password, redisCfg.DB)
	matchPool.SetNodeID(node.ID())
	matchPool.StartJanitor(ctx)
	defer matchPool.Close()

	var manager *room.Manager
	if localRooms {
		// 机器人池：训练房与匹配房补位共用一套真实账号，Redis 租约保证跨节点唯一。
		bots := botpool.New(redisCfg.Address, redisCfg.Password, redisCfg.DB, store, log,
			intEnv("DAER_BOT_POOL_SIZE", 30))
		startCtx, cancelStart := context.WithTimeout(ctx, 15*time.Second)
		if err := bots.Start(startCtx); err != nil {
			log.Warn("bot pool init failed", "error", err)
		}
		cancelStart()
		defer bots.Close()
		// 网关只需语音归属校验与播放地址签名，不需要对象存储。
		var voiceSvc *voice.Service
		if svc, _, voiceErr := newVoiceService(store, nil, nil, false, log); voiceErr != nil {
			log.Warn("voice validation disabled", "error", voiceErr)
		} else {
			voiceSvc = svc
		}
		manager = newRoomManager(log, node, backend, matchPool, snapshots, history, alerts, riskHistory{store: store}, bots, voiceSvc, testDeals, store)
	} else {
		log.Info("gateway runs in routing-only mode")
	}
	if manager != nil {
		watchVoiceRevokes(ctx, log, manager, redisCfg)
	}
	router := gateway.NewClusterRouter(manager, node, log)
	router.SetAlertNotifier(alerts)
	router.SetMatchPool(matchPool)
	if !localRooms {
		router.SetRoomNodes(roomNodesFromEnv())
	}
	router.SetCompetitionChecker(store.IsCompetitionMember)
	server := gateway.NewServer(gateway.LoadConfig(), tickets, router, log)
	// 指标随心跳推送给聚合后台，页面与采样不再轮询本节点。
	node.SetStatsProvider(func() *cluster.NodeStats {
		rooms := 0
		if manager != nil {
			rooms = manager.CountRooms()
		}
		lobby, inRoom := 0, 0
		for _, view := range server.Sessions() {
			if view.RoomID == "" {
				lobby++
			} else {
				inRoom++
			}
		}
		return &cluster.NodeStats{
			Snapshot:   server.Metrics().Snapshot(rooms),
			LobbyUsers: lobby,
			RoomUsers:  inRoom,
		}
	})

	// 账号级会话租约：跨网关节点保证同一账号只有最新一条连接。
	leases := cache.NewSessionLeaseStore(redisCfg.Address, redisCfg.Password, redisCfg.DB)
	leasePingCtx, cancelLeasePing := context.WithTimeout(ctx, 3*time.Second)
	if err := leases.Ping(leasePingCtx); err != nil {
		cancelLeasePing()
		leases.Close()
		return fmt.Errorf("ping redis for session lease: %w", err)
	}
	cancelLeasePing()
	defer leases.Close()
	bans := cache.NewBanNotifier(redisCfg.Address, redisCfg.Password, redisCfg.DB)
	defer bans.Close()
	server.SetSessionLease(leases)
	server.SetProfileNotifier(profiles)
	server.SetBanNotifier(bans)
	server.SetBanChecker(store)
	if manager != nil {
		watchRoomBans(ctx, log, manager, store, bans)
	}

	node.SetExecutor(router)
	if err := node.Start(ctx); err != nil {
		return fmt.Errorf("start cluster node: %w", err)
	}
	defer func() {
		if manager != nil {
			manager.Shutdown()
		}
		node.Stop()
	}()

	if manager != nil {
		if err := manager.Recover(ctx); err != nil {
			return fmt.Errorf("recover rooms: %w", err)
		}
	}

	if adminAddr := os.Getenv("DAER_ADMIN_ADDR"); adminAddr != "" {
		adminCfg := admin.Config{
			Token:      os.Getenv("DAER_ADMIN_TOKEN"),
			Store:      store,
			Metrics:    server.Metrics(),
			Sessions:   adminSessionView(server),
			Moderation: store,
			Bans:       bans,
			TestConfig: testDeals,
			Presets:    store,
			Log:        log,
		}
		if snapshots != nil {
			adminCfg.Snapshots = snapshots
		}
		if manager != nil {
			adminCfg.Rooms = manager
		}
		adminServer, err := admin.New(adminCfg)
		if err != nil {
			return fmt.Errorf("start admin server: %w", err)
		}
		go func() {
			if err := serveHTTP(ctx, log, adminAddr, adminServer.Handler()); err != nil {
				log.Error("admin server stopped", "error", err)
			}
		}()
	}
	return server.Serve(ctx)
}

// runRoom 启动纯房间节点：不监听 WebSocket，只消费网关转发的建房与房间指令。
func runRoom(ctx context.Context, log *slog.Logger) error {
	nodeID := os.Getenv("DAER_NODE_ID")
	if nodeID == "" {
		return errors.New("DAER_NODE_ID is required in room mode")
	}

	redisCfg := loadRedisConfig()
	snapshots, err := openSnapshots(ctx, redisCfg)
	if err != nil {
		return err
	}
	defer snapshots.Close()

	db, err := openDatabase(ctx, envOr("DAER_DATABASE_URL", defaultDatabaseURL))
	if err != nil {
		return fmt.Errorf("open mysql for room: %w", err)
	}
	defer db.Close()
	if err = ensureSchema(ctx, db); err != nil {
		return err
	}
	store := database.New(db)
	store.SetHistoryRetention(database.HistoryRetention{
		SummaryDays: intEnv("DAER_HISTORY_RETENTION_DAYS", 90),
		ReplayDays:  intEnv("DAER_HISTORY_REPLAY_RETENTION_DAYS", 7),
		AheadDays:   intEnv("DAER_HISTORY_PARTITION_AHEAD_DAYS", 3),
	})
	store.StartHistoryMaintenance(ctx, func(err error) {
		log.Error("history partition maintenance failed", "error", err)
	})
	// 测试比赛与预设手牌：测试比赛仅存 Redis，不建表。
	testDeals := testcfg.New(redisCfg.Address, redisCfg.Password, redisCfg.DB)
	defer testDeals.Close()

	backend := cluster.NewRedisBackend(redisCfg.Address, redisCfg.Password, redisCfg.DB)
	defer backend.Close()
	pingCtx, cancelPing := context.WithTimeout(ctx, 3*time.Second)
	if err := backend.Ping(pingCtx); err != nil {
		cancelPing()
		return fmt.Errorf("ping redis for cluster: %w", err)
	}
	cancelPing()

	node := cluster.NewNode(cluster.Options{
		ID:        nodeID,
		Role:      "room",
		AdminAddr: adminAdvertiseAddr(),
		Registry:  backend,
		Transport: backend,
		Log:       log,
		Secret:    clusterSecret(),
	})
	matchPool := matchpool.New(redisCfg.Address, redisCfg.Password, redisCfg.DB)
	matchPool.SetNodeID(node.ID())
	matchPool.StartJanitor(ctx)
	defer matchPool.Close()
	bots := botpool.New(redisCfg.Address, redisCfg.Password, redisCfg.DB, store, log,
		intEnv("DAER_BOT_POOL_SIZE", 30))
	startCtx, cancelStart := context.WithTimeout(ctx, 15*time.Second)
	if err := bots.Start(startCtx); err != nil {
		log.Warn("bot pool init failed", "error", err)
	}
	cancelStart()
	defer bots.Close()
	// 房间节点只需语音归属校验与播放地址签名，不需要对象存储。
	var voiceSvc *voice.Service
	if svc, _, voiceErr := newVoiceService(store, nil, nil, false, log); voiceErr != nil {
		log.Warn("voice validation disabled", "error", voiceErr)
	} else {
		voiceSvc = svc
	}
	manager := newRoomManager(log, node, backend, matchPool, snapshots, store,
		alert.New(log, "room", os.Getenv("DAER_ALERT_WEBHOOK")), riskHistory{store: store}, bots, voiceSvc, testDeals, store)
	node.SetStatsProvider(func() *cluster.NodeStats {
		return &cluster.NodeStats{Snapshot: metrics.Snapshot{
			Time:       time.Now(),
			Rooms:      manager.CountRooms(),
			Goroutines: runtime.NumGoroutine(),
		}}
	})
	router := gateway.NewClusterRouter(manager, node, log)
	router.SetMatchPool(matchPool)
	node.SetExecutor(router)
	if err := node.Start(ctx); err != nil {
		return fmt.Errorf("start cluster node: %w", err)
	}
	defer func() {
		manager.Shutdown()
		node.Stop()
	}()

	if err := manager.Recover(ctx); err != nil {
		return fmt.Errorf("recover rooms: %w", err)
	}
	log.Info("room node listening for cluster commands")

	bans := cache.NewBanNotifier(redisCfg.Address, redisCfg.Password, redisCfg.DB)
	defer bans.Close()
	watchRoomBans(ctx, log, manager, store, bans)
	watchVoiceRevokes(ctx, log, manager, redisCfg)

	if adminAddr := os.Getenv("DAER_ADMIN_ADDR"); adminAddr != "" {
		adminServer, err := admin.New(admin.Config{
			Token:      os.Getenv("DAER_ADMIN_TOKEN"),
			Store:      store,
			Rooms:      manager,
			Moderation: store,
			Bans:       bans,
			TestConfig: testDeals,
			Presets:    store,
			Snapshots:  snapshots,
			Log:        log,
		})
		if err != nil {
			return fmt.Errorf("start admin server: %w", err)
		}
		go func() {
			if err := serveHTTP(ctx, log, adminAddr, adminServer.Handler()); err != nil {
				log.Error("admin server stopped", "error", err)
			}
		}()
	}

	<-ctx.Done()
	return nil
}

// runAdmin 启动聚合管理后台：从 Redis 发现全部节点，汇总状态、房间与指标。
func runAdmin(ctx context.Context, log *slog.Logger) error {
	redisCfg := loadRedisConfig()
	backend := cluster.NewRedisBackend(redisCfg.Address, redisCfg.Password, redisCfg.DB)
	defer backend.Close()
	pingCtx, cancelPing := context.WithTimeout(ctx, 3*time.Second)
	if err := backend.Ping(pingCtx); err != nil {
		cancelPing()
		return fmt.Errorf("ping redis for admin: %w", err)
	}
	cancelPing()

	db, err := openDatabase(ctx, envOr("DAER_DATABASE_URL", defaultDatabaseURL))
	if err != nil {
		return fmt.Errorf("open mysql for admin: %w", err)
	}
	defer db.Close()
	if err = ensureSchema(ctx, db); err != nil {
		return err
	}

	store := database.New(db)
	mediaSvc, err := newMediaService(store, log)
	if err != nil {
		return fmt.Errorf("start media service: %w", err)
	}
	mediaSvc.StartJanitor(ctx, 5*time.Minute)
	bans := cache.NewBanNotifier(redisCfg.Address, redisCfg.Password, redisCfg.DB)
	defer bans.Close()
	// 聚合后台只读房间快照用于展示测试房当前局；测试配置与预设手牌共用 Redis/MySQL。
	snapshots, err := openSnapshots(ctx, redisCfg)
	if err != nil {
		return err
	}
	defer snapshots.Close()
	testDeals := testcfg.New(redisCfg.Address, redisCfg.Password, redisCfg.DB)
	defer testDeals.Close()
	server, err := admin.NewCluster(admin.ClusterConfig{
		Token:          os.Getenv("DAER_ADMIN_TOKEN"),
		Store:          store,
		MetricsStore:   store,
		BillingStore:   store,
		Moderation:     store,
		Bans:           bans,
		TestConfig:     testDeals,
		Presets:        store,
		Snapshots:      snapshots,
		Media:          mediaSvc,
		Registry:       backend,
		Log:            log,
		Timeout:        durationEnv("DAER_ADMIN_NODE_TIMEOUT", 5*time.Second),
		SampleInterval: durationEnv("DAER_ADMIN_SAMPLE_INTERVAL", 10*time.Second),
	})
	if err != nil {
		return fmt.Errorf("start admin server: %w", err)
	}
	server.StartSampler(ctx)

	addr := envOr("DAER_ADMIN_ADDR", "127.0.0.1:18120")
	log.Info("admin aggregation listening", "addr", addr)
	return serveMediaAdminHTTP(ctx, log, addr, server.Handler())
}

// adminSessionView 把网关会话快照适配成管理后台的展示结构，避免 gateway 反向依赖 admin。
func adminSessionView(server *gateway.Server) func() []admin.SessionView {
	return func() []admin.SessionView {
		views := server.Sessions()
		result := make([]admin.SessionView, 0, len(views))
		for _, view := range views {
			result = append(result, admin.SessionView{
				UserID:      view.UserID,
				Nickname:    view.Nickname,
				SessionID:   view.SessionID,
				RoomID:      view.RoomID,
				ConnectedAt: view.ConnectedAt,
				LastSeenAt:  view.LastSeenAt,
			})
		}
		return result
	}
}

// newRoomManager 构造绑定到指定集群节点的房间管理器。
func newRoomManager(log *slog.Logger, node *cluster.Node, backend *cluster.RedisBackend,
	matchPool *matchpool.Pool, snapshots *cache.RoomSnapshotStore, history room.HistoryStore,
	alerts *alert.Notifier, risk room.RiskHistory, bots room.BotPool, voiceSvc *voice.Service,
	testDeals room.TestDealStore, roundDeals room.RoundDealStore) *room.Manager {
	opts := room.Options{
		Log:              log,
		Alert:            alerts,
		NodeID:           node.ID(),
		MatchPool:        matchPool,
		Snapshots:        snapshots,
		Bots:             bots,
		DisableMatchBots: !boolEnv("DAER_BOT_MATCH_ENABLED", true),
		BotFillMin:       durationEnv("DAER_BOT_FILL_MIN", 15*time.Second),
		BotFillMax:       durationEnv("DAER_BOT_FILL_MAX", 20*time.Second),
		BotActMin:        durationEnv("DAER_BOT_ACT_MIN", 500*time.Millisecond),
		BotActMax:        durationEnv("DAER_BOT_ACT_MAX", 3*time.Second),
		OfflineTimeout:   durationEnv("DAER_ROOM_OFFLINE_TIMEOUT", 5*time.Minute),
		ClaimRoom: func(claimCtx context.Context, roomID string) (bool, error) {
			return backend.ClaimRoom(claimCtx, roomID, node.ID())
		},
		ReserveRoom: func(roomID string) (bool, error) {
			c, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			return backend.ReserveRoom(c, roomID, node.ID())
		},
		NextEpoch: func() (uint16, error) {
			c, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			return backend.NextRoomEpoch(c)
		},
		OnRoomRemoved: func(roomID string) {
			c, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if err := backend.ClearRoomOwner(c, roomID); err != nil {
				log.Warn("clear room owner failed", "room_id", roomID, "error", err)
			}
		},
		History:     history,
		RiskHistory: risk,
		TestDeals:   testDeals,
		RoundDeals:  roundDeals,
	}
	if voiceSvc != nil {
		opts.VoiceValidate = voiceSvc.ValidateForRoom
		opts.VoiceURL = voiceSvc.PlayURL
	}
	return room.NewManager(opts)
}

// riskHistory 把数据库的风控查询与落库适配为房间层接口。
// 查询带 300ms 超时且异步执行，不影响进房速度。
type riskHistory struct{ store *database.Store }

func (h riskHistory) PairStats(ctx context.Context, userA, userB string, days int) (int, int, error) {
	return h.store.PairRiskStats(ctx, userA, userB, days)
}

func (h riskHistory) RecordRiskEvent(ctx context.Context, ev room.RiskEvent) error {
	return h.store.RecordAntiCheatEvent(ctx, database.AntiCheatEvent{
		RoomID:    ev.RoomID,
		SessionID: ev.SessionID,
		UserA:     ev.UserA,
		UserB:     ev.UserB,
		Score:     ev.Score,
		Level:     ev.Level,
		Reasons:   ev.Reasons,
		DistanceM: ev.DistanceM,
		SameIP:    ev.SameIP,
		IPAMasked: ev.IPAMasked,
		IPBMasked: ev.IPBMasked,
	})
}

// watchRoomBans 订阅封禁广播，并在 Redis 不可用时定期回源数据库，
// watchVoiceRevokes 订阅语音撤回事件，并在本节点承载的房间内广播。
func watchVoiceRevokes(ctx context.Context, log *slog.Logger, manager *room.Manager, redisCfg meta.RedisConfig) {
	revoker := voice.NewRevokeNotifier(redisCfg.Address, redisCfg.Password, redisCfg.DB)
	go func() {
		<-ctx.Done()
		_ = revoker.Close()
	}()
	go revoker.Subscribe(ctx, func(notice voice.RevokeNotice) {
		manager.BroadcastVoiceRevoke(notice.RoomID, notice.UserID, notice.VoiceKey, notice.Reason)
		log.Info("voice revoke broadcast", "room_id", notice.RoomID,
			"voice_key", notice.VoiceKey, "reason", notice.Reason)
	})
}

// 终止被封禁玩家所在的行牌/局间房间。
func watchRoomBans(ctx context.Context, log *slog.Logger, manager *room.Manager,
	store *database.Store, bans *cache.BanNotifier) {
	go bans.SubscribeBans(ctx, func(notice cache.BanNotice) {
		if manager.ForceEndForBan(notice.UserID) {
			log.Info("room ended for banned player", "user_id", notice.UserID)
		}
	})
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				userIDs := manager.MemberIDs()
				if len(userIDs) == 0 {
					continue
				}
				checkCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
				banned, err := store.BannedUserIDs(checkCtx, userIDs)
				cancel()
				if err != nil {
					log.Warn("room ban sweep failed", "error", err)
					continue
				}
				for _, userID := range banned {
					if manager.ForceEndForBan(userID) {
						log.Info("room ended by ban sweep", "user_id", userID)
					}
				}
			}
		}
	}()
}

// roomNodesFromEnv 解析 DAER_ROOM_NODES（逗号分隔）；为空表示由网关本机承载房间。
func roomNodesFromEnv() []string {
	raw := strings.TrimSpace(os.Getenv("DAER_ROOM_NODES"))
	if raw == "" {
		return nil
	}
	var nodes []string
	for _, part := range strings.Split(raw, ",") {
		if id := strings.TrimSpace(part); id != "" {
			nodes = append(nodes, id)
		}
	}
	return nodes
}

func boolEnv(key string, fallback bool) bool {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	return raw == "1" || strings.EqualFold(raw, "true")
}

// defaultDatabaseURL 是本地 Docker MySQL 的默认连接串，固定 UTC 与 READ-COMMITTED。
const defaultDatabaseURL = "daer:localdb@tcp(127.0.0.1:3306)/daer?charset=utf8mb4&parseTime=true&loc=UTC&time_zone=%27%2B00%3A00%27&transaction_isolation=%27READ-COMMITTED%27&multiStatements=false"

func openDatabase(ctx context.Context, databaseURL string) (*sql.DB, error) {
	db, err := sql.Open("mysql", databaseURL)
	if err != nil {
		return nil, fmt.Errorf("open mysql: %w", err)
	}
	db.SetMaxOpenConns(intEnv("DAER_DB_MAX_OPEN_CONNS", 20))
	db.SetMaxIdleConns(intEnv("DAER_DB_MAX_IDLE_CONNS", 10))
	db.SetConnMaxLifetime(30 * time.Minute)
	db.SetConnMaxIdleTime(5 * time.Minute)

	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err = db.PingContext(pingCtx); err != nil {
		db.Close()
		return nil, fmt.Errorf("ping mysql: %w", err)
	}
	return db, nil
}

func ensureSchema(ctx context.Context, db *sql.DB) error {
	// 迁移 14 需要重建分区并搬运历史数据，预留更长时间。
	schemaCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if err := database.EnsureSchema(schemaCtx, db); err != nil {
		return fmt.Errorf("ensure schema: %w", err)
	}
	return nil
}

func openTickets(ctx context.Context, cfg meta.RedisConfig) (*cache.TicketStore, error) {
	tickets := cache.NewTicketStore(cfg.Address, cfg.Password, cfg.DB)
	pingCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := tickets.Ping(pingCtx); err != nil {
		tickets.Close()
		return nil, fmt.Errorf("ping redis: %w", err)
	}
	return tickets, nil
}

func openSnapshots(ctx context.Context, cfg meta.RedisConfig) (*cache.RoomSnapshotStore, error) {
	snapshots := cache.NewRoomSnapshotStore(cfg.Address, cfg.Password, cfg.DB)
	pingCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := snapshots.Ping(pingCtx); err != nil {
		snapshots.Close()
		return nil, fmt.Errorf("ping redis for snapshots: %w", err)
	}
	return snapshots, nil
}

func loadRedisConfig() meta.RedisConfig {
	cfg := meta.RedisConfig{
		Address:  envOr("REDIS_ADDRESS", "127.0.0.1:6379"),
		Password: os.Getenv("REDIS_PASSWORD"),
	}
	if raw := os.Getenv("REDIS_DB"); raw != "" {
		if db, err := strconv.Atoi(raw); err == nil {
			cfg.DB = db
		}
	}
	return cfg
}

func envOr(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

// adminAdvertiseAddr 分离管理接口的监听地址与集群通告地址。
// 单机可继续使用 DAER_ADMIN_ADDR；跨主机部署时必须把后者设置为
// 聚合 admin 实际可访问的私网地址，避免把 0.0.0.0 或容器回环地址广播出去。
func adminAdvertiseAddr() string {
	return envOr("DAER_ADMIN_ADVERTISE_ADDR", os.Getenv("DAER_ADMIN_ADDR"))
}

func intEnv(key string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value <= 0 {
		return fallback
	}
	return value
}

func durationEnv(key string, fallback time.Duration) time.Duration {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	value, err := time.ParseDuration(raw)
	if err != nil || value <= 0 {
		return fallback
	}
	return value
}

func newMetaHandler(ctx context.Context, cfg meta.Config, db *sql.DB, tickets *cache.TicketStore, profiles *cache.ProfileNotifier, log *slog.Logger) (http.Handler, error) {
	payMock := os.Getenv("WECHAT_PAY_MOCK") == "1"
	// 生产环境禁止开启 mock 支付：误配会导致任意用户无限刷钻。
	switch strings.ToLower(strings.TrimSpace(os.Getenv("DAER_ENV"))) {
	case "prod", "production":
		if payMock {
			return nil, fmt.Errorf("WECHAT_PAY_MOCK=1 is not allowed when DAER_ENV is production")
		}
	}
	wechatClient := wechat.NewClient(cfg.WechatAppID, cfg.WechatSecret)
	if !wechatClient.Configured() {
		log.Warn("WECHAT_APP_ID / WECHAT_APP_SECRET not set, wechat login is unavailable")
	}
	store := database.New(db)
	signer := meta.NewSigner(cfg.JWTSecret, cfg.AccessTTL)
	svc := meta.NewService(meta.Deps{
		Users:        store,
		Refresh:      store,
		Tickets:      tickets,
		Wechat:       wechatAdapter{client: wechatClient},
		Signer:       signer,
		RefreshTTL:   cfg.RefreshTTL,
		TicketTTL:    cfg.TicketTTL,
		DeviceLogin:  cfg.DeviceLogin,
		SingleDevice: cfg.SingleDevice,
	})

	// 语音服务：上传/审核/播放签名都在 meta 进程；撤回经 Redis 通知房间节点。
	revoker := voice.NewRevokeNotifier(cfg.Redis.Address, cfg.Redis.Password, cfg.Redis.DB)
	var checker voice.Checker
	if wechatClient.Configured() {
		checker = wechatClient
	} else {
		log.Warn("wechat credentials not set, media_check_async is disabled")
	}
	voiceSvc, _, err := newVoiceService(store, checker, revoker, true, log)
	if err != nil {
		return nil, err
	}
	voiceSvc.StartJanitor(ctx, 5*time.Minute)
	voiceHTTP := voice.NewHTTPHandler(voiceSvc, log)
	log.Info("voice service ready", "store", voiceSvc.StoreName())

	rpcServer := rpc.NewServer(rpc.Config{
		Signer:   signer,
		Store:    store,
		Log:      log,
		Profiles: profiles,
		PayMock:  payMock,
		Voice:    voiceSvc,
	})
	mux := http.NewServeMux()
	mux.Handle("/api/v1/rpc/", rpcServer.Handler())
	mux.Handle("/api/v1/voice/media/", voiceHTTP)
	mux.HandleFunc("/api/v1/wechat/media-check", voiceHTTP.HandleWechatCheck)
	mux.Handle("/", meta.NewServer(svc, log).Handler())
	return withCORS(mux), nil
}

// newVoiceService 构造语音服务。
// meta 进程需要完整对象存储；网关/房间进程只需要签名与归属校验，故 needStore=false 时不初始化存储。
func newVoiceService(store *database.Store, checker voice.Checker, publisher voice.RevokePublisher,
	needStore bool, log *slog.Logger) (*voice.Service, voice.Config, error) {
	cfg, err := voice.LoadConfig()
	if err != nil {
		return nil, voice.Config{}, err
	}
	var objects voice.ObjectStore
	if needStore {
		switch cfg.StoreKind {
		case "cos":
			objects, err = voice.NewCOSStore(cfg.COS)
		default:
			objects, err = voice.NewLocalStore(cfg.LocalDir)
		}
		if err != nil {
			return nil, voice.Config{}, err
		}
	}
	return voice.NewService(cfg, objects, store, checker, publisher, log), cfg, nil
}

// newMediaService 构造聚合后台素材服务。本地后端始终保留，便于 COS 切换后读取旧素材。
func newMediaService(store *database.Store, log *slog.Logger) (*media.Service, error) {
	cfg, err := media.LoadConfig()
	if err != nil {
		return nil, err
	}
	local, err := objectstore.NewLocalStore(cfg.LocalDir)
	if err != nil {
		return nil, err
	}
	stores := map[string]objectstore.ObjectStore{"local": local}
	if cfg.StoreKind == "cos" || cfg.COS.Configured() {
		cosStore, cosErr := objectstore.NewCOSStore(cfg.COS)
		if cosErr != nil {
			return nil, cosErr
		}
		stores["cos"] = cosStore
	}
	svc, err := media.NewService(cfg, store, stores, log)
	if err != nil {
		return nil, err
	}
	log.Info("media service ready", "store", cfg.StoreKind)
	return svc, nil
}

// withCORS 允许网页客户端跨源访问 Meta 与 RPC 接口；凭据走 Authorization 头，不使用 Cookie。
func withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if origin := r.Header.Get("Origin"); origin != "" {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			w.Header().Set("Access-Control-Expose-Headers", "Retry-After")
			w.Header().Set("Access-Control-Max-Age", "600")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func serveHTTP(ctx context.Context, log *slog.Logger, addr string, handler http.Handler) error {
	return serveHTTPWithTimeouts(ctx, log, addr, handler, 15*time.Second, 15*time.Second)
}

// 聚合后台承载大文件上传与视频流，读写超时独立于普通业务接口。
func serveMediaAdminHTTP(ctx context.Context, log *slog.Logger, addr string, handler http.Handler) error {
	return serveHTTPWithTimeouts(ctx, log, addr, handler, 10*time.Minute, 10*time.Minute)
}

func serveHTTPWithTimeouts(ctx context.Context, log *slog.Logger, addr string, handler http.Handler,
	readTimeout, writeTimeout time.Duration) error {
	httpServer := &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       readTimeout,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       60 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		log.Info("http server listening", "addr", addr)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case <-ctx.Done():
	case err := <-errCh:
		return err
	}

	shutdownCtx, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutdown http server: %w", err)
	}
	log.Info("http server stopped", "addr", addr)
	return nil
}

// wechatAdapter 把 wechat.Client 适配为 meta.WechatExchanger。
type wechatAdapter struct {
	client *wechat.Client
}

func (a wechatAdapter) Configured() bool {
	return a.client != nil && a.client.Configured()
}

func (a wechatAdapter) Code2Session(ctx context.Context, code string) (string, string, error) {
	session, err := a.client.Code2Session(ctx, code)
	if err != nil {
		return "", "", err
	}
	return session.OpenID, session.UnionID, nil
}
