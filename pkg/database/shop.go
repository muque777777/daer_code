package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// 商城与充值相关的哨兵错误。
var (
	// ErrShopNotFound 表示商品不存在或已下架。
	ErrShopNotFound = errors.New("shop product not found")
	// ErrOrderNotFound 表示充值订单不存在或不属于当前用户。
	ErrOrderNotFound = errors.New("payment order not found")
	// ErrOrderState 表示订单状态不允许当前操作（如已关闭订单收到支付成功回调）。
	ErrOrderState = errors.New("payment order state conflict")
	// ErrAmountMismatch 表示回调金额与订单金额不一致。
	ErrAmountMismatch = errors.New("payment amount mismatch")
	// ErrInsufficientDiamonds 表示钻石余额不足以购买道具。
	ErrInsufficientDiamonds = errors.New("insufficient diamonds")
)

// 道具订单状态：钻石购买即时完成。
const ItemStatusCompleted = "completed"

// ShopProduct 是商城商品；充值档位 kind 为 recharge，道具预留 item。
type ShopProduct struct {
	ProductID     string
	Kind          string
	Name          string
	Description   string
	Diamonds      int64
	BonusDiamonds int64
	PriceFen      int64
	IconURL       string
	SortOrder     int32
}

// Wallet 是钻石钱包。
type Wallet struct {
	Diamonds       int64
	TotalRecharged int64
}

// ShopSummary 是用户充值消费汇总，供运营后台查询。
type ShopSummary struct {
	Diamonds       int64
	TotalRecharged int64
	TotalSpent     int64
	RechargeOrders int64
	ItemOrders     int64
	LastActivityAt time.Time
}

// LedgerEntry 是一条钻石流水。
type LedgerEntry struct {
	LedgerID     int64
	Delta        int64
	BalanceAfter int64
	Reason       string
	RefID        string
	CreatedAt    time.Time
}

// PaymentOrder 是一条充值订单。
type PaymentOrder struct {
	OutTradeNo    string
	UserID        string
	ProductID     string
	ProductName   string
	Diamonds      int64
	BonusDiamonds int64
	AmountFen     int64
	Status        string
	PrepayID      string
	TransactionID string
	ClientOrderID string
	PaidAt        time.Time
	CreatedAt     time.Time
}

// 订单状态常量。
const (
	PaymentStatusCreated  = "created"
	PaymentStatusPaid     = "paid"
	PaymentStatusClosed   = "closed"
	PaymentStatusFailed   = "failed"
	PaymentStatusRefunded = "refunded"
)

// InventoryItem 是用户背包中的一个道具。
type InventoryItem struct {
	ProductID   string
	Name        string
	Description string
	IconURL     string
	Quantity    int64
}

// ItemPurchase 是一次道具购买的结果。
type ItemPurchase struct {
	OrderID       string
	ProductID     string
	ProductName   string
	Quantity      int32
	UnitDiamonds  int64
	TotalDiamonds int64
	BalanceAfter  int64
}

const shopProductColumns = `product_id, kind, name, description, diamonds, bonus_diamonds,
	price_fen, icon_url, sort_order`

const paymentOrderColumns = `out_trade_no, user_id, product_id, product_name, diamonds,
	bonus_diamonds, amount_fen, status, prepay_id, transaction_id, client_order_id, paid_at, created_at`

// ListShopProducts 查询上架商品；kind 为空时返回全部。
func (s *Store) ListShopProducts(ctx context.Context, kind string) ([]ShopProduct, error) {
	query := `SELECT ` + shopProductColumns + ` FROM daer_shop_products WHERE active = 1`
	args := []interface{}{}
	if kind != "" {
		args = append(args, kind)
		query += ` AND kind = ?`
	}
	query += ` ORDER BY sort_order, product_id`

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var products []ShopProduct
	for rows.Next() {
		p, err := scanShopProduct(rows)
		if err != nil {
			return nil, err
		}
		products = append(products, p)
	}
	return products, rows.Err()
}

