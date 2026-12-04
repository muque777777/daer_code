package cache

import (
	"context"
	"errors"
	"time"

	"github.com/redis/go-redis/v9"
)

const roomCodeTTL = 24 * time.Hour

// RoomStore 维护房间号到 Nakama match ID 的映射。
type RoomStore struct {
	rdb *redis.Client
}

func NewRoomStore(addr, password string, db int) *RoomStore {
	return &RoomStore{
		rdb: redis.NewClient(&redis.Options{
			Addr:     addr,
			Password: password,
			DB:       db,
		}),
	}
}

func (s *RoomStore) Ping(ctx context.Context) error {
	return s.rdb.Ping(ctx).Err()
}

func (s *RoomStore) Close() error {
	return s.rdb.Close()
}

// ReserveRoomCode 以 NX 方式预留房间号，成功返回 true。
func (s *RoomStore) ReserveRoomCode(ctx context.Context, code string) (bool, error) {
	return s.rdb.SetNX(ctx, roomCodeKey(code), "", roomCodeTTL).Result()
}

// BindRoomCode 把预留的房间号绑定到 match ID。
func (s *RoomStore) BindRoomCode(ctx context.Context, code, matchID string) error {
	return s.rdb.Set(ctx, roomCodeKey(code), matchID, roomCodeTTL).Err()
}

// RoomMatchID 查询房间号对应的 match ID，未找到返回空字符串。
func (s *RoomStore) RoomMatchID(ctx context.Context, code string) (string, error) {
	matchID, err := s.rdb.Get(ctx, roomCodeKey(code)).Result()
	if errors.Is(err, redis.Nil) {
		return "", nil
	}
	return matchID, err
}

// ReleaseRoomCode 释放房间号。
func (s *RoomStore) ReleaseRoomCode(ctx context.Context, code string) error {
	return s.rdb.Del(ctx, roomCodeKey(code)).Err()
}

func roomCodeKey(code string) string {
	return "daer:room:code:" + code
}
