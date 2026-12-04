package match

import (
	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/game"
	"github.com/muque777777/daer_code/internal/protoconv"
)

// buildGameStateProto 把某个座位的牌局快照转换为下发协议。
func buildGameStateProto(room *roomState, snap game.Snapshot) *daerapi.GameState {
	gs := &daerapi.GameState{
		RoomId: room.RoomID, Phase: snap.Phase, CurrentSeat: int32(snap.CurrentSeat),
		DealerSeat: int32(snap.DealerSeat), WallRemain: int32(snap.WallRemain),
		LastDiscardSeat: int32(snap.LastDiscardSeat), SelfSeat: int32(snap.SelfSeat),
		LastCardIsDraw: snap.LastCardIsDraw, DrawAckRequired: snap.DrawAckRequired,
		ClaimOptions: protoconv.ClaimOptionsToProto(snap.ClaimOptions), ResultSeq: int32(snap.ResultSeq),
		SelfCanSpecialWin: snap.SelfCanSpecialWin,
		SelfCanDeclareBao: snap.SelfCanDeclareBao,
		Recommendation:    protoconv.RecommendationToProto(snap.Recommendation),
		ProtocolVersion:   daerapi.ProtocolVersion,
	}
	if snap.ExposedWallCard.Valid() {
		gs.ExposedWallCard = protoconv.CardToProto(snap.ExposedWallCard)
	}
	if snap.CircleCard.Valid() {
		gs.CircleCard = protoconv.CardToProto(snap.CircleCard)
	}
	for _, c := range snap.LastDiscard {
		gs.LastDiscard = append(gs.LastDiscard, protoconv.CardToProto(c))
	}
	for _, c := range snap.SelfHand {
		gs.SelfHand = append(gs.SelfHand, protoconv.CardToProto(c))
	}
	for _, c := range snap.SelfQuadCards {
		gs.SelfQuadCards = append(gs.SelfQuadCards, protoconv.CardToProto(c))
	}
	for _, p := range snap.Players {
		gp := &daerapi.GamePlayerState{
			Seat: int32(p.Seat), UserId: p.UserID, HandCount: int32(p.HandCount),
			IsDealer: p.IsDealer, HasEntered: p.HasEntered, NoChi: p.NoChi,
			NoPeng: p.NoPeng, ZhaoCount: int32(p.ZhaoCount),
			QuadActionCount: int32(p.QuadActionCount), Out: p.Out,
			Bao: p.Bao, DeclareResponded: p.DeclareResponded,
		}
		// 牌河/副露/翻牌自 v3 起统一在 table.seats 下发，players 内不再重复。
		// 快照已按阶段过滤：仅本局结束公示时 p.Hand 才会被填充。
		gp.Hand = protoconv.CardsToProto(p.Hand)
		gs.Players = append(gs.Players, gp)
	}
	gs.Table = &daerapi.GameTable{Seats: buildGameTableProto(snap.Players)}
	if snap.Phase == game.PhaseDeclaring.String() && !snap.DeclareExpiry.IsZero() {
		gs.DeclareDeadlineMs = snap.DeclareExpiry.UnixMilli()
	}
	if snap.Phase == game.PhaseClaiming.String() && !snap.ClaimExpiry.IsZero() {
		gs.ClaimDeadlineMs = snap.ClaimExpiry.UnixMilli()
	} else if snap.Phase == game.PhasePlaying.String() && !snap.ActionExpiry.IsZero() {
		// 自由出牌阶段同样下发截止时间，客户端按阶段展示响应/行动倒计时。
		gs.ClaimDeadlineMs = snap.ActionExpiry.UnixMilli()
	}
	gs.ActionDeadlineAt = room.actionDeadline().Unix()
	return gs
}

// buildGameTableProto 构建全桌公共牌河/副露/翻牌，按座位顺序下发一次。
func buildGameTableProto(players []game.PlayerSnapshot) []*daerapi.GameSeatTable {
	seats := make([]*daerapi.GameSeatTable, 0, len(players))
	for _, p := range players {
		seat := &daerapi.GameSeatTable{
			Seat:         int32(p.Seat),
			Discards:     protoconv.CardsToProto(p.Discards),
			DiscardTags:  append([]string(nil), p.DiscardTags...),
			ExposedDraws: protoconv.CardsToProto(p.ExposedDraws),
		}
		for _, meld := range p.Melds {
			seat.Melds = append(seat.Melds, protoconv.MeldToProto(meld))
		}
		seats = append(seats, seat)
	}
	return seats
}

func buildGameResultProto(room *roomState, res *game.RoundResult) *daerapi.GameResult {
	// 血战中间胡牌尚未计入房间总分，这里叠加上本局当前进度，保证字段始终"含本局"。
	matchTotals := room.TotalDeltas
	if !room.RoundSettled {
		matchTotals = append([]int(nil), room.TotalDeltas...)
		accumulateDeltas(matchTotals, res.TotalDeltas)
	}
	gr := &daerapi.GameResult{
		RoomId: room.RoomID, Reason: res.Reason, WinnerSeat: int32(res.WinnerSeat),
		DiscarderSeat: int32(res.DiscarderSeat), HuShu: int32(res.HuShu),
		Fan: int32(res.Score.Fan), Points: int32(res.Score.Points),
		QiaHu: res.Score.QiaHu, LuanHu: res.Score.LuanHu, ResultSeq: int32(res.Seq),
		NextDealerSeat: int32(res.NextDealerSeat), Patterns: append([]string(nil), res.Score.Patterns...),
		RedCount: int32(res.Score.RedCount), Tier: res.Score.Tier,
		Special: res.Score.Special, BaoType: res.Score.BaoType,
		Round: int32(room.Round), FinalRound: room.FinalRound,
		MatchTotalDeltas: intsToInt32(matchTotals), RoundId: room.RoundID,
		ProtocolVersion: daerapi.ProtocolVersion,
	}
	switch res.WinType {
	case game.WinSelfDraw:
		gr.WinType = "self_draw"
	case game.WinDiscard:
		gr.WinType = "discard"
	}
	for _, d := range res.Score.Deltas {
		gr.Deltas = append(gr.Deltas, int32(d))
	}
	for _, d := range res.TotalDeltas {
		gr.TotalDeltas = append(gr.TotalDeltas, int32(d))
	}
	for _, seat := range res.TingSeats {
		gr.TingSeats = append(gr.TingSeats, int32(seat))
	}
	for _, seat := range res.BaoSeats {
		gr.BaoSeats = append(gr.BaoSeats, int32(seat))
	}
	// hands 自 v3 起停止填充：本局结束公示的手牌已随结束态 GameState 下发，
	// 客户端请读取 GameState.players[].hand + GameState.table.seats[].exposed_draws。
	if res.Score.BottomCard.Valid() {
		gr.BottomCard = protoconv.CardToProto(res.Score.BottomCard)
	}
	return gr
}
