package termhostproto

import (
	"bytes"
	"testing"
)

func TestFrameAndRingBufferAndOSC(t *testing.T) {
	var buf bytes.Buffer
	req := HelloRequest{Action: "attach", LastSeq: 42, Cols: 120, Rows: 30}
	if err := WriteJSONFrame(&buf, MsgHello, req); err != nil {
		t.Fatalf("write json frame: %v", err)
	}
	var got HelloRequest
	if err := ReadJSONFrame(&buf, MsgHello, &got); err != nil {
		t.Fatalf("read json frame: %v", err)
	}
	if got != req {
		t.Fatalf("mismatch: got=%+v want=%+v", got, req)
	}

	rb := NewRingBuffer(8)
	rb.Write([]byte("1234567890"))
	snap, base, end := rb.SnapshotFrom(5)
	if string(snap) != "67890" || base != 5 || end != 10 {
		t.Fatalf("unexpected snapshot: %q base=%d end=%d", string(snap), base, end)
	}

	var osc OSCTitleScanner
	if title, ok := osc.Feed([]byte("\x1b]0;hello")); ok || title != "" {
		t.Fatalf("unexpected early title: %q %v", title, ok)
	}
	if title, ok := osc.Feed([]byte(" world\x07")); !ok || title != "hello world" {
		t.Fatalf("expected title, got %q %v", title, ok)
	}
}
