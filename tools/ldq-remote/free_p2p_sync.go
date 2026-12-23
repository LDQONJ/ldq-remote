package main

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"strings"
	"time"

	tunnel "com.ldq/ldq-tunnel"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

func isLegacyFreeP2PDisplayName(name string) bool {
	compact := strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(name), " ", ""), "　", ""))
	return strings.Contains(compact, "ldq免费p2p")
}

func isLegacyFreeP2PRelayCandidate(e RelayPoolEntry) bool {
	return strings.TrimSpace(e.PresetKey) == "" && (e.P2POnly || isLegacyFreeP2PDisplayName(e.Name))
}

func needsFreeP2PPresetBackfill(st relayPoolDiskState) bool {
	for _, e := range st.Entries {
		if isLegacyFreeP2PRelayCandidate(e) {
			return true
		}
	}
	return false
}

const defaultFreeP2PNodesURL = tunnel.DefaultFreeP2PNodesURL

const maxFreeP2PManifestBytes = tunnel.MaxFreeP2PManifestBytes

const (
	freeP2PAutoSyncBaseInterval = 10 * time.Minute
	freeP2PAutoSyncMaxJitter    = 2 * time.Minute
)

func hasFreeP2PRelayNodes(st relayPoolDiskState) bool {
	for _, e := range st.Entries {
		if isFreeP2PRelayEntry(e) || isLegacyFreeP2PRelayCandidate(e) {
			return true
		}
	}
	return false
}

func nextFreeP2PAutoSyncDelay(base, maxJitter time.Duration) time.Duration {
	if base < 0 {
		base = 0
	}
	if maxJitter <= 0 {
		return base
	}
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return base
	}
	n := binary.LittleEndian.Uint64(b[:]) % uint64(maxJitter+1)
	return base + time.Duration(n)
}

// FreeP2PNodeSpec describes a single managed free P2P node in the cloud manifest JSON.
type FreeP2PNodeSpec = tunnel.FreeP2PNodeSpec

// FreeP2PNodesManifest is the remote JSON schema fetched when syncing LDQ free P2P nodes.
type FreeP2PNodesManifest = tunnel.FreeP2PNodesManifest

// FreeP2PSyncResult summarizes the outcome of SyncFreeP2PNodes for the Windows UI.
type FreeP2PSyncResult struct {
	Message             string               `json:"message"`
	UpdatedAt           string               `json:"updatedAt,omitempty"`
	Added               int                  `json:"added"`
	Updated             int                  `json:"updated"`
	Removed             int                  `json:"removed"`
	Unchanged           int                  `json:"unchanged"`
	SyncedIDs           []string             `json:"syncedIds"`
	BoundProfilesCount  int                  `json:"boundProfilesCount"`
	HostAutoAdded       bool                 `json:"hostAutoAdded"`
	HostSyncPending     bool                 `json:"hostSyncPending"`
	HostRelayPoolIDs    []string             `json:"hostRelayPoolIds"`
	DefaultPairRelayIDs []string             `json:"defaultPairRelayIds"`
	RelayPool           []RelayPoolEntry     `json:"relayPool"`
	ClientSnapshot      RemoteClientSnapshot `json:"clientSnapshot"`
}

type normalizedFreeP2PNode = tunnel.NormalizedFreeP2PNode

type freeP2PMergeStats struct {
	Added              int
	Updated            int
	Removed            int
	Unchanged          int
	SyncedIDs          []string
	BoundProfilesCount int
	HostAutoAdded      bool
	HostTouched        bool
}

func (a *App) effectiveFreeP2PNodesURL() string {
	if u := strings.TrimSpace(a.freeP2PNodesURL); u != "" {
		return u
	}
	if envURL := strings.TrimSpace(os.Getenv("LDQ_FREE_P2P_NODES_URL")); envURL != "" {
		return envURL
	}
	return defaultFreeP2PNodesURL
}

