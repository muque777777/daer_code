package rpc

import (
	"context"
	"database/sql"

	"github.com/heroiclabs/nakama-common/runtime"

	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/apperr"
	"github.com/muque777777/daer_code/internal/codec"
)

// updateProfile 更新当前登录用户的昵称与头像。
func (h *Handlers) updateProfile(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
	userID, err := callerID(ctx)
	if err != nil {
		return "", err
	}

	req := &daerapi.UpdateProfileRequest{}
	if err = codec.Decode(payload, req); err != nil {
		return "", apperr.Errorf(apperr.CodeInvalidArgument, "%v", err)
	}

	if err = h.profile.Update(ctx, userID, req.GetNickname(), req.GetAvatarUrl()); err != nil {
		return "", err
	}

	return codec.Encode(&daerapi.UpdateProfileResponse{NeedProfile: false})
}

// getProfile 查询当前登录用户资料。
func (h *Handlers) getProfile(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
	userID, err := callerID(ctx)
	if err != nil {
		return "", err
	}

	profile, needProfile, err := h.profile.Get(ctx, userID)
	if err != nil {
		return "", err
	}

	resp := &daerapi.GetProfileResponse{UserId: userID, NeedProfile: needProfile}
	if username, ok := ctx.Value(runtime.RUNTIME_CTX_USERNAME).(string); ok {
		resp.Username = username
	}
	if profile != nil {
		resp.Nickname = profile.Nickname
		resp.AvatarUrl = profile.AvatarURL
	}

	return codec.Encode(resp)
}

func callerID(ctx context.Context) (string, error) {
	userID, _ := ctx.Value(runtime.RUNTIME_CTX_USER_ID).(string)
	if userID == "" {
		return "", apperr.New(apperr.CodeUnauthenticated, "session required")
	}
	return userID, nil
}
