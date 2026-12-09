package cluster

import (
	"encoding/json"
	"testing"
)

// 跨节点指令必须保留展示资料，否则路由模式的网关会把昵称/头像丢在集群边上。
func TestCommandEnvelopeRoundTripKeepsProfile(t *testing.T) {
	msg := commandEnvelope("node-a", Command{
		UserID:    "10000123",
		SessionID: "sess-1",
		Nickname:  "probe",
		AvatarURL: "https://example.com/avatar.png",
		Op:        OpCreate,
		RoomID:    "room-1",
	})

	raw, err := json.Marshal(msg)
	if err != nil {
		t.Fatalf("marshal envelope: %v", err)
	}
	var got envelope
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal envelope: %v", err)
	}
	if got.Nickname != "probe" || got.AvatarURL != "https://example.com/avatar.png" {
		t.Fatalf("profile lost in envelope: nickname=%q avatar=%q", got.Nickname, got.AvatarURL)
	}
}
