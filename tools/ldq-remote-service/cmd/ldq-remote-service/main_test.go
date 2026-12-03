package main

import "testing"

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
