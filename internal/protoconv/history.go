package protoconv

import (
	"encoding/json"

	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/game"
	"github.com/muque777777/daer_code/pkg/database"
)

// RoundSummaryToProto 把单局摘要转换为协议。
func RoundSummaryToProto(s database.RoundSummary) *daerapi.GameHistoryRound {
	return &daerapi.GameHistoryRound{
		RoundId: s.RoundID, RoomId: s.RoomID, CompetitionId: s.CompetitionID, GameMode: s.GameMode,
		Round: int32(s.RoundNo), Rounds: int32(s.RoundsTotal), Reason: s.Reason,
		WinnerSeat: int32(s.WinnerSeat), MySeat: int32(s.MySeat), MyDelta: int32(s.MyDelta),
		MyMatchTotal: int32(s.MyMatchTot), FinalRound: s.FinalRound, FinishedAt: s.FinishedAt.Unix(),
	}
}

// historyCard 是行牌记录中卡牌的 JSON 结构。
type historyCard struct {
	Suit int `json:"suit"`
	Rank int `json:"rank"`
}

// CardsJSON 把引擎牌序列化为历史记录中的卡牌 JSON。
func CardsJSON(cards []game.Card) string {
	items := make([]historyCard, 0, len(cards))
	for _, card := range cards {
		items = append(items, historyCard{Suit: int(card.Suit), Rank: int(card.Rank)})
	}
	data, err := json.Marshal(items)
	if err != nil {
		return "[]"
	}
	return string(data)
}

// DecodeHistoryCards 把历史记录中的卡牌 JSON 解析为协议牌。
func DecodeHistoryCards(raw string) []*daerapi.Card {
	var items []historyCard
	if err := json.Unmarshal([]byte(raw), &items); err != nil {
		return nil
	}
	cards := make([]*daerapi.Card, 0, len(items))
	for _, item := range items {
		cards = append(cards, &daerapi.Card{Suit: daerapi.Suit(item.Suit), Rank: int32(item.Rank)})
	}
	return cards
}
