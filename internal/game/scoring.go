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
// 手册未给固定值的番型采用：圈/红圈/空中飞 2，黑摆 4，堂底归 2，
// 红底及续翻每项 1，二维码每码 2；爆牌类固定 2。
func EvaluateFan(in ScoreInput) (fan int, qiaHu, luanHu bool, patterns []string, redCount int) {
	// 特殊起手胡不一定能按 7 列拆牌，0 胡不能误算成乱胡。
	if in.SpecialWin == SpecialWinNormal || in.HuShu > 0 {
		fan, qiaHu, luanHu = ComputeFan(in.Config, in.HuShu, in.WinType == WinSelfDraw)
	} else if in.WinType == WinSelfDraw && in.Config.SelfDrawDouble {
		fan++
	}
	if qiaHu {
		patterns = append(patterns, "qia_hu")
	}
	if luanHu {
		patterns = append(patterns, "luan_hu")
	}
	if in.WinType == WinSelfDraw && in.Config.SelfDrawDouble {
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

	if in.Config.Enabled(SpecialCircle) && in.CircleCard.Valid() && in.CircleCard.IsRed() {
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
			if redCount >= 10 {
				fan += 2
				patterns = append(patterns, "red_circle")
			}
		}
	}

	if in.Config.Enabled(SpecialAirFly) && in.SpecialWin == SpecialWinAirFly {
		fan += 2
		patterns = append(patterns, "air_fly")
	}
	if in.Config.Enabled(SpecialBlackOpening) && in.SpecialWin == SpecialWinBlackOpening {
		fan += 4
		patterns = append(patterns, "black_opening")
	}
	if in.SpecialWin == SpecialWinThreeLongKan {
		patterns = append(patterns, SpecialWinThreeLongKan)
	}
	if in.SpecialWin == SpecialWinThreeZhao {
		patterns = append(patterns, SpecialWinThreeZhao)
	}
	if in.BaoType != "" {
		fan += 2
		patterns = append(patterns, in.BaoType)
	}
	// 爆牌番型：1 家爆牌且爆牌者胡＝爆胡 2 番；≥2 家爆牌任意人胡＝顶爆胡 4 番；
	// 出现爆牌时非爆牌者胡＝杀爆 2 番。
	switch {
	case in.BaoCount >= 2:
		fan += 4
		patterns = append(patterns, "ding_bao_hu")
	case in.BaoCount == 1 && in.WinnerBao:
		fan += 2
		patterns = append(patterns, "bao_hu")
	case in.BaoCount == 1:
		fan += 2
		patterns = append(patterns, "sha_bao")
	}

	// 坤胡：每一列均含红子（2/7/10）。
	if len(in.Groups) > 0 && allGroupsContainRed(in.Groups) {
		fan += 4
		patterns = append(patterns, "kun_hu")
	}
	if in.Config.Enabled(SpecialKunGui) && len(in.Cards) > 0 && redCount == 0 && quads > 0 {
		fan += 4
		patterns = append(patterns, "kun_gui")
	}

	if in.Config.Enabled(SpecialRedBottom) && in.BottomCard.Valid() {
		if in.BottomCard.IsRed() {
			fan++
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
	if in.Config.Enabled(SpecialQRCode) {
		codes := 0
		if containsFace(in.Cards, Card{Suit: SuitLower, Rank: 1}) {
			codes++
		}
		if containsFace(in.Cards, Card{Suit: SuitUpper, Rank: 10}) {
			codes++
		}
		if codes > 0 {
			fan += 2 * codes
			patterns = append(patterns, "qr_code")
		}
	}
	return fan, qiaHu, luanHu, patterns, redCount
}

// evaluateScore 计算一次胡牌的番数与封顶分，是胡牌与查叫共用的算分入口。
func evaluateScore(in ScoreInput) ScoreResult {
	fan, qiaHu, luanHu, patterns, redCount := EvaluateFan(in)
	fan += in.ExtraFan
	return ScoreResult{
		Fan:        fan,
		Points:     cappedPoints(in.Config, fan),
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

	if in.Config.BaseMode == BaseModeAdd && in.DealerSeat >= 0 && in.DealerSeat < in.PlayerCount &&
		in.WinnerSeat != in.DealerSeat && active(in.DealerSeat) {
		deltas[in.DealerSeat] -= in.Config.BaseScore
		deltas[in.WinnerSeat] += in.Config.BaseScore
	}

	score.Deltas = deltas
	return score
}

// ComputeScore 保留原有调用名，等价于 SettleHu。
func ComputeScore(in ScoreInput) ScoreResult {
	return SettleHu(in)
}

func cappedPoints(cfg RuleConfig, fan int) int {
	points := cfg.BaseScore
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

// HuTier 返回手册台数档位。
func HuTier(hu int) string {
	switch {
	case hu >= 46:
		return "五甲台"
	case hu >= 41:
		return "四甲台"
	case hu >= 36:
		return "三甲台"
	case hu >= 31:
		return "双甲台"
	case hu >= 26:
		return "甲台"
	case hu >= 21:
		return "大"
	case hu >= 16:
		return "中"
	case hu >= 10:
		return "小"
	default:
		return ""
	}
}

func allGroupsContainRed(groups []Meld) bool {
	for _, group := range groups {
		found := false
		for _, card := range group.Cards {
			if card.IsRed() {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func containsFace(cards []Card, face Card) bool {
	for _, card := range cards {
		if sameFace(card, face) {
			return true
		}
	}
	return false
}

func sameFace(a, b Card) bool { return a.Suit == b.Suit && a.Rank == b.Rank }
