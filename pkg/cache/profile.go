package cache

import (
	"context"
	"encoding/json"
	"time"

	"github.com/redis/go-redis/v9"
)

// profileChannel 是资料变更广播频道：所有网关节点订阅，各自刷新本节点在线会话。
const profileChannel = "ws:profile"

// ProfileNotice 是资料变更通知，只携带房间展示需要的昵称。
type ProfileNotice struct {
	UserID   string `json:"user_id"`
	Nickname string `json:"nickname"`
}

// ProfileNotifier 用 Redis pub/sub 把资料变更推送给全部网关节点，
// 避免资料更新后房间仍展示连接建立时的旧昵称。
type ProfileNotifier struct {
	rdb *redis.Client
}

func NewProfileNotifier(addr, password string, db int) *ProfileNotifier {
	return &ProfileNotifier{rdb: redis.NewClient(&redis.Options{
		Addr:     addr,
		Password: password,
		DB:       db,
	})}
}

func (n *ProfileNotifier) Ping(ctx context.Context) error { return n.rdb.Ping(ctx).Err() }

func (n *ProfileNotifier) Close() error { return n.rdb.Close() }

// Publish 广播一条资料变更；无订阅者时消息直接丢弃，不影响更新主流程。
func (n *ProfileNotifier) Publish(ctx context.Context, notice ProfileNotice) error {
	value, err := json.Marshal(notice)
	if err != nil {
		return err
	}
	return n.rdb.Publish(ctx, profileChannel, value).Err()
}

// Subscribe 持续订阅资料变更，断线后自动重连；handler 在订阅协程内串行执行。
func (n *ProfileNotifier) Subscribe(ctx context.Context, handler func(ProfileNotice)) {
	for ctx.Err() == nil {
		pubsub := n.rdb.Subscribe(ctx, profileChannel)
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
			var notice ProfileNotice
			if err := json.Unmarshal([]byte(msg.Payload), &notice); err != nil {
				continue
			}
			if notice.UserID == "" || notice.Nickname == "" {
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
