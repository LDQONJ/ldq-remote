package main

import (
	"strings"
	"testing"

	tunnel "com.ldq/ldq-tunnel"
)

func TestMergeUnifiedDevices(t *testing.T) {
	hostA := strings.Repeat("a", 64)
	cliA := strings.Repeat("1", 64)
	hostB := strings.Repeat("b", 64)
	cliB := strings.Repeat("2", 64)
	cliOnly := strings.Repeat("3", 64)
	hostC := strings.Repeat("c", 64)
	cliSameName := strings.Repeat("4", 64)

	peers := []tunnel.HeadlessPeerSummary{
		{ID: "p-a", Name: "Mac Mini", PeerCertFingerprint: hostA, PeerClientFingerprint: cliA, HostOS: "darwin"},
		{ID: "p-b", Name: "Server-B", PeerCertFingerprint: hostB, HostOS: "linux"},
		{ID: "p-c", Name: "Office", PeerCertFingerprint: hostC, HostOS: "windows"},
	}
	clients := []tunnel.AuthorizedClientInfo{
		// Matches p-a via PeerHostFingerprint.
		{Fingerprint: cliA, PeerHostFingerprint: hostA, Name: "Mac Mini", IdleTerminalAllowed: true},
		// Matches p-b via PeerHostFingerprint.
		{Fingerprint: cliB, PeerHostFingerprint: hostB, Name: "Server-B", IdleAccessDenied: true},
		// Inbound-only phone.
		{Fingerprint: cliOnly, Name: "Phone", EffectiveDeviceType: "mobile"},
		// Same display name "Office" as p-c, but unrelated fingerprints -> MUST NOT merge.
		{Fingerprint: cliSameName, Name: "Office", EffectiveDeviceType: "pc"},
	}
	fwd := map[string]tunnel.HeadlessForwardPeerStatus{
		"p-b": {PeerID: "p-b", Running: true, Connected: true},
	}

	devs := mergeUnifiedDevices(peers, clients, fwd)
	if len(devs) != 5 {
		t.Fatalf("expected 5 unified devices (3 peers + 2 unmatched clients), got %d: %+v", len(devs), devs)
	}
	if devs[0].Role != "双向" || devs[0].Peer == nil || devs[0].Client == nil {
		t.Fatalf("expected p-a merged as 双向: %+v", devs[0])
	}
	if devs[1].Role != "双向" || devs[1].Forward == nil || !devs[1].Forward.Running {
		t.Fatalf("expected p-b merged as 双向 with forward status: %+v", devs[1])
	}
	if devs[2].Role != "仅被控" || devs[2].Client != nil {
		t.Fatalf("expected p-c to remain 仅被控 (must not merge by name): %+v", devs[2])
	}
	if devs[3].Role != "仅主控" || devs[3].Peer != nil || devs[3].DisplayName() != "Phone" {
		t.Fatalf("expected Phone as 仅主控: %+v", devs[3])
	}
	if devs[4].Role != "仅主控" || devs[4].DisplayName() != "Office" {
		t.Fatalf("expected second Office client as separate 仅主控: %+v", devs[4])
	}
}

func TestResolveUnifiedDevice(t *testing.T) {
	fpHost1 := "1111111111111111111111111111111111111111111111111111111111111111"
	fpCli1 := "aaaaaa1111111111111111111111111111111111111111111111111111111111"
	fpCli2 := "1111112222222222222222222222222222222222222222222222222222222222"
	fpCli3 := "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"

	devs := []unifiedDevice{
		{
			Role:   "双向",
			Peer:   &tunnel.HeadlessPeerSummary{ID: "peer-1", Name: "MacBook", PeerCertFingerprint: fpHost1, PeerClientFingerprint: fpCli1},
			Client: &tunnel.AuthorizedClientInfo{Fingerprint: fpCli1, PeerHostFingerprint: fpHost1, Name: "MacBook"},
		},
		{
			Role:   "仅主控",
			Client: &tunnel.AuthorizedClientInfo{Fingerprint: fpCli2, Name: "ThinkPad"},
		},
		{
			Role:   "仅主控",
			Client: &tunnel.AuthorizedClientInfo{Fingerprint: fpCli3, Name: "Phone"},
		},
	}

	if got, idx, err := resolveUnifiedDevice(devs, "1"); err != nil || idx != 0 || got.DisplayName() != "MacBook" {
		t.Fatalf("index match failed: idx=%d err=%v", idx, err)
	}
	if got, _, err := resolveUnifiedDevice(devs, "peer-1"); err != nil || got.DisplayName() != "MacBook" {
		t.Fatalf("peer ID match failed: err=%v", err)
	}
	if got, _, err := resolveUnifiedDevice(devs, "ABCDEF01"); err != nil || got.DisplayName() != "Phone" {
		t.Fatalf("client fingerprint prefix match failed: err=%v", err)
	}
	if got, _, err := resolveUnifiedDevice(devs, "aaaaaa"); err != nil || got.DisplayName() != "MacBook" {
		t.Fatalf("paired client fingerprint prefix match failed: err=%v", err)
	}
	if got, _, err := resolveUnifiedDevice(devs, "think"); err != nil || got.DisplayName() != "ThinkPad" {
		t.Fatalf("name prefix match failed: err=%v", err)
	}
	if _, _, err := resolveUnifiedDevice(devs, "111111"); err == nil || !strings.Contains(err.Error(), "多个设备") {
		t.Fatalf("expected ambiguity error across host/client fp prefix, got %v", err)
	}
	if _, _, err := resolveUnifiedDevice(devs, "9"); err == nil {
		t.Fatalf("expected out-of-range index to fail")
	}
	if _, _, err := resolveUnifiedDevice(devs, "missing"); err == nil {
		t.Fatalf("expected not-found error")
	}
}

