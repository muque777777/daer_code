package service

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"

	"github.com/heroiclabs/nakama-common/runtime"

	"github.com/muque777777/daer_code/internal/apperr"
	"github.com/muque777777/daer_code/internal/game"
	"github.com/muque777777/daer_code/internal/room"
	"github.com/muque777777/daer_code/pkg/cache"
)

const (
	// MatchModuleRoom 是房间对局的 Nakama match 模块名。
	MatchModuleRoom = "daer_room"

	roomCodeDigits = 6
	// minPlayers / maxPlayersLimit：首期行牌引擎仅支持 3 人传统玩法。
	minPlayers      = 3
	maxPlayersLimit = 3
	roomCodeRetries = 10
)

// roomStore 是房间号存储的最小接口，便于在测试中注入失败场景。
type roomStore interface {
	ReserveRoomCode(ctx context.Context, code string) (bool, error)
	BindRoomCode(ctx context.Context, code, matchID string) error
	RoomMatchID(ctx context.Context, code string) (string, error)
	ReleaseRoomReservation(ctx context.Context, code string) (bool, error)
	ReleaseRoomBinding(ctx context.Context, code, matchID string) (bool, error)
}

// Room 提供创建房间与按房间号查找的能力。
type Room struct {
	nk     runtime.NakamaModule
	logger runtime.Logger
	store  roomStore
}

func NewRoom(nk runtime.NakamaModule, logger runtime.Logger, store *cache.RoomStore) *Room {
	return &Room{nk: nk, logger: logger, store: store}
}

// CreateRoomInput 创建房间参数。
// 房间人数属于开局配置，随 Rules.MaxPlayers 传入。
type CreateRoomInput struct {
	GameMode      string
	Rounds        int
	Rules         game.RuleConfig
	CompetitionID string
}

// RoomInfo 房间信息。
type RoomInfo struct {
	RoomID        string
	MatchID       string
	GameMode      string
	MaxPlayers    int
	Status        string
	Rules         game.RuleConfig
	CompetitionID string
}

// Create 创建房间并返回房间号与 match ID。
func (s *Room) Create(ctx context.Context, ownerID string, in CreateRoomInput) (*RoomInfo, error) {
	gameMode := strings.TrimSpace(in.GameMode)
	if gameMode == "" {
		gameMode = "classic"
	}
	if in.Rounds <= 0 {
		in.Rounds = 1
	}

	cfg := in.Rules
	if isZeroRules(cfg) {
		cfg = game.DefaultRuleConfig()
	}
	maxPlayers := cfg.MaxPlayers
	if maxPlayers == 0 {
		maxPlayers = minPlayers
	}
	if maxPlayers < minPlayers || maxPlayers > maxPlayersLimit {
		return nil, apperr.Errorf(apperr.CodeInvalidArgument, "首期仅支持 %d 人，收到 %d", minPlayers, maxPlayers)
	}
	if err := cfg.Validate(); err != nil {
		return nil, apperr.Errorf(apperr.CodeInvalidArgument, "%v", err)
	}
	cfg.MaxPlayers = maxPlayers
	specialPlays := make([]int, len(cfg.SpecialPlays))
	for i, play := range cfg.SpecialPlays {
		specialPlays[i] = int(play)
	}

	for i := 0; i < roomCodeRetries; i++ {
		code, err := randomRoomCode()
		if err != nil {
			return nil, apperr.Errorf(apperr.CodeInternal, "generate room id: %v", err)
		}

		reserved, err := s.store.ReserveRoomCode(ctx, code)
		if err != nil {
			return nil, apperr.Errorf(apperr.CodeRoomUnavailable, "reserve room id: %v", err)
		}
		if !reserved {
			continue
		}

		params := map[string]interface{}{
			"room_id":          code,
			"owner_id":         ownerID,
			"game_mode":        gameMode,
			"max_players":      maxPlayers,
			"base_score":       cfg.BaseScore,
			"rounds":           in.Rounds,
			"base_mode":        int(cfg.BaseMode),
			"score_cap":        cfg.Cap,
			"qia_luan_mode":    int(cfg.QiaLuan),
			"self_draw_double": cfg.SelfDrawDouble,
			"discard_pay_all":  cfg.DiscardPayAll,
			"special_plays":    specialPlays,
			"competition_id":   in.CompetitionID,
		}
		matchID, err := s.nk.MatchCreate(ctx, MatchModuleRoom, params)
		if err != nil {
			_, _ = s.store.ReleaseRoomReservation(ctx, code)
			return nil, apperr.Errorf(apperr.CodeInternal, "create match: %v", err)
		}
		if err = s.store.BindRoomCode(ctx, code, matchID); err != nil {
			// 绑定失败视为建房失败：释放房号并终止已创建的 match，避免房号被占用却无人能进入。
			// 网络超时等场景下 Redis 可能已写入绑定，因此先按 matchID 条件释放，再释放未绑定预留。
			s.logger.Error("failed to bind room %s to match %s: %v", code, matchID, err)
			_, _ = s.store.ReleaseRoomBinding(ctx, code, matchID)
			_, _ = s.store.ReleaseRoomReservation(ctx, code)
			if _, sigErr := s.nk.MatchSignal(ctx, matchID, "terminate"); sigErr != nil {
				s.logger.Warn("failed to terminate match %s after bind failure: %v", matchID, sigErr)
			}
			return nil, apperr.Errorf(apperr.CodeInternal, "bind room id: %v", err)
		}

		return &RoomInfo{
			RoomID:        code,
			MatchID:       matchID,
			GameMode:      gameMode,
			MaxPlayers:    maxPlayers,
			Status:        room.StatusWaiting,
			Rules:         cfg,
			CompetitionID: in.CompetitionID,
		}, nil
	}

	return nil, apperr.New(apperr.CodeInternal, "failed to allocate room id")
}

