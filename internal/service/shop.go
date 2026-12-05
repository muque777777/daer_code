package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"

	"github.com/muque777777/daer_code/internal/apperr"
	"github.com/muque777777/daer_code/internal/payment"
	"github.com/muque777777/daer_code/pkg/database"
	"github.com/muque777777/daer_code/pkg/model"
)

const (
	shopKindRecharge = "recharge"
	shopKindItem     = "item"

	shopOrderRateLimit  = 10
	shopOrderRateWindow = time.Minute

	// itemMaxQuantity 是单次购买道具的数量上限，避免误操作与数值溢出。
	itemMaxQuantity = 99

	// mockTransactionPrefix 标记本地 mock 支付的交易号，便于对数时排除。
	mockTransactionPrefix = "MOCK-"
)

// ShopStore 抽象商城数据访问，便于单元测试替换。
type ShopStore interface {
	ListShopProducts(ctx context.Context, kind string) ([]database.ShopProduct, error)
	GetShopProduct(ctx context.Context, productID string) (*database.ShopProduct, error)
	GetWallet(ctx context.Context, userID string) (*database.Wallet, error)
	GetShopSummary(ctx context.Context, userID string) (*database.ShopSummary, error)
	RecentLedger(ctx context.Context, userID string, limit int) ([]database.LedgerEntry, error)
	CreatePaymentOrder(ctx context.Context, order database.PaymentOrder) error
	SetPaymentOrderPrepayID(ctx context.Context, outTradeNo, prepayID string) error
	MarkPaymentOrderFailed(ctx context.Context, outTradeNo string) error
	GetPaymentOrder(ctx context.Context, outTradeNo, userID string) (*database.PaymentOrder, error)
	ListPaymentOrders(ctx context.Context, userID string, limit int, cursor string) ([]database.PaymentOrder, string, error)
	SettlePaymentOrder(ctx context.Context, outTradeNo, transactionID string, amountFen int64) (string, bool, error)
	ListInventory(ctx context.Context, userID string) ([]database.InventoryItem, error)
	PurchaseItem(ctx context.Context, userID, orderID, clientOrderID, productID string, quantity int32) (*database.ItemPurchase, bool, error)
}

// Shop 提供钻石钱包、充值档位与微信支付能力。
type Shop struct {
	store   ShopStore
	nk      runtime.NakamaModule
	logger  runtime.Logger
	pay     *payment.Client
	mock    bool
	limiter shopRateLimiter
	now     func() time.Time
}

// NewShop 构造商城服务；pay 为 nil 表示微信支付未配置，mock 为 true 时充值直接入账。
func NewShop(store ShopStore, nk runtime.NakamaModule, logger runtime.Logger, pay *payment.Client, mock bool) *Shop {
	return &Shop{store: store, nk: nk, logger: logger, pay: pay, mock: mock, now: time.Now}
}

// RechargeResult 是创建充值订单的结果。
type RechargeResult struct {
	OrderID       string
	Status        string
	Diamonds      int64
	BonusDiamonds int64
	AmountFen     int64
	Mock          bool
	PayParams     *payment.PayParams
}

// ItemPurchaseResult 是道具购买的结果。
type ItemPurchaseResult struct {
	OrderID       string
	ProductID     string
	ProductName   string
	Quantity      int32
	UnitDiamonds  int64
	TotalDiamonds int64
	BalanceAfter  int64
}

// Wallet 查询钻石余额与最近流水。
func (s *Shop) Wallet(ctx context.Context, userID string) (*database.Wallet, []database.LedgerEntry, error) {
	wallet, err := s.store.GetWallet(ctx, userID)
	if err != nil {
		return nil, nil, apperr.Errorf(apperr.CodeInternal, "load wallet: %v", err)
	}
	ledger, err := s.store.RecentLedger(ctx, userID, 20)
	if err != nil {
		return nil, nil, apperr.Errorf(apperr.CodeInternal, "load diamond ledger: %v", err)
	}
	// 打开钱包时顺带校准控制台镜像，覆盖镜像上线前已有的余额。
	s.mirrorWallet(ctx, userID, "wallet_view", "")
	return wallet, ledger, nil
}

