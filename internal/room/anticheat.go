package room

import (
	"context"
	"fmt"
	"net"
	"sort"
	"strings"
	"time"

	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/protocol"
)

// 风控阈值：仅用于提示分级，任何等级都不阻断建房、进房、准备与开局。
const (
	riskMediumScore = 30
	riskHighScore   = 60

	riskSameIPScore           = 40
	riskSameSubnetScore       = 20
	riskGeoScore              = 30
	riskGeoNearScore          = 45
	riskHistoryPairScore      = 25
	riskHistoryConfirmedScore = 10
	riskHistoryConfirmedCap   = 30
	riskHistoryPairMinRooms   = 3

	// riskCacheTTL 是同一对玩家历史比对的缓存有效期，避免重复查库。
	riskCacheTTL = 10 * time.Minute
	// riskEventRecordTTL 是同一对玩家相同信号的落库去重窗口。
	riskEventRecordTTL = 10 * time.Minute
	// riskHistoryTimeout 是历史查询超时；超时只按本地信号提示，不影响进房。
	riskHistoryTimeout = 300 * time.Millisecond
	// riskHistoryDays 是历史比对窗口（天）。
	riskHistoryDays = 7
)

// RiskHistory 提供跨房间的历史比对与风控事件落库；由数据库实现，允许为 nil。
type RiskHistory interface {
	// PairStats 返回两名玩家在最近 days 天内同桌场次数与被确认作弊次数。
	PairStats(ctx context.Context, userA, userB string, days int) (sameRooms, confirmed int, err error)
	// RecordRiskEvent 异步落库一条风控提示记录。
	RecordRiskEvent(ctx context.Context, ev RiskEvent) error
}

// RiskEvent 是一条风控提示记录，仅用于审计，不代表任何处置。
type RiskEvent struct {
	RoomID    string
	SessionID string
	UserA     string
	UserB     string
	Score     int
	Level     int
	Reasons   []string
	DistanceM float64
	SameIP    bool
	IPAMasked string
	IPBMasked string
}

// riskEntry 是房间内一对玩家的风控缓存。
type riskEntry struct {
	localScore  int
	histScore   int
	histReasons []string
	histLoaded  bool
	histAt      time.Time
	loading     bool
	recordedSig string
	recordedAt  time.Time
}

// riskAlert 是一次待广播的提示。
type riskAlert struct {
	a        *member
	b        *member
	score    int
	distance float64
	reasons  []string
}

// assessAntiCheatLocked 计算全房风险并广播提示事件。
// 同步部分只做 O(n²) 的内存计算，历史比对全部异步；匹配房直接跳过。
func (r *Room) assessAntiCheatLocked() {
	if r.isMatch || len(r.members) < 2 {
		return
	}
	if r.risk == nil {
		r.risk = make(map[string]*riskEntry)
	}
	now := r.opts.Now()
	real := make([]*member, 0, len(r.members))
	for _, m := range r.members {
		if !m.isBot {
			real = append(real, m)
		}
	}
	sort.Slice(real, func(i, j int) bool {
		if real[i].seat != real[j].seat {
			return real[i].seat < real[j].seat
		}
		return real[i].userID < real[j].userID
	})

	alerts := make([]riskAlert, 0, 3)
	for i := 0; i < len(real); i++ {
		for j := i + 1; j < len(real); j++ {
			a, b := real[i], real[j]
			key := riskPairKey(a.userID, b.userID)
			entry := r.risk[key]
			if entry == nil {
				entry = &riskEntry{}
				r.risk[key] = entry
			}
			local, reasons, distance := pairLocalRisk(a, b)
			entry.localScore = local
			// 只有本地已命中阈值才触发历史比对，绝大多数进房零 IO。
			if local >= riskMediumScore && r.opts.RiskHistory != nil && (entry.histAt.IsZero() || now.Sub(entry.histAt) > riskCacheTTL) && !entry.loading {
				entry.loading = true
				go r.loadRiskHistory(key, a.userID, b.userID)
			}
			total := local + entry.histScore
			allReasons := append(append([]string{}, reasons...), entry.histReasons...)
			if total < riskMediumScore {
				continue
			}
			alerts = append(alerts, riskAlert{a: a, b: b, score: total, distance: distance, reasons: allReasons})
			sig := riskPairSignature(a, b)
			if entry.recordedSig != sig || now.Sub(entry.recordedAt) > riskEventRecordTTL {
				entry.recordedSig = sig
				entry.recordedAt = now
				r.recordRiskEvent(RiskEvent{
					RoomID:    r.id,
					SessionID: r.sessionID,
					UserA:     a.userID,
					UserB:     b.userID,
					Score:     total,
					Level:     riskLevel(total),
					Reasons:   allReasons,
					DistanceM: distance,
					SameIP:    sameIP(a, b),
					IPAMasked: maskIP(a.clientIP),
					IPBMasked: maskIP(b.clientIP),
				})
			}
		}
	}
	if len(alerts) > 0 {
		r.broadcastRiskAlertsLocked(alerts)
	}
}

