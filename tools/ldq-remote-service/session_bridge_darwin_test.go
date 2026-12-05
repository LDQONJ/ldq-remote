//go:build darwin

package tunnel

import (
	"bytes"
	"context"
	"reflect"
	"sync"
	"testing"
)

func TestNormalizeAgentSessionType(t *testing.T) {
	if got := normalizeAgentSessionType("LoginWindow", 502); got != "LoginWindow" {
		t.Fatalf("explicit LoginWindow = %q, want LoginWindow", got)
	}
	if got := normalizeAgentSessionType("aqua", 0); got != "Aqua" {
		t.Fatalf("explicit Aqua = %q, want Aqua", got)
	}
	if got := normalizeAgentSessionType("", 0); got != "LoginWindow" {
		t.Fatalf("uid 0 fallback = %q, want LoginWindow", got)
	}
	if got := normalizeAgentSessionType("", 502); got != "Aqua" {
		t.Fatalf("uid 502 fallback = %q, want Aqua", got)
	}
}

func TestAgentLogForwarderBuffersAndStreams(t *testing.T) {
	var rawBuf bytes.Buffer
	fwd := newAgentLogForwarder(&rawBuf)
	_, _ = fwd.Write([]byte("[session-agent] boot\r\n[vdd] partial"))
	_, _ = fwd.Write([]byte(" line\n"))

	var mu sync.Mutex
	var got []string
	ctx, cancel := context.WithCancel(context.Background())
	detach := fwd.attach(ctx, 502, "Aqua", func(msg bridgeAgentMsg) error {
		if msg.Type == "log" {
			mu.Lock()
			got = append(got, msg.Line)
			mu.Unlock()
		}
		return nil
	})

	_, _ = fwd.Write([]byte("[session] ScreenCaptureKit started\n"))
	detach()
	cancel()

	want := []string{
		"[session-agent] boot",
		"[vdd] partial line",
		"[session] ScreenCaptureKit started",
	}
	mu.Lock()
	defer mu.Unlock()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("forwarded lines = %#v, want %#v", got, want)
	}
}
