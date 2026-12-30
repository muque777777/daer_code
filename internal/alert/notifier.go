// Package alert 提供关键告警的统一出口：写结构化日志，并按需投递 webhook。
//
// 告警不是高频业务日志，只用于需要人工介入的事件：房间 actor panic、
// 跨节点帧转发失败、出站队列拥塞丢弃等。webhook 为空时仅记录日志。
package alert

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

// Notifier 是并发安全的告警器；零值不可用，nil 指针可安全调用 Fire。
type Notifier struct {
	log     *slog.Logger
	webhook string
	service string
	nodeID  string
	client  *http.Client

	mu   sync.Mutex
	last map[string]time.Time
}

// New 构造告警器。webhook 支持飞书/钉钉等文本机器人，也接受任意 HTTP 接收端。
func New(log *slog.Logger, service, webhook string) *Notifier {
	if log == nil {
		log = slog.Default()
	}
	return &Notifier{
		log:     log,
		webhook: strings.TrimSpace(webhook),
		service: service,
		nodeID:  envOr("DAER_NODE_ID", service),
		client:  &http.Client{Timeout: 5 * time.Second},
		last:    make(map[string]time.Time),
	}
}

// Fire 记录一条 Error 日志，并投递 webhook（同类告警每分钟最多一次）。
func (n *Notifier) Fire(kind, message string, attrs ...any) {
	if n == nil {
		return
	}
	fields := append([]any{"alert_kind", kind}, attrs...)
	n.log.Error("alert: "+message, fields...)
	if n.webhook == "" || !n.allow(kind) {
		return
	}

	text := fmt.Sprintf("[%s/%s] %s", n.service, n.nodeID, message)
	for i := 0; i+1 < len(attrs); i += 2 {
		text += fmt.Sprintf(" %v=%v", attrs[i], attrs[i+1])
	}
	payload, err := json.Marshal(map[string]any{
		"text":    text,
		"kind":    kind,
		"service": n.service,
		"node_id": n.nodeID,
		"time":    time.Now().Format(time.RFC3339),
	})
	if err != nil {
		return
	}
	go n.post(payload)
}

// allow 按告警类型限流，避免 panic 类的连锁反应刷爆 webhook。
func (n *Notifier) allow(kind string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	now := time.Now()
	if last, ok := n.last[kind]; ok && now.Sub(last) < time.Minute {
		return false
	}
	n.last[kind] = now
	if len(n.last) > 256 {
		for key, at := range n.last {
			if now.Sub(at) > 10*time.Minute {
				delete(n.last, key)
			}
		}
	}
	return true
}

func (n *Notifier) post(payload []byte) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.webhook, bytes.NewReader(payload))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := n.client.Do(req)
	if err != nil {
		n.log.Warn("alert webhook failed", "error", err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode >= http.StatusMultipleChoices {
		n.log.Warn("alert webhook rejected", "status", resp.StatusCode)
	}
}

func envOr(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}
