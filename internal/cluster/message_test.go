package cluster

import (
	"encoding/json"
	"testing"
	"time"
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

// 跨节点踢人投票必须保留目标玩家，否则属主节点无法定位被踢者。
func TestCommandEnvelopeRoundTripKeepsKickTarget(t *testing.T) {
	msg := commandEnvelope("node-a", Command{
		UserID:       "user-1",
		SessionID:    "sess-1",
		Op:           OpVoteKick,
		RoomID:       "room-1",
		TargetUserID: "user-3",
		Agree:        true,
	})

	raw, err := json.Marshal(msg)
	if err != nil {
		t.Fatalf("marshal envelope: %v", err)
	}
	var got envelope
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal envelope: %v", err)
	}
	if got.TargetUserID != "user-3" || !got.Agree || got.Op != OpVoteKick {
		t.Fatalf("kick target lost in envelope: target=%q agree=%v op=%q",
			got.TargetUserID, got.Agree, got.Op)
	}
}

// 跨节点消息必须能通过 HMAC 校验；篡改内容或时间戳过期的消息必须被拒绝。
func TestEnvelopeSignatureVerification(t *testing.T) {
	secret := []byte("test-cluster-secret")
	node := NewNode(Options{Secret: secret})
	msg := commandEnvelope("node-a", Command{UserID: "1", Op: OpJoin, RoomID: "room-1"})
	node.sign(&msg)

	var got envelope
	raw, err := json.Marshal(msg)
	if err != nil {
		t.Fatalf("marshal signed envelope: %v", err)
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal signed envelope: %v", err)
	}
	if err := node.verify(got); err != nil {
		t.Fatalf("verify valid message: %v", err)
	}

	tampered := got
	tampered.RoomID = "room-2"
	if err := node.verify(tampered); err == nil {
		t.Fatal("tampered message accepted")
	}

	stale := got
	stale.Timestamp = time.Now().Add(-3 * time.Minute).Unix()
	stale.Signature = signEnvelope(secret, stale)
	if err := node.verify(stale); err == nil {
		t.Fatal("stale message accepted")
	}
}
