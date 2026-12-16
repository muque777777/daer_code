package game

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
	SpecialWinAirFly       = "air_fly"
)

// ScoreInput 是一次胡牌结算的完整输入。
type ScoreInput struct {
	Config RuleConfig
	HuShu  int
	// ExtraFan 是普通番型之外的附加番，仅黄庄查叫补算查双与底牌名堂时使用。
	ExtraFan      int
	WinnerSeat    int
	DiscarderSeat int
	WinType       WinType
	PlayerCount   int
	DealerSeat    int

	// Cards 为赢家全部明牌与手牌；Groups 为最佳拆牌组合，特殊起手胡可为空。
	Cards     []Card
	Groups    []Meld
	QuadCount int
	// SpecialWin 为特殊胡来源，BaoType 为爆牌/地爆/顶爆/天爆。
	SpecialWin string
	BaoType    string
	// BottomCard 为红底/堂底归翻出的牌，CircleCard 为本局圈牌。
	BottomCard Card
	CircleCard Card
	// BaoCount 为本局爆牌（叫牌）人数，WinnerBao 表示赢家是否已爆牌。
	// 爆牌番型与 BaoType（天爆/地爆/顶爆）相互独立。
	BaoCount  int
	WinnerBao bool
	// NoSelfDrawFan 为 true 时自摸名堂不成立（庄家未爆牌时起手补摸的第 21 张）。
	NoSelfDrawFan bool
	// TianHu 为庄家补摸第 21 张后直接自摸胡；DiHu 为庄家本局第一张弃牌被闲家胡。
	TianHu bool
	DiHu   bool
	// WaterDrift 胡到的牌是行牌阶段牌堆第一张；SeaBottom 胡到牌堆最后一张；
	// SeaBottomPao 牌堆为 0 时胡他家舍牌。三者按房规开关计番，可与红底等叠加。
	WaterDrift   bool
	SeaBottom    bool
	SeaBottomPao bool
	// ActivePlayers 用于血战：已经胡牌退出的玩家不再付款。nil 表示全部在场。
	ActivePlayers []bool
}

// ScoreResult 是一次结算结果。
type ScoreResult struct {
	Fan        int
	Points     int
	Deltas     []int
	QiaHu      bool
	LuanHu     bool
	Patterns   []string
	RedCount   int
	Tier       string
	Special    string
	BaoType    string
	BottomCard Card
}

// ComputeFan 计算基础恰乱与自摸番数。
func ComputeFan(cfg RuleConfig, huShu int, selfDraw bool) (fan int, qiaHu, luanHu bool) {
	if huShu == 0 {
		luanHu = true
		fan += cfg.LuanFan()
	} else if huShu%10 == 0 {
		qiaHu = true
		fan += cfg.QiaFan()
	}
	if selfDraw && cfg.SelfDrawDouble {
		fan++
	}
	return fan, qiaHu, luanHu
}

