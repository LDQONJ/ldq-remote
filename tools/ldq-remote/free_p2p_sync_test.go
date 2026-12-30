package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tunnel "com.ldq/ldq-tunnel"
)

func TestResolveFreeP2PNodesFetchURL(t *testing.T) {
	mirror := "https://ghfast.top/"
	ghURL := "https://github.com/LDQONJ/ldq-remote/releases/download/latest-manifest/free-p2p-nodes.json"
	if got := resolveFreeP2PNodesFetchURL(ghURL, mirror); got != mirror+ghURL {
		t.Fatalf("expected mirrored GitHub URL, got %s", got)
	}
	rawGH := "https://raw.githubusercontent.com/LDQONJ/ldq-remote/main/nodes.json"
	if got := resolveFreeP2PNodesFetchURL(rawGH, mirror); got != mirror+rawGH {
		t.Fatalf("expected mirrored raw.githubusercontent.com URL, got %s", got)
	}
	customURL := "https://cdn.mydomain.com/ldq/free-p2p-nodes.json"
	if got := resolveFreeP2PNodesFetchURL(customURL, mirror); got != customURL {
		t.Fatalf("expected custom domain URL to stay direct without GitHub mirror, got %s", got)
	}
}

func TestSyncFreeP2PNodesUpsertRotatePropagateAndRetire(t *testing.T) {
	tmpDir := t.TempDir()
	var phase atomic.Int32
	phase.Store(1)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch phase.Load() {
		case 1:
			_, _ = w.Write([]byte(`{
				"schemaVersion": 1,
				"updatedAt": "2026-11-30T10:00:00Z",
				"nodes": [
					{
						"presetKey": "ldq-free-p2p-main",
						"name": "LDQ 免费 P2P 节点",
						"addr": "p2p1.ldq.test:34880",
						"token": "free-tok-v1",
						"p2pOnly": true,
						"enabled": true
					}
				]
			}`))
		case 2:
			_, _ = w.Write([]byte(`{
				"schemaVersion": 1,
				"updatedAt": "2026-12-01T10:00:00Z",
				"nodes": [
					{
						"presetKey": "ldq-free-p2p-main",
						"name": "LDQ 免费 P2P 主节点(新)",
						"addr": "p2p2.ldq.test:35880",
						"token": "free-tok-v2",
						"p2pOnly": true,
						"enabled": true
					},
					{
						"presetKey": "ldq-free-p2p-hk",
						"name": "LDQ 免费 P2P 香港",
						"addr": "hk-manual.ldq.test:34880",
						"token": "hk-tok-v1",
						"p2pOnly": true,
						"enabled": true
					}
				]
			}`))
		default:
			_, _ = w.Write([]byte(`{
				"schemaVersion": 1,
				"updatedAt": "2026-12-02T10:00:00Z",
				"nodes": [
					{
						"presetKey": "ldq-free-p2p-main",
						"name": "LDQ 免费 P2P 主节点(新)",
						"addr": "p2p2.ldq.test:35880",
						"token": "free-tok-v2",
						"p2pOnly": true,
						"enabled": false
					},
					{
						"presetKey": "ldq-free-p2p-hk",
						"name": "LDQ 免费 P2P 香港",
						"addr": "hk-manual.ldq.test:34880",
						"token": "hk-tok-v1",
						"p2pOnly": true,
						"enabled": true
					}
				]
			}`))
		}
	}))
	defer srv.Close()

	app := NewApp()
	app.stateDirOverride = tmpDir
	app.freeP2PNodesURL = srv.URL
	app.updateHTTPClient = srv.Client()

	// Seed one manual user node so we verify it is preserved and also test canonical-addr adoption.
	addCustom, err := app.SaveRelayPoolEntry(SaveRelayPoolEntryRequest{
		Name:  "我的自建中继",
		Addr:  "private.example.com:34880",
		Token: "priv-tok",
	})
	if err != nil {
		t.Fatalf("SaveRelayPoolEntry(private): %v", err)
	}
	privateID := addCustom.Entry.ID

	addManualSameAddr, err := app.SaveRelayPoolEntry(SaveRelayPoolEntryRequest{
		Name:  "手动加的香港节点",
		Addr:  "hk-manual.ldq.test:34880",
		Token: "old-manual-tok",
	})
	if err != nil {
		t.Fatalf("SaveRelayPoolEntry(manual hk): %v", err)
	}
	hkManualID := addManualSameAddr.Entry.ID

	// 1) Initial sync adds ldq-free-p2p-main and preserves existing manual entries.
	res1, err := app.SyncFreeP2PNodes()
	if err != nil {
		t.Fatalf("SyncFreeP2PNodes(phase 1): %v", err)
	}
	if res1.Added != 1 || res1.Updated != 0 || len(res1.RelayPool) != 3 {
		t.Fatalf("unexpected phase 1 result: added=%d updated=%d poolLen=%d", res1.Added, res1.Updated, len(res1.RelayPool))
	}
	freeMainID := res1.SyncedIDs[0]
	if !res1.HostSyncPending || !res1.HostAutoAdded {
		t.Fatalf("expected initial empty host selection to auto-select synced node, got %+v", res1)
	}

	// Ensure DPAPI secret protection on disk.
	diskRaw, err := os.ReadFile(app.relayPoolFilePath())
	if err != nil {
		t.Fatalf("read relay_pool.json: %v", err)
	}
	if strings.Contains(string(diskRaw), "free-tok-v1") {
		t.Fatalf("expected synced token encrypted on disk, got %s", string(diskRaw))
	}

	// Bind a remote host profile to privateID + freeMainID + hkManualID.
	_, err = app.SaveRemoteProfile(RemoteHostProfile{
		ID:           "pc-1",
		Name:         "工作电脑",
		TunnelRoom:   "office-pc",
		TunnelToken:  "room-secret",
		RelayPoolIDs: []string{privateID, freeMainID, hkManualID},
	})
	if err != nil {
		t.Fatalf("SaveRemoteProfile: %v", err)
	}

	// 2) Rotate freeMain domain+port+token & adopt hkManual by canonical addr without creating duplicates.
	phase.Store(2)
	res2, err := app.SyncFreeP2PNodes()
	if err != nil {
		t.Fatalf("SyncFreeP2PNodes(phase 2): %v", err)
	}
	if res2.Added != 0 || res2.Updated != 2 || len(res2.RelayPool) != 3 {
		t.Fatalf("expected in-place update of 2 nodes preserving 3 total, got added=%d updated=%d len=%d",
			res2.Added, res2.Updated, len(res2.RelayPool))
	}
	if res2.BoundProfilesCount != 1 {
		t.Fatalf("expected 1 bound profile reported, got %d", res2.BoundProfilesCount)
	}
	// Verify local ID preserved and profile auto-propagated to new domain & rotated token.
	prof := res2.ClientSnapshot.Profiles[0]
	if len(prof.RelayPoolIDs) != 3 || prof.RelayPoolIDs[1] != freeMainID || prof.RelayPoolIDs[2] != hkManualID {
		t.Fatalf("expected stable RelayPoolIDs, got %+v", prof.RelayPoolIDs)
	}
	if prof.RelayServers[1].Addr != "p2p2.ldq.test:35880" || prof.RelayServers[1].Token != "free-tok-v2" {
		t.Fatalf("expected rotated free node propagated to profile, got %+v", prof.RelayServers[1])
	}
	if prof.RelayServers[2].Token != "hk-tok-v1" {
		t.Fatalf("expected adopted hk node token updated, got %+v", prof.RelayServers[2])
	}
	if !res2.HostSyncPending {
		t.Fatalf("expected HostSyncPending=true when active host node rotated")
	}

	// Verify ensureRelayPoolBootstrapped respects HostSyncPending and does NOT revert HostRelayIDs back to old stale addr.
	staleSvcCfg := tunnel.ServiceConfig{
		RelayServers: []tunnel.RelayServerEntry{{Addr: "p2p1.ldq.test:34880", Token: "free-tok-v1"}},
		ServerAddr:   "p2p1.ldq.test:34880",
	}
	bootSt, err := app.ensureRelayPoolBootstrapped(&staleSvcCfg, false)
	if err != nil {
		t.Fatalf("ensureRelayPoolBootstrapped: %v", err)
	}
	if len(bootSt.Entries) != 3 || !bootSt.HostSyncPending {
		t.Fatalf("expected pending host sync preserved without re-inserting stale address, got entries=%d pending=%v",
			len(bootSt.Entries), bootSt.HostSyncPending)
	}

	// 3) Upstream marks ldq-free-p2p-main enabled=false -> removed cleanly, private & hk remain!
	phase.Store(3)
	res3, err := app.SyncFreeP2PNodes()
	if err != nil {
		t.Fatalf("SyncFreeP2PNodes(phase 3): %v", err)
	}
	if res3.Removed != 1 || len(res3.RelayPool) != 2 {
		t.Fatalf("expected retired preset removed leaving 2 entries, got removed=%d pool=%+v", res3.Removed, res3.RelayPool)
	}
	if res3.RelayPool[0].ID != privateID {
		t.Fatalf("expected private entry untouched, got %+v", res3.RelayPool)
	}
	if len(res3.ClientSnapshot.Profiles[0].RelayPoolIDs) != 2 {
		t.Fatalf("expected retired node unbound from profile, got %+v", res3.ClientSnapshot.Profiles[0].RelayPoolIDs)
	}
}

