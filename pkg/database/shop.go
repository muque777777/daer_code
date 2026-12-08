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

// shopSchemaMigration 是商城相关表结构与默认充值档位。
// 道具购买复用预留的 daer_item_orders / daer_user_items。
var shopSchemaMigration = migration{version: 3, statements: []string{
	`CREATE TABLE IF NOT EXISTS daer_wallets (
		user_id BIGINT PRIMARY KEY,
		diamonds BIGINT NOT NULL DEFAULT 0 CHECK (diamonds >= 0),
		total_recharged BIGINT NOT NULL DEFAULT 0,
		updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
	)`,
	`CREATE TABLE IF NOT EXISTS daer_diamond_ledger (
		ledger_id BIGSERIAL PRIMARY KEY,
		user_id BIGINT NOT NULL,
		delta BIGINT NOT NULL,
		balance_after BIGINT NOT NULL,
		reason TEXT NOT NULL,
		ref_id TEXT NOT NULL DEFAULT '',
		created_at TIMESTAMPTZ NOT NULL DEFAULT now()
	)`,
	`CREATE UNIQUE INDEX IF NOT EXISTS uq_daer_diamond_ledger_ref
		ON daer_diamond_ledger (reason, ref_id) WHERE ref_id <> ''`,
	`CREATE INDEX IF NOT EXISTS idx_daer_diamond_ledger_user
		ON daer_diamond_ledger (user_id, created_at DESC, ledger_id DESC)`,
	`CREATE TABLE IF NOT EXISTS daer_shop_products (
		product_id TEXT PRIMARY KEY,
		kind TEXT NOT NULL,
		name TEXT NOT NULL,
		description TEXT NOT NULL DEFAULT '',
		diamonds BIGINT NOT NULL DEFAULT 0,
		bonus_diamonds BIGINT NOT NULL DEFAULT 0,
		price_fen INTEGER NOT NULL DEFAULT 0,
		icon_url TEXT NOT NULL DEFAULT '',
		sort_order INTEGER NOT NULL DEFAULT 0,
		active BOOLEAN NOT NULL DEFAULT TRUE,
		created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
		updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
	)`,
	`CREATE TABLE IF NOT EXISTS daer_payment_orders (
		out_trade_no TEXT PRIMARY KEY,
		user_id BIGINT NOT NULL,
		product_id TEXT NOT NULL,
		product_name TEXT NOT NULL DEFAULT '',
		diamonds BIGINT NOT NULL,
		bonus_diamonds BIGINT NOT NULL DEFAULT 0,
		amount_fen INTEGER NOT NULL,
		status TEXT NOT NULL,
		prepay_id TEXT NOT NULL DEFAULT '',
		transaction_id TEXT NOT NULL DEFAULT '',
		paid_at TIMESTAMPTZ,
		created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
		updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
	)`,
	`CREATE INDEX IF NOT EXISTS idx_daer_payment_orders_user
		ON daer_payment_orders (user_id, created_at DESC, out_trade_no DESC)`,
	`CREATE UNIQUE INDEX IF NOT EXISTS uq_daer_payment_orders_txn
		ON daer_payment_orders (transaction_id) WHERE transaction_id <> ''`,
	// 道具购买预留表，一期不开放购买接口。
	`CREATE TABLE IF NOT EXISTS daer_item_orders (
		order_id TEXT PRIMARY KEY,
		user_id BIGINT NOT NULL,
		product_id TEXT NOT NULL,
		diamonds BIGINT NOT NULL,
		quantity INTEGER NOT NULL DEFAULT 1,
		status TEXT NOT NULL,
		created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
		updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
	)`,
	`CREATE INDEX IF NOT EXISTS idx_daer_item_orders_user
		ON daer_item_orders (user_id, created_at DESC)`,
	`CREATE TABLE IF NOT EXISTS daer_user_items (
		user_id BIGINT NOT NULL,
		product_id TEXT NOT NULL,
		quantity INTEGER NOT NULL DEFAULT 0,
		updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
		PRIMARY KEY (user_id, product_id)
	)`,
	// 默认充值档位，运营可直接改库调整价格/上下架。
	`INSERT INTO daer_shop_products (
		product_id, kind, name, description, diamonds, bonus_diamonds, price_fen, sort_order, active
	) VALUES
		('diamond_60', 'recharge', '60 钻石', '基础充值', 60, 0, 600, 10, TRUE),
		('diamond_300', 'recharge', '300 钻石', '赠送 30 钻石', 300, 30, 3000, 20, TRUE),
		('diamond_680', 'recharge', '680 钻石', '赠送 68 钻石', 680, 68, 6800, 30, TRUE),
		('diamond_1280', 'recharge', '1280 钻石', '赠送 128 钻石', 1280, 128, 12800, 40, TRUE),
		('diamond_3280', 'recharge', '3280 钻石', '赠送 328 钻石', 3280, 328, 32800, 50, TRUE),
		('diamond_6480', 'recharge', '6480 钻石', '赠送 648 钻石', 6480, 648, 64800, 60, TRUE)
	ON CONFLICT (product_id) DO NOTHING`,
}}