// EvaluateFan 按手册叠加普通胡型、特殊玩法与爆牌番型。
// 手册未给固定值的番型采用：圈/红圈/空中飞 2，堂底归 2，
// 红底及续翻每项 1，二维码每码 2；爆牌类固定 2。
// 黑摆不属于番型，由 evaluateScore 按封顶直接给出固定分。
func EvaluateFan(in ScoreInput) (fan int, qiaHu, luanHu bool, patterns []string, redCount int) {
	selfDraw := in.WinType == WinSelfDraw && !in.NoSelfDrawFan
	// 特殊起手胡不一定能按 7 列拆牌，0 胡不能误算成乱胡。
	if in.SpecialWin == SpecialWinNormal || in.HuShu > 0 {
		fan, qiaHu, luanHu = ComputeFan(in.Config, in.HuShu, selfDraw)
	} else if selfDraw && in.Config.SelfDrawDouble {
		fan++
	}
	if qiaHu {
		patterns = append(patterns, "qia_hu")
	}
	if luanHu {
		patterns = append(patterns, "luan_hu")
	}
	if selfDraw && in.Config.SelfDrawDouble {
		patterns = append(patterns, "self_draw")
	}

	for _, card := range in.Cards {
		if card.IsRed() {
			redCount++
		}
	}
	if len(in.Cards) > 0 {
		if redCount >= 10 {
			fan += 2
			patterns = append(patterns, "red_hu")
		}
		if redCount == 0 {
			fan += 10
			patterns = append(patterns, "black_hu")
		}
	}

	quads := in.QuadCount
	if quads == 0 {
		for _, group := range in.Groups {
			if group.Kind.IsQuad() {
				quads++
			}
		}
	}
	if in.Config.Enabled(SpecialGui) && quads > 0 {
		fan += 2 * quads
		patterns = append(patterns, "gui")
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
			fan += 2
			patterns = append(patterns, "circle")
		}
	}

	if in.Config.Enabled(SpecialAirFly) && in.SpecialWin == SpecialWinAirFly {
		fan += 2
		patterns = append(patterns, "air_fly")
	}
	if in.SpecialWin == SpecialWinThreeLongKan {
		patterns = append(patterns, SpecialWinThreeLongKan)
	}
	if in.SpecialWin == SpecialWinThreeZhao {
		patterns = append(patterns, SpecialWinThreeZhao)
	}
	if in.TianHu {
		fan += 2
		patterns = append(patterns, "tian_hu")
	}
	if in.DiHu {
		fan += 2
		patterns = append(patterns, "di_hu")
	}
	// 水上漂 / 海底捞 / 海底炮：按牌墙位置判定的名堂，可与红底、爆牌等叠加。
	if in.Config.Enabled(SpecialWaterDrift) && in.WaterDrift {
		fan += 2
		patterns = append(patterns, "water_drift")
	}
	if in.Config.Enabled(SpecialSeaBottom) && in.SeaBottom {
		fan += 2
		patterns = append(patterns, "sea_bottom")
	}
	if in.Config.Enabled(SpecialSeaBottomPao) && in.SeaBottomPao {
		fan += 2
		patterns = append(patterns, "sea_bottom_pao")
	}
	if in.BaoType != "" {
		fan += 2
		patterns = append(patterns, in.BaoType)
	}
	// 爆牌番型：爆牌者胡＝爆胡 2 番；非爆牌者胡且有人爆牌＝杀爆 2 番；
	// 爆牌人数 ≥ 2 时任何人胡再叠加顶爆胡 4 番。
	if in.BaoCount > 0 {
		if in.WinnerBao {
			fan += 2
			patterns = append(patterns, "bao_hu")
		} else {
			fan += 2
			patterns = append(patterns, "sha_bao")
		}
	}
	if in.BaoCount >= 2 {
		fan += 4
		patterns = append(patterns, "ding_bao_hu")
	}

	// 昆胡：除将牌列外，每一列的胡息都必须大于 0；将牌列不参与判定。
	if allNonPairGroupsHaveHu(in.Groups) {
		fan += 4
		patterns = append(patterns, "kun_hu")
	}
	if in.Config.Enabled(SpecialKunGui) && len(in.Cards) > 0 && redCount == 0 && quads > 0 {
		fan += 4
		patterns = append(patterns, "kun_gui")
	}

	if in.Config.Enabled(SpecialRedBottom) && in.BottomCard.Valid() {
		if in.BottomCard.IsRed() {
			fan += 2
			patterns = append(patterns, "red_bottom")
		}
		for _, group := range in.Groups {
			if (group.Kind == MeldPeng || group.Kind == MeldKan) && sameFace(group.Face(), in.BottomCard) {
				fan++
				patterns = append(patterns, "red_bottom_follow")
			}
		}
	}
	if in.Config.Enabled(SpecialHallBottomGui) && in.BottomCard.Valid() {
		for _, group := range in.Groups {
			if group.Kind.IsQuad() && sameFace(group.Face(), in.BottomCard) {
				fan += 2
				patterns = append(patterns, "hall_bottom_gui")
				break
			}
		}
	}
	if in.Config.Enabled(SpecialQRCode) && hasQRCode(in.Cards) {
		// 每局仅小一、大拾各一张带二维码；胡牌牌型中含任一即 +2，最多一次。
		fan += 2
		patterns = append(patterns, "qr_code")
	}
	return fan, qiaHu, luanHu, patterns, redCount
}

