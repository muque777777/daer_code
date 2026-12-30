package cluster

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/muque777777/daer_code/internal/metrics"
)

const (
	roomOwnerPrefix = "daer:room:owner:"
	roomEpochKey    = "daer:room:epoch"
	nodeKeyPrefix   = "daer:node:"
	nodeChanPrefix  = "daer:node:chan:"
	// defaultNodeTTL 是节点存活键的过期时间，需大于心跳间隔。
	defaultNodeTTL = 15 * time.Second
)

// NodeInfo 是节点心跳携带的元数据，供管理后台发现与聚合。
type NodeInfo struct {
	ID        string    `json:"id"`
	Role      string    `json:"role,omitempty"`
	AdminAddr string    `json:"admin_addr,omitempty"`
	WSAddr    string    `json:"ws_addr,omitempty"`
	StartedAt time.Time `json:"started_at,omitempty"`
	// Stats 是节点随心跳主动推送的指标快照；聚合后台优先使用它，避免轮询全部节点。
	Stats *NodeStats `json:"stats,omitempty"`
}

// NodeStats 是节点推送的指标快照，字段与单节点 /api/stats 保持一致。
type NodeStats struct {
	metrics.Snapshot
	LobbyUsers int `json:"lobby_users"`
	RoomUsers  int `json:"room_users"`
}

// Registry 维护节点存活与房间属主信息。
type Registry interface {
	// Heartbeat 刷新节点存活键并写入节点元数据。
	Heartbeat(ctx context.Context, info NodeInfo) error
	// ListNodes 返回当前存活节点，按节点 ID 排序。
	ListNodes(ctx context.Context) ([]NodeInfo, error)
	// RemoveNode 在优雅下线时立即移除节点存活键。
	RemoveNode(ctx context.Context, nodeID string) error
	NodeAlive(ctx context.Context, nodeID string) (bool, error)
	// ReserveRoom 以 NX 方式预约房号，返回 false 表示已被占用。
	ReserveRoom(ctx context.Context, roomID, nodeID string) (bool, error)
	RoomOwner(ctx context.Context, roomID string) (string, error)
	ClearRoomOwner(ctx context.Context, roomID string) error
	// ClaimRoom 在启动恢复时接管属主已失联的房间。
	ClaimRoom(ctx context.Context, roomID, nodeID string) (bool, error)
}

// Transport 是节点间的消息通道，消息按目标节点投递。
type Transport interface {
	Publish(ctx context.Context, targetNode string, data []byte) error
	// Subscribe 阻塞运行直到 ctx 结束；每条消息调用一次 handler。
	Subscribe(ctx context.Context, nodeID string, handler func([]byte)) error
}

// RedisBackend 同时实现 Registry 与 Transport。
type RedisBackend struct {
	rdb     *redis.Client
	nodeTTL time.Duration
}

func NewRedisBackend(addr, password string, db int) *RedisBackend {
	return &RedisBackend{
		rdb: redis.NewClient(&redis.Options{
			Addr:     addr,
			Password: password,
			DB:       db,
		}),
		nodeTTL: defaultNodeTTL,
	}
}

func (b *RedisBackend) Ping(ctx context.Context) error { return b.rdb.Ping(ctx).Err() }

func (b *RedisBackend) Close() error { return b.rdb.Close() }

func (b *RedisBackend) Heartbeat(ctx context.Context, info NodeInfo) error {
	if info.ID == "" {
		return errors.New("node id is required")
	}
	payload, err := json.Marshal(info)
	if err != nil {
		return err
	}
	return b.rdb.Set(ctx, nodeKeyPrefix+info.ID, payload, b.nodeTTL).Err()
}

// ListNodes 扫描全部存活节点；兼容早期只写入 "1" 的心跳值。
func (b *RedisBackend) ListNodes(ctx context.Context) ([]NodeInfo, error) {
	var cursor uint64
	var keys []string
	for {
		batch, next, err := b.rdb.Scan(ctx, cursor, nodeKeyPrefix+"*", 200).Result()
		if err != nil {
			return nil, err
		}
		keys = append(keys, batch...)
		cursor = next
		if cursor == 0 {
			break
		}
	}
	if len(keys) == 0 {
		return nil, nil
	}

	values, err := b.rdb.MGet(ctx, keys...).Result()
	if err != nil {
		return nil, err
	}
	nodes := make([]NodeInfo, 0, len(keys))
	for i, raw := range values {
		if raw == nil {
			continue
		}
		id := strings.TrimPrefix(keys[i], nodeKeyPrefix)
		info := NodeInfo{ID: id}
		if value, ok := raw.(string); ok && value != "" && value != "1" {
			if err := json.Unmarshal([]byte(value), &info); err != nil {
				info = NodeInfo{ID: id}
			}
			info.ID = id
		}
		nodes = append(nodes, info)
	}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].ID < nodes[j].ID })
	return nodes, nil
}

func (b *RedisBackend) RemoveNode(ctx context.Context, nodeID string) error {
	return b.rdb.Del(ctx, nodeKeyPrefix+nodeID).Err()
}

func (b *RedisBackend) NodeAlive(ctx context.Context, nodeID string) (bool, error) {
	n, err := b.rdb.Exists(ctx, nodeKeyPrefix+nodeID).Result()
	return n > 0, err
}

func (b *RedisBackend) ReserveRoom(ctx context.Context, roomID, nodeID string) (bool, error) {
	return b.rdb.SetNX(ctx, roomOwnerPrefix+roomID, nodeID, 0).Result()
}