func isGitHubHostedURL(rawURL string) bool {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(parsed.Hostname()))
	return host == "github.com" || host == "raw.githubusercontent.com" || host == "gist.githubusercontent.com" || strings.HasSuffix(host, ".githubusercontent.com")
}

func resolveFreeP2PNodesFetchURL(rawURL, mirrorPrefix string) string {
	clean := strings.TrimSpace(rawURL)
	if clean == "" {
		return ""
	}
	if isGitHubHostedURL(clean) {
		return resolveMirroredURL(clean, mirrorPrefix)
	}
	return clean
}

func parseFreeP2PNodesManifest(raw []byte) ([]normalizedFreeP2PNode, string, error) {
	return tunnel.ParseFreeP2PNodesManifest(raw)
}

func remapIDList(ids []string, rebind map[string]string) ([]string, bool) {
	if len(ids) == 0 || len(rebind) == 0 {
		return ids, false
	}
	changed := false
	out := make([]string, 0, len(ids))
	seen := make(map[string]bool, len(ids))
	for _, raw := range ids {
		id := raw
		if next, ok := rebind[id]; ok && next != id {
			id = next
			changed = true
		}
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		} else {
			changed = true
		}
	}
	return out, changed
}

func mergeFreeP2PNodesIntoState(
	st *relayPoolDiskState,
	profiles []RemoteHostProfile,
	enabledNodes []normalizedFreeP2PNode,
) (freeP2PMergeStats, []RemoteHostProfile, bool) {
	var stats freeP2PMergeStats
	hostSet := make(map[string]bool, len(st.HostRelayIDs))
	for _, hid := range st.HostRelayIDs {
		hostSet[hid] = true
	}

	rebind := make(map[string]string)
	activePresets := make(map[string]bool, len(enabledNodes))

	for _, node := range enabledNodes {
		activePresets[node.PresetKey] = true

		matchIdx := -1
		for i, e := range st.Entries {
			if strings.TrimSpace(e.PresetKey) == node.PresetKey {
				matchIdx = i
				break
			}
		}
		if matchIdx < 0 {
			for i, e := range st.Entries {
				if canonicalRelayAddrKey(e.Addr, 34880) == node.AddrKey {
					matchIdx = i
					break
				}
			}
		}

		if matchIdx >= 0 {
			prev := st.Entries[matchIdx]
			// Remove any other entry already holding node.AddrKey and merge references onto prev.ID.
			for j := len(st.Entries) - 1; j >= 0; j-- {
				if j == matchIdx {
					continue
				}
				if canonicalRelayAddrKey(st.Entries[j].Addr, 34880) == node.AddrKey {
					dupID := st.Entries[j].ID
					rebind[dupID] = prev.ID
					if hostSet[dupID] {
						hostSet[prev.ID] = true
						stats.HostTouched = true
					}
					st.Entries = append(st.Entries[:j], st.Entries[j+1:]...)
					if j < matchIdx {
						matchIdx--
					}
				}
			}

			updated := RelayPoolEntry{
				ID:              prev.ID,
				Name:            node.Name,
				Addr:            node.Addr,
				Token:           node.Token,
				TokenConfigured: false,
				PresetKey:       node.PresetKey,
				P2POnly:         node.P2POnly,
			}
			addrOrTokChanged := canonicalRelayAddrKey(prev.Addr, 34880) != node.AddrKey ||
				prev.Addr != updated.Addr ||
				prev.Token != updated.Token ||
				prev.TokenConfigured != updated.TokenConfigured
			metaChanged := prev.Name != updated.Name ||
				strings.TrimSpace(prev.PresetKey) != updated.PresetKey ||
				prev.P2POnly != updated.P2POnly

			if addrOrTokChanged || metaChanged {
				st.Entries[matchIdx] = updated
				stats.Updated++
				if hostSet[prev.ID] && (addrOrTokChanged || prev.Name != updated.Name) {
					stats.HostTouched = true
				}
			} else {
				stats.Unchanged++
			}
			stats.SyncedIDs = append(stats.SyncedIDs, updated.ID)
		} else {
			created := RelayPoolEntry{
				ID:        newRandomRelayPoolID(),
				Name:      node.Name,
				Addr:      node.Addr,
				Token:     node.Token,
				PresetKey: node.PresetKey,
				P2POnly:   node.P2POnly,
			}
			st.Entries = append(st.Entries, created)
			stats.Added++
			stats.SyncedIDs = append(stats.SyncedIDs, created.ID)
		}
	}

	// Remove previously synced cloud presets that are now disabled or removed upstream,
	// and migrate legacy un-keyed LDQ free P2P entries whose address already rotated.
	kept := make([]RelayPoolEntry, 0, len(st.Entries))
	for _, e := range st.Entries {
		pk := strings.TrimSpace(e.PresetKey)
		if pk != "" && !activePresets[pk] {
			stats.Removed++
			if hostSet[e.ID] {
				stats.HostTouched = true
			}
			continue
		}
		if pk == "" && isLegacyFreeP2PRelayCandidate(e) && len(stats.SyncedIDs) > 0 {
			rebind[e.ID] = stats.SyncedIDs[0]
			stats.Removed++
			if hostSet[e.ID] {
				stats.HostTouched = true
			}
			continue
		}
		kept = append(kept, e)
	}
	st.Entries = kept

	if remappedHost, ch := remapIDList(st.HostRelayIDs, rebind); ch {
		st.HostRelayIDs = remappedHost
		stats.HostTouched = true
	}
	if remappedPair, ch := remapIDList(st.DefaultPairIDs, rebind); ch {
		st.DefaultPairIDs = remappedPair
	}

	profilesRebound := false
	updatedProfiles := make([]RemoteHostProfile, len(profiles))
	copy(updatedProfiles, profiles)
	if len(rebind) > 0 {
		for i := range updatedProfiles {
			if nextIDs, ch := remapIDList(updatedProfiles[i].RelayPoolIDs, rebind); ch {
				updatedProfiles[i].RelayPoolIDs = nextIDs
				profilesRebound = true
			}
		}
	}

	st.Entries = normalizeRelayPoolEntries(st.Entries)
	st.HostRelayIDs = filterValidRelayIDs(st.HostRelayIDs, st.Entries)
	st.DefaultPairIDs = filterValidRelayIDs(st.DefaultPairIDs, st.Entries)
	stats.SyncedIDs = filterValidRelayIDs(stats.SyncedIDs, st.Entries)

	syncedSet := make(map[string]bool, len(stats.SyncedIDs))
	for _, id := range stats.SyncedIDs {
		syncedSet[id] = true
	}
	expandSyncedIfActive := func(ids []string) ([]string, bool) {
		if len(stats.SyncedIDs) == 0 || len(ids) == 0 {
			return ids, false
		}
		hasAny := false
		seen := make(map[string]bool, len(ids)+len(stats.SyncedIDs))
		for _, id := range ids {
			seen[id] = true
			if syncedSet[id] {
				hasAny = true
			}
		}
		if !hasAny {
			return ids, false
		}
		out := append([]string(nil), ids...)
		addedMissing := false
		for _, sid := range stats.SyncedIDs {
			if !seen[sid] {
				seen[sid] = true
				out = append(out, sid)
				addedMissing = true
			}
		}
		return out, addedMissing
	}

	if len(st.HostRelayIDs) == 0 && len(stats.SyncedIDs) > 0 {
		st.HostRelayIDs = append([]string(nil), stats.SyncedIDs...)
		stats.HostAutoAdded = true
		stats.HostTouched = true
	} else if nextHost, added := expandSyncedIfActive(st.HostRelayIDs); added {
		st.HostRelayIDs = nextHost
		stats.HostTouched = true
	}
	if len(st.DefaultPairIDs) == 0 && len(stats.SyncedIDs) > 0 {
		st.DefaultPairIDs = append([]string(nil), stats.SyncedIDs...)
	} else if nextPair, added := expandSyncedIfActive(st.DefaultPairIDs); added {
		st.DefaultPairIDs = nextPair
	}
	st.BootstrappedFromV1 = true
	if stats.HostTouched {
		st.HostSyncPending = true
	}

	for i := range updatedProfiles {
		if nextIDs, added := expandSyncedIfActive(updatedProfiles[i].RelayPoolIDs); added {
			updatedProfiles[i].RelayPoolIDs = nextIDs
			profilesRebound = true
		}
	}
	updatedProfiles, propChanged := propagatePoolToProfilesList(st.Entries, updatedProfiles)
	for _, p := range updatedProfiles {
		for _, id := range p.RelayPoolIDs {
			if syncedSet[id] {
				stats.BoundProfilesCount++
				break
			}
		}
	}
	return stats, updatedProfiles, profilesRebound || propChanged
}