// pairLocalRisk 计算一对玩家的本地信号分（IP + 经纬度）。
func pairLocalRisk(a, b *member) (int, []string, float64) {
	score := 0
	var reasons []string
	if a.clientIP != "" && a.clientIP == b.clientIP {
		score += riskSameIPScore
		reasons = append(reasons, "同一网络 IP")
	} else if sameSubnet(a.clientIP, b.clientIP) {
		score += riskSameSubnetScore
		reasons = append(reasons, "同一网络网段")
	}
	var distance float64
	if a.located && b.located {
		distance = haversineMeters(a.lat, a.lng, b.lat, b.lng)
		switch {
		case distance <= 50:
			score += riskGeoNearScore
			reasons = append(reasons, fmt.Sprintf("坐标几乎相同（%.0f 米）", distance))
		case distance <= locationConflictMeters:
			score += riskGeoScore
			reasons = append(reasons, fmt.Sprintf("位置相近（%.0f 米）", distance))
		}
	}
	return score, reasons, distance
}

// loadRiskHistory 在独立协程查询历史比对，结果回投 actor 合并。
func (r *Room) loadRiskHistory(key, userA, userB string) {
	sameRooms, confirmed := 0, 0
	var err error
	if r.opts.RiskHistory != nil {
		ctx, cancel := context.WithTimeout(context.Background(), riskHistoryTimeout)
		sameRooms, confirmed, err = r.opts.RiskHistory.PairStats(ctx, userA, userB, riskHistoryDays)
		cancel()
	}
	_ = r.do(func() {
		entry := r.risk[key]
		if entry == nil {
			return
		}
		entry.loading = false
		if err != nil {
			return
		}
		entry.histLoaded = true
		entry.histAt = r.opts.Now()
		score := 0
		var reasons []string
		if sameRooms >= riskHistoryPairMinRooms {
			score += riskHistoryPairScore
			reasons = append(reasons, fmt.Sprintf("近 %d 天同桌 %d 次", riskHistoryDays, sameRooms))
		}
		if confirmed > 0 {
			bonus := confirmed * riskHistoryConfirmedScore
			if bonus > riskHistoryConfirmedCap {
				bonus = riskHistoryConfirmedCap
			}
			score += bonus
			reasons = append(reasons, fmt.Sprintf("近 %d 天疑似作弊 %d 次", riskHistoryDays, confirmed))
		}
		if score == entry.histScore && strings.Join(reasons, "|") == strings.Join(entry.histReasons, "|") {
			return
		}
		entry.histScore = score
		entry.histReasons = reasons
		r.assessAntiCheatLocked()
	})
}

// recordRiskEvent 异步落库，不阻塞房间 actor。
func (r *Room) recordRiskEvent(ev RiskEvent) {
	if r.opts.RiskHistory == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = r.opts.RiskHistory.RecordRiskEvent(ctx, ev)
	}()
}

// broadcastRiskAlertsLocked 把房间内所有风险提示聚合成一条事件广播。
func (r *Room) broadcastRiskAlertsLocked(alerts []riskAlert) {
	nicknames := make([]string, 0, len(alerts)*2)
	locations := make([]*daerapi.PlayerLocation, 0, len(alerts)*2)
	seen := make(map[string]bool, len(alerts)*2)
	reasonSet := make(map[string]bool)
	reasons := make([]string, 0, 4)
	maxScore := 0
	for _, alert := range alerts {
		if alert.score > maxScore {
			maxScore = alert.score
		}
		for _, m := range []*member{alert.a, alert.b} {
			if !seen[m.userID] {
				seen[m.userID] = true
				nicknames = append(nicknames, m.nickname)
				if m.located {
					locations = append(locations, &daerapi.PlayerLocation{UserId: m.userID, Lat: m.lat, Lng: m.lng})
				}
			}
		}
		for _, reason := range alert.reasons {
			if !reasonSet[reason] {
				reasonSet[reason] = true
				reasons = append(reasons, reason)
			}
		}
	}
	sort.Strings(reasons)
	r.broadcast(protocol.KindRoom, &daerapi.RoomEvent{
		Body: &daerapi.RoomEvent_LocationConflict{LocationConflict: &daerapi.LocationConflictEvent{
			Nicknames: nicknames,
			Players:   locations,
			RiskScore: int32(maxScore),
			RiskLevel: int32(riskLevel(maxScore)),
			Reasons:   reasons,
		}},
	})
}

func riskLevel(score int) int {
	if score >= riskHighScore {
		return 2
	}
	if score >= riskMediumScore {
		return 1
	}
	return 0
}

func riskPairKey(a, b string) string {
	if a > b {
		a, b = b, a
	}
	return a + "|" + b
}

// riskPairSignature 标识一组本地信号，成员 IP/坐标变化后会重新记录。
func riskPairSignature(a, b *member) string {
	return fmt.Sprintf("%s@%s|%s@%s", a.userID, a.clientIP, b.userID, b.clientIP)
}

func sameIP(a, b *member) bool {
	return a.clientIP != "" && a.clientIP == b.clientIP
}

// sameSubnet 判断两个 IPv4 是否处于同一 /24 网段。
func sameSubnet(a, b string) bool {
	ipA, ipB := net.ParseIP(a), net.ParseIP(b)
	if ipA == nil || ipB == nil || a == b {
		return false
	}
	v4A, v4B := ipA.To4(), ipB.To4()
	if v4A == nil || v4B == nil {
		return false
	}
	return v4A[0] == v4B[0] && v4A[1] == v4B[1] && v4A[2] == v4B[2]
}

// maskIP 输出脱敏 IP，用于后台展示与事件落库。
func maskIP(ip string) string {
	parsed := net.ParseIP(ip)
	if parsed == nil {
		return ""
	}
	if v4 := parsed.To4(); v4 != nil {
		return fmt.Sprintf("%d.%d.*.*", v4[0], v4[1])
	}
	return ip[:min(len(ip), 12)] + "…"
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