func TestSyncFreeP2PNodesPlaceholderErrorDoesNotTouchPool(t *testing.T) {
	tmpDir := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer srv.Close()

	app := NewApp()
	app.stateDirOverride = tmpDir
	app.updateHTTPClient = srv.Client()
	app.freeP2PNodesURL = srv.URL + "/missing.json"
	if _, err := app.SyncFreeP2PNodes(); err == nil || !strings.Contains(err.Error(), "HTTP 404") {
		t.Fatalf("expected HTTP 404 error, got %v", err)
	}
	if !isPlaceholderHostError("https://example.com/ldq-remote/free-p2p-nodes.json") {
		t.Fatalf("expected example.com recognized as placeholder host")
	}
	if isPlaceholderHostError("https://p2p-nodes.pages.dev/free-p2p-nodes.json") {
		t.Fatalf("expected real host not treated as placeholder")
	}
}

func TestRelayPoolBackfillsAndPropagatesP2POnlyToLegacyProfiles(t *testing.T) {
	pool := []RelayPoolEntry{
		{
			ID:        "free-3",
			Name:      "LDQ免费P2P节点-3",
			Addr:      "p2p3.ldq.test:34880",
			Token:     "tok-3",
			PresetKey: "ldq-free-p2p-3",
			P2POnly:   true,
		},
		{
			ID:      "rel-gz",
			Name:    "腾讯云广州",
			Addr:    "gz.ldq.test:34880",
			Token:   "tok-gz",
			P2POnly: false,
		},
	}
	legacyProfiles := []RemoteHostProfile{
		{
			ID:           "mac-host",
			Name:         "M2-8G-X84.lan",
			TunnelPort:   34880,
			RelayPoolIDs: []string{"free-3", "rel-gz"},
			RelayServers: []tunnel.RelayServerEntry{
				{Name: "LDQ免费P2P节点-3", Addr: "p2p3.ldq.test:34880", Token: "tok-3", P2POnly: false},
				{Name: "腾讯云广州", Addr: "gz.ldq.test:34880", Token: "tok-gz", P2POnly: false},
			},
		},
	}

	expanded, _ := expandPoolIDsToRelayServers(pool, legacyProfiles[0].RelayPoolIDs)
	if relaySlicesEqual(expanded, legacyProfiles[0].RelayServers) {
		t.Fatalf("expected relaySlicesEqual to detect P2POnly change")
	}

	propOut, propChanged := propagatePoolToProfilesList(pool, legacyProfiles)
	if !propChanged || !propOut[0].RelayServers[0].P2POnly || propOut[0].RelayServers[1].P2POnly {
		t.Fatalf("expected propagatePoolToProfilesList to propagate P2POnly=true, changed=%v relays=%+v", propChanged, propOut[0].RelayServers)
	}

	unboundLegacy := []RemoteHostProfile{
		{
			ID:         "mac-unbound",
			Name:       "UnboundHost",
			TunnelPort: 34880,
			RelayServers: []tunnel.RelayServerEntry{
				{Name: "LDQ免费P2P节点-3", Addr: "p2p3.ldq.test:34880", Token: "tok-3", P2POnly: false},
			},
		},
	}
	bfOut, bfChanged := backfillPoolNamesIntoProfiles(pool, unboundLegacy)
	if !bfChanged || !bfOut[0].RelayServers[0].P2POnly || bfOut[0].RelayServers[0].PresetKey != "ldq-free-p2p-3" {
		t.Fatalf("expected backfillPoolNamesIntoProfiles to backfill P2POnly and PresetKey, changed=%v relays=%+v", bfChanged, bfOut[0].RelayServers)
	}
}