func formatFreeP2PSyncMessage(stats freeP2PMergeStats, hostSyncPending bool) string {
	var parts []string
	if stats.Added > 0 {
		parts = append(parts, fmt.Sprintf("新增 %d 个", stats.Added))
	}
	if stats.Updated > 0 {
		parts = append(parts, fmt.Sprintf("更新 %d 个", stats.Updated))
	}
	if stats.Removed > 0 {
		parts = append(parts, fmt.Sprintf("移除已下线 %d 个", stats.Removed))
	}

	base := "LDQ 免费 P2P 节点已是最新配置"
	if len(parts) > 0 {
		base = "已同步 LDQ 免费 P2P 节点（" + strings.Join(parts, "，") + "）"
	}
	var extras []string
	if stats.BoundProfilesCount > 0 && (stats.Updated > 0 || stats.Removed > 0) {
		extras = append(extras, fmt.Sprintf("已自动同步至 %d 台已绑定设备", stats.BoundProfilesCount))
	}
	if hostSyncPending {
		if stats.HostAutoAdded {
			extras = append(extras, "已预选到本机被控，请点击「保存并应用到服务」")
		} else {
			extras = append(extras, "本机被控节点有待应用更新，请点击「保存并应用到服务」")
		}
	}
	if len(extras) == 0 {
		return base
	}
	return base + "；" + strings.Join(extras, "；")
}

