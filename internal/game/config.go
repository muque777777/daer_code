package game

import "fmt"

// Region 是地区玩法。
type Region int

const (
	// RegionLuzhou 泸州大贰：梗 10 胡分档，支持加底/不加底与恰乱。
	RegionLuzhou Region = 1
	// RegionXingwen 兴文大贰：小/中/大/甲台分档，底分方案固定三套。
	RegionXingwen Region = 2
)

// BaseMode 是底分模式；仅泸州大贰区分加底与不加底。
type BaseMode int

const (
	// BaseModeAdd 加底：仅决定底分阶梯起始值为 3（不加底为 2），不产生额外支付。
	BaseModeAdd BaseMode = 1
	// BaseModePlain 不加底：无额外支付。
	BaseModePlain BaseMode = 2
)

// QiaLuanMode 是泸州「恰乱」档位，决定梗胡与无胡的底分。
type QiaLuanMode int

const (
	// QiaLuanDefault 默认：梗胡按胡息档位，无胡同 20 多胡。
	QiaLuanDefault QiaLuanMode = 1
	// QiaLuan56 恰五乱六：梗 10/20/30 胡底分 5，梗 40 胡及以上 8，无胡 6。
	QiaLuan56 QiaLuanMode = 2
	// QiaLuan88 恰八乱八：梗 10/20/30 胡底分 8，梗 40 胡及以上 10，无胡 8。
	QiaLuan88 QiaLuanMode = 3
	// QiaLuan810 恰八乱十：梗 10/20/30 胡底分 8，梗 40 胡及以上 10，无胡 10。
	QiaLuan810 QiaLuanMode = 4
)

// BottomReveal 是红底与堂底归共用的底牌翻开时机。
type BottomReveal int

const (
	// BottomRevealUnspecified 未开启红底/堂底归。
	BottomRevealUnspecified BottomReveal = 0
	// BottomRevealStart 开局翻：整局在牌桌中央展示底牌。
	BottomRevealStart BottomReveal = 1
	// BottomRevealEnd 结束翻：本局结束后展示底牌。
	BottomRevealEnd BottomReveal = 2
)

// CircleCards 是圈牌循环顺序：贰→柒→拾→二→七→十，全部为红牌。
var CircleCards = [...]Card{
	{Suit: SuitUpper, Rank: 2},
	{Suit: SuitUpper, Rank: 7},
	{Suit: SuitUpper, Rank: 10},
	{Suit: SuitLower, Rank: 2},
	{Suit: SuitLower, Rank: 7},
	{Suit: SuitLower, Rank: 10},
}

// CircleCardAt 返回第 index 圈的圈牌；index 越界时按循环取模，首圈固定贰。
func CircleCardAt(index int) Card {
	n := len(CircleCards)
	if n == 0 {
		return Card{}
	}
	index %= n
	if index < 0 {
		index += n
	}
	return CircleCards[index]
}

// SpecialPlay 是可选特殊玩法；自摸翻倍和放炮包赔沿用独立开关。
type SpecialPlay int

const (
	SpecialThreeLongFourKan SpecialPlay = 3
	SpecialGui              SpecialPlay = 4
	SpecialThreeZhaoWin     SpecialPlay = 5
	SpecialCircle           SpecialPlay = 6
	// SpecialAirFly 泸州仅空中飞；兴文为空中飞/水上漂/海底捞/海底炮合并开关。
	SpecialAirFly       SpecialPlay = 7
	SpecialBlackOpening SpecialPlay = 8
	// SpecialKunFourFan 昆四番：昆胡由 2 番提升为 4 番（仅泸州）。
	SpecialKunFourFan SpecialPlay = 9
	SpecialRedBottom  SpecialPlay = 10
	// SpecialHallBottomGui 堂底归，与红底共用底牌翻开时机。
	SpecialHallBottomGui SpecialPlay = 11
	SpecialQRCode        SpecialPlay = 12
	SpecialBloodBattle   SpecialPlay = 13
	// SpecialWholeHuDouble 整胡翻倍：胡息为 10 的整数倍时赢分翻倍（仅兴文）。
	SpecialWholeHuDouble SpecialPlay = 15
	// SpecialCheckReady 荒庄查叫（仅兴文）。
	SpecialCheckReady SpecialPlay = 16
	// SpecialInfinityGui 无限归（仅兴文）：胡牌时同牌面凑满四张即计一个归，不限成列形式。
	// 它是普通归的延伸子选项；开启时必须同时开启归，结算只按无限归计一次。
	SpecialInfinityGui SpecialPlay = 17
	// SpecialWaterDrift 水上漂（仅泸州）：胡到行牌阶段牌堆第一张。
	// 兴文沿用 SpecialAirFly 合并开关，不使用此枚举。
	SpecialWaterDrift SpecialPlay = 18
)

