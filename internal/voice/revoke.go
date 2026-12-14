package voice

import (
	"context"
	"encoding/json"
	"time"

	"github.com/redis/go-redis/v9"
)

const revokeChannel = "daer:voice:revoke"

// RevokeNotice 通知所有房间节点撤回一条录音语音。
type RevokeNotice struct {
	VoiceKey string `json:"voice_key"`
	RoomID   string `json:"room_id"`
	UserID   string `json:"user_id"`
	Reason   string `json:"reason"`
}

// RevokeNotifier 通过 Redis Pub/Sub 广播语音撤回事件。
// 举报与微信审核发生在 meta 进程，房间广播在 room/gateway 进程，二者通过该频道解耦。
type RevokeNotifier struct {
	rdb *redis.Client
}

func NewRevokeNotifier(addr, password string, db int) *RevokeNotifier {
	return &RevokeNotifier{rdb: redis.NewClient(&redis.Options{
		Addr:     addr,
		Password: password,
		DB:       db,
	})}
}

func (n *RevokeNotifier) Close() error { return n.rdb.Close() }

func (n *RevokeNotifier) Ping(ctx context.Context) error { return n.rdb.Ping(ctx).Err() }

// Publish 广播撤回事件。
func (n *RevokeNotifier) Publish(ctx context.Context, notice RevokeNotice) error {
	value, err := json.Marshal(notice)
	if err != nil {
		return err
	}
	return n.rdb.Publish(ctx, revokeChannel, value).Err()
}

// Subscribe 持续订阅撤回广播，断线后自动重连。
func (n *RevokeNotifier) Subscribe(ctx context.Context, handler func(RevokeNotice)) {
	for ctx.Err() == nil {
		pubsub := n.rdb.Subscribe(ctx, revokeChannel)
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
			var notice RevokeNotice
			if err := json.Unmarshal([]byte(msg.Payload), &notice); err != nil {
				continue
			}
			if notice.VoiceKey == "" {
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
