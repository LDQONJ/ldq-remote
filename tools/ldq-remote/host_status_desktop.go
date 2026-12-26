package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	tunnel "com.ldq/ldq-tunnel"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

const (
	wallpaperThumbnailDirName = "thumbnails"
	wallpaperFetchCooldown    = 90 * time.Second
)

// RemoteHostLiveStatus describes the latest observed online state and latency of a saved remote host.
type RemoteHostLiveStatus struct {
	ProfileID         string                        `json:"profileId"`
	Online            bool                          `json:"online"`
	Probed            bool                          `json:"probed"`
	Checking          bool                          `json:"checking"`
	LatencyMs         int64                         `json:"latencyMs,omitempty"`
	ProbeRoute        string                        `json:"probeRoute,omitempty"`
	DirectAddr        string                        `json:"directAddr,omitempty"`
	HostLastSeenMs    int64                         `json:"hostLastSeenMs,omitempty"`
	WallpaperHash     string                        `json:"wallpaperHash,omitempty"`
	HostOS            string                        `json:"hostOs,omitempty"`
	Headless          bool                          `json:"headless,omitempty"`
	ScreenWidth       int                              `json:"screenWidth,omitempty"`
	ScreenHeight      int                              `json:"screenHeight,omitempty"`
	HostVideoEncoders *tunnel.VideoEncoderCapabilities `json:"hostVideoEncoders,omitempty"`
	ProbedAtMs        int64                            `json:"probedAtMs,omitempty"`
	ActiveControllers   []tunnel.RemoteControllerInfo `json:"activeControllers,omitempty"`
	ControlDenied       bool                          `json:"controlDenied,omitempty"`
	IdleAccessDenied    bool                          `json:"idleAccessDenied,omitempty"`
	IdleTerminalAllowed bool                          `json:"idleTerminalAllowed,omitempty"`
	TunnelReady         bool                          `json:"tunnelReady,omitempty"`
	TunnelRoute       string                        `json:"tunnelRoute,omitempty"`
	TunnelModeLabel   string                        `json:"tunnelModeLabel,omitempty"`
	Error             string                        `json:"error,omitempty"`
}

type wallpaperCacheEntry struct {
	path        string
	modTimeNano int64
	size        int64
	dataURL     string
}

var wallpaperFetchSem = make(chan struct{}, 2)

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func sanitizeThumbnailFileKey(profileID string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(profileID) {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "default"
	}
	return b.String()
}

func wallpaperThumbnailFilePath(stateDir, profileID string) string {
	return filepath.Join(stateDir, wallpaperThumbnailDirName, sanitizeThumbnailFileKey(profileID)+".jpg")
}

func (a *App) saveHostWallpaperBytes(stateDir, profileID, hash string, jpegBytes []byte) bool {
	if strings.TrimSpace(profileID) == "" || len(jpegBytes) == 0 {
		return false
	}
	p := wallpaperThumbnailFilePath(stateDir, profileID)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return false
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, jpegBytes, 0o600); err != nil {
		return false
	}
	if err := os.Rename(tmp, p); err != nil {
		_ = os.Remove(tmp)
		return false
	}

	st, statErr := os.Stat(p)
	dataURL := "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(jpegBytes)

	a.hostStateMu.Lock()
	if a.wallpaperCache == nil {
		a.wallpaperCache = make(map[string]wallpaperCacheEntry)
	}
	entry := wallpaperCacheEntry{
		path:    p,
		size:    int64(len(jpegBytes)),
		dataURL: dataURL,
	}
	if statErr == nil {
		entry.modTimeNano = st.ModTime().UnixNano()
		entry.size = st.Size()
	}
	a.wallpaperCache[profileID] = entry
	if hash != "" {
		if stMap := a.hostStatuses; stMap != nil {
			if cur, ok := stMap[profileID]; ok {
				cur.WallpaperHash = hash
				stMap[profileID] = cur
			}
		}
	}
	a.hostStateMu.Unlock()

	if hash != "" {
		a.updateProfileWallpaperHash(filepath.Join(stateDir, clientProfilesFileName), profileID, hash)
	}
	return true
}

func (a *App) savePairedWallpaperFromBase64(stateDir, profileID, hash, b64 string) {
	cleanB64 := strings.TrimSpace(b64)
	if cleanB64 == "" || strings.TrimSpace(profileID) == "" {
		return
	}
	raw, err := base64.StdEncoding.DecodeString(cleanB64)
	if err != nil || len(raw) == 0 {
		return
	}
	a.saveHostWallpaperBytes(stateDir, profileID, strings.TrimSpace(hash), raw)
}

func normalizeFingerprintHexDesktop(fp string) string {
	return strings.ToLower(tunnel.NormalizeFingerprint(fp))
}

func isControllerSelfDesktop(ctrl tunnel.RemoteControllerInfo, localFingerprint string) bool {
	a := normalizeFingerprintHexDesktop(ctrl.ClientFP)
	b := normalizeFingerprintHexDesktop(localFingerprint)
	if len(a) < 8 || len(b) < 8 {
		return false
	}
	return strings.HasPrefix(b, a) || strings.HasPrefix(a, b)
}

