package tunnel

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestMergeFreeP2PIntoRelayEntries(t *testing.T) {
	enabled := []NormalizedFreeP2PNode{
		{PresetKey: "k1", Name: "LDQ免费P2P节点-1", Addr: "p2p-1-new.test", AddrKey: "p2p-1-new.test:34880", Token: "t1-new", P2POnly: true},
		{PresetKey: "k3", Name: "LDQ免费P2P节点-3", Addr: "p2p-3.test", AddrKey: "p2p-3.test:34880", Token: "t3", P2POnly: true},
	}

	// No free P2P nodes -> respect user choice, never inject.
	manualOnly := []RelayServerEntry{
		{Name: "自建广州", Addr: "gz.priv.test:34890", Token: "priv-tok"},
	}
	if next, changed := MergeFreeP2PIntoRelayEntries(manualOnly, enabled); changed || len(next) != 1 || next[0].Addr != "gz.priv.test:34890" {
		t.Fatalf("expected manual-only relays untouched, got changed=%v next=%+v", changed, next)
	}

	manualOnly[0].P2POnly = true
	if next, changed := MergeFreeP2PIntoRelayEntries(manualOnly, enabled); changed || !RelayServerEntriesEqual(next, manualOnly) {
		t.Fatalf("private P2P-only relay was replaced: %+v", next)
	}

	// Mixed list with legacy un-keyed free node + private relay -> preserve private relay, replace free nodes in place.
	mixed := []RelayServerEntry{
		{Name: "自建广州", Addr: "gz.priv.test:34890", Token: "priv-tok"},
		{Name: "ldq　免费 P2P 节点-1", Addr: "p2p-1-old.test:34880", Token: "t1-old", P2POnly: true},
		{Name: "自建（非 LDQ 免费 P2P）", Addr: "hk.priv.test:34880", Token: "hk-tok"},
		{Name: "LDQ免费P2P节点-2", Addr: "p2p-2.test:34880", Token: "t2-old", PresetKey: "k2", P2POnly: true},
	}
	next, changed := MergeFreeP2PIntoRelayEntries(mixed, enabled)
	if !changed {
		t.Fatalf("expected mixed relay list to report changed=true")
	}
	if len(next) != 4 {
		t.Fatalf("expected 4 relays after merge, got %d (%+v)", len(next), next)
	}
	if next[0].Addr != "gz.priv.test:34890" || next[0].Token != "priv-tok" {
		t.Fatalf("expected first private relay preserved, got %+v", next[0])
	}
	if next[1].PresetKey != "k1" || CanonicalRelayAddrKey(next[1].Addr, 34880) != "p2p-1-new.test:34880" || next[1].Token != "t1-new" {
		t.Fatalf("expected updated k1 free node at index 1, got %+v", next[1])
	}
	if next[2].PresetKey != "k3" || CanonicalRelayAddrKey(next[2].Addr, 34880) != "p2p-3.test:34880" || next[2].Token != "t3" {
		t.Fatalf("expected added k3 free node at index 2, got %+v", next[2])
	}
	if next[3].Addr != "hk.priv.test:34880" || next[3].Token != "hk-tok" {
		t.Fatalf("expected second private relay preserved, got %+v", next[3])
	}

	// Re-merging identical enabled nodes is a no-op.
	if _, changed2 := MergeFreeP2PIntoRelayEntries(next, enabled); changed2 {
		t.Fatalf("expected second identical merge to return changed=false")
	}

	// All free nodes disabled when user has only free nodes -> do not wipe out list.
	freeOnly := []RelayServerEntry{
		{Name: "LDQ免费P2P节点-1", Addr: "p2p-1.test:34880", Token: "t1", PresetKey: "k1", P2POnly: true},
	}
	if nextEmpty, ch := MergeFreeP2PIntoRelayEntries(freeOnly, nil); ch || len(nextEmpty) != 1 {
		t.Fatalf("expected refusing to clear last relay, got changed=%v next=%+v", ch, nextEmpty)
	}
}

