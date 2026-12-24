package main

import (
	"errors"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	tunnel "com.ldq/ldq-tunnel"
	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

type terminalWindowProc struct {
	profileID  string
	cmd        *exec.Cmd
	sess       *tunnel.ClientSession
	nativeProc *nativeTermUIProc
}

func (w *terminalWindowProc) sendControlEvent(ev map[string]any) {
	if w == nil || w.nativeProc == nil {
		return
	}
	w.nativeProc.sendControlEvent(ev)
}

type desktopTerminalBridge struct {
	app *App

	mu      sync.Mutex
	windows map[string]*terminalWindowProc
	closed  bool
}

func (a *App) ensureTerminalBridgeLocked() (*desktopTerminalBridge, error) {
	if a.termBridge != nil && !a.termBridge.closed {
		return a.termBridge, nil
	}
	b := &desktopTerminalBridge{
		app:     a,
		windows: make(map[string]*terminalWindowProc),
	}
	a.termBridge = b
	return b, nil
}

func (a *App) closeTerminalBridge() {
	a.termBridgeMu.Lock()
	b := a.termBridge
	a.termBridge = nil
	a.termBridgeMu.Unlock()
	if b == nil {
		return
	}
	b.mu.Lock()
	b.closed = true
	procs := make([]*terminalWindowProc, 0, len(b.windows))
	for _, w := range b.windows {
		procs = append(procs, w)
	}
	b.windows = make(map[string]*terminalWindowProc)
	b.mu.Unlock()

	for _, w := range procs {
		w.sendControlEvent(map[string]any{"type": "close"})
		if w.nativeProc != nil {
			w.nativeProc.closeAllTabs()
		}
		if w.cmd != nil && w.cmd.Process != nil {
			_ = w.cmd.Process.Kill()
		}
		if w.sess != nil {
			a.releaseSharedTunnelHolder(w.profileID, w.sess, holderTerminal, false)
		}
	}
}

func (a *App) listOpenTerminalProfileIDs() []string {
	a.termBridgeMu.Lock()
	b := a.termBridge
	a.termBridgeMu.Unlock()
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.windows) == 0 {
		return nil
	}
	out := make([]string, 0, len(b.windows))
	for id := range b.windows {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

func (a *App) OpenRemoteTerminalWindow(profileID string) error {
	id := strings.TrimSpace(profileID)
	if id == "" {
		return errors.New("未指定远端设备")
	}

	profile, err := a.findRemoteProfileByID(id)
	if err != nil {
		return err
	}
	if profile.TransportMode == TransportDirectTCP {
		return errors.New("IP 直连模式不支持远程终端，请先切换为 P2P 或中继模式")
	}
	hostOS := tunnel.NormalizeHostOS(profile.HostOS)
	if hostOS == "" {
		a.hostStateMu.Lock()
		if st, ok := a.hostStatuses[id]; ok {
			hostOS = tunnel.NormalizeHostOS(st.HostOS)
		}
		a.hostStateMu.Unlock()
	}
	if hostOS != "" && hostOS != "windows" && hostOS != "darwin" && hostOS != "linux" {
		return errors.New("远程终端当前仅支持 Windows、macOS 和 Linux 被控端")
	}
	isActiveHost := a.hasActiveRemoteSessionForProfile(id)
	if !isActiveHost {
		if a.isProfileControlDenied(id) {
			return errors.New("对方未允许你控制此设备")
		}
		if !a.isProfileIdleTerminalAllowed(id) {
			return errors.New("对方未开启“允许未远控本机时使用终端”")
		}
	}

	a.termBridgeMu.Lock()
	b, err := a.ensureTerminalBridgeLocked()
	a.termBridgeMu.Unlock()
	if err != nil {
		return err
	}

	// If a terminal window for this profile is already open, focus it instead of duplicating.
	b.mu.Lock()
	if existing, ok := b.windows[id]; ok && existing != nil {
		b.mu.Unlock()
		existing.sendControlEvent(map[string]any{"type": "focus"})
		return nil
	}
	b.mu.Unlock()

	if err := a.verifyProfileConnectAuth(profile, "打开远程终端", false); err != nil {
		return err
	}

	// Pre-acquire/reuse shared tunnel so opening the window reuses the existing long connection.
	sess, err := b.acquireOrReuseTunnel(id)
	if err != nil {
		return err
	}

	cmd, nativeProc, err := b.launchNativeTerminalWindow(id, sess)
	if err != nil {
		a.releaseSharedTunnelHolder(id, sess, holderTerminal, false)
		return err
	}
	if cmd == nil {
		a.releaseSharedTunnelHolder(id, sess, holderTerminal, false)
		return errors.New("未找到原生终端程序 ldq-term-viewer.exe，请重新安装最新版客户端")
	}

	winProc := &terminalWindowProc{
		profileID:  id,
		cmd:        cmd,
		sess:       sess,
		nativeProc: nativeProc,
	}
	b.mu.Lock()
	b.windows[id] = winProc
	b.mu.Unlock()

	a.emitRemoteHostsUpdatedAsync()

	go func() {
		_ = cmd.Wait()
		if nativeProc != nil {
			nativeProc.closeAllTabs()
		}
		b.mu.Lock()
		cur := b.windows[id]
		if cur == winProc {
			delete(b.windows, id)
		}
		sessToRelease := winProc.sess
		b.mu.Unlock()

		// Releasing holderTerminal only detaches; remote terminal sessions stay alive on the host.
		a.releaseSharedTunnelHolder(id, sessToRelease, holderTerminal, false)
		a.emitRemoteHostsUpdatedAsync()
	}()

	return nil
}

func (a *App) emitRemoteHostsUpdatedAsync() {
	if a == nil || a.ctx == nil {
		return
	}
	go func() {
		if snap, err := a.GetRemoteClientSnapshot(); err == nil && a.ctx != nil {
			wailsruntime.EventsEmit(a.ctx, "ldq:remote-hosts-updated", snap)
		}
	}()
}

func (a *App) hasActiveRemoteSessionForProfile(profileID string) bool {
	id := strings.TrimSpace(profileID)
	if id == "" {
		return false
	}
	a.clientMu.Lock()
	defer a.clientMu.Unlock()
	for _, ac := range a.activeClients {
		if ac != nil && ac.profile.ID == id {
			return true
		}
	}
	return false
}

func (a *App) findRemoteProfileByID(profileID string) (RemoteHostProfile, error) {
	id := strings.TrimSpace(profileID)
	stateDir := a.resolveClientStateDir()
	profilesPath := filepath.Join(stateDir, clientProfilesFileName)
	a.clientMu.Lock()
	profiles, err := loadRemoteProfilesFromPath(profilesPath)
	a.clientMu.Unlock()
	if err != nil {
		return RemoteHostProfile{}, err
	}
	for _, p := range profiles {
		if p.ID == id {
			return a.enrichProfileRelaysFromPool(p), nil
		}
	}
	return RemoteHostProfile{}, errors.New("未找到对应设备配置")
}

func (a *App) saveTerminalCredentials(profileID, username, password, domain string, clear bool) (hasSaved bool, savedUser, savedDomain string, err error) {
	stateDir := a.resolveClientStateDir()
	profilesPath := filepath.Join(stateDir, clientProfilesFileName)
	a.clientMu.Lock()
	profiles, loadErr := loadRemoteProfilesFromPath(profilesPath)
	if loadErr != nil {
		a.clientMu.Unlock()
		return false, "", "", loadErr
	}
	updated := false
	for i := range profiles {
		if profiles[i].ID == profileID {
			if clear {
				profiles[i].TerminalUsername = ""
				profiles[i].TerminalPassword = ""
				profiles[i].TerminalDomain = ""
			} else {
				profiles[i].TerminalUsername = strings.TrimSpace(username)
				profiles[i].TerminalPassword = password
				profiles[i].TerminalDomain = strings.TrimSpace(domain)
			}
			profiles[i].UpdatedAtMs = time.Now().UnixMilli()
			savedUser = strings.TrimSpace(profiles[i].TerminalUsername)
			savedDomain = strings.TrimSpace(profiles[i].TerminalDomain)
			hasSaved = savedUser != "" && profiles[i].TerminalPassword != ""
			updated = true
			break
		}
	}
	if !updated {
		a.clientMu.Unlock()
		return false, "", "", errors.New("未找到设备配置")
	}
	saveErr := saveRemoteProfilesAtomic(profilesPath, profiles)
	a.clientMu.Unlock()
	if saveErr != nil {
		return false, "", "", saveErr
	}
	a.emitRemoteHostsUpdatedAsync()
	return hasSaved, savedUser, savedDomain, nil
}

func (b *desktopTerminalBridge) acquireOrReuseTunnel(profileID string) (*tunnel.ClientSession, error) {
	profile, err := b.app.findRemoteProfileByID(profileID)
	if err != nil {
		return nil, err
	}
	sess, _, _, err := b.app.acquireSharedTunnelForHolder(profile, holderTerminal, nil, nil)
	if err != nil {
		return nil, err
	}
	b.mu.Lock()
	if w := b.windows[profileID]; w != nil {
		w.sess = sess
	}
	b.mu.Unlock()
	return sess, nil
}

func (b *desktopTerminalBridge) resolveRouteSummary(profileID string) (connected bool, routeLabel string, rttMs float64) {
	sess := b.app.getHealthySharedSession(profileID)
	if sess == nil {
		return false, "未连接", 0
	}
	st := sess.Status()
	return st.Connected, quickSendRouteLabelFromStatus(st, TransportP2PFirst), extractSessionLiveRttMs(st)
}
