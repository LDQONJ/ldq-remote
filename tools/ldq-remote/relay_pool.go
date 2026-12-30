package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	tunnel "com.ldq/ldq-tunnel"
)

const relayPoolFileName = "relay_pool.json"

const (
	FreeP2PRelayGroupID   = "__ldq_free_p2p__"
	FreeP2PRelayGroupName = "LDQ免费P2P节点"
)

func isFreeP2PRelayEntry(e RelayPoolEntry) bool {
	return strings.TrimSpace(e.PresetKey) != ""
}

func expandPoolIDsWithFreeGroup(pool []RelayPoolEntry, ids []string) []string {
	if len(ids) == 0 {
		return nil
	}
	validSet := make(map[string]bool, len(pool))
	freeIDs := make([]string, 0)
	freeSet := make(map[string]bool)
	for _, e := range pool {
		validSet[e.ID] = true
		if isFreeP2PRelayEntry(e) {
			freeIDs = append(freeIDs, e.ID)
			freeSet[e.ID] = true
		}
	}
	hasAnyFree := false
	for _, rawID := range ids {
		id := strings.TrimSpace(rawID)
		if id == FreeP2PRelayGroupID || freeSet[id] {
			hasAnyFree = true
			break
		}
	}
	out := make([]string, 0, len(ids)+len(freeIDs))
	seen := make(map[string]bool, len(ids)+len(freeIDs))
	appendAllFree := func() {
		for _, fid := range freeIDs {
			if !seen[fid] {
				seen[fid] = true
				out = append(out, fid)
			}
		}
	}
	for _, rawID := range ids {
		id := strings.TrimSpace(rawID)
		if id == "" {
			continue
		}
		if id == FreeP2PRelayGroupID {
			appendAllFree()
			continue
		}
		if validSet[id] && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	if hasAnyFree {
		appendAllFree()
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func collapseViewerRelayPoolEntries(entries []RelayPoolEntry) []viewerRelayPoolEntry {
	freeAllP2POnly := true
	hasFree := false
	for _, e := range entries {
		if isFreeP2PRelayEntry(e) {
			hasFree = true
			if !e.P2POnly {
				freeAllP2POnly = false
			}
		}
	}
	out := make([]viewerRelayPoolEntry, 0, len(entries))
	emittedFree := false
	for _, e := range entries {
		if isFreeP2PRelayEntry(e) {
			if hasFree && !emittedFree {
				emittedFree = true
				out = append(out, viewerRelayPoolEntry{
					ID:      FreeP2PRelayGroupID,
					Name:    FreeP2PRelayGroupName,
					Addr:    "",
					P2POnly: freeAllP2POnly,
				})
			}
			continue
		}
		out = append(out, viewerRelayPoolEntry{
			ID:      e.ID,
			Name:    e.Name,
			Addr:    e.Addr,
			P2POnly: e.P2POnly,
		})
	}
	return out
}

func collapseViewerRelayPoolIDs(pool []RelayPoolEntry, ids []string) []string {
	if len(ids) == 0 {
		return nil
	}
	freeSet := make(map[string]bool)
	for _, e := range pool {
		if isFreeP2PRelayEntry(e) {
			freeSet[e.ID] = true
		}
	}
	out := make([]string, 0, len(ids))
	seen := make(map[string]bool, len(ids))
	for _, rawID := range ids {
		id := strings.TrimSpace(rawID)
		if id == "" {
			continue
		}
		if id == FreeP2PRelayGroupID || freeSet[id] {
			if !seen[FreeP2PRelayGroupID] {
				seen[FreeP2PRelayGroupID] = true
				out = append(out, FreeP2PRelayGroupID)
			}
			continue
		}
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// RelayPoolEntry defines a named relay node managed in global Settings and referenced
// by immutable ID from Host service config, saved remote device profiles, and PIN pairing.
type RelayPoolEntry struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Addr            string `json:"addr"`
	Token           string `json:"token,omitempty"`
	TokenConfigured bool   `json:"tokenConfigured,omitempty"`
	PresetKey       string `json:"presetKey,omitempty"`
	P2POnly         bool   `json:"p2pOnly,omitempty"`
}

// SaveRelayPoolEntryRequest is sent by the Windows UI to create or update a global relay node.
type SaveRelayPoolEntryRequest struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Addr         string `json:"addr"`
	Token        string `json:"token"`
	KeepOldToken bool   `json:"keepOldToken,omitempty"`
}

// RelayPoolMutationResult returns the updated relay pool state and synced snapshots after a pool mutation.
type RelayPoolMutationResult struct {
	Entry           RelayPoolEntry       `json:"entry,omitempty"`
	RelayPool       []RelayPoolEntry     `json:"relayPool"`
	HostSyncPending bool                 `json:"hostSyncPending"`
	ClientSnapshot  RemoteClientSnapshot `json:"clientSnapshot"`
}

type relayPoolDiskState struct {
	Entries            []RelayPoolEntry `json:"entries"`
	HostRelayIDs       []string         `json:"hostRelayIds,omitempty"`
	DefaultPairIDs     []string         `json:"defaultPairIds,omitempty"`
	BootstrappedFromV1 bool             `json:"bootstrappedFromV1,omitempty"`
	HostSyncPending    bool             `json:"hostSyncPending,omitempty"`
	AutoBootstrapDone  bool             `json:"autoBootstrapDone,omitempty"`
}

func newRandomRelayPoolID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err == nil {
		return "relay-" + hex.EncodeToString(b[:])
	}
	return fmt.Sprintf("relay-%d", time.Now().UnixNano())
}

func canonicalRelayAddrKey(rawAddr string, defaultPort int) string {
	merged := tunnel.MergeJNIServerAddr(strings.TrimSpace(rawAddr), defaultPort)
	if merged == "" {
		return ""
	}
	if idx := strings.IndexByte(merged, ','); idx >= 0 {
		merged = merged[:idx]
	}
	return strings.ToLower(strings.TrimSpace(merged))
}

func stripDefaultPortDisplay(raw string) string {
	clean := strings.TrimSpace(raw)
	if clean == "" {
		return ""
	}
	if h, p, err := net.SplitHostPort(clean); err == nil {
		if p == "34880" || p == "" {
			return h
		}
		return clean
	}
	return clean
}

func suggestRelayEntryName(rawAddr, sourceHost string, usedNames map[string]bool) string {
	cleanAddr := strings.TrimSpace(rawAddr)
	hostPart := cleanAddr
	if h, _, err := net.SplitHostPort(cleanAddr); err == nil && h != "" {
		hostPart = h
	}
	hostPart = strings.TrimPrefix(strings.TrimSuffix(hostPart, "]"), "[")

	base := hostPart
	if ip := net.ParseIP(hostPart); ip == nil {
		// Domain name: take the first label when descriptive (e.g. "relay-gz2.example.com" -> "relay-gz2").
		if dot := strings.IndexByte(hostPart, '.'); dot > 1 {
			base = hostPart[:dot]
		}
	}
	if base == "" {
		base = strings.TrimSpace(sourceHost)
	}
	if base == "" {
		base = "中转节点"
	}
	if len([]rune(base)) > 24 {
		base = string([]rune(base)[:24])
	}
	cand := base
	n := 2
	for usedNames[strings.ToLower(cand)] {
		cand = fmt.Sprintf("%s (%d)", base, n)
		n++
	}
	usedNames[strings.ToLower(cand)] = true
	return cand
}

func normalizeRelayPoolEntries(entries []RelayPoolEntry) []RelayPoolEntry {
	out := make([]RelayPoolEntry, 0, len(entries))
	seenIDs := make(map[string]bool, len(entries))
	seenAddrs := make(map[string]bool, len(entries))
	seenPresets := make(map[string]bool, len(entries))
	usedNames := make(map[string]bool, len(entries))
	for _, e := range entries {
		cleanAddr := strings.TrimSpace(e.Addr)
		if cleanAddr == "" {
			continue
		}
		key := canonicalRelayAddrKey(cleanAddr, 34880)
		if key == "" || seenAddrs[key] {
			continue
		}
		seenAddrs[key] = true
		id := strings.TrimSpace(e.ID)
		if id == "" || seenIDs[id] {
			id = newRandomRelayPoolID()
		}
		seenIDs[id] = true
		name := strings.TrimSpace(e.Name)
		if name == "" {
			name = suggestRelayEntryName(cleanAddr, "", usedNames)
		} else {
			usedNames[strings.ToLower(name)] = true
		}
		presetKey := strings.TrimSpace(e.PresetKey)
		if presetKey != "" {
			if seenPresets[presetKey] {
				presetKey = ""
			} else {
				seenPresets[presetKey] = true
			}
		}
		tok := e.Token
		out = append(out, RelayPoolEntry{
			ID:              id,
			Name:            name,
			Addr:            cleanAddr,
			Token:           tok,
			TokenConfigured: e.TokenConfigured && strings.TrimSpace(tok) == "",
			PresetKey:       presetKey,
			P2POnly:         e.P2POnly,
		})
	}
	return out
}

func filterValidRelayIDs(ids []string, pool []RelayPoolEntry) []string {
	valid := make(map[string]bool, len(pool))
	for _, e := range pool {
		valid[e.ID] = true
	}
	seen := make(map[string]bool, len(ids))
	out := make([]string, 0, len(ids))
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		if id != "" && valid[id] && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

func loadRelayPoolStateFromPath(path string) (relayPoolDiskState, bool, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return relayPoolDiskState{}, false, nil
		}
		return relayPoolDiskState{}, false, err
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return relayPoolDiskState{}, true, nil
	}
	var st relayPoolDiskState
	if err := json.Unmarshal(raw, &st); err != nil {
		return relayPoolDiskState{}, false, err
	}
	needsResave := false
	for i := range st.Entries {
		plain, wasPlain, decErr := unprotectProfileSecret(st.Entries[i].Token)
		if decErr != nil {
			return relayPoolDiskState{}, false, fmt.Errorf("解密中转服务器列表密钥失败: %w", decErr)
		}
		if wasPlain && plain != "" {
			needsResave = true
		}
		st.Entries[i].Token = plain
	}
	st.Entries = normalizeRelayPoolEntries(st.Entries)
	st.HostRelayIDs = filterValidRelayIDs(st.HostRelayIDs, st.Entries)
	st.DefaultPairIDs = filterValidRelayIDs(st.DefaultPairIDs, st.Entries)
	if needsResave {
		_ = saveRelayPoolStateAtomic(path, st)
	}
	return st, true, nil
}

func saveRelayPoolStateAtomic(path string, st relayPoolDiskState) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	disk := relayPoolDiskState{
		Entries:            make([]RelayPoolEntry, 0, len(st.Entries)),
		HostRelayIDs:       filterValidRelayIDs(st.HostRelayIDs, st.Entries),
		DefaultPairIDs:     filterValidRelayIDs(st.DefaultPairIDs, st.Entries),
		BootstrappedFromV1: st.BootstrappedFromV1,
		HostSyncPending:    st.HostSyncPending,
		AutoBootstrapDone:  st.AutoBootstrapDone,
	}
	normEntries := normalizeRelayPoolEntries(st.Entries)
	for _, e := range normEntries {
		enc, err := protectProfileSecret(e.Token)
		if err != nil {
			return fmt.Errorf("加密中转服务器列表密钥失败: %w", err)
		}
		e.Token = enc
		disk.Entries = append(disk.Entries, e)
	}
	data, err := json.MarshalIndent(disk, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return tunnel.RestrictFileToCurrentUserAndAdmins(path)
}

func (a *App) relayPoolFilePath() string {
	return filepath.Join(a.resolveClientStateDir(), relayPoolFileName)
}

func (a *App) ensureRelayPoolBootstrapped(svcCfg *tunnel.ServiceConfig, secretsRedacted bool) (relayPoolDiskState, error) {
	poolPath := a.relayPoolFilePath()
	profilesPath := a.clientProfilesFilePath()

	a.clientMu.Lock()
	defer a.clientMu.Unlock()
	a.relayPoolMu.Lock()
	defer a.relayPoolMu.Unlock()

	st, _, err := loadRelayPoolStateFromPath(poolPath)
	if err != nil {
		return relayPoolDiskState{}, err
	}
	profiles, profErr := loadRemoteProfilesFromPath(profilesPath)
	if profErr != nil {
		profiles = nil
	}

	dirtyPool := false
	dirtyProfiles := false
	usedNames := make(map[string]bool, len(st.Entries))
	byKeyIdx := make(map[string]int, len(st.Entries))
	for i, e := range st.Entries {
		usedNames[strings.ToLower(e.Name)] = true
		byKeyIdx[canonicalRelayAddrKey(e.Addr, 34880)] = i
	}

	upsertSeed := func(seedName, addr, tok string, redactedCfg bool, fallbackHost, presetKey string, p2pOnly bool) string {
		cleanAddr := strings.TrimSpace(addr)
		key := canonicalRelayAddrKey(cleanAddr, 34880)
		if key == "" {
			return ""
		}
		cleanPreset := strings.TrimSpace(presetKey)
		if idx, exists := byKeyIdx[key]; exists {
			cur := &st.Entries[idx]
			if tok != "" && cur.Token == "" {
				cur.Token = tok
				cur.TokenConfigured = false
				dirtyPool = true
			} else if redactedCfg && cur.Token == "" && !cur.TokenConfigured {
				cur.TokenConfigured = true
				dirtyPool = true
			}
			if cleanPreset != "" && strings.TrimSpace(cur.PresetKey) == "" {
				cur.PresetKey = cleanPreset
				dirtyPool = true
			}
			if p2pOnly && !cur.P2POnly {
				cur.P2POnly = true
				dirtyPool = true
			}
			return cur.ID
		}
		name := strings.TrimSpace(seedName)
		if name == "" {
			name = suggestRelayEntryName(cleanAddr, fallbackHost, usedNames)
		} else {
			usedNames[strings.ToLower(name)] = true
		}
		entry := RelayPoolEntry{
			ID:              newRandomRelayPoolID(),
			Name:            name,
			Addr:            cleanAddr,
			Token:           tok,
			TokenConfigured: redactedCfg && strings.TrimSpace(tok) == "",
			PresetKey:       cleanPreset,
			P2POnly:         p2pOnly,
		}
		byKeyIdx[key] = len(st.Entries)
		st.Entries = append(st.Entries, entry)
		dirtyPool = true
		return entry.ID
	}

	var svcRelays []tunnel.RelayServerEntry
	if svcCfg != nil {
		if len(svcCfg.RelayServers) > 0 {
			svcRelays = svcCfg.RelayServers
		} else if strings.TrimSpace(svcCfg.ServerAddr) != "" {
			svcRelays = tunnel.ResolveEffectiveRelayEntries(nil, svcCfg.ServerAddr, svcCfg.ServerToken, "", 34880)
		}
	}

	if !st.BootstrappedFromV1 {
		for _, r := range svcRelays {
			if id := upsertSeed(r.Name, r.Addr, r.Token, secretsRedacted && r.TokenConfigured, "本机服务", r.PresetKey, r.P2POnly); id != "" {
				st.HostRelayIDs = append(st.HostRelayIDs, id)
			}
		}
		for i := range profiles {
			p := &profiles[i]
			if len(p.RelayPoolIDs) > 0 {
				continue
			}
			pRelays := p.RelayServers
			if len(pRelays) == 0 && strings.TrimSpace(p.TunnelServer) != "" {
				pRelays = tunnel.ResolveEffectiveRelayEntries(nil, p.TunnelServer, p.TunnelServerToken, "", p.TunnelPort)
			}
			var ids []string
			for _, r := range pRelays {
				if id := upsertSeed(r.Name, r.Addr, r.Token, false, p.Name, r.PresetKey, r.P2POnly); id != "" {
					ids = append(ids, id)
				}
			}
			ids = filterValidRelayIDs(ids, st.Entries)
			if len(ids) > 0 {
				p.RelayPoolIDs = ids
				dirtyProfiles = true
			}
		}
		if len(st.DefaultPairIDs) == 0 && len(st.Entries) > 0 {
			for _, e := range st.Entries {
				st.DefaultPairIDs = append(st.DefaultPairIDs, e.ID)
			}
		}
		st.HostRelayIDs = filterValidRelayIDs(st.HostRelayIDs, st.Entries)
		st.DefaultPairIDs = filterValidRelayIDs(st.DefaultPairIDs, st.Entries)
		st.BootstrappedFromV1 = true
		dirtyPool = true
	} else if len(svcRelays) > 0 && !st.HostSyncPending {
		// Keep HostRelayIDs synchronized with active ServiceConfig relays without dropping user names
		// or reverting pending node-pool edits waiting to be applied to the host service.
		var syncedHostIDs []string
		for _, r := range svcRelays {
			key := canonicalRelayAddrKey(r.Addr, 34880)
			if idx, ok := byKeyIdx[key]; ok {
				cur := &st.Entries[idx]
				if cp := strings.TrimSpace(r.PresetKey); cp != "" && strings.TrimSpace(cur.PresetKey) == "" {
					cur.PresetKey = cp
					dirtyPool = true
				}
				if r.P2POnly && !cur.P2POnly {
					cur.P2POnly = true
					dirtyPool = true
				}
				syncedHostIDs = append(syncedHostIDs, cur.ID)
			} else if id := upsertSeed(r.Name, r.Addr, r.Token, secretsRedacted && r.TokenConfigured, "本机服务", r.PresetKey, r.P2POnly); id != "" {
				syncedHostIDs = append(syncedHostIDs, id)
			}
		}
		syncedHostIDs = filterValidRelayIDs(syncedHostIDs, st.Entries)
		if !stringSlicesEqual(syncedHostIDs, st.HostRelayIDs) {
			st.HostRelayIDs = syncedHostIDs
			dirtyPool = true
		}
		if len(st.DefaultPairIDs) == 0 && len(syncedHostIDs) > 0 {
			st.DefaultPairIDs = append([]string(nil), syncedHostIDs...)
			dirtyPool = true
		}
	}
	if len(svcRelays) > 0 && !st.AutoBootstrapDone {
		st.AutoBootstrapDone = true
		dirtyPool = true
	}

	if len(profiles) > 0 && len(st.Entries) > 0 {
		if syncedProfiles, changed := backfillPoolNamesIntoProfiles(st.Entries, profiles); changed {
			profiles = syncedProfiles
			dirtyProfiles = true
		}
	}

	if dirtyPool {
		if err := saveRelayPoolStateAtomic(poolPath, st); err != nil {
			return st, err
		}
	}
	if dirtyProfiles {
		_ = saveRemoteProfilesAtomic(profilesPath, profiles)
	}
	return st, nil
}

func stringSlicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func expandPoolIDsToRelayServers(pool []RelayPoolEntry, ids []string) ([]tunnel.RelayServerEntry, []string) {
	byID := make(map[string]RelayPoolEntry, len(pool))
	for _, e := range pool {
		byID[e.ID] = e
	}
	resolvedIDs := expandPoolIDsWithFreeGroup(pool, ids)
	seenIDs := make(map[string]bool, len(resolvedIDs))
	seenKeys := make(map[string]bool, len(resolvedIDs))
	outRelays := make([]tunnel.RelayServerEntry, 0, len(resolvedIDs))
	outIDs := make([]string, 0, len(resolvedIDs))
	for _, id := range resolvedIDs {
		if id == "" || seenIDs[id] {
			continue
		}
		entry, ok := byID[id]
		if !ok {
			continue
		}
		seenIDs[id] = true
		outIDs = append(outIDs, id)
		key := canonicalRelayAddrKey(entry.Addr, 34880)
		if key != "" && !seenKeys[key] {
			seenKeys[key] = true
			outRelays = append(outRelays, tunnel.RelayServerEntry{
				Name:            entry.Name,
				Addr:            entry.Addr,
				Token:           entry.Token,
				TokenConfigured: entry.TokenConfigured && strings.TrimSpace(entry.Token) == "",
				PresetKey:       entry.PresetKey,
				P2POnly:         entry.P2POnly,
			})
		}
	}
	return outRelays, outIDs
}

func ensurePoolEntriesForRelaysLocked(st *relayPoolDiskState, entries []tunnel.RelayServerEntry, sourceHost string) ([]string, bool) {
	usedNames := make(map[string]bool, len(st.Entries))
	byKeyIdx := make(map[string]int, len(st.Entries))
	for i, e := range st.Entries {
		usedNames[strings.ToLower(e.Name)] = true
		byKeyIdx[canonicalRelayAddrKey(e.Addr, 34880)] = i
	}
	changed := false
	matchedIDs := make([]string, 0, len(entries))
	for _, re := range entries {
		cleanAddr := strings.TrimSpace(re.Addr)
		key := canonicalRelayAddrKey(cleanAddr, 34880)
		if key == "" {
			continue
		}
		if idx, exists := byKeyIdx[key]; exists {
			cur := &st.Entries[idx]
			if re.Token != "" && cur.Token != re.Token {
				cur.Token = re.Token
				cur.TokenConfigured = false
				changed = true
			}
			if cp := strings.TrimSpace(re.PresetKey); cp != "" && strings.TrimSpace(cur.PresetKey) == "" {
				cur.PresetKey = cp
				changed = true
			}
			if re.P2POnly && !cur.P2POnly {
				cur.P2POnly = true
				changed = true
			}
			matchedIDs = append(matchedIDs, cur.ID)
		} else {
			name := strings.TrimSpace(re.Name)
			if name == "" {
				name = suggestRelayEntryName(cleanAddr, sourceHost, usedNames)
			} else {
				usedNames[strings.ToLower(name)] = true
			}
			created := RelayPoolEntry{
				ID:        newRandomRelayPoolID(),
				Name:      name,
				Addr:      cleanAddr,
				Token:     re.Token,
				PresetKey: strings.TrimSpace(re.PresetKey),
				P2POnly:   re.P2POnly,
			}
			byKeyIdx[key] = len(st.Entries)
			st.Entries = append(st.Entries, created)
			matchedIDs = append(matchedIDs, created.ID)
			changed = true
		}
	}
	st.BootstrappedFromV1 = true
	return filterValidRelayIDs(matchedIDs, st.Entries), changed
}

func enrichRelayEntriesFromPool(pool []RelayPoolEntry, entries []tunnel.RelayServerEntry, poolIDs []string, defPort int) ([]tunnel.RelayServerEntry, bool) {
	if len(pool) == 0 || len(entries) == 0 {
		return entries, false
	}
	poolByKey := make(map[string]RelayPoolEntry, len(pool))
	entryByID := make(map[string]RelayPoolEntry, len(pool))
	for _, e := range pool {
		entryByID[e.ID] = e
		if k := canonicalRelayAddrKey(e.Addr, 34880); k != "" {
			if _, exists := poolByKey[k]; !exists {
				poolByKey[k] = e
			}
		}
	}
	boundByKey := make(map[string]RelayPoolEntry, len(poolIDs))
	for _, id := range poolIDs {
		if e, ok := entryByID[id]; ok {
			if k := canonicalRelayAddrKey(e.Addr, 34880); k != "" {
				boundByKey[k] = e
			}
		}
	}
	out := append([]tunnel.RelayServerEntry(nil), entries...)
	changed := false
	for j := range out {
		k := canonicalRelayAddrKey(out[j].Addr, defPort)
		if k == "" {
			continue
		}
		pe, ok := boundByKey[k]
		if !ok {
			pe, ok = poolByKey[k]
		}
		if !ok {
			continue
		}
		if wantName := strings.TrimSpace(pe.Name); wantName != "" && strings.TrimSpace(out[j].Name) != wantName {
			out[j].Name = wantName
			changed = true
		}
		if wantPreset := strings.TrimSpace(pe.PresetKey); wantPreset != "" && strings.TrimSpace(out[j].PresetKey) != wantPreset {
			out[j].PresetKey = wantPreset
			changed = true
		}
		if pe.P2POnly && !out[j].P2POnly {
			out[j].P2POnly = true
			changed = true
		}
	}
	if !changed {
		return entries, false
	}
	return out, true
}

func backfillPoolNamesIntoProfiles(pool []RelayPoolEntry, profiles []RemoteHostProfile) ([]RemoteHostProfile, bool) {
	if len(pool) == 0 || len(profiles) == 0 {
		return profiles, false
	}
	changed := false
	out := make([]RemoteHostProfile, len(profiles))
	for i, p := range profiles {
		if len(p.RelayServers) == 0 {
			out[i] = p
			continue
		}
		if relaysCopy, profChanged := enrichRelayEntriesFromPool(pool, p.RelayServers, p.RelayPoolIDs, p.TunnelPort); profChanged {
			p.RelayServers = relaysCopy
			changed = true
		}
		out[i] = p
	}
	return out, changed
}

func propagatePoolToProfilesList(pool []RelayPoolEntry, profiles []RemoteHostProfile) ([]RemoteHostProfile, bool) {
	changed := false
	out := make([]RemoteHostProfile, 0, len(profiles))
	for _, p := range profiles {
		if len(p.RelayPoolIDs) > 0 {
			relays, validIDs := expandPoolIDsToRelayServers(pool, p.RelayPoolIDs)
			nextSrv := tunnel.RelayServerAddrsString(relays, p.TunnelPort)
			if !stringSlicesEqual(validIDs, p.RelayPoolIDs) || !relaySlicesEqual(relays, p.RelayServers) || nextSrv != p.TunnelServer {
				p.RelayPoolIDs = validIDs
				p.RelayServers = relays
				p.TunnelServer = nextSrv
				p = normalizeRemoteProfile(p)
				changed = true
			}
		}
		out = append(out, p)
	}
	return out, changed
}

func relaySlicesEqual(a, b []tunnel.RelayServerEntry) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Name != b[i].Name ||
			a[i].Addr != b[i].Addr ||
			a[i].Token != b[i].Token ||
			a[i].TokenConfigured != b[i].TokenConfigured ||
			a[i].PresetKey != b[i].PresetKey ||
			a[i].P2POnly != b[i].P2POnly {
			return false
		}
	}
	return true
}