func isPlaceholderHostError(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	return host == "example.com" || strings.HasSuffix(host, ".example.com")
}

// SyncFreeP2PNodes fetches the remote free P2P node manifest, upserts entries into
// relay_pool.json preserving existing node IDs, and propagates changes to bound profiles.
func (a *App) SyncFreeP2PNodes() (FreeP2PSyncResult, error) {
	a.freeP2PSyncMu.Lock()
	defer a.freeP2PSyncMu.Unlock()

	a.updateMu.Lock()
	prefs := a.loadUpdatePrefsLocked()
	mirrorPrefix := prefs.MirrorPrefix
	preferredMirror := a.lastGoodMirror
	currentVer := stripVersionPrefix(appVersion)
	if currentVer == "" {
		currentVer = "0.1.0"
	}
	a.updateMu.Unlock()

	rawURL := a.effectiveFreeP2PNodesURL()
	candidates := buildGitHubFetchCandidates(rawURL, mirrorPrefix, preferredMirror)
	var enabledNodes []normalizedFreeP2PNode
	var updatedAt string
	_, usedCand, fetchErr := fetchWithGitHubMirrorFallback(
		candidates,
		a.updateHTTPClient,
		15*time.Second,
		"ldq-remote/"+currentVer,
		maxFreeP2PManifestBytes,
		func(body []byte) error {
			parsedNodes, ts, parseErr := parseFreeP2PNodesManifest(body)
			if parseErr != nil {
				return parseErr
			}
			enabledNodes = parsedNodes
			updatedAt = ts
			return nil
		},
	)
	if fetchErr != nil {
		if isPlaceholderHostError(rawURL) {
			return FreeP2PSyncResult{}, errors.New("免费 P2P 节点清单地址尚未配置（当前为占位地址 example.com）")
		}
		return FreeP2PSyncResult{}, fmt.Errorf("拉取免费 P2P 节点清单失败: %w", fetchErr)
	}
	if usedCand.MirrorPrefix != "" {
		a.updateMu.Lock()
		a.lastGoodMirror = usedCand.MirrorPrefix
		a.updateMu.Unlock()
	}

	poolPath := a.relayPoolFilePath()
	profilesPath := a.clientProfilesFilePath()

	a.clientMu.Lock()
	profiles, loadErr := loadRemoteProfilesFromPath(profilesPath)
	if loadErr != nil {
		a.clientMu.Unlock()
		return FreeP2PSyncResult{}, loadErr
	}

	a.relayPoolMu.Lock()
	st, _, poolErr := loadRelayPoolStateFromPath(poolPath)
	if poolErr != nil {
		a.relayPoolMu.Unlock()
		a.clientMu.Unlock()
		return FreeP2PSyncResult{}, poolErr
	}

	stats, updatedProfiles, profilesChanged := mergeFreeP2PNodesIntoState(&st, profiles, enabledNodes)
	finalPool := append([]RelayPoolEntry(nil), st.Entries...)
	hostIDs := append([]string(nil), st.HostRelayIDs...)
	pairIDs := append([]string(nil), st.DefaultPairIDs...)
	hostSyncPending := st.HostSyncPending

	if err := saveRelayPoolStateAtomic(poolPath, st); err != nil {
		a.relayPoolMu.Unlock()
		a.clientMu.Unlock()
		return FreeP2PSyncResult{}, err
	}
	a.relayPoolMu.Unlock()

	if profilesChanged {
		if err := saveRemoteProfilesAtomic(profilesPath, updatedProfiles); err != nil {
			a.clientMu.Unlock()
			return FreeP2PSyncResult{}, err
		}
		_ = a.reloadUpdatedActiveProfileLocked(updatedProfiles)
	}
	a.clientMu.Unlock()

	clientSnap, snapErr := a.GetRemoteClientSnapshot()
	if snapErr != nil {
		return FreeP2PSyncResult{}, snapErr
	}

	return FreeP2PSyncResult{
		Message:             formatFreeP2PSyncMessage(stats, hostSyncPending),
		UpdatedAt:           updatedAt,
		Added:               stats.Added,
		Updated:             stats.Updated,
		Removed:             stats.Removed,
		Unchanged:           stats.Unchanged,
		SyncedIDs:           stats.SyncedIDs,
		BoundProfilesCount:  stats.BoundProfilesCount,
		HostAutoAdded:       stats.HostAutoAdded,
		HostSyncPending:     hostSyncPending,
		HostRelayPoolIDs:    hostIDs,
		DefaultPairRelayIDs: pairIDs,
		RelayPool:           finalPool,
		ClientSnapshot:      clientSnap,
	}, nil
}

