package room

import (
	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/protocol"
)

// BroadcastVoiceRevoke 在录音语音所属房间广播撤回事件。
// 举报与微信审核发生在 meta 进程，经 Redis Pub/Sub 转发到房间节点。
// 房间不在本节点时静默返回。
func (m *Manager) BroadcastVoiceRevoke(roomID, userID, voiceKey, reason string) {
	if voiceKey == "" {
		return
	}
	m.mu.Lock()
	if roomID == "" && userID != "" {
		roomID = m.userRoom[userID]
	}
	r := m.rooms[roomID]
	m.mu.Unlock()
	if r == nil {
		return
	}
	if err := r.do(func() { r.broadcastVoiceRevoked(voiceKey, userID, reason) }); err != nil {
		m.opts.Log.Warn("broadcast voice revoke failed",
			"room_id", roomID, "voice_key", voiceKey, "error", err)
	}
}

func (r *Room) broadcastVoiceRevoked(voiceKey, userID, reason string) {
	r.broadcast(protocol.KindGame, &daerapi.RoomEvent{
		Body: &daerapi.RoomEvent_VoiceRevoked{VoiceRevoked: &daerapi.VoiceRevokedEvent{
			VoiceKey: voiceKey,
			UserId:   userID,
			Reason:   reason,
		}},
	})
}
