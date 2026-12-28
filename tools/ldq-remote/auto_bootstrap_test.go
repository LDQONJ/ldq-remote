package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	tunnel "com.ldq/ldq-tunnel"
)

func TestDesktopPlatformServiceMessages(t *testing.T) {
	if got := serviceBinaryNameForOS("windows"); got != "ldq-remote-service.exe" {
		t.Fatalf("unexpected windows binary name: %q", got)
	}
	if got := serviceBinaryNameForOS("darwin"); got != "ldq-remote-service" {
		t.Fatalf("unexpected darwin binary name: %q", got)
	}
	if got := serviceBinaryNameForOS("linux"); got != "ldq-remote-service" {
		t.Fatalf("unexpected linux binary name: %q", got)
	}

	winErr := missingServiceBinaryError("windows", "amd64").Error()
	if !strings.Contains(winErr, "ldq-remote-service.exe") || !strings.Contains(winErr, "windows-amd64") {
		t.Fatalf("unexpected windows missing binary error: %q", winErr)
	}
	macErr := missingServiceBinaryError("darwin", "arm64").Error()
	if strings.Contains(macErr, ".exe") || !strings.Contains(macErr, "Contents/MacOS/ldq-remote-service") {
		t.Fatalf("unexpected darwin missing binary error: %q", macErr)
	}
	linuxErr := missingServiceBinaryError("linux", "amd64").Error()
	if strings.Contains(linuxErr, ".exe") || strings.Contains(linuxErr, "Windows") {
		t.Fatalf("unexpected linux missing binary error: %q", linuxErr)
	}

	if got := serviceApplySuccessMessage("windows"); !strings.Contains(got, "LdqRemoteService") {
		t.Fatalf("unexpected windows apply message: %q", got)
	}
	if got := serviceApplySuccessMessage("darwin"); got != "已更新并启动 macOS 后台服务" {
		t.Fatalf("unexpected darwin apply message: %q", got)
	}
	if got := serviceApplySuccessMessage("linux"); got != "已更新并启动 Linux 后台服务" {
		t.Fatalf("unexpected linux apply message: %q", got)
	}
}