func (a *App) SaveRelayPoolEntry(req SaveRelayPoolEntryRequest) (RelayPoolMutationResult, error) {
	reqID := strings.TrimSpace(req.ID)
	if reqID == FreeP2PRelayGroupID {
		return RelayPoolMutationResult{}, errors.New("LDQ免费P2P节点不支持编辑")
	}
	cleanName := strings.TrimSpace(req.Name)
	cleanAddr := strings.TrimSpace(req.Addr)
	if cleanName == "" {
		return RelayPoolMutationResult{}, errors.New("请填写中转服务器名称标签")
	}
	if cleanAddr == "" {
		return RelayPoolMutationResult{}, errors.New("请填写中转服务器地址")
	}
	addrKey := canonicalRelayAddrKey(cleanAddr, 34880)
	if addrKey == "" {
		return RelayPoolMutationResult{}, errors.New("中转服务器地址格式无效")
	}

	poolPath := a.relayPoolFilePath()
	profilesPath := a.clientProfilesFilePath()
	stateDir := a.resolveClientStateDir()

	var (
		savedEntry  RelayPoolEntry
		finalPool   []RelayPoolEntry
		hostTouched bool
	)

	a.clientMu.Lock()
	profiles, loadErr := loadRemoteProfilesFromPath(profilesPath)
	if loadErr != nil {
		a.clientMu.Unlock()
		return RelayPoolMutationResult{}, loadErr
	}

	a.relayPoolMu.Lock()
	st, _, poolErr := loadRelayPoolStateFromPath(poolPath)
	if poolErr != nil {
		a.relayPoolMu.Unlock()
		a.clientMu.Unlock()
		return RelayPoolMutationResult{}, poolErr
	}

	editIdx := -1
	for i, e := range st.Entries {
		if reqID != "" && e.ID == reqID {
			if isFreeP2PRelayEntry(e) {
				a.relayPoolMu.Unlock()
				a.clientMu.Unlock()
				return RelayPoolMutationResult{}, errors.New("LDQ免费P2P节点不支持编辑")
			}
			editIdx = i
			continue
		}
		if canonicalRelayAddrKey(e.Addr, 34880) == addrKey {
			a.relayPoolMu.Unlock()
			a.clientMu.Unlock()
			return RelayPoolMutationResult{}, fmt.Errorf("中转服务器地址 %s 已存在（名称：%s）", cleanAddr, e.Name)
		}
	}

	if editIdx >= 0 {
		prev := st.Entries[editIdx]
		tok := req.Token
		tokCfg := false
		if req.KeepOldToken && strings.TrimSpace(req.Token) == "" {
			tok = prev.Token
			tokCfg = prev.TokenConfigured && strings.TrimSpace(tok) == "" && canonicalRelayAddrKey(prev.Addr, 34880) == addrKey
		}
		savedEntry = RelayPoolEntry{
			ID:              prev.ID,
			Name:            cleanName,
			Addr:            cleanAddr,
			Token:           tok,
			TokenConfigured: tokCfg,
			PresetKey:       prev.PresetKey,
			P2POnly:         prev.P2POnly,
		}
		st.Entries[editIdx] = savedEntry
		for _, hid := range st.HostRelayIDs {
			if hid == savedEntry.ID && (prev.Name != savedEntry.Name || prev.Addr != savedEntry.Addr || prev.Token != savedEntry.Token || prev.TokenConfigured != savedEntry.TokenConfigured) {
				hostTouched = true
				st.HostSyncPending = true
				break
			}
		}
	} else {
		savedEntry = RelayPoolEntry{
			ID:    newRandomRelayPoolID(),
			Name:  cleanName,
			Addr:  cleanAddr,
			Token: req.Token,
		}
		st.Entries = append(st.Entries, savedEntry)
		if !st.BootstrappedFromV1 {
			st.DefaultPairIDs = append(st.DefaultPairIDs, savedEntry.ID)
		}
	}
	st.BootstrappedFromV1 = true
	st.Entries = normalizeRelayPoolEntries(st.Entries)
	for _, e := range st.Entries {
		if e.ID == savedEntry.ID {
			savedEntry = e
			break
		}
	}
	finalPool = append([]RelayPoolEntry(nil), st.Entries...)
	if err := saveRelayPoolStateAtomic(poolPath, st); err != nil {
		a.relayPoolMu.Unlock()
		a.clientMu.Unlock()
		return RelayPoolMutationResult{}, err
	}
	a.relayPoolMu.Unlock()

	if updatedProfiles, changed := propagatePoolToProfilesList(finalPool, profiles); changed {
		if err := saveRemoteProfilesAtomic(profilesPath, updatedProfiles); err != nil {
			a.clientMu.Unlock()
			return RelayPoolMutationResult{}, err
		}
		_ = a.reloadUpdatedActiveProfileLocked(updatedProfiles)
	}
	_ = stateDir
	a.clientMu.Unlock()

	clientSnap, snapErr := a.GetRemoteClientSnapshot()
	if snapErr != nil {
		return RelayPoolMutationResult{}, snapErr
	}
	return RelayPoolMutationResult{
		Entry:           savedEntry,
		RelayPool:       finalPool,
		HostSyncPending: hostTouched,
		ClientSnapshot:  clientSnap,
	}, nil
}

