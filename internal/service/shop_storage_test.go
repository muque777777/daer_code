package service

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/heroiclabs/nakama-common/api"
	"github.com/heroiclabs/nakama-common/runtime"

	"github.com/muque777777/daer_code/pkg/database"
)

// fakeStorageNakama 捕获 StorageWrite 写入，供镜像逻辑单测使用。
type fakeStorageNakama struct {
	runtime.NakamaModule
	walletJSON string
	writeErr   error
	writes     []*runtime.StorageWrite
}

func (f *fakeStorageNakama) AccountGetId(context.Context, string) (*api.Account, error) {
	return &api.Account{Wallet: f.walletJSON}, nil
}

func (f *fakeStorageNakama) WalletUpdate(context.Context, string, map[string]int64,
	map[string]interface{}, bool) (map[string]int64, map[string]int64, error) {
	return nil, nil, nil
}

func (f *fakeStorageNakama) StorageWrite(_ context.Context, writes []*runtime.StorageWrite) ([]*api.StorageObjectAck, error) {
	if f.writeErr != nil {
		return nil, f.writeErr
	}
	f.writes = append(f.writes, writes...)
	acks := make([]*api.StorageObjectAck, 0, len(writes))
	for range writes {
		acks = append(acks, &api.StorageObjectAck{})
	}
	return acks, nil
}

func (f *fakeStorageNakama) writesFor(collection string) []*runtime.StorageWrite {
	var result []*runtime.StorageWrite
	for _, write := range f.writes {
		if write.Collection == collection {
			result = append(result, write)
		}
	}
	return result
}

func testNow() time.Time {
	return time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
}

// TestMirrorPaymentOrderWritesStorage 验证充值订单按订单号写入 Storage。
func TestMirrorPaymentOrderWritesStorage(t *testing.T) {
	nk := &fakeStorageNakama{}
	shop := &Shop{store: &fakeShopStore{}, nk: nk, logger: &fakeShopLogger{}, now: testNow}
	created := testNow()
	paidAt := created.Add(time.Minute)

	shop.mirrorPaymentOrder(context.Background(), &database.PaymentOrder{
		OutTradeNo:    "D20261204120000abcd",
		UserID:        "u1",
		ProductID:     "diamond_60",
		ProductName:   "60 钻石",
		Diamonds:      60,
		AmountFen:     600,
		Status:        database.PaymentStatusPaid,
		TransactionID: "wx-txn-1",
		PaidAt:        paidAt,
		CreatedAt:     created,
	})

	writes := nk.writesFor(StorageCollectionPaymentOrders)
	if len(writes) != 1 {
		t.Fatalf("充值订单写入次数 = %d，期望 1", len(writes))
	}
	write := writes[0]
	if write.Key != "D20261204120000abcd" || write.UserID != "u1" {
		t.Fatalf("写入 key/user 不符: key=%s user=%s", write.Key, write.UserID)
	}
	var stored storedPaymentOrder
	if err := json.Unmarshal([]byte(write.Value), &stored); err != nil {
		t.Fatalf("解析订单 JSON 失败: %v", err)
	}
	if stored.Status != database.PaymentStatusPaid || stored.Diamonds != 60 || stored.AmountFen != 600 {
		t.Fatalf("订单内容不符: %+v", stored)
	}
	if stored.TransactionID != "wx-txn-1" || stored.PaidAt != paidAt.Unix() {
		t.Fatalf("支付信息不符: %+v", stored)
	}
}

// TestPurchaseItemMirrorsStorage 验证道具购买会写入道具订单与用户汇总。
func TestPurchaseItemMirrorsStorage(t *testing.T) {
	store := &fakeShopStore{
		wallet: &database.Wallet{Diamonds: 900, TotalRecharged: 1000},
		summary: &database.ShopSummary{
			Diamonds:       900,
			TotalRecharged: 1000,
			TotalSpent:     100,
			RechargeOrders: 1,
			ItemOrders:     1,
			LastActivityAt: testNow(),
		},
		purchase: &database.ItemPurchase{
			OrderID:       "I20261204120000abcd",
			ProductID:     "item_rename_card",
			ProductName:   "改名卡",
			Quantity:      2,
			UnitDiamonds:  50,
			TotalDiamonds: 100,
			BalanceAfter:  900,
		},
	}
	nk := &fakeStorageNakama{walletJSON: `{"DIAMOND":900}`}
	shop := &Shop{store: store, nk: nk, logger: &fakeShopLogger{}, now: testNow}

	if _, err := shop.PurchaseItem(context.Background(), "u1", "item_rename_card", 2, ""); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	itemWrites := nk.writesFor(StorageCollectionItemOrders)
	if len(itemWrites) != 1 || itemWrites[0].Key != "I20261204120000abcd" || itemWrites[0].UserID != "u1" {
		t.Fatalf("道具订单写入不符: %+v", itemWrites)
	}
	var item storedItemOrder
	if err := json.Unmarshal([]byte(itemWrites[0].Value), &item); err != nil {
		t.Fatalf("解析道具订单 JSON 失败: %v", err)
	}
	if item.Quantity != 2 || item.TotalDiamonds != 100 || item.BalanceAfter != 900 {
		t.Fatalf("道具订单内容不符: %+v", item)
	}

	summaryWrites := nk.writesFor(StorageCollectionShopSummary)
	if len(summaryWrites) != 1 || summaryWrites[0].Key != shopSummaryKey || summaryWrites[0].UserID != "u1" {
		t.Fatalf("汇总写入不符: %+v", summaryWrites)
	}
	var summary storedShopSummary
	if err := json.Unmarshal([]byte(summaryWrites[0].Value), &summary); err != nil {
		t.Fatalf("解析汇总 JSON 失败: %v", err)
	}
	if summary.Diamonds != 900 || summary.TotalSpent != 100 || summary.ItemOrders != 1 {
		t.Fatalf("汇总内容不符: %+v", summary)
	}
}

// TestCreateRechargeMockMirrorsStorage 验证 mock 充值会写入最终订单状态与汇总。
func TestCreateRechargeMockMirrorsStorage(t *testing.T) {
	store := &fakeShopStore{
		product: rechargeProduct(),
		wallet:  &database.Wallet{Diamonds: 60, TotalRecharged: 60},
		summary: &database.ShopSummary{Diamonds: 60, TotalRecharged: 60, RechargeOrders: 1},
	}
	nk := &fakeStorageNakama{walletJSON: `{"DIAMOND":60}`}
	shop := newTestShop(store, true)
	shop.nk = nk

	result, err := shop.CreateRecharge(context.Background(), "u1", "diamond_60")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	orderWrites := nk.writesFor(StorageCollectionPaymentOrders)
	if len(orderWrites) == 0 {
		t.Fatal("未写入充值订单")
	}
	last := orderWrites[len(orderWrites)-1]
	if last.Key != result.OrderID || last.UserID != "u1" {
		t.Fatalf("订单写入 key/user 不符: %+v", last)
	}
	var stored storedPaymentOrder
	if err := json.Unmarshal([]byte(last.Value), &stored); err != nil {
		t.Fatalf("解析订单 JSON 失败: %v", err)
	}
	if stored.Status != database.PaymentStatusPaid || stored.TransactionID != mockTransactionPrefix+result.OrderID {
		t.Fatalf("mock 订单最终状态不符: %+v", stored)
	}

	summaryWrites := nk.writesFor(StorageCollectionShopSummary)
	if len(summaryWrites) != 1 || summaryWrites[0].UserID != "u1" {
		t.Fatalf("汇总写入不符: %+v", summaryWrites)
	}
}
