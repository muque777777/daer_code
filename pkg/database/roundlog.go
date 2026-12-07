package database

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// 整局动作 blob 的容器格式：magic(4) + version(1) + codec(1) + payload。
const (
	roundActionMagic   = "DRA1"
	roundActionVersion = 1
	roundActionCodec   = 1 // JSON + gzip
	// roundActionCodecName 写入 daer_rounds.actions_codec，便于识别与后续演进。
	roundActionCodecName = "json+gzip"
	// roundActionMaxDecoded 限制解压后的 JSON 大小，避免异常数据撑爆内存。
	roundActionMaxDecoded = 64 << 20
)

// roundActionBlob 是写入 blob 的紧凑表示，字段名刻意缩短以降低压缩前体积。
type roundActionBlob struct {
	Seq        int             `json:"s"`
	Type       string          `json:"t"`
	Seat       int             `json:"a"`
	SourceSeat int             `json:"f"`
	Cards      json.RawMessage `json:"c,omitempty"`
	Detail     string          `json:"d,omitempty"`
}

// EncodeActions 把一局的动作序列编码为单条压缩 blob，返回 blob 与动作数量。
// actions 为空时返回 nil，调用方应把空值写入空 blob。
func EncodeActions(actions []RoundAction) ([]byte, int, error) {
	if len(actions) == 0 {
		return nil, 0, nil
	}
	items := make([]roundActionBlob, 0, len(actions))
	for _, a := range actions {
		cards := json.RawMessage(a.CardsJSON)
		if len(cards) == 0 || !json.Valid(cards) {
			cards = json.RawMessage("[]")
		}
		items = append(items, roundActionBlob{
			Seq: a.Seq, Type: a.Type, Seat: a.Seat, SourceSeat: a.SourceSeat,
			Cards: cards, Detail: a.Detail,
		})
	}
	raw, err := json.Marshal(items)
	if err != nil {
		return nil, 0, fmt.Errorf("encode round actions: %w", err)
	}

	var buf bytes.Buffer
	buf.WriteString(roundActionMagic)
	buf.WriteByte(roundActionVersion)
	buf.WriteByte(roundActionCodec)
	zw := gzip.NewWriter(&buf)
	if _, err = zw.Write(raw); err != nil {
		return nil, 0, fmt.Errorf("compress round actions: %w", err)
	}
	if err = zw.Close(); err != nil {
		return nil, 0, fmt.Errorf("close round actions compressor: %w", err)
	}
	return buf.Bytes(), len(items), nil
}

// DecodeActions 还原 EncodeActions 生成的 blob；空 blob 返回 nil。
func DecodeActions(blob []byte) ([]RoundAction, error) {
	if len(blob) == 0 {
		return nil, nil
	}
	if len(blob) < len(roundActionMagic)+2 || string(blob[:len(roundActionMagic)]) != roundActionMagic {
		return nil, errors.New("invalid round actions blob header")
	}
	body := blob[len(roundActionMagic):]
	if body[0] != roundActionVersion {
		return nil, fmt.Errorf("unsupported round actions version %d", body[0])
	}
	if body[1] != roundActionCodec {
		return nil, fmt.Errorf("unsupported round actions codec %d", body[1])
	}
	zr, err := gzip.NewReader(bytes.NewReader(body[2:]))
	if err != nil {
		return nil, fmt.Errorf("open round actions blob: %w", err)
	}
	defer zr.Close()
	raw, err := io.ReadAll(io.LimitReader(zr, roundActionMaxDecoded))
	if err != nil {
		return nil, fmt.Errorf("decompress round actions: %w", err)
	}
	var items []roundActionBlob
	if err = json.Unmarshal(raw, &items); err != nil {
		return nil, fmt.Errorf("decode round actions json: %w", err)
	}
	actions := make([]RoundAction, 0, len(items))
	for _, item := range items {
		cards := string(item.Cards)
		if cards == "" {
			cards = "[]"
		}
		actions = append(actions, RoundAction{
			Seq: item.Seq, Type: item.Type, Seat: item.Seat, SourceSeat: item.SourceSeat,
			CardsJSON: cards, Detail: item.Detail,
		})
	}
	return actions, nil
}
