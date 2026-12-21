package main

import (
	"bytes"
	"encoding/json"
	"net"
	"sync"
	"testing"

	tunnel "com.ldq/ldq-tunnel"
)

type testTermStreamConn struct {
	c   net.Conn
	wMu sync.Mutex
}

func (t *testTermStreamConn) writeFrame(msgType byte, payload []byte) error {
	t.wMu.Lock()
	defer t.wMu.Unlock()
	return writeTermUIFrameLocked(t.c, msgType, payload)
}

func (t *testTermStreamConn) writeJSON(msgType byte, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return t.writeFrame(msgType, raw)
}

func (t *testTermStreamConn) readFrame() (byte, []byte, error) {
	return readTermUIFrame(t.c)
}

func (t *testTermStreamConn) Close() error {
	return t.c.Close()
}

func TestTermUIFrameCodecAndControlEvents(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()

	srv := &testTermStreamConn{c: a}
	cli := &testTermStreamConn{c: b}

	big := bytes.Repeat([]byte("LDQ-MAC-TERM-FRAME-"), 10000) // ~190 KiB
	errCh := make(chan error, 1)
	go func() {
		if err := srv.writeFrame(termUIMsgTabData, big); err != nil {
			errCh <- err
			return
		}
		if err := srv.writeJSON(termUIMsgInit, map[string]any{"profileId": "p1", "connected": true}); err != nil {
			errCh <- err
			return
		}
		if err := srv.writeFrame(termUIMsgFocus, nil); err != nil {
			errCh <- err
			return
		}
		errCh <- nil
	}()

	mt, pl, err := cli.readFrame()
	if err != nil || mt != termUIMsgTabData || !bytes.Equal(pl, big) {
		t.Fatalf("unexpected big frame: mt=%d len=%d err=%v", mt, len(pl), err)
	}
	mt, pl, err = cli.readFrame()
	if err != nil || mt != termUIMsgInit {
		t.Fatalf("unexpected init frame: mt=%d err=%v", mt, err)
	}
	var initObj map[string]any
	if err := json.Unmarshal(pl, &initObj); err != nil || initObj["profileId"] != "p1" {
		t.Fatalf("unexpected init payload: %s err=%v", string(pl), err)
	}
	mt, pl, err = cli.readFrame()
	if err != nil || mt != termUIMsgFocus || len(pl) != 0 {
		t.Fatalf("unexpected focus frame: mt=%d len=%d err=%v", mt, len(pl), err)
	}
	if err := <-errCh; err != nil {
		t.Fatalf("writer error: %v", err)
	}

	// Verify nativeTermUIProc.sendControlEvent emits close frame cleanly.
	n := &nativeTermUIProc{
		pipe:   srv,
		tabs:   make(map[uint32]*tunnel.RemoteTerminalClient),
		tabGen: make(map[uint32]uint64),
	}
	go func() { n.sendControlEvent(map[string]any{"type": "close"}) }()
	mt, _, err = cli.readFrame()
	if err != nil || mt != termUIMsgClose {
		t.Fatalf("expected close control frame, got mt=%d err=%v", mt, err)
	}
}
