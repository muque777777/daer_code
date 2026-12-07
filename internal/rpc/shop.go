package rpc

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/apperr"
	"github.com/muque777777/daer_code/pkg/database"
)

func (s *Server) handleWallet(ctx context.Context, userID string, body []byte) (protoMessage, error) {
	var req daerapi.GetWalletRequest
	if err := decode(body, &req); err != nil {
		return nil, err
	}
	wallet, err := s.store.GetWallet(ctx, userID)
	if err != nil {
		return nil, err
	}
	ledger, err := s.store.RecentLedger(ctx, userID, 20)
	if err != nil {
		return nil, err
	}
	resp := &daerapi.GetWalletResponse{Wallet: &daerapi.DiamondWallet{
		Diamonds: wallet.Diamonds, TotalRecharged: wallet.TotalRecharged,
	}}
	for _, entry := range ledger {
		resp.RecentLedger = append(resp.RecentLedger, &daerapi.DiamondLedgerEntry{
			LedgerId: entry.LedgerID, Delta: entry.Delta, BalanceAfter: entry.BalanceAfter,
			Reason: entry.Reason, RefId: entry.RefID, CreatedAt: entry.CreatedAt.Unix(),
		})
	}
	return resp, nil
}

func (s *Server) handleShopProducts(ctx context.Context, userID string, body []byte) (protoMessage, error) {
	var req daerapi.ListShopProductsRequest
	if err := decode(body, &req); err != nil {
		return nil, err
	}
	items, err := s.store.ListShopProducts(ctx, req.GetKind())
	if err != nil {
		return nil, err
	}
	resp := &daerapi.ListShopProductsResponse{}
	for _, item := range items {
		resp.Products = append(resp.Products, &daerapi.ShopProduct{
			ProductId: item.ProductID, Kind: item.Kind, Name: item.Name,
			Description: item.Description, Diamonds: item.Diamonds,
			BonusDiamonds: item.BonusDiamonds, PriceFen: item.PriceFen,
			IconUrl: item.IconURL, SortOrder: item.SortOrder,
		})
	}
	return resp, nil
}

func (s *Server) handleInventory(ctx context.Context, userID string, body []byte) (protoMessage, error) {
	var req daerapi.ListInventoryRequest
	if err := decode(body, &req); err != nil {
		return nil, err
	}
	items, err := s.store.ListInventory(ctx, userID)
	if err != nil {
		return nil, err
	}
	resp := &daerapi.ListInventoryResponse{}
	for _, item := range items {
		resp.Items = append(resp.Items, &daerapi.InventoryItem{
			ProductId: item.ProductID, Name: item.Name, Description: item.Description,
			IconUrl: item.IconURL, Quantity: item.Quantity,
		})
	}
	return resp, nil
}

func (s *Server) handlePurchaseItem(ctx context.Context, userID string, body []byte) (protoMessage, error) {
	var req daerapi.PurchaseItemRequest
	if err := decode(body, &req); err != nil {
		return nil, err
	}
	if req.GetProductId() == "" {
		return nil, apperr.New(apperr.CodeInvalidArgument, "product_id is required")
	}
	quantity := req.GetQuantity()
	if quantity <= 0 {
		quantity = 1
	}
	if quantity > 99 {
		return nil, apperr.New(apperr.CodeInvalidArgument, "quantity must be 1-99")
	}
	clientOrderID := req.GetClientOrderId()
	if clientOrderID == "" {
		clientOrderID = newOrderID("P")
	}
	purchase, _, err := s.store.PurchaseItem(ctx, userID, newOrderID("P"), clientOrderID, req.GetProductId(), quantity)
	if err != nil {
		return nil, shopError(err)
	}
	return &daerapi.PurchaseItemResponse{
		OrderId: purchase.OrderID, ProductId: purchase.ProductID, ProductName: purchase.ProductName,
		Quantity: purchase.Quantity, UnitDiamonds: purchase.UnitDiamonds,
		TotalDiamonds: purchase.TotalDiamonds, BalanceAfter: purchase.BalanceAfter,
	}, nil
}

