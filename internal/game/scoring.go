package game

import "sort"

// WinType 是胡牌方式。
type WinType int

const (
	WinSelfDraw WinType = 1
	WinDiscard  WinType = 2
)

// 特殊胡牌来源，同时用于结算展示。
const (
	SpecialWinNormal       = ""
	SpecialWinThreeLongKan = "three_long_four_kan"
	SpecialWinThreeZhao    = "three_zhao"
	SpecialWinBlackOpening = "black_opening"
)

// ScoreInput 是一次胡牌结算的完整输入。
type ScoreInput struct {
	Config        RuleConfig
	HuShu         int
	WinnerSeat    int
	DiscarderSeat int
	WinType       WinType
	PlayerCount   int
	DealerSeat    int

	// Cards 为赢家全部明牌与手牌；Groups 为最佳拆牌组合，特殊起手胡可为空。
	Cards     []Card
	Groups    []Meld
	QuadCount int
	// SpecialWin 为特殊胡来源。
	SpecialWin string
	// BottomCard 为红底/堂底归翻出的牌，CircleCard 为本局圈牌。
	BottomCard Card
	CircleCard Card
	// BaoCount 为本局爆牌（叫牌）人数，按人数统一计「爆牌×N」番。
	BaoCount int
	// NoSelfDrawFan 为 true 时自摸名堂不成立（庄家未爆牌时起手补摸的第 21 张）。
	NoSelfDrawFan bool
	// TianHu 为庄家补摸第 21 张后直接自摸胡；DiHu 为庄家本局第一张弃牌被闲家胡。
	TianHu bool
	DiHu   bool
	// BeforeFirstPlayDraw 为胡牌时行牌阶段尚未摸过牌，牌墙仍为起始的 19 张。
	BeforeFirstPlayDraw bool
	// WaterDrift 胡到的牌是行牌阶段牌堆第一张；SeaBottom 胡到牌堆最后一张；
	// SeaBottomPao 牌堆为 0 时胡他家舍牌。泸州水上漂独立可选、海底两项固定；
	// 兴文三项随空中飞合并开关启用。
	WaterDrift   bool
	SeaBottom    bool
	SeaBottomPao bool
	// ActivePlayers 用于血战：已经胡牌退出的玩家不再付款。nil 表示全部在场。
	ActivePlayers []bool
}

// FanItem 是单个名堂的倍数贡献，用于回放算分过程。
type FanItem struct {
	Pattern string
	Fan     int
}

// ScoreResult 是一次结算结果。
type ScoreResult struct {
	Fan      int
	Points   int
	Deltas   []int
	QiaHu    bool
	LuanHu   bool
	Patterns []string
	// FanDetails 与 Patterns 对应，按名堂给出各自倍数。
	FanDetails []FanItem
	// HuDetails 是按最终拆牌逐列计算的胡息构成；三拢四坎/三招胡给出对应特殊牌型构成。
	HuDetails  []HuItem
	RedCount   int
	Tier       string
	Special    string
	BottomCard Card
}

// ComputeFan 计算基础自摸与整胡翻倍倍数；恰/乱仅作为展示标记，不再直接计番。
func ComputeFan(cfg RuleConfig, huShu int, selfDraw bool) (fan int, qiaHu, luanHu bool) {
	qiaHu = huShu > 0 && huShu%10 == 0
	luanHu = huShu == 0
	if selfDraw && cfg.SelfDrawDouble {
		fan = multiplyFan(fan, 2)
	}
	if cfg.IsXingwen() && cfg.Enabled(SpecialWholeHuDouble) && qiaHu {
		fan = multiplyFan(fan, 2)
	}
	return fan, qiaHu, luanHu
}

// EvaluateFan 按手册叠加普通胡型、特殊玩法与爆牌番型。
// 黑摆与三拢四坎/三招胡由 evaluateScore 直接给出特殊结算，不进入本函数。
func EvaluateFan(in ScoreInput) (fan int, qiaHu, luanHu bool, patterns []string, redCount int) {
	fan, qiaHu, luanHu, patterns, redCount, _ = evaluateFan(in)
	return fan, qiaHu, luanHu, patterns, redCount
}

