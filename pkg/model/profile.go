package model

// Profile 是玩家的游戏资料。
type Profile struct {
	Nickname  string `json:"nickname"`
	AvatarURL string `json:"avatar_url"`
	UpdatedAt int64  `json:"updated_at"`
}