// ListProducts 查询上架商品。
func (s *Shop) ListProducts(ctx context.Context, kind string) ([]database.ShopProduct, error) {
	kind = strings.TrimSpace(kind)
	if kind != "" && kind != shopKindRecharge && kind != shopKindItem {
		return nil, apperr.New(apperr.CodeInvalidArgument, "kind must be recharge or item")
	}
	products, err := s.store.ListShopProducts(ctx, kind)
	if err != nil {
		return nil, apperr.Errorf(apperr.CodeInternal, "list shop products: %v", err)
	}
	return products, nil
}

// CreateRecharge 创建充值订单并返回小程序支付参数。
func (s *Shop) CreateRecharge(ctx context.Context, userID, productID string) (*RechargeResult, error) {
	productID = strings.TrimSpace(productID)
	if productID == "" {
		return nil, apperr.New(apperr.CodeInvalidArgument, "product_id is required")
	}
	if !s.limiter.allow(userID, s.now()) {
		return nil, apperr.New(apperr.CodeRateLimited, "too many recharge orders, please retry later")
	}

	product, err := s.store.GetShopProduct(ctx, productID)
	if errors.Is(err, database.ErrShopNotFound) {
		return nil, apperr.New(apperr.CodeShopProductNotFound, "recharge product not found")
	}
	if err != nil {
		return nil, apperr.Errorf(apperr.CodeInternal, "load shop product: %v", err)
	}
	if product.Kind != shopKindRecharge || product.PriceFen <= 0 || product.Diamonds <= 0 {
		return nil, apperr.New(apperr.CodeShopProductNotFound, "recharge product not found")
	}

	orderNo := newOrderNo(s.now())
	order := database.PaymentOrder{
		OutTradeNo:    orderNo,
		UserID:        userID,
		ProductID:     product.ProductID,
		ProductName:   product.Name,
		Diamonds:      product.Diamonds,
		BonusDiamonds: product.BonusDiamonds,
		AmountFen:     product.PriceFen,
		Status:        database.PaymentStatusCreated,
		CreatedAt:     s.now(),
	}
	if err = s.store.CreatePaymentOrder(ctx, order); err != nil {
		return nil, apperr.Errorf(apperr.CodeInternal, "create payment order: %v", err)
	}
	s.mirrorPaymentOrder(ctx, &order)

	result := &RechargeResult{
		OrderID:       orderNo,
		Diamonds:      product.Diamonds,
		BonusDiamonds: product.BonusDiamonds,
		AmountFen:     product.PriceFen,
		Status:        database.PaymentStatusCreated,
	}

	if s.mock {
		txn := mockTransactionPrefix + orderNo
		if _, _, settleErr := s.store.SettlePaymentOrder(ctx, orderNo,
			txn, product.PriceFen); settleErr != nil {
			s.markFailed(ctx, &order)
			return nil, apperr.Errorf(apperr.CodeInternal, "mock settle order: %v", settleErr)
		}
		order.Status = database.PaymentStatusPaid
		order.TransactionID = txn
		order.PaidAt = s.now()
		s.mirrorPaymentOrder(ctx, &order)
		s.mirrorWallet(ctx, userID, "recharge", orderNo)
		s.mirrorShopSummary(ctx, userID, "recharge")
		result.Status = database.PaymentStatusPaid
		result.Mock = true
		return result, nil
	}

	if s.pay == nil || !s.pay.Configured() {
		s.markFailed(ctx, &order)
		return nil, apperr.New(apperr.CodePaymentConfigMissing, "wechat pay is not configured")
	}

	openID, err := s.wechatOpenID(ctx, userID)
	if err != nil {
		s.markFailed(ctx, &order)
		return nil, apperr.Errorf(apperr.CodeInternal, "load wechat session: %v", err)
	}
	if openID == "" {
		s.markFailed(ctx, &order)
		return nil, apperr.New(apperr.CodePaymentOpenIDMissing, "wechat openid is missing, please login with wechat first")
	}

	jsapi, err := s.pay.CreateJSAPI(ctx, payment.JSAPIOrder{
		Description: product.Name,
		OutTradeNo:  orderNo,
		AmountFen:   product.PriceFen,
		OpenID:      openID,
	})
	if err != nil {
		s.logger.Error("create wechat pay order %s failed: %v", orderNo, err)
		s.markFailed(ctx, &order)
		return nil, apperr.New(apperr.CodePaymentUnavailable, "wechat pay is temporarily unavailable")
	}
	if err = s.store.SetPaymentOrderPrepayID(ctx, orderNo, jsapi.PrepayID); err != nil {
		s.logger.Warn("save prepay_id for order %s failed: %v", orderNo, err)
	} else {
		order.PrepayID = jsapi.PrepayID
		s.mirrorPaymentOrder(ctx, &order)
	}
	result.PayParams = &jsapi.Params
	return result, nil
}