// NextRoomEpoch 分配全局递增的房间世代号，避免同一连接先后进入不同房间时 epoch 重复。
// 返回值限定在 1..65535；0 保留给“未指定”。
func (b *RedisBackend) NextRoomEpoch(ctx context.Context) (uint16, error) {
	v, err := b.rdb.Incr(ctx, roomEpochKey).Result()
	if err != nil {
		return 0, err
	}
	return uint16(uint64(v)%65535) + 1, nil
}

func (b *RedisBackend) RoomOwner(ctx context.Context, roomID string) (string, error) {
	owner, err := b.rdb.Get(ctx, roomOwnerPrefix+roomID).Result()
	if errors.Is(err, redis.Nil) {
		return "", nil
	}
	return owner, err
}

func (b *RedisBackend) ClearRoomOwner(ctx context.Context, roomID string) error {
	return b.rdb.Del(ctx, roomOwnerPrefix+roomID).Err()
}

// claimRoomScript 原子地抢占房间属主：属主是自己是成功；属主节点仍存活则失败；
// 否则改写属主。由 Redis 串行执行，避免两个节点同时接管同一房间。
var claimRoomScript = redis.NewScript(`
local owner = redis.call("GET", KEYS[1])
if owner == ARGV[1] then
  return 1
end
if owner and redis.call("EXISTS", ARGV[2] .. owner) == 1 then
  return 0
end
redis.call("SET", KEYS[1], ARGV[1])
return 1
`)

func (b *RedisBackend) ClaimRoom(ctx context.Context, roomID, nodeID string) (bool, error) {
	n, err := claimRoomScript.Run(ctx, b.rdb, []string{roomOwnerPrefix + roomID}, nodeID, nodeKeyPrefix).Int64()
	return n == 1, err
}

func (b *RedisBackend) Publish(ctx context.Context, targetNode string, data []byte) error {
	return b.rdb.Publish(ctx, nodeChanPrefix+targetNode, data).Err()
}

func (b *RedisBackend) Subscribe(ctx context.Context, nodeID string, handler func([]byte)) error {
	pubsub := b.rdb.Subscribe(ctx, nodeChanPrefix+nodeID)
	defer pubsub.Close()
	ch := pubsub.Channel()
	for {
		select {
		case <-ctx.Done():
			return nil
		case msg, ok := <-ch:
			if !ok {
				return nil
			}
			handler([]byte(msg.Payload))
		}
	}
}

// memoryNode 是内存后端保存的节点信息与过期时间。
type memoryNode struct {
	info     NodeInfo
	expireAt time.Time
}

// MemoryBackend 是进程内测试用的 Registry + Transport。
type MemoryBackend struct {
	mu       sync.RWMutex
	handlers map[string]func([]byte)
	nodes    map[string]memoryNode
	owners   map[string]string
	nodeTTL  time.Duration
}

func NewMemoryBackend() *MemoryBackend {
	return &MemoryBackend{
		handlers: make(map[string]func([]byte)),
		nodes:    make(map[string]memoryNode),
		owners:   make(map[string]string),
		nodeTTL:  defaultNodeTTL,
	}
}

func (b *MemoryBackend) Heartbeat(_ context.Context, info NodeInfo) error {
	if info.ID == "" {
		return errors.New("node id is required")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.nodes[info.ID] = memoryNode{info: info, expireAt: time.Now().Add(b.nodeTTL)}
	return nil
}

func (b *MemoryBackend) ListNodes(_ context.Context) ([]NodeInfo, error) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	now := time.Now()
	nodes := make([]NodeInfo, 0, len(b.nodes))
	for id, node := range b.nodes {
		if now.After(node.expireAt) {
			continue
		}
		info := node.info
		info.ID = id
		nodes = append(nodes, info)
	}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].ID < nodes[j].ID })
	return nodes, nil
}

func (b *MemoryBackend) RemoveNode(_ context.Context, nodeID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.nodes, nodeID)
	return nil
}

func (b *MemoryBackend) NodeAlive(_ context.Context, nodeID string) (bool, error) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	node, ok := b.nodes[nodeID]
	return ok && time.Now().Before(node.expireAt), nil
}

func (b *MemoryBackend) ReserveRoom(_ context.Context, roomID, nodeID string) (bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, exists := b.owners[roomID]; exists {
		return false, nil
	}
	b.owners[roomID] = nodeID
	return true, nil
}

func (b *MemoryBackend) RoomOwner(_ context.Context, roomID string) (string, error) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.owners[roomID], nil
}

func (b *MemoryBackend) ClearRoomOwner(_ context.Context, roomID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.owners, roomID)
	return nil
}

func (b *MemoryBackend) ClaimRoom(_ context.Context, roomID, nodeID string) (bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	owner, ok := b.owners[roomID]
	if ok && owner == nodeID {
		return true, nil
	}
	if ok {
		if node, alive := b.nodes[owner]; alive && time.Now().Before(node.expireAt) {
			return false, nil
		}
	}
	b.owners[roomID] = nodeID
	return true, nil
}

func (b *MemoryBackend) Publish(_ context.Context, targetNode string, data []byte) error {
	b.mu.RLock()
	handler := b.handlers[targetNode]
	b.mu.RUnlock()
	if handler == nil {
		return nil
	}
	handler(append([]byte(nil), data...))
	return nil
}

func (b *MemoryBackend) Subscribe(_ context.Context, nodeID string, handler func([]byte)) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.handlers[nodeID] = handler
	return nil
}

// WaitSubscribed 等待节点消息处理器注册完成，供测试消除 Start 与首条消息的竞态。
func (b *MemoryBackend) WaitSubscribed(ctx context.Context, nodeID string) error {
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		b.mu.RLock()
		_, ok := b.handlers[nodeID]
		b.mu.RUnlock()
		if ok {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
