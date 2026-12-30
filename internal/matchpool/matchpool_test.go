package matchpool

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/muque777777/daer_code/internal/room"
)

// newTestPool 连接本机 Redis 的 DB 15 做隔离测试；Redis 不可用时跳过。
func newTestPool(t *testing.T) *Pool {
	t.Helper()
	addr := os.Getenv("REDIS_ADDRESS")
	if addr == "" {
		addr = "127.0.0.1:6379"
	}
	pool := &Pool{rdb: redis.NewClient(&redis.Options{
		Addr:     addr,
		Password: os.Getenv("REDIS_PASSWORD"),
		DB:       15,
	})}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := pool.Ping(ctx); err != nil {
		_ = pool.Close()
		t.Skipf("redis unavailable: %v", err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	return pool
}

// TestCandidatesPaginatesAndStopsEarly 验证候选扫描会跨批次取数，
// 并在收集到目标数量后提前停止，而不是一次性拉取整个有序集合。
func TestCandidatesPaginatesAndStopsEarly(t *testing.T) {
	pool := newTestPool(t)
	ctx := context.Background()
	fingerprint := "test-fp-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	t.Cleanup(func() {
		_ = pool.rdb.Del(context.Background(), roomsKey, poolKey+fingerprint).Err()
	})

	base := time.Now().Unix()
	for i := 0; i < 230; i++ {
		meta := room.MatchRoomMeta{
			RoomID:      fmt.Sprintf("%s-invalid-%03d", fingerprint, i),
			Fingerprint: fingerprint,
			Match:       false,
			Members:     1,
			CreatedAt:   base + int64(i),
		}
		if err := pool.UpsertRoom(ctx, meta); err != nil {
			t.Fatalf("seed invalid room %d: %v", i, err)
		}
	}
	for i := 0; i < 30; i++ {
		meta := room.MatchRoomMeta{
			RoomID:      fmt.Sprintf("%s-valid-%03d", fingerprint, i),
			Fingerprint: fingerprint,
			Match:       true,
			Members:     1,
			CreatedAt:   base + int64(1000+i),
		}
		if err := pool.UpsertRoom(ctx, meta); err != nil {
			t.Fatalf("seed valid room %d: %v", i, err)
		}
	}

	got, err := pool.Candidates(ctx, fingerprint, "")
	if err != nil {
		t.Fatalf("candidates: %v", err)
	}
	if len(got) != candidateTarget {
		t.Fatalf("candidates = %d, want %d", len(got), candidateTarget)
	}
	for _, meta := range got {
		if !meta.Match {
			t.Fatalf("invalid candidate returned: %s", meta.RoomID)
		}
	}
}

// TestWithLockRenewsBeforeExpiry 验证匹配决策超过原 TTL 时看门狗仍会续期，
// 避免 fn 尚未返回锁就被其他节点抢走。
func TestWithLockRenewsBeforeExpiry(t *testing.T) {
	pool := newTestPool(t)
	ctx := context.Background()
	fingerprint := "test-lock-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	t.Cleanup(func() {
		_ = pool.rdb.Del(context.Background(), lockKey+fingerprint).Err()
	})

	err := pool.WithLock(ctx, fingerprint, func() error {
		time.Sleep(lockTTL * 2 / 3)
		ttl, err := pool.rdb.PTTL(ctx, lockKey+fingerprint).Result()
		if err != nil {
			return err
		}
		if ttl < lockTTL/2 {
			return fmt.Errorf("lock was not renewed: ttl=%s", ttl)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("with lock: %v", err)
	}
}
