package database

import (
	"reflect"
	"testing"
)

func TestEncodeDecodeActionsRoundTrip(t *testing.T) {
	actions := []RoundAction{
		{Seq: 1, Type: "deal", Seat: -1, SourceSeat: -1, CardsJSON: `[{"suit":1,"rank":2},{"suit":2,"rank":9}]`},
		{Seq: 2, Type: "discard", Seat: 0, SourceSeat: 0, CardsJSON: `[{"suit":3,"rank":5}]`, Detail: "碰"},
		{Seq: 3, Type: "pass", Seat: 1, SourceSeat: 0, CardsJSON: ""},
		{Seq: 4, Type: "self_draw_win", Seat: 2, SourceSeat: 2, CardsJSON: "[]", Detail: "自摸"},
	}
	blob, count, err := EncodeActions(actions)
	if err != nil {
		t.Fatalf("EncodeActions: %v", err)
	}
	if count != len(actions) {
		t.Fatalf("count = %d, want %d", count, len(actions))
	}
	if len(blob) == 0 {
		t.Fatal("blob is empty")
	}
	if len(blob) >= len(actions[0].CardsJSON) {
		t.Logf("blob 大小 %d 字节（压缩后）", len(blob))
	}

	got, err := DecodeActions(blob)
	if err != nil {
		t.Fatalf("DecodeActions: %v", err)
	}
	want := append([]RoundAction(nil), actions...)
	want[2].CardsJSON = "[]"
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("解码结果不一致:\n got=%+v\nwant=%+v", got, want)
	}
}

func TestEncodeActionsEmpty(t *testing.T) {
	blob, count, err := EncodeActions(nil)
	if err != nil {
		t.Fatalf("EncodeActions: %v", err)
	}
	if blob != nil || count != 0 {
		t.Fatalf("blob=%v count=%d, want nil/0", blob, count)
	}
	got, err := DecodeActions(nil)
	if err != nil || got != nil {
		t.Fatalf("DecodeActions(nil) = %v, %v", got, err)
	}
}

func TestDecodeActionsInvalid(t *testing.T) {
	cases := [][]byte{
		[]byte("bad"),
		[]byte("XXXX\x01\x01payload"),
		[]byte("DRA1\x09\x01payload"),
		[]byte("DRA1\x01\x09payload"),
		[]byte("DRA1\x01\x01not-gzip"),
	}
	for _, blob := range cases {
		if _, err := DecodeActions(blob); err == nil {
			t.Fatalf("DecodeActions(%q) 应返回错误", blob)
		}
	}
}

func TestEncodeActionsInvalidCards(t *testing.T) {
	blob, _, err := EncodeActions([]RoundAction{{Seq: 1, Type: "discard", CardsJSON: "not-json"}})
	if err != nil {
		t.Fatalf("EncodeActions: %v", err)
	}
	got, err := DecodeActions(blob)
	if err != nil {
		t.Fatalf("DecodeActions: %v", err)
	}
	if len(got) != 1 || got[0].CardsJSON != "[]" {
		t.Fatalf("非法 cards 应归一为空数组，实际 %+v", got)
	}
}
