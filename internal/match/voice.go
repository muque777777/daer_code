package match

import (
	"fmt"

	"github.com/heroiclabs/nakama-common/runtime"
	"google.golang.org/protobuf/proto"

	daerapi "github.com/muque777777/daer_code/api"
)

// voicePreset 一条预设语音。voice_id 是稳定编号，客户端按同一编号播放本地音频，
// 服务端只下发文本与发送者信息，避免客户端自定义任意语音内容。
type voicePreset struct {
	ID   int32
	Text string
}

// voicePresets 内置预设语音，编号从 1 开始且不可随意调整，需与 web-client/app.js 保持一致。
var voicePresets = []voicePreset{
	{ID: 1, Text: "快点吧，我等到花儿都谢了"},
	{ID: 2, Text: "不好意思，我又胡了"},
	{ID: 3, Text: "你的牌打得也太好了吧"},
	{ID: 4, Text: "大家不要走，决战到天亮"},
	{ID: 5, Text: "手气真差，一张好牌都没有"},
	{ID: 6, Text: "碰！"},
	{ID: 7, Text: "胡了！"},
	{ID: 8, Text: "老板，给点力啊"},
}

// voicePresetByID 按编号查找预设语音；编号不存在时返回 false。
func voicePresetByID(id int32) (voicePreset, bool) {
	for _, preset := range voicePresets {
		if preset.ID == id {
			return preset, true
		}
	}
	return voicePreset{}, false
}

// handleVoiceMessage 向全房广播一条预设语音。语音不推进牌局，也不刷新房间
// 无行动计时，避免通过语音保持房间存活。
func (m *RoomMatch) handleVoiceMessage(logger runtime.Logger, dispatcher runtime.MatchDispatcher, room *roomState, p *player, data []byte) {
	req := &daerapi.VoiceRequest{}
	if err := proto.Unmarshal(data, req); err != nil {
		logger.Warn("invalid voice message from seat %d: %v", p.Seat, err)
		return
	}
	preset, ok := voicePresetByID(req.GetVoiceId())
	if !ok {
		logger.Warn("unknown voice id %d from seat %d", req.GetVoiceId(), p.Seat)
		return
	}
	nickname := p.Nickname
	if nickname == "" {
		nickname = p.Username
	}
	if nickname == "" {
		nickname = fmt.Sprintf("玩家%d", p.Seat+1)
	}
	out, err := proto.Marshal(&daerapi.VoiceEvent{
		Seat:     int32(p.Seat),
		UserId:   p.UserID,
		Nickname: nickname,
		VoiceId:  preset.ID,
		Text:     preset.Text,
	})
	if err != nil {
		logger.Error("failed to marshal voice event for room %s: %v", room.RoomID, err)
		return
	}
	if err := dispatcher.BroadcastMessage(eventGameVoice, out, nil, nil, true); err != nil {
		logger.Error("failed to broadcast voice for room %s: %v", room.RoomID, err)
	}
}
