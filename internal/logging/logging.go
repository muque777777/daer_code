// Package logging 统一构造各服务的结构化日志器。
//
// 所有服务输出 JSON 到 stdout，由进程管理器或日志采集端负责落盘，
// 应用本身不写文件。固定字段为 service/env/node_id/version，
// 级别由 LOG_LEVEL 控制（debug|info|warn|error）。
package logging

import (
	"log/slog"
	"os"
	"runtime/debug"
	"strings"
)

// New 构造带固定字段的 JSON 日志器。
func New(service string) *slog.Logger {
	handler := slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: ParseLevel(os.Getenv("LOG_LEVEL")),
	})
	log := slog.New(handler).With(
		"service", service,
		"env", envOr("DAER_ENV", "dev"),
		"node_id", envOr("DAER_NODE_ID", service),
		"version", Version(),
	)
	slog.SetDefault(log)
	return log
}

// ParseLevel 解析日志级别；非法或空值按 info 处理。
func ParseLevel(raw string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

// Version 返回构建版本：优先 vcs.revision 短哈希，其次模块版本。
func Version() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "dev"
	}
	for _, setting := range info.Settings {
		if setting.Key == "vcs.revision" && len(setting.Value) >= 7 {
			return setting.Value[:7]
		}
	}
	if info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "dev"
}

func envOr(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}
