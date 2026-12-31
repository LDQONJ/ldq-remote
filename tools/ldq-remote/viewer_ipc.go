package main

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"os/exec"
	"strings"
	"sync"
	"time"

	tunnel "com.ldq/ldq-tunnel"
)

type viewerRelayPoolEntry struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Addr    string `json:"addr"`
	P2POnly bool   `json:"p2pOnly,omitempty"`
}

type viewerInitPayload struct {
	CtrlAddr            string `json:"ctrlAddr"`
	CtrlToken           string `json:"ctrlToken"`
	ProfileID           string `json:"profileId"`
	ProfileName         string `json:"profileName"`
	HostOS                string `json:"hostOs,omitempty"`
	HostScreenWidth       int    `json:"hostScreenWidth,omitempty"`
	HostScreenHeight      int    `json:"hostScreenHeight,omitempty"`
	AndroidResolutionMode string `json:"androidResolutionMode,omitempty"`
	LinuxScaleMode        string `json:"linuxScaleMode,omitempty"`
	SessionProtocol       string `json:"sessionProtocol"`
	Host                string `json:"host"`
	Port                int    `json:"port"`
	Username            string `json:"username"`
	Domain              string `json:"domain"`
	Password            string `json:"password"`
	HasPassword         bool   `json:"hasPassword"`
	UnlockPassword      string `json:"unlockPassword"`
	TransportMode       string `json:"transportMode"`
	AutoSwitchRelay     bool   `json:"autoSwitchRelay"`
	AggressivePunch     bool   `json:"aggressivePunch"`
	IdlePrewarmMode     string `json:"idlePrewarmMode,omitempty"`
	PunchStrength       string `json:"punchStrength,omitempty"`
	TunnelServer        string `json:"tunnelServer"`
	TunnelPort          int    `json:"tunnelPort"`
	TunnelRoom          string `json:"tunnelRoom"`
	HasTunnelToken      bool   `json:"hasTunnelToken"`
	RelayPoolIDs        []string                 `json:"relayPoolIds,omitempty"`
	RelayPool           []viewerRelayPoolEntry   `json:"relayPool,omitempty"`
	Width               int                      `json:"width"`
	Height              int                      `json:"height"`
	ScalePercent        int                      `json:"scalePercent"`
	Fullscreen          bool                     `json:"fullscreen"`
	RedirectAudio       bool                     `json:"redirectAudio"`
	AudioVolume         int                      `json:"audioVolume"`
	RedirectMicrophone    bool                     `json:"redirectMicrophone"`
	MicrophoneCodec       string                   `json:"microphoneCodec,omitempty"`
	ShowMicFloatingButton bool                     `json:"showMicFloatingButton,omitempty"`
	MuteWhenUnfocused     bool                     `json:"muteWhenUnfocused"`
	RedirectClipboard   bool                     `json:"redirectClipboard"`
	DynamicResolution   bool                     `json:"dynamicResolution"`
	InterceptSystemKeys bool                     `json:"interceptSystemKeys"`
	StreamFps           int                      `json:"streamFps"`
	TargetBitrateMbps   int                      `json:"targetBitrateMbps"`
	PreferHevc          bool                             `json:"preferHevc"`
	VideoEncoder        string                           `json:"videoEncoder,omitempty"`
	HostVideoEncoders   *tunnel.VideoEncoderCapabilities `json:"hostVideoEncoders,omitempty"`
	UseVirtualDisplay   bool                             `json:"useVirtualDisplay"`
	PrivacyScreen       bool                     `json:"privacyScreen"`
	AutoUnlockWindows        bool                     `json:"autoUnlockWindows"`
	LockOnDisconnect         bool                     `json:"lockOnDisconnect"`
	RequireAuthBeforeConnect bool                     `json:"requireAuthBeforeConnect"`
	BlockHostInput           bool                     `json:"blockHostInput"`
	AndroidKeepUnlocked bool                             `json:"androidKeepUnlocked"`
	AndroidDimScreen    bool                             `json:"androidDimScreen"`
	AndroidBottomNav    bool                             `json:"androidBottomNav"`
	SelectedDisplayID   string                           `json:"selectedDisplayId,omitempty"`
	DisplayOverrides    map[string]DisplayOverrideConfig `json:"displayOverrides,omitempty"`
	ThemeMode           string                           `json:"themeMode,omitempty"`
	LightTheme          bool                     `json:"lightTheme"`
	UiFont              string                   `json:"uiFont,omitempty"`
	PortForwards        []tunnel.PortForwardRule `json:"portForwards,omitempty"`
}