func TestEnsureRelayPoolBootstrappedPreservesPresetMetadataAcrossSync(t *testing.T) {
	tmpDir := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"schemaVersion": 1,
			"updatedAt": "2026-12-09T00:00:00Z",
			"nodes": [
				{
					"presetKey": "ldq-free-p2p-main",
					"name": "LDQ 免费 P2P 节点",
					"addr": "p2p.ldq.test:34880",
					"token": "",
					"p2pOnly": true,
					"enabled": true
				}
			]
		}`))
	}))
	defer srv.Close()

	app := NewApp()
	app.stateDirOverride = tmpDir
	app.freeP2PNodesURL = srv.URL
	app.updateHTTPClient = srv.Client()

	svcCfg := tunnel.ServiceConfig{
		ServerAddr: "p2p.ldq.test:34880",
		RelayServers: []tunnel.RelayServerEntry{
			{
				Name:      "LDQ 免费 P2P 节点",
				Addr:      "p2p.ldq.test:34880",
				PresetKey: "ldq-free-p2p-main",
				P2POnly:   true,
			},
		},
	}

	poolSt, err := app.ensureRelayPoolBootstrapped(&svcCfg, true)
	if err != nil {
		t.Fatalf("ensureRelayPoolBootstrapped failed: %v", err)
	}
	if len(poolSt.Entries) != 1 || poolSt.Entries[0].PresetKey != "ldq-free-p2p-main" || !poolSt.Entries[0].P2POnly {
		t.Fatalf("expected preset metadata preserved on bootstrap, got %+v", poolSt.Entries)
	}
	if !poolSt.AutoBootstrapDone || poolSt.HostSyncPending {
		t.Fatalf("expected AutoBootstrapDone=true and HostSyncPending=false, got %+v", poolSt)
	}

	res, err := app.SyncFreeP2PNodes()
	if err != nil {
		t.Fatalf("SyncFreeP2PNodes failed: %v", err)
	}
	if res.Added != 0 || res.Updated != 0 || res.Unchanged != 1 || res.HostSyncPending {
		t.Fatalf("expected subsequent free P2P sync to be no-op without spurious HostSyncPending, got %+v", res)
	}
}

func TestRunAutoBootstrapFreshHostDarwinUserAgentAndIdempotency(t *testing.T) {
	tmpDir := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"schemaVersion": 1,
			"nodes": [{
				"presetKey": "free-1",
				"name": "免费 P2P 主节点",
				"addr": "p2p.ldq.test:34880",
				"p2pOnly": true,
				"enabled": true
			}]
		}`))
	}))
	defer srv.Close()

	app := NewApp()
	app.stateDirOverride = tmpDir
	app.freeP2PNodesURL = srv.URL
	app.updateHTTPClient = srv.Client()

	var installCount atomic.Int32
	var capturedCfg tunnel.ServiceConfig
	hooks := autoBootstrapHooks{
		goos:                   "darwin",
		queryStatus:            func() (tunnel.ServiceStatusInfo, error) { return tunnel.ServiceStatusInfo{Installed: false}, nil },
		resolveInstalledConfig: func(_ tunnel.ServiceStatusInfo) tunnel.ServiceConfig { return tunnel.ServiceConfig{StateDir: tmpDir} },
		defaultStateDir:        func() string { return tmpDir },
		findServiceExe:         func() string { return "/Applications/LDQ远程.app/Contents/MacOS/ldq-remote-service" },
		isElevated:             func() bool { return false },
		currentUserShortName:   func() string { return "macuser" },
		currentExecutableDir:   func() string { return "/Applications/LDQ远程.app/Contents/MacOS" },
		syncFreeP2PNodes:       app.SyncFreeP2PNodes,
		installDarwinUserAgent: func(cfg tunnel.ServiceConfig, _ string) error {
			installCount.Add(1)
			capturedCfg = cfg
			return nil
		},
	}

	app.runAutoBootstrapFreshHostWithHooks(hooks)

	if installCount.Load() != 1 {
		t.Fatalf("expected 1 silent LaunchAgent install on macOS non-root fresh start, got %d", installCount.Load())
	}
	if !capturedCfg.UserAgentOnly || capturedCfg.DefaultLoginUser != "macuser" ||
		capturedCfg.ServerAddr != "p2p.ldq.test:34880" || len(capturedCfg.Token) != 32 {
		t.Fatalf("unexpected captured darwin config: %+v", capturedCfg)
	}

	st, _, err := loadRelayPoolStateFromPath(app.relayPoolFilePath())
	if err != nil {
		t.Fatalf("loadRelayPoolStateFromPath failed: %v", err)
	}
	if !st.AutoBootstrapDone || st.HostSyncPending || len(st.HostRelayIDs) != 1 || len(st.DefaultPairIDs) != 1 {
		t.Fatalf("unexpected relay_pool state after darwin auto-bootstrap: %+v", st)
	}

	// Second call must be a complete no-op even if service query still reports not installed.
	app.runAutoBootstrapFreshHostWithHooks(hooks)
	if installCount.Load() != 1 {
		t.Fatalf("expected auto-bootstrap not to re-run once AutoBootstrapDone=true, got %d calls", installCount.Load())
	}
}

