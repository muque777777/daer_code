package database

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// RechargeTrendPoint 是充值趋势的一个时间桶。
type RechargeTrendPoint struct {
	Time      time.Time `json:"time"`
	AmountFen int64     `json:"amount_fen"`
	Orders    int64     `json:"orders"`
	Payers    int64     `json:"payers"`
}

// RechargeSummary 是区间充值汇总。
type RechargeSummary struct {
	AmountFen int64 `json:"amount_fen"`
	Orders    int64 `json:"orders"`
	Payers    int64 `json:"payers"`
}

// RechargeOrderFilter 是充值订单查询条件。
type RechargeOrderFilter struct {
	Query    string
	Status   string
	From     time.Time
	To       time.Time
	Page     int
	PageSize int
}

// AdminPaymentOrder 是管理端充值订单行。
type AdminPaymentOrder struct {
	OutTradeNo  string    `json:"out_trade_no"`
	UserID      string    `json:"user_id"`
	Nickname    string    `json:"nickname"`
	ProductName string    `json:"product_name"`
	AmountFen   int64     `json:"amount_fen"`
	Status      string    `json:"status"`
	PaidAt      time.Time `json:"paid_at"`
	CreatedAt   time.Time `json:"created_at"`
}

// ConsumeRow 是一笔钻石消费流水。
type ConsumeRow struct {
	LedgerID     int64     `json:"ledger_id"`
	Delta        int64     `json:"delta"`
	BalanceAfter int64     `json:"balance_after"`
	Reason       string    `json:"reason"`
	RefID        string    `json:"ref_id"`
	ProductName  string    `json:"product_name"`
	CreatedAt    time.Time `json:"created_at"`
}

// UserBillingSummary 是用户钱包与充值消费汇总。
type UserBillingSummary struct {
	Diamonds         int64 `json:"diamonds"`
	TotalRecharged   int64 `json:"total_recharged"`
	TotalSpent       int64 `json:"total_spent"`
	RechargeOrders   int64 `json:"recharge_orders"`
	ConsumptionCount int64 `json:"consumption_count"`
}

// RechargeTrend 按时间桶统计已支付订单的金额、订单数与充值人数。
func (s *Store) RechargeTrend(ctx context.Context, from, to time.Time, bucket time.Duration) ([]RechargeTrendPoint, error) {
	if bucket <= 0 {
		bucket = time.Minute
	}
	if !to.After(from) {
		return []RechargeTrendPoint{}, nil
	}
	offset := int64(8 * 3600)
	seconds := int64(bucket / time.Second)
	if seconds <= 0 {
		seconds = 60
	}
	rows, err := s.db.QueryContext(ctx, `SELECT
			to_timestamp(floor((extract(epoch FROM paid_at) + $3::double precision) / $4::double precision) * $4::double precision - $3::double precision),
			COALESCE(SUM(amount_fen), 0),
			COUNT(*),
			COUNT(DISTINCT user_id)
		FROM daer_payment_orders
		WHERE status = 'paid' AND paid_at >= $1 AND paid_at < $2
		GROUP BY 1
		ORDER BY 1`, from, to, offset, seconds)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	points := make([]RechargeTrendPoint, 0, 64)
	for rows.Next() {
		var point RechargeTrendPoint
		if err = rows.Scan(&point.Time, &point.AmountFen, &point.Orders, &point.Payers); err != nil {
			return nil, err
		}
		points = append(points, point)
	}
	return points, rows.Err()
}

// RechargeSummary 查询区间内的充值合计；充值人数按区间去重。
func (s *Store) RechargeSummary(ctx context.Context, from, to time.Time) (RechargeSummary, error) {
	var summary RechargeSummary
	err := s.db.QueryRowContext(ctx, `SELECT
			COALESCE(SUM(amount_fen), 0), COUNT(*), COUNT(DISTINCT user_id)
		FROM daer_payment_orders
		WHERE status = 'paid' AND paid_at >= $1 AND paid_at < $2`, from, to).Scan(
		&summary.AmountFen, &summary.Orders, &summary.Payers)
	return summary, err
}

// ListRechargeOrders 分页查询充值订单，支持用户/昵称/订单号搜索。
func (s *Store) ListRechargeOrders(ctx context.Context, filter RechargeOrderFilter) ([]AdminPaymentOrder, int, error) {
	page, pageSize := normalizePage(filter.Page, filter.PageSize)
	where, args := rechargeWhere(filter)
	countArgs := append([]interface{}{}, args...)
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*)
		FROM daer_payment_orders o
		LEFT JOIN daer_users u ON u.user_id = o.user_id
		WHERE `+where, countArgs...).Scan(&total); err != nil {
		return nil, 0, err
	}

	args = append(args, pageSize, (page-1)*pageSize)
	rows, err := s.db.QueryContext(ctx, `SELECT o.out_trade_no, o.user_id, COALESCE(u.nickname, ''),
			o.product_name, o.amount_fen, o.status, o.paid_at, o.created_at
		FROM daer_payment_orders o
		LEFT JOIN daer_users u ON u.user_id = o.user_id
		WHERE `+where+`
		ORDER BY o.created_at DESC, o.out_trade_no DESC
		LIMIT $`+fmt.Sprint(len(args)-1)+` OFFSET $`+fmt.Sprint(len(args)), args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	orders := make([]AdminPaymentOrder, 0, pageSize)
	for rows.Next() {
		order, scanErr := scanAdminPaymentOrder(rows)
		if scanErr != nil {
			return nil, 0, scanErr
		}
		orders = append(orders, order)
	}
	return orders, total, rows.Err()
}

func rechargeWhere(filter RechargeOrderFilter) (string, []interface{}) {
	where := []string{"TRUE"}
	args := make([]interface{}, 0, 4)
	if query := strings.TrimSpace(filter.Query); query != "" {
		args = append(args, query, "%"+escapeLike(query)+"%")
		where = append(where, fmt.Sprintf(`(o.user_id = $%d OR o.out_trade_no = $%d OR u.nickname ILIKE $%d ESCAPE '\')`,
			len(args)-1, len(args)-1, len(args)))
	}
	if status := strings.TrimSpace(filter.Status); status != "" {
		args = append(args, status)
		where = append(where, fmt.Sprintf("o.status = $%d", len(args)))
	}
	if !filter.From.IsZero() {
		args = append(args, filter.From)
		where = append(where, fmt.Sprintf("COALESCE(o.paid_at, o.created_at) >= $%d", len(args)))
	}
	if !filter.To.IsZero() {
		args = append(args, filter.To)
		where = append(where, fmt.Sprintf("COALESCE(o.paid_at, o.created_at) < $%d", len(args)))
	}
	return strings.Join(where, " AND "), args
}