// shopItemSeedMigration 上架默认道具商品；diamonds 为钻石单价。
var shopItemSeedMigration = migration{version: 4, statements: []string{
	`INSERT INTO daer_shop_products (
		product_id, kind, name, description, diamonds, bonus_diamonds, price_fen, sort_order, active
	) VALUES
		('item_rename_card', 'item', '改名卡', '修改一次昵称', 50, 0, 0, 110, TRUE),
		('item_lucky_charm', 'item', '幸运符', '个人主页展示的幸运装饰', 80, 0, 0, 120, TRUE),
		('item_avatar_frame', 'item', '头像框', '个人主页展示专属头像框', 120, 0, 0, 130, TRUE),
		('item_gold_table', 'item', '金桌体验卡', '解锁金色牌桌皮肤（体验）', 200, 0, 0, 140, TRUE)
	ON CONFLICT (product_id) DO NOTHING`,
}}

// shopItemIdempotencyMigration 为道具订单增加客户端幂等键，避免重试重复扣钻。
var shopItemIdempotencyMigration = migration{version: 6, statements: []string{
	`ALTER TABLE daer_item_orders ADD COLUMN IF NOT EXISTS client_order_id TEXT NOT NULL DEFAULT ''`,
	`CREATE UNIQUE INDEX IF NOT EXISTS uq_daer_item_orders_client
		ON daer_item_orders (user_id, client_order_id) WHERE client_order_id <> ''`,
}}

// paymentOrderIdempotencyMigration 为充值订单增加客户端幂等键，避免重试重复入账。
var paymentOrderIdempotencyMigration = migration{version: 11, statements: []string{
	`ALTER TABLE daer_payment_orders ADD COLUMN IF NOT EXISTS client_order_id TEXT NOT NULL DEFAULT ''`,
	`CREATE UNIQUE INDEX IF NOT EXISTS uq_daer_payment_orders_client
		ON daer_payment_orders (user_id, client_order_id) WHERE client_order_id <> ''`,
}}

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
	query := `SELECT ` + shopProductColumns + ` FROM daer_shop_products WHERE active = TRUE`
	args := []interface{}{}
	if kind != "" {
		args = append(args, kind)
		query += fmt.Sprintf(` AND kind = $%d`, len(args))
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
		FROM daer_shop_products WHERE product_id = $1 AND active = TRUE`, productID)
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
		FROM daer_wallets WHERE user_id = $1`, userID).Scan(&w.Diamonds, &w.TotalRecharged)
	if errors.Is(err, sql.ErrNoRows) {
		return &Wallet{}, nil
	}
	if err != nil {
		return nil, err
	}
	return &w, nil
}

// GetShopSummary 汇总用户余额、累计充值、累计消费与订单数量。
func (s *Store) GetShopSummary(ctx context.Context, userID string) (*ShopSummary, error) {
	var summary ShopSummary
	var lastActivity sql.NullTime
	err := s.db.QueryRowContext(ctx, `SELECT
		COALESCE((SELECT diamonds FROM daer_wallets WHERE user_id = $1), 0),
		COALESCE((SELECT total_recharged FROM daer_wallets WHERE user_id = $1), 0),
		COALESCE((SELECT SUM(diamonds * quantity) FROM daer_item_orders
			WHERE user_id = $1 AND status = $2), 0),
		(SELECT COUNT(*) FROM daer_payment_orders WHERE user_id = $1),
		(SELECT COUNT(*) FROM daer_item_orders WHERE user_id = $1),
		GREATEST(
			(SELECT MAX(created_at) FROM daer_payment_orders WHERE user_id = $1),
			(SELECT MAX(created_at) FROM daer_item_orders WHERE user_id = $1)
		)`, userID, ItemStatusCompleted).Scan(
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
		FROM daer_diamond_ledger WHERE user_id = $1
		ORDER BY created_at DESC, ledger_id DESC LIMIT $2`, userID, limit)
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
	) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,now(),now())`,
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
		WHERE user_id = $1 AND client_order_id = $2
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
		SET prepay_id = $2, updated_at = now() WHERE out_trade_no = $1`, outTradeNo, prepayID)
	return err
}

// MarkPaymentOrderFailed 把创建阶段失败的订单标记为 failed。
func (s *Store) MarkPaymentOrderFailed(ctx context.Context, outTradeNo string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE daer_payment_orders
		SET status = $2, updated_at = now()
		WHERE out_trade_no = $1 AND status = $3`,
		outTradeNo, PaymentStatusFailed, PaymentStatusCreated)
	return err
}

