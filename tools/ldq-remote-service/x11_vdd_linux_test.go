//go:build linux && !android

package tunnel

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBuildVirtualEDIDChecksumsAndStructure(t *testing.T) {
	edid := buildVirtualEDID(2800, 1752, 60)
	if len(edid) != 256 {
		t.Fatalf("expected 256-byte EDID, got %d", len(edid))
	}
	header := []byte{0x00, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0x00}
	for i, b := range header {
		if edid[i] != b {
			t.Fatalf("bad EDID header at %d: got 0x%02x want 0x%02x", i, edid[i], b)
		}
	}
	var sum0, sum1 byte
	for i := 0; i < 128; i++ {
		sum0 += edid[i]
		sum1 += edid[128+i]
	}
	if sum0 != 0 {
		t.Fatalf("block 0 checksum invalid: sum=%d", sum0)
	}
	if sum1 != 0 {
		t.Fatalf("block 1 checksum invalid: sum=%d", sum1)
	}
	if edid[128] != 0x02 || edid[129] != 0x03 {
		t.Fatalf("expected CTA-861 rev 3 extension block, got 0x%02x 0x%02x", edid[128], edid[129])
	}
	// Verify preferred DTD horizontal/vertical active pixels (2800x1752).
	w := int(edid[54+2]) | (int(edid[54+4]>>4) << 8)
	h := int(edid[54+5]) | (int(edid[54+7]>>4) << 8)
	if w != 2800 || h != 1752 {
		t.Fatalf("expected preferred DTD 2800x1752, got %dx%d", w, h)
	}
}

func TestSelectFreeKMSConnectorPriority(t *testing.T) {
	conns := []drmConnectorInfo{
		{CardName: "card2", ConnName: "HDMI-A-2", DriverName: "nvidia", Status: "disconnected"},
		{CardName: "card1", ConnName: "DP-1", DriverName: "i915", Status: "disconnected"},
		{CardName: "card1", ConnName: "HDMI-A-1", DriverName: "i915", Status: "disconnected"},
		{CardName: "card1", ConnName: "eDP-1", DriverName: "i915", Status: "disconnected"},
		{CardName: "card0", ConnName: "Writeback-1", DriverName: "vkms", Status: "disconnected"},
	}
	got, ok := selectFreeKMSConnector(conns)
	if !ok {
		t.Fatalf("expected a free KMS connector")
	}
	if got.CardName != "card1" || got.ConnName != "HDMI-A-1" {
		t.Fatalf("expected card1-HDMI-A-1 to win priority over DP-1 and nvidia, got %s-%s", got.CardName, got.ConnName)
	}
}

func TestLinuxX11VDDControllerSocketPairLifecycleAndAutoReleaseOnEOF(t *testing.T) {
	tmp := t.TempDir()
	drmRoot := filepath.Join(tmp, "drm")
	debugRoot := filepath.Join(tmp, "debug")
	connDir := filepath.Join(drmRoot, "card0-Virtual-1")
	if err := os.MkdirAll(connDir, 0o755); err != nil {
		t.Fatal(err)
	}
	statusPath := filepath.Join(connDir, "status")
	if err := os.WriteFile(statusPath, []byte("disconnected\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ctl := &linuxX11VDDController{
		drmRoot:      drmRoot,
		debugDRIRoot: debugRoot,
	}
	parentF, childF, err := createLinuxX11VDDSocketPair()
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		ctl.ServeSocketPair(parentF)
		close(done)
	}()

	reader := bufio.NewReader(childF)
	if _, err := childF.WriteString("PING\n"); err != nil {
		t.Fatal(err)
	}
	line, err := reader.ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "OK" {
		t.Fatalf("PING failed: line=%q err=%v", line, err)
	}

	if _, err := childF.WriteString("ACQUIRE 2800 1752 60\n"); err != nil {
		t.Fatal(err)
	}
	line, err = reader.ReadString('\n')
	if err != nil || !strings.HasPrefix(line, "OK kind=vkms card=card0 drm_conn=Virtual-1") {
		t.Fatalf("ACQUIRE failed: line=%q err=%v", line, err)
	}
	raw, _ := os.ReadFile(statusPath)
	if strings.TrimSpace(string(raw)) != "on" {
		t.Fatalf("expected status file 'on', got %q", string(raw))
	}

	// Simulate abnormal streamer exit (close child fd without sending RELEASE).
	_ = childF.Close()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatalf("ServeSocketPair did not exit after child EOF")
	}
	raw, _ = os.ReadFile(statusPath)
	if strings.TrimSpace(string(raw)) != "off" {
		t.Fatalf("expected auto-release to write 'off' on EOF, got %q", string(raw))
	}
}
