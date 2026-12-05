package service

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"

	"github.com/muque777777/daer_code/internal/apperr"
	"github.com/muque777777/daer_code/pkg/database"
)

type fakeShopLogger struct {
	runtime.Logger
}

func (l *fakeShopLogger) Info(string, ...interface{})  {}
func (l *fakeShopLogger) Warn(string, ...interface{})  {}
func (l *fakeShopLogger) Error(string, ...interface{}) {}

type fakeShopStore struct {
	product    *database.ShopProduct
	productErr error
	created    []database.PaymentOrder
	createErr  error
	settled    []settledCall
	settleErr  error
	failed     []string
	prepay     [][2]string
	wallet     *database.Wallet
	ledger     []database.LedgerEntry
	summary    *database.ShopSummary
	summaryErr error
	orders     []database.PaymentOrder
	nextCursor string
	listErr    error

	inventory     []database.InventoryItem
	inventoryErr  error
	purchase      *database.ItemPurchase
	purchaseErr   error
	purchaseCalls []purchaseCall
	replayed      bool
}

type purchaseCall struct {
	orderID       string
	clientOrderID string
	productID     string
	quantity      int32
}

type settledCall struct {
	orderNo       string
	transactionID string
	amountFen     int64
}

func (s *fakeShopStore) ListShopProducts(context.Context, string) ([]database.ShopProduct, error) {
	if s.product == nil {
		return nil, nil
	}
	return []database.ShopProduct{*s.product}, nil
}

func (s *fakeShopStore) GetShopProduct(context.Context, string) (*database.ShopProduct, error) {
	if s.productErr != nil {
		return nil, s.productErr
	}
	if s.product == nil {
		return nil, database.ErrShopNotFound
	}
	return s.product, nil
}

func (s *fakeShopStore) GetWallet(context.Context, string) (*database.Wallet, error) {
	return s.wallet, nil
}

func (s *fakeShopStore) GetShopSummary(context.Context, string) (*database.ShopSummary, error) {
	if s.summaryErr != nil {
		return nil, s.summaryErr
	}
	if s.summary == nil {
		return &database.ShopSummary{}, nil
	}
	return s.summary, nil
}

func (s *fakeShopStore) RecentLedger(context.Context, string, int) ([]database.LedgerEntry, error) {
	return s.ledger, nil
}

func (s *fakeShopStore) CreatePaymentOrder(_ context.Context, order database.PaymentOrder) error {
	if s.createErr != nil {
		return s.createErr
	}
	s.created = append(s.created, order)
	return nil
}

func (s *fakeShopStore) SetPaymentOrderPrepayID(_ context.Context, outTradeNo, prepayID string) error {
	s.prepay = append(s.prepay, [2]string{outTradeNo, prepayID})
	return nil
}

func (s *fakeShopStore) MarkPaymentOrderFailed(_ context.Context, outTradeNo string) error {
	s.failed = append(s.failed, outTradeNo)
	return nil
}

func (s *fakeShopStore) GetPaymentOrder(context.Context, string, string) (*database.PaymentOrder, error) {
	return nil, database.ErrOrderNotFound
}

func (s *fakeShopStore) ListPaymentOrders(context.Context, string, int, string) ([]database.PaymentOrder, string, error) {
	return s.orders, s.nextCursor, s.listErr
}

func (s *fakeShopStore) SettlePaymentOrder(_ context.Context, outTradeNo, transactionID string, amountFen int64) (string, bool, error) {
	if s.settleErr != nil {
		return "", false, s.settleErr
	}
	s.settled = append(s.settled, settledCall{orderNo: outTradeNo, transactionID: transactionID, amountFen: amountFen})
	return "user-1", false, nil
}

func (s *fakeShopStore) ListInventory(context.Context, string) ([]database.InventoryItem, error) {
	return s.inventory, s.inventoryErr
}

func (s *fakeShopStore) PurchaseItem(_ context.Context, _ string, orderID, clientOrderID, productID string, quantity int32) (*database.ItemPurchase, bool, error) {
	if s.purchaseErr != nil {
		return nil, false, s.purchaseErr
	}
	s.purchaseCalls = append(s.purchaseCalls, purchaseCall{
		orderID: orderID, clientOrderID: clientOrderID, productID: productID, quantity: quantity,
	})
	return s.purchase, !s.replayed, nil
}