type viewerRoutePayload struct {
	Kind          string  `json:"kind"`
	Label         string  `json:"label"`
	NodeName      string  `json:"nodeName,omitempty"`
	Addr          string  `json:"addr"`
	Reachable     bool    `json:"reachable"`
	RelayDisabled bool    `json:"relayDisabled,omitempty"`
	RttMs         float64 `json:"rttMs"`
	LossPct       float64 `json:"lossPct"`
	Current       bool    `json:"current"`
}

type viewerStatsPayload struct {
	Cmd                       string                         `json:"cmd"`
	Connected                 bool                           `json:"connected"`
	SessionProtocol           string                         `json:"sessionProtocol,omitempty"`
	TransportMode             string                         `json:"transportMode,omitempty"`
	AutoSwitchRelay           *bool                          `json:"autoSwitchRelay,omitempty"`
	AggressivePunch           *bool                          `json:"aggressivePunch,omitempty"`
	IdlePrewarmMode           string                         `json:"idlePrewarmMode,omitempty"`
	PunchStrength             string                         `json:"punchStrength,omitempty"`
	TunnelServer              string                         `json:"tunnelServer,omitempty"`
	TunnelPort                int                            `json:"tunnelPort,omitempty"`
	TunnelRoom                string                         `json:"tunnelRoom,omitempty"`
	HasTunnelToken            *bool                          `json:"hasTunnelToken,omitempty"`
	HasPassword               *bool                          `json:"hasPassword,omitempty"`
	Host                      string                         `json:"host,omitempty"`
	Port                      int                            `json:"port,omitempty"`
	RelayPoolIDs              []string                       `json:"relayPoolIds,omitempty"`
	RelayPool                 []viewerRelayPoolEntry         `json:"relayPool,omitempty"`
	ModeLabel                 string                         `json:"modeLabel"`
	ActiveRoute               string                         `json:"activeRoute"`
	ActiveAddr                string                         `json:"activeAddr"`
	RttMs                     float64                        `json:"rttMs"`
	MinRttMs                  float64                        `json:"minRttMs"`
	JitterMs                  float64                        `json:"jitterMs"`
	LossPct                   float64                        `json:"lossPct"`
	RxBytesPerSec             uint64                         `json:"rxBytesPerSec"`
	TxBytesPerSec             uint64                         `json:"txBytesPerSec"`
	TotalRxBytes              uint64                         `json:"totalRxBytes"`
	TotalTxBytes              uint64                         `json:"totalTxBytes"`
	StartedAtMs               int64                          `json:"startedAtMs"`
	PeerFingerprintShort      string                         `json:"peerFingerprintShort,omitempty"`
	Notice                    string                         `json:"notice,omitempty"`
	RelayDisabled             bool                           `json:"relayDisabled,omitempty"`
	Routes                    []viewerRoutePayload           `json:"routes,omitempty"`
	PortForwards              []tunnel.PortForwardRule       `json:"portForwards"`
	PortForwardStatuses       []tunnel.PortForwardRuleStatus `json:"portForwardStatuses"`
	ReverseForwardUnsupported bool                           `json:"reverseForwardUnsupported,omitempty"`
	ThemeMode                 string                         `json:"themeMode,omitempty"`
	LightTheme                *bool                          `json:"lightTheme,omitempty"`
	UiFont                    *string                        `json:"uiFont,omitempty"`
}

