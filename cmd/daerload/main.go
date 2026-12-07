// Command daerload 对泸州大贰网关做进程内压测。
//
// 支持四个场景：
//   - lifecycle：并发执行「建房 → 三人进房 → 准备 → 开局」，统计成功率与生命周期延迟；
//   - actions：单房间自动对局，统计每动作往返延迟与吞吐；
//   - snapshots：大量房间持续活动，统计快照写入次数与写放大；
//   - fanout：多个后台页面并发轮询，统计节点扇出与缓存合并效果。
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/muque777777/daer_code/internal/loadtest"
)

func main() {
	mode := flag.String("mode", "lifecycle", "压测场景：lifecycle|actions|snapshots|fanout")
	rooms := flag.Int("rooms", 200, "房间总数（lifecycle/snapshots）")
	parallel := flag.Int("parallel", 32, "同时在途的房间数")
	roomTimeout := flag.Duration("room-timeout", 20*time.Second, "单个房间或动作场景超时")
	actions := flag.Int("actions", 60, "单房间动作吞吐场景的目标动作数")
	duration := flag.Duration("duration", 3*time.Second, "快照与后台扇出场景的持续时间")
	adminNodes := flag.Int("admin-nodes", 50, "后台扇出场景的模拟节点数")
	adminWorkers := flag.Int("admin-workers", 10, "后台扇出场景的并发页面数")
	adminRequests := flag.Int("admin-requests", 20, "后台扇出场景的总请求数")
	verbose := flag.Bool("v", false, "输出网关与房间的详细日志")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// 压测结束时客户端会立即断开，网关对已关闭会话的推送告警属于预期噪音。
	level := slog.LevelError
	if *verbose {
		level = slog.LevelInfo
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))

	opts := loadtest.Options{
		Rooms:         *rooms,
		Parallel:      *parallel,
		RoomTimeout:   *roomTimeout,
		Actions:       *actions,
		Duration:      *duration,
		AdminNodes:    *adminNodes,
		AdminWorkers:  *adminWorkers,
		AdminRequests: *adminRequests,
		Logger:        logger,
	}

	var failed bool
	switch *mode {
	case "lifecycle":
		report, err := loadtest.Run(ctx, opts)
		if report != nil {
			fmt.Print(report)
			failed = report.Failed > 0
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "load test aborted: %v\n", err)
			os.Exit(1)
		}
	case "actions":
		report, err := loadtest.RunActions(ctx, opts)
		if report != nil {
			fmt.Print(report)
			failed = report.Actions == 0
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "action load aborted: %v\n", err)
			os.Exit(1)
		}
	case "snapshots":
		report, err := loadtest.RunSnapshots(ctx, opts)
		if report != nil {
			fmt.Print(report)
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "snapshot load aborted: %v\n", err)
			os.Exit(1)
		}
	case "fanout":
		report, err := loadtest.RunAdminFanout(ctx, opts)
		if report != nil {
			fmt.Print(report)
			failed = report.Errors > 0
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "admin fanout aborted: %v\n", err)
			os.Exit(1)
		}
	default:
		fmt.Fprintf(os.Stderr, "unknown mode %q\n", *mode)
		os.Exit(2)
	}
	if failed {
		os.Exit(1)
	}
}
