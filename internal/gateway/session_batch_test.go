package gateway

import (
	"bytes"
	"testing"
)

func TestCollectBatchConcatenatesReadyFrames(t *testing.T) {
	out := make(chan []byte, 8)
	first := []byte("frame-0")
	frames := [][]byte{first, []byte("frame-1"), []byte("frame-2"), []byte("frame-3")}
	for _, frame := range frames[1:] {
		out <- frame
	}

	payload, deferred := collectBatch(first, out)
	if deferred != nil {
		t.Fatalf("unexpected deferred frame %q", deferred)
	}
	if want := bytes.Join(frames, nil); !bytes.Equal(payload, want) {
		t.Fatalf("payload = %q, want %q", payload, want)
	}
}

func TestCollectBatchRespectsByteBudget(t *testing.T) {
	out := make(chan []byte, 2)
	first := bytes.Repeat([]byte{'a'}, maxBatchBytes-8)
	next := []byte("0123456789")
	out <- next

	payload, deferred := collectBatch(first, out)
	if !bytes.Equal(payload, first) {
		t.Fatalf("payload should stay as the first frame, got %d bytes", len(payload))
	}
	if !bytes.Equal(deferred, next) {
		t.Fatalf("deferred = %q, want %q", deferred, next)
	}
}

func TestCollectBatchRespectsFrameCount(t *testing.T) {
	out := make(chan []byte, maxBatchFrames+2)
	frames := make([][]byte, maxBatchFrames+2)
	for i := range frames {
		frames[i] = []byte{'x'}
		out <- frames[i]
	}

	payload, deferred := collectBatch([]byte{'x'}, out)
	if deferred != nil {
		t.Fatal("frame count cap should not defer frames")
	}
	if got, want := len(payload), maxBatchFrames; got != want {
		t.Fatalf("batched bytes = %d, want %d", got, want)
	}
	// 首批 1 + 7 帧达到上限，剩余帧留在队列里等下一批。
	if got, want := len(out), 3; got != want {
		t.Fatalf("remaining frames = %d, want %d", got, want)
	}
}