type viewerInboundCmd struct {
	Cmd                 string                   `json:"cmd"`
	Token               string                   `json:"token,omitempty"`
	Kind                string                   `json:"kind,omitempty"`
	Addr                string                   `json:"addr,omitempty"`
	SessionProtocol     *string                  `json:"sessionProtocol,omitempty"`
	TransportMode       *string                  `json:"transportMode,omitempty"`
	AutoSwitchRelay     *bool                    `json:"autoSwitchRelay,omitempty"`
	AggressivePunch     *bool                    `json:"aggressivePunch,omitempty"`
	IdlePrewarmMode     *string                  `json:"idlePrewarmMode,omitempty"`
	PunchStrength       *string                  `json:"punchStrength,omitempty"`
	TunnelServer        *string                  `json:"tunnelServer,omitempty"`
	TunnelRoom          *string                  `json:"tunnelRoom,omitempty"`
	RelayPoolIDs        *[]string                `json:"relayPoolIds,omitempty"`
	Host                *string                  `json:"host,omitempty"`
	Port                *int                     `json:"port,omitempty"`
	Username            *string                  `json:"username,omitempty"`
	Domain              *string                  `json:"domain,omitempty"`
	Password            *string                  `json:"password,omitempty"`
	ReconnectNow        bool                     `json:"reconnectNow,omitempty"`
	Width                 int                      `json:"width,omitempty"`
	Height                int                      `json:"height,omitempty"`
	HostScreenWidth       int                      `json:"hostScreenWidth,omitempty"`
	HostScreenHeight      int                      `json:"hostScreenHeight,omitempty"`
	AndroidResolutionMode string                   `json:"androidResolutionMode,omitempty"`
	LinuxScaleMode        string                   `json:"linuxScaleMode,omitempty"`
	ScalePercent          int                      `json:"scalePercent,omitempty"`
	Fullscreen          bool                     `json:"fullscreen,omitempty"`
	InterceptSystemKeys *bool                    `json:"interceptSystemKeys,omitempty"`
	StreamFps           *int                     `json:"streamFps,omitempty"`
	TargetBitrateMbps   *int                     `json:"targetBitrateMbps,omitempty"`
	PreferHevc          *bool                    `json:"preferHevc,omitempty"`
	VideoEncoder        *string                  `json:"videoEncoder,omitempty"`
	HostVideoEncoders   *tunnel.VideoEncoderCapabilities `json:"hostVideoEncoders,omitempty"`
	UseVirtualDisplay   *bool                    `json:"useVirtualDisplay,omitempty"`
	PrivacyScreen       *bool                    `json:"privacyScreen,omitempty"`
	RedirectAudio       *bool                    `json:"redirectAudio,omitempty"`
	AudioVolume           *int                     `json:"audioVolume,omitempty"`
	MicrophoneCodec       *string                  `json:"microphoneCodec,omitempty"`
	ShowMicFloatingButton *bool                    `json:"showMicFloatingButton,omitempty"`
	MuteWhenUnfocused     *bool                    `json:"muteWhenUnfocused,omitempty"`
	RedirectClipboard     *bool                    `json:"redirectClipboard,omitempty"`
	LockOnDisconnect         *bool                    `json:"lockOnDisconnect,omitempty"`
	RequireAuthBeforeConnect *bool                    `json:"requireAuthBeforeConnect,omitempty"`
	BlockHostInput           *bool                    `json:"blockHostInput,omitempty"`
	AndroidKeepUnlocked *bool                             `json:"androidKeepUnlocked,omitempty"`
	AndroidDimScreen    *bool                             `json:"androidDimScreen,omitempty"`
	AndroidBottomNav    *bool                             `json:"androidBottomNav,omitempty"`
	SelectedDisplayID   *string                           `json:"selectedDisplayId,omitempty"`
	DisplayOverrides    *map[string]DisplayOverrideConfig `json:"displayOverrides,omitempty"`
	PortForwards        []tunnel.PortForwardRule          `json:"portForwards,omitempty"`
	Paths               []string                 `json:"paths,omitempty"`
}

type viewerSessionBridge struct {
	app    *App
	active *activeClientSession
	token  string
	ln     net.Listener

	mu          sync.Mutex
	conn        net.Conn
	closed      bool
	lastStatsAt time.Time
	lastBytesRx uint64
	lastBytesTx uint64
	lastRxBps   uint64
	lastTxBps   uint64
}

func newViewerControlToken() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func startViewerControlBridge(app *App) (*viewerSessionBridge, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	b := &viewerSessionBridge{
		app:   app,
		token: newViewerControlToken(),
		ln:    ln,
	}
	go b.acceptLoop()
	return b, nil
}

func (b *viewerSessionBridge) Addr() string {
	if b == nil || b.ln == nil {
		return ""
	}
	return b.ln.Addr().String()
}

func (b *viewerSessionBridge) bindSession(active *activeClientSession) {
	b.mu.Lock()
	b.active = active
	b.mu.Unlock()
}

func (b *viewerSessionBridge) acceptLoop() {
	for {
		c, err := b.ln.Accept()
		if err != nil {
			return
		}
		go b.serveConn(c)
	}
}