// GetRecharge 查询单笔充值订单。
func (s *Shop) GetRecharge(ctx context.Context, userID, orderID string) (*database.PaymentOrder, error) {
	orderID = strings.TrimSpace(orderID)
	if orderID == "" {
		return nil, apperr.New(apperr.CodeInvalidArgument, "order_id is required")
	}
	order, err := s.store.GetPaymentOrder(ctx, orderID, userID)
	if errors.Is(err, database.ErrOrderNotFound) {
		return nil, apperr.New(apperr.CodeShopOrderNotFound, "recharge order not found")
	}
	if err != nil {
		return nil, apperr.Errorf(apperr.CodeInternal, "load recharge order: %v", err)
	}
	// 回调可能丢失：客户端轮询订单时主动查单补偿，失败不影响正常查询。
	if err = s.reconcileRecharge(ctx, order); err != nil {
		s.warn("query wechat pay order %s failed: %v", order.OutTradeNo, err)
	} else if order.Status == database.PaymentStatusPaid {
		if fresh, loadErr := s.store.GetPaymentOrder(ctx, orderID, userID); loadErr == nil {
			order = fresh
		}
	}
	return order, nil
}

// reconcileRecharge 在订单未支付时调用微信查单接口补偿丢失的回调。
// 只在订单为 created/failed 且未启用 mock 时触发；查单失败由调用方记录日志。
func (s *Shop) reconcileRecharge(ctx context.Context, order *database.PaymentOrder) error {
	if s.mock || s.pay == nil || !s.pay.Configured() {
		return nil
	}
	if order.Status != database.PaymentStatusCreated && order.Status != database.PaymentStatusFailed {
		return nil
	}
	query, err := s.pay.QueryOrder(ctx, order.OutTradeNo)
	if err != nil {
		return err
	}
	if query.TradeState != "SUCCESS" {
		return nil
	}
	if query.AmountFen != order.AmountFen {
		return errors.New("wechat pay query amount mismatch")
	}
	userID, alreadyPaid, err := s.store.SettlePaymentOrder(ctx, order.OutTradeNo, query.TransactionID, query.AmountFen)
	if err != nil {
		return err
	}
	order.Status = database.PaymentStatusPaid
	order.TransactionID = query.TransactionID
	if !alreadyPaid {
		s.mirrorPaymentOrderByID(ctx, userID, order.OutTradeNo)
		s.mirrorWallet(ctx, userID, "recharge", order.OutTradeNo)
		s.mirrorShopSummary(ctx, userID, "recharge")
		s.logger.Info("wechat pay order %s settled by query compensation", order.OutTradeNo)
	}
	return nil
}