func TestRunAutoBootstrapSkipsExistingDataAndRetriesAfterOfflineFailure(t *testing.T) {
	t.Run("skips existing paired devices without overwriting", func(t *testing.T) {
		tmpDir := t.TempDir()
		app := NewApp()
		app.stateDirOverride = tmpDir
		err := saveRemoteProfilesAtomic(app.clientProfilesFilePath(), []RemoteHostProfile{
			{
				ID:           "existing-1",
				Name:         "已有设备",
				TunnelServer: "existing.relay.test:34880",
				TunnelRoom:   "existing-room",
				TunnelToken:  "existing-secret",
			},
		})
		if err != nil {
			t.Fatalf("saveRemoteProfilesAtomic: %v", err)
		}

		syncCalled := false
		app.runAutoBootstrapFreshHostWithHooks(autoBootstrapHooks{
			goos:                   "windows",
			queryStatus:            func() (tunnel.ServiceStatusInfo, error) { return tunnel.ServiceStatusInfo{Installed: false}, nil },
			resolveInstalledConfig: func(_ tunnel.ServiceStatusInfo) tunnel.ServiceConfig { return tunnel.ServiceConfig{StateDir: tmpDir} },
			defaultStateDir:        func() string { return tmpDir },
			findServiceExe:         func() string { return `C:\app\ldq-remote-service.exe` },
			isElevated:             func() bool { return false },
			syncFreeP2PNodes: func() (FreeP2PSyncResult, error) {
				syncCalled = true
				return FreeP2PSyncResult{}, nil
			},
		})
		if syncCalled {
			t.Fatalf("must not fetch/overwrite when remote_hosts.json already has profiles")
		}
		st, _, err := loadRelayPoolStateFromPath(app.relayPoolFilePath())
		if err != nil || !st.AutoBootstrapDone {
			t.Fatalf("expected AutoBootstrapDone marked true for existing user, got st=%+v err=%v", st, err)
		}
	})

	t.Run("offline failure leaves AutoBootstrapDone false so retry works once online", func(t *testing.T) {
		tmpDir := t.TempDir()
		var online atomic.Bool
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if !online.Load() {
				http.Error(w, "offline", http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"schemaVersion": 1,
				"nodes": [{
					"presetKey": "free-retry",
					"name": "免费 P2P",
					"addr": "retry.ldq.test:34880",
					"enabled": true
				}]
			}`))
		}))
		defer srv.Close()

		app := NewApp()
		app.stateDirOverride = tmpDir
		app.freeP2PNodesURL = srv.URL
		app.updateHTTPClient = srv.Client()

		var applyCalls atomic.Int32
		hooks := autoBootstrapHooks{
			goos:                   "windows",
			queryStatus:            func() (tunnel.ServiceStatusInfo, error) { return tunnel.ServiceStatusInfo{Installed: false}, nil },
			resolveInstalledConfig: func(_ tunnel.ServiceStatusInfo) tunnel.ServiceConfig { return tunnel.ServiceConfig{StateDir: tmpDir} },
			defaultStateDir:        func() string { return tmpDir },
			findServiceExe:         func() string { return `C:\app\ldq-remote-service.exe` },
			isElevated:             func() bool { return false },
			syncFreeP2PNodes:       app.SyncFreeP2PNodes,
			applyConfigWithPool: func(_ tunnel.ServiceConfig, _ []string) (ApplyResult, error) {
				applyCalls.Add(1)
				return ApplyResult{}, nil
			},
		}

		// Offline attempt fails quietly without setting AutoBootstrapDone.
		app.runAutoBootstrapFreshHostWithHooks(hooks)
		st, _, err := loadRelayPoolStateFromPath(app.relayPoolFilePath())
		if err != nil {
			t.Fatalf("loadRelayPoolStateFromPath: %v", err)
		}
		if st.AutoBootstrapDone || applyCalls.Load() != 0 {
			t.Fatalf("expected offline failure not to mark AutoBootstrapDone or apply, got st=%+v calls=%d", st, applyCalls.Load())
		}

		// Once online, next run completes setup.
		online.Store(true)
		app.runAutoBootstrapFreshHostWithHooks(hooks)
		st2, _, err := loadRelayPoolStateFromPath(app.relayPoolFilePath())
		if err != nil {
			t.Fatalf("loadRelayPoolStateFromPath(retry): %v", err)
		}
		if !st2.AutoBootstrapDone || applyCalls.Load() != 1 || len(st2.HostRelayIDs) != 1 {
			t.Fatalf("expected online retry to succeed, got st=%+v calls=%d", st2, applyCalls.Load())
		}
	})

	t.Run("windows dismissed UAC marks AutoBootstrapDone and keeps pending free nodes + draft config", func(t *testing.T) {
		tmpDir := t.TempDir()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"schemaVersion": 1,
				"nodes": [{
					"presetKey": "free-win",
					"name": "免费 P2P Windows",
					"addr": "winfree.ldq.test:34880",
					"enabled": true
				}]
			}`))
		}))
		defer srv.Close()

		app := NewApp()
		app.stateDirOverride = tmpDir
		app.freeP2PNodesURL = srv.URL
		app.updateHTTPClient = srv.Client()

		var applyCalls atomic.Int32
		hooks := autoBootstrapHooks{
			goos:                   "windows",
			queryStatus:            func() (tunnel.ServiceStatusInfo, error) { return tunnel.ServiceStatusInfo{Installed: false}, nil },
			resolveInstalledConfig: func(_ tunnel.ServiceStatusInfo) tunnel.ServiceConfig { return tunnel.ServiceConfig{StateDir: tmpDir} },
			defaultStateDir:        func() string { return tmpDir },
			findServiceExe:         func() string { return `C:\app\ldq-remote-service.exe` },
			isElevated:             func() bool { return false },
			syncFreeP2PNodes:       app.SyncFreeP2PNodes,
			applyConfigWithPool: func(_ tunnel.ServiceConfig, _ []string) (ApplyResult, error) {
				applyCalls.Add(1)
				return ApplyResult{}, os.ErrPermission
			},
		}

		app.runAutoBootstrapFreshHostWithHooks(hooks)
		st, _, err := loadRelayPoolStateFromPath(app.relayPoolFilePath())
		if err != nil {
			t.Fatalf("loadRelayPoolStateFromPath: %v", err)
		}
		if !st.AutoBootstrapDone || !st.HostSyncPending || len(st.HostRelayIDs) != 1 {
			t.Fatalf("expected AutoBootstrapDone=true and HostSyncPending=true after dismissed UAC, got %+v", st)
		}
		draftCfg, loadErr := tunnel.LoadServiceConfig(tunnel.ServiceConfigPath(tmpDir))
		if loadErr != nil || len(draftCfg.Token) != 32 || draftCfg.ServerAddr != "winfree.ldq.test:34880" {
			t.Fatalf("expected draft service_config.json saved locally, got cfg=%+v err=%v", draftCfg, loadErr)
		}

		// Subsequent startup must not re-prompt UAC again.
		app.runAutoBootstrapFreshHostWithHooks(hooks)
		if applyCalls.Load() != 1 {
			t.Fatalf("expected UAC prompt not to repeat on subsequent launches, got %d calls", applyCalls.Load())
		}
	})
}