// evaluateScore 计算一次胡牌的番数与封顶分，是胡牌与查叫共用的算分入口。
// 黑摆是起手直接判定的特殊胡：只按封顶给固定分，不计胡息、恰乱与任何番型。
func evaluateScore(in ScoreInput) ScoreResult {
	if in.SpecialWin == SpecialWinBlackOpening {
		return ScoreResult{
			Fan:        0,
			Points:     BlackOpeningPoints(in.Config.Cap),
			Patterns:   []string{"black_opening"},
			Special:    in.SpecialWin,
			BottomCard: in.BottomCard,
		}
	}
	fan, qiaHu, luanHu, patterns, redCount := EvaluateFan(in)
	fan += in.ExtraFan
	return ScoreResult{
		Fan:        fan,
		Points:     cappedPoints(in.Config, EffectiveBase(in.Config.BaseScore, in.HuShu), fan),
		QiaHu:      qiaHu,
		LuanHu:     luanHu,
		Patterns:   patterns,
		RedCount:   redCount,
		Tier:       HuTier(in.HuShu),
		Special:    in.SpecialWin,
		BaoType:    in.BaoType,
		BottomCard: in.BottomCard,
	}
}

// SettlePoints 返回一次胡牌（含 ExtraFan）的封顶得分，不计算各家得失分。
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
			}
			deltas[discarder] -= pay
			deltas[in.WinnerSeat] += pay
		}
	}

	// 黑摆是固定分结算，不叠加庄家加底。
	if in.Config.BaseMode == BaseModeAdd && in.SpecialWin != SpecialWinBlackOpening &&
		in.DealerSeat >= 0 && in.DealerSeat < in.PlayerCount &&
		in.WinnerSeat != in.DealerSeat && active(in.DealerSeat) {
		extra := EffectiveBase(in.Config.BaseScore, in.HuShu)
		deltas[in.DealerSeat] -= extra
		deltas[in.WinnerSeat] += extra
	}

	score.Deltas = deltas
	return score
}

// ComputeScore 保留原有调用名，等价于 SettleHu。
func ComputeScore(in ScoreInput) ScoreResult {
	return SettleHu(in)
}

// BlackOpeningPoints 返回黑摆的固定得分（单家赔付）：
// 封顶 512 时为 40 颗，其余封顶按封顶 / 8 计算（256→32、280→35、128→16、96→12、48→6）。
func BlackOpeningPoints(cap int) int {
	if cap == 512 {
		return 40
	}
	if cap <= 0 {
		cap = 96
	}
	return cap / 8
}

// cappedPoints 按底分与番数计算封顶分。
func cappedPoints(cfg RuleConfig, base, fan int) int {
	points := base
	for i := 0; i < fan; i++ {
		if cfg.Cap > 0 && points > cfg.Cap/2 {
			return cfg.Cap
		}
		points *= 2
	}
	if cfg.Cap > 0 && points > cfg.Cap {
		return cfg.Cap
	}
	return points
}

// huTierIndex 返回胡息档位序号：小=0、中=1、大=2、甲台=3、
// 双甲台=4、三甲台=5、四甲台=6、五甲台=7；未满 10 胡返回 -1。
func huTierIndex(hu int) int {
	switch {
	case hu >= 46:
		return 7
	case hu >= 41:
		return 6
	case hu >= 36:
		return 5
	case hu >= 31:
		return 4
	case hu >= 26:
		return 3
	case hu >= 21:
		return 2
	case hu >= 16:
		return 1
	case hu >= 10:
		return 0
	default:
		return -1
	}
}

// EffectiveBase 返回按胡息档位递增后的底分：
// 小档（10-15 胡）为设定底分，此后每升一档 +1。
func EffectiveBase(base, hu int) int {
	if idx := huTierIndex(hu); idx > 0 {
		return base + idx
	}
	return base
}

// HuTier 返回手册台数档位。
func HuTier(hu int) string {
	tiers := [...]string{"小", "中", "大", "甲台", "双甲台", "三甲台", "四甲台", "五甲台"}
	if idx := huTierIndex(hu); idx >= 0 {
		return tiers[idx]
	}
	return ""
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