// ListRecharges 分页查询充值订单。
func (s *Shop) ListRecharges(ctx context.Context, userID string, limit int, cursor string) ([]database.PaymentOrder, string, error) {
	orders, next, err := s.store.ListPaymentOrders(ctx, userID, limit, cursor)
	if errors.Is(err, database.ErrInvalidCursor) {
		return nil, "", apperr.New(apperr.CodeInvalidArgument, "invalid cursor")
	}
	if err != nil {
		return nil, "", apperr.Errorf(apperr.CodeInternal, "list recharge orders: %v", err)
	}
	return orders, next, nil
}

// ListInventory 查询用户道具背包。
func (s *Shop) ListInventory(ctx context.Context, userID string) ([]database.InventoryItem, error) {
	items, err := s.store.ListInventory(ctx, userID)
	if err != nil {
		return nil, apperr.Errorf(apperr.CodeInternal, "list inventory: %v", err)
	}
	return items, nil
}

// PurchaseItem 使用钻石购买道具：clientOrderID 为客户端幂等键，重复提交返回首次结果。
func (s *Shop) PurchaseItem(ctx context.Context, userID, productID string, quantity int32, clientOrderID string) (*ItemPurchaseResult, error) {
	productID = strings.TrimSpace(productID)
	clientOrderID = strings.TrimSpace(clientOrderID)
	if productID == "" {
		return nil, apperr.New(apperr.CodeInvalidArgument, "product_id is required")
	}
	if len(clientOrderID) > 64 {
		return nil, apperr.New(apperr.CodeInvalidArgument, "client_order_id must be at most 64 bytes")
	}
	if quantity == 0 {
		quantity = 1
	}
	if quantity < 1 || quantity > itemMaxQuantity {
		return nil, apperr.New(apperr.CodeInvalidArgument, "quantity must be between 1 and 99")
	}
	if !s.limiter.allow(userID, s.now()) {
		return nil, apperr.New(apperr.CodeRateLimited, "too many shop orders, please retry later")
	}

	purchase, created, err := s.store.PurchaseItem(ctx, userID, s.newItemOrderNo(), clientOrderID, productID, quantity)
	if errors.Is(err, database.ErrShopNotFound) {
		return nil, apperr.New(apperr.CodeShopProductNotFound, "item product not found")
	}
	if errors.Is(err, database.ErrInsufficientDiamonds) {
		return nil, apperr.New(apperr.CodeShopInsufficientDiamonds, "insufficient diamonds")
	}
	if err != nil {
		return nil, apperr.Errorf(apperr.CodeInternal, "purchase item: %v", err)
	}
	if created {
		s.mirrorItemOrder(ctx, userID, purchase)
		s.mirrorWallet(ctx, userID, "purchase", purchase.OrderID)
		s.mirrorShopSummary(ctx, userID, "purchase")
	}

	return &ItemPurchaseResult{
		OrderID:       purchase.OrderID,
		ProductID:     purchase.ProductID,
		ProductName:   purchase.ProductName,
		Quantity:      purchase.Quantity,
		UnitDiamonds:  purchase.UnitDiamonds,
		TotalDiamonds: purchase.TotalDiamonds,
		BalanceAfter:  purchase.BalanceAfter,
	}, nil
}

