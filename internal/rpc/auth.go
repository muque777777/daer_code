package rpc

import (
	"context"
	"database/sql"

	"github.com/heroiclabs/nakama-common/runtime"

	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/apperr"
	"github.com/muque777777/daer_code/internal/codec"
)

// wechatLogin 处理微信小程序登录/自动注册。
func (h *Handlers) wechatLogin(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
	req := &daerapi.WechatLoginRequest{}
	if err := codec.Decode(payload, req); err != nil {
		return "", apperr.Errorf(apperr.CodeInvalidArgument, "%v", err)
	}

	// Nakama 在 RPC 上下文注入调用方客户端 IP，用于登录限流；缺失时不做限制。
	clientIP, _ := ctx.Value(runtime.RUNTIME_CTX_CLIENT_IP).(string)
	result, err := h.auth.WechatLogin(ctx, req.GetCode(), req.GetNickname(), req.GetAvatarUrl(), clientIP)
	if err != nil {
		return "", err
	}

	return codec.Encode(&daerapi.WechatLoginResponse{
		UserId:       result.UserID,
		Username:     result.Username,
		Token:        result.Token,
		RefreshToken: result.RefreshToken,
		Created:      result.Created,
		NeedProfile:  result.NeedProfile,
	})
}
