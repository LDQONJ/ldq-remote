//go:build windows

package main

import (
	"strings"
	"testing"

	tunnel "com.ldq/ldq-tunnel"
)

func TestCreateMinimalAppIcon(t *testing.T) {
	h1 := createMinimalAppIcon(true)
	if h1 == 0 {
		t.Fatalf("expected non-zero online HICON")
	}
	destroyAppIcon(h1)

	h2 := createMinimalAppIcon(false)
	if h2 == 0 {
		t.Fatalf("expected non-zero standby HICON")
	}
	destroyAppIcon(h2)

	for _, sz := range []int{16, 24, 32} {
		img := renderHollowTrayIconImage(sz, true)
		if corner := img.NRGBAAt(0, 0); corner.A != 0 {
			t.Fatalf("size=%d expected transparent outer corner, got alpha=%d", sz, corner.A)
		}
		// Inside the hollow monitor interior to the right of the "L" vertical stem (~60, 48 in 108-space).
		hollowX := int((60.0 - 28.0) / 52.0 * float64(sz))
		hollowY := int((48.0 - 28.0) / 52.0 * float64(sz))
		if hollow := img.NRGBAAt(hollowX, hollowY); hollow.A != 0 {
			t.Fatalf("size=%d expected hollow transparent interior at (%d,%d), got alpha=%d", sz, hollowX, hollowY, hollow.A)
		}
		// Monitor top bezel at (~54, 33.8 in 108-space) must be visible foreground.
		bezelX := int((54.0 - 28.0) / 52.0 * float64(sz))
		bezelY := int((33.8 - 28.0) / 52.0 * float64(sz))
		if bezel := img.NRGBAAt(bezelX, bezelY); bezel.A < 200 {
			t.Fatalf("size=%d expected solid foreground bezel at (%d,%d), got alpha=%d", sz, bezelX, bezelY, bezel.A)
		}
	}
}

func TestTrayUpdateStatusDeduplicated(t *testing.T) {
	tc := &TrayController{
		online:      false,
		statusLabel: "状态：检测中...",
		tip:         "LDQ远程桌面服务控制台",
	}
	tc.UpdateStatus(true, "状态：运行中", "LDQ远程：运行中")
	if !tc.online || tc.statusLabel != "状态：运行中" || tc.tip != "LDQ远程：运行中" {
		t.Fatalf("expected first update to apply, got online=%v label=%q tip=%q", tc.online, tc.statusLabel, tc.tip)
	}
	// Identical status update should short-circuit without needing hwnd or Win32 PostMessage.
	tc.UpdateStatus(true, "状态：运行中", "LDQ远程：运行中")
	tc.UpdateStatus(true, "", "")
	if !tc.online || tc.statusLabel != "状态：运行中" || tc.tip != "LDQ远程：运行中" {
		t.Fatalf("unexpected state mutation on identical update")
	}
}

func TestExtendCascadeRightwardLayoutAndMenuItems(t *testing.T) {
	// Even when the card sits near the right edge of a 1020px window (cardRightCss=890),
	// sub & detail panes expand strictly rightward past the window edge.
	subX, subY, detX, detY := computeCascadeRightwardRects(
		100, 100,
		890, 210, 1.0,
		132, 160, 206, 320,
	)
	if subX != 996 || detX != 1134 {
		t.Fatalf("expected strict rightward cascade subX=996 detX=1134, got subX=%d detX=%d", subX, detX)
	}
	if subY < 0 || detY < 0 {
		t.Fatalf("expected valid vertical coords, got subY=%d detY=%d", subY, detY)
	}

	subItems := buildExtendSubMenuItems()
	if len(subItems) != 5 || subItems[0].Category != "display" || subItems[4].Kind != "disconnect" {
		t.Fatalf("unexpected sub menu items: %+v", subItems)
	}

	active := &tunnel.ExtendActiveSessionInfo{
		NativeWidth:  2800,
		NativeHeight: 1752,
		Options: tunnel.ExtendDisplayOptions{
			Width:        1752,
			Height:       2800,
			FPS:          90,
			BitrateMbps:  30,
			ScalePercent: 150,
			Orientation:  "portrait",
			NativeMode:   true,
		},
	}
	dispItems := buildExtendDetailMenuItems("display", active)
	if len(dispItems) < 11 || !dispItems[0].Checked || !strings.Contains(dispItems[0].Label, "1752 × 2800") {
		t.Fatalf("unexpected display detail items: %+v", dispItems)
	}
	orientItems := buildExtendDetailMenuItems("orientation", active)
	if len(orientItems) != 2 || orientItems[0].Checked || !orientItems[1].Checked {
		t.Fatalf("unexpected orientation detail items: %+v", orientItems)
	}
	qualItems := buildExtendDetailMenuItems("quality", active)
	if len(qualItems) != 9 {
		t.Fatalf("expected 9 quality items (4 fps + div + 4 bitrate), got %d", len(qualItems))
	}

	ctrl := &extendCascadeController{
		req: ExtendCascadeMenuRequest{
			Visible: true,
			Status: &tunnel.ExtendDisplayStatusReply{
				Active: active,
			},
		},
	}
	ctrl.applyOptimisticPatch(tunnel.ExtendDisplayOptions{Orientation: "landscape", ScalePercent: 175})
	if ctrl.req.Status.Active.Options.Width != 2800 || ctrl.req.Status.Active.Options.Height != 1752 || ctrl.req.Status.Active.Options.ScalePercent != 175 {
		t.Fatalf("unexpected optimistic patch result: %+v", ctrl.req.Status.Active.Options)
	}
}