func TestFreeP2PGroupEditBlockGroupDeleteAndViewerCollapse(t *testing.T) {
	tmpDir := t.TempDir()
	var phase atomic.Int32
	phase.Store(1)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if phase.Load() == 1 {
			_, _ = w.Write([]byte(`{
				"schemaVersion": 1,
				"nodes": [
					{"presetKey": "free-a", "name": "免费A", "addr": "a.free.test:34880", "token": "ta", "p2pOnly": true},
					{"presetKey": "free-b", "name": "免费B", "addr": "b.free.test:34880", "token": "tb", "p2pOnly": true}
				]
			}`))
			return
		}
		_, _ = w.Write([]byte(`{
			"schemaVersion": 1,
			"nodes": [
				{"presetKey": "free-a", "name": "免费A", "addr": "a.free.test:34880", "token": "ta", "p2pOnly": true},
				{"presetKey": "free-b", "name": "免费B", "addr": "b.free.test:34880", "token": "tb", "p2pOnly": true},
				{"presetKey": "free-c", "name": "免费C", "addr": "c.free.test:34880", "token": "tc", "p2pOnly": true}
			]
		}`))
	}))
	defer srv.Close()

	app := NewApp()
	app.stateDirOverride = tmpDir
	app.freeP2PNodesURL = srv.URL
	app.updateHTTPClient = srv.Client()

	privRes, err := app.SaveRelayPoolEntry(SaveRelayPoolEntryRequest{
		Name:  "私密节点",
		Addr:  "priv.example.test:34880",
		Token: "priv-tok",
	})
	if err != nil {
		t.Fatalf("SaveRelayPoolEntry(priv): %v", err)
	}
	privID := privRes.Entry.ID

	sync1, err := app.SyncFreeP2PNodes()
	if err != nil {
		t.Fatalf("SyncFreeP2PNodes(1): %v", err)
	}
	if len(sync1.SyncedIDs) != 2 {
		t.Fatalf("expected 2 synced free nodes, got %v", sync1.SyncedIDs)
	}

	// Free P2P group/entry editing must be rejected.
	if _, err := app.SaveRelayPoolEntry(SaveRelayPoolEntryRequest{
		ID:   sync1.SyncedIDs[0],
		Name: "篡改名称",
		Addr: "a.free.test:34880",
	}); err == nil {
		t.Fatalf("expected SaveRelayPoolEntry on free entry to fail")
	}
	if _, err := app.SaveRelayPoolEntry(SaveRelayPoolEntryRequest{
		ID:   FreeP2PRelayGroupID,
		Name: "篡改分组",
		Addr: "x.test:34880",
	}); err == nil {
		t.Fatalf("expected SaveRelayPoolEntry on FreeP2PRelayGroupID to fail")
	}

	// SaveRemoteProfile using FreeP2PRelayGroupID expands to all free P2P nodes.
	profSnap, err := app.SaveRemoteProfile(RemoteHostProfile{
		ID:           "host-1",
		Name:         "HomePC",
		TunnelRoom:   "home",
		TunnelToken:  "room-tok",
		RelayPoolIDs: []string{privID, FreeP2PRelayGroupID},
	})
	if err != nil {
		t.Fatalf("SaveRemoteProfile: %v", err)
	}
	if len(profSnap.Profiles[0].RelayPoolIDs) != 3 {
		t.Fatalf("expected FreeP2PRelayGroupID expanded to 3 IDs (priv + 2 free), got %+v", profSnap.Profiles[0].RelayPoolIDs)
	}

	// Native viewer receives collapsed single free P2P chip with empty Addr.
	vEntries := app.viewerRelayPoolEntries()
	if len(vEntries) != 2 || vEntries[1].ID != FreeP2PRelayGroupID || vEntries[1].Name != FreeP2PRelayGroupName || vEntries[1].Addr != "" {
		t.Fatalf("unexpected collapsed viewerRelayPoolEntries: %+v", vEntries)
	}
	vIDs := app.viewerRelayPoolIDs(profSnap.Profiles[0].RelayPoolIDs)
	if len(vIDs) != 2 || vIDs[0] != privID || vIDs[1] != FreeP2PRelayGroupID {
		t.Fatalf("unexpected collapsed viewerRelayPoolIDs: %+v", vIDs)
	}

	// Phase 2 adds a 3rd free node -> profile & host that already selected free group auto-include it.
	phase.Store(2)
	sync2, err := app.SyncFreeP2PNodes()
	if err != nil {
		t.Fatalf("SyncFreeP2PNodes(2): %v", err)
	}
	if len(sync2.HostRelayPoolIDs) != 3 {
		t.Fatalf("expected HostRelayPoolIDs auto-extended to 3 free nodes, got %+v", sync2.HostRelayPoolIDs)
	}
	if len(sync2.ClientSnapshot.Profiles[0].RelayPoolIDs) != 4 {
		t.Fatalf("expected profile RelayPoolIDs auto-extended to 4 (priv + 3 free), got %+v", sync2.ClientSnapshot.Profiles[0].RelayPoolIDs)
	}

	// Deleting FreeP2PRelayGroupID removes all free P2P entries while preserving manual entry.
	delRes, err := app.DeleteRelayPoolEntry(FreeP2PRelayGroupID)
	if err != nil {
		t.Fatalf("DeleteRelayPoolEntry(FreeP2PRelayGroupID): %v", err)
	}
	if !delRes.HostSyncPending {
		t.Fatalf("expected HostSyncPending=true when host mounted free nodes before group delete")
	}
	if len(delRes.RelayPool) != 1 || delRes.RelayPool[0].ID != privID {
		t.Fatalf("expected only manual node preserved after free group delete, got %+v", delRes.RelayPool)
	}
	if len(delRes.ClientSnapshot.Profiles[0].RelayPoolIDs) != 1 || delRes.ClientSnapshot.Profiles[0].RelayPoolIDs[0] != privID {
		t.Fatalf("expected profile unbound from deleted free group leaving privID, got %+v", delRes.ClientSnapshot.Profiles[0].RelayPoolIDs)
	}
}