func (a *App) DeleteRelayPoolEntry(id string) (RelayPoolMutationResult, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return RelayPoolMutationResult{}, errors.New("无效的中转服务器 ID")
	}
	poolPath := a.relayPoolFilePath()
	profilesPath := a.clientProfilesFilePath()

	a.clientMu.Lock()
	profiles, loadErr := loadRemoteProfilesFromPath(profilesPath)
	if loadErr != nil {
		a.clientMu.Unlock()
		return RelayPoolMutationResult{}, loadErr
	}

	a.relayPoolMu.Lock()
	st, _, poolErr := loadRelayPoolStateFromPath(poolPath)
	if poolErr != nil {
		a.relayPoolMu.Unlock()
		a.clientMu.Unlock()
		return RelayPoolMutationResult{}, poolErr
	}
	hostTouched := false
	deleteFreeGroup := id == FreeP2PRelayGroupID
	if deleteFreeGroup {
		freeSet := make(map[string]bool)
		for _, e := range st.Entries {
			if isFreeP2PRelayEntry(e) {
				freeSet[e.ID] = true
			}
		}
		for _, hid := range st.HostRelayIDs {
			if freeSet[hid] {
				hostTouched = true
				break
			}
		}
	} else {
		for _, hid := range st.HostRelayIDs {
			if hid == id {
				hostTouched = true
				break
			}
		}
	}
	nextEntries := make([]RelayPoolEntry, 0, len(st.Entries))
	for _, e := range st.Entries {
		if deleteFreeGroup {
			if !isFreeP2PRelayEntry(e) {
				nextEntries = append(nextEntries, e)
			}
		} else if e.ID != id {
			nextEntries = append(nextEntries, e)
		}
	}
	st.Entries = nextEntries
	st.HostRelayIDs = filterValidRelayIDs(st.HostRelayIDs, st.Entries)
	st.DefaultPairIDs = filterValidRelayIDs(st.DefaultPairIDs, st.Entries)
	st.BootstrappedFromV1 = true
	if hostTouched {
		st.HostSyncPending = true
	}
	finalPool := append([]RelayPoolEntry(nil), st.Entries...)
	if err := saveRelayPoolStateAtomic(poolPath, st); err != nil {
		a.relayPoolMu.Unlock()
		a.clientMu.Unlock()
		return RelayPoolMutationResult{}, err
	}
	a.relayPoolMu.Unlock()

	if updatedProfiles, changed := propagatePoolToProfilesList(finalPool, profiles); changed {
		if err := saveRemoteProfilesAtomic(profilesPath, updatedProfiles); err != nil {
			a.clientMu.Unlock()
			return RelayPoolMutationResult{}, err
		}
	}
	a.clientMu.Unlock()

	clientSnap, snapErr := a.GetRemoteClientSnapshot()
	if snapErr != nil {
		return RelayPoolMutationResult{}, snapErr
	}
	return RelayPoolMutationResult{
		RelayPool:       finalPool,
		HostSyncPending: hostTouched,
		ClientSnapshot:  clientSnap,
	}, nil
}

