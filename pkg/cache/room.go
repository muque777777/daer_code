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

// releaseIfValueScript 仅当键值等于期望值时才删除，避免误删同一房号的新绑定。
var releaseIfValueScript = redis.NewScript(`
if redis.call("GET", KEYS[1]) == ARGV[1] then
	return redis.call("DEL", KEYS[1])
end
return 0
`)

// ReleaseRoomReservation 仅在房号仍处于未绑定预留状态时释放。
// 用于建房流程中 MatchCreate/Bind 失败后的回滚。
func (s *RoomStore) ReleaseRoomReservation(ctx context.Context, code string) (bool, error) {
	deleted, err := releaseIfValueScript.Run(ctx, s.rdb, []string{roomCodeKey(code)}, "").Int64()
	if err != nil {
		return false, err
	}
	return deleted == 1, nil
}

// ReleaseRoomBinding 仅在房号仍绑定到 matchID 时释放。
// 房号 TTL 过期后可能被新房间复用，无条件删除会误删新房间的绑定。
func (s *RoomStore) ReleaseRoomBinding(ctx context.Context, code, matchID string) (bool, error) {
	if matchID == "" {
		return false, nil
	}
	deleted, err := releaseIfValueScript.Run(ctx, s.rdb, []string{roomCodeKey(code)}, matchID).Int64()
	if err != nil {
		return false, err
	}
	return deleted == 1, nil
}

func roomCodeKey(code string) string {
	return "daer:room:code:" + code
}