func filterCachedExternalControllersDesktop(controllers []tunnel.RemoteControllerInfo, localFingerprint string) []tunnel.RemoteControllerInfo {
	if len(controllers) == 0 || len(normalizeFingerprintHexDesktop(localFingerprint)) < 8 {
		return nil
	}
	var out []tunnel.RemoteControllerInfo
	for _, c := range controllers {
		if !isControllerSelfDesktop(c, localFingerprint) {
			out = append(out, c)
		}
	}
	return out
}

func visibleControllersForDesktopHost(controllers []tunnel.RemoteControllerInfo, localFingerprint string, hasActiveSessionForHost bool) []tunnel.RemoteControllerInfo {
	if len(controllers) == 0 {
		return nil
	}
	if hasActiveSessionForHost || len(normalizeFingerprintHexDesktop(localFingerprint)) < 8 {
		return append([]tunnel.RemoteControllerInfo(nil), controllers...)
	}
	var out []tunnel.RemoteControllerInfo
	for _, c := range controllers {
		if !isControllerSelfDesktop(c, localFingerprint) {
			out = append(out, c)
		}
	}
	return out
}

func (a *App) deleteHostWallpaperThumbnail(stateDir, profileID string) {
	p := wallpaperThumbnailFilePath(stateDir, profileID)
	_ = os.Remove(p)
	localFP, _ := a.loadClientIdentityCached(stateDir)
	var persistCopy map[string]RemoteHostLiveStatus
	a.hostStateMu.Lock()
	a.ensureHostStatusesLoadedLocked(stateDir, localFP)
	delete(a.wallpaperCache, profileID)
	delete(a.hostStatuses, profileID)
	delete(a.wallpaperAttemptAt, profileID)
	delete(a.wallpaperAttemptHash, profileID)
	persistCopy = cloneHostStatusesMap(a.hostStatuses)
	a.hostStateMu.Unlock()
	_ = saveHostStatusesCacheAtomic(hostStatusesCacheFilePath(stateDir), persistCopy, localFP)
}

func hostStatusesCacheFilePath(stateDir string) string {
	return filepath.Join(stateDir, "host_statuses_cache.json")
}

func cloneHostStatusesMap(src map[string]RemoteHostLiveStatus) map[string]RemoteHostLiveStatus {
	out := make(map[string]RemoteHostLiveStatus, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

func loadHostStatusesCacheFromPath(path, localFingerprint string) map[string]RemoteHostLiveStatus {
	raw, err := os.ReadFile(path)
	if err != nil || len(strings.TrimSpace(string(raw))) == 0 {
		return nil
	}
	var items map[string]RemoteHostLiveStatus
	if err := json.Unmarshal(raw, &items); err != nil || len(items) == 0 {
		return nil
	}
	out := make(map[string]RemoteHostLiveStatus, len(items))
	for k, st := range items {
		id := strings.TrimSpace(st.ProfileID)
		if id == "" {
			id = strings.TrimSpace(k)
		}
		if id == "" || !st.Probed {
			continue
		}
		st.ProfileID = id
		st.Checking = false
		if st.Online {
			st.ActiveControllers = filterCachedExternalControllersDesktop(st.ActiveControllers, localFingerprint)
		} else {
			st.ActiveControllers = nil
		}
		out[id] = st
	}
	return out
}

func saveHostStatusesCacheAtomic(path string, statuses map[string]RemoteHostLiveStatus, localFingerprint string) error {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	filtered := make(map[string]RemoteHostLiveStatus, len(statuses))
	for k, st := range statuses {
		if k != "" && st.Probed {
			st.ProfileID = k
			st.Checking = false
			if st.Online {
				st.ActiveControllers = filterCachedExternalControllersDesktop(st.ActiveControllers, localFingerprint)
			} else {
				st.ActiveControllers = nil
			}
			filtered[k] = st
		}
	}
	data, err := json.Marshal(filtered)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(path)
		if err2 := os.Rename(tmp, path); err2 != nil {
			_ = os.Remove(tmp)
			return os.WriteFile(path, data, 0o600)
		}
	}
	return nil
}

func (a *App) ensureHostStatusesLoadedLocked(stateDir, localFingerprint string) {
	if a.hostStatusesLoaded {
		return
	}
	a.hostStatusesLoaded = true
	if strings.TrimSpace(stateDir) == "" {
		return
	}
	if cached := loadHostStatusesCacheFromPath(hostStatusesCacheFilePath(stateDir), localFingerprint); len(cached) > 0 {
		if a.hostStatuses == nil {
			a.hostStatuses = cached
		} else {
			for k, v := range cached {
				if _, exists := a.hostStatuses[k]; !exists {
					a.hostStatuses[k] = v
				}
			}
		}
	}
}

func (a *App) updateProfileHostOS(profilesPath, profileID, hostOS string) {
	a.updateProfileHostMetadata(profilesPath, profileID, hostOS, false, false, 0, 0, nil, nil)
}

func cloneVideoEncoderCapsPtr(src *tunnel.VideoEncoderCapabilities) *tunnel.VideoEncoderCapabilities {
	if src == nil {
		return nil
	}
	cp := *src
	if len(src.HardwareEncoders) > 0 {
		cp.HardwareEncoders = append([]tunnel.HardwareEncoderInfo(nil), src.HardwareEncoders...)
	}
	return &cp
}

func videoEncoderCapsPtrEqual(a, b *tunnel.VideoEncoderCapabilities) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	if a.Supported != b.Supported || a.Detected != b.Detected || a.CPUAvailable != b.CPUAvailable ||
		len(a.HardwareEncoders) != len(b.HardwareEncoders) {
		return false
	}
	for i := range a.HardwareEncoders {
		if a.HardwareEncoders[i] != b.HardwareEncoders[i] {
			return false
		}
	}
	return true
}