func TestAutoInstallAndStartServiceFillsTokenAndFreeNodesWhenUninstalled(t *testing.T) {
	tmpDir := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"schemaVersion": 1,
			"nodes": [{
				"presetKey": "free-start",
				"name": "默认免费 P2P",
				"addr": "start.ldq.test:34880",
				"p2pOnly": true,
				"enabled": true
			}]
		}`))
	}))
	defer srv.Close()

	app := NewApp()
	app.stateDirOverride = tmpDir
	app.freeP2PNodesURL = srv.URL
	app.updateHTTPClient = srv.Client()

	var appliedCfg tunnel.ServiceConfig
	var appliedIDs []string
	hooks := autoBootstrapHooks{
		goos:                   "darwin",
		queryStatus:            func() (tunnel.ServiceStatusInfo, error) { return tunnel.ServiceStatusInfo{Installed: false}, nil },
		resolveInstalledConfig: func(_ tunnel.ServiceStatusInfo) tunnel.ServiceConfig { return tunnel.ServiceConfig{StateDir: tmpDir} },
		defaultStateDir:        func() string { return tmpDir },
		findServiceExe:         func() string { return "/Applications/LDQ远程.app/Contents/MacOS/ldq-remote-service" },
		syncFreeP2PNodes:       app.SyncFreeP2PNodes,
		applyConfigWithPool: func(cfg tunnel.ServiceConfig, hostIDs []string) (ApplyResult, error) {
			appliedCfg = cfg
			appliedIDs = append([]string(nil), hostIDs...)
			return ApplyResult{
				Method: "service_install",
				Snapshot: DashboardSnapshot{
					ServiceInstalled: true,
					ServiceRunning:   true,
					Config:           cfg,
				},
			}, nil
		},
	}

	snap, err := app.autoInstallAndStartServiceWithHooks(hooks)
	if err != nil {
		t.Fatalf("autoInstallAndStartServiceWithHooks failed: %v", err)
	}
	if !snap.ServiceInstalled || !snap.ServiceRunning {
		t.Fatalf("expected snapshot running after auto-install, got %+v", snap)
	}
	if len(appliedCfg.Token) != 32 || appliedCfg.ServerAddr != "start.ldq.test:34880" || len(appliedIDs) != 1 {
		t.Fatalf("unexpected applied config=%+v ids=%+v", appliedCfg, appliedIDs)
	}
}

func TestRunAutoBootstrapFreshHostLinuxFallbackToUserService(t *testing.T) {
	tmpDir := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"schemaVersion": 1,
			"nodes": [{
				"presetKey": "free-linux",
				"name": "免费 P2P Linux",
				"addr": "linuxfree.ldq.test:34880",
				"p2pOnly": true,
				"enabled": true
			}]
		}`))
	}))
	defer srv.Close()

	app := NewApp()
	app.stateDirOverride = tmpDir
	app.freeP2PNodesURL = srv.URL
	app.updateHTTPClient = srv.Client()

	var sysAttempts atomic.Int32
	var userFallbacks atomic.Int32
	var capturedSysCfg tunnel.ServiceConfig
	var capturedUserCfg tunnel.ServiceConfig

	hooks := autoBootstrapHooks{
		goos:                   "linux",
		queryStatus:            func() (tunnel.ServiceStatusInfo, error) { return tunnel.ServiceStatusInfo{Installed: false}, nil },
		resolveInstalledConfig: func(_ tunnel.ServiceStatusInfo) tunnel.ServiceConfig { return tunnel.ServiceConfig{StateDir: tmpDir} },
		defaultStateDir:        func() string { return tmpDir },
		findServiceExe:         func() string { return "/opt/ldq-remote/ldq-remote-service" },
		isElevated:             func() bool { return false },
		currentUserShortName:   func() string { return "ldq" },
		syncFreeP2PNodes:       app.SyncFreeP2PNodes,
		applyConfigWithPool: func(cfg tunnel.ServiceConfig, _ []string) (ApplyResult, error) {
			sysAttempts.Add(1)
			capturedSysCfg = cfg
			return ApplyResult{}, os.ErrPermission
		},
		installLinuxUserService: func(cfg tunnel.ServiceConfig, _ string) error {
			userFallbacks.Add(1)
			capturedUserCfg = cfg
			return nil
		},
	}

	app.runAutoBootstrapFreshHostWithHooks(hooks)

	if sysAttempts.Load() != 1 || userFallbacks.Load() != 1 {
		t.Fatalf("expected 1 system attempt + 1 user-service fallback, got sys=%d user=%d",
			sysAttempts.Load(), userFallbacks.Load())
	}
	if capturedSysCfg.DefaultLoginUser != "ldq" || capturedSysCfg.UserAgentOnly {
		t.Fatalf("unexpected system bootstrap cfg: %+v", capturedSysCfg)
	}
	if !capturedUserCfg.UserAgentOnly || capturedUserCfg.DefaultLoginUser != "ldq" ||
		capturedUserCfg.ServerAddr != "linuxfree.ldq.test:34880" {
		t.Fatalf("unexpected user fallback cfg: %+v", capturedUserCfg)
	}
	st, _, err := loadRelayPoolStateFromPath(app.relayPoolFilePath())
	if err != nil {
		t.Fatalf("loadRelayPoolStateFromPath: %v", err)
	}
	if !st.AutoBootstrapDone || st.HostSyncPending {
		t.Fatalf("expected AutoBootstrapDone=true and HostSyncPending=false after user fallback, got %+v", st)
	}
}
