package service

import (
	"context"
	"testing"

	"github.com/heroiclabs/nakama-common/api"
	"github.com/heroiclabs/nakama-common/runtime"

	"github.com/muque777777/daer_code/pkg/database"
)

type walletUpdateCall struct {
	userID    string
	changeset map[string]int64
	metadata  map[string]interface{}
}

type fakeWalletNakama struct {
	runtime.NakamaModule
	walletJSON string
	accountErr error
	updateErr  error
	updates    []walletUpdateCall
}

func (f *fakeWalletNakama) AccountGetId(context.Context, string) (*api.Account, error) {
	if f.accountErr != nil {
		return nil, f.accountErr
	}
	return &api.Account{Wallet: f.walletJSON}, nil
}

func (f *fakeWalletNakama) WalletUpdate(_ context.Context, userID string, changeset map[string]int64,
	metadata map[string]interface{}, _ bool) (map[string]int64, map[string]int64, error) {
	if f.updateErr != nil {
		return nil, nil, f.updateErr
	}
	f.updates = append(f.updates, walletUpdateCall{userID: userID, changeset: changeset, metadata: metadata})
	return changeset, nil, nil
}

// TestMirrorWalletUsesDelta 验证按数据库余额与已镜像余额的差额同步，避免重复累加。
func TestMirrorWalletUsesDelta(t *testing.T) {
	nk := &fakeWalletNakama{walletJSON: `{"DIAMOND":100}`}
	shop := &Shop{
		store:  &fakeShopStore{wallet: &database.Wallet{Diamonds: 450}},
		nk:     nk,
		logger: &fakeShopLogger{},
	}

	shop.mirrorWallet(context.Background(), "user-1", "purchase", "I20261204120000abcd")

	if len(nk.updates) != 1 {
		t.Fatalf("期望 1 次钱包更新，实际 %d", len(nk.updates))
	}
	update := nk.updates[0]
	if update.userID != "user-1" {
		t.Fatalf("更新用户 = %q，期望 user-1", update.userID)
	}
	if update.changeset[walletCurrencyDiamonds] != 350 {
		t.Fatalf("更新差额 = %d，期望 350", update.changeset[walletCurrencyDiamonds])
	}
	if update.metadata["reason"] != "purchase" || update.metadata["ref_id"] != "I20261204120000abcd" {
		t.Fatalf("镜像元数据不符: %+v", update.metadata)
	}
}

func TestMirrorWalletSkipsWhenEqual(t *testing.T) {
	nk := &fakeWalletNakama{walletJSON: `{"DIAMOND":450}`}
	shop := &Shop{
		store:  &fakeShopStore{wallet: &database.Wallet{Diamonds: 450}},
		nk:     nk,
		logger: &fakeShopLogger{},
	}

	shop.mirrorWallet(context.Background(), "user-1", "wallet_view", "")

	if len(nk.updates) != 0 {
		t.Fatalf("余额一致时不应更新，实际 %d 次", len(nk.updates))
	}
}

func TestMirrorWalletHandlesEmptyWallet(t *testing.T) {
	nk := &fakeWalletNakama{}
	shop := &Shop{
		store:  &fakeShopStore{wallet: &database.Wallet{Diamonds: 60}},
		nk:     nk,
		logger: &fakeShopLogger{},
	}

	shop.mirrorWallet(context.Background(), "user-1", "recharge", "D1")

	if len(nk.updates) != 1 || nk.updates[0].changeset[walletCurrencyDiamonds] != 60 {
		t.Fatalf("首次镜像应写入 60，实际 %+v", nk.updates)
	}
}

func TestMirrorWalletWithoutNakamaIsNoop(t *testing.T) {
	shop := &Shop{store: &fakeShopStore{wallet: &database.Wallet{Diamonds: 10}}, logger: &fakeShopLogger{}}
	shop.mirrorWallet(context.Background(), "user-1", "wallet_view", "")
}