func evaluateFan(in ScoreInput) (fan int, qiaHu, luanHu bool, patterns []string, redCount int, details []FanItem) {
	selfDraw := in.WinType == WinSelfDraw && !in.NoSelfDrawFan
	qiaHu = in.HuShu > 0 && in.HuShu%10 == 0
	luanHu = in.HuShu == 0
	// addFan 同时维护总倍数、名堂列表与单项倍数，三者必须始终一致。
	addFan := func(pattern string, value int) {
		fan = multiplyFan(fan, value)
		patterns = append(patterns, pattern)
		details = append(details, FanItem{Pattern: pattern, Fan: value})
	}

	if selfDraw && in.Config.SelfDrawDouble {
		addFan("self_draw", 2)
	}
	// 整胡翻倍：胡息为 10 的整数倍时得分 ×2（仅兴文）。
	if in.Config.IsXingwen() && in.Config.Enabled(SpecialWholeHuDouble) && qiaHu {
		addFan("whole_hu_double", 2)
	}

	for _, card := range in.Cards {
		if card.IsRed() {
			redCount++
		}
	}
	if len(in.Cards) > 0 {
		if redCount >= 10 {
			addFan("red_hu", 2)
		}
		if redCount == 0 {
			addFan("black_hu", 10)
		}
	}

	// 归：只统计招/垅（已声明或成型的四张组合）；无限归统计任意形式的四张同牌。
	// 无限归是归的延伸，开启两者时只走无限归分支，不重复计分。
	if in.Config.Enabled(SpecialInfinityGui) {
		guis := 0
		for _, count := range faceCountsForWin(in) {
			if count >= 4 {
				guis++
			}
		}
		if in.QuadCount > guis {
			guis = in.QuadCount
		}
		if guis > 0 {
			addFan("unlimited_gui", 1<<guis)
		}
	} else if in.Config.Enabled(SpecialGui) {
		guis := in.QuadCount
		groupQuads := 0
		for _, group := range in.Groups {
			if group.Kind.IsQuad() {
				groupQuads++
			}
		}
		if groupQuads > guis {
			guis = groupQuads
		}
		if guis > 0 {
			addFan("gui", 1<<guis)
		}
	}
	if in.Config.Enabled(SpecialCircle) && in.CircleCard.Valid() {
		circle := false
		for _, group := range in.Groups {
			if (group.Kind.IsTriple() || group.Kind.IsQuad()) && group.Face().Rank == in.CircleCard.Rank {
				circle = true
				break
			}
		}
		if circle {
			addFan("circle", 2)
		}
	}

	// 空中飞：行牌阶段第一次摸牌之前胡牌 +2（天胡、地胡、首轮碰吃后打牌被胡均计）；
	// 泸州仅此一项，兴文随合并开关同时启用四项。
	if in.Config.Enabled(SpecialAirFly) && in.BeforeFirstPlayDraw {
		addFan("air_fly", 2)
	}
	if in.WaterDrift && (in.Config.Enabled(SpecialWaterDrift) ||
		(in.Config.IsXingwen() && in.Config.Enabled(SpecialAirFly))) {
		addFan("water_drift", 2)
	}
	// 泸州海底捞/海底炮固定启用；兴文仍随合并开关启用。
	if in.Config.IsLuzhou() || (in.Config.IsXingwen() && in.Config.Enabled(SpecialAirFly)) {
		if in.SeaBottom {
			addFan("sea_bottom", 2)
		}
		if in.SeaBottomPao {
			addFan("sea_bottom_pao", 2)
		}
	}
	if in.TianHu {
		addFan("tian_hu", 2)
	}
	if in.DiHu {
		addFan("di_hu", 2)
	}

	// 爆牌只按本局爆牌人数计一项倍数：1 家 ×2、2 家 ×4、3 家 ×8。
	switch {
	case in.BaoCount >= 3:
		addFan("bao_pai_3", 8)
	case in.BaoCount == 2:
		addFan("bao_pai_2", 4)
	case in.BaoCount == 1:
		addFan("bao_pai_1", 2)
	}

	// 昆胡：除将牌列外，每一列的胡息都必须大于 0；将牌列不参与判定。
	if allNonPairGroupsHaveHu(in.Groups) {
		kunFan := 2
		if in.Config.IsLuzhou() && in.Config.Enabled(SpecialKunFourFan) {
			kunFan = 4
		}
		addFan("kun_hu", kunFan)
	}

	if in.Config.Enabled(SpecialRedBottom) && in.BottomCard.Valid() && in.BottomCard.IsRed() {
		addFan("red_bottom", 2)
	}
	// 堂底归：胡牌时已有 3 张该底牌（不限成列方式），只算一次。
	if in.Config.Enabled(SpecialHallBottomGui) && in.BottomCard.Valid() {
		if faceCountsForWin(in)[in.BottomCard.Face()] >= 3 {
			addFan("hall_bottom_gui", 2)
		}
	}
	if in.Config.Enabled(SpecialQRCode) && hasQRCode(in.Cards) {
		// 每局仅小一、大拾各一张带二维码；胡牌牌型中含任一即 +2，最多一次。
		addFan("qr_code", 2)
	}
	return fan, qiaHu, luanHu, patterns, redCount, details
}

