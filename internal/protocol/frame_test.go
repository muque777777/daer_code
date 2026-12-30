package protocol_test

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"testing"
	"testing/iotest"

	"github.com/muque777777/daer_code/internal/protocol"
)

func mustEncode(t testing.TB, h protocol.Header, payload []byte) []byte {
	t.Helper()
	b, err := protocol.EncodeFrame(h, payload)
	if err != nil {
		t.Fatalf("EncodeFrame(%+v, %d bytes): %v", h, len(payload), err)
	}
	return b
}

func TestFrameLayout(t *testing.T) {
	h := protocol.Header{Version: 1, Kind: protocol.KindControl, Epoch: 0x0102, Seq: 0x0a0b0c0d}
	got := mustEncode(t, h, []byte{0xff})

	// 长度前缀 = 头部 8 字节 + payload 1 字节。
	want := []byte{
		0x09,
		0x01, 0x01, 0x01, 0x02, 0x0a, 0x0b, 0x0c, 0x0d,
		0xff,
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("frame layout mismatch\n got: % x\nwant: % x", got, want)
	}
}

func TestEncodeDecodeRoundTrip(t *testing.T) {
	payloads := [][]byte{
		nil,
		{},
		{0x00},
		bytes.Repeat([]byte{0xa5}, 300),
		make([]byte, protocol.MaxPayloadSize),
	}
	headers := []protocol.Header{
		{Version: 1, Kind: protocol.KindControl, Epoch: 0, Seq: 0},
		{Version: 1, Kind: protocol.KindRoom, Epoch: 1, Seq: 42},
		{Version: 1, Kind: protocol.KindGame, Epoch: 65535, Seq: 1<<31 + 7},
	}

	for _, h := range headers {
		for _, payload := range payloads {
			raw := mustEncode(t, h, payload)
			frame, n, err := protocol.DecodeFrame(raw)
			if err != nil {
				t.Fatalf("DecodeFrame: %v", err)
			}
			if n != len(raw) {
				t.Fatalf("consumed %d bytes, want %d", n, len(raw))
			}
			if frame.Header != h {
				t.Fatalf("header mismatch: got %+v, want %+v", frame.Header, h)
			}
			if !bytes.Equal(frame.Payload, payload) {
				t.Fatalf("payload mismatch: got %d bytes, want %d", len(frame.Payload), len(payload))
			}
		}
	}
}

func TestDecodeFrameMultiple(t *testing.T) {
	first := mustEncode(t, protocol.Header{Version: 1, Kind: protocol.KindRoom, Seq: 1}, []byte("room"))
	second := mustEncode(t, protocol.Header{Version: 1, Kind: protocol.KindGame, Seq: 2}, []byte("game"))
	stream := append(append([]byte{}, first...), second...)

	f1, n1, err := protocol.DecodeFrame(stream)
	if err != nil {
		t.Fatalf("decode first: %v", err)
	}
	if string(f1.Payload) != "room" {
		t.Fatalf("first payload = %q", f1.Payload)
	}

	f2, n2, err := protocol.DecodeFrame(stream[n1:])
	if err != nil {
		t.Fatalf("decode second: %v", err)
	}
	if string(f2.Payload) != "game" {
		t.Fatalf("second payload = %q", f2.Payload)
	}
	if n1+n2 != len(stream) {
		t.Fatalf("consumed %d bytes, want %d", n1+n2, len(stream))
	}
}

func TestDecodeFrameErrors(t *testing.T) {
	valid := mustEncode(t, protocol.Header{Version: 1, Kind: protocol.KindControl, Seq: 9}, []byte("hello"))

	badVersion := append([]byte{}, valid...)
	badVersion[1] = 2

	badKind := append([]byte{}, valid...)
	badKind[2] = 9

	shortLength := []byte{0x03, 0x01, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00}

	oversize := binary.AppendUvarint(nil, protocol.MaxFrameSize+1)
	oversize = append(oversize, make([]byte, protocol.HeaderSize)...)

	tests := []struct {
		name string
		in   []byte
		want error
	}{
		{"empty", nil, protocol.ErrBadLengthPrefix},
		{"unterminated varint", []byte{0xff}, protocol.ErrBadLengthPrefix},
		{"varint overflow", bytes.Repeat([]byte{0xff}, 11), protocol.ErrBadLengthPrefix},
		{"length below header", shortLength, protocol.ErrBadLengthPrefix},
		{"oversize", oversize, protocol.ErrFrameTooLarge},
		{"truncated body", valid[:len(valid)-1], protocol.ErrShortFrame},
		{"bad version", badVersion, protocol.ErrBadVersion},
		{"bad kind", badKind, protocol.ErrUnknownKind},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, n, err := protocol.DecodeFrame(tc.in)
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if n != 0 {
				t.Fatalf("consumed = %d, want 0 on error", n)
			}
		})
	}
}

