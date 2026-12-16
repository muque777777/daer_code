// Package matchpool 用 Redis 维护跨房间节点的 3 人匹配池。
package matchpool

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/muque777777/daer_code/internal/room"
)

const (
	roomsKey = "daer:match:rooms"
	poolKey  = "daer:match:pool:"
	lockKey  = "daer:match:lock:"
	// reserveKeyPrefix 保存匹配场退出后的座位预留，TTL 到期自动清理。
	reserveKeyPrefix = "daer:match:reserve:"

	lockTTL      = 5 * time.Second
	lockWait     = 1500 * time.Millisecond
	lockRetry    = 40 * time.Millisecond
	janitorEvery = 10 * time.Second

	// candidateBatch 是匹配候选的每批扫描量；candidateMaxBatches 限制总扫描量，
	// candidateTarget 是收集到足够候选后提前停止的阈值，避免大池子拖慢匹配。
	candidateBatch      = 200
	candidateMaxBatches = 5
	candidateTarget     = 20
)

// ErrLockTimeout 表示同一匹配配置的匹配锁在等待窗口内未释放。
var ErrLockTimeout = errors.New("match lock timeout")

var releaseLockScript = redis.NewScript(`
if redis.call("GET", KEYS[1]) == ARGV[1] then
  return redis.call("DEL", KEYS[1])
end
return 0
`)

// renewLockScript 只在仍持有锁时续期，避免误延长他人持有的锁。
var renewLockScript = redis.NewScript(`
if redis.call("GET", KEYS[1]) == ARGV[1] then
  return redis.call("PEXPIRE", KEYS[1], ARGV[2])
end
return 0
`)

// Pool 实现 room.MatchPool，并提供网关匹配所需的候选查询与分布式锁。
type Pool struct {
	rdb    *redis.Client
	nodeID string
}

// New 创建连接独立于集群后端的匹配池客户端。
func New(addr, password string, db int) *Pool {
	return &Pool{rdb: redis.NewClient(&redis.Options{Addr: addr, Password: password, DB: db})}
}

// SetNodeID 记录当前进程节点 ID，写入匹配摘要供网关路由。
func (p *Pool) SetNodeID(nodeID string) {
	p.nodeID = nodeID
}

// Close 关闭 Redis 连接。
func (p *Pool) Close() error {
	return p.rdb.Close()
}

// Ping 校验 Redis 是否可用。
func (p *Pool) Ping(ctx context.Context) error {
	return p.rdb.Ping(ctx).Err()
}

// UpsertRoom 写入或刷新房间摘要，并按排序分更新匹配池。
func (p *Pool) UpsertRoom(ctx context.Context, meta room.MatchRoomMeta) error {
	if meta.RoomID == "" || meta.Fingerprint == "" {
		return errors.New("match meta missing room id or fingerprint")
	}
	if meta.NodeID == "" {
		meta.NodeID = p.nodeID
	}
	if meta.CreatedAt == 0 {
		meta.CreatedAt = time.Now().Unix()
	}
	data, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	pipe := p.rdb.TxPipeline()
	pipe.HSet(ctx, roomsKey, meta.RoomID, data)
	pipe.ZAdd(ctx, poolKey+meta.Fingerprint, redis.Z{
		Score:  score(meta),
		Member: meta.RoomID,
	})
	_, err = pipe.Exec(ctx)
	return err
}

// score 让「准备人数多 > 实际人数多 > 创建更早」的房间排在前面。
// 3 人上限固定，故用 (3-ready)*4+(3-members) 作为主排序权重。
func score(meta room.MatchRoomMeta) float64 {
	penalty := (3-meta.Ready)*4 + (3 - meta.Members)
	return float64(penalty)*1e10 + float64(meta.CreatedAt)
}

// RemoveRoom 从摘要哈希与匹配池有序集合中移除房间。
func (p *Pool) RemoveRoom(ctx context.Context, roomID string) error {
	data, err := p.rdb.HGet(ctx, roomsKey, roomID).Result()
	if errors.Is(err, redis.Nil) {
		return nil
	}
	if err != nil {
		return err
	}
	var meta room.MatchRoomMeta
	if json.Unmarshal([]byte(data), &meta) == nil && meta.Fingerprint != "" {
		if err := p.rdb.ZRem(ctx, poolKey+meta.Fingerprint, roomID).Err(); err != nil {
			return err
		}
	}
	return p.rdb.HDel(ctx, roomsKey, roomID).Err()
}

// GetRoom 返回单个房间摘要，供换桌时判断原房间是否匹配房。
func (p *Pool) GetRoom(ctx context.Context, roomID string) (room.MatchRoomMeta, bool, error) {
	data, err := p.rdb.HGet(ctx, roomsKey, roomID).Result()
	if errors.Is(err, redis.Nil) {
		return room.MatchRoomMeta{}, false, nil
	}
	if err != nil {
		return room.MatchRoomMeta{}, false, err
	}
	var meta room.MatchRoomMeta
	if err := json.Unmarshal([]byte(data), &meta); err != nil {
		return room.MatchRoomMeta{}, false, nil
	}
	return meta, true, nil
}

// SetReserve 记录匹配场退出后的座位预留。
func (p *Pool) SetReserve(ctx context.Context, userID string, reserve room.MatchReserve, ttl time.Duration) error {
	if userID == "" || reserve.RoomID == "" {
		return nil
	}
	data, err := json.Marshal(reserve)
	if err != nil {
		return err
	}
	return p.rdb.Set(ctx, reserveKeyPrefix+userID, data, ttl).Err()
}

