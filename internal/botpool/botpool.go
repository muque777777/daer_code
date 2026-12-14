package botpool

import (
	"context"
	"errors"
	"log/slog"
	"math/rand"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/muque777777/daer_code/internal/room"
	"github.com/muque777777/daer_code/pkg/database"
)

const (
	leaseKeyPrefix = "daer:bot:lease:"
	leaseTTL       = 60 * time.Second
	refreshEvery   = 5 * time.Second
	opTimeout      = 800 * time.Millisecond
	defaultSize    = 30
)

// claimScript 在租约键空闲时写入房间号并返回 1，保证多节点不会重复占用同一机器人。
var claimScript = redis.NewScript(`
if redis.call("EXISTS", KEYS[1]) == 0 then
  redis.call("SET", KEYS[1], ARGV[1], "PX", ARGV[2])
  return 1
end
return 0
`)

// refreshScript 只在租约仍属于本房间时续期。
var refreshScript = redis.NewScript(`
if redis.call("GET", KEYS[1]) == ARGV[1] then
  return redis.call("PEXPIRE", KEYS[1], ARGV[2])
end
return 0
`)

// releaseScript 只在租约仍属于本房间时删除，避免误删其他房间的占用。
var releaseScript = redis.NewScript(`
if redis.call("GET", KEYS[1]) == ARGV[1] then
  return redis.call("DEL", KEYS[1])
end
return 0
`)

// Pool 实现 room.BotPool：从数据库加载真实机器人账号，用 Redis 租约保证跨节点唯一占用，
// Redis 不可用时退化为进程内占用表。
type Pool struct {
	rdb   *redis.Client
	store *database.Store
	log   *slog.Logger
	size  int

	mu        sync.Mutex
	accounts  map[string][]room.BotAccount
	leases    map[string]string
	expanding map[string]bool
	closed    bool

	stop chan struct{}
	done chan struct{}
}

// New 创建连接独立于集群后端的机器人池客户端。
func New(addr, password string, db int, store *database.Store, log *slog.Logger, size int) *Pool {
	if log == nil {
		log = slog.Default()
	}
	if size <= 0 {
		size = defaultSize
	}
	return &Pool{
		rdb:       redis.NewClient(&redis.Options{Addr: addr, Password: password, DB: db}),
		store:     store,
		log:       log.With("component", "botpool"),
		size:      size,
		accounts:  make(map[string][]room.BotAccount),
		leases:    make(map[string]string),
		expanding: make(map[string]bool),
		stop:      make(chan struct{}),
		done:      make(chan struct{}),
	}
}

// Start 初始化两类机器人账号并启动租约续期协程。
func (p *Pool) Start(ctx context.Context) error {
	var firstErr error
	for _, kind := range []string{room.BotKindMatch, room.BotKindTraining} {
		if err := p.ensureAccounts(ctx, kind, p.size); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			p.log.Warn("load bot accounts failed", "kind", kind, "error", err)
		}
	}
	go p.refreshLoop()
	return firstErr
}

// Close 停止续期协程并关闭 Redis 连接。
func (p *Pool) Close() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	p.mu.Unlock()
	close(p.stop)
	<-p.done
	return p.rdb.Close()
}

func (p *Pool) ensureAccounts(ctx context.Context, kind string, size int) error {
	if err := p.store.EnsureBotAccounts(ctx, kind, size); err != nil {
		return err
	}
	accounts, err := p.store.ListBotAccounts(ctx, kind)
	if err != nil {
		return err
	}
	if len(accounts) == 0 {
		return errors.New("bot pool is empty")
	}
	p.mu.Lock()
	p.accounts[kind] = toRoomAccounts(accounts)
	p.mu.Unlock()
	return nil
}

// toRoomAccounts 把数据库模型转换为房间侧账号模型。
func toRoomAccounts(list []database.BotAccount) []room.BotAccount {
	out := make([]room.BotAccount, len(list))
	for i, account := range list {
		out[i] = room.BotAccount{UserID: account.UserID, Nickname: account.Nickname, AvatarURL: account.AvatarURL}
	}
	return out
}

// Lease 为房间占用一个空闲机器人；池按 90% 使用率触发扩容。
func (p *Pool) Lease(ctx context.Context, kind, roomID string) (room.BotAccount, error) {
	if roomID == "" {
		return room.BotAccount{}, errors.New("bot lease requires room id")
	}
	accounts := p.snapshotAccounts(kind)
	if len(accounts) == 0 {
		if err := p.ensureAccounts(context.Background(), kind, p.size); err != nil {
			return room.BotAccount{}, err
		}
		accounts = p.snapshotAccounts(kind)
	}
	if len(accounts) == 0 {
		return room.BotAccount{}, errors.New("no bot accounts")
	}
	start := rand.Intn(len(accounts))
	for i := 0; i < len(accounts); i++ {
		account := accounts[(start+i)%len(accounts)]
		// 已被本节点其他房间占用（或本房间已拿到）的账号不再重复分配。
		if _, leased := p.leaseOwner(account.UserID); leased {
			continue
		}
		if p.claim(ctx, account.UserID, roomID) {
			p.track(account.UserID, roomID)
			p.maybeExpand(kind)
			return account, nil
		}
	}
	p.maybeExpand(kind)
	return room.BotAccount{}, errors.New("no idle bot account")
}

