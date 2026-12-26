package main

import (
	"context"
	"strings"
	"testing"

	tunnel "com.ldq/ldq-tunnel"
)

func TestRenderTerminalQR(t *testing.T) {
	uri := "ldq://pair?v=1&r=my-headless-box&f=abcdef0123456789&k=secret"
	qrNormal, err := renderTerminalQR(uri, false)
	if err != nil {
		t.Fatalf("renderTerminalQR(false) failed: %v", err)
	}
	if !strings.ContainsAny(qrNormal, "▀▄█ ") || strings.Count(qrNormal, "\n") < 10 {
		t.Fatalf("unexpected QR output: len=%d lines=%d", len(qrNormal), strings.Count(qrNormal, "\n"))
	}
	qrInv, err := renderTerminalQR(uri, true)
	if err != nil {
		t.Fatalf("renderTerminalQR(true) failed: %v", err)
	}
	if qrInv == qrNormal {
		t.Fatalf("expected inverted QR to differ from normal QR")
	}
	if _, err := renderTerminalQR("   ", false); err == nil {
		t.Fatalf("expected error on empty QR content")
	}
}

func TestResolveAuthorizedClientTarget(t *testing.T) {
	fp1 := "1111111111111111111111111111111111111111111111111111111111111111"
	fp2 := "1111112222222222222222222222222222222222222222222222222222222222"
	fp3 := "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"
	clients := []tunnel.AuthorizedClientInfo{
		{Fingerprint: fp1, Name: "MacBook"},
		{Fingerprint: fp2, Name: "ThinkPad"},
		{Fingerprint: fp3, Name: "Phone"},
	}

	if got, err := resolveAuthorizedClientTarget(clients, fp3); err != nil || got.Fingerprint != fp3 {
		t.Fatalf("full fp match failed: got=%+v err=%v", got, err)
	}
	if got, err := resolveAuthorizedClientTarget(clients, "ABCDEF01"); err != nil || got.Fingerprint != fp3 {
		t.Fatalf("prefix fp match failed: got=%+v err=%v", got, err)
	}
	if got, err := resolveAuthorizedClientTarget(clients, "thinkpad"); err != nil || got.Fingerprint != fp2 {
		t.Fatalf("case-insensitive name match failed: got=%+v err=%v", got, err)
	}
	if got, err := resolveAuthorizedClientTarget(clients, "1"); err != nil || got.Fingerprint != fp1 {
		t.Fatalf("1-based index match failed: got=%+v err=%v", got, err)
	}
	if got, err := resolveAuthorizedClientTarget(clients, "3"); err != nil || got.Fingerprint != fp3 {
		t.Fatalf("1-based index 3 match failed: got=%+v err=%v", got, err)
	}
	if got, err := resolveAuthorizedClientTarget(clients, "Mac"); err != nil || got.Fingerprint != fp1 {
		t.Fatalf("unique name prefix match failed: got=%+v err=%v", got, err)
	}
	if _, err := resolveAuthorizedClientTarget(clients, "9"); err == nil {
		t.Fatalf("expected out-of-range index to fail")
	}
	if _, err := resolveAuthorizedClientTarget(clients, "111111"); err == nil || !strings.Contains(err.Error(), "多个设备") {
		t.Fatalf("expected ambiguity error for shared 6-char prefix, got %v", err)
	}
	if _, err := resolveAuthorizedClientTarget(clients, "missing"); err == nil {
		t.Fatalf("expected not-found error")
	}
}

func TestParseOnOffBool(t *testing.T) {
	for _, s := range []string{"on", "ON", "true", "1", "yes", "allow", "enable"} {
		v, err := parseOnOffBool(s)
		if err != nil || !v {
			t.Fatalf("parseOnOffBool(%q) = %v, %v; want true", s, v, err)
		}
	}
	for _, s := range []string{"off", "FALSE", "0", "no", "deny", "disable"} {
		v, err := parseOnOffBool(s)
		if err != nil || v {
			t.Fatalf("parseOnOffBool(%q) = %v, %v; want false", s, v, err)
		}
	}
	if _, err := parseOnOffBool("maybe"); err == nil {
		t.Fatalf("expected error on invalid bool value")
	}
}

func TestInitServiceConfigOnlyIdempotentAndHeadless(t *testing.T) {
	dir := t.TempDir()
	cfg1, cfgPath, gen1, _, err := initServiceConfigOnly(context.Background(), initConfigOptions{
		StateDir:         dir,
		ServerAddr:       "203.0.113.10:34880",
		ServerToken:      "srv-secret",
		DefaultLoginUser: "ubuntu",
		Headless:         true,
	})
	if err != nil {
		t.Fatalf("first initServiceConfigOnly failed: %v", err)
	}
	if !gen1 || !cfg1.Headless || cfg1.StreamTargetAddr != "off" || cfg1.TargetAddr != "off" || !cfg1.DisableAutoStreamer {
		t.Fatalf("unexpected first init config: %+v", cfg1)
	}
	if cfg1.DefaultLoginUser != "ubuntu" || cfg1.Room == "" || cfg1.Token == "" {
		t.Fatalf("missing generated fields: %+v", cfg1)
	}

	// Second call without token/room/server must preserve existing room, token, and server!
	cfg2, cfgPath2, gen2, _, err := initServiceConfigOnly(context.Background(), initConfigOptions{
		StateDir: dir,
		Headless: true,
	})
	if err != nil {
		t.Fatalf("second initServiceConfigOnly failed: %v", err)
	}
	if cfgPath2 != cfgPath || gen2 {
		t.Fatalf("expected preserved token & path, gen2=%v path=%s", gen2, cfgPath2)
	}
	if cfg2.Room != cfg1.Room || cfg2.Token != cfg1.Token || cfg2.ServerAddr != cfg1.ServerAddr || cfg2.DefaultLoginUser != "ubuntu" {
		t.Fatalf("second init lost existing settings: before=%+v after=%+v", cfg1, cfg2)
	}
}