func TestFreeP2PReplacingAllPresetsPreservesSelections(t *testing.T) {
	private := RelayPoolEntry{ID: "mine", Name: "自建", Addr: "private.test:34880", Token: "local", P2POnly: true}
	st := relayPoolDiskState{
		Entries:        []RelayPoolEntry{private, {ID: "old", Addr: "old.test:34880", PresetKey: "old-key"}},
		HostRelayIDs:   []string{"mine", "old"},
		DefaultPairIDs: []string{"mine", "old"},
	}
	profiles := []RemoteHostProfile{
		{ID: "pc1", RelayPoolIDs: []string{"old"}},
		{ID: "pc2", RelayPoolIDs: []string{"mine", "old"}},
		{ID: "pc3", RelayPoolIDs: []string{"mine"}},
	}
	nodes, _, err := parseFreeP2PNodesManifest([]byte(`{"nodes":[{"presetKey":"new","addr":"new.test:34880","token":"new-token"},{"addr":"other.test:34880"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	stats, updated, _ := mergeFreeP2PNodesIntoState(&st, profiles, nodes)
	if len(stats.SyncedIDs) != 2 || !stringSlicesEqual(updated[0].RelayPoolIDs, stats.SyncedIDs) {
		t.Fatalf("lost free group after rotation: %v", updated[0].RelayPoolIDs)
	}
	mixed := append([]string{"mine"}, stats.SyncedIDs...)
	for _, ids := range [][]string{st.HostRelayIDs, st.DefaultPairIDs, updated[1].RelayPoolIDs} {
		if !stringSlicesEqual(ids, mixed) {
			t.Errorf("mixed selection = %v, want %v", ids, mixed)
		}
	}
	if !stringSlicesEqual(updated[2].RelayPoolIDs, []string{"mine"}) || st.Entries[0] != private {
		t.Error("private selection or node changed")
	}
	if got := updated[1].RelayServers; len(got) != 3 || got[0].Token != private.Token || got[1].Token != "new-token" {
		t.Error("unexpected relay credentials after rotation")
	}
	if _, _, changed := mergeFreeP2PNodesIntoState(&st, updated, nodes); changed {
		t.Error("repeating the same sync changed profiles")
	}

	// With no enabled replacements, keep only the selected private node.
	_, off, _ := mergeFreeP2PNodesIntoState(&st, updated, nil)
	if len(off[0].RelayPoolIDs) != 0 || !stringSlicesEqual(off[1].RelayPoolIDs, []string{"mine"}) {
		t.Error("unexpected selection after all free nodes were disabled")
	}
}

func TestFreeP2PSyncPreservesPrivateP2POnlyRelay(t *testing.T) {
	private := RelayPoolEntry{ID: "private", Name: "自建直连", Addr: "private.test:34880", Token: "local", P2POnly: true}
	st := relayPoolDiskState{
		Entries:        []RelayPoolEntry{private},
		HostRelayIDs:   []string{private.ID},
		DefaultPairIDs: []string{private.ID},
	}
	if needsFreeP2PPresetBackfill(st) || hasFreeP2PRelayNodes(st) {
		t.Error("a private P2P-only relay must not trigger free-node sync")
	}
	profiles := []RemoteHostProfile{{
		ID:           "pc",
		RelayPoolIDs: []string{private.ID},
		RelayServers: []tunnel.RelayServerEntry{{Name: private.Name, Addr: private.Addr, Token: private.Token, P2POnly: true}},
		TunnelServer: private.Addr,
	}}
	nodes := []normalizedFreeP2PNode{
		{PresetKey: "free-1", Name: "LDQ免费P2P节点-1", Addr: "free.test:34880", AddrKey: "free.test:34880", Token: "free", P2POnly: true},
	}
	stats, updated, changed := mergeFreeP2PNodesIntoState(&st, profiles, nodes)
	if len(st.Entries) != 2 || st.Entries[0] != private {
		t.Fatalf("sync replaced the private relay: %+v", st.Entries)
	}
	if stats.HostTouched || changed || len(updated) != 1 {
		t.Fatalf("unexpected changes: host=%v profiles=%v count=%d", stats.HostTouched, changed, len(updated))
	}
	for _, ids := range [][]string{st.HostRelayIDs, st.DefaultPairIDs, updated[0].RelayPoolIDs} {
		if len(ids) != 1 || ids[0] != private.ID {
			t.Errorf("sync changed private relay selection: %v", ids)
		}
	}
}

func TestAutoBackfillLegacyFreeP2PWithoutPresetKeyMergesAutomatically(t *testing.T) {
	tmpDir := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"schemaVersion": 1,
			"nodes": [
				{"presetKey": "free-1", "name": "LDQ免费1", "addr": "f1.auto.test:34880", "token": "t1", "p2pOnly": true},
				{"presetKey": "free-2", "name": "LDQ免费2", "addr": "f2.auto.test:34880", "token": "t2", "p2pOnly": true}
			]
		}`))
	}))
	defer srv.Close()

	app := NewApp()
	app.stateDirOverride = tmpDir
	app.freeP2PNodesURL = srv.URL
	app.updateHTTPClient = srv.Client()

	// Seed legacy relay_pool.json containing 1 manual node + 2 legacy free nodes missing presetKey.
	seedState := relayPoolDiskState{
		Entries: []RelayPoolEntry{
			{ID: "priv-1", Name: "我的自建节点", Addr: "priv.auto.test:34880", Token: "pt"},
			{ID: "legacy-f1", Name: "LDQ 免费 P2P 节点1", Addr: "f1.auto.test:34880", Token: "t1", P2POnly: true},
			{ID: "legacy-f2", Name: "LDQ 免费 P2P 节点2", Addr: "f2.auto.test:34880", Token: "t2", P2POnly: true},
		},
		HostRelayIDs:       []string{"priv-1", "legacy-f1"},
		DefaultPairIDs:     []string{"legacy-f1"},
		BootstrappedFromV1: true,
		AutoBootstrapDone:  true,
	}
	if err := saveRelayPoolStateAtomic(app.relayPoolFilePath(), seedState); err != nil {
		t.Fatalf("saveRelayPoolStateAtomic: %v", err)
	}

	if !app.needsFreeP2PPresetBackfill() {
		t.Fatalf("expected needsFreeP2PPresetBackfill()=true for legacy entries missing presetKey")
	}
	if !app.runAutoBackfillFreeP2PPresets() {
		t.Fatalf("expected runAutoBackfillFreeP2PPresets()=true")
	}
	if app.needsFreeP2PPresetBackfill() {
		t.Fatalf("expected needsFreeP2PPresetBackfill()=false after auto backfill")
	}

	vEntries := app.viewerRelayPoolEntries()
	if len(vEntries) != 2 || vEntries[1].ID != FreeP2PRelayGroupID || vEntries[1].Name != FreeP2PRelayGroupName {
		t.Fatalf("expected legacy entries collapsed into single FreeP2P group, got %+v", vEntries)
	}

	// Deleting the merged free group leaves only manual entry, and auto backfill stays quiet afterwards.
	if _, err := app.DeleteRelayPoolEntry(FreeP2PRelayGroupID); err != nil {
		t.Fatalf("DeleteRelayPoolEntry: %v", err)
	}
	if app.needsFreeP2PPresetBackfill() || app.runAutoBackfillFreeP2PPresets() {
		t.Fatalf("expected no backfill once free group deleted leaving only manual node")
	}
}

