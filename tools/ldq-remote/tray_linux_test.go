//go:build linux

package main

import (
	"image"
	"image/color"
	"sync/atomic"
	"testing"

	"github.com/godbus/dbus/v5"
)

func TestNRGBAToSNIPixmapPremultipliedARGB(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 2, 1))
	img.SetNRGBA(0, 0, color.NRGBA{R: 255, G: 128, B: 0, A: 255})
	img.SetNRGBA(1, 0, color.NRGBA{R: 200, G: 100, B: 50, A: 128})

	pm := nrgbaToSNIPixmap(img)
	if pm.Width != 2 || pm.Height != 1 || len(pm.Data) != 8 {
		t.Fatalf("unexpected pixmap shape: %dx%d len=%d", pm.Width, pm.Height, len(pm.Data))
	}
	if pm.Data[0] != 255 || pm.Data[1] != 255 || pm.Data[2] != 128 || pm.Data[3] != 0 {
		t.Fatalf("pixel 0 mismatch: got %v", pm.Data[:4])
	}
	if pm.Data[4] != 128 || pm.Data[5] != 100 || pm.Data[6] != 50 || pm.Data[7] != 25 {
		t.Fatalf("pixel 1 premultiply mismatch: got %v", pm.Data[4:8])
	}
}

func TestLinuxTrayMenuLayoutAndEvent(t *testing.T) {
	var toggledDesktop atomic.Bool
	var restarted atomic.Bool
	doneCh := make(chan struct{}, 2)

	tc := &TrayController{
		state: TrayState{
			Online:           true,
			ServiceInstalled: true,
			ServiceRunning:   true,
			HostRunning:      true,
			WindowVisible:    false,
			DesktopAutostart: false,
			ServiceAutostart: true,
			StatusLabel:      "状态：运行中 · demo",
			Tooltip:          "LDQ远程：运行中",
		},
		menuRevision: 2,
		callbacks: TrayCallbacks{
			OnRestartHost: func() {
				restarted.Store(true)
				doneCh <- struct{}{}
			},
			OnToggleDesktopAutostart: func(want bool) {
				toggledDesktop.Store(want)
				doneCh <- struct{}{}
			},
		},
	}

	menu := &dbusMenuObject{ctrl: tc}
	rev, root, dbusErr := menu.GetLayout(0, -1, nil)
	if dbusErr != nil {
		t.Fatalf("GetLayout error: %v", dbusErr)
	}
	if rev != 2 || root.ID != 0 || len(root.Children) < 8 {
		t.Fatalf("unexpected root layout: rev=%d id=%d children=%d", rev, root.ID, len(root.Children))
	}

	_ = menu.Event(linuxMenuIDRestartHost, "clicked", dbus.MakeVariant(""), 0)
	_ = menu.Event(linuxMenuIDDesktopAutostart, "clicked", dbus.MakeVariant(""), 0)
	<-doneCh
	<-doneCh

	if !restarted.Load() {
		t.Fatalf("expected OnRestartHost callback")
	}
	if !toggledDesktop.Load() {
		t.Fatalf("expected OnToggleDesktopAutostart(true) callback")
	}
}
