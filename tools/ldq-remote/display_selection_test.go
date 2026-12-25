package main

import (
	"encoding/json"
	"testing"
)

func TestDisplayOverridesNormalizationAndViewerInitPayload(t *testing.T) {
	raw := RemoteHostProfile{
		ID:                "prof-multi-disp",
		Name:              "Workstation",
		SessionProtocol:   SessionProtocolDirectStream,
		HostOS:            "windows",
		TransportMode:     TransportP2PFirst,
		TunnelServer:      "relay.example.com:34880",
		TunnelRoom:        "room-1",
		TunnelToken:       "secret-token",
		Width:             2560,
		Height:            1600,
		ScalePercent:      150,
		StreamFps:         90,
		TargetBitrateMbps: 60,
		UseVirtualDisplay: true,
		PrivacyScreen:     false,
		SelectedDisplayID: "  win:DISPLAY#DEL1234  ",
		DisplayOverrides: map[string]DisplayOverrideConfig{
			"win:DISPLAY#DEL1234": {Width: 2561, Height: 1441, ScalePercent: 125},
			"win:empty":           {Width: 0, Height: 0, ScalePercent: 0},
			"win:scaleOnly":       {Width: 0, Height: 0, ScalePercent: 450},
			"Virtual-1":           {Width: 1920, Height: 1080, ScalePercent: 150, FollowWindow: true},
		},
	}

	norm := normalizeRemoteProfile(raw)
	if norm.SelectedDisplayID != "win:DISPLAY#DEL1234" {
		t.Fatalf("expected trimmed selectedDisplayId, got %q", norm.SelectedDisplayID)
	}
	if len(norm.DisplayOverrides) != 3 {
		t.Fatalf("expected 3 non-empty overrides, got %+v", norm.DisplayOverrides)
	}
	ov1 := norm.DisplayOverrides["win:DISPLAY#DEL1234"]
	if ov1.Width != 2560 || ov1.Height != 1440 || ov1.ScalePercent != 125 || ov1.FollowWindow {
		t.Fatalf("unexpected normalized ov1: %+v", ov1)
	}
	ov2 := norm.DisplayOverrides["win:scaleOnly"]
	if ov2.Width != 0 || ov2.Height != 0 || ov2.ScalePercent != 300 || ov2.FollowWindow {
		t.Fatalf("unexpected clamped ov2: %+v", ov2)
	}
	ov3 := norm.DisplayOverrides["Virtual-1"]
	if ov3.Width != 0 || ov3.Height != 0 || ov3.ScalePercent != 150 || !ov3.FollowWindow {
		t.Fatalf("unexpected normalized followWindow ov3: %+v", ov3)
	}

	initPayload := buildViewerInitPayload(norm, "127.0.0.1", 34890, "127.0.0.1:12345", "tok")
	b, err := json.Marshal(initPayload)
	if err != nil {
		t.Fatalf("marshal viewerInitPayload failed: %v", err)
	}
	var decoded viewerInitPayload
	if err := json.Unmarshal(b, &decoded); err != nil {
		t.Fatalf("unmarshal viewerInitPayload failed: %v", err)
	}
	if decoded.SelectedDisplayID != norm.SelectedDisplayID {
		t.Fatalf("selectedDisplayId lost in IPC roundtrip: %q", decoded.SelectedDisplayID)
	}
	if decoded.DisplayOverrides["win:DISPLAY#DEL1234"] != ov1 || decoded.DisplayOverrides["Virtual-1"] != ov3 {
		t.Fatalf("displayOverrides lost in IPC roundtrip: %+v", decoded.DisplayOverrides)
	}

	// Android host profiles must clear multi-display overrides.
	androidNorm := normalizeRemoteProfile(RemoteHostProfile{
		ID:                "prof-android",
		HostOS:            "android",
		SessionProtocol:   SessionProtocolDirectStream,
		SelectedDisplayID: "win:foo",
		DisplayOverrides:  map[string]DisplayOverrideConfig{"win:foo": {Width: 1920, Height: 1080}},
	})
	if androidNorm.SelectedDisplayID != "" || len(androidNorm.DisplayOverrides) != 0 {
		t.Fatalf("expected android host to clear display selection/overrides, got id=%q ov=%+v",
			androidNorm.SelectedDisplayID, androidNorm.DisplayOverrides)
	}
}
