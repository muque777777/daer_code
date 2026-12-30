package cache

import (
	"context"
	"encoding/json"
	"time"

	"github.com/redis/go-redis/v9"
)

const sessionBanChannel = "ws:ban"

// BanNotice 通知所有网关立即关闭某账号的连接。
type BanNotice struct {
	UserID string `json:"user_id"`
	Reason string `json:"reason"`
	Until  int64  `json:"until,omitempty"`
}

// BanNotifier 通过 Redis 广播账号封禁事件；所有网关都订阅该频道。
type BanNotifier struct {
	rdb *redis.Client
}

func NewBanNotifier(addr, password string, db int) *BanNotifier {
	return &BanNotifier{rdb: redis.NewClient(&redis.Options{
		Addr:     addr,
		Password: password,
		DB:       db,
	})}
}

// Close 释放 Redis 连接。
func (n *BanNotifier) Close() error {
	return n.rdb.Close()
}

// Ping 检查 Redis 是否可用。
func (n *BanNotifier) Ping(ctx context.Context) error {
	return n.rdb.Ping(ctx).Err()
}

// PublishBan 广播封禁事件；until 为空表示永久封禁。
func (n *BanNotifier) PublishBan(ctx context.Context, userID, reason string, until *time.Time) error {
	notice := BanNotice{UserID: userID, Reason: reason}
	if until != nil {
		notice.Until = until.Unix()
	}
	value, err := json.Marshal(notice)
	if err != nil {
		return err
	}
	return n.rdb.Publish(ctx, sessionBanChannel, value).Err()
}

// SubscribeBans 持续订阅封禁广播，断线后自动重连。
func (n *BanNotifier) SubscribeBans(ctx context.Context, handler func(BanNotice)) {
	for ctx.Err() == nil {
		pubsub := n.rdb.Subscribe(ctx, sessionBanChannel)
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
			var notice BanNotice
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
