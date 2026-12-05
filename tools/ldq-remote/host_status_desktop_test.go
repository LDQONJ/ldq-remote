package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRemoteHostLiveStatusMarshalsProbeRoute(t *testing.T) {
	st := RemoteHostLiveStatus{
		ProfileID:  "mac-mini",
		Online:     true,
		Probed:     true,
		LatencyMs:  38,
		ProbeRoute: "p2p",
		DirectAddr: "[2001:db8::1]:54321",
	}
	raw, err := json.Marshal(st)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	s := string(raw)
	if !strings.Contains(s, `"probeRoute":"p2p"`) || !strings.Contains(s, `"directAddr":"[2001:db8::1]:54321"`) {
		t.Fatalf("expected probeRoute and directAddr in RemoteHostLiveStatus JSON, got %s", s)
	}
}

func TestCachedDirectHintsForProfileUsesOnlineDirectAddr(t *testing.T) {
	app := NewApp()
	app.hostStateMu.Lock()
	app.hostStatusesLoaded = true
	app.hostStatuses = map[string]RemoteHostLiveStatus{
		"mac-online": {
			ProfileID:  "mac-online",
			Online:     true,
			Probed:     true,
			ProbeRoute: "p2p",
			DirectAddr: "[2001:db8::99]:55537",
		},
		"mac-offline": {
			ProfileID:  "mac-offline",
			Online:     false,
			Probed:     true,
			DirectAddr: "[2001:db8::99]:55537",
		},
	}
	app.hostStateMu.Unlock()

	if hints := app.cachedDirectHintsForProfile("mac-online"); len(hints) != 1 || hints[0] != "[2001:db8::99]:55537" {
		t.Fatalf("expected online direct hint, got %v", hints)
	}
	if hints := app.cachedDirectHintsForProfile("mac-offline"); len(hints) != 0 {
		t.Fatalf("expected no hints for offline host, got %v", hints)
	}
}