// RuleConfig 是创建房间时由客户端选择的行牌与计分规则。
type RuleConfig struct {
	Region     Region
	MaxPlayers int
	BaseMode   BaseMode
	// BaseScore 泸州为底分阶梯起始值：不加底 2、加底 3（不可单独选择）；
	// 兴文为底分方案首档：2/5/10。
	BaseScore      int
	Cap            int
	QiaLuan        QiaLuanMode
	SelfDrawDouble bool
	DiscardPayAll  bool
	// BottomReveal 红底与堂底归共用的底牌翻开时机；开启任一玩法时必须为开局翻或结束翻。
	BottomReveal BottomReveal
	// SpecialPlays 存放 SpecialThreeLongFourKan～SpecialWaterDrift。
	SpecialPlays []SpecialPlay
}

// 允许的底分档、封顶档与特殊玩法；按地区分别校验。
var (
	// 泸州底分阶梯固定：不加底 10 段起 2，加底 10 段起 3；之后每升高 10 胡 +1。
	luzhouLadderStarts = map[BaseMode]int{BaseModePlain: 2, BaseModeAdd: 3}

	luzhouAddCaps   = map[int]bool{48: true, 96: true, 128: true, 256: true}
	luzhouPlainCaps = map[int]bool{32: true, 64: true, 96: true, 128: true}

	xingwenBaseScores = map[int]bool{2: true, 5: true, 10: true}
	xingwenCaps       = map[int]int{2: 80, 5: 140, 10: 400}

	luzhouSpecialPlays = map[SpecialPlay]bool{
		SpecialThreeLongFourKan: true, SpecialGui: true, SpecialThreeZhaoWin: true,
		SpecialCircle: true, SpecialAirFly: true, SpecialWaterDrift: true, SpecialBlackOpening: true,
		SpecialKunFourFan: true, SpecialRedBottom: true, SpecialHallBottomGui: true,
		SpecialQRCode: true, SpecialBloodBattle: true,
	}
	xingwenSpecialPlays = map[SpecialPlay]bool{
		SpecialGui: true, SpecialInfinityGui: true, SpecialCircle: true,
		SpecialAirFly: true, SpecialWholeHuDouble: true, SpecialCheckReady: true,
		SpecialRedBottom: true, SpecialHallBottomGui: true, SpecialQRCode: true,
	}
)

// DefaultRuleConfig 返回最小档默认配置：泸州、不加底 2、封顶 32、默认恰乱、自摸翻倍。
func DefaultRuleConfig() RuleConfig {
	return RuleConfig{
		Region:         RegionLuzhou,
		MaxPlayers:     3,
		BaseMode:       BaseModePlain,
		BaseScore:      2,
		Cap:            32,
		QiaLuan:        QiaLuanDefault,
		SelfDrawDouble: true,
	}
}