func TestPeriodicFreeP2PAutoSyncOnlyRunsWhenFreeNodesExist(t *testing.T) {
	tmpDir := t.TempDir()
	var reqCount atomic.Int32
	var addr atomic.Value
	addr.Store("p2p-v1.auto.test:34880")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqCount.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"schemaVersion": 1,
			"nodes": [
				{"presetKey": "free-1", "name": "LDQ免费1", "addr": "` + addr.Load().(string) + `", "token": "t1", "p2pOnly": true}
			]
		}`))
	}))
	defer srv.Close()

	app := NewApp()
	app.stateDirOverride = tmpDir
	app.freeP2PNodesURL = srv.URL
	app.updateHTTPClient = srv.Client()

	// Empty pool -> must NOT fetch upstream.
	if _, ran, err := app.runPeriodicFreeP2PSyncOnce(); ran || err != nil || reqCount.Load() != 0 {
		t.Fatalf("expected empty pool to skip periodic sync: ran=%v err=%v req=%d", ran, err, reqCount.Load())
	}

	// Only manual node -> must NOT fetch upstream.
	if _, err := app.SaveRelayPoolEntry(SaveRelayPoolEntryRequest{
		Name:  "自建（非 LDQ 免费 P2P）",
		Addr:  "priv.example.com:34880",
		Token: "ptok",
	}); err != nil {
		t.Fatalf("SaveRelayPoolEntry: %v", err)
	}
	if _, ran, err := app.runPeriodicFreeP2PSyncOnce(); ran || err != nil || reqCount.Load() != 0 {
		t.Fatalf("expected manual-only pool to skip periodic sync: ran=%v err=%v req=%d", ran, err, reqCount.Load())
	}

	// Add free P2P node -> periodic sync runs and rotates domain.
	if _, err := app.SyncFreeP2PNodes(); err != nil {
		t.Fatalf("SyncFreeP2PNodes: %v", err)
	}
	before := reqCount.Load()
	addr.Store("p2p-v2.auto.test:35880")
	res, ran, err := app.runPeriodicFreeP2PSyncOnce()
	if !ran || err != nil || reqCount.Load() != before+1 || res.Updated != 1 {
		t.Fatalf("expected periodic sync rotation: ran=%v err=%v updated=%d req=%d->%d", ran, err, res.Updated, before, reqCount.Load())
	}

	// Delete free group -> periodic sync stops fetching again.
	if _, err := app.DeleteRelayPoolEntry(FreeP2PRelayGroupID); err != nil {
		t.Fatalf("DeleteRelayPoolEntry: %v", err)
	}
	beforeDel := reqCount.Load()
	if _, ran, err := app.runPeriodicFreeP2PSyncOnce(); ran || err != nil || reqCount.Load() != beforeDel {
		t.Fatalf("expected deleted free group to disable periodic sync: ran=%v err=%v req=%d->%d", ran, err, beforeDel, reqCount.Load())
	}
}

func TestNextFreeP2PAutoSyncDelayBounds(t *testing.T) {
	for i := 0; i < 64; i++ {
		d := nextFreeP2PAutoSyncDelay(freeP2PAutoSyncBaseInterval, freeP2PAutoSyncMaxJitter)
		if d < freeP2PAutoSyncBaseInterval || d > freeP2PAutoSyncBaseInterval+freeP2PAutoSyncMaxJitter {
			t.Fatalf("delay out of bounds: %v", d)
		}
	}
	if d := nextFreeP2PAutoSyncDelay(freeP2PAutoSyncBaseInterval, 0); d != freeP2PAutoSyncBaseInterval {
		t.Fatalf("expected exact base delay when jitter=0, got %v", d)
	}
}

func TestTrySyncRunningHostFreeP2PQuietly(t *testing.T) {
	tmpDir := t.TempDir()
	pipeName := fmt.Sprintf(`\\.\pipe\ldq-freep2p-test-%d-%d`, os.Getpid(), time.Now().UnixNano())
	handler := &mockPipeHandler{
		cfg: tunnel.ServiceConfig{
			Room:             "win-pc",
			Token:            "room-tok",
			TargetAddr:       "127.0.0.1:3389",
			StreamTargetAddr: "127.0.0.1:34890",
			BindIP:           "auto",
			StateDir:         tmpDir,
			ServerAddr:       "priv.test:34890,p2p-old.test:34880",
			RelayServers: []tunnel.RelayServerEntry{
				{Name: "自建广州", Addr: "priv.test:34890", Token: "priv-tok"},
				{Name: "LDQ免费P2P节点-1", Addr: "p2p-old.test:34880", Token: "free-old", PresetKey: "k1", P2POnly: true},
			},
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stop, err := tunnel.StartControlPipeServer(ctx, pipeName, handler)
	if err != nil {
		t.Fatalf("StartControlPipeServer: %v", err)
	}
	defer stop()

	app := NewApp()
	app.pipeName = pipeName
	app.stateDirOverride = tmpDir

	manifestJSON := `{
		"schemaVersion": 1,
		"updatedAt": "2026-12-23T01:00:00Z",
		"nodes": [
			{"presetKey": "k1", "name": "LDQ免费P2P节点-1", "addr": "p2p-new.test", "token": "free-new", "p2pOnly": true, "enabled": true},
			{"presetKey": "k4", "name": "LDQ免费P2P节点-4", "addr": "p2p-4.test", "token": "free-4", "p2pOnly": true, "enabled": true}
		]
	}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(manifestJSON))
	}))
	defer srv.Close()
	app.freeP2PNodesURL = srv.URL
	app.updateHTTPClient = srv.Client()

	seed := relayPoolDiskState{
		Entries: []RelayPoolEntry{
			{ID: "priv-1", Name: "自建广州", Addr: "priv.test:34890", Token: "priv-tok"},
			{ID: "free-1", Name: "LDQ免费P2P节点-1", Addr: "p2p-old.test:34880", Token: "free-old", PresetKey: "k1", P2POnly: true},
		},
		HostRelayIDs:       []string{"priv-1", "free-1"},
		DefaultPairIDs:     []string{"free-1"},
		BootstrappedFromV1: true,
		HostSyncPending:    true,
	}
	if err := saveRelayPoolStateAtomic(app.relayPoolFilePath(), seed); err != nil {
		t.Fatalf("saveRelayPoolStateAtomic: %v", err)
	}

	res, ran, err := app.runPeriodicFreeP2PSyncOnce()
	if !ran || err != nil {
		t.Fatalf("runPeriodicFreeP2PSyncOnce failed: ran=%v err=%v", ran, err)
	}
	if res.HostSyncPending {
		t.Fatalf("expected HostSyncPending cleared after quiet hot-apply, got true")
	}

	handler.mu.Lock()
	gotRelays := append([]tunnel.RelayServerEntry(nil), handler.cfg.RelayServers...)
	handler.mu.Unlock()
	if len(gotRelays) != 3 {
		t.Fatalf("expected 3 relays on service after quiet sync, got %+v", gotRelays)
	}
	if gotRelays[0].Addr != "priv.test:34890" || tunnel.CanonicalRelayAddrKey(gotRelays[1].Addr, 34880) != "p2p-new.test:34880" || tunnel.CanonicalRelayAddrKey(gotRelays[2].Addr, 34880) != "p2p-4.test:34880" {
		t.Fatalf("unexpected relays applied to service: %+v", gotRelays)
	}
	if gotRelays[1].Token != "free-new" || gotRelays[2].Token != "free-4" {
		t.Fatalf("expected updated free tokens applied, got %+v", gotRelays)
	}
}

