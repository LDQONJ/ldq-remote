package tunnel

import (
	"net"
	"testing"
)

func TestResolveAvailableStreamerTarget(t *testing.T) {
	t.Run("keeps preferred target when bindable", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("Listen: %v", err)
		}
		freeAddr := ln.Addr().String()
		_ = ln.Close()

		got := resolveAvailableStreamerTarget(freeAddr)
		if got != freeAddr {
			t.Fatalf("got %q, want %q", got, freeAddr)
		}
	})

	t.Run("falls back to free loopback port when preferred target is occupied or excluded", func(t *testing.T) {
		occupied, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("Listen: %v", err)
		}
		defer occupied.Close()
		occupiedAddr := occupied.Addr().String()

		got := resolveAvailableStreamerTarget(occupiedAddr)
		if got == occupiedAddr || got == "" {
			t.Fatalf("expected different fallback port when %q is occupied, got %q", occupiedAddr, got)
		}
		host, _, err := net.SplitHostPort(got)
		if err != nil || host != "127.0.0.1" {
			t.Fatalf("expected 127.0.0.1 fallback addr, got %q (err=%v)", got, err)
		}
		checkLn, err := net.Listen("tcp", got)
		if err != nil {
			t.Fatalf("expected fallback %q to be bindable: %v", got, err)
		}
		_ = checkLn.Close()
	})
}