// FullRuleConfig 返回打开泸州全部合法特殊玩法的配置，便于客户端全玩法开局。
func FullRuleConfig() RuleConfig {
	cfg := DefaultRuleConfig()
	cfg.DiscardPayAll = true
	cfg.SpecialPlays = []SpecialPlay{
		SpecialThreeLongFourKan, SpecialGui, SpecialThreeZhaoWin, SpecialCircle,
		SpecialAirFly, SpecialWaterDrift, SpecialBlackOpening, SpecialKunFourFan, SpecialRedBottom,
		SpecialHallBottomGui, SpecialQRCode,
	}
	cfg.BottomReveal = BottomRevealStart
	return cfg
}

// Enabled 判断一项特殊玩法是否开启。
func (c RuleConfig) Enabled(play SpecialPlay) bool {
	for _, configured := range c.SpecialPlays {
		if configured == play {
			return true
		}
	}
	return false
}

// IsLuzhou 判断是否为泸州玩法；零值按泸州处理。
func (c RuleConfig) IsLuzhou() bool {
	return c.Region == 0 || c.Region == RegionLuzhou
}

// IsXingwen 判断是否为兴文玩法。
func (c RuleConfig) IsXingwen() bool {
	return c.Region == RegionXingwen
}

// Validate 校验规则配置是否合法，并对缺省值做兜底。
func (c *RuleConfig) Validate() error {
	if c.Region == 0 {
		c.Region = RegionLuzhou
	}
	// 支持 2 人（二人房）、3 人（默认）与 4 人（四人轮庄房）；未指定时按 3 人处理。
	if c.MaxPlayers == 0 {
		c.MaxPlayers = 3
	}
	if c.MaxPlayers != 2 && c.MaxPlayers != 3 && c.MaxPlayers != 4 {
		return fmt.Errorf("房间人数必须为 2、3 或 4，当前为 %d", c.MaxPlayers)
	}

	if c.Region == RegionLuzhou {
		if c.BaseMode == 0 {
			c.BaseMode = BaseModePlain
		}
		start, ok := luzhouLadderStarts[c.BaseMode]
		if !ok {
			return fmt.Errorf("未知底分模式 %d", c.BaseMode)
		}
		// 底分阶梯由模式固定，不接受单独选择；旧配置（如加底 4/5）统一归一。
		c.BaseScore = start
		if c.Cap == 0 {
			if c.BaseMode == BaseModeAdd {
				c.Cap = 48
			} else {
				c.Cap = 32
			}
		}
		valid := luzhouAddCaps
		if c.BaseMode == BaseModePlain {
			valid = luzhouPlainCaps
		}
		if !valid[c.Cap] {
			if c.BaseMode == BaseModeAdd {
				return fmt.Errorf("泸州加底封顶必须为 48/96/128/256，当前为 %d", c.Cap)
			}
			return fmt.Errorf("泸州不加底封顶必须为 32/64/96/128，当前为 %d", c.Cap)
		}
		if c.QiaLuan == 0 {
			c.QiaLuan = QiaLuanDefault
		}
		if c.QiaLuan < QiaLuanDefault || c.QiaLuan > QiaLuan810 {
			return fmt.Errorf("未知恰乱档 %d", c.QiaLuan)
		}
	} else if c.Region == RegionXingwen {
		// 兴文不区分加底/不加底。
		c.BaseMode = BaseModePlain
		c.QiaLuan = QiaLuanDefault
		if c.BaseScore == 0 {
			c.BaseScore = 2
		}
		cap, ok := xingwenCaps[c.BaseScore]
		if !ok {
			return fmt.Errorf("兴文底分方案必须为 2/3/4、5/6/7、10/15/20 的起始值 2/5/10，当前为 %d", c.BaseScore)
		}
		if c.Cap == 0 {
			c.Cap = cap
		}
		if c.Cap != cap {
			return fmt.Errorf("兴文底分方案 %d 对应封顶 %d，当前为 %d", c.BaseScore, cap, c.Cap)
		}
	} else {
		return fmt.Errorf("未知地区玩法 %d", c.Region)
	}

	seen := make(map[SpecialPlay]bool, len(c.SpecialPlays))
	for _, play := range c.SpecialPlays {
		allowed := luzhouSpecialPlays
		if c.Region == RegionXingwen {
			allowed = xingwenSpecialPlays
		}
		if !allowed[play] {
			return fmt.Errorf("地区玩法不支持特殊玩法 %d", play)
		}
		if seen[play] {
			return fmt.Errorf("特殊玩法 %d 重复", play)
		}
		seen[play] = true
	}
	// 无限归是归的延伸子选项。旧房间可能只保存 17，统一补上普通归 4；
	// 算分端仍只按无限归计一次，避免同一招/垅被两种名堂重复叠加。
	if c.Region == RegionXingwen && seen[SpecialInfinityGui] && !seen[SpecialGui] {
		c.SpecialPlays = append(c.SpecialPlays, SpecialGui)
		seen[SpecialGui] = true
	}
	redBottom := seen[SpecialRedBottom]
	hallBottom := seen[SpecialHallBottomGui]
	if redBottom || hallBottom {
		if c.BottomReveal != BottomRevealStart && c.BottomReveal != BottomRevealEnd {
			return fmt.Errorf("红底或堂底归开启时底牌翻开时机必须为开局翻(1)或结束翻(2)，当前为 %d", c.BottomReveal)
		}
	} else {
		c.BottomReveal = BottomRevealUnspecified
	}
	if seen[SpecialBloodBattle] &&
		(redBottom || hallBottom || seen[SpecialQRCode]) {
		return fmt.Errorf("血战不能与红底、堂底归、二维码同时开启")
	}
	return nil
}