func (b *viewerSessionBridge) serveConn(c net.Conn) {
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(8 * time.Second))
	scanner := bufio.NewScanner(c)
	scanner.Buffer(make([]byte, 0, 16*1024), 256*1024)

	if !scanner.Scan() {
		return
	}
	var hello viewerInboundCmd
	if err := json.Unmarshal(scanner.Bytes(), &hello); err != nil || hello.Cmd != "hello" || hello.Token != b.token {
		return
	}
	_ = c.SetReadDeadline(time.Time{})

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	if b.conn != nil {
		_ = b.conn.Close()
	}
	b.conn = c
	b.mu.Unlock()

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var cmd viewerInboundCmd
		if err := json.Unmarshal([]byte(line), &cmd); err != nil {
			continue
		}
		b.handleCommand(cmd)
	}

	b.mu.Lock()
	if b.conn == c {
		b.conn = nil
	}
	b.mu.Unlock()
}

func (b *viewerSessionBridge) boundSession() *activeClientSession {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	active := b.active
	b.mu.Unlock()
	return active
}

func (b *viewerSessionBridge) handleCommand(cmd viewerInboundCmd) {
	if b.app == nil {
		return
	}
	active := b.boundSession()
	switch cmd.Cmd {
	case "switch_route":
		go func() {
			if _, err := b.app.switchRemoteRouteForSession(active, cmd.Kind, cmd.Addr); err != nil {
				b.sendJSON(map[string]any{
					"cmd":     "route_switch_failed",
					"message": err.Error(),
				})
			}
		}()
	case "reconnect_session":
		go func() {
			if err := b.app.reconnectSession(active); err != nil {
				b.sendJSON(map[string]any{
					"cmd":     "route_switch_failed",
					"message": err.Error(),
				})
			}
		}()
	case "apply_network_config":
		go func() {
			if err := b.app.applyViewerNetworkConfigForSession(active, cmd); err != nil {
				b.sendJSON(map[string]any{
					"cmd":     "route_switch_failed",
					"message": err.Error(),
				})
			}
		}()
	case "save_display":
		b.app.applyViewerDisplayUpdateForSession(active, cmd)
	case "set_require_auth":
		if active != nil && cmd.RequireAuthBeforeConnect != nil {
			targetEnabled := *cmd.RequireAuthBeforeConnect
			profileID := active.profile.ID
			go func() {
				if _, err := b.app.setProfileRequireAuthBeforeConnect(profileID, targetEnabled, true); err != nil {
					b.app.clientMu.Lock()
					curProf := active.profile
					b.app.clientMu.Unlock()
					b.SendStreamConfig(curProf)
					if !isConnectAuthCanceled(err) {
						b.SendFileTransferNotice(err.Error())
					}
				}
			}()
		}
	case "disconnect":
		go func() {
			_, _ = b.app.disconnectSession(active)
		}()
	case "retry_reconnect":
		if active != nil {
			active.triggerRetryNow()
		}
	case "set_port_forwards":
		rules := cmd.PortForwards
		go func() {
			_ = b.app.applyViewerPortForwardsForSession(active, rules)
		}()
	case "open_file_transfer":
		peerID := ""
		if active != nil {
			peerID = "client:" + active.profile.ID
		}
		go b.app.OpenFileTransferForPeer(peerID)
	case "upload_dropped_files":
		paths := append([]string(nil), cmd.Paths...)
		go func() {
			task, err := b.app.uploadDroppedFilesToSession(active, paths)
			if err != nil {
				b.SendFileTransferNotice("上传失败：" + err.Error())
				return
			}
			b.SendFileTransferNotice("已开始上传到桌面：" + task.DisplayName)
		}()
	}
}

func (b *viewerSessionBridge) sendJSON(v any) {
	if b == nil {
		return
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return
	}
	raw = append(raw, '\n')
	b.mu.Lock()
	c := b.conn
	closed := b.closed
	b.mu.Unlock()
	if closed || c == nil {
		return
	}
	_ = c.SetWriteDeadline(time.Now().Add(2 * time.Second))
	_, _ = c.Write(raw)
}