func rechargeProduct() *database.ShopProduct {
	return &database.ShopProduct{
		ProductID:     "diamond_60",
		Kind:          "recharge",
		Name:          "60 钻石",
		Diamonds:      60,
		BonusDiamonds: 0,
		PriceFen:      600,
	}
}

func newTestShop(store ShopStore, mock bool) *Shop {
	return &Shop{
		store:  store,
		logger: &fakeShopLogger{},
		mock:   mock,
		now:    func() time.Time { return time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC) },
	}
}

func assertShopCode(t *testing.T, err error, code string) {
	t.Helper()
	var appErr *apperr.Error
	if !errors.As(err, &appErr) {
		t.Fatalf("err = %v, 期望 *apperr.Error", err)
	}
	if appErr.Code != code {
		t.Fatalf("code = %s, 期望 %s（err=%v）", appErr.Code, code, err)
	}
}

func TestShopCreateRechargeMockSettlesImmediately(t *testing.T) {
	store := &fakeShopStore{product: rechargeProduct()}
	shop := newTestShop(store, true)

	result, err := shop.CreateRecharge(context.Background(), "u1", "diamond_60")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Status != database.PaymentStatusPaid || !result.Mock {
		t.Fatalf("unexpected result: %+v", result)
	}
	if result.OrderID == "" || len(store.created) != 1 {
		t.Fatalf("订单未创建: %+v", store.created)
	}
	if len(store.settled) != 1 || store.settled[0].amountFen != 600 {
		t.Fatalf("unexpected settle calls: %+v", store.settled)
	}
	if store.settled[0].transactionID != mockTransactionPrefix+result.OrderID {
		t.Fatalf("unexpected mock transaction id: %s", store.settled[0].transactionID)
	}
}

func TestShopCreateRechargeProductNotFound(t *testing.T) {
	store := &fakeShopStore{productErr: database.ErrShopNotFound}
	shop := newTestShop(store, true)

	_, err := shop.CreateRecharge(context.Background(), "u1", "missing")
	assertShopCode(t, err, apperr.CodeShopProductNotFound)
}

func TestShopCreateRechargePaymentNotConfigured(t *testing.T) {
	store := &fakeShopStore{product: rechargeProduct()}
	shop := newTestShop(store, false)

	_, err := shop.CreateRecharge(context.Background(), "u1", "diamond_60")
	assertShopCode(t, err, apperr.CodePaymentConfigMissing)
	if len(store.failed) != 1 {
		t.Fatalf("订单应标记 failed: %+v", store.failed)
	}
}

func TestShopCreateRechargeRateLimited(t *testing.T) {
	store := &fakeShopStore{product: rechargeProduct()}
	shop := newTestShop(store, true)

	for i := 0; i < shopOrderRateLimit; i++ {
		if _, err := shop.CreateRecharge(context.Background(), "u1", "diamond_60"); err != nil {
			t.Fatalf("第 %d 次充值失败: %v", i+1, err)
		}
	}
	_, err := shop.CreateRecharge(context.Background(), "u1", "diamond_60")
	assertShopCode(t, err, apperr.CodeRateLimited)
}

func TestShopCreateRechargeRejectsItemProduct(t *testing.T) {
	product := rechargeProduct()
	product.Kind = "item"
	store := &fakeShopStore{product: product}
	shop := newTestShop(store, true)

	_, err := shop.CreateRecharge(context.Background(), "u1", "diamond_60")
	assertShopCode(t, err, apperr.CodeShopProductNotFound)
}

func TestShopListProductsRejectsUnknownKind(t *testing.T) {
	shop := newTestShop(&fakeShopStore{}, true)
	_, err := shop.ListProducts(context.Background(), "unknown")
	assertShopCode(t, err, apperr.CodeInvalidArgument)
}