func reorderRelayPoolEntries(entries []RelayPoolEntry, orderedIDs []string) ([]RelayPoolEntry, bool) {
	if len(entries) <= 1 || len(orderedIDs) == 0 {
		return entries, false
	}
	freeEntries := make([]RelayPoolEntry, 0)
	freeSet := make(map[string]bool)
	byID := make(map[string]RelayPoolEntry, len(entries))
	for _, e := range entries {
		byID[e.ID] = e
		if isFreeP2PRelayEntry(e) {
			freeEntries = append(freeEntries, e)
			freeSet[e.ID] = true
		}
	}

	out := make([]RelayPoolEntry, 0, len(entries))
	placed := make(map[string]bool, len(entries))
	freePlaced := false
	placeFreeGroup := func() {
		if freePlaced || len(freeEntries) == 0 {
			return
		}
		freePlaced = true
		for _, fe := range freeEntries {
			if !placed[fe.ID] {
				placed[fe.ID] = true
				out = append(out, fe)
			}
		}
	}

	for _, rawID := range orderedIDs {
		id := strings.TrimSpace(rawID)
		if id == "" {
			continue
		}
		if id == FreeP2PRelayGroupID || freeSet[id] {
			placeFreeGroup()
			continue
		}
		entry, ok := byID[id]
		if !ok || placed[id] {
			continue
		}
		placed[id] = true
		out = append(out, entry)
	}
	for _, e := range entries {
		if !placed[e.ID] {
			placed[e.ID] = true
			out = append(out, e)
		}
	}

	changed := false
	for i := range entries {
		if out[i].ID != entries[i].ID {
			changed = true
			break
		}
	}
	if !changed {
		return entries, false
	}
	return out, true
}

