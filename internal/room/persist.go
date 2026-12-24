package room

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/game"
)

const snapshotVersion = 3

// SnapshotStore 持久化房间全量快照；由 Redis 实现，测试可用内存替身。
type SnapshotStore interface {
	Save(ctx context.Context, roomID string, data []byte) error
	Delete(ctx context.Context, roomID string) error
	LoadAll(ctx context.Context) (map[string][]byte, error)
}

var errDissolvedSnapshot = errors.New("snapshot belongs to a dissolved room")

// roomSnapshot 是房间 actor 的完整可序列化状态。
type roomSnapshot struct {
	Version       int
	RoomID        string
	OwnerID       string
	GameMode      string
	CompetitionID string
	Rules         game.RuleConfig
	Rounds        int
	MaxPlayers    int
	Status        string
	Epoch         uint16
	Seq           uint32
	Round         int
	NextDeal      int
	// RoundDealer 是本局真实庄家座位；四人轮庄房恢复后据此重建引擎座位映射。
	RoundDealer     int
	CircleIndex     int
	CircleStartDeal int
	TotalDeltas     []int
	RoundSettled    bool
	FinalRound      bool
	LastResult      int
	RoundID         string
	RoundStartedAt  time.Time
	RoundPersisted  bool
	// RoundSettles 保存本局已产生的结算明细，重启后落库仍能带出完整算分过程。
	RoundSettles []roundSettle
	LastActionAt time.Time
	// 训练房标记：机器人明示身份并跨场次常驻。
	Training bool
	// 测试房标记：归属后台标记的测试比赛，可应用预设手牌。
	IsTest bool
	// 匹配房状态：匹配房无房主，重启后仍需继续参与匹配。
	IsMatch          bool
	MatchFingerprint string
	MatchRequest     []byte
	CreatedAt        time.Time
	// WaitDeadline 是匹配场结算后的等待截止时间；重启后继续按原时限回收。
	WaitDeadline time.Time
	// 场结算状态：重启后仍能恢复最近一场战绩与进行中的场 ID。
	SessionID        string
	SessionStartedAt time.Time
	SessionSettled   bool
	LastSession      *daerapi.SessionResult
	Members          []memberSnapshot
	Engine           *game.PersistState
}

type memberSnapshot struct {
	UserID      string
	Nickname    string
	AvatarURL   string
	Seat        int
	Ready       bool
	TrusteeMode string
	TrusteeAuto bool
	// Left 表示匹配场已主动退出但座位保留，重启后仍需由托管代打并保留预留。
	Left     bool
	LeftAt   time.Time
	IsBot    bool
	ClientIP string
	// JoinSource/InviterNickname 保留首次进房来源，重启后广播一致。
	JoinSource      daerapi.JoinSource
	InviterNickname string
}

func (r *Room) buildSnapshot() roomSnapshot {
	members := make([]memberSnapshot, 0, len(r.members))
	for _, m := range r.members {
		members = append(members, memberSnapshot{
			UserID:          m.userID,
			Nickname:        m.nickname,
			AvatarURL:       m.avatarURL,
			Seat:            m.seat,
			Ready:           m.ready,
			TrusteeMode:     m.trusteeMode,
			TrusteeAuto:     m.trusteeAuto,
			Left:            m.left,
			LeftAt:          m.leftAt,
			IsBot:           m.isBot,
			ClientIP:        m.clientIP,
			JoinSource:      m.joinSource,
			InviterNickname: m.inviterNickname,
		})
	}
	snapshot := roomSnapshot{
		Version:          snapshotVersion,
		RoomID:           r.id,
		OwnerID:          r.ownerID,
		GameMode:         r.gameMode,
		CompetitionID:    r.competitionID,
		Rules:            r.rules,
		Rounds:           r.rounds,
		MaxPlayers:       r.maxPlayers,
		Status:           r.status,
		Epoch:            r.epoch,
		Seq:              r.seq,
		Round:            r.round,
		NextDeal:         r.nextDeal,
		RoundDealer:      r.roundDealer,
		CircleIndex:      r.circleIndex,
		CircleStartDeal:  r.circleStartDeal,
		TotalDeltas:      append([]int(nil), r.totalDeltas...),
		RoundSettled:     r.roundSettled,
		FinalRound:       r.finalRound,
		LastResult:       r.lastResult,
		RoundID:          r.roundID,
		RoundStartedAt:   r.roundStartedAt,
		RoundPersisted:   r.roundPersisted,
		RoundSettles:     append([]roundSettle(nil), r.roundSettles...),
		LastActionAt:     r.lastActionAt,
		Training:         r.training,
		IsTest:           r.isTest,
		IsMatch:          r.isMatch,
		MatchFingerprint: r.matchFingerprint,
		MatchRequest:     append([]byte(nil), r.matchRequest...),
		CreatedAt:        r.createdAt,
		WaitDeadline:     r.waitDeadline,
		SessionID:        r.sessionID,
		SessionStartedAt: r.sessionStartedAt,
		SessionSettled:   r.sessionSettled,
		LastSession:      r.lastSession,
		Members:          members,
	}
	if r.engine != nil {
		state := r.engine.ExportState()
		snapshot.Engine = &state
	}
	return snapshot
}