func (a *App) updateProfileHostMetadata(profilesPath, profileID, hostOS string, headlessKnown bool, headless bool, screenW, screenH int, overlayIPs []string, videoEncoders *tunnel.VideoEncoderCapabilities) {
	normOS := tunnel.NormalizeHostOS(hostOS)
	hasScreen := screenW > 0 && screenH > 0
	hasEnc := videoEncoders != nil && videoEncoders.Detected
	if (normOS == "" && !headlessKnown && !hasScreen && len(overlayIPs) == 0 && !hasEnc) || strings.TrimSpace(profileID) == "" {
		return
	}
	a.clientMu.Lock()
	defer a.clientMu.Unlock()
	profiles, err := loadRemoteProfilesFromPath(profilesPath)
	if err != nil {
		return
	}
	for i := range profiles {
		if profiles[i].ID == profileID {
			changed := false
			if normOS != "" && profiles[i].HostOS != normOS {
				profiles[i].HostOS = normOS
				changed = true
			}
			if headlessKnown && profiles[i].HostHeadless != headless {
				profiles[i].HostHeadless = headless
				changed = true
			}
			if hasScreen && (profiles[i].HostScreenWidth != screenW || profiles[i].HostScreenHeight != screenH) {
				profiles[i].HostScreenWidth = screenW
				profiles[i].HostScreenHeight = screenH
				changed = true
			}
			if len(overlayIPs) > 0 {
				if mergedHints := mergeOverlayHintIPLists(overlayIPs, profiles[i].OverlayHintIPs); !stringSlicesEqual(mergedHints, profiles[i].OverlayHintIPs) {
					profiles[i].OverlayHintIPs = mergedHints
					changed = true
				}
			}
			if hasEnc && !videoEncoderCapsPtrEqual(profiles[i].HostVideoEncoders, videoEncoders) {
				profiles[i].HostVideoEncoders = cloneVideoEncoderCapsPtr(videoEncoders)
				changed = true
			}
			if !changed {
				return
			}
			profiles[i] = normalizeRemoteProfile(profiles[i])
			_ = saveRemoteProfilesAtomic(profilesPath, profiles)
			if s := a.activeClients[profileID]; s != nil && !s.closed {
				s.profile.HostOS = profiles[i].HostOS
				s.profile.HostScreenWidth = profiles[i].HostScreenWidth
				s.profile.HostScreenHeight = profiles[i].HostScreenHeight
				s.profile.HostVideoEncoders = cloneVideoEncoderCapsPtr(profiles[i].HostVideoEncoders)
				s.profile.Width = profiles[i].Width
				s.profile.Height = profiles[i].Height
				s.profile.OverlayHintIPs = append([]string(nil), profiles[i].OverlayHintIPs...)
			}
			return
		}
	}
}

func (a *App) updateProfileWallpaperHash(profilesPath, profileID, hash string) {
	hash = strings.TrimSpace(hash)
	if hash == "" || strings.TrimSpace(profileID) == "" {
		return
	}
	a.clientMu.Lock()
	defer a.clientMu.Unlock()
	profiles, err := loadRemoteProfilesFromPath(profilesPath)
	if err != nil {
		return
	}
	for i := range profiles {
		if profiles[i].ID == profileID {
			if profiles[i].WallpaperHash == hash {
				return
			}
			profiles[i].WallpaperHash = hash
			_ = saveRemoteProfilesAtomic(profilesPath, profiles)
			if s := a.activeClients[profileID]; s != nil && !s.closed {
				s.profile.WallpaperHash = hash
			}
			return
		}
	}
}

