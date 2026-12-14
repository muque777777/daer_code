package room

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"

	"google.golang.org/protobuf/proto"

	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/game"
	"github.com/muque777777/daer_code/internal/protoconv"
)

// MatchRoomMeta 是匹配池中一张房间的公开摘要，供跨节点排序与加入校验。
type MatchRoomMeta struct {
	RoomID      string `json:"room_id"`
	NodeID      string `json:"node_id"`
	Fingerprint string `json:"fingerprint"`
	Status      string `json:"status"`
	Members     int    `json:"members"`
	Ready       int    `json:"ready"`
	Online      int    `json:"online"`
	// Bots 表示房内机器人数量；含机器人的房间不再作为真人匹配候选。
	Bots      int   `json:"bots,omitempty"`
	CreatedAt int64 `json:"created_at"`
	UpdatedAt int64 `json:"updated_at"`
	ExpiresAt int64 `json:"expires_at"`
	Match     bool  `json:"match"`
	// Request 是归一化后的 MatchRoomRequest，换桌重新匹配时复用同一套配置。
	Request []byte `json:"request,omitempty"`
}

// MatchPool 由 Redis 实现；未配置时匹配模式不可用，普通房间不受影响。
type MatchPool interface {
	UpsertRoom(ctx context.Context, meta MatchRoomMeta) error
	RemoveRoom(ctx context.Context, roomID string) error
}

const (
	defaultMatchRounds    = 4
	matchMetaHeartbeat    = 5 * time.Second
	matchMetaTTL          = 30 * time.Second
	matchPoolWriteTimeout = 500 * time.Millisecond
)

// MatchFingerprint 返回匹配请求的池指纹，网关与房间节点必须使用同一算法。
func MatchFingerprint(req *daerapi.MatchRoomRequest) string {
	gameMode := req.GetGameMode()
	if gameMode == "" {
		gameMode = "classic"
	}
	rounds := int(req.GetRounds())
	if rounds <= 0 {
		rounds = defaultMatchRounds
	}
	return matchFingerprint(gameMode, rounds, req.GetRules())
}

// normalizeMatchRequest 补齐匹配房默认配置，并返回其指纹与线格式。
func normalizeMatchRequest(req *daerapi.MatchRoomRequest) (string, int, *daerapi.GameRuleConfig, string, []byte) {
	gameMode := req.GetGameMode()
	if gameMode == "" {
		gameMode = "classic"
	}
	rounds := int(req.GetRounds())
	if rounds <= 0 {
		rounds = defaultMatchRounds
	}
	rules := req.GetRules()
	fingerprint := matchFingerprint(gameMode, rounds, rules)
	normalized := &daerapi.MatchRoomRequest{
		GameMode: gameMode,
		Rounds:   int32(rounds),
		Rules:    rules,
	}
	encoded, _ := proto.MarshalOptions{Deterministic: true}.Marshal(normalized)
	return gameMode, rounds, rules, fingerprint, encoded
}

// matchFingerprint 只取影响牌局的配置，忽略坐标与排除房间，保证同配置共享匹配池。
func matchFingerprint(gameMode string, rounds int, rules *daerapi.GameRuleConfig) string {
	key := &daerapi.MatchRoomRequest{
		GameMode: gameMode,
		Rounds:   int32(rounds),
		Rules:    rules,
	}
	data, _ := proto.MarshalOptions{Deterministic: true}.Marshal(key)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:8])
}

// matchRules 把匹配房请求转换为引擎规则，强制 3 人上限。
func matchRules(rules *daerapi.GameRuleConfig) game.RuleConfig {
	cfg := game.DefaultRuleConfig()
	if rules != nil {
		cfg = protoconv.RuleConfigFromProto(rules)
	}
	cfg.MaxPlayers = defaultMaxPlayers
	return cfg
}

// newMatchRoom 构造匹配房：无房主、固定 3 人，默认一场 4 局。
func newMatchRoom(id string, epoch uint16, conn Conn, req *daerapi.MatchRoomRequest, opts Options) (*Room, error) {
	gameMode, rounds, rulesProto, fingerprint, encoded := normalizeMatchRequest(req)
	rules := matchRules(rulesProto)
	if err := rules.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidRules, err)
	}
	createReq := &daerapi.CreateRoomRequest{
		GameMode: gameMode,
		Rounds:   int32(rounds),
		Rules:    rulesProto,
		Lat:      req.GetLat(),
		Lng:      req.GetLng(),
	}
	r := newRoom(id, epoch, conn, createReq, rules, opts)
	// 匹配房没有房主，避免房主解散/离线逻辑误伤整桌。
	r.ownerID = ""
	r.isMatch = true
	r.matchFingerprint = fingerprint
	r.matchRequest = encoded
	r.createdAt = r.opts.Now()
	if m := r.members[conn.UserID()]; m != nil {
		m.ready = false
	}
	return r, nil
}

func (r *Room) matchRequestProto() *daerapi.MatchRoomRequest {
	req := &daerapi.MatchRoomRequest{}
	if len(r.matchRequest) > 0 && proto.Unmarshal(r.matchRequest, req) == nil {
		return req
	}
	return &daerapi.MatchRoomRequest{
		GameMode: r.gameMode,
		Rounds:   int32(r.rounds),
		Rules:    protoconv.RuleConfigToProto(r.rules),
	}
}

// syncMatchLocked 把匹配房最新状态写回匹配池；非匹配房或池不可用时直接返回。
func (r *Room) syncMatchLocked() {
	if !r.isMatch || r.opts.MatchPool == nil {
		return
	}
	now := r.opts.Now()
	r.lastMatchSync = now
	ready, online, bots := 0, 0, 0
	for _, m := range r.members {
		if m.isBot {
			bots++
		}
		if m.ready {
			ready++
		}
		if m.conn != nil {
			online++
		}
	}
	meta := MatchRoomMeta{
		RoomID:      r.id,
		NodeID:      r.opts.NodeID,
		Fingerprint: r.matchFingerprint,
		Status:      r.status,
		Members:     len(r.members),
		Ready:       ready,
		Online:      online,
		Bots:        bots,
		CreatedAt:   r.createdAt.Unix(),
		UpdatedAt:   now.Unix(),
		ExpiresAt:   now.Add(matchMetaTTL).Unix(),
		Match:       true,
		Request:     append([]byte(nil), r.matchRequest...),
	}
	ctx, cancel := context.WithTimeout(context.Background(), matchPoolWriteTimeout)
	defer cancel()
	if err := r.opts.MatchPool.UpsertRoom(ctx, meta); err != nil {
		r.log.Warn("upsert match room failed", "error", err)
	}
}

// removeMatchLocked 把匹配房从匹配池移除；房间解散或清空时调用。
func (r *Room) removeMatchLocked() {
	if !r.isMatch || r.opts.MatchPool == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), matchPoolWriteTimeout)
	defer cancel()
	if err := r.opts.MatchPool.RemoveRoom(ctx, r.id); err != nil {
		r.log.Warn("remove match room failed", "error", err)
	}
}
