//go:build windows

package main

import (
	"path/filepath"
	"testing"

	tunnel "com.ldq/ldq-tunnel"
)

func TestHostStatusCacheExcludesActiveControllers(t *testing.T) {
	cachePath := filepath.Join(t.TempDir(), "host_statuses_cache.json")
	in := map[string]RemoteHostLiveStatus{
		"h1": {
			ProfileID: "h1",
			Online:    true,
			Probed:    true,
			Checking:  true,
			LatencyMs: 28,
			ActiveControllers: []tunnel.RemoteControllerInfo{
				{
					SessionID:   "s1",
					ClientFP:    "aabbccddeeff0011",
					DeviceName:  "Galaxy Tab S8+",
					DeviceType:  "android",
					Protocol:    "stream",
					StartedAtMs: 1700000000000,
				},
			},
		},
	}
	if err := saveHostStatusesCacheAtomic(cachePath, in); err != nil {
		t.Fatalf("saveHostStatusesCacheAtomic: %v", err)
	}
	loaded := loadHostStatusesCacheFromPath(cachePath)
	st, ok := loaded["h1"]
	if !ok {
		t.Fatalf("expected cached status h1")
	}
	if st.Checking {
		t.Fatalf("expected Checking=false after load")
	}
	if len(st.ActiveControllers) != 0 {
		t.Fatalf("expected ActiveControllers not persisted in disk cache, got %+v", st.ActiveControllers)
	}
}

func TestFormatDesktopSessionEndedNotice(t *testing.T) {
	if got := formatDesktopSessionEndedNotice(tunnel.SessionEndedReasonTakenOver, "Galaxy Tab S8+"); got != "当前远控已被 Galaxy Tab S8+ 接管" {
		t.Fatalf("unexpected takeover notice: %q", got)
	}
	if got := formatDesktopSessionEndedNotice(tunnel.SessionEndedReasonTakenOver, ""); got != "当前远控已被其他设备接管" {
		t.Fatalf("unexpected anonymous takeover notice: %q", got)
	}
	if got := formatDesktopSessionEndedNotice(tunnel.SessionEndedReasonKicked, "WorkPC"); got != "当前远控已被 WorkPC 远程断开" {
		t.Fatalf("unexpected kick notice: %q", got)
	}
	if got := formatDesktopSessionEndedNotice(tunnel.SessionEndedReasonKicked, ""); got != "当前远控已被远程断开" {
		t.Fatalf("unexpected anonymous kick notice: %q", got)
	}
}
