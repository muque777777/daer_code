package rpc

import (
	"context"
	"database/sql"

	"github.com/heroiclabs/nakama-common/runtime"

	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/apperr"
	"github.com/muque777777/daer_code/internal/codec"
	"github.com/muque777777/daer_code/pkg/database"
)

// getWallet 查询当前用户钻石余额与最近流水。
func (h *Handlers) getWallet(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
	userID, err := callerID(ctx)
	if err != nil {
		return "", err
	}
	req := &daerapi.GetWalletRequest{}
	if err = codec.Decode(payload, req); err != nil {
		return "", apperr.Errorf(apperr.CodeInvalidArgument, "%v", err)
	}

	wallet, ledger, err := h.shop.Wallet(ctx, userID)
	if err != nil {
		return "", err
	}

	resp := &daerapi.GetWalletResponse{
		Wallet: &daerapi.DiamondWallet{
			Diamonds:       wallet.Diamonds,
			TotalRecharged: wallet.TotalRecharged,
		},
	}
	for _, entry := range ledger {
		resp.RecentLedger = append(resp.RecentLedger, &daerapi.DiamondLedgerEntry{
			LedgerId:     entry.LedgerID,
			Delta:        entry.Delta,
			BalanceAfter: entry.BalanceAfter,
			Reason:       entry.Reason,
			RefId:        entry.RefID,
			CreatedAt:    entry.CreatedAt.Unix(),
		})
	}
	return codec.Encode(resp)
}

// listProducts 查询上架商品。
func (h *Handlers) listProducts(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
	if _, err := callerID(ctx); err != nil {
		return "", err
	}
	req := &daerapi.ListShopProductsRequest{}
	if err := codec.Decode(payload, req); err != nil {
		return "", apperr.Errorf(apperr.CodeInvalidArgument, "%v", err)
	}

	products, err := h.shop.ListProducts(ctx, req.GetKind())
	if err != nil {
		return "", err
	}

	resp := &daerapi.ListShopProductsResponse{}
	for _, p := range products {
		resp.Products = append(resp.Products, &daerapi.ShopProduct{
			ProductId:     p.ProductID,
			Kind:          p.Kind,
			Name:          p.Name,
			Description:   p.Description,
			Diamonds:      p.Diamonds,
			BonusDiamonds: p.BonusDiamonds,
			PriceFen:      p.PriceFen,
			IconUrl:       p.IconURL,
			SortOrder:     p.SortOrder,
		})
	}
	return codec.Encode(resp)
}

// createRecharge 创建充值订单并返回小程序支付参数。
func (h *Handlers) createRecharge(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
	userID, err := callerID(ctx)
	if err != nil {
		return "", err
	}
	req := &daerapi.CreateRechargeOrderRequest{}
	if err = codec.Decode(payload, req); err != nil {
		return "", apperr.Errorf(apperr.CodeInvalidArgument, "%v", err)
	}

	result, err := h.shop.CreateRecharge(ctx, userID, req.GetProductId())
	if err != nil {
		return "", err
	}

	resp := &daerapi.CreateRechargeOrderResponse{
		OrderId:       result.OrderID,
		Status:        result.Status,
		Diamonds:      result.Diamonds,
		BonusDiamonds: result.BonusDiamonds,
		AmountFen:     result.AmountFen,
		Mock:          result.Mock,
	}
	if result.PayParams != nil {
		resp.PayParams = &daerapi.PayParams{
			TimeStamp: result.PayParams.TimeStamp,
			NonceStr:  result.PayParams.NonceStr,
			Package:   result.PayParams.Package,
			SignType:  result.PayParams.SignType,
			PaySign:   result.PayParams.PaySign,
		}
	}
	return codec.Encode(resp)
}

// getRecharge 查询单笔充值订单。
func (h *Handlers) getRecharge(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
	userID, err := callerID(ctx)
	if err != nil {
		return "", err
	}
	req := &daerapi.GetRechargeOrderRequest{}
	if err = codec.Decode(payload, req); err != nil {
		return "", apperr.Errorf(apperr.CodeInvalidArgument, "%v", err)
	}

	order, err := h.shop.GetRecharge(ctx, userID, req.GetOrderId())
	if err != nil {
		return "", err
	}
	return codec.Encode(&daerapi.GetRechargeOrderResponse{Order: rechargeOrderProto(order)})
}

// listRecharges 分页查询充值订单。
func (h *Handlers) listRecharges(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
	userID, err := callerID(ctx)
	if err != nil {
		return "", err
	}
	req := &daerapi.ListRechargeOrdersRequest{}
	if err = codec.Decode(payload, req); err != nil {
		return "", apperr.Errorf(apperr.CodeInvalidArgument, "%v", err)
	}

	orders, next, err := h.shop.ListRecharges(ctx, userID, int(req.GetLimit()), req.GetCursor())
	if err != nil {
		return "", err
	}

	resp := &daerapi.ListRechargeOrdersResponse{NextCursor: next}
	for i := range orders {
		resp.Orders = append(resp.Orders, rechargeOrderProto(&orders[i]))
	}
	return codec.Encode(resp)
}

func rechargeOrderProto(o *database.PaymentOrder) *daerapi.RechargeOrder {
	if o == nil {
		return nil
	}
	var paidAt int64
	if !o.PaidAt.IsZero() {
		paidAt = o.PaidAt.Unix()
	}
	return &daerapi.RechargeOrder{
		OrderId:       o.OutTradeNo,
		ProductId:     o.ProductID,
		ProductName:   o.ProductName,
		Status:        o.Status,
		Diamonds:      o.Diamonds,
		BonusDiamonds: o.BonusDiamonds,
		AmountFen:     o.AmountFen,
		CreatedAt:     o.CreatedAt.Unix(),
		PaidAt:        paidAt,
	}
}

// listInventory 查询当前用户的道具背包。
func (h *Handlers) listInventory(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
	userID, err := callerID(ctx)
	if err != nil {
		return "", err
	}
	req := &daerapi.ListInventoryRequest{}
	if err = codec.Decode(payload, req); err != nil {
		return "", apperr.Errorf(apperr.CodeInvalidArgument, "%v", err)
	}

	items, err := h.shop.ListInventory(ctx, userID)
	if err != nil {
		return "", err
	}

	resp := &daerapi.ListInventoryResponse{}
	for _, item := range items {
		resp.Items = append(resp.Items, &daerapi.InventoryItem{
			ProductId:   item.ProductID,
			Name:        item.Name,
			Description: item.Description,
			IconUrl:     item.IconURL,
			Quantity:    item.Quantity,
		})
	}
	return codec.Encode(resp)
}

// purchaseItem 使用钻石购买道具。
func (h *Handlers) purchaseItem(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
	userID, err := callerID(ctx)
	if err != nil {
		return "", err
	}
	req := &daerapi.PurchaseItemRequest{}
	if err = codec.Decode(payload, req); err != nil {
		return "", apperr.Errorf(apperr.CodeInvalidArgument, "%v", err)
	}

	result, err := h.shop.PurchaseItem(ctx, userID, req.GetProductId(), req.GetQuantity(), req.GetClientOrderId())
	if err != nil {
		return "", err
	}

	return codec.Encode(&daerapi.PurchaseItemResponse{
		OrderId:       result.OrderID,
		ProductId:     result.ProductID,
		ProductName:   result.ProductName,
		Quantity:      result.Quantity,
		UnitDiamonds:  result.UnitDiamonds,
		TotalDiamonds: result.TotalDiamonds,
		BalanceAfter:  result.BalanceAfter,
	})
}
