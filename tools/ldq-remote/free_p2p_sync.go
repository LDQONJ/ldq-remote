//go:build windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const defaultFreeP2PNodesURL = "https://p2p-nodes.pages.dev/free-p2p-nodes.json"

const maxFreeP2PManifestBytes = 1 << 20 // 1 MiB safety limit

// FreeP2PNodeSpec describes a single managed free P2P node in the cloud manifest JSON.
type FreeP2PNodeSpec struct {
	PresetKey string `json:"presetKey"`
	Name      string `json:"name"`
	Addr      string `json:"addr"`
	Token     string `json:"token,omitempty"`
	P2POnly   *bool  `json:"p2pOnly,omitempty"`
	Enabled   *bool  `json:"enabled,omitempty"`
}

// FreeP2PNodesManifest is the remote JSON schema fetched when syncing LDQ free P2P nodes.
type FreeP2PNodesManifest struct {
	SchemaVersion int               `json:"schemaVersion"`
	UpdatedAt     string            `json:"updatedAt,omitempty"`
	Nodes         []FreeP2PNodeSpec `json:"nodes"`
}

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

type normalizedFreeP2PNode struct {
	PresetKey string
	Name      string
	Addr      string
	AddrKey   string
	Token     string
	P2POnly   bool
}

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
	return host == "github.com" || host == "raw.githubusercontent.com" || host == "gist.githubusercontent.com"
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
	var manifest FreeP2PNodesManifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return nil, "", fmt.Errorf("解析免费 P2P 节点清单失败: %w", err)
	}
	if manifest.SchemaVersion != 0 && manifest.SchemaVersion != 1 {
		return nil, "", fmt.Errorf("不支持的免费 P2P 节点清单版本: %d", manifest.SchemaVersion)
	}

	enabled := make([]normalizedFreeP2PNode, 0, len(manifest.Nodes))
	disabledCount := 0
	seenKeys := make(map[string]bool, len(manifest.Nodes))
	seenAddrs := make(map[string]bool, len(manifest.Nodes))

	for _, item := range manifest.Nodes {
		isEnabled := item.Enabled == nil || *item.Enabled
		presetKey := strings.TrimSpace(item.PresetKey)
		if !isEnabled {
			if presetKey != "" {
				disabledCount++
			}
			continue
		}
		cleanAddr := strings.TrimSpace(item.Addr)
		addrKey := canonicalRelayAddrKey(cleanAddr, 34880)
		if addrKey == "" {
			continue
		}
		if presetKey == "" {
			presetKey = "addr:" + addrKey
		}
		if seenKeys[presetKey] || seenAddrs[addrKey] {
			continue
		}
		seenKeys[presetKey] = true
		seenAddrs[addrKey] = true

		cleanName := strings.TrimSpace(item.Name)
		if cleanName == "" {
			cleanName = "LDQ 免费 P2P 节点"
		}
		p2pOnly := item.P2POnly == nil || *item.P2POnly
		enabled = append(enabled, normalizedFreeP2PNode{
			PresetKey: presetKey,
			Name:      cleanName,
			Addr:      cleanAddr,
			AddrKey:   addrKey,
			Token:     strings.TrimSpace(item.Token),
			P2POnly:   p2pOnly,
		})
	}

	if len(enabled) == 0 && disabledCount == 0 {
		return nil, "", errors.New("云端免费 P2P 节点清单为空或未包含有效节点")
	}
	return enabled, strings.TrimSpace(manifest.UpdatedAt), nil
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

	// Remove previously synced cloud presets that are now disabled or removed upstream.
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

	if len(st.HostRelayIDs) == 0 && len(stats.SyncedIDs) > 0 {
		st.HostRelayIDs = append([]string(nil), stats.SyncedIDs...)
		stats.HostAutoAdded = true
		stats.HostTouched = true
	}
	if len(st.DefaultPairIDs) == 0 && len(stats.SyncedIDs) > 0 {
		st.DefaultPairIDs = append([]string(nil), stats.SyncedIDs...)
	}
	st.BootstrappedFromV1 = true
	if stats.HostTouched {
		st.HostSyncPending = true
	}

	syncedSet := make(map[string]bool, len(stats.SyncedIDs))
	for _, id := range stats.SyncedIDs {
		syncedSet[id] = true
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
	a.updateMu.Lock()
	prefs := a.loadUpdatePrefsLocked()
	mirrorPrefix := prefs.MirrorPrefix
	currentVer := stripVersionPrefix(appVersion)
	if currentVer == "" {
		currentVer = "0.1.0"
	}
	a.updateMu.Unlock()

	rawURL := a.effectiveFreeP2PNodesURL()
	fetchURL := resolveFreeP2PNodesFetchURL(rawURL, mirrorPrefix)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fetchURL, nil)
	if err != nil {
		return FreeP2PSyncResult{}, fmt.Errorf("构建免费 P2P 节点请求失败: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "ldq-remote/"+currentVer)

	resp, err := a.getUpdateHTTPClient(15 * time.Second).Do(req)
	if err != nil {
		if isPlaceholderHostError(rawURL) {
			return FreeP2PSyncResult{}, errors.New("免费 P2P 节点清单地址尚未配置（当前为占位地址 example.com）")
		}
		return FreeP2PSyncResult{}, fmt.Errorf("拉取免费 P2P 节点清单失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		if isPlaceholderHostError(rawURL) {
			return FreeP2PSyncResult{}, fmt.Errorf("免费 P2P 节点清单地址尚未配置（HTTP %d）", resp.StatusCode)
		}
		return FreeP2PSyncResult{}, fmt.Errorf("获取免费 P2P 节点清单失败 (HTTP %d)", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxFreeP2PManifestBytes))
	if err != nil {
		return FreeP2PSyncResult{}, fmt.Errorf("读取免费 P2P 节点清单失败: %w", err)
	}
	enabledNodes, updatedAt, err := parseFreeP2PNodesManifest(body)
	if err != nil {
		return FreeP2PSyncResult{}, err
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