// persist 把当前状态写入快照存储：序列化在 actor 内完成，落盘交给后台协程。
func (r *Room) persist() {
	if r.store == nil {
		return
	}
	r.lastPersistAt = r.opts.Now()
	data, err := json.Marshal(r.buildSnapshot())
	if err != nil {
		r.log.Error("failed to marshal room snapshot", "error", err)
		return
	}
	// 序列化成功才清除脏标记；失败时保留，下一次 tick 重试。
	r.dirty = false
	r.enqueueSnapshot(data)
}

// enqueueSnapshot 只保留最新快照；队列满时丢弃旧值，避免 actor 等待。
func (r *Room) enqueueSnapshot(data []byte) {
	select {
	case r.snapCh <- data:
		return
	default:
	}
	select {
	case <-r.snapCh:
	default:
	}
	select {
	case r.snapCh <- data:
	default:
	}
}

// snapshotWriter 串行写入快照，保证同一房间的落盘顺序。
func (r *Room) snapshotWriter() {
	defer close(r.snapDone)
	for {
		select {
		case data := <-r.snapCh:
			r.saveSnapshot(data)
		case <-r.snapStop:
			r.flushSnapshot()
			return
		case <-r.quit:
			r.flushSnapshot()
			return
		}
	}
}

func (r *Room) flushSnapshot() {
	select {
	case data := <-r.snapCh:
		r.saveSnapshot(data)
	default:
	}
}

func (r *Room) saveSnapshot(data []byte) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := r.store.Save(ctx, r.id, data); err != nil {
		r.log.Warn("failed to save room snapshot", "error", err)
	}
}

// stopSnapshotWriter 等待后台写入退出，确保墓碑快照不会再被旧快照覆盖。
func (r *Room) stopSnapshotWriter() {
	if r.store == nil {
		return
	}
	r.snapOnce.Do(func() { close(r.snapStop) })
	<-r.snapDone
}

