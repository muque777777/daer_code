// Package metrics 汇总进程内可观测指标，供管理后台与健康检查读取。
package metrics

import (
	"runtime"
	"sync/atomic"
	"time"
)

// Registry 是并发安全的指标注册表。
type Registry struct {
	started  time.Time
	online   atomic.Int64
	frames   atomic.Uint64
	commands atomic.Uint64
}

func New() *Registry {
	return &Registry{started: time.Now()}
}

// SessionOpened / SessionClosed 维护当前在线 WebSocket 会话数。
func (r *Registry) SessionOpened() { r.online.Add(1) }

func (r *Registry) SessionClosed() { r.online.Add(-1) }

// FrameReceived 记录一条成功解码的上行帧。
func (r *Registry) FrameReceived() { r.frames.Add(1) }

// CommandDispatched 记录一条已分发的控制/房间/行牌指令。
func (r *Registry) CommandDispatched() { r.commands.Add(1) }

// Snapshot 是一次指标采样；Rooms 由调用方传入当前房间数。
type Snapshot struct {
	Time          time.Time `json:"time"`
	UptimeSeconds int64     `json:"uptime_seconds"`
	OnlineUsers   int64     `json:"online_users"`
	Rooms         int       `json:"rooms"`
	Goroutines    int       `json:"goroutines"`
	FramesTotal   uint64    `json:"frames_total"`
	CommandsTotal uint64    `json:"commands_total"`
	RequestsTotal uint64    `json:"requests_total"`
}

func (r *Registry) Snapshot(rooms int) Snapshot {
	frames := r.frames.Load()
	return Snapshot{
		Time:          time.Now(),
		UptimeSeconds: int64(time.Since(r.started).Seconds()),
		OnlineUsers:   r.online.Load(),
		Rooms:         rooms,
		Goroutines:    runtime.NumGoroutine(),
		FramesTotal:   frames,
		CommandsTotal: r.commands.Load(),
		RequestsTotal: frames,
	}
}