// sampleRates computes average RX/TX byte rates since the last valid sample.
// Sub-200ms duplicate pushes reuse the previous rate without resetting the baseline window.
func (b *viewerSessionBridge) sampleRates(now time.Time, bytesRx, bytesTx uint64) (rxBps, txBps uint64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.lastStatsAt.IsZero() {
		b.lastStatsAt = now
		b.lastBytesRx = bytesRx
		b.lastBytesTx = bytesTx
		return 0, 0
	}
	dt := now.Sub(b.lastStatsAt).Seconds()
	if dt < 0.2 {
		return b.lastRxBps, b.lastTxBps
	}
	if bytesRx >= b.lastBytesRx {
		rxBps = uint64(float64(bytesRx-b.lastBytesRx) / dt)
	}
	if bytesTx >= b.lastBytesTx {
		txBps = uint64(float64(bytesTx-b.lastBytesTx) / dt)
	}
	b.lastRxBps = rxBps
	b.lastTxBps = txBps
	b.lastStatsAt = now
	b.lastBytesRx = bytesRx
	b.lastBytesTx = bytesTx
	return rxBps, txBps
}

func (b *viewerSessionBridge) SendStats(view RemoteClientSessionView) {
	if b == nil {
		return
	}
	rxBps, txBps := b.sampleRates(time.Now(), view.BytesReceived, view.BytesSent)

	routes := make([]viewerRoutePayload, 0, len(view.CandidateStats))
	for _, c := range view.CandidateStats {
		isCur := c.Kind == view.ActiveRoute && (c.Addr == "" || view.ActiveAddr == "" || c.Addr == view.ActiveAddr)
		routes = append(routes, viewerRoutePayload{
			Kind:          c.Kind,
			Label:         c.Label,
			NodeName:      c.NodeName,
			Addr:          c.Addr,
			Reachable:     c.Reachable,
			RelayDisabled: c.RelayDisabled,
			RttMs:         c.RttMs,
			LossPct:       c.LossPct,
			Current:       isCur,
		})
	}
	fwdRules := append([]tunnel.PortForwardRule(nil), view.PortForwards...)
	if fwdRules == nil {
		fwdRules = []tunnel.PortForwardRule{}
	}
	fwdStatuses := append([]tunnel.PortForwardRuleStatus(nil), view.PortForwardStatuses...)
	if fwdStatuses == nil {
		fwdStatuses = []tunnel.PortForwardRuleStatus{}
	}
	var themeMode string
	var lightTheme *bool
	var uiFont *string
	var poolEntries []viewerRelayPoolEntry
	poolIDs := append([]string(nil), view.RelayPoolIDs...)
	if b.app != nil {
		m := b.app.GetUITheme()
		lt := b.app.ResolveEffectiveIsLightTheme(m)
		uf := b.app.GetUIFont()
		themeMode = m
		lightTheme = &lt
		uiFont = &uf
		poolEntries = b.app.viewerRelayPoolEntries()
		poolIDs = b.app.viewerRelayPoolIDs(view.RelayPoolIDs)
	}
	if poolEntries == nil {
		poolEntries = []viewerRelayPoolEntry{}
	}
	autoSw := view.AutoSwitchRelay
	aggPunch := view.AggressivePunch
	hasTok := view.HasTunnelToken
	hasPw := view.HasPassword
	b.sendJSON(viewerStatsPayload{
		Cmd:                       "stats",
		Connected:                 view.Active,
		SessionProtocol:           view.SessionProtocol,
		TransportMode:             view.TransportMode,
		AutoSwitchRelay:           &autoSw,
		AggressivePunch:           &aggPunch,
		IdlePrewarmMode:           tunnel.NormalizeIdlePrewarmMode(view.IdlePrewarmMode),
		PunchStrength:             tunnel.NormalizePunchStrength(view.PunchStrength, view.AggressivePunch),
		TunnelServer:              view.TunnelServer,
		TunnelPort:                view.TunnelPort,
		TunnelRoom:                view.TunnelRoom,
		HasTunnelToken:            &hasTok,
		HasPassword:               &hasPw,
		Host:                      view.Host,
		Port:                      view.Port,
		RelayPoolIDs:              poolIDs,
		RelayPool:                 poolEntries,
		ModeLabel:                 view.ModeLabel,
		ActiveRoute:               view.ActiveRoute,
		ActiveAddr:                view.ActiveAddr,
		RttMs:                     view.RttMs,
		MinRttMs:                  view.MinRttMs,
		JitterMs:                  view.JitterMs,
		LossPct:                   view.LossPercent,
		RxBytesPerSec:             rxBps,
		TxBytesPerSec:             txBps,
		TotalRxBytes:              view.BytesReceived,
		TotalTxBytes:              view.BytesSent,
		StartedAtMs:               view.StartedAtMs,
		PeerFingerprintShort:      view.PeerFingerprintShort,
		Notice:                    view.LastNotice,
		RelayDisabled:             view.RelayDisabled,
		Routes:                    routes,
		PortForwards:              fwdRules,
		PortForwardStatuses:       fwdStatuses,
		ReverseForwardUnsupported: view.ReverseForwardUnsupported,
		ThemeMode:                 themeMode,
		LightTheme:                lightTheme,
		UiFont:                    uiFont,
	})
}