// persistTombstone 在解散时先写入 dissolved 快照再删除，
// 保证删除失败时重启也不会把已解散房间恢复出来。
func (r *Room) persistTombstone() {
	if r.store == nil {
		return
	}
	r.stopSnapshotWriter()
	data, err := json.Marshal(r.buildSnapshot())
	if err != nil {
		r.log.Error("failed to marshal tombstone snapshot", "error", err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := r.store.Save(ctx, r.id, data); err != nil {
		r.log.Warn("failed to save tombstone snapshot", "error", err)
	}
	if err := r.store.Delete(ctx, r.id); err != nil {
		r.log.Warn("failed to delete room snapshot", "error", err)
	}
}

// restoreRoom 从未完成的快照重建房间；epoch 自增，seq 从 0 重新计数。
func restoreRoom(snapshot roomSnapshot, opts Options) (*Room, error) {
	if snapshot.Version != snapshotVersion {
		return nil, fmt.Errorf("unsupported snapshot version %d", snapshot.Version)
	}
	if snapshot.RoomID == "" {
		return nil, errors.New("snapshot missing room id")
	}
	if snapshot.Status == StatusDissolved {
		return nil, errDissolvedSnapshot
	}
	if len(snapshot.Members) == 0 {
		return nil, errors.New("snapshot has no members")
	}
	if snapshot.MaxPlayers <= 0 {
		snapshot.MaxPlayers = defaultMaxPlayers
	}
	roundDealer := snapshot.RoundDealer
	if roundDealer < 0 || roundDealer >= snapshot.MaxPlayers {
		roundDealer = 0
	}

	epoch := snapshot.Epoch + 1
	if epoch == 0 {
		epoch = 1
	}
	now := opts.Now()
	// 保留快照里的最近行动时间，避免重启后把长期无人的房间重新计时。
	lastActionAt := snapshot.LastActionAt
	if lastActionAt.IsZero() {
		lastActionAt = now
	}
	room := &Room{
		id:               snapshot.RoomID,
		ownerID:          snapshot.OwnerID,
		gameMode:         snapshot.GameMode,
		competitionID:    snapshot.CompetitionID,
		training:         snapshot.Training,
		isTest:           snapshot.IsTest,
		isMatch:          snapshot.IsMatch,
		matchFingerprint: snapshot.MatchFingerprint,
		matchRequest:     append([]byte(nil), snapshot.MatchRequest...),
		createdAt:        snapshot.CreatedAt,
		waitDeadline:     snapshot.WaitDeadline,
		rules:            snapshot.Rules,
		rounds:           snapshot.Rounds,
		maxPlayers:       snapshot.MaxPlayers,
		status:           snapshot.Status,
		epoch:            epoch,
		members:          make(map[string]*member, len(snapshot.Members)),
		round:            snapshot.Round,
		nextDeal:         snapshot.NextDeal,
		roundDealer:      roundDealer,
		circleIndex:      snapshot.CircleIndex,
		circleStartDeal:  snapshot.CircleStartDeal,
		totalDeltas:      make([]int, snapshot.MaxPlayers),
		roundSettled:     snapshot.RoundSettled,
		finalRound:       snapshot.FinalRound,
		lastResult:       snapshot.LastResult,
		roundID:          snapshot.RoundID,
		roundStartedAt:   snapshot.RoundStartedAt,
		roundPersisted:   snapshot.RoundPersisted,
		roundSettles:     append([]roundSettle(nil), snapshot.RoundSettles...),
		sessionID:        snapshot.SessionID,
		sessionStartedAt: snapshot.SessionStartedAt,
		sessionSettled:   snapshot.SessionSettled,
		lastSession:      snapshot.LastSession,
		history:          opts.History,
		lastActionAt:     lastActionAt,
		lastPersistAt:    now,
		recoveringUntil:  now.Add(opts.RecoveryGrace),
		cmds:             make(chan func(), 128),
		quit:             make(chan struct{}),
		snapCh:           make(chan []byte, 1),
		snapStop:         make(chan struct{}),
		snapDone:         make(chan struct{}),
		opts:             opts,
		log:              opts.Log.With("room_id", snapshot.RoomID),
		store:            opts.Snapshots,
		persistEvery:     opts.SnapshotInterval,
		replayLimit:      opts.ReplayBufferSize,
		acks:             make(map[int]uint32),
		dedup:            make(map[string]time.Time),
		// 被踢名单只在房间存活期内有效，恢复后从空集合重新开始。
		kicked: make(map[string]bool),
	}
	if room.createdAt.IsZero() {
		room.createdAt = now
	}
	copy(room.totalDeltas, snapshot.TotalDeltas)
	// 兼容旧快照：匹配房曾被首个玩家写入 owner，恢复时清除，避免前端展示房主。
	if room.isMatch {
		room.ownerID = ""
	}

	seats := make(map[int]bool, len(snapshot.Members))
	for _, persisted := range snapshot.Members {
		if persisted.Seat < 0 || persisted.Seat >= room.maxPlayers || seats[persisted.Seat] {
			return nil, fmt.Errorf("invalid seat %d in snapshot", persisted.Seat)
		}
		seats[persisted.Seat] = true
		room.members[persisted.UserID] = &member{
			userID:          persisted.UserID,
			nickname:        persisted.Nickname,
			avatarURL:       persisted.AvatarURL,
			seat:            persisted.Seat,
			ready:           persisted.Ready,
			trusteeMode:     persisted.TrusteeMode,
			trusteeAuto:     persisted.TrusteeAuto,
			left:            persisted.Left,
			leftAt:          persisted.LeftAt,
			isBot:           persisted.IsBot,
			clientIP:        persisted.ClientIP,
			joinSource:      persisted.JoinSource,
			inviterNickname: persisted.InviterNickname,
		}
	}

	if snapshot.Engine != nil {
		engine, err := game.RestoreEngine(*snapshot.Engine)
		if err != nil {
			return nil, err
		}
		engine.ResumeAfterRecovery(now)
		room.engine = engine
		// 兼容旧快照：非四人房的庄家以引擎为准；四人房依赖落库的 roundDealer 重建映射。
		if !room.fourPlayerRoom() {
			room.roundDealer = engine.DealerSeat()
		}
	} else if snapshot.Status == StatusPlaying {
		return nil, errors.New("playing room snapshot missing engine")
	}
	return room, nil
}