// GetPaymentOrder 查询订单，必须属于当前用户。
func (s *Store) GetPaymentOrder(ctx context.Context, outTradeNo, userID string) (*PaymentOrder, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+paymentOrderColumns+`
		FROM daer_payment_orders WHERE out_trade_no = $1 AND user_id = $2`, outTradeNo, userID)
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

	query := `SELECT ` + paymentOrderColumns + ` FROM daer_payment_orders WHERE user_id = $1`
	args := []interface{}{userID}
	if cursor != "" {
		createdAt, orderID, ok := decodeCursor(cursor)
		if !ok {
			return nil, "", ErrInvalidCursor
		}
		args = append(args, createdAt, orderID)
		query += fmt.Sprintf(` AND (created_at, out_trade_no) < ($%d, $%d)`, len(args)-1, len(args))
	}
	args = append(args, limit+1)
	query += fmt.Sprintf(` ORDER BY created_at DESC, out_trade_no DESC LIMIT $%d`, len(args))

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
		FROM daer_payment_orders WHERE out_trade_no = $1 FOR UPDATE`, outTradeNo).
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
		SET status = $2, transaction_id = $3, paid_at = now(), updated_at = now()
		WHERE out_trade_no = $1`,
		outTradeNo, PaymentStatusPaid, transactionID); err != nil {
		return userID, false, err
	}

	total := diamonds + bonus
	var balance int64
	if err = tx.QueryRowContext(ctx, `INSERT INTO daer_wallets (user_id, diamonds, total_recharged, updated_at)
		VALUES ($1, $2, $2, now())
		ON CONFLICT (user_id) DO UPDATE SET
			diamonds = daer_wallets.diamonds + EXCLUDED.diamonds,
			total_recharged = daer_wallets.total_recharged + EXCLUDED.total_recharged,
			updated_at = now()
		RETURNING diamonds`, userID, total).Scan(&balance); err != nil {
		return userID, false, err
	}

	if _, err = tx.ExecContext(ctx, `INSERT INTO daer_diamond_ledger
		(user_id, delta, balance_after, reason, ref_id)
		VALUES ($1, $2, $3, 'recharge', $4)
		ON CONFLICT (reason, ref_id) WHERE ref_id <> '' DO NOTHING`,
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
		WHERE i.user_id = $1 AND i.quantity > 0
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
		FROM daer_shop_products WHERE product_id = $1 AND active = TRUE FOR SHARE`, productID)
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
		WHERE user_id = $1 FOR UPDATE`, userID).Scan(&balance)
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
		SET diamonds = $2, updated_at = now() WHERE user_id = $1`, userID, balance); err != nil {
		return nil, false, err
	}

	if _, err = tx.ExecContext(ctx, `INSERT INTO daer_diamond_ledger
		(user_id, delta, balance_after, reason, ref_id)
		VALUES ($1, $2, $3, 'purchase', $4)`,
		userID, -total, balance, orderID); err != nil {
		return nil, false, err
	}

	result, err := tx.ExecContext(ctx, `INSERT INTO daer_item_orders (
		order_id, user_id, product_id, diamonds, quantity, status, client_order_id, created_at, updated_at
	) VALUES ($1, $2, $3, $4, $5, $6, $7, now(), now())
	ON CONFLICT (user_id, client_order_id) WHERE client_order_id <> '' DO NOTHING`,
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
		VALUES ($1, $2, $3, now())
		ON CONFLICT (user_id, product_id) DO UPDATE SET
			quantity = daer_user_items.quantity + EXCLUDED.quantity,
			updated_at = now()`, userID, product.ProductID, quantity); err != nil {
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
		WHERE o.user_id = $1 AND o.client_order_id = $2 AND o.status = $3`,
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
