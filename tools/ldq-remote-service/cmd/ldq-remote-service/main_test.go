package main

import (
	"strings"
	"testing"

	tunnel "com.ldq/ldq-tunnel"
)

func TestParseServerConfigDefaultsAndEnvAndCLIOverrides(t *testing.T) {
	// 1. Defaults when no env or CLI flags are set.
	cfgDef, autoTok := parseServerConfig([]string{"-allow-insecure-open"}, func(string) string { return "" })
	if autoTok {
		t.Fatalf("expected autoTok=false with -allow-insecure-open")
	}
	if cfgDef.MaxRooms != 1024 || cfgDef.MaxReplayEntries != 65536 || cfgDef.MaxReplayPerScope != 2048 || cfgDef.UDPBufferKB != 7168 || cfgDef.DisableRelay || cfgDef.ProbeListenAddr != "" {
		t.Fatalf("unexpected defaults: %+v", cfgDef)
	}

	// 2. Environment variables take effect when CLI flags are omitted.
	envMap := map[string]string{
		"LDQ_PROBE_LISTEN":         ":35881",
		"LDQ_MAX_ROOMS":            "8192",
		"LDQ_MAX_REPLAY_CACHE":     "524288",
		"LDQ_MAX_REPLAY_PER_SCOPE": "16384",
		"LDQ_UDP_BUFFER_KB":        "4096",
		"LDQ_P2P_ONLY":             "1",
	}
	cfgEnv, _ := parseServerConfig([]string{"-token", "env-tok"}, func(k string) string { return envMap[k] })
	if cfgEnv.MaxRooms != 8192 || cfgEnv.MaxReplayEntries != 524288 || cfgEnv.MaxReplayPerScope != 16384 || cfgEnv.UDPBufferKB != 4096 || !cfgEnv.DisableRelay || cfgEnv.ProbeListenAddr != ":35881" {
		t.Fatalf("unexpected env config: %+v", cfgEnv)
	}

	// 3. Explicit CLI flags override environment variables.
	cfgCLI, _ := parseServerConfig([]string{
		"-token", "cli-tok",
		"-probe-listen", "off",
		"-max-rooms", "16384",
		"-max-replay-cache", "1048576",
		"-max-replay-per-scope", "32768",
		"-udp-buffer-kb", "-1",
		"-p2p-only=false",
	}, func(k string) string { return envMap[k] })
	if cfgCLI.MaxRooms != 16384 || cfgCLI.MaxReplayEntries != 1048576 || cfgCLI.MaxReplayPerScope != 32768 || cfgCLI.UDPBufferKB != -1 || cfgCLI.DisableRelay || cfgCLI.ProbeListenAddr != "off" {
		t.Fatalf("unexpected CLI override config: %+v", cfgCLI)
	}

	// 4. Non-positive capacity limits safely fall back to bounded defaults.
	cfgSafe, _ := parseServerConfig([]string{
		"-token", "safe-tok",
		"-max-rooms", "0",
		"-max-replay-cache", "-10",
		"-max-replay-per-scope", "-1",
	}, func(string) string { return "" })
	if cfgSafe.MaxRooms != 1024 || cfgSafe.MaxReplayEntries != 65536 || cfgSafe.MaxReplayPerScope != 2048 {
		t.Fatalf("expected safe positive defaults on non-positive flags, got %+v", cfgSafe)
	}
}

func TestPlatformServiceWordingForOS(t *testing.T) {
	if got := serviceLabelForOS("windows"); got != "Windows 服务" {
		t.Fatalf("unexpected windows label: %q", got)
	}
	if got := serviceLabelForOS("darwin"); got != "macOS 后台服务" {
		t.Fatalf("unexpected darwin label: %q", got)
	}
	if got := serviceLabelForOS("linux"); got != "Linux 后台服务" {
		t.Fatalf("unexpected linux label: %q", got)
	}

	if got := serviceIdentifierForOS("darwin"); got != tunnel.LaunchdAgentLabel {
		t.Fatalf("unexpected darwin identifier: %q", got)
	}
	if got := serviceIdentifierForOS("linux"); got != tunnel.LinuxSystemdUnitName {
		t.Fatalf("unexpected linux identifier: %q", got)
	}
	if got := serviceIdentifierForOS("windows"); got != tunnel.ServiceName {
		t.Fatalf("unexpected windows identifier: %q", got)
	}

	if got := formatServiceActionMessage("启动", "失败", "darwin"); got != "启动 macOS 后台服务失败" {
		t.Fatalf("unexpected darwin error prefix: %q", got)
	}
	if got := formatServiceActionMessage("启动", "失败", "windows"); got != "启动 Windows 服务失败" {
		t.Fatalf("unexpected windows error prefix: %q", got)
	}
	if got := formatServiceActionMessage("启动", "失败", "linux"); got != "启动 Linux 后台服务失败" {
		t.Fatalf("unexpected linux error prefix: %q", got)
	}

	darwinSvcUsage := formatServiceUsageForOS("darwin")
	if strings.Contains(darwinSvcUsage, "Windows") || strings.Contains(darwinSvcUsage, ".exe") || !strings.Contains(darwinSvcUsage, "bootstrap-default") {
		t.Fatalf("darwin service usage must be macOS-specific and document bootstrap-default: %s", darwinSvcUsage)
	}
	winSvcUsage := formatServiceUsageForOS("windows")
	if !strings.Contains(winSvcUsage, "Windows") || !strings.Contains(winSvcUsage, "bootstrap-default") {
		t.Fatalf("windows service usage missing expected text: %s", winSvcUsage)
	}

	darwinMainUsage := formatMainUsageForOS("darwin")
	if strings.Contains(darwinMainUsage, "Windows ") || !strings.Contains(darwinMainUsage, "macOS ") {
		t.Fatalf("darwin main usage must be macOS-adapted: %s", darwinMainUsage)
	}
	linuxMainUsage := formatMainUsageForOS("linux")
	if strings.Contains(linuxMainUsage, "Windows") || strings.Contains(linuxMainUsage, "macOS") {
		t.Fatalf("linux main usage should be platform-neutral: %s", linuxMainUsage)
	}
}
