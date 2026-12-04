package match

import (
	"math"
	"sort"
	"strconv"
	"strings"

	daerapi "github.com/muque777777/daer_code/api"
)

const (
	// sameLocationThresholdMeters 定义“位置相近”的判定半径（米）。
	sameLocationThresholdMeters = 500.0
)

// geoPoint 玩家进房时上报的经纬度。
type geoPoint struct {
	Lat float64
	Lng float64
}

// locationFromMetadata 解析进房 metadata 中的 lat / lng。
// 缺失、非数字、越界或 (0,0) 视为无效，不参与冲突判定。
func locationFromMetadata(metadata map[string]string) (geoPoint, bool) {
	if metadata == nil {
		return geoPoint{}, false
	}
	lat, err := strconv.ParseFloat(strings.TrimSpace(metadata["lat"]), 64)
	if err != nil {
		return geoPoint{}, false
	}
	lng, err := strconv.ParseFloat(strings.TrimSpace(metadata["lng"]), 64)
	if err != nil {
		return geoPoint{}, false
	}
	if math.IsNaN(lat) || math.IsNaN(lng) || math.IsInf(lat, 0) || math.IsInf(lng, 0) {
		return geoPoint{}, false
	}
	if lat < -90 || lat > 90 || lng < -180 || lng > 180 {
		return geoPoint{}, false
	}
	if lat == 0 && lng == 0 {
		return geoPoint{}, false
	}
	return geoPoint{Lat: roundCoordinate(lat), Lng: roundCoordinate(lng)}, true
}

// roundCoordinate 把坐标取整到约 100 米粒度（小数点后 3 位），
// 避免把玩家的精确位置存储并下发给同房其他玩家。
func roundCoordinate(v float64) float64 {
	return math.Round(v*1000) / 1000
}

// distanceMeters 返回两点间的球面距离（Haversine，单位米）。
func distanceMeters(a, b geoPoint) float64 {
	const earthRadius = 6371000.0
	lat1 := a.Lat * math.Pi / 180
	lat2 := b.Lat * math.Pi / 180
	dLat := lat2 - lat1
	dLng := (b.Lng - a.Lng) * math.Pi / 180
	h := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(lat1)*math.Cos(lat2)*math.Sin(dLng/2)*math.Sin(dLng/2)
	return 2 * earthRadius * math.Asin(math.Sqrt(h))
}

// sameLocation 判断两个坐标的直线距离是否在相近半径内。
func sameLocation(a, b geoPoint) bool {
	return distanceMeters(a, b) <= sameLocationThresholdMeters
}

// locationConflictPair 表示一对位置相近的玩家。
type locationConflictPair struct {
	UserIDA string
	UserIDB string
}

// sortedPlayers 按座位号返回玩家，保证冲突输出稳定。
func (s *roomState) sortedPlayers() []*player {
	players := make([]*player, 0, len(s.Players))
	for _, p := range s.Players {
		players = append(players, p)
	}
	sort.Slice(players, func(i, j int) bool { return players[i].Seat < players[j].Seat })
	return players
}

// conflictPairs 返回当前房间的位置相近玩家对。
// 结果按房间状态缓存：玩家集合与坐标不变时，多次广播复用同一次 O(n²) 计算。
func (s *roomState) conflictPairs() []locationConflictPair {
	if s.conflictPairsCache != nil {
		return s.conflictPairsCache
	}
	pairs := s.locationConflictPairs()
	if pairs == nil {
		pairs = []locationConflictPair{}
	}
	s.conflictPairsCache = pairs
	return pairs
}

// invalidateConflictPairs 在玩家集合或坐标变化后使缓存失效。
func (s *roomState) invalidateConflictPairs() {
	s.conflictPairsCache = nil
}

// locationConflictPairs 计算当前在线玩家之间的位置相近关系；缺少坐标的玩家不参与。
func (s *roomState) locationConflictPairs() []locationConflictPair {
	players := s.sortedPlayers()
	pairs := make([]locationConflictPair, 0)
	for i := 0; i < len(players); i++ {
		if players[i].Location == nil {
			continue
		}
		for j := i + 1; j < len(players); j++ {
			if players[j].Location == nil {
				continue
			}
			if sameLocation(*players[i].Location, *players[j].Location) {
				pairs = append(pairs, locationConflictPair{UserIDA: players[i].UserID, UserIDB: players[j].UserID})
			}
		}
	}
	return pairs
}

// locationConflictsProto 转换为 RoomState 下发的冲突列表。
func (s *roomState) locationConflictsProto() []*daerapi.LocationConflict {
	pairs := s.conflictPairs()
	if len(pairs) == 0 {
		return nil
	}
	result := make([]*daerapi.LocationConflict, 0, len(pairs))
	for _, pair := range pairs {
		result = append(result, &daerapi.LocationConflict{UserIdA: pair.UserIDA, UserIdB: pair.UserIDB})
	}
	return result
}

// conflictLocationsProto 返回冲突参与者的坐标（按座位排序、去重），用于前端展示大致位置。
func (s *roomState) conflictLocationsProto() []*daerapi.PlayerLocation {
	involved := make(map[string]bool)
	for _, pair := range s.conflictPairs() {
		involved[pair.UserIDA] = true
		involved[pair.UserIDB] = true
	}
	if len(involved) == 0 {
		return nil
	}
	result := make([]*daerapi.PlayerLocation, 0, len(involved))
	for _, p := range s.sortedPlayers() {
		if !involved[p.UserID] || p.Location == nil {
			continue
		}
		result = append(result, &daerapi.PlayerLocation{
			UserId: p.UserID,
			Lat:    p.Location.Lat,
			Lng:    p.Location.Lng,
		})
	}
	return result
}

// locationGateSatisfied 判断是否满足开局门槛：所有冲突对的双方都已完成确认。
func (s *roomState) locationGateSatisfied() bool {
	for _, pair := range s.conflictPairs() {
		if !s.LocationConfirmed[pair.UserIDA] || !s.LocationConfirmed[pair.UserIDB] {
			return false
		}
	}
	return true
}

// locationPendingCount 返回处于冲突中且仍未确认的在线玩家数。
func (s *roomState) locationPendingCount() int32 {
	pending := make(map[string]bool)
	for _, pair := range s.conflictPairs() {
		if !s.LocationConfirmed[pair.UserIDA] {
			pending[pair.UserIDA] = true
		}
		if !s.LocationConfirmed[pair.UserIDB] {
			pending[pair.UserIDB] = true
		}
	}
	return int32(len(pending))
}

// locationConflictPartners 返回与指定玩家位置相近的其他在线玩家。
func (s *roomState) locationConflictPartners(userID string) []string {
	partners := make([]string, 0)
	for _, pair := range s.conflictPairs() {
		switch userID {
		case pair.UserIDA:
			partners = append(partners, pair.UserIDB)
		case pair.UserIDB:
			partners = append(partners, pair.UserIDA)
		}
	}
	return partners
}

// locationConflictNicknames 按座位顺序返回指定玩家的昵称（昵称为空回退 username / 座位号）。
func (s *roomState) locationConflictNicknames(userIDs ...string) []string {
	want := make(map[string]bool, len(userIDs))
	for _, uid := range userIDs {
		if uid != "" {
			want[uid] = true
		}
	}
	names := make([]string, 0, len(want))
	for _, p := range s.sortedPlayers() {
		if !want[p.UserID] {
			continue
		}
		name := p.Nickname
		if name == "" {
			name = p.Username
		}
		if name == "" {
			name = "玩家" + strconv.Itoa(p.Seat+1)
		}
		names = append(names, name)
	}
	return names
}