func TestServiceConfigOnlyRelaysChanged(t *testing.T) {
	base := ServiceConfig{
		Room:       "room-a",
		Token:      "tok-a",
		StrictMTLS: true,
		ServerAddr: "a.test:34880",
		RelayServers: []RelayServerEntry{
			{Name: "A", Addr: "a.test:34880", Token: "s1"},
		},
	}
	relaysUpdated := base
	relaysUpdated.ServerAddr = "a.test:34880,b.test:34880"
	relaysUpdated.ServerToken = "s2"
	relaysUpdated.RelayServers = []RelayServerEntry{
		{Name: "A", Addr: "a.test:34880", Token: "s2"},
		{Name: "B", Addr: "b.test:34880", Token: "s2"},
	}
	if ServiceRuntimeConfigEqual(base, relaysUpdated) {
		t.Fatalf("expected ServiceRuntimeConfigEqual=false when relays differ")
	}
	if !ServiceConfigOnlyRelaysChanged(base, relaysUpdated) {
		t.Fatalf("expected ServiceConfigOnlyRelaysChanged=true when only relays differ")
	}

	roomUpdated := relaysUpdated
	roomUpdated.Room = "room-b"
	if ServiceConfigOnlyRelaysChanged(base, roomUpdated) {
		t.Fatalf("expected ServiceConfigOnlyRelaysChanged=false when room also differs")
	}
}