// Release 异步归还租约；botIDs 为空或不属于该房间时忽略。
func (p *Pool) Release(roomID string, botIDs []string) {
	if len(botIDs) == 0 {
		return
	}
	p.mu.Lock()
	targets := make([]string, 0, len(botIDs))
	for _, id := range botIDs {
		if owner, ok := p.leases[id]; ok && owner == roomID {
			delete(p.leases, id)
			targets = append(targets, id)
		}
	}
	p.mu.Unlock()
	if len(targets) == 0 {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), opTimeout)
		defer cancel()
		for _, id := range targets {
			if err := releaseScript.Run(ctx, p.rdb, []string{leaseKeyPrefix + id}, roomID).Err(); err != nil {
				p.log.Warn("release bot lease failed", "bot_id", id, "error", err)
			}
		}
	}()
}

// Adopt 在节点恢复房间快照后重新登记机器人租约。
func (p *Pool) Adopt(roomID string, accounts []room.BotAccount) {
	if len(accounts) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), opTimeout)
	defer cancel()
	for _, account := range accounts {
		if !p.claim(ctx, account.UserID, roomID) {
			p.log.Warn("declare bot lease failed", "bot_id", account.UserID, "room_id", roomID)
			continue
		}
		p.track(account.UserID, roomID)
	}
}

func (p *Pool) leaseOwner(botID string) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	owner, ok := p.leases[botID]
	return owner, ok
}

func (p *Pool) claim(ctx context.Context, botID, roomID string) bool {
	if _, leased := p.leaseOwner(botID); leased {
		return false
	}
	cctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	res, err := claimScript.Run(cctx, p.rdb,
		[]string{leaseKeyPrefix + botID}, roomID, leaseTTL.Milliseconds()).Int()
	if err != nil {
		// Redis 不可用时退化为进程内占用：单节点仍能正常出牌，多节点可能重复。
		p.log.Warn("bot lease redis unavailable, falling back to local", "error", err)
		return true
	}
	return res == 1
}

func (p *Pool) track(botID, roomID string) {
	p.mu.Lock()
	p.leases[botID] = roomID
	p.mu.Unlock()
}

func (p *Pool) snapshotAccounts(kind string) []room.BotAccount {
	p.mu.Lock()
	defer p.mu.Unlock()
	list := p.accounts[kind]
	out := make([]room.BotAccount, len(list))
	copy(out, list)
	return out
}

func (p *Pool) refreshLoop() {
	defer close(p.done)
	ticker := time.NewTicker(refreshEvery)
	defer ticker.Stop()
	for {
		select {
		case <-p.stop:
			return
		case <-ticker.C:
			p.refresh()
		}
	}
}

// refresh 续期所有本地租约；租约丢失时尝试重新占用，失败则放弃本地记录。
func (p *Pool) refresh() {
	p.mu.Lock()
	leases := make(map[string]string, len(p.leases))
	for botID, roomID := range p.leases {
		leases[botID] = roomID
	}
	p.mu.Unlock()
	if len(leases) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), opTimeout)
	defer cancel()
	for botID, roomID := range leases {
		key := leaseKeyPrefix + botID
		res, err := refreshScript.Run(ctx, p.rdb, []string{key}, roomID, leaseTTL.Milliseconds()).Int()
		if err != nil {
			// Redis 抖动时保留本地租约，等待下一轮续期。
			continue
		}
		if res == 1 {
			continue
		}
		if ok, _ := claimScript.Run(ctx, p.rdb, []string{key}, roomID, leaseTTL.Milliseconds()).Int(); ok == 1 {
			continue
		}
		p.mu.Lock()
		if p.leases[botID] == roomID {
			delete(p.leases, botID)
		}
		p.mu.Unlock()
		p.log.Warn("bot lease lost", "bot_id", botID, "room_id", roomID)
	}
}

// maybeExpand 在某类机器人使用率达到 90% 时异步扩容 10%。
func (p *Pool) maybeExpand(kind string) {
	p.mu.Lock()
	used, total := 0, len(p.accounts[kind])
	for _, account := range p.accounts[kind] {
		if _, ok := p.leases[account.UserID]; ok {
			used++
		}
	}
	if total == 0 || used*10 < total*9 || p.expanding[kind] {
		p.mu.Unlock()
		return
	}
	p.expanding[kind] = true
	p.mu.Unlock()
	go p.expand(kind)
}

func (p *Pool) expand(kind string) {
	defer func() {
		p.mu.Lock()
		delete(p.expanding, kind)
		p.mu.Unlock()
	}()
	p.mu.Lock()
	total := len(p.accounts[kind])
	p.mu.Unlock()
	if total <= 0 {
		total = p.size
	}
	inc := total / 10
	if inc < 1 {
		inc = 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.store.EnsureBotAccounts(ctx, kind, total+inc); err != nil {
		p.log.Warn("expand bot pool failed", "kind", kind, "error", err)
		return
	}
	accounts, err := p.store.ListBotAccounts(ctx, kind)
	if err != nil {
		p.log.Warn("reload bot accounts failed", "kind", kind, "error", err)
		return
	}
	p.mu.Lock()
	p.accounts[kind] = toRoomAccounts(accounts)
	p.mu.Unlock()
	p.log.Info("bot pool expanded", "kind", kind, "size", len(accounts))
}
