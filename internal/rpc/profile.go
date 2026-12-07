package rpc

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/apperr"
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
	return &daerapi.UpdateProfileResponse{NeedProfile: false}, nil
}
