package match

import (
	"encoding/json"
	"sort"
	"time"

	daerapi "github.com/muque777777/daer_code/api"
	roompkg "github.com/muque777777/daer_code/internal/room"
)

// resetSessionState 清理单场对局状态，使房间可以重新准备并开始新一场。
func (s *roomState) resetSessionState() {
	s.Round = 0
	s.NextDealer = dealerSeat
	s.FinalRound = false
	s.RoundSettled = false
	s.lastResultSeq = 0
	for seat := range s.TotalDeltas {
		s.TotalDeltas[seat] = 0
	}
	for _, p := range s.Players {
		p.Ready = false
	}
	s.Engine = nil
	s.RoundID = ""
	s.RoundStartedAt = time.Time{}
	s.RoundPersisted = true
	s.roundEnqueued = false
	s.clearReservations()
	s.Status = roompkg.StatusWaiting
	s.lastActionAt = time.Now()
}

// pauseMissingPlayers 局间缺员时回到等待阶段等待补位：保留本场局序号与累计分，
// 仅清空准备状态与已结束的引擎，补位后继续本场。
func (s *roomState) pauseMissingPlayers() {
	for _, p := range s.Players {
		p.Ready = false
	}
	s.Engine = nil
	s.RoundID = ""
	s.RoundStartedAt = time.Time{}
	s.RoundPersisted = true
	s.roundEnqueued = false
	s.Status = roompkg.StatusWaiting
	s.lastActionAt = time.Now()
}

func (s *roomState) canContinue() bool {
	return s.Round < s.Rounds && len(s.Players) >= minPlayersToStart
}

// accumulateDeltas 把本局得失分累加到本场总分。
func accumulateDeltas(total, deltas []int) {
	for seat, delta := range deltas {
		if seat < len(total) {
			total[seat] += delta
		}
	}
}

func intsToInt32(values []int) []int32 {
	result := make([]int32, len(values))
	for i, value := range values {
		result[i] = int32(value)
	}
	return result
}

// actionDeadline 返回房间无行动自动解散的时间点。
func (s *roomState) actionDeadline() time.Time {
	if s.lastActionAt.IsZero() {
		return time.Time{}
	}
	return s.lastActionAt.Add(inactivityTimeout)
}

func (s *roomState) allReady() bool {
	if len(s.Players) < minPlayersToStart {
		return false
	}
	for _, p := range s.Players {
		if !p.Ready {
			return false
		}
	}
	return true
}

func (s *roomState) playerList() []*daerapi.RoomPlayer {
	players := make([]*player, 0, len(s.Players))
	for _, p := range s.Players {
		players = append(players, p)
	}
	sort.Slice(players, func(i, j int) bool {
		return players[i].Seat < players[j].Seat
	})

	result := make([]*daerapi.RoomPlayer, 0, len(players))
	for _, p := range players {
		result = append(result, &daerapi.RoomPlayer{
			UserId:            p.UserID,
			Username:          p.Username,
			Nickname:          p.Nickname,
			Ready:             p.Ready,
			Seat:              int32(p.Seat),
			LocationConfirmed: s.LocationConfirmed[p.UserID],
		})
	}
	return result
}

// nextAvailableSeat 返回当前未被占用的最小座位号，避免玩家离开后座位空洞导致座位越界。
// 牌局中离场玩家保留的座位不会被分配给他人。
func (s *roomState) nextAvailableSeat() int {
	used := make(map[int]bool, len(s.Players)+len(s.reservedSeats))
	for _, p := range s.Players {
		used[p.Seat] = true
	}
	for _, seat := range s.reservedSeats {
		used[seat] = true
	}
	for seat := 0; seat < s.MaxPlayers; seat++ {
		if !used[seat] {
			return seat
		}
	}
	return -1
}

// reserveSeat 记录牌局中离场玩家的原座位，供其重新进入时恢复。
func (s *roomState) reserveSeat(userID string, seat int) {
	if userID == "" || seat < 0 || seat >= s.MaxPlayers {
		return
	}
	if s.reservedSeats == nil {
		s.reservedSeats = make(map[string]int)
	}
	s.reservedSeats[userID] = seat
}

// reservedSeat 返回该玩家保留的座位。
func (s *roomState) reservedSeat(userID string) (int, bool) {
	seat, ok := s.reservedSeats[userID]
	return seat, ok
}

// clearReservedSeat 在玩家恢复座位后清除保留记录。
func (s *roomState) clearReservedSeat(userID string) {
	delete(s.reservedSeats, userID)
}

// clearReservations 在一场对局重置时清空所有座位保留。
func (s *roomState) clearReservations() {
	s.reservedSeats = nil
}

// userIDsBySeat 按座位顺序返回玩家 user_id，长度等于房间最大人数（不足处为空串）。
func (s *roomState) userIDsBySeat() []string {
	ids := make([]string, s.MaxPlayers)
	for _, p := range s.Players {
		if p.Seat >= 0 && p.Seat < len(ids) {
			ids[p.Seat] = p.UserID
		}
	}
	return ids
}

func (s *roomState) firstUserID() string {
	var first *player
	for _, p := range s.Players {
		if first == nil || p.Seat < first.Seat {
			first = p
		}
	}
	if first == nil {
		return ""
	}
	return first.UserID
}

func (s *roomState) label() string {
	data, err := json.Marshal(roompkg.Label{
		RoomID:         s.RoomID,
		OwnerID:        s.OwnerID,
		GameMode:       s.GameMode,
		MaxPlayers:     s.MaxPlayers,
		BaseScore:      s.BaseScore,
		Rounds:         s.Rounds,
		Status:         s.Status,
		BaseMode:       int(s.Rules.BaseMode),
		ScoreCap:       s.Rules.Cap,
		QiaLuanMode:    int(s.Rules.QiaLuan),
		SelfDrawDouble: s.Rules.SelfDrawDouble,
		DiscardPayAll:  s.Rules.DiscardPayAll,
		SpecialPlays:   specialPlaysToInts(s.Rules.SpecialPlays),
		CompetitionID:  s.CompetitionID,
	})
	if err != nil {
		return ""
	}
	return string(data)
}
