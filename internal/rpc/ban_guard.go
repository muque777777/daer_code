package rpc

import (
	"context"
	"sync"
	"time"
)

const (
	// banCacheTTL 是 RPC 封禁检查的本地缓存时间。
	// 封禁会通过网关踢下线立即生效，这里允许最多 30 秒的只读接口延迟。
	banCacheTTL = 30 * time.Second
	// banCacheMaxEntries 防止大量历史用户撑大缓存；超限时清空重建。
	banCacheMaxEntries = 10000
)

type banChecker interface {
	IsUserBanned(ctx context.Context, userID string) (bool, error)
}

type banEntry struct {
	banned  bool
	expires time.Time
}

// banGuard 缓存账号封禁状态，避免每次 RPC 都查库。
type banGuard struct {
	checker banChecker
	ttl     time.Duration
	now     func() time.Time

	mu      sync.Mutex
	entries map[string]banEntry
}

func newBanGuard(checker banChecker) *banGuard {
	return &banGuard{
		checker: checker,
		ttl:     banCacheTTL,
		now:     time.Now,
		entries: make(map[string]banEntry),
	}
}

// isBanned 返回账号是否被封禁；查询失败时放行，避免数据库抖动阻断全部 RPC。
func (g *banGuard) isBanned(ctx context.Context, userID string) (bool, error) {
	now := g.now()
	g.mu.Lock()
	if entry, ok := g.entries[userID]; ok && now.Before(entry.expires) {
		g.mu.Unlock()
		return entry.banned, nil
	}
	g.mu.Unlock()

	banned, err := g.checker.IsUserBanned(ctx, userID)
	if err != nil {
		return false, err
	}

	g.mu.Lock()
	if len(g.entries) >= banCacheMaxEntries {
		g.clearExpiredLocked(now)
	}
	g.entries[userID] = banEntry{banned: banned, expires: now.Add(g.ttl)}
	g.mu.Unlock()
	return banned, nil
}

func (g *banGuard) clearExpiredLocked(now time.Time) {
	for userID, entry := range g.entries {
		if !now.Before(entry.expires) {
			delete(g.entries, userID)
		}
	}
	if len(g.entries) >= banCacheMaxEntries {
		g.entries = make(map[string]banEntry)
	}
}
