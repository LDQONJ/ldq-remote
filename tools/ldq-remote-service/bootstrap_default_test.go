package tunnel

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type stubControlPipeHandler struct {
	resp PipeResponse
}

func (s stubControlPipeHandler) HandleControlPipeRequest(_ PipeRequest) PipeResponse {
	return s.resp
}

func TestGenerateRandomTokenFormatAndUniqueness(t *testing.T) {
	t1 := GenerateRandomToken()
	t2 := GenerateRandomToken()
	if len(t1) != 32 || len(t2) != 32 {
		t.Fatalf("expected 32-char hex tokens, got %q (%d), %q (%d)", t1, len(t1), t2, len(t2))
	}
	if t1 == t2 {
		t.Fatalf("expected consecutive random tokens to differ, both were %q", t1)
	}
	if strings.ToLower(t1) != t1 {
		t.Fatalf("expected lowercase hex token, got %q", t1)
	}
}

func TestParseAndFetchFreeP2PNodesAndRelayMetadataPreserved(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"schemaVersion": 1,
			"updatedAt": "2026-12-09T00:00:00Z",
			"nodes": [
				{
					"presetKey": "free-p2p-sg",
					"name": "LDQ 免费 P2P 节点",
					"addr": "p2p.example.org",
					"token": "relay-secret",
					"p2pOnly": true,
					"enabled": true
				},
				{
					"presetKey": "free-p2p-disabled",
					"name": "下线节点",
					"addr": "off.example.org",
					"enabled": false
				}
			]
		}`))
	}))
	defer srv.Close()

	nodes, updatedAt, err := FetchFreeP2PNodesManifest(context.Background(), srv.URL, srv.Client(), "")
	if err != nil {
		t.Fatalf("FetchFreeP2PNodesManifest failed: %v", err)
	}
	if updatedAt != "2026-12-09T00:00:00Z" {
		t.Fatalf("unexpected updatedAt: %q", updatedAt)
	}
	if len(nodes) != 1 || nodes[0].PresetKey != "free-p2p-sg" || !nodes[0].P2POnly || nodes[0].Name != "LDQ 免费 P2P 节点" {
		t.Fatalf("unexpected parsed nodes: %+v", nodes)
	}

	entries := FreeP2PNodesToRelayServerEntries(nodes)
	if len(entries) != 1 {
		t.Fatalf("expected 1 normalized relay entry, got %d", len(entries))
	}
	if entries[0].Addr != "p2p.example.org:34880" || entries[0].PresetKey != "free-p2p-sg" || !entries[0].P2POnly || entries[0].Token != "relay-secret" {
		t.Fatalf("NormalizeRelayServerEntries dropped fields: %+v", entries[0])
	}

	redactedHandler := NewRedactedStatusPipeHandler(stubControlPipeHandler{
		resp: PipeResponse{
			OK: true,
			Status: &PipeStatusReply{
				Config: ServiceConfig{
					Token:        "host-secret",
					ServerToken:  "relay-secret",
					RelayServers: entries,
				},
			},
		},
	})
	resp := redactedHandler.HandleControlPipeRequest(PipeRequest{Action: PipeActionGetStatus})
	if !resp.OK || resp.Status == nil || len(resp.Status.Config.RelayServers) != 1 {
		t.Fatalf("unexpected redacted pipe response: %+v", resp)
	}
	red := resp.Status.Config.RelayServers[0]
	if red.Token != "" || !red.TokenConfigured || red.PresetKey != "free-p2p-sg" || !red.P2POnly {
		t.Fatalf("redaction did not preserve metadata properly: %+v", red)
	}
}

func TestBootstrapDefaultServiceFreshInstallIdempotencyAndPreserve(t *testing.T) {
	t.Run("fresh install generates token fetches nodes and starts service", func(t *testing.T) {
		tmpDir := t.TempDir()
		var capturedOpts *ServiceInstallOptions
		deps := bootstrapDefaultDeps{
			goos: "windows",
			queryStatus: func() (ServiceStatusInfo, error) {
				return ServiceStatusInfo{Installed: false}, nil
			},
			resolveStateDir: func(explicit string) (string, error) {
				if explicit != "" {
					return explicit, nil
				}
				return tmpDir, nil
			},
			loadConfig: LoadServiceConfig,
			fetchFreeNodes: func(_ context.Context, _ string) ([]NormalizedFreeP2PNode, string, error) {
				return []NormalizedFreeP2PNode{
					{
						PresetKey: "free-p2p-1",
						Name:      "LDQ 免费 P2P",
						Addr:      "free1.ldq.test:34880",
						AddrKey:   "free1.ldq.test:34880",
						P2POnly:   true,
					},
				}, "", nil
			},
			genToken: func() string { return "0123456789abcdef0123456789abcdef" },
			installService: func(opts ServiceInstallOptions) (ServiceStatusInfo, error) {
				copyOpts := opts
				capturedOpts = &copyOpts
				return ServiceStatusInfo{Installed: true, Name: ServiceName, State: "Running"}, nil
			},
		}

		res, err := bootstrapDefaultServiceWithDeps(context.Background(), BootstrapDefaultOptions{
			StartNow: true,
			Timeout:  2 * time.Second,
		}, deps)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.SkippedAlreadyInstalled || !res.Installed || !res.GeneratedToken || res.AddedFreeP2PNodes != 1 {
			t.Fatalf("unexpected result: %+v", res)
		}
		if capturedOpts == nil || !capturedOpts.StartNow || capturedOpts.Token != "0123456789abcdef0123456789abcdef" {
			t.Fatalf("unexpected captured install options: %+v", capturedOpts)
		}
		if capturedOpts.ServerAddr != "free1.ldq.test:34880" || len(capturedOpts.RelayServers) != 1 ||
			capturedOpts.RelayServers[0].PresetKey != "free-p2p-1" || !capturedOpts.RelayServers[0].P2POnly {
			t.Fatalf("unexpected relay options: %+v", capturedOpts.RelayServers)
		}
	})

	t.Run("skips when service already installed", func(t *testing.T) {
		installCalled := false
		fetchCalled := false
		deps := bootstrapDefaultDeps{
			goos: "darwin",
			queryStatus: func() (ServiceStatusInfo, error) {
				return ServiceStatusInfo{Installed: true, Name: LaunchdAgentLabel, State: "Running"}, nil
			},
			resolveStateDir: ResolveServiceStateDir,
			loadConfig:      LoadServiceConfig,
			fetchFreeNodes: func(_ context.Context, _ string) ([]NormalizedFreeP2PNode, string, error) {
				fetchCalled = true
				return nil, "", nil
			},
			genToken: GenerateRandomToken,
			installService: func(_ ServiceInstallOptions) (ServiceStatusInfo, error) {
				installCalled = true
				return ServiceStatusInfo{}, nil
			},
		}
		res, err := bootstrapDefaultServiceWithDeps(context.Background(), BootstrapDefaultOptions{StartNow: true}, deps)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !res.SkippedAlreadyInstalled || res.Installed || installCalled || fetchCalled {
			t.Fatalf("expected clean skip when installed, got res=%+v install=%v fetch=%v", res, installCalled, fetchCalled)
		}
	})

	t.Run("preserves existing config token custom relays and allowClients", func(t *testing.T) {
		tmpDir := t.TempDir()
		customFP := strings.Repeat("AB", 32)
		existing := ServiceConfig{
			StateDir:   tmpDir,
			Room:       "my-existing-room",
			Token:      "existing-secret-token",
			ServerAddr: "custom.relay.net:34880",
			RelayServers: []RelayServerEntry{
				{Name: "自建节点", Addr: "custom.relay.net:34880", Token: "srv-tok"},
			},
			AllowClients: []string{customFP},
			StrictMTLS:   true,
			UseUPnP:      true,
		}
		if err := SaveServiceConfigAtomic(ServiceConfigPath(tmpDir), existing); err != nil {
			t.Fatalf("SaveServiceConfigAtomic: %v", err)
		}

		fetchCalled := false
		var captured *ServiceInstallOptions
		deps := bootstrapDefaultDeps{
			goos:            "windows",
			queryStatus:     func() (ServiceStatusInfo, error) { return ServiceStatusInfo{Installed: false}, nil },
			resolveStateDir: func(string) (string, error) { return tmpDir, nil },
			loadConfig:      LoadServiceConfig,
			fetchFreeNodes: func(_ context.Context, _ string) ([]NormalizedFreeP2PNode, string, error) {
				fetchCalled = true
				return nil, "", nil
			},
			genToken: func() string { return "should-not-overwrite" },
			installService: func(opts ServiceInstallOptions) (ServiceStatusInfo, error) {
				c := opts
				captured = &c
				return ServiceStatusInfo{Installed: true, Name: ServiceName, State: "Running"}, nil
			},
		}

		res, err := bootstrapDefaultServiceWithDeps(context.Background(), BootstrapDefaultOptions{StartNow: true}, deps)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if fetchCalled || res.GeneratedToken || res.AddedFreeP2PNodes != 0 {
			t.Fatalf("expected existing config preserved without overwrite, got res=%+v fetch=%v", res, fetchCalled)
		}
		if captured == nil || captured.Token != "existing-secret-token" || captured.Room != "my-existing-room" ||
			captured.ServerAddr != "custom.relay.net:34880" || len(captured.AllowClients) != 1 || captured.AllowClients[0] != customFP {
			t.Fatalf("unexpected preserved install opts: %+v", captured)
		}
	})

	t.Run("existing config missing only token gets random token backfilled while keeping custom relay", func(t *testing.T) {
		tmpDir := t.TempDir()
		existing := ServiceConfig{
			StateDir:   tmpDir,
			Room:       "no-tok-room",
			ServerAddr: "custom.relay.net:34880",
			RelayServers: []RelayServerEntry{
				{Name: "自建节点", Addr: "custom.relay.net:34880"},
			},
		}
		if err := SaveServiceConfigAtomic(ServiceConfigPath(tmpDir), existing); err != nil {
			t.Fatalf("SaveServiceConfigAtomic: %v", err)
		}

		var captured *ServiceInstallOptions
		deps := bootstrapDefaultDeps{
			goos:            "windows",
			queryStatus:     func() (ServiceStatusInfo, error) { return ServiceStatusInfo{Installed: false}, nil },
			resolveStateDir: func(string) (string, error) { return tmpDir, nil },
			loadConfig:      LoadServiceConfig,
			fetchFreeNodes: func(_ context.Context, _ string) ([]NormalizedFreeP2PNode, string, error) {
				return nil, "", errors.New("should not fetch when ServerAddr already set")
			},
			genToken: func() string { return "backfilled-token-1234567890abcdef" },
			installService: func(opts ServiceInstallOptions) (ServiceStatusInfo, error) {
				c := opts
				captured = &c
				return ServiceStatusInfo{Installed: true, Name: ServiceName, State: "Running"}, nil
			},
		}

		res, err := bootstrapDefaultServiceWithDeps(context.Background(), BootstrapDefaultOptions{StartNow: true}, deps)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !res.GeneratedToken || res.AddedFreeP2PNodes != 0 {
			t.Fatalf("expected token backfill only, got %+v", res)
		}
		if captured == nil || captured.Token != "backfilled-token-1234567890abcdef" || captured.ServerAddr != "custom.relay.net:34880" {
			t.Fatalf("unexpected captured opts: %+v", captured)
		}
	})

	t.Run("darwin migrates existing user LaunchAgent config when upgrading to root LaunchDaemon", func(t *testing.T) {
		sysDir := filepath.Join(t.TempDir(), "sys")
		userHome := t.TempDir()
		userStateDir := filepath.Join(userHome, "Library", "Application Support", "ldq-remote")
		existing := ServiceConfig{
			StateDir:   userStateDir,
			Room:       "mac-user-room",
			Token:      "mac-user-secret",
			ServerAddr: "user.relay.test:34880",
		}
		if err := SaveServiceConfigAtomic(ServiceConfigPath(userStateDir), existing); err != nil {
			t.Fatalf("SaveServiceConfigAtomic: %v", err)
		}

		var captured *ServiceInstallOptions
		deps := bootstrapDefaultDeps{
			goos:            "darwin",
			queryStatus:     func() (ServiceStatusInfo, error) { return ServiceStatusInfo{Installed: false}, nil },
			resolveStateDir: func(string) (string, error) { return sysDir, nil },
			loadConfig:      LoadServiceConfig,
			lookupUserHome:  func(u string) string { return userHome },
			fetchFreeNodes:  func(context.Context, string) ([]NormalizedFreeP2PNode, string, error) { return nil, "", errors.New("unexpected fetch") },
			genToken:        GenerateRandomToken,
			installService: func(opts ServiceInstallOptions) (ServiceStatusInfo, error) {
				c := opts
				captured = &c
				return ServiceStatusInfo{Installed: true, Name: LaunchdAgentLabel, State: "Running"}, nil
			},
		}

		res, err := bootstrapDefaultServiceWithDeps(context.Background(), BootstrapDefaultOptions{
			StartNow:         true,
			DefaultLoginUser: "mac",
			DarwinAppExeDir:  "/Applications/LDQ远程.app/Contents/MacOS",
		}, deps)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !res.Installed || captured == nil || captured.Token != "mac-user-secret" ||
			captured.SourceUserStateDir != userStateDir || captured.DefaultLoginUser != "mac" {
			t.Fatalf("unexpected macOS migration opts: res=%+v captured=%+v", res, captured)
		}
	})

	t.Run("offline fetch failure returns error without calling installService", func(t *testing.T) {
		tmpDir := t.TempDir()
		installCalled := false
		deps := bootstrapDefaultDeps{
			goos:            "darwin",
			queryStatus:     func() (ServiceStatusInfo, error) { return ServiceStatusInfo{Installed: false}, nil },
			resolveStateDir: func(string) (string, error) { return tmpDir, nil },
			loadConfig:      LoadServiceConfig,
			fetchFreeNodes: func(context.Context, string) ([]NormalizedFreeP2PNode, string, error) {
				return nil, "", errors.New("network unreachable")
			},
			genToken: GenerateRandomToken,
			installService: func(ServiceInstallOptions) (ServiceStatusInfo, error) {
				installCalled = true
				return ServiceStatusInfo{}, nil
			},
		}

		_, err := bootstrapDefaultServiceWithDeps(context.Background(), BootstrapDefaultOptions{StartNow: true}, deps)
		if err == nil || !strings.Contains(err.Error(), "network unreachable") {
			t.Fatalf("expected network error, got %v", err)
		}
		if installCalled {
			t.Fatalf("installService must not be called when node fetch fails")
		}
	})
}