func TestFormatAlignedTableMixedCJKAndASCII(t *testing.T) {
	out := formatAlignedTable(
		[]string{"序号", "设备名称", "指纹", "类型", "控制", "文件/端口", "终端"},
		[][]string{
			{"1", "HUAWEI", "464EED...46CFCB", "pc", "允许", "允许", "允许"},
			{"2", "我的测试手机", "112233...AABBCC", "mobile", "允许", "禁止", "禁止"},
		},
	)
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 table lines, got %d:\n%s", len(lines), out)
	}
	// Verify the column starting visual offsets of "指纹" and "控制" match exactly across header and both data rows.
	colOffset := func(line, needle string) int {
		idx := strings.Index(line, needle)
		if idx < 0 {
			t.Fatalf("needle %q not found in line %q", needle, line)
		}
		return len([]rune(padDisplayRight("", 0))) + displayWidthOf(line[:idx])
	}
	if w0, w1, w2 := colOffset(lines[0], "指纹"), colOffset(lines[1], "464EED"), colOffset(lines[2], "112233"); w0 != w1 || w1 != w2 {
		t.Fatalf("fingerprint column misaligned: header=%d row1=%d row2=%d\n%s", w0, w1, w2, out)
	}
	lastColOffset := func(line, needle string) int {
		idx := strings.LastIndex(line, needle)
		if idx < 0 {
			t.Fatalf("needle %q not found in line %q", needle, line)
		}
		return displayWidthOf(line[:idx])
	}
	if w0, w1, w2 := lastColOffset(lines[0], "终端"), lastColOffset(lines[1], "允许"), lastColOffset(lines[2], "禁止"); w0 != w1 || w1 != w2 {
		t.Fatalf("last column misaligned: header=%d row1=%d row2=%d\n%s", w0, w1, w2, out)
	}
}

func displayWidthOf(s string) int {
	return len(padDisplayRight("", 0)) + func() int {
		// Reuse padDisplayRight by measuring padding needed against target 200.
		padded := padDisplayRight(s, 200)
		return 200 - (len(padded) - len(s))
	}()
}

func TestBuildDisplayRelayRowsHidesFreeP2PAddresses(t *testing.T) {
	entries := []tunnel.RelayServerEntry{
		{Name: "LDQ免费P2P节点-1", Addr: "p2p-1.ldqio.com:34880", Token: "secret1", PresetKey: "free-1", P2POnly: true},
		{Name: "LDQ免费P2P节点-3", Addr: "p2p-3.ldqio.com:34880", Token: "secret2", PresetKey: "free-3", P2POnly: true},
		{Name: "我的自建中继", Addr: "203.0.113.10:34880", Token: "my-secret", P2POnly: false},
	}
	rows := buildDisplayRelayRows(entries, "p2p-1.ldqio.com:34880,p2p-3.ldqio.com:34880,203.0.113.10:34880")
	if len(rows) != 2 {
		t.Fatalf("expected 2 merged rows (1 free group + 1 custom), got %+v", rows)
	}
	if !rows[0].IsFreeGroup || rows[0].Addr != "" || rows[0].Name != "LDQ免费P2P节点" {
		t.Fatalf("unexpected free group row: %+v", rows[0])
	}
	if summary := formatDisplayRelaySummaryLine(rows[0]); strings.Contains(summary, "ldqio.com") || strings.Contains(summary, "34880") {
		t.Fatalf("free P2P summary leaked domain/port: %q", summary)
	}
	if rows[1].IsFreeGroup || rows[1].Addr != "203.0.113.10:34880" {
		t.Fatalf("unexpected custom row: %+v", rows[1])
	}

	redacted := redactServiceConfigForDisplay(tunnel.ServiceConfig{
		ServerAddr:   "p2p-1.ldqio.com:34880,p2p-3.ldqio.com:34880",
		RelayServers: entries[:2],
		Token:        "room-secret",
		ServerToken:  "srv-secret",
	})
	if redacted.ServerAddr != "" || redacted.Token != "" || redacted.ServerToken != "" {
		t.Fatalf("expected free-only config to hide ServerAddr/tokens, got %+v", redacted)
	}
	if len(redacted.RelayServers) != 1 || redacted.RelayServers[0].Addr != "" || redacted.RelayServers[0].Token != "" {
		t.Fatalf("expected redacted free relay entry without addr/token, got %+v", redacted.RelayServers)
	}
}