// MatchID 按房间号查询对应的 Nakama match ID，用于向房间对局发送信号。
func (s *Room) MatchID(ctx context.Context, roomID string) (string, error) {
	roomID = strings.TrimSpace(roomID)
	if roomID == "" {
		return "", apperr.New(apperr.CodeInvalidArgument, "room_id is required")
	}

	matchID, err := s.store.RoomMatchID(ctx, roomID)
	if err != nil {
		return "", apperr.Errorf(apperr.CodeRoomUnavailable, "lookup room: %v", err)
	}
	if matchID == "" {
		return "", apperr.New(apperr.CodeRoomNotFound, "room not found")
	}
	return matchID, nil
}

// Join 按房间号查找可加入的房间。
func (s *Room) Join(ctx context.Context, roomID string) (*RoomInfo, error) {
	roomID = strings.TrimSpace(roomID)
	if roomID == "" {
		return nil, apperr.New(apperr.CodeInvalidArgument, "room_id is required")
	}

	matchID, err := s.store.RoomMatchID(ctx, roomID)
	if err != nil {
		return nil, apperr.Errorf(apperr.CodeRoomUnavailable, "lookup room: %v", err)
	}
	if matchID == "" {
		return nil, apperr.New(apperr.CodeRoomNotFound, "room not found")
	}

	match, err := s.nk.MatchGet(ctx, matchID)
	if err != nil {
		if errors.Is(err, runtime.ErrMatchNotFound) {
			_, _ = s.store.ReleaseRoomBinding(ctx, roomID, matchID)
			return nil, apperr.New(apperr.CodeRoomNotFound, "room not found")
		}
		return nil, apperr.Errorf(apperr.CodeInternal, "get match: %v", err)
	}

	info := &RoomInfo{RoomID: roomID, MatchID: matchID}
	var label room.Label
	if err = json.Unmarshal([]byte(match.GetLabel().GetValue()), &label); err == nil {
		info.GameMode = label.GameMode
		info.MaxPlayers = label.MaxPlayers
		info.Status = label.Status
		info.CompetitionID = label.CompetitionID
		specialPlays := make([]game.SpecialPlay, len(label.SpecialPlays))
		for i, play := range label.SpecialPlays {
			specialPlays[i] = game.SpecialPlay(play)
		}
		info.Rules = game.RuleConfig{
			MaxPlayers:     label.MaxPlayers,
			BaseMode:       game.BaseMode(label.BaseMode),
			BaseScore:      label.BaseScore,
			Cap:            label.ScoreCap,
			QiaLuan:        game.QiaLuanMode(label.QiaLuanMode),
			SelfDrawDouble: label.SelfDrawDouble,
			DiscardPayAll:  label.DiscardPayAll,
			SpecialPlays:   specialPlays,
		}
	}

	return info, nil
}

func isZeroRules(cfg game.RuleConfig) bool {
	return cfg.BaseMode == 0 && cfg.BaseScore == 0 && cfg.Cap == 0 && cfg.QiaLuan == 0 &&
		!cfg.SelfDrawDouble && !cfg.DiscardPayAll && len(cfg.SpecialPlays) == 0
}

func randomRoomCode() (string, error) {
	max := big.NewInt(1)
	for i := 0; i < roomCodeDigits; i++ {
		max.Mul(max, big.NewInt(10))
	}
	n, err := rand.Int(rand.Reader, max)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%0*d", roomCodeDigits, n.Int64()), nil
}
