package room

import (
	"context"
	"math/rand"
	"time"
)

// 机器人账号类型：匹配房机器人伪装真人，训练房机器人明示身份。
const (
	BotKindMatch    = "match"
	BotKindTraining = "training"
)

const (
	// trainingBotDelay 是训练房机器人固定思考时间。
	trainingBotDelay = time.Second
	// botFillRetry 是补位失败后的重试间隔。
	botFillRetry = 3 * time.Second
)

// BotAccount 是机器人池分配给房间的账号，UserID 为数据库真实用户 ID。
type BotAccount struct {
	UserID    string
	Nickname  string
	AvatarURL string
}

// BotPool 提供机器人账号租约；房间只负责占用与释放，续租由池内部完成。
type BotPool interface {
	Lease(ctx context.Context, kind, roomID string) (BotAccount, error)
	Release(roomID string, botIDs []string)
	Adopt(roomID string, accounts []BotAccount)
}

// botMatchEnabled 报告匹配房是否允许补充机器人。
func (r *Room) botMatchEnabled() bool {
	return r.opts.Bots != nil && !r.opts.DisableMatchBots
}

// addBotMemberLocked 把机器人放入空座位并置为已准备。
func (r *Room) addBotMemberLocked(account BotAccount) bool {
	if account.UserID == "" || r.members[account.UserID] != nil {
		return false
	}
	seat := r.nextSeat()
	if seat < 0 {
		return false
	}
	r.members[account.UserID] = &member{
		userID:    account.UserID,
		nickname:  account.Nickname,
		avatarURL: account.AvatarURL,
		seat:      seat,
		ready:     true,
		isBot:     true,
	}
	r.dirty = true
	return true
}

// seatTrainingBotsLocked 为训练房租用并安置机器人，数量按房间人数补满（2 人房 1 个、3 人房 2 个、4 人房 3 个）；失败时回滚已租账号。
func (r *Room) seatTrainingBotsLocked() bool {
	if r.opts.Bots == nil {
		return false
	}
	want := r.maxPlayers - 1
	leased := make([]string, 0, want)
	for i := 0; i < want && len(r.members) < r.maxPlayers; i++ {
		account, err := r.opts.Bots.Lease(context.Background(), BotKindTraining, r.id)
		if err != nil {
			r.opts.Bots.Release(r.id, leased)
			return false
		}
		if !r.addBotMemberLocked(account) {
			leased = append(leased, account.UserID)
			r.opts.Bots.Release(r.id, leased)
			return false
		}
		leased = append(leased, account.UserID)
	}
	return len(r.members) >= r.maxPlayers
}

// evictBotLocked 在真人进入满员匹配房时移除一个机器人腾出座位。
func (r *Room) evictBotLocked() bool {
	members := r.membersBySeat()
	for i := len(members) - 1; i >= 0; i-- {
		if members[i].isBot {
			r.removeMemberLocked(members[i].userID)
			return true
		}
	}
	return false
}

// botAccountsLocked 返回房间内全部机器人账号，供节点恢复后重新登记租约。
func (r *Room) botAccountsLocked() []BotAccount {
	accounts := make([]BotAccount, 0)
	for _, m := range r.membersBySeat() {
		if m.isBot {
			accounts = append(accounts, BotAccount{UserID: m.userID, Nickname: m.nickname, AvatarURL: m.avatarURL})
		}
	}
	return accounts
}

// removeBotsLocked 移除房间内全部机器人并释放租约。
func (r *Room) removeBotsLocked() {
	ids := make([]string, 0)
	for _, m := range r.members {
		if m.isBot {
			ids = append(ids, m.userID)
		}
	}
	for _, id := range ids {
		r.removeMemberLocked(id)
	}
}

// readyBotsLocked 把机器人置为已准备：机器人始终在线，无需真人操作。
func (r *Room) readyBotsLocked() {
	for _, m := range r.members {
		if m.isBot {
			m.ready = true
		}
	}
}

// hasBotLocked 报告房间内是否存在机器人。
func (r *Room) hasBotLocked() bool {
	for _, m := range r.members {
		if m.isBot {
			return true
		}
	}
	return false
}

// realMemberCountLocked 返回房间内真人数量。
func (r *Room) realMemberCountLocked() int {
	real := 0
	for _, m := range r.members {
		if !m.isBot {
			real++
		}
	}
	return real
}

// scheduleBotFillLocked 在最后一个真人进入后开始补位倒计时。
func (r *Room) scheduleBotFillLocked() {
	if !r.botMatchEnabled() || !r.isMatch || r.status != StatusWaiting || len(r.members) >= r.maxPlayers {
		r.botFillDeadline = time.Time{}
		return
	}
	delay := r.opts.BotFillMin
	if span := r.opts.BotFillMax - r.opts.BotFillMin; span > 0 {
		delay += time.Duration(rand.Int63n(int64(span)))
	}
	r.botFillDeadline = r.opts.Now().Add(delay)
}

// fillBotsLocked 在补位倒计时到期后把匹配房补齐到满员。
func (r *Room) fillBotsLocked(now time.Time) {
	if !r.botMatchEnabled() || !r.isMatch || r.status != StatusWaiting ||
		len(r.members) >= r.maxPlayers || r.botFillDeadline.IsZero() || now.Before(r.botFillDeadline) {
		return
	}
	added := 0
	for len(r.members) < r.maxPlayers {
		account, err := r.opts.Bots.Lease(context.Background(), BotKindMatch, r.id)
		if err != nil {
			break
		}
		if !r.addBotMemberLocked(account) {
			r.opts.Bots.Release(r.id, []string{account.UserID})
			break
		}
		added++
	}
	if added == 0 {
		r.botFillDeadline = now.Add(botFillRetry)
		return
	}
	if len(r.members) >= r.maxPlayers {
		r.botFillDeadline = time.Time{}
	} else {
		r.botFillDeadline = now.Add(botFillRetry)
	}
	r.lastActionAt = now
	// 补位后真人可能已全部准备，直接开局，避免机器人进房后卡在等待阶段。
	if r.allReady() {
		if err := r.startGame(); err != nil {
			r.log.Warn("start game after bot fill failed", "error", err)
		}
		return
	}
	r.broadcastRoomState()
	r.syncMatchLocked()
}

// applyBotActions 按机器人各自的思考延迟推进托管动作。
func (r *Room) applyBotActions(now time.Time) {
	if r.status != StatusPlaying || r.engine == nil {
		return
	}
	for _, m := range r.membersBySeat() {
		if !m.isBot {
			continue
		}
		engineSeat := r.engineSeatOf(m.seat)
		if engineSeat < 0 || !r.engine.NeedsAction(engineSeat) {
			m.botActAt = time.Time{}
			continue
		}
		if m.botActAt.IsZero() {
			m.botActAt = now.Add(r.botActDelay())
			continue
		}
		if now.Before(m.botActAt) {
			continue
		}
		m.botActAt = time.Time{}
		if !r.smartTrusteeAct(m.seat) {
			continue
		}
		r.lastActionAt = now
		r.afterGameAction()
		if r.status != StatusPlaying {
			return
		}
	}
}

// botActDelay 返回机器人本次出牌延迟：训练房固定 1 秒，匹配房模拟真人思考。
func (r *Room) botActDelay() time.Duration {
	if !r.isMatch {
		return trainingBotDelay
	}
	delay := r.opts.BotActMin
	if span := r.opts.BotActMax - r.opts.BotActMin; span > 0 {
		delay += time.Duration(rand.Int63n(int64(span)))
	}
	return delay
}
