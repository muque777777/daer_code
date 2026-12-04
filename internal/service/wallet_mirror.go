package service

import (
	"context"
	"encoding/json"
	"sync"
	"time"
)

const (
	// walletCurrencyDiamonds 是 Nakama 内置钱包中钻石的货币代码，控制台用户详情按该代码展示余额。
	walletCurrencyDiamonds = "DIAMOND"
	walletMirrorTimeout    = 3 * time.Second
)

// walletMirrorLocks 按用户串行化镜像，避免同一用户并发下单时读到旧余额导致重复差额。
var walletMirrorLocks sync.Map

func walletMirrorLock(userID string) *sync.Mutex {
	lock, _ := walletMirrorLocks.LoadOrStore(userID, &sync.Mutex{})
	return lock.(*sync.Mutex)
}

// mirrorWallet 把自定义表 daer_wallets 的余额校准到 Nakama 内置钱包，仅供控制台查看。
// 数据源仍以 daer_wallets 为准；采用「读两边余额取差额」的方式，重复调用可自愈。
// 镜像失败只记录日志，不影响交易主流程。
func (s *Shop) mirrorWallet(ctx context.Context, userID, reason, refID string) {
	if s.nk == nil || userID == "" {
		return
	}

	lock := walletMirrorLock(userID)
	lock.Lock()
	defer lock.Unlock()

	wallet, err := s.store.GetWallet(ctx, userID)
	if err != nil || wallet == nil {
		if err != nil {
			s.warn("mirror wallet: load wallet for %s failed: %v", userID, err)
		}
		return
	}
	account, err := s.nk.AccountGetId(ctx, userID)
	if err != nil {
		s.warn("mirror wallet: load account for %s failed: %v", userID, err)
		return
	}
	var mirrored int64
	if account != nil && account.GetWallet() != "" {
		walletJSON := map[string]int64{}
		if err := json.Unmarshal([]byte(account.GetWallet()), &walletJSON); err != nil {
			s.warn("mirror wallet: parse wallet for %s failed: %v", userID, err)
			return
		}
		mirrored = walletJSON[walletCurrencyDiamonds]
	}
	delta := wallet.Diamonds - mirrored
	if delta == 0 {
		return
	}

	metadata := map[string]interface{}{
		"source": "daer-shop",
		"reason": reason,
	}
	if refID != "" {
		metadata["ref_id"] = refID
	}
	callCtx, cancel := context.WithTimeout(ctx, walletMirrorTimeout)
	defer cancel()
	if _, _, err = s.nk.WalletUpdate(callCtx, userID,
		map[string]int64{walletCurrencyDiamonds: delta}, metadata, true); err != nil {
		s.warn("mirror wallet: update %s delta=%d failed: %v", userID, delta, err)
	}
}

func (s *Shop) warn(format string, args ...interface{}) {
	if s.logger != nil {
		s.logger.Warn(format, args...)
	}
}
