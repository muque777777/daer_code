package game

import "fmt"

// BaseMode 是底分模式。
type BaseMode int

const (
	// BaseModeAdd 加底：底家额外计分，赢家额外从底家扣分。
	BaseModeAdd BaseMode = 1
	// BaseModePlain 不加底：底家不参与加分，纯玩家间竞技。
	BaseModePlain BaseMode = 2
)

// QiaLuanMode 是「恰乱」档位，决定恰胡与乱胡的番数。
type QiaLuanMode int

const (
	// QiaLuanDefault 默认：恰胡 2 翻 / 乱胡 2 翻。
	QiaLuanDefault QiaLuanMode = 1
	// QiaLuan56 恰五乱六：恰胡 5 翻 / 乱胡 6 翻。
	QiaLuan56 QiaLuanMode = 2
	// QiaLuan88 恰八乱八：恰胡 8 翻 / 乱胡 8 翻。
	QiaLuan88 QiaLuanMode = 3
	// QiaLuan810 恰八乱十：恰胡 8 翻 / 乱胡 10 翻。
	QiaLuan810 QiaLuanMode = 4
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

// SpecialPlay 是手册第 3～16 项特殊玩法；自摸翻倍和放炮包赔沿用独立开关。
type SpecialPlay int

const (
	SpecialThreeLongFourKan SpecialPlay = 3
	SpecialGui              SpecialPlay = 4
	SpecialThreeZhaoWin     SpecialPlay = 5
	SpecialCircle           SpecialPlay = 6
	SpecialAirFly           SpecialPlay = 7
	SpecialBlackOpening     SpecialPlay = 8
	SpecialKunGui           SpecialPlay = 9
	SpecialRedBottom        SpecialPlay = 10
	SpecialHallBottomGui    SpecialPlay = 11
	SpecialQRCode           SpecialPlay = 12
	SpecialBloodBattle      SpecialPlay = 13
	SpecialWaterDrift       SpecialPlay = 14
	SpecialSeaBottom        SpecialPlay = 15
	SpecialSeaBottomPao     SpecialPlay = 16
)

// RuleConfig 是创建房间时由客户端选择的行牌与计分规则。
// RuleConfig 行牌与计分规则。
type RuleConfig struct {
	MaxPlayers     int
	BaseMode       BaseMode
	BaseScore      int
	Cap            int
	QiaLuan        QiaLuanMode
	SelfDrawDouble bool
	DiscardPayAll  bool
	// SpecialPlays 存放 SpecialThreeLongFourKan～SpecialSeaBottomPao。
	SpecialPlays []SpecialPlay
}

// 允许的底分档与封顶档；280 为手册记载的兴文本地上封顶，512 为高封顶档。
var (
	addBaseScores   = map[int]bool{3: true, 4: true, 5: true, 6: true, 7: true}
	plainBaseScores = map[int]bool{2: true, 3: true, 4: true}
	validCaps       = map[int]bool{48: true, 96: true, 128: true, 256: true, 280: true, 512: true}
)

// DefaultRuleConfig 返回加底 4 底、封顶 96 颗、默认恰乱、自摸翻倍的配置。
func DefaultRuleConfig() RuleConfig {
	return RuleConfig{
		MaxPlayers:     3,
		BaseMode:       BaseModeAdd,
		BaseScore:      4,
		Cap:            96,
		QiaLuan:        QiaLuanDefault,
		SelfDrawDouble: true,
	}
}

// FullRuleConfig 返回打开全部 16 项特殊玩法的配置，便于客户端全玩法开局。
func FullRuleConfig() RuleConfig {
	cfg := DefaultRuleConfig()
	cfg.DiscardPayAll = true
	for play := SpecialThreeLongFourKan; play <= SpecialSeaBottomPao; play++ {
		cfg.SpecialPlays = append(cfg.SpecialPlays, play)
	}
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

// Validate 校验规则配置是否合法，并对缺省值做兜底。
func (c *RuleConfig) Validate() error {
	if c.BaseMode == 0 {
		c.BaseMode = BaseModeAdd
	}
	switch c.BaseMode {
	case BaseModeAdd:
		if !addBaseScores[c.BaseScore] {
			return fmt.Errorf("加底模式下底分必须为 3/4/5/6/7，当前为 %d", c.BaseScore)
		}
	case BaseModePlain:
		if !plainBaseScores[c.BaseScore] {
			return fmt.Errorf("不加底模式下底分必须为 2/3/4，当前为 %d", c.BaseScore)
		}
	default:
		return fmt.Errorf("未知底分模式 %d", c.BaseMode)
	}

	if c.Cap == 0 {
		c.Cap = 96
	}
	if !validCaps[c.Cap] {
		return fmt.Errorf("封顶必须为 48/96/128/256/280/512，当前为 %d", c.Cap)
	}
	if c.QiaLuan == 0 {
		c.QiaLuan = QiaLuanDefault
	}
	if _, _, ok := c.qiaLuanFan(c.QiaLuan); !ok {
		return fmt.Errorf("未知恰乱档 %d", c.QiaLuan)
	}

	seen := make(map[SpecialPlay]bool, len(c.SpecialPlays))
	for _, play := range c.SpecialPlays {
		if play < SpecialThreeLongFourKan || play > SpecialSeaBottomPao {
			return fmt.Errorf("未知特殊玩法 %d", play)
		}
		if seen[play] {
			return fmt.Errorf("特殊玩法 %d 重复", play)
		}
		seen[play] = true
	}
	return nil
}

// QiaFan 返回恰胡番数。
func (c RuleConfig) QiaFan() int {
	fan, _, _ := c.qiaLuanFan(c.QiaLuan)
	return fan
}

// LuanFan 返回乱胡番数。
func (c RuleConfig) LuanFan() int {
	_, fan, _ := c.qiaLuanFan(c.QiaLuan)
	return fan
}

func (RuleConfig) qiaLuanFan(mode QiaLuanMode) (qia, luan int, ok bool) {
	switch mode {
	case QiaLuanDefault:
		return 2, 2, true
	case QiaLuan56:
		return 5, 6, true
	case QiaLuan88:
		return 8, 8, true
	case QiaLuan810:
		return 8, 10, true
	default:
		return 0, 0, false
	}
}
