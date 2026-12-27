//go:build linux

package main

import (
	"testing"
)

func TestLinuxVirtualMonitorDetection(t *testing.T) {
	if !isVirtualLinuxMonitor("Meta-0", "MetaVendor", "Virtual remote monitor") {
		t.Fatal("expected Meta-0 virtual monitor to be filtered")
	}
	if !isVirtualLinuxMonitor("VIRTUAL1", "", "") {
		t.Fatal("expected VIRTUAL1 to be filtered")
	}
	if isVirtualLinuxMonitor("DP-1", "SAM", "C27JG5x") {
		t.Fatal("did not expect DP-1 physical monitor to be filtered")
	}
	if isVirtualLinuxMonitor("eDP-1", "SHP", "LQ156D1JX01B ") {
		t.Fatal("did not expect eDP-1 physical monitor to be filtered")
	}
}

func TestParseXrandrDisplays(t *testing.T) {
	sample := `Screen 0: minimum 320 x 200, current 4720 x 3840, maximum 16384 x 16384
DP-1 connected primary 2560x1440+0+0 (normal left inverted right x axis y axis) 597mm x 336mm
   2560x1440    144.00*+
eDP-1 connected 2160x3840+2560+0 left (normal left inverted right x axis y axis) 344mm x 194mm
   3840x2160     60.00*+
HDMI-A-1 disconnected (normal left inverted right x axis y axis)
VIRTUAL1 connected 1920x1080+0+0 (normal left inverted right x axis y axis)
`
	got := parseXrandrDisplays(sample)
	if len(got) != 2 {
		t.Fatalf("expected 2 physical displays, got %d: %+v", len(got), got)
	}
	if got[0].ID != "DP-1" || !got[0].IsPrimary || got[0].Width != 2560 || got[0].Height != 1440 || got[0].IsBuiltin {
		t.Fatalf("unexpected DP-1 display: %+v", got[0])
	}
	if got[1].ID != "eDP-1" || got[1].IsPrimary || got[1].Width != 2160 || got[1].Height != 3840 || got[1].PosX != 2560 || !got[1].IsBuiltin {
		t.Fatalf("unexpected eDP-1 display: %+v", got[1])
	}
}