// evaluateScore 计算一次胡牌的总倍数与封顶分，是胡牌与查叫共用的算分入口。
// 黑摆按封顶给出固定分；三拢四坎/三招胡只按牌型本身的胡息选档计分，不计番数。
func evaluateScore(in ScoreInput) ScoreResult {
	base := EffectiveBase(in.Config, in.HuShu)
	tier := TierLabel(in.Config.Region, in.HuShu)
	switch in.SpecialWin {
	case SpecialWinBlackOpening:
		return ScoreResult{
			Fan:        0,
			Points:     BlackOpeningPoints(in.Config.Cap),
			Patterns:   []string{SpecialWinBlackOpening},
			Special:    in.SpecialWin,
			BottomCard: in.BottomCard,
			Tier:       tier,
		}
	case SpecialWinThreeLongKan, SpecialWinThreeZhao:
		return ScoreResult{
			Fan:        0,
			Points:     base,
			Patterns:   []string{in.SpecialWin},
			Special:    in.SpecialWin,
			BottomCard: in.BottomCard,
			Tier:       tier,
		}
	}
	fan, qiaHu, luanHu, patterns, redCount, fanDetails := evaluateFan(in)
	return ScoreResult{
		Fan:        fan,
		Points:     cappedPoints(in.Config, base, fan),
		QiaHu:      qiaHu,
		LuanHu:     luanHu,
		Patterns:   patterns,
		FanDetails: fanDetails,
		RedCount:   redCount,
		Tier:       tier,
		Special:    in.SpecialWin,
		BottomCard: in.BottomCard,
	}
}

// SettlePoints 返回一次胡牌的封顶得分，不计算各家得失分。
// 黄庄查叫复用与胡牌完全相同的番型逻辑。
func SettlePoints(in ScoreInput) int {
	return evaluateScore(in).Points
}

// SettleHu 计算一次胡牌的番数、封顶和各家得失分。
func SettleHu(in ScoreInput) ScoreResult {
	if in.PlayerCount <= 0 {
		in.PlayerCount = 3
	}
	score := evaluateScore(in)
	points := score.Points
	deltas := make([]int, in.PlayerCount)
	active := func(seat int) bool {
		return len(in.ActivePlayers) != in.PlayerCount || in.ActivePlayers[seat]
	}

	switch in.WinType {
	case WinSelfDraw:
		for seat := 0; seat < in.PlayerCount; seat++ {
			if seat == in.WinnerSeat || !active(seat) {
				continue
			}
			deltas[seat] -= points
			deltas[in.WinnerSeat] += points
		}
	case WinDiscard:
		discarder := in.DiscarderSeat
		if discarder >= 0 && discarder < in.PlayerCount && discarder != in.WinnerSeat && active(discarder) {
			pay := points
			if in.Config.DiscardPayAll {
				losers := 0
				for seat := 0; seat < in.PlayerCount; seat++ {
					if seat != in.WinnerSeat && active(seat) {
						losers++
					}
				}
				pay *= losers
				// 兴文封顶只约束包赔：触发封顶时放炮方独自承担单份封顶，不按输家人数翻倍。
				if in.Config.IsXingwen() && in.Config.Cap > 0 && pay > in.Config.Cap {
					pay = in.Config.Cap
				}
			}
			deltas[discarder] -= pay
			deltas[in.WinnerSeat] += pay
		}
	}

	score.Deltas = deltas
	return score
}

// ComputeScore 保留原有调用名，等价于 SettleHu。
func ComputeScore(in ScoreInput) ScoreResult {
	return SettleHu(in)
}

// BlackOpeningPoints 返回黑摆的固定得分（单家赔付）：封顶 / 8。
func BlackOpeningPoints(cap int) int {
	if cap <= 0 {
		cap = 32
	}
	return cap / 8
}

