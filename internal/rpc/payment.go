package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/muque777777/daer_code/internal/payment"
	"github.com/muque777777/daer_code/internal/service"
)

const paymentNotifyTimeout = 10 * time.Second

// paymentNotifyHandler 处理微信支付回调。
// 成功时返回 200，失败时返回非 2xx 让微信按策略重试。
func paymentNotifyHandler(shop *service.Shop) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			writePaymentReply(w, http.StatusBadRequest, "FAIL", "read body failed")
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), paymentNotifyTimeout)
		defer cancel()
		if err = shop.HandleNotify(ctx, r.Header, body); err != nil {
			status := http.StatusInternalServerError
			if errors.Is(err, payment.ErrSignatureInvalid) {
				status = http.StatusUnauthorized
			}
			writePaymentReply(w, status, "FAIL", "notify rejected")
			return
		}
		writePaymentReply(w, http.StatusOK, "SUCCESS", "成功")
	}
}

func writePaymentReply(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"code": code, "message": message})
}
