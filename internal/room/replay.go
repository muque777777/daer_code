package room

import (
	"time"

	"github.com/muque777777/daer_code/internal/protocol"
)

// replayEvent 是环形缓冲中的一条下行事件。
// 广播事件只保存一份 payload；私发事件按座位保存，补发时只取该座位可见的那份。
type replayEvent struct {
	seq       uint32
	kind      protocol.Kind
	broadcast []byte
	private   map[int][]byte
}

// recordReplay 把一条下行事件写入环形缓冲；超出容量时丢弃最旧的一条。
func (r *Room) recordReplay(ev replayEvent) {
	if r.replayLimit <= 0 {
		return
	}
	if len(r.replay) >= r.replayLimit {
		copy(r.replay, r.replay[1:])
		r.replay = r.replay[:len(r.replay)-1]
	}
	r.replay = append(r.replay, ev)
}

// resumeLocked 处理断线重连：先尽量补发增量，再补一条全量快照。
// 客户端可能在同一会话内丢失本地状态（退出房间后重进、页面刷新），
// 不能只依赖增量恢复牌局，因此快照是必须的兜底。仅在 actor 协程内调用。
func (r *Room) resumeLocked(conn Conn, epoch, lastSeq uint32) error {
	m := r.members[conn.UserID()]
	if m == nil {
		return ErrNotInRoom
	}
	m.conn = conn
	m.sessionID = conn.SessionID()
	m.connID = connID(conn)
	// 重连即恢复在线：清除掉线标记，取消断线自动托管，避免服务端继续代打。
	m.offlineSince = time.Time{}
	m.trusteeAuto = false
	r.lastActionAt = r.opts.Now()
	if uint32(r.epoch) == epoch {
		r.replayFromLocked(m, lastSeq)
	}
	r.sendSnapshot(m)
	// 托管状态可能已随重连清除，放在补发之后广播，保证下行 seq 单调递增。
	r.broadcastRoomState()
	return nil
}

// replayFromLocked 补发 (lastSeq, seq] 内与该座位相关的事件。
// epoch 不一致或缓冲已被裁剪时不补发，直接由调用方下发全量快照。
func (r *Room) replayFromLocked(m *member, lastSeq uint32) {
	if lastSeq > r.seq {
		return
	}
	if len(r.replay) > 0 && lastSeq+1 < r.replay[0].seq {
		return
	}
	for _, ev := range r.replay {
		if ev.seq <= lastSeq {
			continue
		}
		payload := ev.broadcast
		if payload == nil {
			payload = ev.private[m.seat]
		}
		if payload == nil {
			continue
		}
		r.push(m, ev.kind, ev.seq, payload)
	}
}

// ackLocked 记录某个座位已确认的最大 seq。
// 仅当所有当前成员都上报过确认后才裁剪缓冲，避免误删其他座位仍需补发的事件。
func (r *Room) ackLocked(userID string, epoch, seq uint32) {
	m := r.members[userID]
	if m == nil || uint32(r.epoch) != epoch {
		return
	}
	if seq > r.seq {
		seq = r.seq
	}
	if seq <= r.acks[m.seat] {
		return
	}
	r.acks[m.seat] = seq

	watermark := r.seq
	for _, member := range r.members {
		acked, ok := r.acks[member.seat]
		if !ok {
			return
		}
		if acked < watermark {
			watermark = acked
		}
	}
	for len(r.replay) > 0 && r.replay[0].seq <= watermark {
		r.replay = r.replay[1:]
	}
}