func TestDarwinMeteredHotspotParsers(t *testing.T) {
	routeSample := "   route to: default\ndestination: default\n  interface: en0\n"
	if got := parseDarwinDefaultRouteInterface(routeSample); got != "en0" {
		t.Fatalf("expected en0, got %q", got)
	}
	if got := parseDarwinDefaultRouteInterface("interface: en0;bad\n"); got != "" {
		t.Fatalf("expected invalid interface rejected, got %q", got)
	}
	if !isDarwinDHCPVendorSpecificMetered("ANDROID_METERED") {
		t.Fatal("expected ASCII ANDROID_METERED to match")
	}
	if !isDarwinDHCPVendorSpecificMetered("41:4e:44:52:4f:49:44:5f:4d:45:54:45:52:45:44") {
		t.Fatal("expected colon-hex ANDROID_METERED to match")
	}
	if !isDarwinDHCPVendorSpecificMetered("data { 0x41, 0x4e, 0x44, 0x52, 0x4f, 0x49, 0x44, 0x5f, 0x4d, 0x45, 0x54, 0x45, 0x52, 0x45, 0x44 }") {
		t.Fatal("expected brace-hex ANDROID_METERED to match")
	}
	if isDarwinDHCPVendorSpecificMetered("0x0102030405060708090a0b0c0d0e0f") {
		t.Fatal("expected unrelated vendor option not to match")
	}
}

