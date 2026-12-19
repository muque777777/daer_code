// Package protoconv 集中实现引擎模型与 protobuf 协议之间的转换，
// 供 rpc 层与 match 层共用，避免同一转换出现多份实现。
package protoconv

import (
	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/game"
)

// CardFromProto 把协议牌转换为引擎牌；空指针返回零值牌。
// 客户端不能指定二维码标记，一律忽略服务端专属的 qr 字段。
func CardFromProto(c *daerapi.Card) game.Card {
	if c == nil {
		return game.Card{}
	}
	return game.Card{Suit: game.Suit(c.GetSuit()), Rank: game.Rank(c.GetRank())}
}

// CardToProto 把引擎牌转换为协议牌。
func CardToProto(c game.Card) *daerapi.Card {
	return &daerapi.Card{Suit: daerapi.Suit(c.Suit), Rank: int32(c.Rank), Qr: c.QR}
}

// CardsToProto 批量转换牌。
func CardsToProto(cards []game.Card) []*daerapi.Card {
	out := make([]*daerapi.Card, 0, len(cards))
	for _, c := range cards {
		out = append(out, CardToProto(c))
	}
	return out
}

// MeldToProto 把引擎组合转换为协议组合。
func MeldToProto(m game.Meld) *daerapi.Meld {
	out := &daerapi.Meld{Kind: daerapi.MeldKind(m.Kind), FromSeat: int32(m.FromSeat)}
	for _, c := range m.Cards {
		out.Cards = append(out.Cards, CardToProto(c))
	}
	return out
}

// RuleConfigFromProto 把协议规则转换为引擎规则；nil 返回零值（由调用方兜底默认规则）。
func RuleConfigFromProto(r *daerapi.GameRuleConfig) game.RuleConfig {
	if r == nil {
		return game.RuleConfig{}
	}
	specialPlays := make([]game.SpecialPlay, len(r.GetSpecialPlays()))
	for i, play := range r.GetSpecialPlays() {
		specialPlays[i] = game.SpecialPlay(play)
	}
	return game.RuleConfig{
		Region:         game.Region(r.GetRegion()),
		MaxPlayers:     int(r.GetMaxPlayers()),
		BaseMode:       game.BaseMode(r.GetBaseMode()),
		BaseScore:      int(r.GetBaseScore()),
		Cap:            int(r.GetScoreCap()),
		QiaLuan:        game.QiaLuanMode(r.GetQiaLuanMode()),
		SelfDrawDouble: r.GetSelfDrawDouble(),
		DiscardPayAll:  r.GetDiscardPayAll(),
		BottomReveal:   game.BottomReveal(r.GetBottomReveal()),
		SpecialPlays:   specialPlays,
	}
}

// RuleConfigToProto 把引擎规则转换为协议规则。
func RuleConfigToProto(cfg game.RuleConfig) *daerapi.GameRuleConfig {
	out := &daerapi.GameRuleConfig{
		Region:         daerapi.Region(cfg.Region),
		MaxPlayers:     int32(cfg.MaxPlayers),
		BaseMode:       daerapi.BaseMode(cfg.BaseMode),
		BaseScore:      int32(cfg.BaseScore),
		ScoreCap:       int32(cfg.Cap),
		QiaLuanMode:    daerapi.QiaLuanMode(cfg.QiaLuan),
		SelfDrawDouble: cfg.SelfDrawDouble,
		DiscardPayAll:  cfg.DiscardPayAll,
		BottomReveal:   daerapi.BottomReveal(cfg.BottomReveal),
	}
	for _, play := range cfg.SpecialPlays {
		out.SpecialPlays = append(out.SpecialPlays, daerapi.SpecialPlay(play))
	}
	return out
}

// RecommendationToProto 把引擎推荐转换为协议；nil 返回 nil。
func RecommendationToProto(rec *game.Recommendation) *daerapi.ActionRecommendation {
	if rec == nil {
		return nil
	}
	out := &daerapi.ActionRecommendation{
		Action: rec.Action,
		Reason: rec.Reason,
		Score:  int32(rec.Score),
	}
	if rec.Card.Valid() {
		out.Card = CardToProto(rec.Card)
	}
	for _, c := range rec.Cards {
		out.Cards = append(out.Cards, CardToProto(c))
	}
	for _, c := range rec.CompareCards {
		out.CompareCards = append(out.CompareCards, CardToProto(c))
	}
	return out
}

// ClaimOptionsToProto 把引擎可选吃碰招胡转换为协议。
func ClaimOptionsToProto(opts *game.ClaimOptions) *daerapi.ClaimOptions {
	if opts == nil {
		return nil
	}
	out := &daerapi.ClaimOptions{
		CanHu: opts.CanHu, CanPeng: opts.CanPeng, CanZhao: opts.CanZhao,
		CanChi: opts.CanChi, MustClaim: opts.MustClaim,
	}
	for i, pair := range opts.ChiOptions {
		option := &daerapi.ChiOption{
			First: CardToProto(pair[0]), Second: CardToProto(pair[1]),
		}
		if i < len(opts.ChiCompareOptions) {
			for _, compare := range opts.ChiCompareOptions[i] {
				item := &daerapi.ChiCompareOption{}
				for _, card := range compare {
					item.Cards = append(item.Cards, CardToProto(card))
				}
				option.CompareOptions = append(option.CompareOptions, item)
			}
		}
		out.ChiOptions = append(out.ChiOptions, option)
	}
	return out
}