// HandleNotify 处理微信支付回调：验签、解密并幂等入账。
func (s *Shop) HandleNotify(ctx context.Context, headers http.Header, body []byte) error {
	if s.pay == nil || !s.pay.Configured() {
		return payment.ErrConfigMissing
	}
	notify, err := s.pay.ParseNotify(ctx, headers, body)
	if err != nil {
		s.logError("wechat pay notify rejected: %v", err)
		return err
	}

	userID, alreadyPaid, err := s.store.SettlePaymentOrder(ctx, notify.OutTradeNo, notify.TransactionID, notify.AmountFen)
	if err != nil {
		s.logError("settle payment order %s failed: %v", notify.OutTradeNo, err)
		switch {
		case errors.Is(err, database.ErrOrderNotFound):
			return apperr.New(apperr.CodeShopOrderNotFound, "payment order not found")
		case errors.Is(err, database.ErrAmountMismatch):
			return apperr.Errorf(apperr.CodePaymentOrderState, "%v", err)
		case errors.Is(err, database.ErrOrderState):
			return apperr.Errorf(apperr.CodePaymentOrderState, "%v", err)
		default:
			return apperr.Errorf(apperr.CodeInternal, "settle payment order: %v", err)
		}
	}
	if alreadyPaid {
		s.logger.Info("duplicate wechat pay notify for order %s ignored", notify.OutTradeNo)
	} else {
		s.mirrorPaymentOrderByID(ctx, userID, notify.OutTradeNo)
		s.mirrorWallet(ctx, userID, "recharge", notify.OutTradeNo)
		s.mirrorShopSummary(ctx, userID, "recharge")
		s.logger.Info("wechat pay order %s settled, amount_fen=%d", notify.OutTradeNo, notify.AmountFen)
	}
	return nil
}

func (s *Shop) logError(format string, args ...interface{}) {
	if s.logger != nil {
		s.logger.Error(format, args...)
	}
}

func (s *Shop) markFailed(ctx context.Context, order *database.PaymentOrder) {
	if err := s.store.MarkPaymentOrderFailed(ctx, order.OutTradeNo); err != nil {
		s.warn("mark payment order %s failed: %v", order.OutTradeNo, err)
		return
	}
	order.Status = database.PaymentStatusFailed
	s.mirrorPaymentOrder(ctx, order)
}

// wechatOpenID 从登录时写入的私有存储读取 openid。
func (s *Shop) wechatOpenID(ctx context.Context, userID string) (string, error) {
	if s.nk == nil {
		return "", nil
	}
	objects, err := s.nk.StorageRead(ctx, []*runtime.StorageRead{{
		Collection: storageCollectionWechat,
		Key:        storageKeyWechatSession,
		UserID:     userID,
	}})
	if err != nil {
		return "", err
	}
	if len(objects) == 0 || objects[0].Value == "" {
		return "", nil
	}
	var session model.WechatSession
	if err = json.Unmarshal([]byte(objects[0].Value), &session); err != nil {
		return "", err
	}
	return session.OpenID, nil
}

// newOrderNo 生成 6-32 位的商户订单号：D + 秒级时间 + 8 位随机十六进制。
func newOrderNo(now time.Time) string {
	buf := make([]byte, 4)
	_, _ = rand.Read(buf)
	return "D" + now.Format("20060102150405") + hex.EncodeToString(buf)
}

// newItemOrderNo 生成道具订单号：I + 秒级时间 + 8 位随机十六进制。
func (s *Shop) newItemOrderNo() string {
	buf := make([]byte, 4)
	_, _ = rand.Read(buf)
	return "I" + s.now().Format("20060102150405") + hex.EncodeToString(buf)
}

// shopRateLimiter 按用户限制创建充值订单的频率。
type shopRateLimiter struct {
	mu     sync.Mutex
	window map[string]shopRateEntry
}

type shopRateEntry struct {
	start time.Time
	count int
}

func (l *shopRateLimiter) allow(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.window == nil {
		l.window = make(map[string]shopRateEntry)
	}
	entry, ok := l.window[key]
	if !ok || now.Sub(entry.start) >= shopOrderRateWindow {
		entry = shopRateEntry{start: now}
	}
	entry.count++
	l.window[key] = entry
	if len(l.window) > 4096 {
		for k, value := range l.window {
			if now.Sub(value.start) >= shopOrderRateWindow {
				delete(l.window, k)
			}
		}
	}
	return entry.count <= shopOrderRateLimit
}