func TestShopPurchaseItemSuccess(t *testing.T) {
	store := &fakeShopStore{
		purchase: &database.ItemPurchase{
			OrderID:       "I20261204120000abcd1234",
			ProductID:     "item_rename_card",
			ProductName:   "改名卡",
			Quantity:      2,
			UnitDiamonds:  50,
			TotalDiamonds: 100,
			BalanceAfter:  60,
		},
	}
	shop := newTestShop(store, true)

	result, err := shop.PurchaseItem(context.Background(), "u1", " item_rename_card ", 2, "client-1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.OrderID == "" || result.TotalDiamonds != 100 || result.BalanceAfter != 60 {
		t.Fatalf("unexpected result: %+v", result)
	}
	if len(store.purchaseCalls) != 1 || store.purchaseCalls[0].productID != "item_rename_card" ||
		store.purchaseCalls[0].quantity != 2 || store.purchaseCalls[0].clientOrderID != "client-1" {
		t.Fatalf("unexpected purchase calls: %+v", store.purchaseCalls)
	}
	if len(store.purchaseCalls[0].orderID) < 2 || store.purchaseCalls[0].orderID[0] != 'I' {
		t.Fatalf("道具订单号格式异常: %s", store.purchaseCalls[0].orderID)
	}
}

func TestShopPurchaseItemDefaultsQuantity(t *testing.T) {
	store := &fakeShopStore{purchase: &database.ItemPurchase{OrderID: "I1", ProductID: "item_rename_card", Quantity: 1}}
	shop := newTestShop(store, true)

	if _, err := shop.PurchaseItem(context.Background(), "u1", "item_rename_card", 0, ""); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(store.purchaseCalls) != 1 || store.purchaseCalls[0].quantity != 1 {
		t.Fatalf("数量 0 应默认为 1: %+v", store.purchaseCalls)
	}
}

func TestShopPurchaseItemInsufficientDiamonds(t *testing.T) {
	store := &fakeShopStore{purchaseErr: database.ErrInsufficientDiamonds}
	shop := newTestShop(store, true)

	_, err := shop.PurchaseItem(context.Background(), "u1", "item_rename_card", 1, "")
	assertShopCode(t, err, apperr.CodeShopInsufficientDiamonds)
}

func TestShopPurchaseItemProductNotFound(t *testing.T) {
	store := &fakeShopStore{purchaseErr: database.ErrShopNotFound}
	shop := newTestShop(store, true)

	_, err := shop.PurchaseItem(context.Background(), "u1", "missing", 1, "")
	assertShopCode(t, err, apperr.CodeShopProductNotFound)
}

func TestShopPurchaseItemRejectsInvalidQuantity(t *testing.T) {
	shop := newTestShop(&fakeShopStore{}, true)
	_, err := shop.PurchaseItem(context.Background(), "u1", "item_rename_card", 100, "")
	assertShopCode(t, err, apperr.CodeInvalidArgument)

	_, err = shop.PurchaseItem(context.Background(), "u1", " ", 1, "")
	assertShopCode(t, err, apperr.CodeInvalidArgument)

	_, err = shop.PurchaseItem(context.Background(), "u1", "item_rename_card", 1, strings.Repeat("x", 65))
	assertShopCode(t, err, apperr.CodeInvalidArgument)
}

func TestShopPurchaseItemReplaySkipsMirror(t *testing.T) {
	store := &fakeShopStore{
		replayed: true,
		purchase: &database.ItemPurchase{
			OrderID: "I-original", ProductID: "item_rename_card", ProductName: "改名卡",
			Quantity: 1, UnitDiamonds: 50, TotalDiamonds: 50, BalanceAfter: 10,
		},
	}
	shop := newTestShop(store, true)

	result, err := shop.PurchaseItem(context.Background(), "u1", "item_rename_card", 1, "client-2")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.OrderID != "I-original" || result.TotalDiamonds != 50 {
		t.Fatalf("重复提交应返回首次订单: %+v", result)
	}
	if len(store.purchaseCalls) != 1 || store.purchaseCalls[0].clientOrderID != "client-2" {
		t.Fatalf("幂等键未传给数据层: %+v", store.purchaseCalls)
	}
}

func TestShopListInventory(t *testing.T) {
	store := &fakeShopStore{inventory: []database.InventoryItem{
		{ProductID: "item_rename_card", Name: "改名卡", Quantity: 2},
	}}
	shop := newTestShop(store, true)

	items, err := shop.ListInventory(context.Background(), "u1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(items) != 1 || items[0].Quantity != 2 {
		t.Fatalf("unexpected items: %+v", items)
	}
}
