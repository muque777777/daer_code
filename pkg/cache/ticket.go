package cache

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"time"

	"github.com/redis/go-redis/v9"
)

// ErrTicketInvalid 表示 WS 票据不存在、已过期或已被使用。
var ErrTicketInvalid = errors.New("ws ticket invalid or expired")

const (
	ticketKeyPrefix = "ws:ticket:"
	ticketByteLen   = 32
)

// Ticket 是一次性 WebSocket 连接票据的内容。
type Ticket struct {
	UserID    string `json:"uid"`
	SessionID string `json:"sid"`
	Nickname  string `json:"nick,omitempty"`
	AvatarURL string `json:"avatar,omitempty"`
}

// TicketStore 在 Redis 中保存一次性票据，消费即删除，保证只能用一次。
type TicketStore struct {
	rdb *redis.Client
}

func NewTicketStore(addr, password string, db int) *TicketStore {
	return &TicketStore{rdb: redis.NewClient(&redis.Options{
		Addr:     addr,
		Password: password,
		DB:       db,
	})}
}

func (s *TicketStore) Ping(ctx context.Context) error { return s.rdb.Ping(ctx).Err() }

func (s *TicketStore) Close() error { return s.rdb.Close() }

// Issue 生成并保存一张一次性票据，返回票据明文。
func (s *TicketStore) Issue(ctx context.Context, ticket Ticket, ttl time.Duration) (string, error) {
	raw := make([]byte, ticketByteLen)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	value, err := json.Marshal(ticket)
	if err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	if err = s.rdb.Set(ctx, ticketKeyPrefix+token, value, ttl).Err(); err != nil {
		return "", err
	}
	return token, nil
}

// Consume 读取并删除票据；不存在或已过期返回 ErrTicketInvalid。
// 使用 MULTI/EXEC 保证读取与删除原子执行，兼容不支持 GETDEL 的 Redis 6.0。
func (s *TicketStore) Consume(ctx context.Context, token string) (Ticket, error) {
	if token == "" {
		return Ticket{}, ErrTicketInvalid
	}
	key := ticketKeyPrefix + token
	pipe := s.rdb.TxPipeline()
	getCmd := pipe.Get(ctx, key)
	pipe.Del(ctx, key)
	if _, err := pipe.Exec(ctx); err != nil && !errors.Is(err, redis.Nil) {
		return Ticket{}, err
	}
	value, err := getCmd.Bytes()
	if errors.Is(err, redis.Nil) {
		return Ticket{}, ErrTicketInvalid
	}
	if err != nil {
		return Ticket{}, err
	}
	var ticket Ticket
	if err = json.Unmarshal(value, &ticket); err != nil || ticket.UserID == "" {
		return Ticket{}, ErrTicketInvalid
	}
	return ticket, nil
}