func (a *App) loadHostWallpapersLocked(stateDir string, profiles []RemoteHostProfile) map[string]string {
	out := make(map[string]string, len(profiles))
	for _, p := range profiles {
		filePath := wallpaperThumbnailFilePath(stateDir, p.ID)
		st, err := os.Stat(filePath)
		if err != nil || st.IsDir() || st.Size() <= 0 {
			continue
		}

		a.hostStateMu.Lock()
		cached, ok := a.wallpaperCache[p.ID]
		a.hostStateMu.Unlock()
		if ok && cached.path == filePath && cached.modTimeNano == st.ModTime().UnixNano() && cached.size == st.Size() && cached.dataURL != "" {
			out[p.ID] = cached.dataURL
			continue
		}

		raw, rErr := os.ReadFile(filePath)
		if rErr != nil || len(raw) == 0 {
			continue
		}
		dataURL := "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(raw)
		out[p.ID] = dataURL

		a.hostStateMu.Lock()
		if a.wallpaperCache == nil {
			a.wallpaperCache = make(map[string]wallpaperCacheEntry)
		}
		a.wallpaperCache[p.ID] = wallpaperCacheEntry{
			path:        filePath,
			modTimeNano: st.ModTime().UnixNano(),
			size:        st.Size(),
			dataURL:     dataURL,
		}
		a.hostStateMu.Unlock()
	}
	return out
}

func shortFP16Hex(raw string) string {
	norm := strings.ToLower(tunnel.NormalizeFingerprint(raw))
	if len(norm) > 16 {
		return norm[:16]
	}
	return norm
}

func matchIncomingControllerForProfile(p RemoteHostProfile, activeControllers []tunnel.RemoteControllerInfo, authClients []tunnel.AuthorizedClientInfo) bool {
	if len(activeControllers) == 0 {
		return false
	}
	candidates := make(map[string]struct{}, 2)
	if cli := tunnel.NormalizeFingerprint(p.PeerClientFingerprint); len(cli) == 64 {
		candidates[shortFP16Hex(cli)] = struct{}{}
	}
	if hostFP := tunnel.NormalizeFingerprint(p.PeerCertFingerprint); len(hostFP) == 64 {
		for _, rec := range authClients {
			if tunnel.NormalizeFingerprint(rec.PeerHostFingerprint) == hostFP {
				if recFP := tunnel.NormalizeFingerprint(rec.Fingerprint); len(recFP) == 64 {
					candidates[shortFP16Hex(recFP)] = struct{}{}
				}
			}
		}
	}
	if len(candidates) == 0 {
		return false
	}
	for _, ctrl := range activeControllers {
		if short := shortFP16Hex(ctrl.ClientFP); short != "" {
			if _, ok := candidates[short]; ok {
				return true
			}
		}
	}
	return false
}

func (a *App) updateLocalIncomingHostState(ctrls []tunnel.RemoteControllerInfo, authClients []tunnel.AuthorizedClientInfo) {
	a.localHostStateMu.Lock()
	defer a.localHostStateMu.Unlock()
	if len(ctrls) > 0 {
		a.localActiveControllers = append([]tunnel.RemoteControllerInfo(nil), ctrls...)
	} else {
		a.localActiveControllers = nil
	}
	if authClients != nil {
		a.localAuthClients = append([]tunnel.AuthorizedClientInfo(nil), authClients...)
	}
}

func (a *App) clearLocalIncomingHostState() {
	a.localHostStateMu.Lock()
	a.localActiveControllers = nil
	a.localHostStateMu.Unlock()
}

func (a *App) getLocalIncomingHostState() ([]tunnel.RemoteControllerInfo, []tunnel.AuthorizedClientInfo) {
	a.localHostStateMu.RLock()
	defer a.localHostStateMu.RUnlock()
	return append([]tunnel.RemoteControllerInfo(nil), a.localActiveControllers...),
		append([]tunnel.AuthorizedClientInfo(nil), a.localAuthClients...)
}

func (a *App) hasIncomingControllerForProfile(p RemoteHostProfile) bool {
	ctrls, authClients := a.getLocalIncomingHostState()
	return matchIncomingControllerForProfile(p, ctrls, authClients)
}

