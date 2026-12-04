package service

import (
	"context"
	"encoding/json"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"

	"github.com/muque777777/daer_code/pkg/database"
)

// 商城相关 Nakama Storage 集合，仅供控制台查看；业务数据仍以自定义表为准。
const (
	StorageCollectionPaymentOrders = "daer_payment_orders"
	StorageCollectionItemOrders    = "daer_item_orders"
	StorageCollectionShopSummary   = "daer_shop_summary"

	shopSummaryKey     = "summary"
	shopStorageTimeout = 3 * time.Second
)

// storedPaymentOrder 是写入 Storage 的充值订单快照。
type storedPaymentOrder struct {
	OrderID       string    `json:"order_id"`
	UserID        string    `json:"user_id"`
	ProductID     string    `json:"product_id"`
	ProductName   string    `json:"product_name"`
	Diamonds      int64     `json:"diamonds"`
	BonusDiamonds int64     `json:"bonus_diamonds"`
	AmountFen     int64     `json:"amount_fen"`
	Status        string    `json:"status"`
	TransactionID string    `json:"transaction_id,omitempty"`
	PaidAt        int64     `json:"paid_at,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
}

// storedItemOrder 是写入 Storage 的道具购买记录。
type storedItemOrder struct {
	OrderID       string    `json:"order_id"`
	UserID        string    `json:"user_id"`
	ProductID     string    `json:"product_id"`
	ProductName   string    `json:"product_name"`
	Quantity      int32     `json:"quantity"`
	UnitDiamonds  int64     `json:"unit_diamonds"`
	TotalDiamonds int64     `json:"total_diamonds"`
	BalanceAfter  int64     `json:"balance_after"`
	CreatedAt     time.Time `json:"created_at"`
}

// storedShopSummary 是写入 Storage 的用户充值消费汇总。
type storedShopSummary struct {
	Diamonds       int64     `json:"diamonds"`
	TotalRecharged int64     `json:"total_recharged"`
	TotalSpent     int64     `json:"total_spent"`
	RechargeOrders int64     `json:"recharge_orders"`
	ItemOrders     int64     `json:"item_orders"`
	LastActivityAt int64     `json:"last_activity_at,omitempty"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// mirrorPaymentOrder 把充值订单写入 Nakama Storage，key 使用订单号，重复写入幂等覆盖。
func (s *Shop) mirrorPaymentOrder(ctx context.Context, order *database.PaymentOrder) {
	if order == nil || order.UserID == "" || order.OutTradeNo == "" {
		return
	}
	stored := storedPaymentOrder{
		OrderID:       order.OutTradeNo,
		UserID:        order.UserID,
		ProductID:     order.ProductID,
		ProductName:   order.ProductName,
		Diamonds:      order.Diamonds,
		BonusDiamonds: order.BonusDiamonds,
		AmountFen:     order.AmountFen,
		Status:        order.Status,
		TransactionID: order.TransactionID,
		CreatedAt:     order.CreatedAt,
	}
	if !order.PaidAt.IsZero() {
		stored.PaidAt = order.PaidAt.Unix()
	}
	s.writeShopStorage(ctx, StorageCollectionPaymentOrders, order.OutTradeNo, order.UserID, stored, "payment order")
}

// mirrorPaymentOrderByID 按订单号回读并镜像订单，用于支付回调后写入最终状态。
func (s *Shop) mirrorPaymentOrderByID(ctx context.Context, userID, orderID string) {
	if s.nk == nil || userID == "" || orderID == "" {
		return
	}
	order, err := s.store.GetPaymentOrder(ctx, orderID, userID)
	if err != nil {
		s.warn("mirror payment order %s: load order failed: %v", orderID, err)
		return
	}
	s.mirrorPaymentOrder(ctx, order)
}

// mirrorItemOrder 把道具购买记录写入 Nakama Storage，key 使用订单号。
func (s *Shop) mirrorItemOrder(ctx context.Context, userID string, purchase *database.ItemPurchase) {
	if purchase == nil || userID == "" || purchase.OrderID == "" {
		return
	}
	stored := storedItemOrder{
		OrderID:       purchase.OrderID,
		UserID:        userID,
		ProductID:     purchase.ProductID,
		ProductName:   purchase.ProductName,
		Quantity:      purchase.Quantity,
		UnitDiamonds:  purchase.UnitDiamonds,
		TotalDiamonds: purchase.TotalDiamonds,
		BalanceAfter:  purchase.BalanceAfter,
		CreatedAt:     s.now(),
	}
	s.writeShopStorage(ctx, StorageCollectionItemOrders, purchase.OrderID, userID, stored, "item order")
}

// mirrorShopSummary 把用户余额与充值消费汇总写入 Nakama Storage，每个用户一个对象。
func (s *Shop) mirrorShopSummary(ctx context.Context, userID, reason string) {
	if s.nk == nil || userID == "" {
		return
	}
	summary, err := s.store.GetShopSummary(ctx, userID)
	if err != nil {
		s.warn("mirror shop summary for %s failed: %v", userID, err)
		return
	}
	stored := storedShopSummary{
		Diamonds:       summary.Diamonds,
		TotalRecharged: summary.TotalRecharged,
		TotalSpent:     summary.TotalSpent,
		RechargeOrders: summary.RechargeOrders,
		ItemOrders:     summary.ItemOrders,
		UpdatedAt:      s.now(),
	}
	if !summary.LastActivityAt.IsZero() {
		stored.LastActivityAt = summary.LastActivityAt.Unix()
	}
	s.writeShopStorage(ctx, StorageCollectionShopSummary, shopSummaryKey, userID, stored, reason)
}

// writeShopStorage 统一执行 Storage 写入；镜像失败只记录日志，不影响交易主流程。
func (s *Shop) writeShopStorage(ctx context.Context, collection, key, userID string, value interface{}, label string) {
	if s.nk == nil {
		return
	}
	data, err := json.Marshal(value)
	if err != nil {
		s.warn("mirror %s %s: marshal failed: %v", label, key, err)
		return
	}
	callCtx, cancel := context.WithTimeout(ctx, shopStorageTimeout)
	defer cancel()
	if _, err = s.nk.StorageWrite(callCtx, []*runtime.StorageWrite{{
		Collection: collection,
		Key:        key,
		UserID:     userID,
		Value:      string(data),
	}}); err != nil {
		s.warn("mirror %s %s to storage failed: %v", label, key, err)
	}
}
