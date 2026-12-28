//go:build linux && !android

package tunnel

import "testing"

func TestLinuxQueryVDDStatus(t *testing.T) {
	origCheck := linuxCheckMutterScreenCastOwnerFn
	origX11Probe := linuxProbeX11VDDSupportFn
	defer func() {
		linuxCheckMutterScreenCastOwnerFn = origCheck
		linuxProbeX11VDDSupportFn = origX11Probe
	}()

	t.Run("x11 with vkms ready", func(t *testing.T) {
		t.Setenv("XDG_SESSION_TYPE", "x11")
		t.Setenv("WAYLAND_DISPLAY", "")
		linuxProbeX11VDDSupportFn = func() (bool, string) { return true, linuxX11VDDKindVKMS }
		ok, detail := QueryVDDStatus()
		if !ok || detail == "" {
			t.Fatalf("expected true on x11 with vkms, got ok=%v detail=%q", ok, detail)
		}
	})

	t.Run("x11 without virtual display support", func(t *testing.T) {
		t.Setenv("XDG_SESSION_TYPE", "x11")
		t.Setenv("WAYLAND_DISPLAY", "")
		linuxProbeX11VDDSupportFn = func() (bool, string) { return false, "no vkms" }
		ok, _ := QueryVDDStatus()
		if ok {
			t.Fatalf("expected false on x11 session without vkms/drm")
		}
	})

	t.Run("wayland with mutter screencast", func(t *testing.T) {
		t.Setenv("XDG_SESSION_TYPE", "wayland")
		t.Setenv("WAYLAND_DISPLAY", "wayland-0")
		linuxCheckMutterScreenCastOwnerFn = func() (bool, error) { return true, nil }
		ok, detail := QueryVDDStatus()
		if !ok || detail == "" {
			t.Fatalf("expected true with detail, got ok=%v detail=%q", ok, detail)
		}
	})

	t.Run("wayland without mutter screencast", func(t *testing.T) {
		t.Setenv("XDG_SESSION_TYPE", "wayland")
		t.Setenv("WAYLAND_DISPLAY", "wayland-0")
		linuxCheckMutterScreenCastOwnerFn = func() (bool, error) { return false, nil }
		ok, _ := QueryVDDStatus()
		if ok {
			t.Fatalf("expected false when Mutter ScreenCast is absent")
		}
	})
}