func (a *App) snapshotHostStatuses(profiles []RemoteHostProfile, activeSessions []RemoteClientSessionView, localFingerprint string) map[string]RemoteHostLiveStatus {
	out := make(map[string]RemoteHostLiveStatus, len(profiles))
	activeByID := make(map[string]RemoteClientSessionView, len(activeSessions))
	for _, s := range activeSessions {
		if s.Active && s.ProfileID != "" {
			activeByID[s.ProfileID] = s
		}
	}
	stateDir := a.resolveClientStateDir()
	sharedSummaries := a.collectSharedTunnelSummaries(profiles)
	incomingCtrls, incomingAuth := a.getLocalIncomingHostState()
	a.hostStateMu.Lock()
	defer a.hostStateMu.Unlock()
	a.ensureHostStatusesLoadedLocked(stateDir, localFingerprint)
	for _, p := range profiles {
		incomingOnline := matchIncomingControllerForProfile(p, incomingCtrls, incomingAuth)
		if st, ok := a.hostStatuses[p.ID]; ok {
			_, isActive := activeByID[p.ID]
			sum, okSum := sharedSummaries[p.ID]
			effectiveOnline := st.Online || (okSum && sum.ready) || incomingOnline
			if effectiveOnline {
				st.ActiveControllers = visibleControllersForDesktopHost(st.ActiveControllers, localFingerprint, isActive)
			} else {
				st.ActiveControllers = nil
			}
			if okSum && sum.ready {
				st.Online = true
				st.Probed = true
				st.Checking = false
				st.TunnelReady = true
				st.TunnelRoute = sum.route
				st.TunnelModeLabel = sum.modeLabel
				if sum.rttMs > 0 && (!isActive || st.LatencyMs <= 0) {
					lat := int64(sum.rttMs + 0.5)
					if lat < 1 {
						lat = 1
					}
					st.LatencyMs = lat
				}
				if st.ProbedAtMs == 0 {
					st.ProbedAtMs = time.Now().UnixMilli()
				}
			} else {
				st.TunnelReady = false
				st.TunnelRoute = ""
				st.TunnelModeLabel = ""
			}
			if incomingOnline {
				st.Online = true
				st.Probed = true
				st.Checking = false
				if st.ProbedAtMs == 0 {
					st.ProbedAtMs = time.Now().UnixMilli()
				}
			}
			out[p.ID] = st
		} else if sum, okSum := sharedSummaries[p.ID]; okSum && sum.ready {
			var latMs int64
			if sum.rttMs > 0 {
				latMs = int64(sum.rttMs + 0.5)
				if latMs < 1 {
					latMs = 1
				}
			}
			out[p.ID] = RemoteHostLiveStatus{
				ProfileID:       p.ID,
				Online:          true,
				Probed:          true,
				LatencyMs:       latMs,
				ProbedAtMs:      time.Now().UnixMilli(),
				TunnelReady:     true,
				TunnelRoute:     sum.route,
				TunnelModeLabel: sum.modeLabel,
			}
		} else if incomingOnline {
			out[p.ID] = RemoteHostLiveStatus{
				ProfileID:  p.ID,
				Online:     true,
				Probed:     true,
				Checking:   false,
				ProbedAtMs: time.Now().UnixMilli(),
			}
		}
	}
	for id, activeSession := range activeByID {
		st := out[id]
		st.ProfileID = id
		st.Online = true
		st.Probed = true
		st.Checking = false
		if activeSession.RttMs > 0 {
			st.LatencyMs = int64(activeSession.RttMs + 0.5)
		}
		if st.ProbedAtMs == 0 {
			st.ProbedAtMs = time.Now().UnixMilli()
		}
		out[id] = st
	}
	return out
}

type wallpaperSyncTask struct {
	profile   RemoteHostProfile
	knownHash string
}

// ProbeRemoteHosts checks live reachability of all saved remote host profiles via lightweight
// read-only relay status queries or direct TCP 3389 probes, and triggers background wallpaper
// thumbnail synchronization whenever an online paired host lacks a cached image or updated its wallpaper.
func (a *App) ProbeRemoteHosts() (RemoteClientSnapshot, error) {
	return a.probeRemoteHostsInternal("", false)
}

// ProbeRemoteHost immediately probes a single saved host profile (bypassing global debounce)
// so opening a device card refreshes live online state, latency, and active controllers right away.
func (a *App) ProbeRemoteHost(profileID string) (RemoteClientSnapshot, error) {
	cleanID := strings.TrimSpace(profileID)
	if cleanID == "" {
		return a.GetRemoteClientSnapshot()
	}
	return a.probeRemoteHostsInternal(cleanID, true)
}