func TestReorderRelayPoolEntriesPreservesFreeGroupAndSelections(t *testing.T) {
	tmpDir := t.TempDir()
	app := &App{stateDirOverride: tmpDir}
	st := relayPoolDiskState{
		BootstrappedFromV1: true,
		Entries: []RelayPoolEntry{
			{ID: "m1", Name: "自建1", Addr: "m1.test:34880", Token: "t1"},
			{ID: "f1", Name: "LDQ免费1", Addr: "f1.test:34880", Token: "tf1", PresetKey: "k1", P2POnly: true},
			{ID: "f2", Name: "LDQ免费2", Addr: "f2.test:34880", Token: "tf2", PresetKey: "k2", P2POnly: true},
			{ID: "m2", Name: "自建2", Addr: "m2.test:34880", Token: "t2"},
			{ID: "m3", Name: "自建3", Addr: "m3.test:34880", Token: "t3"},
		},
		HostRelayIDs:   []string{"m1", "f1", "f2"},
		DefaultPairIDs: []string{"m2", "m1"},
	}
	if err := saveRelayPoolStateAtomic(app.relayPoolFilePath(), st); err != nil {
		t.Fatalf("saveRelayPoolStateAtomic: %v", err)
	}
	profiles := []RemoteHostProfile{
		{ID: "pc1", Name: "PC1", Host: "127.0.0.1", RelayPoolIDs: []string{"m1", "m2"}},
	}
	if err := saveRemoteProfilesAtomic(app.clientProfilesFilePath(), profiles); err != nil {
		t.Fatalf("saveRemoteProfilesAtomic: %v", err)
	}

	res, err := app.ReorderRelayPoolEntries([]string{"m2", FreeP2PRelayGroupID, "m1"})
	if err != nil {
		t.Fatalf("ReorderRelayPoolEntries: %v", err)
	}
	wantIDs := []string{"m2", "f1", "f2", "m1", "m3"}
	gotIDs := make([]string, len(res.RelayPool))
	for i, e := range res.RelayPool {
		gotIDs[i] = e.ID
	}
	if !stringSlicesEqual(gotIDs, wantIDs) {
		t.Fatalf("reordered pool IDs = %v, want %v", gotIDs, wantIDs)
	}
	vEntries := app.viewerRelayPoolEntries()
	wantViewerIDs := []string{"m2", FreeP2PRelayGroupID, "m1", "m3"}
	gotViewerIDs := make([]string, len(vEntries))
	for i, e := range vEntries {
		gotViewerIDs[i] = e.ID
	}
	if !stringSlicesEqual(gotViewerIDs, wantViewerIDs) {
		t.Fatalf("viewerRelayPoolEntries IDs = %v, want %v", gotViewerIDs, wantViewerIDs)
	}
	// Existing selections must keep their original order.
	loadedSt, _, err := loadRelayPoolStateFromPath(app.relayPoolFilePath())
	if err != nil {
		t.Fatalf("reload pool: %v", err)
	}
	if !stringSlicesEqual(loadedSt.HostRelayIDs, []string{"m1", "f1", "f2"}) ||
		!stringSlicesEqual(loadedSt.DefaultPairIDs, []string{"m2", "m1"}) {
		t.Fatalf("selections order unexpectedly changed: host=%v default=%v", loadedSt.HostRelayIDs, loadedSt.DefaultPairIDs)
	}
	loadedProfiles, err := loadRemoteProfilesFromPath(app.clientProfilesFilePath())
	if err != nil {
		t.Fatalf("reload profiles: %v", err)
	}
	if len(loadedProfiles) != 1 || !stringSlicesEqual(loadedProfiles[0].RelayPoolIDs, []string{"m1", "m2"}) {
		t.Fatalf("profile relayPoolIds unexpectedly changed: %+v", loadedProfiles)
	}
}
