package rpc

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/apperr"
	"github.com/muque777777/daer_code/pkg/cache"
	"github.com/muque777777/daer_code/pkg/database"
)

func (s *Server) handleGetProfile(ctx context.Context, userID string, body []byte) (protoMessage, error) {
	var req daerapi.GetProfileRequest
	if err := decode(body, &req); err != nil {
		return nil, err
	}
	user, err := s.store.GetUser(ctx, userID)
	if errors.Is(err, database.ErrUserNotFound) {
		return nil, apperr.New(apperr.CodeUnauthenticated, "user not found")
	}
	if err != nil {
		return nil, err
	}
	return &daerapi.GetProfileResponse{
		UserId:      user.UserID,
		Username:    user.UserID,
		Nickname:    user.Nickname,
		AvatarUrl:   user.AvatarURL,
		NeedProfile: user.Nickname == "",
	}, nil
}

func (s *Server) handleUpdateProfile(ctx context.Context, userID string, body []byte) (protoMessage, error) {
	var req daerapi.UpdateProfileRequest
	if err := decode(body, &req); err != nil {
		return nil, err
	}
	nickname := strings.TrimSpace(req.GetNickname())
	if nickname == "" || utf8.RuneCountInString(nickname) > 32 {
		return nil, apperr.New(apperr.CodeInvalidArgument, "nickname must be 1-32 characters")
	}
	avatar := strings.TrimSpace(req.GetAvatarUrl())
	if len(avatar) > 512 {
		return nil, apperr.New(apperr.CodeInvalidArgument, "avatar_url is too long")
	}
	if err := s.store.UpdateUserProfile(ctx, userID, nickname, avatar); err != nil {
		return nil, err
	}
	s.publishProfile(userID, nickname)
	return &daerapi.UpdateProfileResponse{NeedProfile: false}, nil
}

// publishProfile 广播资料变更，让在线会话与所在房间立即刷新展示昵称。
// 广播失败不影响资料写入，仅记录日志，等待下次重连签票时自然纠正。
func (s *Server) publishProfile(userID, nickname string) {
	if s.profiles == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := s.profiles.Publish(ctx, cache.ProfileNotice{UserID: userID, Nickname: nickname}); err != nil {
		s.log.Warn("publish profile update failed", "user_id", userID, "error", err)
	}
}
