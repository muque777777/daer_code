package room

import (
	"context"
	"encoding/json"
	"time"

	"github.com/muque777777/daer_code/internal/game"
	"github.com/muque777777/daer_code/internal/testcfg"
	"github.com/muque777777/daer_code/pkg/database"
)

const testDealTimeout = 3 * time.Second

// TestDealStore 提供测试房发牌配置与发牌记录；由 internal/testcfg.Store 实现。
type TestDealStore interface {
	IsTestCompetition(ctx context.Context, competitionID string) bool
	IsTestCompetitionFresh(ctx context.Context, competitionID string) bool
	AddTestRoom(ctx context.Context, competitionID, roomID string) error
	RemoveTestRoom(ctx context.Context, competitionID, roomID string) error
	GetDeal(ctx context.Context, roomID string) (*testcfg.DealConfig, error)
	AppendDealLog(ctx context.Context, roomID string, entry testcfg.DealLogEntry) error
}

// RoundDealStore 保存每局开局牌堆；由 pkg/database.Store 实现。
type RoundDealStore interface {
	SaveRoundDeal(ctx context.Context, deal database.RoundDeal) error
}

// isTestCompetition 判断比赛是否被后台标记为测试比赛；未配置测试存储时一律为否。
func (m *Manager) isTestCompetition(ctx context.Context, competitionID string) bool {
	if m.opts.TestDeals == nil || competitionID == "" {
		return false
	}
	return m.opts.TestDeals.IsTestCompetitionFresh(ctx, competitionID)
}

// addTestRoom 把测试房登记到测试比赛集合，供后台按比赛查询；失败只记日志。
func (m *Manager) addTestRoom(competitionID, roomID string) {
	store := m.opts.TestDeals
	if store == nil || competitionID == "" || roomID == "" {
		return
	}
	log := m.opts.Log
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), testDealTimeout)
		defer cancel()
		if err := store.AddTestRoom(ctx, competitionID, roomID); err != nil {
			log.Warn("failed to register test room", "room_id", roomID, "error", err)
		}
	}()
}

// removeTestRoom 从测试比赛集合中移除房间；失败只记日志。
func (m *Manager) removeTestRoom(competitionID, roomID string) {
	store := m.opts.TestDeals
	if store == nil || competitionID == "" || roomID == "" {
		return
	}
	log := m.opts.Log
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), testDealTimeout)
		defer cancel()
		if err := store.RemoveTestRoom(ctx, competitionID, roomID); err != nil {
			log.Warn("failed to unregister test room", "room_id", roomID, "error", err)
		}
	}()
}

// applyTestDeal 在发牌前把后台配置的牌堆注入引擎，返回生效的预设名称（无配置时为空）。
// 读取或校验失败时回退随机发牌，不影响正常开局。
// 预设牌堆按三家 20 张 + 牌墙 20 张排列，二人房不使用。
func (r *Room) applyTestDeal(engine *game.Engine, dealer int) string {
	if r.maxPlayers != defaultMaxPlayers {
		r.log.Info("skip test deal for non 3-player room", "max_players", r.maxPlayers)
		return ""
	}
	store := r.opts.TestDeals
	if store == nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), testDealTimeout)
	cfg, err := store.GetDeal(ctx, r.id)
	cancel()
	if err != nil {
		r.log.Warn("failed to load test deal", "error", err)
		return ""
	}
	if cfg == nil {
		return ""
	}
	switch cfg.Mode {
	case "preset":
		cards, ok := game.DemoDeck(cfg.Preset, dealer)
		if !ok {
			r.log.Warn("unknown test deal preset", "preset", cfg.Preset)
			return ""
		}
		if err := engine.SetDeck(cards); err != nil {
			r.log.Warn("invalid preset deck", "preset", cfg.Preset, "error", err)
			return ""
		}
		return cfg.Preset
	case "custom":
		cards, err := game.DeckFromJSON(cfg.Cards)
		if err != nil {
			r.log.Warn("invalid custom deck", "error", err)
			return ""
		}
		if cfg.Rotate {
			cards = game.RotateDeck(cards, dealer)
		}
		if err := engine.SetDeck(cards); err != nil {
			r.log.Warn("invalid custom deck", "error", err)
			return ""
		}
		return "custom"
	default:
		r.log.Warn("unknown test deal mode", "mode", cfg.Mode)
		return ""
	}
}

// recordRoundDeal 记录本局实际发出的完整牌堆：所有房间落库，测试房额外写 Redis 发牌日志。
// 落库格式按「庄家/下家/上家」三家 20 张相对排列，二人房牌墙长度不同，跳过以避免后台导入错位。
func (r *Room) recordRoundDeal(preset string) {
	if r.maxPlayers != defaultMaxPlayers {
		return
	}
	if r.engine == nil || r.roundID == "" {
		return
	}
	deck := r.engine.InitialDeck()
	if len(deck) != 80 {
		return
	}
	dealer := r.engine.DealerSeat()
	// 统一存成「庄家/下家/上家」相对排列，后台复用时按新庄家旋转。
	deck = game.RelativeDeck(deck, dealer)
	deckHash := game.DeckHash(deck)
	cards, err := json.Marshal(deck)
	if err != nil {
		r.log.Warn("failed to marshal round deal", "error", err)
		return
	}
	if store := r.opts.RoundDeals; store != nil {
		deal := database.RoundDeal{
			RoundID: r.roundID, RoomID: r.id, DealerSeat: dealer,
			Cards: cards, DeckHash: deckHash,
		}
		log := r.log
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), testDealTimeout)
			defer cancel()
			if err := store.SaveRoundDeal(ctx, deal); err != nil {
				log.Warn("failed to save round deal", "round_id", deal.RoundID, "error", err)
			}
		}()
	}
	if !r.isTest {
		return
	}
	if store := r.opts.TestDeals; store != nil {
		entry := testcfg.DealLogEntry{
			RoundID: r.roundID, Round: r.round, Dealer: dealer,
			Preset: preset, DeckHash: deckHash, At: r.opts.Now(),
		}
		log := r.log
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), testDealTimeout)
			defer cancel()
			if err := store.AppendDealLog(ctx, r.id, entry); err != nil {
				log.Warn("failed to append test deal log", "room_id", r.id, "error", err)
			}
		}()
	}
}
