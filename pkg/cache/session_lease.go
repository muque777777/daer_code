package cache

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	sessionLeaseKeyPrefix = "ws:session:"
	sessionKickPrefix     = "ws:kick:"
)

// SessionLease 是某个账号当前 WS 连接的全局租约，用于跨网关单端在线。
// SessionID 是登录级会话 ID（同一 token 的多次连接相同），ConnID 标识具体一条连接。
type SessionLease struct {
	UserID    string `json:"user_id"`
	NodeID    string `json:"node_id"`
	SessionID string `json:"session_id"`
	ConnID    string `json:"conn_id"`
	LeaseID   string `json:"lease_id,omitempty"`
}

// KickNotice 通知目标节点关闭被替换的旧连接。
type KickNotice struct {
	UserID    string `json:"user_id"`
	SessionID string `json:"session_id"`
	ConnID    string `json:"conn_id"`
	Code      int    `json:"code"`
	Reason    string `json:"reason"`
}

// SessionLeaseStore 用 Redis 维护“每个账号只保留最新连接”的租约与踢人广播。
type SessionLeaseStore struct {
	rdb *redis.Client
}

func NewSessionLeaseStore(addr, password string, db int) *SessionLeaseStore {
	return &SessionLeaseStore{rdb: redis.NewClient(&redis.Options{
		Addr:     addr,
		Password: password,
		DB:       db,
	})}
}

func (s *SessionLeaseStore) Ping(ctx context.Context) error { return s.rdb.Ping(ctx).Err() }

func (s *SessionLeaseStore) Close() error { return s.rdb.Close() }

// claimScript 抢占账号租约并返回旧值；旧值存在说明之前有连接持有该账号。
const claimScript = `
local prev = redis.call('GET', KEYS[1])
redis.call('SET', KEYS[1], ARGV[1], 'PX', ARGV[2])
if not prev then
  return ''
end
return prev
`

// renewScript 仅在租约仍属于自己时续期，防止把新连接的租约续活。
const renewScript = `
local raw = redis.call('GET', KEYS[1])
if not raw then
  return 0
end
local ok, value = pcall(cjson.decode, raw)
if ok and value['lease_id'] == ARGV[1] then
  redis.call('PEXPIRE', KEYS[1], ARGV[2])
  return 1
end
return 0
`

const releaseScript = `
local raw = redis.call('GET', KEYS[1])
if not raw then
  return 0
end
local ok, value = pcall(cjson.decode, raw)
if ok and value['lease_id'] == ARGV[1] then
  return redis.call('DEL', KEYS[1])
end
return 0
`

// Claim 为 userID 建立新租约，返回新租约、被替换的旧租约以及是否存在旧租约。
func (s *SessionLeaseStore) Claim(ctx context.Context, lease SessionLease, ttl time.Duration) (SessionLease, SessionLease, bool, error) {
	lease.LeaseID = newLeaseID()
	value, err := json.Marshal(lease)
	if err != nil {
		return SessionLease{}, SessionLease{}, false, err
	}
	raw, err := s.rdb.Eval(ctx, claimScript, []string{sessionLeaseKeyPrefix + lease.UserID}, value, ttl.Milliseconds()).Result()
	if err != nil {
		return SessionLease{}, SessionLease{}, false, err
	}
	text, _ := raw.(string)
	if text == "" {
		return lease, SessionLease{}, false, nil
	}
	var prev SessionLease
	if err := json.Unmarshal([]byte(text), &prev); err != nil {
		return lease, SessionLease{}, false, nil
	}
	return lease, prev, true, nil
}

// Renew 在租约仍属于当前连接时续期；返回 false 表示已被新连接替换。
func (s *SessionLeaseStore) Renew(ctx context.Context, userID, leaseID string, ttl time.Duration) (bool, error) {
	result, err := s.rdb.Eval(ctx, renewScript,
		[]string{sessionLeaseKeyPrefix + userID}, leaseID, ttl.Milliseconds()).Int()
	if err != nil {
		return false, err
	}
	return result == 1, nil
}

// Release 释放租约；只删除属于自己的值，避免误删新连接的租约。
func (s *SessionLeaseStore) Release(ctx context.Context, userID, leaseID string) {
	_ = s.rdb.Eval(ctx, releaseScript,
		[]string{sessionLeaseKeyPrefix + userID}, leaseID).Err()
}

// PublishKick 通知目标节点立即关闭被替换的连接。
func (s *SessionLeaseStore) PublishKick(ctx context.Context, nodeID string, notice KickNotice) error {
	if nodeID == "" {
		return nil
	}
	value, err := json.Marshal(notice)
	if err != nil {
		return err
	}
	return s.rdb.Publish(ctx, sessionKickPrefix+nodeID, value).Err()
}

// SubscribeKicks 持续订阅本节点的踢人消息，断线后自动重连。
func (s *SessionLeaseStore) SubscribeKicks(ctx context.Context, nodeID string, handler func(KickNotice)) {
	if nodeID == "" {
		return
	}
	channel := sessionKickPrefix + nodeID
	for ctx.Err() == nil {
		pubsub := s.rdb.Subscribe(ctx, channel)
		if _, err := pubsub.Receive(ctx); err != nil {
			_ = pubsub.Close()
			if ctx.Err() != nil {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
			continue
		}
		for msg := range pubsub.Channel() {
			var notice KickNotice
			if err := json.Unmarshal([]byte(msg.Payload), &notice); err != nil {
				continue
			}
			handler(notice)
		}
		_ = pubsub.Close()
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

func newLeaseID() string {
	raw := make([]byte, 12)
	if _, err := rand.Read(raw); err != nil {
		return hex.EncodeToString([]byte(time.Now().Format("150405.000000")))
	}
	return hex.EncodeToString(raw)
}
