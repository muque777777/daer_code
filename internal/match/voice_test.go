package match

import (
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	daerapi "github.com/muque777777/daer_code/api"
)

// TestVoicePresetsAreStable 编号必须连续且从 1 开始，客户端按编号播放本地音频。
func TestVoicePresetsAreStable(t *testing.T) {
	if len(voicePresets) == 0 {
		t.Fatal("预设语音不能为空")
	}
	for i, preset := range voicePresets {
		if preset.ID != int32(i+1) {
			t.Fatalf("第 %d 条语音编号 = %d，期望 %d", i, preset.ID, i+1)
		}
		if preset.Text == "" {
			t.Fatalf("语音 %d 文本为空", preset.ID)
		}
	}
}

func TestHandleVoiceMessageBroadcastsPreset(t *testing.T) {
	p := &player{UserID: "u1", Seat: 0, Nickname: "甲"}
	room := &roomState{
		RoomID:       "100001",
		Players:      map[string]*player{"u1": p},
		lastActionAt: time.Now().Add(-time.Minute),
	}
	before := room.lastActionAt
	dispatcher := &recordingDispatcher{}
	data, err := proto.Marshal(&daerapi.VoiceRequest{VoiceId: 2})
	if err != nil {
		t.Fatalf("序列化 VoiceRequest 失败: %v", err)
	}

	(&RoomMatch{}).handleVoiceMessage(fakeLogger{}, dispatcher, room, p, data)

	var event *daerapi.VoiceEvent
	for _, msg := range dispatcher.messages {
		if msg.opCode != eventGameVoice {
			continue
		}
		if len(msg.presences) != 0 {
			t.Fatalf("语音应广播全房，实际指定了 %d 个 presence", len(msg.presences))
		}
		event = &daerapi.VoiceEvent{}
		if err := proto.Unmarshal(msg.data, event); err != nil {
			t.Fatalf("解析 VoiceEvent 失败: %v", err)
		}
	}
	if event == nil {
		t.Fatal("未收到语音广播")
	}
	if event.GetVoiceId() != 2 || event.GetNickname() != "甲" || event.GetSeat() != 0 {
		t.Fatalf("语音内容不符：%+v", event)
	}
	if event.GetText() != voicePresets[1].Text {
		t.Fatalf("语音文本 = %q，期望 %q", event.GetText(), voicePresets[1].Text)
	}
	// 语音不刷新房间无行动计时，避免通过语音保持房间存活。
	if !room.lastActionAt.Equal(before) {
		t.Fatal("语音不应更新 lastActionAt")
	}
}

func TestHandleVoiceMessageRejectsUnknownID(t *testing.T) {
	p := &player{UserID: "u1", Seat: 1, Username: "乙"}
	room := &roomState{RoomID: "100001", Players: map[string]*player{"u1": p}}
	dispatcher := &recordingDispatcher{}
	data, err := proto.Marshal(&daerapi.VoiceRequest{VoiceId: 999})
	if err != nil {
		t.Fatalf("序列化 VoiceRequest 失败: %v", err)
	}

	(&RoomMatch{}).handleVoiceMessage(fakeLogger{}, dispatcher, room, p, data)

	if len(dispatcher.messages) != 0 {
		t.Fatalf("非法语音编号不应广播，实际广播 %d 条", len(dispatcher.messages))
	}
}