func (b *viewerSessionBridge) SendPortForwardsFailed(message string) {
	b.sendJSON(map[string]any{
		"cmd":     "port_forwards_failed",
		"message": message,
	})
}

func (b *viewerSessionBridge) SendFileTransferNotice(message string) {
	b.sendJSON(map[string]any{
		"cmd":     "file_transfer_notice",
		"message": message,
	})
}

func (b *viewerSessionBridge) SendReconnect(host string, port int) {
	b.sendJSON(map[string]any{
		"cmd":  "reconnect",
		"host": host,
		"port": port,
	})
}

func (b *viewerSessionBridge) SendHostUpdating(waitSec int, message string) {
	b.sendJSON(map[string]any{
		"cmd":     "host_updating",
		"waitSec": waitSec,
		"message": message,
	})
}

func (b *viewerSessionBridge) SendSessionEnded(reason, by, message string) {
	b.sendJSON(map[string]any{
		"cmd":     "session_ended",
		"reason":  reason,
		"by":      by,
		"message": message,
	})
}

func (b *viewerSessionBridge) SendSetIntercept(enabled bool) {
	b.sendJSON(map[string]any{
		"cmd":     "set_intercept",
		"enabled": enabled,
	})
}

func (b *viewerSessionBridge) SendFocus() {
	b.sendJSON(map[string]string{
		"cmd": "focus",
	})
}

func (b *viewerSessionBridge) SendTheme(mode string, isLight bool) {
	b.sendJSON(map[string]any{
		"cmd":        "set_theme",
		"themeMode":  normalizeUIThemeMode(mode),
		"lightTheme": isLight,
	})
}

func (b *viewerSessionBridge) SendFont(family string) {
	b.sendJSON(map[string]any{
		"cmd":    "set_font",
		"uiFont": normalizeUIFontFamily(family),
	})
}

func (b *viewerSessionBridge) SendStreamConfig(profile RemoteHostProfile) {
	b.sendJSON(map[string]any{
		"cmd":                   "stream_config",
		"width":                 profile.Width,
		"height":                profile.Height,
		"hostScreenWidth":       profile.HostScreenWidth,
		"hostScreenHeight":      profile.HostScreenHeight,
		"androidResolutionMode": profile.AndroidResolutionMode,
		"linuxScaleMode":        profile.LinuxScaleMode,
		"scalePercent":          profile.ScalePercent,
		"streamFps":         profile.StreamFps,
		"targetBitrateMbps": profile.TargetBitrateMbps,
		"preferHevc":        profile.PreferHevc,
		"videoEncoder":      tunnel.NormalizeVideoEncoder(profile.VideoEncoder),
		"hostVideoEncoders": cloneVideoEncoderCapsPtr(profile.HostVideoEncoders),
		"useVirtualDisplay": profile.UseVirtualDisplay,
		"privacyScreen":     profile.PrivacyScreen,
		"redirectAudio":         profile.RedirectAudio,
		"audioVolume":           clampAudioVolume(profile.AudioVolume),
		"microphoneCodec":       normalizeMicrophoneCodec(profile.MicrophoneCodec),
		"showMicFloatingButton": profile.ShowMicFloatingButton,
		"muteWhenUnfocused":     profile.MuteWhenUnfocused,
		"redirectClipboard":        profile.RedirectClipboard,
		"lockOnDisconnect":         profile.LockOnDisconnect,
		"requireAuthBeforeConnect": profile.RequireAuthBeforeConnect,
		"blockHostInput":           profile.BlockHostInput,
		"androidKeepUnlocked": profile.HostOS == "android" && profile.AndroidKeepUnlocked,
		"androidDimScreen":    profile.HostOS == "android" && profile.AndroidDimScreen,
		"androidBottomNav":    profile.HostOS == "android" && profile.AndroidBottomNav,
		"selectedDisplayId":   profile.SelectedDisplayID,
		"displayOverrides":    cloneDisplayOverrides(profile.DisplayOverrides),
	})
}