// GetShopProduct 查询单个上架商品。
func (s *Store) GetShopProduct(ctx context.Context, productID string) (*ShopProduct, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+shopProductColumns+`
		FROM daer_shop_products WHERE product_id = ? AND active = 1`, productID)
	p, err := scanShopProduct(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrShopNotFound
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

type rowScanner interface {
	Scan(dest ...interface{}) error
}

func scanShopProduct(row rowScanner) (ShopProduct, error) {
	var p ShopProduct
	err := row.Scan(&p.ProductID, &p.Kind, &p.Name, &p.Description, &p.Diamonds,
		&p.BonusDiamonds, &p.PriceFen, &p.IconURL, &p.SortOrder)
	return p, err
}

// GetWallet 查询钻石钱包；从未充值时返回零余额。
func (s *Store) GetWallet(ctx context.Context, userID string) (*Wallet, error) {
	var w Wallet
	err := s.db.QueryRowContext(ctx, `SELECT diamonds, total_recharged
		FROM daer_wallets WHERE user_id = ?`, userID).Scan(&w.Diamonds, &w.TotalRecharged)
	if errors.Is(err, sql.ErrNoRows) {
		return &Wallet{}, nil
	}
	if err != nil {
		return nil, err
	}
	return &w, nil
}

// GetShopSummary 汇总用户余额、累计充值、累计消费与订单数量。
// MySQL 的 GREATEST 遇 NULL 返回 NULL，这里用 COALESCE + NULLIF 保持“无记录即 NULL”的语义。
func (s *Store) GetShopSummary(ctx context.Context, userID string) (*ShopSummary, error) {
	var summary ShopSummary
	var lastActivity sql.NullTime
	err := s.db.QueryRowContext(ctx, `SELECT
		COALESCE((SELECT diamonds FROM daer_wallets WHERE user_id = ?), 0),
		COALESCE((SELECT total_recharged FROM daer_wallets WHERE user_id = ?), 0),
		COALESCE((SELECT SUM(diamonds * quantity) FROM daer_item_orders
			WHERE user_id = ? AND status = ?), 0),
		(SELECT COUNT(*) FROM daer_payment_orders WHERE user_id = ?),
		(SELECT COUNT(*) FROM daer_item_orders WHERE user_id = ?),
		NULLIF(GREATEST(
			COALESCE((SELECT MAX(created_at) FROM daer_payment_orders WHERE user_id = ?), '1970-01-01 00:00:00'),
			COALESCE((SELECT MAX(created_at) FROM daer_item_orders WHERE user_id = ?), '1970-01-01 00:00:00')
		), '1970-01-01 00:00:00')`,
		userID, userID, userID, ItemStatusCompleted, userID, userID, userID, userID).Scan(
		&summary.Diamonds, &summary.TotalRecharged, &summary.TotalSpent,
		&summary.RechargeOrders, &summary.ItemOrders, &lastActivity)
	if err != nil {
		return nil, err
	}
	if lastActivity.Valid {
		summary.LastActivityAt = lastActivity.Time
	}
	return &summary, nil
}

// RecentLedger 查询最近流水。
func (s *Store) RecentLedger(ctx context.Context, userID string, limit int) ([]LedgerEntry, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx, `SELECT ledger_id, delta, balance_after, reason, ref_id, created_at
		FROM daer_diamond_ledger WHERE user_id = ?
		ORDER BY created_at DESC, ledger_id DESC LIMIT ?`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var entries []LedgerEntry
	for rows.Next() {
		var e LedgerEntry
		if err = rows.Scan(&e.LedgerID, &e.Delta, &e.BalanceAfter, &e.Reason, &e.RefID, &e.CreatedAt); err != nil {
			return nil, err
		}
		entries = append(entries, e)
	}
	return entries, rows.Err()
}

// CreatePaymentOrder 创建待支付订单。
func (s *Store) CreatePaymentOrder(ctx context.Context, o PaymentOrder) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO daer_payment_orders (
		out_trade_no, user_id, product_id, product_name, diamonds, bonus_diamonds,
		amount_fen, status, client_order_id, created_at, updated_at
	) VALUES (?,?,?,?,?,?,?,?,?,UTC_TIMESTAMP(6),UTC_TIMESTAMP(6))`,
		o.OutTradeNo, o.UserID, o.ProductID, o.ProductName, o.Diamonds, o.BonusDiamonds,
		o.AmountFen, PaymentStatusCreated, o.ClientOrderID)
	return err
}

// PaymentOrderByClientID 按客户端幂等键查询该用户最近的充值订单，未命中返回 ErrOrderNotFound。
func (s *Store) PaymentOrderByClientID(ctx context.Context, userID, clientOrderID string) (*PaymentOrder, error) {
	if clientOrderID == "" {
		return nil, ErrOrderNotFound
	}
	row := s.db.QueryRowContext(ctx, `SELECT `+paymentOrderColumns+`
		FROM daer_payment_orders
		WHERE user_id = ? AND client_order_id = ?
		ORDER BY created_at DESC LIMIT 1`, userID, clientOrderID)
	o, err := scanPaymentOrder(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrOrderNotFound
	}
	if err != nil {
		return nil, err
	}
	return &o, nil
}

// SetPaymentOrderPrepayID 记录微信预支付 ID。
func (s *Store) SetPaymentOrderPrepayID(ctx context.Context, outTradeNo, prepayID string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE daer_payment_orders
		SET prepay_id = ?, updated_at = UTC_TIMESTAMP(6) WHERE out_trade_no = ?`, prepayID, outTradeNo)
	return err
}

