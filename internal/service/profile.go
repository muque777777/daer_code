package service

import (
	"context"
	"encoding/json"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/heroiclabs/nakama-common/runtime"

	"github.com/muque777777/daer_code/internal/apperr"
	"github.com/muque777777/daer_code/pkg/model"
)

const (
	storageCollectionProfile = "profile"
	storageKeyProfile        = "self"

	maxNicknameRunes = 32
	maxAvatarURLLen  = 512
)

// Profile 提供玩家资料的读写能力。
type Profile struct {
	nk     runtime.NakamaModule
	logger runtime.Logger
}

func NewProfile(nk runtime.NakamaModule, logger runtime.Logger) *Profile {
	return &Profile{nk: nk, logger: logger}
}

// Update 更新玩家昵称与头像。
func (s *Profile) Update(ctx context.Context, userID, nickname, avatarURL string) error {
	nickname = sanitizeNickname(nickname)
	avatarURL = strings.TrimSpace(avatarURL)
	if err := ValidateProfile(nickname, avatarURL); err != nil {
		return err
	}
	if err := s.save(ctx, userID, nickname, avatarURL); err != nil {
		return apperr.Errorf(apperr.CodeInternal, "save profile: %v", err)
	}
	return nil
}

// Get 读取玩家资料，needProfile 为 true 表示尚未设置昵称。
func (s *Profile) Get(ctx context.Context, userID string) (*model.Profile, bool, error) {
	profile, err := s.load(ctx, userID)
	if err != nil {
		return nil, true, apperr.Errorf(apperr.CodeInternal, "load profile: %v", err)
	}
	if profile == nil || profile.Nickname == "" {
		return profile, true, nil
	}
	return profile, false, nil
}

// Nickname 读取玩家昵称，供房间对局等只关心展示名的场景使用。
func (s *Profile) Nickname(ctx context.Context, userID string) (string, error) {
	profile, _, err := s.Get(ctx, userID)
	if err != nil {
		return "", err
	}
	if profile == nil {
		return "", nil
	}
	return profile.Nickname, nil
}

func (s *Profile) save(ctx context.Context, userID, nickname, avatarURL string) error {
	value, err := json.Marshal(model.Profile{
		Nickname:  nickname,
		AvatarURL: avatarURL,
		UpdatedAt: time.Now().Unix(),
	})
	if err != nil {
		return err
	}

	if _, err = s.nk.StorageWrite(ctx, []*runtime.StorageWrite{{
		Collection:      storageCollectionProfile,
		Key:             storageKeyProfile,
		UserID:          userID,
		Value:           string(value),
		PermissionRead:  0,
		PermissionWrite: 0,
	}}); err != nil {
		return err
	}

	// 同步到账号展示字段，便于控制台查看；失败不影响资料写入。
	if err = s.nk.AccountUpdateId(ctx, userID, "", nil, nickname, "", "", "", avatarURL); err != nil {
		s.logger.Warn("failed to sync account display fields for user %s: %v", userID, err)
	}
	return nil
}

func (s *Profile) load(ctx context.Context, userID string) (*model.Profile, error) {
	objects, err := s.nk.StorageRead(ctx, []*runtime.StorageRead{{
		Collection: storageCollectionProfile,
		Key:        storageKeyProfile,
		UserID:     userID,
	}})
	if err != nil {
		return nil, err
	}
	if len(objects) == 0 || objects[0].Value == "" {
		return nil, nil
	}

	var profile model.Profile
	if err = json.Unmarshal([]byte(objects[0].Value), &profile); err != nil {
		return nil, err
	}
	return &profile, nil
}

// ValidateProfile 校验昵称与头像格式。
func ValidateProfile(nickname, avatarURL string) error {
	if nickname == "" {
		return apperr.New(apperr.CodeInvalidArgument, "nickname is required")
	}
	if utf8.RuneCountInString(nickname) > maxNicknameRunes {
		return apperr.Errorf(apperr.CodeInvalidArgument, "nickname must be at most %d characters", maxNicknameRunes)
	}
	for _, r := range nickname {
		if !validNicknameRune(r) {
			return apperr.New(apperr.CodeInvalidArgument, "nickname contains invalid characters")
		}
	}
	if len(avatarURL) > maxAvatarURLLen {
		return apperr.Errorf(apperr.CodeInvalidArgument, "avatar_url must be at most %d bytes", maxAvatarURLLen)
	}
	return nil
}

// sanitizeNickname 去除控制字符、零宽字符并折叠首尾空白。
func sanitizeNickname(nickname string) string {
	var b strings.Builder
	for _, r := range nickname {
		if unicode.IsControl(r) || isZeroWidthRune(r) {
			continue
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

// validNicknameRune 定义昵称字符白名单：字母、数字、空白与常用连接符。
func validNicknameRune(r rune) bool {
	if unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsSpace(r) {
		return true
	}
	switch r {
	case '_', '-', '·', '.', '。', '・':
		return true
	}
	return false
}

func isZeroWidthRune(r rune) bool {
	switch r {
	case '\u200b', '\u200c', '\u200d', '\u2060', '\ufeff':
		return true
	}
	return false
}
