package testcfg

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	competitionsKey = "daer:test:competitions"
	roomSetPrefix   = "daer:test:rooms:"
	dealPrefix      = "daer:test:deal:"
	dealLogPrefix   = "daer:test:deal:log:"
	dealTTL         = 24 * time.Hour
	compCacheTTL    = 10 * time.Second
	dealLogMaxLen   = 100
)

// DealConfig 是测试房下一局的发牌配置。Cards 为 80 张牌，前 60 张按庄家/下家/上家排列，
// 后 20 张为牌墙；Rotate 为真时按实际庄家旋转座位块。
type DealConfig struct {
	Mode      string          `json:"mode"` // preset | custom
	Preset    string          `json:"preset,omitempty"`
	Cards     json.RawMessage `json:"cards,omitempty"`
	Rotate    bool            `json:"rotate"`
	PresetID  int64           `json:"preset_id,omitempty"`
	UpdatedAt time.Time       `json:"updated_at"`
	Operator  string          `json:"operator,omitempty"`
}

// DealLogEntry 是测试房每局实际发牌的记录。
type DealLogEntry struct {
	RoundID  string    `json:"round_id"`
	Round    int       `json:"round"`
	Dealer   int       `json:"dealer"`
	Preset   string    `json:"preset,omitempty"`
	DeckHash string    `json:"deck_hash"`
	At       time.Time `json:"at"`
}

// Store 用 Redis 保存测试比赛、测试房集合与房间发牌配置。
type Store struct {
	rdb *redis.Client

	mu      sync.Mutex
	comps   map[string]bool
	compsAt time.Time
}

func New(addr, password string, db int) *Store {
	return &Store{
		rdb: redis.NewClient(&redis.Options{Addr: addr, Password: password, DB: db}),
	}
}

func (s *Store) Ping(ctx context.Context) error { return s.rdb.Ping(ctx).Err() }
func (s *Store) Close() error                   { return s.rdb.Close() }

// ListCompetitions 返回全部测试比赛 ID。
func (s *Store) ListCompetitions(ctx context.Context) ([]string, error) {
	ids, err := s.rdb.SMembers(ctx, competitionsKey).Result()
	if err != nil {
		return nil, err
	}
	return ids, nil
}

// AddCompetition 登记一个测试比赛。
func (s *Store) AddCompetition(ctx context.Context, competitionID string) error {
	if competitionID == "" {
		return errors.New("competition id is required")
	}
	if err := s.rdb.SAdd(ctx, competitionsKey, competitionID).Err(); err != nil {
		return err
	}
	s.invalidate()
	return nil
}

// RemoveCompetition 移除测试比赛标记。
func (s *Store) RemoveCompetition(ctx context.Context, competitionID string) error {
	if err := s.rdb.SRem(ctx, competitionsKey, competitionID).Err(); err != nil {
		return err
	}
	s.invalidate()
	return nil
}

// IsTestCompetition 判定比赛是否为测试比赛；结果缓存 10 秒。
func (s *Store) IsTestCompetition(ctx context.Context, competitionID string) bool {
	if competitionID == "" {
		return false
	}
	s.mu.Lock()
	if s.comps != nil && time.Since(s.compsAt) < compCacheTTL {
		ok := s.comps[competitionID]
		s.mu.Unlock()
		return ok
	}
	s.mu.Unlock()

	ids, err := s.ListCompetitions(ctx)
	if err != nil {
		// Redis 异常时退回旧缓存，避免测试房配置抖动影响开局。
		s.mu.Lock()
		ok := s.comps[competitionID]
		s.mu.Unlock()
		return ok
	}
	comps := make(map[string]bool, len(ids))
	for _, id := range ids {
		comps[id] = true
	}
	s.mu.Lock()
	s.comps = comps
	s.compsAt = time.Now()
	ok := comps[competitionID]
	s.mu.Unlock()
	return ok
}

// IsTestCompetitionFresh 直接查询 Redis，绕过 10 秒缓存；用于建房时即时生效。
func (s *Store) IsTestCompetitionFresh(ctx context.Context, competitionID string) bool {
	if competitionID == "" {
		return false
	}
	ids, err := s.ListCompetitions(ctx)
	if err != nil {
		return s.IsTestCompetition(ctx, competitionID)
	}
	for _, id := range ids {
		if id == competitionID {
			return true
		}
	}
	return false
}

func (s *Store) invalidate() {
	s.mu.Lock()
	s.comps = nil
	s.compsAt = time.Time{}
	s.mu.Unlock()
}

// AddTestRoom 记录测试比赛下的活跃房间。
func (s *Store) AddTestRoom(ctx context.Context, competitionID, roomID string) error {
	if competitionID == "" || roomID == "" {
		return nil
	}
	return s.rdb.SAdd(ctx, roomSetPrefix+competitionID, roomID).Err()
}

// RemoveTestRoom 移除测试房记录。
func (s *Store) RemoveTestRoom(ctx context.Context, competitionID, roomID string) error {
	if competitionID == "" || roomID == "" {
		return nil
	}
	return s.rdb.SRem(ctx, roomSetPrefix+competitionID, roomID).Err()
}

// ListTestRooms 返回测试比赛下的房间号。
func (s *Store) ListTestRooms(ctx context.Context, competitionID string) ([]string, error) {
	ids, err := s.rdb.SMembers(ctx, roomSetPrefix+competitionID).Result()
	if err != nil {
		return nil, err
	}
	return ids, nil
}

// SetDeal 写入房间下一局的发牌配置。
func (s *Store) SetDeal(ctx context.Context, roomID string, cfg DealConfig) error {
	if roomID == "" {
		return errors.New("room id is required")
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	return s.rdb.Set(ctx, dealPrefix+roomID, data, dealTTL).Err()
}

// GetDeal 读取房间发牌配置；不存在时返回 nil, nil。
func (s *Store) GetDeal(ctx context.Context, roomID string) (*DealConfig, error) {
	data, err := s.rdb.Get(ctx, dealPrefix+roomID).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var cfg DealConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// DeleteDeal 清除房间发牌配置。
func (s *Store) DeleteDeal(ctx context.Context, roomID string) error {
	return s.rdb.Del(ctx, dealPrefix+roomID).Err()
}

// AppendDealLog 追加一局发牌记录，只保留最近 100 条。
func (s *Store) AppendDealLog(ctx context.Context, roomID string, entry DealLogEntry) error {
	data, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	key := dealLogPrefix + roomID
	pipe := s.rdb.TxPipeline()
	pipe.LPush(ctx, key, data)
	pipe.LTrim(ctx, key, 0, dealLogMaxLen-1)
	pipe.Expire(ctx, key, dealTTL)
	_, err = pipe.Exec(ctx)
	return err
}

// ListDealLog 读取房间发牌记录，按时间倒序。
func (s *Store) ListDealLog(ctx context.Context, roomID string, limit int) ([]DealLogEntry, error) {
	if limit <= 0 || limit > dealLogMaxLen {
		limit = dealLogMaxLen
	}
	items, err := s.rdb.LRange(ctx, dealLogPrefix+roomID, 0, int64(limit-1)).Result()
	if err != nil {
		return nil, err
	}
	entries := make([]DealLogEntry, 0, len(items))
	for _, item := range items {
		var entry DealLogEntry
		if err := json.Unmarshal([]byte(item), &entry); err != nil {
			continue
		}
		entries = append(entries, entry)
	}
	return entries, nil
}
