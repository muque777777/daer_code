package cache

import (
	"context"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	roomSnapshotPrefix = "daer:room:snapshot:"
	roomSnapshotIndex  = "daer:room:index"
	// roomSnapshotTTL 必须长于房间无行动自动解散时间，避免活跃房间快照先过期。
	roomSnapshotTTL = 24 * time.Hour
)

// RoomSnapshotStore 用 Redis 保存房间全量快照，供进程重启后恢复。
type RoomSnapshotStore struct {
	rdb *redis.Client
}

func NewRoomSnapshotStore(addr, password string, db int) *RoomSnapshotStore {
	return &RoomSnapshotStore{
		rdb: redis.NewClient(&redis.Options{
			Addr:     addr,
			Password: password,
			DB:       db,
		}),
	}
}

func (s *RoomSnapshotStore) Ping(ctx context.Context) error {
	return s.rdb.Ping(ctx).Err()
}

func (s *RoomSnapshotStore) Close() error {
	return s.rdb.Close()
}

// Save 写入快照并刷新索引，TTL 每次写入重新计时。
func (s *RoomSnapshotStore) Save(ctx context.Context, roomID string, data []byte) error {
	pipe := s.rdb.TxPipeline()
	pipe.Set(ctx, roomSnapshotPrefix+roomID, data, roomSnapshotTTL)
	pipe.SAdd(ctx, roomSnapshotIndex, roomID)
	_, err := pipe.Exec(ctx)
	return err
}

// Delete 删除快照并移出索引。
func (s *RoomSnapshotStore) Delete(ctx context.Context, roomID string) error {
	pipe := s.rdb.TxPipeline()
	pipe.Del(ctx, roomSnapshotPrefix+roomID)
	pipe.SRem(ctx, roomSnapshotIndex, roomID)
	_, err := pipe.Exec(ctx)
	return err
}

// LoadAll 返回索引中的全部快照，并清理已过期的索引项。
func (s *RoomSnapshotStore) LoadAll(ctx context.Context) (map[string][]byte, error) {
	ids, err := s.rdb.SMembers(ctx, roomSnapshotIndex).Result()
	if err != nil {
		return nil, err
	}
	result := make(map[string][]byte, len(ids))
	if len(ids) == 0 {
		return result, nil
	}
	keys := make([]string, len(ids))
	for i, id := range ids {
		keys[i] = roomSnapshotPrefix + id
	}
	values, err := s.rdb.MGet(ctx, keys...).Result()
	if err != nil {
		return nil, err
	}
	stale := make([]interface{}, 0)
	for i, value := range values {
		if value == nil {
			stale = append(stale, ids[i])
			continue
		}
		switch data := value.(type) {
		case string:
			result[ids[i]] = []byte(data)
		case []byte:
			result[ids[i]] = data
		}
	}
	if len(stale) > 0 {
		_ = s.rdb.SRem(ctx, roomSnapshotIndex, stale...).Err()
	}
	return result, nil
}