// EffectiveBase 返回按地区与胡息档位取值的底分。
// 泸州按模式固定阶梯：不加底 10 段 2、20 段 3…；加底 10 段 3、20 段 4…
func EffectiveBase(cfg RuleConfig, hu int) int {
	if cfg.IsXingwen() {
		return xingwenEffectiveBase(cfg, hu)
	}
	return luzhouEffectiveBase(cfg, hu)
}

func luzhouEffectiveBase(cfg RuleConfig, hu int) int {
	start, ok := luzhouLadderStarts[cfg.BaseMode]
	if !ok {
		start = luzhouLadderStarts[BaseModePlain]
	}
	if hu <= 0 {
		switch cfg.QiaLuan {
		case QiaLuan56:
			return 6
		case QiaLuan88:
			return 8
		case QiaLuan810:
			return 10
		default:
			// 无胡底分与 20 多胡一致。
			return start + 1
		}
	}
	// 恰乱只在梗胡（恰好 10 的整数倍）时替代档位底分。
	if hu%10 == 0 {
		switch cfg.QiaLuan {
		case QiaLuan56:
			if hu >= 40 {
				return 8
			}
			return 5
		case QiaLuan88, QiaLuan810:
			if hu >= 40 {
				return 10
			}
			return 8
		}
	}
	idx := hu/10 - 1
	if idx < 0 {
		idx = 0
	}
	return start + idx
}

func xingwenEffectiveBase(cfg RuleConfig, hu int) int {
	idx := huTierIndex(hu)
	if idx < 0 {
		// 无胡按中档底分（暂定口径）。
		idx = 1
	}
	step := 1
	if cfg.BaseScore == 10 {
		step = 5
	}
	return cfg.BaseScore + idx*step
}

// TierLabel 返回手册档位名称；泸州按梗/多胡，兴文按小/中/大/甲台。
func TierLabel(region Region, hu int) string {
	if region == RegionXingwen {
		tiers := [...]string{"小", "中", "大", "甲台", "双甲台", "三甲台", "四甲台", "五甲台"}
		if idx := huTierIndex(hu); idx >= 0 {
			return tiers[idx]
		}
		return ""
	}
	if hu < 10 {
		return ""
	}
	if hu%10 == 0 {
		return fmt.Sprintf("梗%d胡", hu)
	}
	return fmt.Sprintf("%d多胡", hu/10*10)
}

// huTierIndex 返回兴文档位序号：小=0、中=1、大=2、甲台=3、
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
