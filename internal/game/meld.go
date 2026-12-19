package game

// MeldKind 是组合类型。
type MeldKind int

const (
	// MeldPeng 碰：明刻，3 张相同（2 张手牌 + 1 张他家舍牌）。
	MeldPeng MeldKind = iota + 1
	// MeldKan 坎（砍）：暗刻，3 张相同。
	MeldKan
	// MeldZhao 招：明杠，4 张相同（已有坎再进第 4 张）。
	MeldZhao
	// MeldLong 垅（隆）：暗杠，4 张相同。
	MeldLong
	// MeldChi 吃：顺列，3 张相连或二七十 / 一二三。
	MeldChi
	// MeldPair 将牌：招/垅后手牌中作为将牌的一对，仅用于手牌拆分。
	MeldPair
)

// String 返回组合类型名称。
func (k MeldKind) String() string {
	switch k {
	case MeldPeng:
		return "碰"
	case MeldKan:
		return "坎"
	case MeldZhao:
		return "招"
	case MeldLong:
		return "垅"
	case MeldChi:
		return "吃"
	case MeldPair:
		return "将"
	default:
		return "未知"
	}
}

// IsQuad 判断该组合是否为 4 张的组合（招 / 垅）。
func (k MeldKind) IsQuad() bool {
	return k == MeldZhao || k == MeldLong
}

// IsTriple 判断该组合是否为 3 张相同（碰 / 坎）。
func (k MeldKind) IsTriple() bool {
	return k == MeldPeng || k == MeldKan
}

// Meld 是一个已说明／已展示的组合。
type Meld struct {
	Kind MeldKind
	// Cards 组合内的牌。碰/坎 3 张、招/垅 4 张、吃 3 张。
	// 展示契约：有来源（FromSeat >= 0）的明牌把来源牌固定放在最后一张，
	// 即碰/吃为 Cards[2]、招为 Cards[3]；前端据此高亮来源牌并指向来源座位。
	Cards []Card
	// FromSeat 该组合来源座位（碰/吃来自舍牌时记录；自摸的坎/垅/招为 -1）。
	FromSeat int
}

// Face 返回组合的代表牌面（取第一张）。吃组合亦返回第一张，仅用于展示。
func (m Meld) Face() Card {
	if len(m.Cards) == 0 {
		return Card{}
	}
	return m.Cards[0]
}

// meldHu 按手册「对外四级动作」表计算碰/坎/招/垅的胡数。
// 黑小：1/6/9/12；黑大：3/9/12/15；红小：6/9/12/15；红大：9/12/15/18。
var meldHuByBase = map[int][3]int{
	1: {6, 9, 12},   // 黑小：坎/招/垅
	3: {9, 12, 15},  // 黑大：坎/招/垅
	6: {9, 12, 15},  // 红小：坎/招/垅
	9: {12, 15, 18}, // 红大：坎/招/垅
}

func meldHu(kind MeldKind, face Card) int {
	var base int
	switch {
	case face.IsRed() && face.IsUpper():
		base = 9 // 红大 碰
	case face.IsRed():
		base = 6 // 红小 碰
	case face.IsUpper():
		base = 3 // 黑大 碰
	default:
		base = 1 // 黑小 碰
	}
	if kind == MeldPeng {
		return base
	}
	pos := int(kind) - int(MeldKan)
	if pos < 0 || pos > 2 {
		return 0
	}
	return meldHuByBase[base][pos]
}