func (a *App) needsFreeP2PPresetBackfill() bool {
	if a == nil {
		return false
	}
	a.relayPoolMu.Lock()
	st, _, err := loadRelayPoolStateFromPath(a.relayPoolFilePath())
	a.relayPoolMu.Unlock()
	if err != nil {
		return false
	}
	return needsFreeP2PPresetBackfill(st)
}

func (a *App) runAutoBackfillFreeP2PPresets() bool {
	if a == nil || !a.needsFreeP2PPresetBackfill() {
		return false
	}
	res, err := a.SyncFreeP2PNodes()
	if err != nil {
		log.Printf("[free-p2p-backfill] 自动补全免费 P2P 节点 presetKey 失败（下次启动重试）: %v", err)
		return false
	}
	log.Printf("[free-p2p-backfill] 已自动合并免费 P2P 节点: %s", res.Message)
	return true
}

func (a *App) maybeAutoBackfillFreeP2PPresets() bool {
	if a == nil || a.usesCustomTestPipe() || strings.TrimSpace(a.stateDirOverride) != "" {
		return false
	}
	return a.runAutoBackfillFreeP2PPresets()
}

func (a *App) hasFreeP2PRelayNodes() bool {
	if a == nil {
		return false
	}
	a.relayPoolMu.Lock()
	st, _, err := loadRelayPoolStateFromPath(a.relayPoolFilePath())
	a.relayPoolMu.Unlock()
	if err != nil {
		return false
	}
	return hasFreeP2PRelayNodes(st)
}

