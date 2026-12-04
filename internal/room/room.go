// Package room 定义房间的共享领域常量与 match label 结构，
// 供 service 与 match 共同依赖，避免 match 反向依赖 service。
package room

const (
	StatusWaiting       = "waiting"
	StatusPlaying       = "playing"
	StatusBetweenRounds = "between_rounds" // 一局结束，等待所有玩家准备开启下一局
	StatusDissolved     = "dissolved"
)

// Label 是写入 Nakama match label 的房间信息。
type Label struct {
	RoomID         string `json:"room_id"`
	OwnerID        string `json:"owner_id"`
	GameMode       string `json:"game_mode"`
	MaxPlayers     int    `json:"max_players"`
	BaseScore      int    `json:"base_score"`
	Rounds         int    `json:"rounds"`
	Status         string `json:"status"`
	BaseMode       int    `json:"base_mode"`
	ScoreCap       int    `json:"score_cap"`
	QiaLuanMode    int    `json:"qia_luan_mode"`
	SelfDrawDouble bool   `json:"self_draw_double"`
	DiscardPayAll  bool   `json:"discard_pay_all"`
	SpecialPlays   []int  `json:"special_plays"`
	CompetitionID  string `json:"competition_id"`
}
