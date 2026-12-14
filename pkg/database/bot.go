package database

import (
	"context"
	"fmt"
	"strings"
)

// 机器人账号类型：匹配房机器人伪装真人，训练房机器人明示身份。
const (
	BotKindMatch    = "match"
	BotKindTraining = "training"
)

// BotAccount 是一个可分配给房间的机器人账号，user_id 为数据库真实用户 ID。
type BotAccount struct {
	UserID    string
	Nickname  string
	AvatarURL string
}

// botSchemaMigration 增加机器人账号标记；openid 使用 bot:<kind>:<序号> 前缀，
// 登录流程无法命中这些账号，device_id 保持为空。
var botSchemaMigration = migration{version: 17, statements: []string{
	`ALTER TABLE daer_users ADD COLUMN IF NOT EXISTS is_bot BOOLEAN NOT NULL DEFAULT FALSE`,
	`ALTER TABLE daer_users ADD COLUMN IF NOT EXISTS bot_kind TEXT NOT NULL DEFAULT ''`,
	`CREATE INDEX IF NOT EXISTS idx_daer_users_bots
		ON daer_users (bot_kind) WHERE is_bot`,
}}

// botNamePool 是匹配房机器人昵称池，贴近常见真人昵称。
var botNamePool = []string{
	"阿强", "小雨", "老王", "阿珍", "大熊", "小美", "东哥", "阿杰", "花花", "老李",
	"小陈", "阿龙", "婷婷", "阿伟", "小芳", "老张", "阿彬", "小莉", "石头", "阿涛",
	"阿敏", "大勇", "阿辉", "燕子", "老刘", "阿凯", "小娟", "阿斌", "阿丽", "强子",
}

// botAvatarColors 是机器人头像的底色，按账号序号循环使用。
var botAvatarColors = []string{
	"%23f6c6c6", "%23f8d9a0", "%23cfe8b6", "%23b8dff0", "%23c9c6f0", "%23f0c6e0",
	"%23d8d8d8", "%23f5e6a8", "%23b6e2d3", "%23e0c4f0",
}

// botNickname 生成机器人昵称：训练房明示「机器人xxx」，匹配房使用真人化昵称。
func botNickname(kind string, n int) string {
	if kind == BotKindTraining {
		return fmt.Sprintf("机器人%03d", n)
	}
	name := botNamePool[(n-1)%len(botNamePool)]
	if n > len(botNamePool) {
		name = fmt.Sprintf("%s%d", name, (n-1)/len(botNamePool)+1)
	}
	return name
}

// botAvatarSVG 生成卡通头像的 data URI，避免依赖静态资源路径。
func botAvatarSVG(n int) string {
	color := botAvatarColors[(n-1)%len(botAvatarColors)]
	// 眼睛与微笑的位置按序号微调，让不同机器人头像略有差异。
	eyeY := 24 + n%3
	mouthY := 39 + n%2
	svg := fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64">`+
		`<rect width="64" height="64" rx="32" fill="%s"/>`+
		`<circle cx="32" cy="34" r="20" fill="%%23ffffff" opacity="0.9"/>`+
		`<circle cx="25" cy="%d" r="3" fill="%%23334455"/>`+
		`<circle cx="39" cy="%d" r="3" fill="%%23334455"/>`+
		`<path d="M25 %d q7 6 14 0" stroke="%%23334455" stroke-width="2" fill="none" stroke-linecap="round"/>`+
		`</svg>`, color, eyeY, eyeY, mouthY)
	// 百分号编码保留字符，避免头像地址在 HTML 属性或 URL 解析中被截断。
	return "data:image/svg+xml;charset=utf-8," + strings.NewReplacer(
		"#", "%23", "<", "%3C", ">", "%3E", `"`, "%22", " ", "%20",
	).Replace(svg)
}

// EnsureBotAccounts 确保某类机器人账号至少有 target 个；已存在的账号不会重复创建。
func (s *Store) EnsureBotAccounts(ctx context.Context, kind string, target int) error {
	if target <= 0 {
		return nil
	}
	var count int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM daer_users WHERE is_bot AND bot_kind = $1`, kind).Scan(&count); err != nil {
		return err
	}
	if count >= target {
		return nil
	}
	for n := 1; n <= target; n++ {
		openID := fmt.Sprintf("bot:%s:%04d", kind, n)
		if _, err := s.db.ExecContext(ctx, `INSERT INTO daer_users
			(openid, nickname, avatar_url, is_bot, bot_kind)
			VALUES ($1, $2, $3, TRUE, $4)
			ON CONFLICT DO NOTHING`,
			openID, botNickname(kind, n), botAvatarSVG(n), kind); err != nil {
			return err
		}
	}
	return nil
}

// ListBotAccounts 返回某类机器人账号，按 user_id 升序，供机器人池加载。
func (s *Store) ListBotAccounts(ctx context.Context, kind string) ([]BotAccount, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT user_id, nickname, avatar_url
		FROM daer_users WHERE is_bot AND bot_kind = $1 ORDER BY user_id`, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var accounts []BotAccount
	for rows.Next() {
		var account BotAccount
		if err = rows.Scan(&account.UserID, &account.Nickname, &account.AvatarURL); err != nil {
			return nil, err
		}
		accounts = append(accounts, account)
	}
	return accounts, rows.Err()
}