func relayEntriesMatchIgnoringRedactedTokens(a, b []tunnel.RelayServerEntry, redacted bool) bool {
	na := tunnel.NormalizeRelayServerEntries(a, 34880)
	nb := tunnel.NormalizeRelayServerEntries(b, 34880)
	if len(na) != len(nb) {
		return false
	}
	for i := range na {
		if tunnel.CanonicalRelayAddrKey(na[i].Addr, 34880) != tunnel.CanonicalRelayAddrKey(nb[i].Addr, 34880) ||
			strings.TrimSpace(na[i].Name) != strings.TrimSpace(nb[i].Name) ||
			strings.TrimSpace(na[i].PresetKey) != strings.TrimSpace(nb[i].PresetKey) ||
			na[i].P2POnly != nb[i].P2POnly {
			return false
		}
		if !redacted && na[i].Token != nb[i].Token {
			return false
		}
	}
	return true
}

func (a *App) trySyncRunningHostFreeP2PQuietly(poolEntries []RelayPoolEntry, hostIDs []string, enabledNodes []normalizedFreeP2PNode) bool {
	if a == nil || strings.TrimSpace(a.pipeName) == "" {
		return false
	}
	if a.pipeName == tunnel.ControlPipeName && strings.TrimSpace(a.stateDirOverride) != "" {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	statusResp, err := tunnel.CallControlPipe(ctx, a.pipeName, tunnel.PipeRequest{Action: tunnel.PipeActionGetStatus})
	if err != nil && a.pipeName == tunnel.ControlPipeName && tunnel.StatusPipeName != "" {
		statusResp, err = tunnel.CallControlPipe(ctx, tunnel.StatusPipeName, tunnel.PipeRequest{Action: tunnel.PipeActionGetStatus})
	}
	if err != nil || !statusResp.OK || statusResp.Status == nil {
		return false
	}

	curCfg := statusResp.Status.Config
	effCur := tunnel.ResolveEffectiveRelayEntries(curCfg.RelayServers, curCfg.ServerAddr, curCfg.ServerToken, curCfg.Token, 34880)
	activeRelays := effCur
	redacted := statusResp.Status.SecretsRedacted
	changed := false

	if nextRelays, merged := tunnel.MergeFreeP2PIntoRelayEntries(effCur, enabledNodes); merged {
		applyCfg, normErr := tunnel.ApplyRelayServersToServiceConfig(curCfg, nextRelays)
		if normErr == nil {
			var preserveRelays []string
			if redacted {
				for _, e := range effCur {
					if !tunnel.IsFreeP2PRelayServerEntry(e) && strings.TrimSpace(e.Token) == "" {
						preserveRelays = append(preserveRelays, e.Addr)
					}
				}
			}
			// Never call execAdminPipeAction here so background sync never prompts UAC/sudo.
			applyResp, applyErr := tunnel.CallControlPipe(ctx, a.pipeName, tunnel.PipeRequest{
				Action:                   tunnel.PipeActionApplyConfig,
				Config:                   &applyCfg,
				PreserveEmptyToken:       redacted,
				PreserveEmptyServerToken: false,
				PreserveEmptyRelayAddrs:  preserveRelays,
			})
			if applyErr == nil && applyResp.OK && applyResp.Status != nil {
				activeRelays = tunnel.ResolveEffectiveRelayEntries(
					applyResp.Status.Config.RelayServers,
					applyResp.Status.Config.ServerAddr,
					applyResp.Status.Config.ServerToken,
					applyResp.Status.Config.Token,
					34880,
				)
				redacted = applyResp.Status.SecretsRedacted
				changed = true
			}
		}
	}

	// If the background service already runs the exact same relay set selected in hostRelayIds
	// (either just hot-applied above or synced independently by the service itself), clear stale HostSyncPending.
	poolPath := a.relayPoolFilePath()
	expectedRelays, _ := expandPoolIDsToRelayServers(poolEntries, hostIDs)
	if len(expectedRelays) > 0 && relayEntriesMatchIgnoringRedactedTokens(expectedRelays, activeRelays, redacted) {
		a.relayPoolMu.Lock()
		st, _, loadErr := loadRelayPoolStateFromPath(poolPath)
		if loadErr == nil && st.HostSyncPending {
			st.HostSyncPending = false
			if saveErr := saveRelayPoolStateAtomic(poolPath, st); saveErr == nil {
				changed = true
			}
		}
		a.relayPoolMu.Unlock()
	}
	return changed
}

func (a *App) runPeriodicFreeP2PSyncOnce() (FreeP2PSyncResult, bool, error) {
	if a == nil || a.quitting.Load() || !a.hasFreeP2PRelayNodes() {
		return FreeP2PSyncResult{}, false, nil
	}
	res, err := a.SyncFreeP2PNodes()
	if err != nil {
		return FreeP2PSyncResult{}, true, err
	}
	enabledNodes := make([]normalizedFreeP2PNode, 0, len(res.RelayPool))
	for _, e := range res.RelayPool {
		if isFreeP2PRelayEntry(e) {
			enabledNodes = append(enabledNodes, normalizedFreeP2PNode{
				PresetKey: strings.TrimSpace(e.PresetKey),
				Name:      strings.TrimSpace(e.Name),
				Addr:      strings.TrimSpace(e.Addr),
				AddrKey:   canonicalRelayAddrKey(e.Addr, 34880),
				Token:     e.Token,
				P2POnly:   e.P2POnly,
			})
		}
	}
	hostUpdated := a.trySyncRunningHostFreeP2PQuietly(res.RelayPool, res.HostRelayPoolIDs, enabledNodes)
	if hostUpdated {
		a.relayPoolMu.Lock()
		if st, _, loadErr := loadRelayPoolStateFromPath(a.relayPoolFilePath()); loadErr == nil {
			res.HostSyncPending = st.HostSyncPending
		}
		a.relayPoolMu.Unlock()
	}
	if a.ctx != nil && (res.Added > 0 || res.Updated > 0 || res.Removed > 0 || hostUpdated) {
		runtime.EventsEmit(a.ctx, "ldq:dashboard-refresh", true)
		runtime.EventsEmit(a.ctx, "ldq:remote-hosts-updated", res.ClientSnapshot)
	}
	return res, true, nil
}

func (a *App) freeP2PAutoSyncLoop(ctx context.Context) {
	if a == nil || a.usesCustomTestPipe() || strings.TrimSpace(a.stateDirOverride) != "" {
		return
	}
	first := true
	for {
		var delay time.Duration
		if first {
			first = false
			delay = nextFreeP2PAutoSyncDelay(tunnel.FreeP2PAutoSyncStartupBase, tunnel.FreeP2PAutoSyncStartupJitter)
		} else {
			delay = nextFreeP2PAutoSyncDelay(freeP2PAutoSyncBaseInterval, freeP2PAutoSyncMaxJitter)
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		if a.quitting.Load() {
			return
		}
		res, ran, err := a.runPeriodicFreeP2PSyncOnce()
		if !ran {
			continue
		}
		if err != nil {
			log.Printf("[free-p2p-sync] 定时自动同步失败: %v", err)
			continue
		}
		if res.Added > 0 || res.Updated > 0 || res.Removed > 0 {
			log.Printf("[free-p2p-sync] 定时自动同步完成: %s", res.Message)
		}
	}
}