// cappedPoints 按底分与总倍数计算封顶分；无名堂时按 1 倍兜底。
func cappedPoints(cfg RuleConfig, base, fan int) int {
	mult := fan
	if mult < 1 {
		mult = 1
	}
	points := base * mult
	if cfg.Cap > 0 && points > cfg.Cap {
		return cfg.Cap
	}
	return points
}

// multiplyFan 把新名堂的倍数连乘进总倍数；总倍数为 0 表示尚无任何名堂。
func multiplyFan(fan, value int) int {
	if value <= 1 {
		return fan
	}
	if fan == 0 {
		return value
	}
	return fan * value
}

// allNonPairGroupsHaveHu 判断昆胡：除将牌列外，每一列的胡息都大于 0。
// 将牌列不参与；没有非将牌列时不成立。
func allNonPairGroupsHaveHu(groups []Meld) bool {
	found := false
	for _, group := range groups {
		if group.Kind == MeldPair {
			continue
		}
		found = true
		hu := 0
		if group.Kind == MeldChi {
			hu = runHu(group.Cards)
		} else {
			hu = meldHu(group.Kind, group.Face())
		}
		if hu <= 0 {
			return false
		}
	}
	return found
}

// threeLongFourKanHu 计算三拢四坎的胡息：只统计构成牌型的垅（四张同面）与坎（三张同面），
// 已示众的垅同样计入；其余手牌不计胡息。
func threeLongFourKanHu(hand []Card, melds []Meld) (int, []HuItem) {
	byFace := make(map[Card][]Card, len(hand))
	for _, card := range hand {
		byFace[card.Face()] = append(byFace[card.Face()], card)
	}
	items := make([]HuItem, 0, len(byFace))
	for face, cards := range byFace {
		var kind MeldKind
		switch len(cards) {
		case 3:
			kind = MeldKan
		case 4:
			kind = MeldLong
		default:
			continue
		}
		items = append(items, HuItem{Kind: kind, Cards: cards, Hu: meldHu(kind, face)})
	}
	for _, meld := range melds {
		if meld.Kind != MeldLong {
			continue
		}
		items = append(items, HuItem{
			Kind: meld.Kind, Cards: append([]Card(nil), meld.Cards...), Hu: meldHu(meld.Kind, meld.Face()),
		})
	}
	sortHuItems(items)
	return sumHuItems(items), items
}

// threeZhaoHu 计算三招胡的胡息：只统计构成三招的三个招，其余牌不计。
func threeZhaoHu(melds []Meld) (int, []HuItem) {
	items := make([]HuItem, 0, 3)
	for _, meld := range melds {
		if meld.Kind != MeldZhao || len(items) == 3 {
			continue
		}
		items = append(items, HuItem{
			Kind: meld.Kind, Cards: append([]Card(nil), meld.Cards...), Hu: meldHu(meld.Kind, meld.Face()),
		})
	}
	sortHuItems(items)
	return sumHuItems(items), items
}

// sortHuItems 按牌面排序，保证胡息明细展示顺序稳定。
func sortHuItems(items []HuItem) {
	sort.Slice(items, func(i, j int) bool {
		a, b := items[i].Cards[0], items[j].Cards[0]
		if a.Suit != b.Suit {
			return a.Suit < b.Suit
		}
		return a.Rank < b.Rank
	})
}

func sumHuItems(items []HuItem) int {
	total := 0
	for _, item := range items {
		total += item.Hu
	}
	return total
}

// hasQRCode 判断牌中是否含带二维码标记的物理牌。
func hasQRCode(cards []Card) bool {
	for _, card := range cards {
		if card.QR {
			return true
		}
	}
	return false
}

func sameFace(a, b Card) bool { return a.Suit == b.Suit && a.Rank == b.Rank }

// faceCountsForWin 统计胡牌时各牌面的总张数：以 in.Cards（手牌+副露+胡牌张）为准，
// 同时用拆牌组兜底，兼容只传 Groups 的调用方；同一牌面取较大值，避免重复计数。
func faceCountsForWin(in ScoreInput) map[Card]int {
	counts := CountByFace(in.Cards)
	for _, group := range in.Groups {
		for face, count := range CountByFace(group.Cards) {
			if counts[face] < count {
				counts[face] = count
			}
		}
	}
	return counts
}
