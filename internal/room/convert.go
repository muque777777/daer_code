package room

import (
	"sort"

	"google.golang.org/protobuf/proto"

	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/game"
	"github.com/muque777777/daer_code/internal/protoconv"
)

// roomStateProto 构建房间全量状态。
func (r *Room) roomStateProto() *daerapi.RoomState {
	members := make([]*member, 0, len(r.members))
	for _, m := range r.members {
		members = append(members, m)
	}
	sort.Slice(members, func(i, j int) bool { return members[i].seat < members[j].seat })

	players := make([]*daerapi.RoomPlayer, 0, len(members))
	for _, m := range members {
		var offlineDeadlineMs int64
		if m.conn == nil && !m.left && !m.offlineSince.IsZero() {
			deadline := m.offlineSince.Add(r.opts.OfflineGrace)
			if !r.recoveringUntil.IsZero() {
				if recoverDeadline := r.recoveringUntil.Add(r.opts.OfflineGrace); deadline.Before(recoverDeadline) {
					deadline = recoverDeadline
				}
			}
			offlineDeadlineMs = deadline.UnixMilli()
		}
		players = append(players, &daerapi.RoomPlayer{
			UserId:    m.userID,
			Nickname:  m.nickname,
			AvatarUrl: m.avatarURL,
			// 未上报坐标、匹配房或未处于冲突中时视为已完成确认。
			LocationConfirmed: r.isMatch || !m.located || !r.locationInvolvedLocked(m.userID) || m.confirmed,
			Ready:             m.ready,
			Seat:              proto.Int32(int32(m.seat)),
			Trustee:           m.trusteeActive(),
			TrusteeMode:       m.trusteeMode,
			OfflineDeadlineMs: offlineDeadlineMs,
			Left:              m.left,
			JoinSource:        m.joinSource,
			InviterNickname:   m.inviterNickname,
		})
	}

	conflicts := make([]*daerapi.LocationConflict, 0, len(r.locationPairs))
	involved := make(map[string]bool, len(r.locationPairs)*2)
	// 匹配房不做防作弊，不输出任何位置冲突数据。
	if !r.isMatch {
		for _, p := range r.locationPairs {
			conflicts = append(conflicts, &daerapi.LocationConflict{UserIdA: p.a, UserIdB: p.b})
			involved[p.a] = true
			involved[p.b] = true
		}
	}
	conflictLocations := make([]*daerapi.PlayerLocation, 0, len(involved))
	allLocations := make([]*daerapi.PlayerLocation, 0, len(members))
	if !r.isMatch {
		for _, m := range members {
			if !m.located {
				continue
			}
			allLocations = append(allLocations, &daerapi.PlayerLocation{UserId: m.userID, Lat: m.lat, Lng: m.lng})
			if involved[m.userID] {
				conflictLocations = append(conflictLocations, &daerapi.PlayerLocation{UserId: m.userID, Lat: m.lat, Lng: m.lng})
			}
		}
	}

	var dissolveVote *daerapi.DissolveVote
	if r.dissolveVote != nil {
		pending := make([]int32, 0, len(members))
		for _, m := range members {
			if m.conn != nil && !r.dissolveVote.agree[m.seat] {
				pending = append(pending, int32(m.seat))
			}
		}
		dissolveVote = &daerapi.DissolveVote{
			InitiatorSeat: int32(r.dissolveVote.initiatorSeat),
			AgreeSeats:    intsToInt32(r.agreedSeatsLocked()),
			PendingSeats:  pending,
		}
	}

	var kickVote *daerapi.KickVote
	if r.kickVote != nil {
		pending := make([]int32, 0, len(members))
		for _, m := range members {
			// 目标没有投票权，不计入待表决。
			if m.userID == r.kickVote.targetUserID {
				continue
			}
			if !r.kickVote.agree[m.seat] {
				pending = append(pending, int32(m.seat))
			}
		}
		kickVote = &daerapi.KickVote{
			InitiatorSeat: int32(r.kickVote.initiatorSeat),
			TargetSeat:    int32(r.kickVote.targetSeat),
			TargetUserId:  r.kickVote.targetUserID,
			AgreeSeats:    intsToInt32(r.kickAgreedSeatsLocked()),
			PendingSeats:  pending,
		}
	}

	var waitDeadlineMs int64
	if r.isMatch && r.status == StatusWaiting && !r.waitDeadline.IsZero() {
		waitDeadlineMs = r.waitDeadline.UnixMilli()
	}
	state := &daerapi.RoomState{
		RoomId:                 r.id,
		OwnerId:                r.ownerID,
		GameMode:               r.gameMode,
		CompetitionId:          r.competitionID,
		MaxPlayers:             int32(r.maxPlayers),
		BaseScore:              int32(r.rules.BaseScore),
		Rounds:                 int32(r.rounds),
		Status:                 r.status,
		Players:                players,
		Rules:                  protoconv.RuleConfigToProto(r.rules),
		CurrentRound:           int32(r.round),
		TotalDeltas:            intsToInt32(r.totalDeltas),
		ActionDeadlineAt:       r.lastActionAt.Add(inactivityTimeout).Unix(),
		LocationConflicts:      conflicts,
		LocationConfirmPending: int32(r.locationPendingLocked()),
		ConflictLocations:      conflictLocations,
		Locations:              allLocations,
		ProtocolVersion:        daerapi.ProtocolVersion,
		DissolveVote:           dissolveVote,
		Matchmaking:            r.isMatch,
		Training:               r.training,
		WaitDeadlineMs:         waitDeadlineMs,
		KickVote:               kickVote,
	}
	if !r.voteCooldownUntil.IsZero() {
		state.VoteCooldownUntilMs = r.voteCooldownUntil.UnixMilli()
	}
	return state
}