func (a *App) probeRemoteHostsInternal(onlyProfileID string, bypassDebounce bool) (RemoteClientSnapshot, error) {
	a.hostProbeMu.Lock()
	defer a.hostProbeMu.Unlock()

	stateDir := a.resolveClientStateDir()
	profilesPath := filepath.Join(stateDir, clientProfilesFileName)

	a.clientMu.Lock()
	profiles, loadErr := loadRemoteProfilesFromPath(profilesPath)
	sessionView := a.buildSessionViewLocked()
	a.clientMu.Unlock()
	if loadErr != nil {
		return RemoteClientSnapshot{}, loadErr
	}

	if len(profiles) == 0 {
		return a.GetRemoteClientSnapshot()
	}

	// Short debounce so rapid tab switches don't flood probes, while allowing single-card or manual clicks.
	if !bypassDebounce && !a.hostProbeAt.IsZero() && time.Since(a.hostProbeAt) < 400*time.Millisecond {
		return a.GetRemoteClientSnapshot()
	}

	targetProfiles := profiles
	if onlyProfileID != "" {
		targetProfiles = nil
		for _, p := range profiles {
			if p.ID == onlyProfileID {
				targetProfiles = []RemoteHostProfile{p}
				break
			}
		}
		if len(targetProfiles) == 0 {
			return a.GetRemoteClientSnapshot()
		}
	}

	targets := make([]tunnel.HostProbeTarget, 0, len(targetProfiles))
	profileByID := make(map[string]RemoteHostProfile, len(profiles))
	for _, p := range profiles {
		profileByID[p.ID] = p
	}
	for _, p := range targetProfiles {
		targets = append(targets, tunnel.HostProbeTarget{
			ProfileID:               p.ID,
			TransportMode:           p.TransportMode,
			Host:                    p.Host,
			Port:                    p.Port,
			ServerAddr:              tunnel.MergeJNIServerAddr(p.TunnelServer, p.TunnelPort),
			RelayServers:            append([]tunnel.RelayServerEntry(nil), p.RelayServers...),
			Room:                    p.TunnelRoom,
			Token:                   p.TunnelToken,
			ServerToken:             p.TunnelServerToken,
			PeerFingerprint:         p.PeerCertFingerprint,
			PeerPairedAtMs:          p.PeerPairedAtMs,
			OverlayHintIPs:          append([]string(nil), p.OverlayHintIPs...),
			ForceOverlayScan:        bypassDebounce,
			DisableOverlayDiscovery: !tunnel.IsOverlayDiscoveryEnabled(),
			IdentityDir:             stateDir,
		})
	}

	probeFn := a.hostProbeFn
	if probeFn == nil {
		probeFn = tunnel.ProbeRemoteHosts
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2400*time.Millisecond)
	probeResults := probeFn(ctx, targets)
	cancel()

	now := time.Now()
	nowMs := now.UnixMilli()
	var needWallpaper []wallpaperSyncTask
	localFP, _ := a.loadClientIdentityCached(stateDir)
	var hostMetaUpdates []struct {
		id            string
		hostOS        string
		headlessKnown bool
		headless      bool
		screenW       int
		screenH       int
		overlayIPs    []string
		videoEncoders *tunnel.VideoEncoderCapabilities
	}
	type passiveUnpairItem struct {
		profile      RemoteHostProfile
		unpairedAtMs int64
	}
	var unpairedItems []passiveUnpairItem

	a.hostStateMu.Lock()
	a.ensureHostStatusesLoadedLocked(stateDir, localFP)
	if a.hostStatuses == nil {
		a.hostStatuses = make(map[string]RemoteHostLiveStatus, len(profiles))
	}
	for id := range a.hostStatuses {
		if _, ok := profileByID[id]; !ok {
			delete(a.hostStatuses, id)
		}
	}
	if a.wallpaperAttemptAt == nil {
		a.wallpaperAttemptAt = make(map[string]time.Time)
	}
	if a.wallpaperAttemptHash == nil {
		a.wallpaperAttemptHash = make(map[string]string)
	}
	for _, r := range probeResults {
		if r.PeerUnpaired {
			if p, ok := profileByID[r.ProfileID]; ok {
				unpairedItems = append(unpairedItems, passiveUnpairItem{
					profile:      p,
					unpairedAtMs: r.PeerUnpairedAtMs,
				})
			}
			delete(a.hostStatuses, r.ProfileID)
			continue
		}
		isActive := sessionView.Active && sessionView.ProfileID == r.ProfileID
		online := r.Online || isActive
		prevSt, hasPrev := a.hostStatuses[r.ProfileID]
		profForIncoming, hasProf := profileByID[r.ProfileID]
		incomingOnline := hasProf && a.hasIncomingControllerForProfile(profForIncoming)
		// Preserve last probed online status and active controllers when an ephemeral UDP
		// probe times out, provided we still hold a live authenticated shared tunnel to the host
		// or the host is actively remote-controlling this machine.
		if !online && !r.PeerUnpaired && ((hasPrev && prevSt.Online && a.getHealthySharedSession(r.ProfileID) != nil) || incomingOnline) {
			var preserved RemoteHostLiveStatus
			if hasPrev && prevSt.Online {
				preserved = prevSt
				preserved.ActiveControllers = visibleControllersForDesktopHost(prevSt.ActiveControllers, localFP, isActive)
			}
			preserved.ProfileID = r.ProfileID
			preserved.Online = true
			preserved.Probed = true
			preserved.Checking = false
			preserved.ProbedAtMs = nowMs
			if r.Error != "" {
				preserved.Error = r.Error
			}
			a.hostStatuses[r.ProfileID] = preserved
			continue
		}
		var activeCtrls []tunnel.RemoteControllerInfo
		if online && len(r.ActiveControllers) > 0 {
			activeCtrls = visibleControllersForDesktopHost(r.ActiveControllers, localFP, isActive)
		}
		st := RemoteHostLiveStatus{
			ProfileID:         r.ProfileID,
			Online:            online,
			Probed:            true,
			Checking:          false,
			LatencyMs:         r.LatencyMs,
			ProbeRoute:        r.ProbeRoute,
			DirectAddr:        r.DirectAddr,
			HostLastSeenMs:    r.HostLastSeenMs,
			WallpaperHash:     r.WallpaperHash,
			HostOS:            tunnel.NormalizeHostOS(r.HostOS),
			Headless:          online && r.Headless,
			ScreenWidth:       r.ScreenWidth,
			ScreenHeight:      r.ScreenHeight,
			HostVideoEncoders: cloneVideoEncoderCapsPtr(r.VideoEncoders),
			ProbedAtMs:        nowMs,
			ActiveControllers:   activeCtrls,
			ControlDenied:       online && r.ControlDenied,
			IdleAccessDenied:    online && (r.ControlDenied || r.IdleAccessDenied),
			IdleTerminalAllowed: online && !r.ControlDenied && r.IdleTerminalAllowed,
			Error:               r.Error,
		}
		if st.LatencyMs <= 0 && isActive && sessionView.RttMs > 0 {
			st.LatencyMs = int64(sessionView.RttMs + 0.5)
		}
		a.hostStatuses[r.ProfileID] = st

		p, ok := profileByID[r.ProfileID]
		if ok {
			nextOS := st.HostOS
			needOS := nextOS != "" && p.HostOS != nextOS
			needHeadless := online && p.HostHeadless != st.Headless
			needScreen := st.ScreenWidth > 0 && st.ScreenHeight > 0 &&
				(p.HostScreenWidth != st.ScreenWidth || p.HostScreenHeight != st.ScreenHeight)
			needOverlay := len(r.OverlayIPs) > 0 &&
				!stringSlicesEqual(mergeOverlayHintIPLists(r.OverlayIPs, p.OverlayHintIPs), p.OverlayHintIPs)
			needEnc := st.HostVideoEncoders != nil && st.HostVideoEncoders.Detected &&
				!videoEncoderCapsPtrEqual(p.HostVideoEncoders, st.HostVideoEncoders)
			if needOS || needHeadless || needScreen || needOverlay || needEnc {
				hostMetaUpdates = append(hostMetaUpdates, struct {
					id            string
					hostOS        string
					headlessKnown bool
					headless      bool
					screenW       int
					screenH       int
					overlayIPs    []string
					videoEncoders *tunnel.VideoEncoderCapabilities
				}{
					id:            p.ID,
					hostOS:        nextOS,
					headlessKnown: needHeadless,
					headless:      st.Headless,
					screenW:       st.ScreenWidth,
					screenH:       st.ScreenHeight,
					overlayIPs:    append([]string(nil), r.OverlayIPs...),
					videoEncoders: cloneVideoEncoderCapsPtr(st.HostVideoEncoders),
				})
				if needOS {
					p.HostOS = nextOS
				}
				if needHeadless {
					p.HostHeadless = st.Headless
				}
				if needScreen {
					p.HostScreenWidth = st.ScreenWidth
					p.HostScreenHeight = st.ScreenHeight
				}
				if needOverlay {
					p.OverlayHintIPs = mergeOverlayHintIPLists(r.OverlayIPs, p.OverlayHintIPs)
				}
				if needEnc {
					p.HostVideoEncoders = cloneVideoEncoderCapsPtr(st.HostVideoEncoders)
				}
			}
		}
		if !ok || !online || isActive || st.Headless || p.HostHeadless {
			continue
		}
		if p.TunnelToken == "" || (p.TransportMode == TransportRelayOnly && p.TunnelServer == "" && len(p.RelayServers) == 0) {
			continue
		}
		thumbPath := wallpaperThumbnailFilePath(stateDir, p.ID)
		fi, statErr := os.Stat(thumbPath)
		hasCachedFile := statErr == nil && fi.Size() > 0
		hashMismatch := r.WallpaperHash != "" && r.WallpaperHash != p.WallpaperHash
		if !hasCachedFile || hashMismatch {
			lastTry, seenTry := a.wallpaperAttemptAt[p.ID]
			hashChangedSinceTry := r.WallpaperHash != "" && r.WallpaperHash != a.wallpaperAttemptHash[p.ID]
			if !seenTry || hashChangedSinceTry || now.Sub(lastTry) >= wallpaperFetchCooldown {
				a.wallpaperAttemptAt[p.ID] = now
				a.wallpaperAttemptHash[p.ID] = r.WallpaperHash
				knownHash := p.WallpaperHash
				if !hasCachedFile {
					knownHash = ""
				}
				needWallpaper = append(needWallpaper, wallpaperSyncTask{
					profile:   p,
					knownHash: knownHash,
				})
			}
		}
	}
	if onlyProfileID == "" {
		a.hostProbeAt = now
	}
	persistStatuses := cloneHostStatusesMap(a.hostStatuses)
	a.hostStateMu.Unlock()

	_ = saveHostStatusesCacheAtomic(hostStatusesCacheFilePath(stateDir), persistStatuses, localFP)

	for _, upd := range hostMetaUpdates {
		a.updateProfileHostMetadata(profilesPath, upd.id, upd.hostOS, upd.headlessKnown, upd.headless, upd.screenW, upd.screenH, upd.overlayIPs, upd.videoEncoders)
	}

	if len(needWallpaper) > 0 {
		go a.syncWallpapersAsync(stateDir, needWallpaper)
	}

	a.onHostStatusesProbedForPrewarm(profiles, persistStatuses)

	var unpairedNames []string
	if len(unpairedItems) > 0 {
		seenNames := make(map[string]struct{}, len(unpairedItems))
		for _, item := range unpairedItems {
			removed := a.applyPassiveUnpair(func(p RemoteHostProfile) bool {
				return p.ID == item.profile.ID
			}, item.unpairedAtMs)
			for _, rp := range removed {
				if cliFP, _ := a.resolveAuthorizedClientMatchForProfile(rp); cliFP != "" {
					a.unpinLocalHostClientBestEffort(cliFP, true)
				}
				name := strings.TrimSpace(rp.Name)
				if name == "" {
					name = firstNonEmptyStr(strings.TrimSpace(rp.TunnelRoom), "已配对设备")
				}
				if _, dup := seenNames[name]; !dup {
					seenNames[name] = struct{}{}
					unpairedNames = append(unpairedNames, name)
				}
			}
		}
	}

	snap, snapErr := a.GetRemoteClientSnapshot()
	if snapErr != nil {
		return RemoteClientSnapshot{}, snapErr
	}
	if len(unpairedNames) > 0 {
		snap.PeerUnpairedNames = unpairedNames
	}
	return snap, nil
}