func TestRunServiceFreeP2PAutoSyncOnce(t *testing.T) {
	manifestJSON := `{
		"schemaVersion": 1,
		"updatedAt": "2026-12-23T01:00:00Z",
		"nodes": [
			{"presetKey": "k1", "name": "LDQ免费P2P节点-1", "addr": "p2p-1.test", "token": "t1", "p2pOnly": true, "enabled": true},
			{"presetKey": "k4", "name": "LDQ免费P2P节点-4", "addr": "p2p-4.test", "token": "t4", "p2pOnly": true, "enabled": true}
		]
	}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(manifestJSON))
	}))
	defer srv.Close()

	var applied []RelayServerEntry
	curCfg := ServiceConfig{
		Room:  "win-pc",
		Token: "room-tok",
		RelayServers: []RelayServerEntry{
			{Name: "自建", Addr: "priv.test:34880", Token: "pt", P2POnly: true},
			{Name: "LDQ免费P2P节点-1", Addr: "p2p-1.test:34880", Token: "t1", PresetKey: "k1", P2POnly: true},
		},
	}
	ran, appliedOk, err := runServiceFreeP2PAutoSyncOnce(context.Background(), ServiceFreeP2PSyncOptions{
		ManifestURL: srv.URL,
		HTTPClient:  srv.Client(),
		GetConfig:   func() (ServiceConfig, string) { return curCfg, "" },
		ApplyRelays: func(_ context.Context, next []RelayServerEntry, _ string) error {
			applied = append([]RelayServerEntry(nil), next...)
			return nil
		},
	})
	if err != nil || !ran || !appliedOk {
		t.Fatalf("expected sync apply success, got ran=%v applied=%v err=%v", ran, appliedOk, err)
	}
	if len(applied) != 3 || applied[0] != curCfg.RelayServers[0] || CanonicalRelayAddrKey(applied[2].Addr, 34880) != "p2p-4.test:34880" {
		t.Fatalf("unexpected applied relays: %+v", applied)
	}
}

func TestHostServiceUpdateRelayServersKeepsActiveSession(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	const (
		room      = "hot-swap-relay-room"
		roomToken = "hot-swap-room-token-123"
		srvToken1 = "hot-swap-srv-tok-1"
		srvToken2 = "hot-swap-srv-tok-2"
	)

	srv1, err := StartServer(ServerConfig{ListenAddr: "127.0.0.1:0", Token: srvToken1})
	if err != nil {
		t.Fatalf("StartServer 1: %v", err)
	}
	defer srv1.Close()
	go func() { _ = srv1.Run(ctx) }()

	srv2, err := StartServer(ServerConfig{ListenAddr: "127.0.0.1:0", Token: srvToken2})
	if err != nil {
		t.Fatalf("StartServer 2: %v", err)
	}
	defer srv2.Close()
	go func() { _ = srv2.Run(ctx) }()

	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen echo: %v", err)
	}
	defer echoLn.Close()
	go func() {
		for {
			c, aErr := echoLn.Accept()
			if aErr != nil {
				return
			}
			go func(nc net.Conn) {
				defer nc.Close()
				_, _ = io.Copy(nc, nc)
			}(c)
		}
	}()

	hostDir := t.TempDir()
	cliDir := t.TempDir()
	cliID, err := LoadOrCreateIdentity(filepath.Join(cliDir, "client_identity.json"), "hot-swap-cli")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}

	hostSvc, err := StartHost(HostConfig{
		ServerAddr: srv1.Addr().String(),
		RelayServers: []RelayServerEntry{
			{Name: "S1", Addr: srv1.Addr().String(), Token: srvToken1},
		},
		Room:         room,
		Token:        roomToken,
		ServerToken:  srvToken1,
		TargetAddr:   echoLn.Addr().String(),
		BindIP:       "127.0.0.1",
		StateDir:     hostDir,
		AllowClients: []string{cliID.Fingerprint},
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer hostSvc.Close()
	go func() { _ = hostSvc.Run(ctx) }()
	time.Sleep(150 * time.Millisecond)

	sess, err := StartClient(ctx, ClientConfig{
		ServerAddr:  srv1.Addr().String(),
		RelayServers: []RelayServerEntry{{Name: "S1", Addr: srv1.Addr().String(), Token: srvToken1}},
		Room:        room,
		Token:       roomToken,
		ServerToken: srvToken1,
		Mode:        ModeRelay,
		BindIP:      "127.0.0.1",
		IdentityDir: cliDir,
	})
	if err != nil {
		t.Fatalf("StartClient: %v", err)
	}
	defer sess.Close()

	tcpConn, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(sess.LocalPort()), 3*time.Second)
	if err != nil {
		t.Fatalf("dial local proxy: %v", err)
	}
	defer tcpConn.Close()
	_ = tcpConn.SetDeadline(time.Now().Add(5 * time.Second))

	beforeMsg := []byte("before-hot-swap")
	if _, err := tcpConn.Write(beforeMsg); err != nil {
		t.Fatalf("write before: %v", err)
	}
	buf := make([]byte, len(beforeMsg))
	if _, err := io.ReadFull(tcpConn, buf); err != nil || !bytes.Equal(buf, beforeMsg) {
		t.Fatalf("echo before failed: got=%q err=%v", buf, err)
	}

	// Hot-update host to keep srv1 AND add srv2.
	changed, err := hostSvc.UpdateRelayServers(ctx, []RelayServerEntry{
		{Name: "S1", Addr: srv1.Addr().String(), Token: srvToken1},
		{Name: "S2", Addr: srv2.Addr().String(), Token: srvToken2},
	})
	if err != nil || !changed {
		t.Fatalf("UpdateRelayServers failed: changed=%v err=%v", changed, err)
	}

	// Active TCP/QUIC session MUST stay alive without reconnect.
	afterMsg := []byte("after-hot-swap-ok")
	if _, err := tcpConn.Write(afterMsg); err != nil {
		t.Fatalf("write after hot swap: %v", err)
	}
	buf2 := make([]byte, len(afterMsg))
	if _, err := io.ReadFull(tcpConn, buf2); err != nil || !bytes.Equal(buf2, afterMsg) {
		t.Fatalf("echo after hot swap failed: got=%q err=%v", buf2, err)
	}

	// Newly added srv2 MUST see host registered.
	probeDir := t.TempDir()
	deadline := time.Now().Add(4 * time.Second)
	for {
		res := ProbeRemoteHosts(ctx, []HostProbeTarget{{
			ProfileID:     "probe-hot-swap",
			TransportMode: "P2P_FIRST",
			ServerAddr:    srv2.Addr().String(),
			RelayServers:  []RelayServerEntry{{Name: "S2", Addr: srv2.Addr().String(), Token: srvToken2}},
			Room:          room,
			Token:         roomToken,
			ServerToken:   srvToken2,
			IdentityDir:   probeDir,
			BindIP:        "127.0.0.1",
		}})
		if len(res) == 1 && res[0].Online {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected host registered on newly hot-added srv2, last=%+v", res)
		}
		time.Sleep(120 * time.Millisecond)
	}
	_ = fmt.Sprintf("ok")
}