func (b *viewerSessionBridge) Close() {
	if b == nil {
		return
	}
	b.sendJSON(map[string]string{"cmd": "close"})
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	c := b.conn
	b.conn = nil
	ln := b.ln
	b.ln = nil
	b.mu.Unlock()

	if c != nil {
		_ = c.Close()
	}
	if ln != nil {
		_ = ln.Close()
	}
}

func buildViewerInitPayload(profile RemoteHostProfile, targetHost string, targetPort int, ctrlAddr, ctrlToken string) viewerInitPayload {
	return buildViewerInitPayloadWithThemeAndPool(profile, targetHost, targetPort, ctrlAddr, ctrlToken, uiThemeDark, false, nil)
}

func buildViewerInitPayloadWithTheme(profile RemoteHostProfile, targetHost string, targetPort int, ctrlAddr, ctrlToken, themeMode string, lightTheme bool) viewerInitPayload {
	return buildViewerInitPayloadWithThemeAndPool(profile, targetHost, targetPort, ctrlAddr, ctrlToken, themeMode, lightTheme, nil)
}

func buildViewerInitPayloadWithThemeAndPool(profile RemoteHostProfile, targetHost string, targetPort int, ctrlAddr, ctrlToken, themeMode string, lightTheme bool, pool []viewerRelayPoolEntry) viewerInitPayload {
	return buildViewerInitPayloadWithPrefsAndPool(profile, targetHost, targetPort, ctrlAddr, ctrlToken, themeMode, lightTheme, "", pool)
}

func buildViewerInitPayloadWithPrefsAndPool(profile RemoteHostProfile, targetHost string, targetPort int, ctrlAddr, ctrlToken, themeMode string, lightTheme bool, uiFont string, pool []viewerRelayPoolEntry) viewerInitPayload {
	cleanHost := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(targetHost, "["), "]"))
	if targetPort <= 0 || targetPort > 65535 {
		if profile.SessionProtocol == SessionProtocolDirectStream {
			targetPort = DefaultDirectStreamPort
		} else {
			targetPort = 3389
		}
	}
	poolCopy := append([]viewerRelayPoolEntry(nil), pool...)
	if poolCopy == nil {
		poolCopy = []viewerRelayPoolEntry{}
	}
	return viewerInitPayload{
		CtrlAddr:            ctrlAddr,
		CtrlToken:           ctrlToken,
		ProfileID:           profile.ID,
		ProfileName:         profile.Name,
		HostOS:                tunnel.NormalizeHostOS(profile.HostOS),
		HostScreenWidth:       profile.HostScreenWidth,
		HostScreenHeight:      profile.HostScreenHeight,
		AndroidResolutionMode: profile.AndroidResolutionMode,
		LinuxScaleMode:        profile.LinuxScaleMode,
		SessionProtocol:       normalizeSessionProtocol(profile.SessionProtocol),
		Host:                cleanHost,
		Port:                targetPort,
		Username:            profile.Username,
		Domain:              profile.Domain,
		Password:            profile.Password,
		HasPassword:         strings.TrimSpace(profile.Password) != "",
		UnlockPassword:      profile.UnlockPassword,
		TransportMode:       profile.TransportMode,
		AutoSwitchRelay:     profile.AutoSwitchRelay,
		AggressivePunch:     profile.AggressivePunch,
		IdlePrewarmMode:     tunnel.NormalizeIdlePrewarmMode(profile.IdlePrewarmMode),
		PunchStrength:       tunnel.NormalizePunchStrength(profile.PunchStrength, profile.AggressivePunch),
		TunnelServer:        profile.TunnelServer,
		TunnelPort:          profile.TunnelPort,
		TunnelRoom:          profile.TunnelRoom,
		HasTunnelToken:      strings.TrimSpace(profile.TunnelToken) != "",
		RelayPoolIDs:        append([]string(nil), profile.RelayPoolIDs...),
		RelayPool:           poolCopy,
		Width:               profile.Width,
		Height:              profile.Height,
		ScalePercent:        profile.ScalePercent,
		Fullscreen:          profile.Fullscreen,
		RedirectAudio:       profile.RedirectAudio,
		AudioVolume:         clampAudioVolume(profile.AudioVolume),
		RedirectMicrophone:    profile.redirectRDPMicrophone(),
		MicrophoneCodec:       normalizeMicrophoneCodec(profile.MicrophoneCodec),
		ShowMicFloatingButton: profile.ShowMicFloatingButton,
		MuteWhenUnfocused:     profile.MuteWhenUnfocused,
		RedirectClipboard:   profile.RedirectClipboard,
		DynamicResolution:   profile.DynamicResolution,
		InterceptSystemKeys: profile.InterceptSystemKeys,
		StreamFps:           profile.StreamFps,
		TargetBitrateMbps:   profile.TargetBitrateMbps,
		PreferHevc:          profile.PreferHevc,
		VideoEncoder:        tunnel.NormalizeVideoEncoder(profile.VideoEncoder),
		HostVideoEncoders:   cloneVideoEncoderCapsPtr(profile.HostVideoEncoders),
		UseVirtualDisplay:   profile.UseVirtualDisplay,
		PrivacyScreen:       profile.PrivacyScreen,
		AutoUnlockWindows:        profile.AutoUnlockWindows,
		LockOnDisconnect:         profile.LockOnDisconnect,
		RequireAuthBeforeConnect: profile.RequireAuthBeforeConnect,
		BlockHostInput:           profile.BlockHostInput,
		AndroidKeepUnlocked: profile.HostOS == "android" && profile.AndroidKeepUnlocked,
		AndroidDimScreen:    profile.HostOS == "android" && profile.AndroidDimScreen,
		AndroidBottomNav:    profile.HostOS == "android" && profile.AndroidBottomNav,
		SelectedDisplayID:   profile.SelectedDisplayID,
		DisplayOverrides:    cloneDisplayOverrides(profile.DisplayOverrides),
		ThemeMode:           normalizeUIThemeMode(themeMode),
		LightTheme:          lightTheme,
		UiFont:              normalizeUIFontFamily(uiFont),
		PortForwards:        tunnel.NormalizePortForwardRules(profile.PortForwards),
	}
}

