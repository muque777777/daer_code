// Package protocol 实现客户端与网关之间的二进制帧编解码。
//
// 帧布局（长度前缀不含自身的字节数）：
//
//	uvarint(len) | u8 version | u8 kind | u16 epoch | u32 seq | payload
//
// 头部固定 8 字节，payload 是一条 protobuf 消息。本包只负责分帧，
// 不感知业务消息内容；消息定义见 api/proto/wire.proto。
//
// 一个连接上可以连续发送多帧，接收方必须按长度前缀循环读取，
// 不能假设一次 Read 恰好对应一帧。
package protocol

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

const (
	// Version 是当前帧格式版本；协商逻辑见 Control.Hello。
	Version uint8 = 1

	// HeaderSize 是定长头部长度：version(1) + kind(1) + epoch(2) + seq(4)。
	HeaderSize = 8

	// MaxFrameSize 是一帧的最大字节数（含头部，不含长度前缀）。
	MaxFrameSize = 64 << 10

	// MaxPayloadSize 是单帧 payload 的最大字节数。
	MaxPayloadSize = MaxFrameSize - HeaderSize
)

// Kind 标识 payload 的消息族，取值与 api/proto/wire.proto 的注释一致。
type Kind uint8

const (
	KindControl Kind = 1 // payload 为 api.Control
	KindRoom    Kind = 2 // 上行 api.RoomCmd，下行 api.RoomEvent
	KindGame    Kind = 3 // 上行 api.GameCmd，下行 api.RoomEvent
)

// Valid 报告 k 是否是已定义的帧类型。
func (k Kind) Valid() bool { return k >= KindControl && k <= KindGame }

func (k Kind) String() string {
	switch k {
	case KindControl:
		return "control"
	case KindRoom:
		return "room"
	case KindGame:
		return "game"
	default:
		return fmt.Sprintf("kind(%d)", uint8(k))
	}
}

// 帧级错误。payload 的业务错误走 api.WireError，不使用这些错误。
var (
	// ErrBadLengthPrefix 表示长度前缀无法解析，或长度小于头部长度。
	ErrBadLengthPrefix = errors.New("protocol: bad length prefix")
	// ErrFrameTooLarge 表示帧长超过 MaxFrameSize。
	ErrFrameTooLarge = errors.New("protocol: frame too large")
	// ErrShortFrame 表示给定的字节不足以构成一个完整帧。
	ErrShortFrame = errors.New("protocol: short frame")
	// ErrBadVersion 表示帧版本与当前实现不一致。
	ErrBadVersion = errors.New("protocol: unsupported frame version")
	// ErrUnknownKind 表示帧类型未定义。
	ErrUnknownKind = errors.New("protocol: unknown frame kind")
)

// Header 是每帧的定长头部。
type Header struct {
	Version uint8  // 帧格式版本，当前固定为 Version。
	Kind    Kind   // payload 消息族。
	Epoch   uint16 // 房间世代：迁移或崩溃恢复后 +1，客户端据此丢弃本地状态。
	Seq     uint32 // 房间内单调递增序号；上行帧中复用为 req_id。
}

// Frame 是解码后的一帧。
type Frame struct {
	Header
	Payload []byte
}

// Validate 检查头部是否可以被当前实现编码或解析。
func (h Header) Validate() error {
	if h.Version != Version {
		return fmt.Errorf("%w: got %d, want %d", ErrBadVersion, h.Version, Version)
	}
	if !h.Kind.Valid() {
		return fmt.Errorf("%w: %d", ErrUnknownKind, h.Kind)
	}
	return nil
}

// FrameSize 返回 payload 长度为 payloadLen 时整帧的字节数（含头部，不含长度前缀）。
func FrameSize(payloadLen int) int { return HeaderSize + payloadLen }

// EncodeFrame 把头部与 payload 编码为完整帧。返回的切片可直接写入连接。
func EncodeFrame(h Header, payload []byte) ([]byte, error) {
	return AppendFrame(make([]byte, 0, binary.MaxVarintLen64+FrameSize(len(payload))), h, payload)
}

// AppendFrame 把完整帧追加到 dst 并返回新切片，便于批量拼接多帧。
// 出错时返回的 dst 未定义内容，调用方应丢弃。
func AppendFrame(dst []byte, h Header, payload []byte) ([]byte, error) {
	if err := h.Validate(); err != nil {
		return dst, err
	}
	size := FrameSize(len(payload))
	if size > MaxFrameSize {
		return dst, fmt.Errorf("%w: %d > %d", ErrFrameTooLarge, size, MaxFrameSize)
	}

	dst = binary.AppendUvarint(dst, uint64(size))
	dst = append(dst,
		h.Version,
		byte(h.Kind),
		byte(h.Epoch>>8), byte(h.Epoch),
		byte(h.Seq>>24), byte(h.Seq>>16), byte(h.Seq>>8), byte(h.Seq),
	)
	return append(dst, payload...), nil
}