func TestPermissionSummaries(t *testing.T) {
	if got := formatInboundPermSummary(nil); got != "-" {
		t.Fatalf("nil inbound=%q", got)
	}
	if got := formatInboundPermSummary(&tunnel.AuthorizedClientInfo{ControlDenied: true}); got != "禁止" {
		t.Fatalf("denied inbound=%q", got)
	}
	if got := formatInboundPermSummary(&tunnel.AuthorizedClientInfo{IdleTerminalAllowed: true}); got != "控·文·终" {
		t.Fatalf("full inbound=%q", got)
	}
	if got := formatInboundPermSummary(&tunnel.AuthorizedClientInfo{IdleAccessDenied: true}); got != "控" {
		t.Fatalf("control-only inbound=%q", got)
	}
	if got := formatOutboundPermSummary(&tunnel.HostProbeResult{Online: true, IdleTerminalAllowed: true}); got != "文·终" {
		t.Fatalf("full outbound=%q", got)
	}
	if got := formatOutboundPermSummary(&tunnel.HostProbeResult{Online: true, ControlDenied: true}); got != "禁止" {
		t.Fatalf("denied outbound=%q", got)
	}
}

func TestBuildSortedDeviceListEntriesDesktopOrder(t *testing.T) {
	devs := []unifiedDevice{
		{Role: "仅主控", Client: &tunnel.AuthorizedClientInfo{Name: "InboundOnly"}},
		{Role: "双向", Peer: &tunnel.HeadlessPeerSummary{ID: "p-off-1", Name: "Off1"}},
		{Role: "双向", Peer: &tunnel.HeadlessPeerSummary{ID: "p-on-1", Name: "On1"}},
		{Role: "仅被控", Peer: &tunnel.HeadlessPeerSummary{ID: "p-active-1", Name: "Active1"}},
		{Role: "双向", Peer: &tunnel.HeadlessPeerSummary{ID: "p-off-2", Name: "Off2"}},
		{Role: "双向", Peer: &tunnel.HeadlessPeerSummary{ID: "p-unprobed", Name: "Unprobed"}},
		{Role: "双向", Peer: &tunnel.HeadlessPeerSummary{ID: "p-on-2", Name: "On2"}},
		{Role: "双向", Peer: &tunnel.HeadlessPeerSummary{ID: "p-active-2", Name: "Active2"}},
	}
	probes := map[string]tunnel.HostProbeResult{
		"p-off-1": {ProfileID: "p-off-1", Online: false},
		"p-on-1":  {ProfileID: "p-on-1", Online: true},
		"p-off-2": {ProfileID: "p-off-2", Online: false},
		"p-on-2":  {ProfileID: "p-on-2", Online: true},
	}
	shared := map[string]tunnel.DesktopCLITunnelSummary{
		"p-active-1": {Connected: true},
		"p-active-2": {Connected: true},
	}

	got := buildSortedDeviceListEntries(devs, probes, shared)
	wantNames := []string{"Active1", "Active2", "On1", "On2", "InboundOnly", "Unprobed", "Off1", "Off2"}
	wantIdx := []int{4, 8, 3, 7, 1, 6, 2, 5}
	if len(got) != len(wantNames) {
		t.Fatalf("expected %d entries, got %d", len(wantNames), len(got))
	}
	for i := range wantNames {
		if got[i].Device.DisplayName() != wantNames[i] || got[i].Index != wantIdx[i] {
			t.Fatalf("pos %d: got (%d,%s), want (%d,%s)", i, got[i].Index, got[i].Device.DisplayName(), wantIdx[i], wantNames[i])
		}
	}
}