func (a *App) ReorderRelayPoolEntries(orderedIDs []string) (RelayPoolMutationResult, error) {
	poolPath := a.relayPoolFilePath()
	a.relayPoolMu.Lock()
	st, _, poolErr := loadRelayPoolStateFromPath(poolPath)
	if poolErr != nil {
		a.relayPoolMu.Unlock()
		return RelayPoolMutationResult{}, poolErr
	}
	nextEntries, changed := reorderRelayPoolEntries(st.Entries, orderedIDs)
	if changed {
		st.Entries = nextEntries
		st.BootstrappedFromV1 = true
		if err := saveRelayPoolStateAtomic(poolPath, st); err != nil {
			a.relayPoolMu.Unlock()
			return RelayPoolMutationResult{}, err
		}
	}
	finalPool := append([]RelayPoolEntry(nil), st.Entries...)
	hostPending := st.HostSyncPending
	a.relayPoolMu.Unlock()

	clientSnap, snapErr := a.GetRemoteClientSnapshot()
	if snapErr != nil {
		return RelayPoolMutationResult{}, snapErr
	}
	return RelayPoolMutationResult{
		RelayPool:       finalPool,
		HostSyncPending: hostPending,
		ClientSnapshot:  clientSnap,
	}, nil
}

func (a *App) SaveDefaultPairRelayIDs(ids []string) error {
	poolPath := a.relayPoolFilePath()
	a.relayPoolMu.Lock()
	defer a.relayPoolMu.Unlock()
	st, _, err := loadRelayPoolStateFromPath(poolPath)
	if err != nil {
		return err
	}
	st.DefaultPairIDs = filterValidRelayIDs(expandPoolIDsWithFreeGroup(st.Entries, ids), st.Entries)
	st.BootstrappedFromV1 = true
	return saveRelayPoolStateAtomic(poolPath, st)
}