// DecodeFrame 从 b 的开头解析一帧，返回帧与消耗的字节数。
//
// 返回的 Frame.Payload 引用 b 的子切片，调用方需要长期保留时应自行复制。
// b 中剩余的字节可以继续调用 DecodeFrame，用于处理粘包。
// 出错时 consumed 为 0。
func DecodeFrame(b []byte) (Frame, int, error) {
	size, n := binary.Uvarint(b)
	if n <= 0 {
		return Frame{}, 0, ErrBadLengthPrefix
	}
	if size < HeaderSize {
		return Frame{}, 0, fmt.Errorf("%w: %d < %d", ErrBadLengthPrefix, size, HeaderSize)
	}
	if size > MaxFrameSize {
		return Frame{}, 0, fmt.Errorf("%w: %d > %d", ErrFrameTooLarge, size, MaxFrameSize)
	}

	total := n + int(size)
	if len(b) < total {
		return Frame{}, 0, fmt.Errorf("%w: need %d bytes, have %d", ErrShortFrame, total, len(b))
	}

	h := parseHeader(b[n : n+HeaderSize])
	if err := h.Validate(); err != nil {
		return Frame{}, 0, err
	}
	payload := b[n+HeaderSize : total]
	return Frame{Header: h, Payload: payload}, total, nil
}

// Decoder 从流中逐帧读取。
//
// Decoder 不是并发安全的；一个连接对应一个 Decoder。
type Decoder struct {
	r *bufio.Reader
}

// NewDecoder 构造流式解码器；内部会按需包装 bufio.Reader。
func NewDecoder(r io.Reader) *Decoder {
	if br, ok := r.(*bufio.Reader); ok {
		return &Decoder{r: br}
	}
	return &Decoder{r: bufio.NewReader(r)}
}

// Decode 读取下一帧。
//
// 连接正常关闭时返回 io.EOF；帧未读完就断开返回 io.ErrUnexpectedEOF；
// 帧格式非法时返回 ErrBadLengthPrefix / ErrFrameTooLarge / ErrBadVersion / ErrUnknownKind。
func (d *Decoder) Decode() (Frame, error) {
	size, err := binary.ReadUvarint(d.r)
	if err != nil {
		return Frame{}, err
	}
	if size < HeaderSize {
		return Frame{}, fmt.Errorf("%w: %d < %d", ErrBadLengthPrefix, size, HeaderSize)
	}
	if size > MaxFrameSize {
		return Frame{}, fmt.Errorf("%w: %d > %d", ErrFrameTooLarge, size, MaxFrameSize)
	}

	var raw [HeaderSize]byte
	if _, err = io.ReadFull(d.r, raw[:]); err != nil {
		return Frame{}, err
	}
	h := parseHeader(raw[:])
	if err = h.Validate(); err != nil {
		return Frame{}, err
	}

	payload := make([]byte, int(size)-HeaderSize)
	if _, err = io.ReadFull(d.r, payload); err != nil {
		return Frame{}, err
	}
	return Frame{Header: h, Payload: payload}, nil
}

// Encoder 把帧写入流，并复用内部缓冲以减少分配。
//
// Encoder 不是并发安全的；一个连接对应一个 Encoder。
type Encoder struct {
	w   io.Writer
	buf []byte
}

// NewEncoder 构造流式编码器。
func NewEncoder(w io.Writer) *Encoder { return &Encoder{w: w} }

// Encode 编码并写入一帧。
func (e *Encoder) Encode(h Header, payload []byte) error {
	buf, err := AppendFrame(e.buf[:0], h, payload)
	if err != nil {
		return err
	}
	e.buf = buf
	_, err = e.w.Write(buf)
	return err
}

// parseHeader 按固定布局解析 8 字节头部；调用方保证 raw 长度不小于 HeaderSize。
func parseHeader(raw []byte) Header {
	return Header{
		Version: raw[0],
		Kind:    Kind(raw[1]),
		Epoch:   binary.BigEndian.Uint16(raw[2:4]),
		Seq:     binary.BigEndian.Uint32(raw[4:8]),
	}
}
