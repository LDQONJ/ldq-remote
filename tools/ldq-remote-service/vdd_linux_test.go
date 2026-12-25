//go:build linux

package tunnel

import "testing"

func TestLinuxQueryVDDStatus(t *testing.T) {
	origCheck := linuxCheckMutterScreenCastOwnerFn
	defer func() { linuxCheckMutterScreenCastOwnerFn = origCheck }()

	t.Run("non-wayland", func(t *testing.T) {
		t.Setenv("XDG_SESSION_TYPE", "x11")
		t.Setenv("WAYLAND_DISPLAY", "")
		ok, _ := QueryVDDStatus()
		if ok {
			t.Fatalf("expected false on x11 session")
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