func (a *App) ApplyServiceConfigWithPool(cfg tunnel.ServiceConfig, hostRelayPoolIDs []string) (ApplyResult, error) {
	poolPath := a.relayPoolFilePath()
	a.relayPoolMu.Lock()
	st, _, err := loadRelayPoolStateFromPath(poolPath)
	if err != nil {
		a.relayPoolMu.Unlock()
		return ApplyResult{}, err
	}
	if len(hostRelayPoolIDs) > 0 {
		relays, validIDs := expandPoolIDsToRelayServers(st.Entries, hostRelayPoolIDs)
		if len(relays) == 0 {
			a.relayPoolMu.Unlock()
			return ApplyResult{}, errors.New("请至少选择一个中转服务器节点")
		}
		cfg.RelayServers = relays
		cfg.ServerAddr = tunnel.RelayServerAddrsString(relays, 34880)
		cfg.ServerToken = uniformTokenFromRelayEntries(relays)
		st.HostRelayIDs = validIDs
		st.BootstrappedFromV1 = true
		st.HostSyncPending = false
		if err := saveRelayPoolStateAtomic(poolPath, st); err != nil {
			a.relayPoolMu.Unlock()
			return ApplyResult{}, err
		}
	} else if st.HostSyncPending {
		st.HostSyncPending = false
		_ = saveRelayPoolStateAtomic(poolPath, st)
	}
	a.relayPoolMu.Unlock()
	return a.ApplyConfig(cfg)
}

func uniformTokenFromRelayEntries(entries []tunnel.RelayServerEntry) string {
	if len(entries) == 0 {
		return ""
	}
	first := entries[0].Token
	for _, e := range entries[1:] {
		if e.Token != first {
			return ""
		}
	}
	return first
}

func (a *App) reloadUpdatedActiveProfileLocked(profiles []RemoteHostProfile) bool {
	if len(a.activeClients) == 0 {
		return false
	}
	updatedAny := false
	for _, p := range profiles {
		if s, ok := a.activeClients[p.ID]; ok && s != nil && !s.closed {
			s.profile = p
			updatedAny = true
		}
	}
	return updatedAny
}