type rdpLaunchResult struct {
	Cmd          *exec.Cmd
	RdpFilePath  string
	CredTarget   string
	ViewerBridge *viewerSessionBridge
	UsingBuiltIn bool
}

func launchBuiltInViewerProcess(app *App, viewerExe string, profile RemoteHostProfile, targetHost string, targetPort int) (rdpLaunchResult, error) {
	if strings.TrimSpace(viewerExe) == "" {
		return rdpLaunchResult{}, errors.New("未找到内置远控查看器 ldq-remote-viewer")
	}
	bridge, err := startViewerControlBridge(app)
	if err != nil {
		return rdpLaunchResult{}, err
	}

	themeMode := uiThemeDark
	isLight := false
	uiFont := ""
	var poolEntries []viewerRelayPoolEntry
	if app != nil {
		themeMode = app.GetUITheme()
		isLight = app.ResolveEffectiveIsLightTheme(themeMode)
		uiFont = app.GetUIFont()
		poolEntries = app.viewerRelayPoolEntries()
		profile.RelayPoolIDs = app.viewerRelayPoolIDs(profile.RelayPoolIDs)
	}
	payload := buildViewerInitPayloadWithPrefsAndPool(profile, targetHost, targetPort, bridge.Addr(), bridge.token, themeMode, isLight, uiFont, poolEntries)
	raw, err := json.Marshal(payload)
	if err != nil {
		bridge.Close()
		return rdpLaunchResult{}, err
	}
	raw = append(raw, '\n')

	cmd := exec.Command(viewerExe, "--stdin-init")
	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		bridge.Close()
		return rdpLaunchResult{}, err
	}
	if err := cmd.Start(); err != nil {
		_ = stdinPipe.Close()
		bridge.Close()
		return rdpLaunchResult{}, err
	}
	if cmd.Process != nil {
		allowProcessForeground(cmd.Process.Pid)
	}

	// Pass credentials strictly via stdin pipe rather than CLI flags or temp files.
	_, writeErr := stdinPipe.Write(raw)
	_ = stdinPipe.Close()
	if writeErr != nil {
		bridge.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		return rdpLaunchResult{}, writeErr
	}

	return rdpLaunchResult{
		Cmd:          cmd,
		ViewerBridge: bridge,
		UsingBuiltIn: true,
	}, nil
}