func (s *Server) handleRechargeCreate(ctx context.Context, userID string, body []byte) (protoMessage, error) {
	var req daerapi.CreateRechargeOrderRequest
	if err := decode(body, &req); err != nil {
		return nil, err
	}
	if req.GetProductId() == "" {
		return nil, apperr.New(apperr.CodeInvalidArgument, "product_id is required")
	}
	clientOrderID := req.GetClientOrderId()
	if len(clientOrderID) > 64 {
		return nil, apperr.New(apperr.CodeInvalidArgument, "client_order_id must be at most 64 bytes")
	}
	// 幂等：相同客户端键的重复提交直接返回首次订单，不会重复入账。
	if clientOrderID != "" {
		if existing, err := s.store.PaymentOrderByClientID(ctx, userID, clientOrderID); err == nil {
			return &daerapi.CreateRechargeOrderResponse{
				OrderId: existing.OutTradeNo, Status: existing.Status, Diamonds: existing.Diamonds,
				BonusDiamonds: existing.BonusDiamonds, AmountFen: existing.AmountFen, Mock: true,
			}, nil
		} else if !errors.Is(err, database.ErrOrderNotFound) {
			return nil, err
		}
	}
	product, err := s.store.GetShopProduct(ctx, req.GetProductId())
	if err != nil {
		return nil, shopError(err)
	}
	if product.Kind != "recharge" || product.PriceFen <= 0 {
		return nil, apperr.New(apperr.CodeInvalidArgument, "product is not a recharge product")
	}
	if !s.payMock {
		return nil, apperr.New(apperr.CodePaymentConfigMissing,
			"wechat pay is not configured; set WECHAT_PAY_MOCK=1 for local testing")
	}

	orderID := newOrderID("D")
	order := database.PaymentOrder{
		OutTradeNo: orderID, UserID: userID, ProductID: product.ProductID,
		ProductName: product.Name, Diamonds: product.Diamonds,
		BonusDiamonds: product.BonusDiamonds, AmountFen: product.PriceFen,
		ClientOrderID: clientOrderID,
	}
	if err = s.store.CreatePaymentOrder(ctx, order); err != nil {
		return nil, err
	}
	status, _, err := s.store.SettlePaymentOrder(ctx, orderID, "mock-"+orderID, product.PriceFen)
	if err != nil {
		return nil, shopError(err)
	}
	return &daerapi.CreateRechargeOrderResponse{
		OrderId: orderID, Status: status, Diamonds: product.Diamonds,
		BonusDiamonds: product.BonusDiamonds, AmountFen: product.PriceFen, Mock: true,
	}, nil
}

func (s *Server) handleRechargeGet(ctx context.Context, userID string, body []byte) (protoMessage, error) {
	var req daerapi.GetRechargeOrderRequest
	if err := decode(body, &req); err != nil {
		return nil, err
	}
	if req.GetOrderId() == "" {
		return nil, apperr.New(apperr.CodeInvalidArgument, "order_id is required")
	}
	order, err := s.store.GetPaymentOrder(ctx, req.GetOrderId(), userID)
	if err != nil {
		return nil, shopError(err)
	}
	return &daerapi.GetRechargeOrderResponse{Order: rechargeOrderProto(*order)}, nil
}

func (s *Server) handleRechargeList(ctx context.Context, userID string, body []byte) (protoMessage, error) {
	var req daerapi.ListRechargeOrdersRequest
	if err := decode(body, &req); err != nil {
		return nil, err
	}
	orders, next, err := s.store.ListPaymentOrders(ctx, userID, int(req.GetLimit()), req.GetCursor())
	if err != nil {
		if errors.Is(err, database.ErrInvalidCursor) {
			return nil, apperr.New(apperr.CodeInvalidArgument, "invalid cursor")
		}
		return nil, err
	}
	resp := &daerapi.ListRechargeOrdersResponse{NextCursor: next}
	for _, order := range orders {
		resp.Orders = append(resp.Orders, rechargeOrderProto(order))
	}
	return resp, nil
}

func rechargeOrderProto(order database.PaymentOrder) *daerapi.RechargeOrder {
	out := &daerapi.RechargeOrder{
		OrderId: order.OutTradeNo, ProductId: order.ProductID, ProductName: order.ProductName,
		Status: order.Status, Diamonds: order.Diamonds, BonusDiamonds: order.BonusDiamonds,
		AmountFen: order.AmountFen, CreatedAt: order.CreatedAt.Unix(),
	}
	if !order.PaidAt.IsZero() {
		out.PaidAt = order.PaidAt.Unix()
	}
	return out
}

func shopError(err error) error {
	switch {
	case errors.Is(err, database.ErrShopNotFound):
		return apperr.New(apperr.CodeShopProductNotFound, "shop product not found")
	case errors.Is(err, database.ErrOrderNotFound):
		return apperr.New(apperr.CodeShopOrderNotFound, "recharge order not found")
	case errors.Is(err, database.ErrOrderState):
		return apperr.New(apperr.CodePaymentOrderState, "order state does not allow this action")
	case errors.Is(err, database.ErrAmountMismatch):
		return apperr.New(apperr.CodePaymentUnavailable, "payment amount mismatch")
	case errors.Is(err, database.ErrInsufficientDiamonds):
		return apperr.New(apperr.CodeShopInsufficientDiamonds, "insufficient diamonds")
	default:
		return err
	}
}

func newOrderID(prefix string) string {
	var suffix [6]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return fmt.Sprintf("%s%d", prefix, time.Now().UnixNano())
	}
	return prefix + time.Now().Format("20060102150405") + hex.EncodeToString(suffix[:])
}