// UserBillingSummary 查询用户钱包与累计充值消费。
func (s *Store) UserBillingSummary(ctx context.Context, userID string) (UserBillingSummary, error) {
	var summary UserBillingSummary
	err := s.db.QueryRowContext(ctx, `SELECT
		COALESCE((SELECT diamonds FROM daer_wallets WHERE user_id = $1), 0),
		COALESCE((SELECT total_recharged FROM daer_wallets WHERE user_id = $1), 0),
		COALESCE((SELECT SUM(-delta) FROM daer_diamond_ledger
			WHERE user_id = $1 AND reason = 'purchase' AND delta < 0), 0),
		(SELECT COUNT(*) FROM daer_payment_orders WHERE user_id = $1 AND status = 'paid'),
		(SELECT COUNT(*) FROM daer_diamond_ledger
			WHERE user_id = $1 AND reason = 'purchase' AND delta < 0)`, userID).Scan(
		&summary.Diamonds, &summary.TotalRecharged, &summary.TotalSpent,
		&summary.RechargeOrders, &summary.ConsumptionCount)
	return summary, err
}

// ListUserRechargeOrders 分页查询单个用户的充值订单。
func (s *Store) ListUserRechargeOrders(ctx context.Context, userID string, page, pageSize int) ([]AdminPaymentOrder, int, error) {
	page, pageSize = normalizePage(page, pageSize)
	var total int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM daer_payment_orders WHERE user_id = $1`, userID).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT o.out_trade_no, o.user_id, COALESCE(u.nickname, ''),
			o.product_name, o.amount_fen, o.status, o.paid_at, o.created_at
		FROM daer_payment_orders o
		LEFT JOIN daer_users u ON u.user_id = o.user_id
		WHERE o.user_id = $1
		ORDER BY o.created_at DESC, o.out_trade_no DESC
		LIMIT $2 OFFSET $3`, userID, pageSize, (page-1)*pageSize)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	orders := make([]AdminPaymentOrder, 0, pageSize)
	for rows.Next() {
		order, scanErr := scanAdminPaymentOrder(rows)
		if scanErr != nil {
			return nil, 0, scanErr
		}
		orders = append(orders, order)
	}
	return orders, total, rows.Err()
}

// ListUserConsumption 分页查询用户的钻石消费流水（仅道具购买）。
func (s *Store) ListUserConsumption(ctx context.Context, userID string, page, pageSize int) ([]ConsumeRow, int, error) {
	page, pageSize = normalizePage(page, pageSize)
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM daer_diamond_ledger
		WHERE user_id = $1 AND reason = 'purchase' AND delta < 0`, userID).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT l.ledger_id, l.delta, l.balance_after, l.reason, l.ref_id,
			COALESCE(p.name, ''), l.created_at
		FROM daer_diamond_ledger l
		LEFT JOIN daer_item_orders o ON o.order_id = l.ref_id
		LEFT JOIN daer_shop_products p ON p.product_id = o.product_id
		WHERE l.user_id = $1 AND l.reason = 'purchase' AND l.delta < 0
		ORDER BY l.created_at DESC, l.ledger_id DESC
		LIMIT $2 OFFSET $3`, userID, pageSize, (page-1)*pageSize)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	items := make([]ConsumeRow, 0, pageSize)
	for rows.Next() {
		var item ConsumeRow
		if err = rows.Scan(&item.LedgerID, &item.Delta, &item.BalanceAfter, &item.Reason,
			&item.RefID, &item.ProductName, &item.CreatedAt); err != nil {
			return nil, 0, err
		}
		items = append(items, item)
	}
	return items, total, rows.Err()
}

func scanAdminPaymentOrder(row rowScanner) (AdminPaymentOrder, error) {
	var order AdminPaymentOrder
	var paidAt sql.NullTime
	if err := row.Scan(&order.OutTradeNo, &order.UserID, &order.Nickname, &order.ProductName,
		&order.AmountFen, &order.Status, &paidAt, &order.CreatedAt); err != nil {
		return AdminPaymentOrder{}, err
	}
	if paidAt.Valid {
		order.PaidAt = paidAt.Time
	}
	return order, nil
}

func normalizePage(page, pageSize int) (int, int) {
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}
	return page, pageSize
}