// GetReserve 查询玩家的座位预留。
func (p *Pool) GetReserve(ctx context.Context, userID string) (room.MatchReserve, bool, error) {
	if userID == "" {
		return room.MatchReserve{}, false, nil
	}
	data, err := p.rdb.Get(ctx, reserveKeyPrefix+userID).Bytes()
	if errors.Is(err, redis.Nil) {
		return room.MatchReserve{}, false, nil
	}
	if err != nil {
		return room.MatchReserve{}, false, err
	}
	var reserve room.MatchReserve
	if json.Unmarshal(data, &reserve) != nil || reserve.RoomID == "" {
		return room.MatchReserve{}, false, nil
	}
	return reserve, true, nil
}

// ClearReserve 清理预留；用于清除过期预留，或房间解散时批量清理。
func (p *Pool) ClearReserve(ctx context.Context, userID, roomID string) error {
	if userID == "" {
		return nil
	}
	reserve, ok, err := p.GetReserve(ctx, userID)
	if err != nil || !ok {
		return err
	}
	if roomID != "" && reserve.RoomID != roomID {
		return nil
	}
	return p.rdb.Del(ctx, reserveKeyPrefix+userID).Err()
}

// Candidates 返回指定配置下可加入的房间，按匹配优先级升序。
// 过期条目会被顺手清理；avoidRoomID 用于换桌时排除原房间。
func (p *Pool) Candidates(ctx context.Context, fingerprint, avoidRoomID string) ([]room.MatchRoomMeta, error) {
	if fingerprint == "" {
		return nil, nil
	}
	key := poolKey + fingerprint
	now := time.Now().Unix()
	out := make([]room.MatchRoomMeta, 0, candidateTarget)
	// 分批扫描有序集合：只取排在前面的候选，池子过大时不一次性拉全量房号。
	for batch := 0; batch < candidateMaxBatches && len(out) < candidateTarget; batch++ {
		start := int64(batch * candidateBatch)
		ids, err := p.rdb.ZRange(ctx, key, start, start+candidateBatch-1).Result()
		if err != nil {
			return nil, err
		}
		if len(ids) == 0 {
			break
		}
		pipe := p.rdb.Pipeline()
		cmds := make([]*redis.StringCmd, len(ids))
		for i, id := range ids {
			cmds[i] = pipe.HGet(ctx, roomsKey, id)
		}
		_, _ = pipe.Exec(ctx)

		for i, id := range ids {
			data, err := cmds[i].Result()
			if errors.Is(err, redis.Nil) {
				_ = p.rdb.ZRem(ctx, key, id).Err()
				continue
			}
			if err != nil {
				continue
			}
			var meta room.MatchRoomMeta
			if err := json.Unmarshal([]byte(data), &meta); err != nil {
				_ = p.rdb.HDel(ctx, roomsKey, id).Err()
				_ = p.rdb.ZRem(ctx, key, id).Err()
				continue
			}
			if meta.ExpiresAt > 0 && meta.ExpiresAt < now {
				_ = p.rdb.HDel(ctx, roomsKey, id).Err()
				_ = p.rdb.ZRem(ctx, key, id).Err()
				continue
			}
			if !meta.Match || id == avoidRoomID {
				continue
			}
			out = append(out, meta)
			if len(out) >= candidateTarget {
				break
			}
		}
		if len(ids) < candidateBatch {
			break
		}
	}
	return out, nil
}

// WithLock 在同一匹配指纹上串行执行匹配决策，避免并发把同一房间挤爆。
func (p *Pool) WithLock(ctx context.Context, fingerprint string, fn func() error) error {
	key := lockKey + fingerprint
	token, err := randomToken()
	if err != nil {
		return err
	}
	deadline := time.Now().Add(lockWait)
	for {
		ok, err := p.rdb.SetNX(ctx, key, token, lockTTL).Result()
		if err == nil && ok {
			break
		}
		if err != nil {
			return err
		}
		if time.Now().After(deadline) {
			return ErrLockTimeout
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(lockRetry):
		}
	}
	// 看门狗在匹配决策超过 lockTTL 时续期，避免 fn 尚未返回锁就被其他节点抢走。
	stopRenew := make(chan struct{})
	renewDone := make(chan struct{})
	go func() {
		defer close(renewDone)
		ticker := time.NewTicker(lockTTL / 3)
		defer ticker.Stop()
		for {
			select {
			case <-stopRenew:
				return
			case <-ticker.C:
				renewCtx, cancel := context.WithTimeout(context.Background(), time.Second)
				_ = renewLockScript.Run(renewCtx, p.rdb, []string{key}, token, lockTTL.Milliseconds()).Err()
				cancel()
			}
		}
	}()
	defer func() {
		close(stopRenew)
		<-renewDone
		releaseCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = releaseLockScript.Run(releaseCtx, p.rdb, []string{key}, token).Err()
	}()
	return fn()
}

// StartJanitor 周期清理进程崩溃后残留的过期匹配摘要。
func (p *Pool) StartJanitor(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(janitorEvery)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				p.sweep(ctx)
			}
		}
	}()
}

func (p *Pool) sweep(ctx context.Context) {
	values, err := p.rdb.HGetAll(ctx, roomsKey).Result()
	if err != nil {
		return
	}
	now := time.Now().Unix()
	for roomID, raw := range values {
		var meta room.MatchRoomMeta
		expired := true
		if json.Unmarshal([]byte(raw), &meta) == nil && meta.ExpiresAt >= now {
			expired = false
		}
		if expired {
			_ = p.RemoveRoom(ctx, roomID)
		}
	}
}

func randomToken() (string, error) {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("generate match lock token: %w", err)
	}
	return hex.EncodeToString(buf[:]), nil
}