// gameStartProto 构建开局广播。
func (r *Room) gameStartProto() *daerapi.GameStartEvent {
	return &daerapi.GameStartEvent{
		RoomId:          r.id,
		GameMode:        r.gameMode,
		BaseScore:       int32(r.rules.BaseScore),
		Rounds:          int32(r.rounds),
		Players:         r.roomStateProto().Players,
		StartedAt:       r.opts.Now().Unix(),
		Rules:           protoconv.RuleConfigToProto(r.rules),
		CurrentRound:    int32(r.round),
		TotalDeltas:     intsToInt32(r.totalDeltas),
		RoundId:         r.roundID,
		ProtocolVersion: daerapi.ProtocolVersion,
	}
}

// mapSnapshotSeats 把引擎座位视角的牌局快照换算成房间座位视角；非四人房原样返回。
// 四人房轮空玩家的 SelfSeat 保持 -1，前端据此显示「本局轮空」。
func (r *Room) mapSnapshotSeats(snap game.Snapshot) game.Snapshot {
	if !r.fourPlayerRoom() {
		return snap
	}
	snap.CurrentSeat = r.roomSeatOf(snap.CurrentSeat)
	snap.DealerSeat = r.roomSeatOf(snap.DealerSeat)
	if snap.LastDiscardSeat >= 0 {
		snap.LastDiscardSeat = r.roomSeatOf(snap.LastDiscardSeat)
	}
	snap.SelfSeat = r.roomSeatOf(snap.SelfSeat)
	if snap.ObservedHand != nil {
		observed := *snap.ObservedHand
		observed.Seat = r.roomSeatOf(observed.Seat)
		observed.Cards = append([]game.Card(nil), observed.Cards...)
		snap.ObservedHand = &observed
	}
	// 快照的 Players 可能与其他座位共用底层数组，映射前必须深拷贝，避免污染公共快照。
	players := make([]game.PlayerSnapshot, len(snap.Players))
	for i, p := range snap.Players {
		p.Seat = r.roomSeatOf(p.Seat)
		if len(p.Melds) > 0 {
			melds := make([]game.Meld, len(p.Melds))
			copy(melds, p.Melds)
			for j := range melds {
				if melds[j].FromSeat >= 0 {
					melds[j].FromSeat = r.roomSeatOf(melds[j].FromSeat)
				}
			}
			p.Melds = melds
		}
		players[i] = p
	}
	snap.Players = players
	return snap
}