// MarkPaymentOrderFailed 把创建阶段失败的订单标记为 failed。
func (s *Store) MarkPaymentOrderFailed(ctx context.Context, outTradeNo string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE daer_payment_orders
		SET status = ?, updated_at = UTC_TIMESTAMP(6)
		WHERE out_trade_no = ? AND status = ?`,
		PaymentStatusFailed, outTradeNo, PaymentStatusCreated)
	return err
}

// GetPaymentOrder 查询订单，必须属于当前用户。
func (s *Store) GetPaymentOrder(ctx context.Context, outTradeNo, userID string) (*PaymentOrder, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+paymentOrderColumns+`
		FROM daer_payment_orders WHERE out_trade_no = ? AND user_id = ?`, outTradeNo, userID)
	o, err := scanPaymentOrder(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrOrderNotFound
	}
	if err != nil {
		return nil, err
	}
	return &o, nil
}

// ListPaymentOrders 按创建时间倒序分页查询用户充值订单。
func (s *Store) ListPaymentOrders(ctx context.Context, userID string, limit int, cursor string) ([]PaymentOrder, string, error) {
	if limit <= 0 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}

	query := `SELECT ` + paymentOrderColumns + ` FROM daer_payment_orders WHERE user_id = ?`
	args := []interface{}{userID}
	if cursor != "" {
		createdAt, orderID, ok := decodeCursor(cursor)
		if !ok {
			return nil, "", ErrInvalidCursor
		}
		args = append(args, createdAt, orderID)
		query += ` AND (created_at, out_trade_no) < (?, ?)`
	}
	args = append(args, limit+1)
	query += ` ORDER BY created_at DESC, out_trade_no DESC LIMIT ?`

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()

	var orders []PaymentOrder
	for rows.Next() {
		o, err := scanPaymentOrder(rows)
		if err != nil {
			return nil, "", err
		}
		orders = append(orders, o)
	}
	if err = rows.Err(); err != nil {
		return nil, "", err
	}

	var nextCursor string
	if len(orders) > limit {
		orders = orders[:limit]
		last := orders[len(orders)-1]
		nextCursor = encodeCursor(last.CreatedAt, last.OutTradeNo)
	}
	return orders, nextCursor, nil
}

func scanPaymentOrder(row rowScanner) (PaymentOrder, error) {
	var o PaymentOrder
	var paidAt sql.NullTime
	err := row.Scan(&o.OutTradeNo, &o.UserID, &o.ProductID, &o.ProductName, &o.Diamonds,
		&o.BonusDiamonds, &o.AmountFen, &o.Status, &o.PrepayID, &o.TransactionID, &o.ClientOrderID,
		&paidAt, &o.CreatedAt)
	if paidAt.Valid {
		o.PaidAt = paidAt.Time
	}
	return o, err
}

// SettlePaymentOrder 在单个事务内把订单置为已支付、增加钻石余额并写入流水。
// 返回订单所属用户；alreadyPaid 为 true 表示订单此前已支付（重复回调），本次未做任何变更。
func (s *Store) SettlePaymentOrder(ctx context.Context, outTradeNo, transactionID string, amountFen int64) (string, bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", false, err
	}
	defer func() { _ = tx.Rollback() }()

	var userID, status string
	var diamonds, bonus, amount int64
	err = tx.QueryRowContext(ctx, `SELECT user_id, status, diamonds, bonus_diamonds, amount_fen
		FROM daer_payment_orders WHERE out_trade_no = ? FOR UPDATE`, outTradeNo).
		Scan(&userID, &status, &diamonds, &bonus, &amount)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, ErrOrderNotFound
	}
	if err != nil {
		return "", false, err
	}
	if status == PaymentStatusPaid {
		return userID, true, nil
	}
	// failed 通常来自下单阶段的网络错误；若微信侧实际已收款（回调/查单补偿），仍允许入账。
	if status != PaymentStatusCreated && status != PaymentStatusFailed {
		return userID, false, fmt.Errorf("%w: status=%s", ErrOrderState, status)
	}
	if amountFen != amount {
		return userID, false, fmt.Errorf("%w: got=%d want=%d", ErrAmountMismatch, amountFen, amount)
	}

	if _, err = tx.ExecContext(ctx, `UPDATE daer_payment_orders
		SET status = ?, transaction_id = ?, paid_at = UTC_TIMESTAMP(6), updated_at = UTC_TIMESTAMP(6)
		WHERE out_trade_no = ?`,
		PaymentStatusPaid, transactionID, outTradeNo); err != nil {
		return userID, false, err
	}

	total := diamonds + bonus
	if _, err = tx.ExecContext(ctx, `INSERT INTO daer_wallets (user_id, diamonds, total_recharged, updated_at)
		VALUES (?, ?, ?, UTC_TIMESTAMP(6)) AS new
		ON DUPLICATE KEY UPDATE
			diamonds = daer_wallets.diamonds + new.diamonds,
			total_recharged = daer_wallets.total_recharged + new.total_recharged,
			updated_at = UTC_TIMESTAMP(6)`, userID, total, total); err != nil {
		return userID, false, err
	}
	var balance int64
	if err = tx.QueryRowContext(ctx, `SELECT diamonds FROM daer_wallets WHERE user_id = ?`, userID).
		Scan(&balance); err != nil {
		return userID, false, err
	}

	if _, err = tx.ExecContext(ctx, `INSERT INTO daer_diamond_ledger
		(user_id, delta, balance_after, reason, ref_id)
		VALUES (?, ?, ?, 'recharge', ?)
		ON DUPLICATE KEY UPDATE ledger_id = ledger_id`,
		userID, total, balance, outTradeNo); err != nil {
		return userID, false, err
	}

	if err = tx.Commit(); err != nil {
		return userID, false, err
	}
	return userID, false, nil
}

// ListInventory 查询用户背包中持有数量大于 0 的道具。
func (s *Store) ListInventory(ctx context.Context, userID string) ([]InventoryItem, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT i.product_id, p.name, p.description, p.icon_url, i.quantity
		FROM daer_user_items i
		JOIN daer_shop_products p ON p.product_id = i.product_id
		WHERE i.user_id = ? AND i.quantity > 0
		ORDER BY p.sort_order, p.product_id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []InventoryItem
	for rows.Next() {
		var item InventoryItem
		if err = rows.Scan(&item.ProductID, &item.Name, &item.Description, &item.IconURL, &item.Quantity); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

// PurchaseItem 在单个事务内用钻石购买道具：扣减余额、写流水、记录订单并累加背包。
// clientOrderID 是客户端幂等键：相同键重复提交时直接返回首次结果，created 为 false。
func (s *Store) PurchaseItem(ctx context.Context, userID, orderID, clientOrderID, productID string, quantity int32) (*ItemPurchase, bool, error) {
	if clientOrderID != "" {
		existing, lookupErr := s.itemPurchaseByClientID(ctx, userID, clientOrderID)
		if lookupErr == nil {
			return existing, false, nil
		}
		if !errors.Is(lookupErr, ErrOrderNotFound) {
			return nil, false, lookupErr
		}
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = tx.Rollback() }()

	row := tx.QueryRowContext(ctx, `SELECT `+shopProductColumns+`
		FROM daer_shop_products WHERE product_id = ? AND active = 1 FOR SHARE`, productID)
	product, err := scanShopProduct(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, ErrShopNotFound
	}
	if err != nil {
		return nil, false, err
	}
	if product.Kind != "item" || product.Diamonds <= 0 {
		return nil, false, ErrShopNotFound
	}

	total := product.Diamonds * int64(quantity)
	var balance int64
	err = tx.QueryRowContext(ctx, `SELECT diamonds FROM daer_wallets
		WHERE user_id = ? FOR UPDATE`, userID).Scan(&balance)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, ErrInsufficientDiamonds
	}
	if err != nil {
		return nil, false, err
	}
	if balance < total {
		return nil, false, ErrInsufficientDiamonds
	}
	balance -= total

	if _, err = tx.ExecContext(ctx, `UPDATE daer_wallets
		SET diamonds = ?, updated_at = UTC_TIMESTAMP(6) WHERE user_id = ?`, balance, userID); err != nil {
		return nil, false, err
	}

	if _, err = tx.ExecContext(ctx, `INSERT INTO daer_diamond_ledger
		(user_id, delta, balance_after, reason, ref_id)
		VALUES (?, ?, ?, 'purchase', ?)`,
		userID, -total, balance, orderID); err != nil {
		return nil, false, err
	}

	result, err := tx.ExecContext(ctx, `INSERT INTO daer_item_orders (
		order_id, user_id, product_id, diamonds, quantity, status, client_order_id, created_at, updated_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, UTC_TIMESTAMP(6), UTC_TIMESTAMP(6))
	ON DUPLICATE KEY UPDATE order_id = order_id`,
		orderID, userID, product.ProductID, product.Diamonds, quantity, ItemStatusCompleted, clientOrderID)
	if err != nil {
		return nil, false, err
	}
	// 并发重复提交：幂等键冲突说明另一请求已完成扣费，回滚本次并返回既有订单。
	if affected, err := result.RowsAffected(); err == nil && affected == 0 {
		_ = tx.Rollback()
		existing, lookupErr := s.itemPurchaseByClientID(ctx, userID, clientOrderID)
		if lookupErr != nil {
			return nil, false, lookupErr
		}
		return existing, false, nil
	}

	if _, err = tx.ExecContext(ctx, `INSERT INTO daer_user_items (user_id, product_id, quantity, updated_at)
		VALUES (?, ?, ?, UTC_TIMESTAMP(6)) AS new
		ON DUPLICATE KEY UPDATE
			quantity = daer_user_items.quantity + new.quantity,
			updated_at = UTC_TIMESTAMP(6)`, userID, product.ProductID, quantity); err != nil {
		return nil, false, err
	}

	if err = tx.Commit(); err != nil {
		return nil, false, err
	}
	return &ItemPurchase{
		OrderID:       orderID,
		ProductID:     product.ProductID,
		ProductName:   product.Name,
		Quantity:      quantity,
		UnitDiamonds:  product.Diamonds,
		TotalDiamonds: total,
		BalanceAfter:  balance,
	}, true, nil
}

// itemPurchaseByClientID 按客户端幂等键读取已成功的道具订单。
func (s *Store) itemPurchaseByClientID(ctx context.Context, userID, clientOrderID string) (*ItemPurchase, error) {
	if clientOrderID == "" {
		return nil, ErrOrderNotFound
	}
	var purchase ItemPurchase
	err := s.db.QueryRowContext(ctx, `SELECT o.order_id, o.product_id, p.name, o.quantity, o.diamonds,
		o.diamonds * o.quantity, COALESCE(w.diamonds, 0)
		FROM daer_item_orders o
		JOIN daer_shop_products p ON p.product_id = o.product_id
		LEFT JOIN daer_wallets w ON w.user_id = o.user_id
		WHERE o.user_id = ? AND o.client_order_id = ? AND o.status = ?`,
		userID, clientOrderID, ItemStatusCompleted).
		Scan(&purchase.OrderID, &purchase.ProductID, &purchase.ProductName, &purchase.Quantity,
			&purchase.UnitDiamonds, &purchase.TotalDiamonds, &purchase.BalanceAfter)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrOrderNotFound
	}
	if err != nil {
		return nil, err
	}
	return &purchase, nil
}