func TestEncodeFrameTooLarge(t *testing.T) {
	_, err := protocol.EncodeFrame(
		protocol.Header{Version: 1, Kind: protocol.KindGame},
		make([]byte, protocol.MaxPayloadSize+1),
	)
	if !errors.Is(err, protocol.ErrFrameTooLarge) {
		t.Fatalf("err = %v, want %v", err, protocol.ErrFrameTooLarge)
	}

	if _, err = protocol.EncodeFrame(protocol.Header{Version: 2, Kind: protocol.KindGame}, nil); !errors.Is(err, protocol.ErrBadVersion) {
		t.Fatalf("bad version err = %v", err)
	}
	if _, err = protocol.EncodeFrame(protocol.Header{Version: 1, Kind: 9}, nil); !errors.Is(err, protocol.ErrUnknownKind) {
		t.Fatalf("bad kind err = %v", err)
	}
}

func TestStreamDecoder(t *testing.T) {
	var stream []byte
	for i := 0; i < 3; i++ {
		stream = append(stream, mustEncode(t,
			protocol.Header{Version: 1, Kind: protocol.KindGame, Epoch: 3, Seq: uint32(i)},
			bytes.Repeat([]byte{byte(i)}, i*100),
		)...)
	}

	// OneByteReader 模拟 TCP 逐字节到达，验证解码器不依赖单次 Read 的完整性。
	dec := protocol.NewDecoder(iotest.OneByteReader(bytes.NewReader(stream)))
	for i := 0; i < 3; i++ {
		frame, err := dec.Decode()
		if err != nil {
			t.Fatalf("decode %d: %v", i, err)
		}
		if frame.Seq != uint32(i) || frame.Epoch != 3 {
			t.Fatalf("frame %d header = %+v", i, frame.Header)
		}
		if len(frame.Payload) != i*100 {
			t.Fatalf("frame %d payload = %d bytes", i, len(frame.Payload))
		}
	}
	if _, err := dec.Decode(); !errors.Is(err, io.EOF) {
		t.Fatalf("after last frame err = %v, want io.EOF", err)
	}
}

func TestStreamDecoderUnexpectedEOF(t *testing.T) {
	valid := mustEncode(t, protocol.Header{Version: 1, Kind: protocol.KindRoom}, bytes.Repeat([]byte{1}, 50))
	for _, cut := range []int{len(valid) - 1, protocol.HeaderSize / 2, 2} {
		dec := protocol.NewDecoder(bytes.NewReader(valid[:cut]))
		if _, err := dec.Decode(); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("cut=%d err = %v, want io.ErrUnexpectedEOF", cut, err)
		}
	}
}

func TestEncoder(t *testing.T) {
	var buf bytes.Buffer
	enc := protocol.NewEncoder(&buf)

	h1 := protocol.Header{Version: 1, Kind: protocol.KindControl, Seq: 1}
	h2 := protocol.Header{Version: 1, Kind: protocol.KindGame, Epoch: 2, Seq: 2}
	if err := enc.Encode(h1, []byte("a")); err != nil {
		t.Fatalf("encode first: %v", err)
	}
	if err := enc.Encode(h2, []byte("bb")); err != nil {
		t.Fatalf("encode second: %v", err)
	}

	want := append(mustEncode(t, h1, []byte("a")), mustEncode(t, h2, []byte("bb"))...)
	if !bytes.Equal(buf.Bytes(), want) {
		t.Fatalf("encoder output mismatch")
	}

	if err := enc.Encode(protocol.Header{Version: 9, Kind: protocol.KindGame}, nil); err == nil {
		t.Fatal("expected error for bad version")
	}
}

func FuzzDecodeFrame(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte{0xff})
	f.Add(mustEncode(f, protocol.Header{Version: 1, Kind: protocol.KindControl, Seq: 7}, []byte{1, 2, 3}))

	f.Fuzz(func(t *testing.T, b []byte) {
		frame, n, err := protocol.DecodeFrame(b)
		if err != nil {
			return
		}
		if n <= 0 || n > len(b) {
			t.Fatalf("consumed %d bytes from %d", n, len(b))
		}
		again, encErr := protocol.EncodeFrame(frame.Header, frame.Payload)
		if encErr != nil {
			t.Fatalf("re-encode decoded frame: %v", encErr)
		}
		if !bytes.Equal(again, b[:n]) {
			t.Fatalf("re-encoded frame differs from input")
		}
	})
}

func BenchmarkEncodeFrame(b *testing.B) {
	payload := bytes.Repeat([]byte{0x5a}, 512)
	h := protocol.Header{Version: 1, Kind: protocol.KindGame, Epoch: 1, Seq: 1}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := protocol.EncodeFrame(h, payload); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkDecodeFrame(b *testing.B) {
	raw := mustEncode(b, protocol.Header{Version: 1, Kind: protocol.KindGame, Epoch: 1, Seq: 1},
		bytes.Repeat([]byte{0x5a}, 512))
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, _, err := protocol.DecodeFrame(raw); err != nil {
			b.Fatal(err)
		}
	}
}