// gameStateProto 把某个座位的牌局快照转换为下发协议。
func (r *Room) gameStateProto(snap game.Snapshot) *daerapi.GameState {
	snap = r.mapSnapshotSeats(snap)
	gs := &daerapi.GameState{
		RoomId: r.id, Phase: snap.Phase, CurrentSeat: proto.Int32(int32(snap.CurrentSeat)),
		DealerSeat: int32(snap.DealerSeat), WallRemain: int32(snap.WallRemain),
		LastDiscardSeat: int32(snap.LastDiscardSeat), SelfSeat: proto.Int32(int32(snap.SelfSeat)),
		LastCardIsDraw: snap.LastCardIsDraw, DrawAckRequired: snap.DrawAckRequired,
		ClaimOptions:      protoconv.ClaimOptionsToProto(snap.ClaimOptions),
		ResultSeq:         int32(snap.ResultSeq),
		SelfCanSpecialWin: snap.SelfCanSpecialWin,
		SelfCanDeclareBao: snap.SelfCanDeclareBao,
		Recommendation:    protoconv.RecommendationToProto(snap.Recommendation),
		ProtocolVersion:   daerapi.ProtocolVersion,
	}
	if snap.CircleCard.Valid() {
		gs.CircleCard = protoconv.CardToProto(snap.CircleCard)
	}
	if snap.BottomCard.Valid() {
		gs.BottomCard = protoconv.CardToProto(snap.BottomCard)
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
	if snap.ObservedHand != nil {
		gs.ObservedHand = &daerapi.GameObservedHand{
			Seat:  int32(snap.ObservedHand.Seat),
			Cards: protoconv.CardsToProto(snap.ObservedHand.Cards),
		}
	}
	for _, p := range snap.Players {
		gp := &daerapi.GamePlayerState{
			Seat: int32(p.Seat), UserId: p.UserID, HandCount: int32(p.HandCount),
			IsDealer: p.IsDealer, HasEntered: p.HasEntered, NoChi: p.NoChi,
			NoPeng: p.NoPeng, ZhaoCount: int32(p.ZhaoCount),
			QuadActionCount: int32(p.QuadActionCount), Out: p.Out,
			Bao: p.Bao, DeclareResponded: p.DeclareResponded,
		}
		gp.Hand = protoconv.CardsToProto(p.Hand)
		gs.Players = append(gs.Players, gp)
	}
	gs.Table = &daerapi.GameTable{Seats: buildGameTableProto(snap.Players)}
	if (snap.Phase == game.PhaseDeclaring.String() || snap.Phase == game.PhaseDealerBao.String()) &&
		!snap.DeclareExpiry.IsZero() {
		gs.DeclareDeadlineMs = snap.DeclareExpiry.UnixMilli()
	}
	if snap.Phase == game.PhaseClaiming.String() && !snap.ClaimExpiry.IsZero() {
		gs.ClaimDeadlineMs = snap.ClaimExpiry.UnixMilli()
	} else if snap.Phase == game.PhasePlaying.String() && !snap.ActionExpiry.IsZero() {
		gs.ClaimDeadlineMs = snap.ActionExpiry.UnixMilli()
	}
	gs.ActionDeadlineAt = r.lastActionAt.Add(inactivityTimeout).Unix()
	return gs
}

// gameSnapshotForMember 统一构造实时广播与进房/重连使用的分座位私有快照。
// 四人房醒家使用独立观察字段查看庄家暗手，普通玩家仍只收到自己的私有字段。
func (r *Room) gameSnapshotForMember(base game.Snapshot, m *member) game.Snapshot {
	engineSeat := r.engineSeatOf(m.seat)
	if r.fourPlayerRoom() && engineSeat < 0 {
		return r.engine.WithAwake(base)
	}
	return r.engine.WithSeat(base, engineSeat)
}

// buildGameTableProto 构建全桌公共牌河、副露与翻牌。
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

// resultView 把引擎结算结果换算成房间座位视角。
// 四人房把胡牌/点炮/查叫/爆牌等座位字段映射回房间座位，并补齐轮空座位的得失分。
func (r *Room) resultView(res *game.RoundResult) *game.RoundResult {
	if res == nil || !r.fourPlayerRoom() {
		return res
	}
	view := *res
	view.WinnerSeat = r.roomSeatOf(res.WinnerSeat)
	if res.DiscarderSeat >= 0 {
		view.DiscarderSeat = r.roomSeatOf(res.DiscarderSeat)
	}
	// 四人房换庄与三人房一致：按引擎给出的下局庄家回映房间座位（连庄/顺移下家）。
	if res.NextDealerSeat >= 0 {
		view.NextDealerSeat = r.roomSeatOf(res.NextDealerSeat)
	}
	view.TotalDeltas = r.expandDeltas(res.TotalDeltas)
	view.Score.Deltas = r.expandDeltas(res.Score.Deltas)
	view.TingSeats = r.mapSeats(res.TingSeats)
	view.BaoSeats = r.mapSeats(res.BaoSeats)
	if len(res.ReadyDetails) > 0 {
		details := make([]game.ReadyDetail, len(res.ReadyDetails))
		copy(details, res.ReadyDetails)
		for i := range details {
			details[i].Seat = r.roomSeatOf(details[i].Seat)
		}
		view.ReadyDetails = details
	}
	r.applyAwakeSettlement(&view)
	return &view
}

// applyAwakeSettlement 按兴文四人房规则把醒家（轮空者）得失分并入结算。
// 醒家是收钱方：胡牌时由胡牌者支付一份，荒庄时三名上桌者各支付一份。
func (r *Room) applyAwakeSettlement(view *game.RoundResult) {
	if view == nil || !r.fourPlayerRoom() || !r.rules.IsXingwen() {
		return
	}
	awakeSeat := (r.roundDealer + 2) % r.maxPlayers
	activeSeats := make([]int, 0, 3)
	for engineSeat := 0; engineSeat < 3; engineSeat++ {
		if roomSeat := r.roomSeatOf(engineSeat); roomSeat >= 0 {
			activeSeats = append(activeSeats, roomSeat)
		}
	}
	awake := game.ComputeAwakeSettlement(r.rules, view, awakeSeat, activeSeats)
	if awake == nil || awake.Points <= 0 {
		return
	}
	applyDelta := func(deltas []int) {
		if awake.Seat < 0 || awake.Seat >= len(deltas) {
			return
		}
		for _, payer := range awake.Payers {
			if payer < 0 || payer >= len(deltas) || payer == awake.Seat {
				continue
			}
			deltas[payer] -= awake.Points
			deltas[awake.Seat] += awake.Points
		}
	}
	applyDelta(view.Score.Deltas)
	applyDelta(view.TotalDeltas)
	view.Awake = awake
}

// expandDeltas 把引擎三座位的得失分扩展成房间座位数组，轮空座位先补 0，醒家得分由 applyAwakeSettlement 并入。
func (r *Room) expandDeltas(engineDeltas []int) []int {
	if !r.fourPlayerRoom() {
		return engineDeltas
	}
	out := make([]int, r.maxPlayers)
	for engineSeat, delta := range engineDeltas {
		if roomSeat := r.roomSeatOf(engineSeat); roomSeat >= 0 {
			out[roomSeat] = delta
		}
	}
	return out
}

// mapSeats 把引擎座位列表映射为房间座位列表。
func (r *Room) mapSeats(seats []int) []int {
	if !r.fourPlayerRoom() {
		return seats
	}
	out := make([]int, 0, len(seats))
	for _, seat := range seats {
		if mapped := r.roomSeatOf(seat); mapped >= 0 {
			out = append(out, mapped)
		}
	}
	return out
}

// gameResultProto 构建结算广播。
func (r *Room) gameResultProto(res *game.RoundResult) *daerapi.GameResult {
	matchTotals := r.totalDeltas
	if !r.roundSettled {
		matchTotals = append([]int(nil), r.totalDeltas...)
		accumulateDeltas(matchTotals, res.TotalDeltas)
	}
	gr := &daerapi.GameResult{
		RoomId: r.id, Reason: res.Reason, WinnerSeat: int32(res.WinnerSeat),
		DiscarderSeat: int32(res.DiscarderSeat), HuShu: int32(res.HuShu),
		Fan: int32(res.Score.Fan), Points: int32(res.Score.Points),
		QiaHu: res.Score.QiaHu, LuanHu: res.Score.LuanHu, ResultSeq: int32(res.Seq),
		NextDealerSeat: int32(res.NextDealerSeat), Patterns: append([]string(nil), res.Score.Patterns...),
		RedCount: int32(res.Score.RedCount), Tier: res.Score.Tier,
		Special: res.Score.Special,
		Round:   int32(r.round), FinalRound: r.finalRound,
		MatchTotalDeltas: intsToInt32(matchTotals), RoundId: r.roundID,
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
	if res.Score.BottomCard.Valid() {
		gr.BottomCard = protoconv.CardToProto(res.Score.BottomCard)
	}
	return gr
}

// snapshotProto 构建进房/重连的一次性全量快照。
func (r *Room) snapshotProto(m *member) *daerapi.RoomSnapshot {
	snapshot := &daerapi.RoomSnapshot{
		Room:            r.roomStateProto(),
		ProtocolVersion: daerapi.ProtocolVersion,
	}
	if r.engine != nil {
		snapshot.HasGame = true
		base := r.engine.SnapshotCommon()
		snapshot.Game = r.gameStateProto(r.gameSnapshotForMember(base, m))
		if r.engine.Phase() == game.PhaseFinished {
			if res := r.engine.Result(); res != nil {
				snapshot.HasResult = true
				snapshot.Result = r.gameResultProto(r.resultView(res))
			}
		}
	}
	if r.lastSession != nil {
		snapshot.HasLastSession = true
		snapshot.LastSession = r.lastSession
	}
	return snapshot
}

func intsToInt32(values []int) []int32 {
	result := make([]int32, len(values))
	for i, value := range values {
		result[i] = int32(value)
	}
	return result
}

func accumulateDeltas(total, deltas []int) {
	for seat, delta := range deltas {
		if seat < len(total) {
			total[seat] += delta
		}
	}
}
