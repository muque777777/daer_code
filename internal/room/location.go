package room

import "math"

const (
	// locationConflictMeters 是判定"位置相近"的距离阈值（米）。
	locationConflictMeters = 200.0
	// locationMaxJumpMeters 是同一玩家短时间内允许的坐标跳变上限，超过视为异常上报。
	locationMaxJumpMeters = 2000.0
)

// validCoords 校验经纬度是否在合法范围内；(0,0) 或 NaN/Inf 视为未提供。
func validCoords(lat, lng float64) bool {
	if math.IsNaN(lat) || math.IsNaN(lng) || math.IsInf(lat, 0) || math.IsInf(lng, 0) {
		return false
	}
	if lat < -90 || lat > 90 || lng < -180 || lng > 180 {
		return false
	}
	if lat == 0 && lng == 0 {
		return false
	}
	return true
}

// haversineMeters 返回两点间的大圆距离（米）。
func haversineMeters(lat1, lng1, lat2, lng2 float64) float64 {
	const earthRadius = 6371000.0
	toRad := func(deg float64) float64 { return deg * math.Pi / 180 }
	dLat := toRad(lat2 - lat1)
	dLng := toRad(lng2 - lng1)
	a := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(toRad(lat1))*math.Cos(toRad(lat2))*math.Sin(dLng/2)*math.Sin(dLng/2)
	return 2 * earthRadius * math.Asin(math.Min(1, math.Sqrt(a)))
}

// locationPair 是一对位置相近的玩家。
type locationPair struct {
	a string
	b string
}