func (a *App) syncWallpapersAsync(stateDir string, list []wallpaperSyncTask) {
	fetchFn := a.wallpaperFetchFn
	if fetchFn == nil {
		fetchFn = tunnel.FetchRemoteWallpaper
	}
	var wg sync.WaitGroup
	anyUpdated := false
	var updMu sync.Mutex

	for _, item := range list {
		task := item
		p := task.profile
		wg.Add(1)
		go func() {
			defer wg.Done()
			wallpaperFetchSem <- struct{}{}
			defer func() { <-wallpaperFetchSem }()

			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			var (
				snap      tunnel.WallpaperSnapshot
				unchanged bool
				err       error
				usedPool  bool
			)
			if a.wallpaperFetchFn == nil {
				if sharedSess := a.getHealthySharedSession(p.ID); sharedSess != nil {
					usedPool = true
					snap, unchanged, err = sharedSess.FetchWallpaper(ctx, task.knownHash)
				}
			}
			if !usedPool || err != nil {
				cfg := buildClientTunnelConfig(p, stateDir, "", "", "127.0.0.1:0")
				cfg.PunchTimeout = 1100 * time.Millisecond
				snap, unchanged, err = fetchFn(ctx, cfg, task.knownHash)
			}
			if err != nil {
				// Allow quicker retry after transient failure instead of waiting full 90s cooldown.
				a.hostStateMu.Lock()
				delete(a.wallpaperAttemptHash, p.ID)
				a.wallpaperAttemptAt[p.ID] = time.Now().Add(-70 * time.Second)
				a.hostStateMu.Unlock()
				return
			}
			if unchanged && snap.Hash != "" {
				a.updateProfileWallpaperHash(filepath.Join(stateDir, clientProfilesFileName), p.ID, snap.Hash)
				return
			}
			if len(snap.JPEG) > 0 && a.saveHostWallpaperBytes(stateDir, p.ID, snap.Hash, snap.JPEG) {
				updMu.Lock()
				anyUpdated = true
				updMu.Unlock()
			}
		}()
	}
	wg.Wait()

	if anyUpdated && a.ctx != nil {
		if snap, err := a.GetRemoteClientSnapshot(); err == nil {
			runtime.EventsEmit(a.ctx, "ldq:remote-hosts-updated", snap)
		}
	}
}

func (a *App) syncSessionWallpaperAsync(stateDir string, profile RemoteHostProfile, sess *tunnel.ClientSession) {
	if sess == nil || profile.TransportMode == TransportDirectTCP {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4500*time.Millisecond)
		defer cancel()
		knownHash := ""
		if fi, statErr := os.Stat(wallpaperThumbnailFilePath(stateDir, profile.ID)); statErr == nil && fi.Size() > 0 {
			knownHash = profile.WallpaperHash
		}
		snap, unchanged, err := sess.FetchWallpaper(ctx, knownHash)
		if err != nil {
			return
		}
		if unchanged {
			if snap.Hash != "" && snap.Hash != profile.WallpaperHash {
				a.updateProfileWallpaperHash(filepath.Join(stateDir, clientProfilesFileName), profile.ID, snap.Hash)
			}
			return
		}
		if len(snap.JPEG) > 0 && a.saveHostWallpaperBytes(stateDir, profile.ID, snap.Hash, snap.JPEG) {
			if a.ctx != nil {
				if fullSnap, sErr := a.GetRemoteClientSnapshot(); sErr == nil {
					runtime.EventsEmit(a.ctx, "ldq:remote-hosts-updated", fullSnap)
				}
			}
		}
	}()
}
