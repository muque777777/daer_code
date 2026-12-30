package game

// AwakeSettlement 是四人房醒家（轮空者）的本局结算明细。
// 醒家是收钱方：有人胡牌时由胡牌者支付一份；荒庄时三名上桌者各支付一份。
type AwakeSettlement struct {
	Seat    int
	Base    int
	Fan     int
	Points  int
	Total   int
	Payers  []int
	Reasons []string
}

// ComputeAwakeSettlement 按 1.01 第一章（七）计算醒家结算；仅兴文四人房生效。
// activeSeats 为上桌三家的座位号，awakeSeat 为轮空醒家座位号。
func ComputeAwakeSettlement(cfg RuleConfig, res *RoundResult, awakeSeat int, activeSeats []int) *AwakeSettlement {
	if res == nil || !cfg.IsXingwen() || awakeSeat < 0 {
		return nil
	}
	switch res.Reason {
	case "hu":
		smallBase := cfg.BaseScore
		if smallBase <= 0 {
			smallBase = 2
		}
		base := smallBase / 2
		if base < 1 {
			base = 1
		}
		fan := res.Score.Fan
		if fan < 1 {
			fan = 1
		}
		points := capAwakePoints(cfg, base*fan)
		if res.WinnerSeat < 0 || res.WinnerSeat == awakeSeat {
			return nil
		}
		return &AwakeSettlement{
			Seat:    awakeSeat,
			Base:    base,
			Fan:     fan,
			Points:  points,
			Total:   points,
			Payers:  []int{res.WinnerSeat},
			Reasons: []string{"hu"},
		}
	case "draw":
		base := EffectiveBase(cfg, 21) // 大胡底分：2/3/4→4、5/6/7→7、10/15/20→20
		mult := 1
		var reasons []string
		if cfg.Enabled(SpecialInfinityGui) {
			mult *= 2
			reasons = append(reasons, "unlimited_gui")
		}
		if cfg.Enabled(SpecialRedBottom) && res.Score.BottomCard.Valid() && res.Score.BottomCard.IsRed() {
			mult *= 2
			reasons = append(reasons, "red_bottom")
		}
		if len(activeSeats) == 0 {
			return nil
		}
		points := capAwakePoints(cfg, base*mult)
		payers := make([]int, 0, len(activeSeats))
		for _, seat := range activeSeats {
			if seat != awakeSeat {
				payers = append(payers, seat)
			}
		}
		if len(payers) == 0 {
			return nil
		}
		return &AwakeSettlement{
			Seat:    awakeSeat,
			Base:    base,
			Fan:     mult,
			Points:  points,
			Total:   points * len(payers),
			Payers:  payers,
			Reasons: reasons,
		}
	default:
		return nil
	}
}

func capAwakePoints(cfg RuleConfig, points int) int {
	if cfg.Cap > 0 && points > cfg.Cap {
		return cfg.Cap
	}
	return points
}
