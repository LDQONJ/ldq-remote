package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	tunnel "com.ldq/ldq-tunnel"
	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

const (
	TransportP2PFirst  = "P2P_FIRST"
	TransportRelayOnly = "RELAY_ONLY"
	TransportDirectTCP = "DIRECT_TCP"

	SessionProtocolRDP          = "RDP"
	SessionProtocolDirectStream = "DIRECT_STREAM"
	DefaultDirectStreamPort     = 34890

	clientProfilesFileName = "client_profiles.json"
)

// RemoteHostProfile stores a saved target Windows machine managed by the desktop client,
// DisplayOverrideConfig stores per-display resolution and DPI scale overrides for a remote host.
// Width/Height == 0 keeps the display's native resolution unless FollowWindow is true;
// ScalePercent == 0 keeps native DPI scale.
type DisplayOverrideConfig struct {
	Width        int  `json:"width"`
	Height       int  `json:"height"`
	ScalePercent int  `json:"scalePercent"`
	FollowWindow bool `json:"followWindow,omitempty"`
}

func normalizeDisplayOverrides(in map[string]DisplayOverrideConfig) map[string]DisplayOverrideConfig {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]DisplayOverrideConfig, len(in))
	for rawKey, v := range in {
		key := strings.TrimSpace(rawKey)
		if key == "" || len(key) > 256 {
			continue
		}
		follow := v.FollowWindow
		w, h := v.Width, v.Height
		if follow || w <= 0 || h <= 0 || w > 7680 || h > 4320 {
			w, h = 0, 0
		} else {
			w &^= 1
			h &^= 1
			if w < 320 || h < 240 {
				w, h = 0, 0
			}
		}
		sc := v.ScalePercent
		if sc <= 0 {
			sc = 0
		} else if sc < 100 {
			sc = 100
		} else if sc > 300 {
			sc = 300
		}
		if !follow && w == 0 && h == 0 && sc == 0 {
			continue
		}
		out[key] = DisplayOverrideConfig{Width: w, Height: h, ScalePercent: sc, FollowWindow: follow}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func cloneDisplayOverrides(in map[string]DisplayOverrideConfig) map[string]DisplayOverrideConfig {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]DisplayOverrideConfig, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// mirroring the Android ConnectionProfile model for tunnel, credentials, RDP display, and DirectStream settings.
type RemoteHostProfile struct {
	ID                  string `json:"id"`
	Name                string `json:"name"`
	Host                string `json:"host"`
	Port                int    `json:"port"`
	StreamPort          int    `json:"streamPort"`
	Username            string `json:"username"`
	Password            string `json:"password"`
	UnlockPassword      string `json:"unlockPassword"`
	Domain              string `json:"domain"`
	TerminalUsername    string `json:"terminalUsername,omitempty"`
	TerminalPassword    string `json:"terminalPassword,omitempty"`
	TerminalDomain      string `json:"terminalDomain,omitempty"`
	SessionProtocol     string `json:"sessionProtocol"` // RDP | DIRECT_STREAM
	HostOS              string `json:"hostOs,omitempty"`
	HostHeadless        bool   `json:"hostHeadless,omitempty"`
	TransportMode       string `json:"transportMode"`   // P2P_FIRST | RELAY_ONLY | DIRECT_TCP
	AutoSwitchRelay     bool   `json:"autoSwitchRelay"`
	AggressivePunch          bool   `json:"aggressivePunch"`
	IdlePrewarmMode          string `json:"idlePrewarmMode,omitempty"` // "off" | "lan" (default) | "full"
	PunchStrength            string `json:"punchStrength,omitempty"`   // "auto" | "gentle" | "aggressive"
	PunchStrengthUpdatedAtMs int64  `json:"punchStrengthUpdatedAtMs,omitempty"`
	TunnelServer        string                    `json:"tunnelServer"`
	RelayServers        []tunnel.RelayServerEntry `json:"relayServers,omitempty"`
	RelayPoolIDs        []string                  `json:"relayPoolIds,omitempty"`
	TunnelPort          int                       `json:"tunnelPort"`
	TunnelRoom          string `json:"tunnelRoom"`
	TunnelToken         string `json:"tunnelToken"`
	TunnelServerToken     string `json:"tunnelServerToken"`
	PeerCertFingerprint   string `json:"peerCertFingerprint"`
	PeerClientFingerprint string `json:"peerClientFingerprint,omitempty"`
	PeerPairedAtMs        int64  `json:"peerPairedAtMs,omitempty"`
	WallpaperHash         string `json:"wallpaperHash,omitempty"`
	HostScreenWidth       int    `json:"hostScreenWidth,omitempty"`
	HostScreenHeight      int    `json:"hostScreenHeight,omitempty"`
	AndroidResolutionMode string `json:"androidResolutionMode,omitempty"`
	LinuxScaleMode        string `json:"linuxScaleMode,omitempty"`
	Fullscreen            bool   `json:"fullscreen"`
	Width               int    `json:"width"`        // 0 = native/auto
	Height              int    `json:"height"`       // 0 = native/auto
	ScalePercent        int    `json:"scalePercent"` // 0 = default, or 100..500
	RedirectAudio       bool   `json:"redirectAudio"`
	AudioVolume         int    `json:"audioVolume"`
	RedirectMicrophone    bool   `json:"redirectMicrophone"`
	MicrophoneCodec       string `json:"microphoneCodec,omitempty"`
	ShowMicFloatingButton bool   `json:"showMicFloatingButton,omitempty"`
	MuteWhenUnfocused     bool   `json:"muteWhenUnfocused"`
	RedirectClipboard   bool   `json:"redirectClipboard"`
	DynamicResolution   bool   `json:"dynamicResolution"`
	InterceptSystemKeys bool   `json:"interceptSystemKeys"`
	StreamFps           int    `json:"streamFps"`         // 15..120 (default 60)
	TargetBitrateMbps   int    `json:"targetBitrateMbps"` // 0 = auto, or 1..200
	PreferHevc          bool                             `json:"preferHevc"`
	VideoEncoder        string                           `json:"videoEncoder,omitempty"`
	HostVideoEncoders   *tunnel.VideoEncoderCapabilities `json:"hostVideoEncoders,omitempty"`
	UseVirtualDisplay   bool                             `json:"useVirtualDisplay"`
	PrivacyScreen       bool   `json:"privacyScreen"`
	AutoUnlockWindows        bool                             `json:"autoUnlockWindows"`
	LockOnDisconnect         bool                             `json:"lockOnDisconnect"`
	RequireAuthBeforeConnect bool                             `json:"requireAuthBeforeConnect"`
	BlockHostInput           bool                             `json:"blockHostInput"`
	AndroidKeepUnlocked bool                             `json:"androidKeepUnlocked,omitempty"`
	AndroidDimScreen    bool                             `json:"androidDimScreen,omitempty"`
	AndroidBottomNav    bool                             `json:"androidBottomNav,omitempty"`
	SelectedDisplayID   string                           `json:"selectedDisplayId,omitempty"`
	DisplayOverrides    map[string]DisplayOverrideConfig `json:"displayOverrides,omitempty"`
	OverlayHintIPs      []string                         `json:"overlayHintIps,omitempty"`
	PortForwards        []tunnel.PortForwardRule         `json:"portForwards,omitempty"`
	UpdatedAtMs         int64                    `json:"updatedAtMs"`
}

// UnmarshalJSON defaults InterceptSystemKeys and DirectStream convenience options when reading
// legacy saved profiles while preserving explicit false values.
func (p *RemoteHostProfile) UnmarshalJSON(data []byte) error {
	type alias RemoteHostProfile
	aux := struct {
		*alias
		RawAudioVolume  *int    `json:"audioVolume"`
		RawIntercept    *bool   `json:"interceptSystemKeys"`
		RawPreferHevc   *bool   `json:"preferHevc"`
		RawUseVdd       *bool   `json:"useVirtualDisplay"`
		RawAutoUnlock   *bool   `json:"autoUnlockWindows"`
		RawAggressive   *bool   `json:"aggressivePunch"`
		RawPrewarm      *string `json:"idlePrewarmMode"`
		RawPunchStr     *string `json:"punchStrength"`
		RawUnlockPass   *string `json:"unlockPassword"`
	}{
		alias: (*alias)(p),
	}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	if aux.RawAudioVolume == nil {
		p.AudioVolume = 100
	} else {
		p.AudioVolume = clampAudioVolume(*aux.RawAudioVolume)
	}
	p.MicrophoneCodec = normalizeMicrophoneCodec(p.MicrophoneCodec)
	if aux.RawIntercept == nil {
		p.InterceptSystemKeys = true
	} else {
		p.InterceptSystemKeys = *aux.RawIntercept
	}
	if aux.RawPreferHevc == nil {
		p.PreferHevc = true
	} else {
		p.PreferHevc = *aux.RawPreferHevc
	}
	if aux.RawUseVdd == nil {
		p.UseVirtualDisplay = true
	} else {
		p.UseVirtualDisplay = *aux.RawUseVdd
	}
	if aux.RawAutoUnlock == nil {
		p.AutoUnlockWindows = true
	} else {
		p.AutoUnlockWindows = *aux.RawAutoUnlock
	}
	if aux.RawAggressive == nil {
		p.AggressivePunch = true
	} else {
		p.AggressivePunch = *aux.RawAggressive
	}
	rawPrewarm := ""
	if aux.RawPrewarm != nil {
		rawPrewarm = *aux.RawPrewarm
	}
	p.IdlePrewarmMode = tunnel.NormalizeIdlePrewarmMode(rawPrewarm)
	rawStrength := ""
	if aux.RawPunchStr != nil {
		rawStrength = *aux.RawPunchStr
	}
	p.PunchStrength = tunnel.NormalizePunchStrength(rawStrength, p.AggressivePunch)
	p.AggressivePunch = p.PunchStrength != tunnel.PunchStrengthNone && p.PunchStrength != tunnel.PunchStrengthGentle
	if aux.RawUnlockPass == nil {
		if strings.EqualFold(strings.TrimSpace(p.SessionProtocol), SessionProtocolDirectStream) && p.Password != "" {
			p.UnlockPassword = p.Password
		}
	} else {
		p.UnlockPassword = *aux.RawUnlockPass
	}
	return nil
}

// PairRemoteHostRequest represents parameters from the Windows UI pairing dialog.
type PairRemoteHostRequest struct {
	DeviceName         string   `json:"deviceName"`
	PinCode            string   `json:"pinCode,omitempty"`
	QRURI              string   `json:"qrUri,omitempty"`
	ServerAddr         string   `json:"serverAddr,omitempty"`
	ServerPort         int      `json:"serverPort,omitempty"`
	RelayPoolIDs       []string `json:"relayPoolIds,omitempty"`
	AllowPeerControlMe bool     `json:"allowPeerControlMe,omitempty"`
	PeerHintIP         string   `json:"peerHintIp,omitempty"`
	TimeoutMs          int      `json:"timeoutMs,omitempty"`
}

// PairRemoteHostResponse returns the updated client snapshot and newly paired profile.
type PairRemoteHostResponse struct {
	Profile  RemoteHostProfile   `json:"profile"`
	Snapshot RemoteClientSnapshot `json:"snapshot"`
}

// RemoteClientSessionView summarizes live RDP / DirectStream + tunnel state for the Windows UI.
type RemoteClientSessionView struct {
	Active          bool                        `json:"active"`
	Connecting      bool                        `json:"connecting"`
	ProfileID       string                      `json:"profileId,omitempty"`
	ProfileName     string                      `json:"profileName,omitempty"`
	SessionProtocol string                      `json:"sessionProtocol,omitempty"`
	TransportMode   string                      `json:"transportMode,omitempty"`
	AutoSwitchRelay bool                        `json:"autoSwitchRelay"`
	AggressivePunch          bool                        `json:"aggressivePunch"`
	IdlePrewarmMode          string                      `json:"idlePrewarmMode,omitempty"`
	PunchStrength            string                      `json:"punchStrength,omitempty"`
	PunchStrengthUpdatedAtMs int64                       `json:"punchStrengthUpdatedAtMs,omitempty"`
	TunnelServer    string                      `json:"tunnelServer,omitempty"`
	TunnelPort      int                         `json:"tunnelPort,omitempty"`
	TunnelRoom      string                      `json:"tunnelRoom,omitempty"`
	HasTunnelToken  bool                        `json:"hasTunnelToken,omitempty"`
	HasPassword     bool                        `json:"hasPassword,omitempty"`
	Host            string                      `json:"host,omitempty"`
	Port            int                         `json:"port,omitempty"`
	RelayPoolIDs    []string                    `json:"relayPoolIds,omitempty"`
	TargetEndpoint  string                      `json:"targetEndpoint,omitempty"`
	ModeLabel       string                      `json:"modeLabel,omitempty"`
	ActiveRoute     string                      `json:"activeRoute,omitempty"`
	ActiveAddr      string                      `json:"activeAddr,omitempty"`
	ActiveFamily    string                      `json:"activeFamily,omitempty"`
	RemoteAddr      string                      `json:"remoteAddr,omitempty"`
	LocalPort       int                         `json:"localPort,omitempty"`
	LocalStreamPort int                         `json:"localStreamPort,omitempty"`
	RdpRunning      bool                        `json:"rdpRunning"`
	RdpPid          int                         `json:"rdpPid,omitempty"`
	RttMs           float64                     `json:"rttMs,omitempty"`
	MinRttMs        float64                     `json:"minRttMs,omitempty"`
	JitterMs        float64                     `json:"jitterMs,omitempty"`
	LossPercent     float64                     `json:"lossPercent,omitempty"`
	BytesSent       uint64                      `json:"bytesSent,omitempty"`
	BytesReceived   uint64                      `json:"bytesReceived,omitempty"`
	StartedAtMs     int64                       `json:"startedAtMs,omitempty"`
	PeerFingerprintShort string                 `json:"peerFingerprintShort,omitempty"`
	UsingBuiltIn        bool                        `json:"usingBuiltIn"`
	HostUpdating        bool                        `json:"hostUpdating,omitempty"`
	HostUpdatingWaitSec int                         `json:"hostUpdatingWaitSec,omitempty"`
	SessionEnded        bool                        `json:"sessionEnded,omitempty"`
	SessionEndedReason  string                      `json:"sessionEndedReason,omitempty"`
	SessionEndedBy      string                      `json:"sessionEndedBy,omitempty"`
	RelayDisabled       bool                        `json:"relayDisabled,omitempty"`
	LastNotice                string                         `json:"lastNotice,omitempty"`
	Error                     string                         `json:"error,omitempty"`
	CandidateStats            []tunnel.RouteQualityMetric    `json:"candidateStats,omitempty"`
	PortForwards              []tunnel.PortForwardRule       `json:"portForwards,omitempty"`
	PortForwardStatuses       []tunnel.PortForwardRuleStatus `json:"portForwardStatuses,omitempty"`
	ReverseForwardUnsupported bool                           `json:"reverseForwardUnsupported,omitempty"`
}

// RemoteClientSnapshot bundles local client identity, saved hosts, and live session state.
type RemoteClientSnapshot struct {
	LocalDeviceName     string                          `json:"localDeviceName"`
	LocalFingerprint    string                          `json:"localFingerprint"`
	LocalShortFP        string                          `json:"localShortFingerprint"`
	ProfilesPath        string                          `json:"profilesPath"`
	SuggestedServer     string                          `json:"suggestedServer,omitempty"`
	RelayPool           []RelayPoolEntry                `json:"relayPool"`
	DefaultPairRelayIDs []string                        `json:"defaultPairRelayIds"`
	Profiles            []RemoteHostProfile             `json:"profiles"`
	Session                RemoteClientSessionView         `json:"session"`
	Sessions               []RemoteClientSessionView       `json:"sessions"`
	StandaloneFilePeer     *tunnel.FilePeerSummary         `json:"standaloneFilePeer,omitempty"`
	StandalonePortForwards []StandalonePortForwardView     `json:"standalonePortForwards,omitempty"`
	StandaloneMounts       []tunnel.HeadlessMountStatus    `json:"standaloneMounts,omitempty"`
	LocalOS                string                          `json:"localOs,omitempty"`
	OpenTerminalProfileIDs []string                        `json:"openTerminalProfileIds,omitempty"`
	HostStatuses           map[string]RemoteHostLiveStatus `json:"hostStatuses"`
	Wallpapers          map[string]string               `json:"wallpapers"`
	PeerUnpairedNames   []string                        `json:"peerUnpairedNames,omitempty"`
}

type activeClientSession struct {
	profile         RemoteHostProfile
	sess            *tunnel.ClientSession
	tunnelCtx       context.Context
	tunnelCancel    context.CancelFunc
	localPort       int
	localStreamPort int
	localRdpLn      net.Listener
	rdpCmd          *exec.Cmd
	rdpFilePath     string
	credTarget      string
	viewerBridge    *viewerSessionBridge
	fwdHub          *tunnel.PortForwardHub
	fileHub         *tunnel.FileHub
	usingBuiltIn    bool
	preferredRoute  string
	preferredAddr   string
	startedAtMs     int64
	lastSwitchAt    time.Time
	lastNotice         string
	lastNoticeUntil    time.Time
	lastError          string
	hostUpdating            bool
	hostUpdatingConfirmed   bool
	hostUpdatingSince       time.Time
	hostUpdatingSettle      time.Time
	hostUpdatingOnlineSince time.Time
	hostUpdatingOnlineTries int
	hostUpdatingPrevSeenMs  int64
	lastUpdateProbeAt       time.Time
	sessionEnded       bool
	sessionEndedReason string
	sessionEndedBy     string
	recoveryInFlight   atomic.Bool
	reconnecting       bool
	reconnectAttempts  int
	nextReconnectAt    time.Time
	lastForceRetryAt   time.Time
	retryNotifyCh      chan struct{}
	monitorCancel      context.CancelFunc
	closed          bool
	closedBytesSent uint64
	closedBytesRecv uint64
	lastBankedSess  *tunnel.ClientSession

	switchMu       sync.Mutex
	activeRdpMu    sync.Mutex
	activeRdpConns map[net.Conn]*tunnel.ClientSession
}

// bankRetiredSessionLocked accumulates a retired ClientSession's final traffic
// counters at most once before it is closed or replaced. Caller must hold clientMu.
func (s *activeClientSession) bankRetiredSessionLocked(sess *tunnel.ClientSession, st tunnel.TunnelStatus) {
	if s == nil || sess == nil || s.lastBankedSess == sess {
		return
	}
	s.closedBytesSent += st.BytesSent
	s.closedBytesRecv += st.BytesReceived
	s.lastBankedSess = sess
}

func (s *activeClientSession) triggerRetryNow() {
	if s == nil || s.retryNotifyCh == nil {
		return
	}
	select {
	case s.retryNotifyCh <- struct{}{}:
	default:
	}
}

func (s *activeClientSession) resetReconnectStateLocked() {
	if s == nil {
		return
	}
	s.reconnecting = false
	s.reconnectAttempts = 0
	s.nextReconnectAt = time.Time{}
}

func (s *activeClientSession) trackRdpConn(c net.Conn, owner *tunnel.ClientSession) {
	if s == nil || c == nil {
		return
	}
	s.activeRdpMu.Lock()
	if s.activeRdpConns == nil {
		s.activeRdpConns = make(map[net.Conn]*tunnel.ClientSession)
	}
	s.activeRdpConns[c] = owner
	s.activeRdpMu.Unlock()
}

func (s *activeClientSession) untrackRdpConn(c net.Conn) {
	if s == nil || c == nil {
		return
	}
	s.activeRdpMu.Lock()
	delete(s.activeRdpConns, c)
	s.activeRdpMu.Unlock()
}

func (s *activeClientSession) closeRdpConnsForSession(target *tunnel.ClientSession) {
	if s == nil {
		return
	}
	var toClose []net.Conn
	s.activeRdpMu.Lock()
	for c, owner := range s.activeRdpConns {
		if target == nil || owner == target {
			toClose = append(toClose, c)
			delete(s.activeRdpConns, c)
		}
	}
	s.activeRdpMu.Unlock()
	for _, c := range toClose {
		_ = c.Close()
	}
}

func newRandomProfileID() string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err == nil {
		return hex.EncodeToString(b[:])
	}
	return fmt.Sprintf("host-%d", time.Now().UnixNano())
}

func normalizeSessionProtocol(raw string) string {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case SessionProtocolDirectStream, "STREAM":
		return SessionProtocolDirectStream
	default:
		return SessionProtocolRDP
	}
}

func normalizeTransportMode(raw string) string {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case TransportRelayOnly, "RELAY":
		return TransportRelayOnly
	case TransportDirectTCP, "TCP":
		return TransportDirectTCP
	default:
		return TransportP2PFirst
	}
}

func stripDefaultPortFromSpec(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(trimmed, "[") {
		if idx := strings.Index(trimmed, "]"); idx > 0 {
			return trimmed[1:idx]
		}
	}
	firstColon := strings.IndexByte(trimmed, ':')
	lastColon := strings.LastIndexByte(trimmed, ':')
	if firstColon >= 0 && firstColon == lastColon {
		return trimmed[:firstColon]
	}
	return trimmed
}

func isHostMirroringTunnelServer(host, tunnelServer string, tunnelPort int) bool {
	cleanHost := strings.TrimSpace(host)
	if cleanHost == "" {
		return false
	}
	cleanServer := strings.TrimSpace(tunnelServer)
	if cleanServer == "" {
		return false
	}
	if strings.EqualFold(cleanHost, cleanServer) {
		return true
	}
	if tunnelPort <= 0 || tunnelPort > 65535 {
		tunnelPort = 34880
	}
	bareHost := stripDefaultPortFromSpec(cleanHost)
	for _, entry := range strings.Split(cleanServer, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		entryBare := stripDefaultPortFromSpec(entry)
		entryWithPort := entry
		if !strings.Contains(entry, ":") {
			entryWithPort = fmt.Sprintf("%s:%d", entry, tunnelPort)
		}
		if strings.EqualFold(cleanHost, entry) ||
			strings.EqualFold(cleanHost, entryWithPort) ||
			strings.EqualFold(bareHost, entryBare) {
			return true
		}
	}
	return false
}

func normalizeRemoteProfile(p RemoteHostProfile) RemoteHostProfile {
	if strings.TrimSpace(p.ID) == "" {
		p.ID = newRandomProfileID()
	}
	p.HostOS = tunnel.NormalizeHostOS(p.HostOS)
	if p.HostOS == "darwin" || p.HostOS == "linux" || p.HostOS == "android" || p.HostHeadless {
		p.SessionProtocol = SessionProtocolDirectStream
	} else {
		p.SessionProtocol = normalizeSessionProtocol(p.SessionProtocol)
	}
	if p.SessionProtocol != SessionProtocolRDP {
		p.RedirectMicrophone = false
	}
	p.TransportMode = normalizeTransportMode(p.TransportMode)
	if p.Port <= 0 || p.Port > 65535 {
		p.Port = 3389
	}
	if p.StreamPort <= 0 || p.StreamPort > 65535 {
		p.StreamPort = DefaultDirectStreamPort
	}
	if p.StreamFps <= 0 {
		p.StreamFps = 60
	} else if p.StreamFps < 15 {
		p.StreamFps = 15
	} else if p.StreamFps > 120 {
		p.StreamFps = 120
	}
	if p.TargetBitrateMbps < 0 {
		p.TargetBitrateMbps = 0
	} else if p.TargetBitrateMbps > 200 {
		p.TargetBitrateMbps = 200
	}
	if !p.UseVirtualDisplay {
		p.PrivacyScreen = false
	}
	p.VideoEncoder = tunnel.NormalizeVideoEncoder(p.VideoEncoder)
	if p.TunnelPort <= 0 || p.TunnelPort > 65535 {
		p.TunnelPort = 34880
	}
	if len(p.RelayPoolIDs) > 0 {
		seenPID := make(map[string]bool, len(p.RelayPoolIDs))
		cleanPIDs := make([]string, 0, len(p.RelayPoolIDs))
		for _, rawID := range p.RelayPoolIDs {
			pid := strings.TrimSpace(rawID)
			if pid != "" && !seenPID[pid] {
				seenPID[pid] = true
				cleanPIDs = append(cleanPIDs, pid)
			}
		}
		p.RelayPoolIDs = cleanPIDs
	}
	if len(p.RelayServers) > 0 {
		p.RelayServers = tunnel.NormalizeRelayServerEntries(p.RelayServers, p.TunnelPort)
		if len(p.RelayServers) > 0 {
			p.TunnelServer = tunnel.RelayServerAddrsString(p.RelayServers, p.TunnelPort)
			commonTok := p.RelayServers[0].Token
			uniform := true
			for _, re := range p.RelayServers[1:] {
				if re.Token != commonTok {
					uniform = false
					break
				}
			}
			if uniform {
				p.TunnelServerToken = commonTok
			} else {
				p.TunnelServerToken = ""
			}
		} else {
			p.RelayServers = nil
			p.TunnelServer = ""
		}
	} else {
		p.TunnelServer = tunnel.MergeJNIServerAddr(strings.TrimSpace(p.TunnelServer), p.TunnelPort)
	}
	p.Host = strings.TrimSpace(p.Host)
	if p.TransportMode != TransportDirectTCP && isHostMirroringTunnelServer(p.Host, p.TunnelServer, p.TunnelPort) {
		p.Host = ""
	}
	p.Username = strings.TrimSpace(p.Username)
	p.Domain = strings.TrimSpace(p.Domain)
	p.TunnelRoom = strings.TrimSpace(p.TunnelRoom)
	if p.TunnelRoom == "" {
		p.TunnelRoom = "win-pc"
	}
	p.PeerCertFingerprint = tunnel.NormalizeFingerprint(p.PeerCertFingerprint)
	if cliFP := tunnel.NormalizeFingerprint(p.PeerClientFingerprint); len(cliFP) == 64 {
		p.PeerClientFingerprint = cliFP
	} else {
		p.PeerClientFingerprint = ""
	}
	if p.HostOS == "android" {
		p.AndroidResolutionMode = NormalizeAndroidResolutionMode(p.AndroidResolutionMode)
		p.UseVirtualDisplay = false
		p.PrivacyScreen = false
		p.AutoUnlockWindows = false
		p.DynamicResolution = false
		switch p.AndroidResolutionMode {
		case AndroidResModeAuto:
			p.Width = 0
			p.Height = 0
		case AndroidResModeNative:
			if p.HostScreenWidth > 0 && p.HostScreenHeight > 0 {
				p.Width, p.Height = ComputeAndroidTierDimensions(p.HostScreenWidth, p.HostScreenHeight, p.AndroidResolutionMode)
			} else {
				p.Width = 0
				p.Height = 0
			}
		default:
			if p.HostScreenWidth > 0 && p.HostScreenHeight > 0 {
				p.Width, p.Height = ComputeAndroidTierDimensions(p.HostScreenWidth, p.HostScreenHeight, p.AndroidResolutionMode)
			} else {
				w, h := ComputeAndroidTierDimensions(0, 0, p.AndroidResolutionMode)
				p.Width, p.Height = w, h
			}
		}
	} else {
		p.AndroidKeepUnlocked = false
		p.AndroidDimScreen = false
		p.AndroidBottomNav = false
		if p.HostOS == "linux" {
			p.LinuxScaleMode = NormalizeLinuxScaleMode(p.LinuxScaleMode)
		} else {
			p.LinuxScaleMode = ""
		}
		if p.Width <= 0 || p.Height <= 0 {
			p.Width = 0
			p.Height = 0
		} else {
			p.Width, p.Height = normalizeClientStreamDimensions(p.Width, p.Height)
		}
	}
	if p.ScalePercent <= 0 {
		p.ScalePercent = 0
	} else {
		if p.ScalePercent < 100 {
			p.ScalePercent = 100
		} else if p.ScalePercent > 500 {
			p.ScalePercent = 500
		}
	}
	p.AudioVolume = clampAudioVolume(p.AudioVolume)
	p.MicrophoneCodec = normalizeMicrophoneCodec(p.MicrophoneCodec)
	p.SelectedDisplayID = strings.TrimSpace(p.SelectedDisplayID)
	if len(p.SelectedDisplayID) > 256 {
		p.SelectedDisplayID = p.SelectedDisplayID[:256]
	}
	if p.HostOS == "android" {
		p.SelectedDisplayID = ""
		p.DisplayOverrides = nil
	} else {
		p.DisplayOverrides = normalizeDisplayOverrides(p.DisplayOverrides)
	}
	if p.PortForwards != nil {
		p.PortForwards = tunnel.NormalizePortForwardRules(p.PortForwards)
	}
	if len(p.OverlayHintIPs) > 0 {
		p.OverlayHintIPs = tunnel.NormalizeOverlayHintIPs(p.OverlayHintIPs, 0)
	}
	if strings.TrimSpace(p.Name) == "" {
		switch {
		case p.TransportMode == TransportDirectTCP && p.Host != "":
			p.Name = p.Host
		case p.TunnelRoom != "":
			p.Name = p.TunnelRoom
		case p.HostOS == "darwin":
			p.Name = "Mac 主机"
		case p.HostOS == "linux":
			p.Name = "Linux 主机"
		case p.HostOS == "android":
			p.Name = "Android 设备"
		default:
			p.Name = "Windows 主机"
		}
	}
	if p.UpdatedAtMs <= 0 {
		p.UpdatedAtMs = time.Now().UnixMilli()
	}
	return p
}

func normalizeClientStreamDimensions(width, height int) (int, int) {
	portrait := height > width && width <= 2400
	minW, maxW := 640, 3840
	minH, maxH := 480, 2400
	if portrait {
		minW, maxW = 480, 2400
		minH, maxH = 640, 3840
	}
	w := clampEvenDimension(width, minW, maxW)
	h := clampEvenDimension(height, minH, maxH)
	const maxPixels = 3840 * 2400
	if portrait && w*h > maxPixels {
		h = clampEvenDimension(maxPixels/w, minH, maxH)
	}
	return w, h
}

func clampAudioVolume(v int) int {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

func normalizeMicrophoneCodec(raw string) string {
	if strings.EqualFold(strings.TrimSpace(raw), "opus") {
		return "opus"
	}
	return "pcm"
}

func clampEvenDimension(v, minV, maxV int) int {
	if v < minV {
		v = minV
	} else if v > maxV {
		v = maxV
	}
	v &^= 1
	if v < minV {
		return minV
	}
	return v
}

const (
	AndroidResModeAuto   = "auto"
	AndroidResMode1280   = "1280"
	AndroidResMode1920   = "1920"
	AndroidResMode2560   = "2560"
	AndroidResModeNative = "native"
)

func NormalizeAndroidResolutionMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case AndroidResMode1280, "720", "720p":
		return AndroidResMode1280
	case AndroidResMode1920, "1080", "1080p":
		return AndroidResMode1920
	case AndroidResMode2560, "2k", "1440p":
		return AndroidResMode2560
	case AndroidResModeNative:
		return AndroidResModeNative
	default:
		return AndroidResModeAuto
	}
}

const (
	LinuxScaleModeProportional = "proportional"
	LinuxScaleModeFractional   = "fractional"
)

func NormalizeLinuxScaleMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case LinuxScaleModeFractional:
		return LinuxScaleModeFractional
	default:
		return LinuxScaleModeProportional
	}
}

func align16Dimension(v int) int {
	if v < 240 {
		v = 240
	}
	r := ((v + 8) / 16) * 16
	if r < 256 {
		return 256
	}
	return r
}

func alignEvenDimension(v int) int {
	if v < 256 {
		v = 256
	}
	v &^= 1
	if v < 256 {
		return 256
	}
	return v
}

func ComputeAndroidTierDimensions(screenW, screenH int, mode string) (int, int) {
	norm := NormalizeAndroidResolutionMode(mode)
	if norm == AndroidResModeAuto {
		return 0, 0
	}
	if screenW <= 0 || screenH <= 0 {
		switch norm {
		case AndroidResMode1280:
			return 1280, 720
		case AndroidResMode1920:
			return 1920, 1080
		case AndroidResMode2560:
			return 2560, 1440
		case AndroidResModeNative:
			return 3840, 2160
		default:
			return 0, 0
		}
	}
	rawW := max(240, screenW)
	rawH := max(240, screenH)
	if norm == AndroidResModeNative {
		return alignEvenDimension(rawW), alignEvenDimension(rawH)
	}
	portrait := rawH >= rawW
	physShort := min(rawW, rawH)
	physLong := max(rawW, rawH)
	tierLong := 1920
	switch norm {
	case AndroidResMode1280:
		tierLong = 1280
	case AndroidResMode2560:
		tierLong = 2560
	}
	effLong := min(physLong, tierLong)
	if minBound := min(480, physLong); effLong < minBound {
		effLong = minBound
	}
	if effLong >= physLong {
		return alignEvenDimension(rawW), alignEvenDimension(rawH)
	}
	scaledLong := max(256, int(math.Round(float64(effLong)/2.0))*2)
	scaledShort := max(256, int(math.Round((float64(physShort)*float64(scaledLong)/float64(physLong))/2.0))*2)
	if portrait {
		return scaledShort, scaledLong
	}
	return scaledLong, scaledShort
}

func mergePairedRemoteProfile(existing []RemoteHostProfile, paired *tunnel.PairHostResult) ([]RemoteHostProfile, RemoteHostProfile) {
	hostFP := tunnel.NormalizeFingerprint(paired.HostFingerprint)
	srvPort := paired.ServerPort
	if srvPort <= 0 || srvPort > 65535 {
		srvPort = 34880
	}
	pairedRelays := tunnel.NormalizeRelayServerEntries(paired.RelayServers, srvPort)
	var mergedSrv string
	if len(pairedRelays) > 0 {
		mergedSrv = tunnel.RelayServerAddrsString(pairedRelays, srvPort)
	} else {
		mergedSrv = tunnel.MergeServerAddrStrings(strings.TrimSpace(paired.ServerHost), paired.ServerAddrs, paired.ServerPort)
		if mergedSrv != "" {
			pairedRelays = tunnel.ResolveEffectiveRelayEntries(nil, mergedSrv, paired.ServerToken, "", srvPort)
		}
	}
	rdpPort := paired.TargetPort
	if rdpPort <= 0 || rdpPort > 65535 {
		rdpPort = 3389
	}

	streamPort := paired.StreamPort
	if streamPort <= 0 || streamPort > 65535 {
		streamPort = DefaultDirectStreamPort
	}

	matchIdx := -1
	if len(hostFP) == 64 {
		for i, item := range existing {
			if tunnel.NormalizeFingerprint(item.PeerCertFingerprint) == hostFP {
				matchIdx = i
				break
			}
		}
	}
	if matchIdx < 0 {
		for i, item := range existing {
			if item.PeerCertFingerprint == "" &&
				strings.EqualFold(item.TunnelRoom, paired.Room) &&
				strings.EqualFold(item.TunnelServer, mergedSrv) {
				matchIdx = i
				break
			}
		}
	}

	nowMs := time.Now().UnixMilli()
	pairedOS := tunnel.NormalizeHostOS(paired.HostOS)
	peerCliFP := tunnel.NormalizeFingerprint(paired.HostClientFingerprint)
	if len(peerCliFP) != 64 {
		peerCliFP = ""
	}
	if matchIdx >= 0 {
		prev := existing[matchIdx]
		if peerCliFP == "" {
			if prevCli := tunnel.NormalizeFingerprint(prev.PeerClientFingerprint); len(prevCli) == 64 {
				peerCliFP = prevCli
			}
		}
		effOS := firstNonEmptyStr(pairedOS, tunnel.NormalizeHostOS(prev.HostOS))
		defaultFallbackName := "Windows 主机"
		switch effOS {
		case "darwin":
			defaultFallbackName = "Mac 主机"
		case "android":
			defaultFallbackName = "Android 设备"
		}
		name := strings.TrimSpace(prev.Name)
		if name == "" || name == "Windows 主机" || name == "Mac 主机" || name == "Android 设备" {
			name = strings.TrimSpace(paired.HostName)
		}
		if name == "" {
			name = defaultFallbackName
		}
		transport := prev.TransportMode
		if transport == "" || transport == TransportDirectTCP {
			transport = TransportP2PFirst
		}
		preservedDirectHost := prev.Host
		if isHostMirroringTunnelServer(preservedDirectHost, mergedSrv, srvPort) ||
			isHostMirroringTunnelServer(preservedDirectHost, prev.TunnelServer, prev.TunnelPort) {
			preservedDirectHost = ""
		}
		peerPairedAtMs := prev.PeerPairedAtMs
		if paired.PairedAtMs > 0 {
			peerPairedAtMs = paired.PairedAtMs
		}
		next := normalizeRemoteProfile(RemoteHostProfile{
			ID:                  prev.ID,
			Name:                name,
			Host:                preservedDirectHost,
			Port:                rdpPort,
			StreamPort:          streamPort,
			HostOS:              effOS,
			HostHeadless:        paired.Headless || prev.HostHeadless,
			Username:            prev.Username,
			Password:            prev.Password,
			Domain:              prev.Domain,
			SessionProtocol:     prev.SessionProtocol,
			TransportMode:       transport,
			AutoSwitchRelay:     prev.AutoSwitchRelay,
			AggressivePunch:          prev.AggressivePunch,
			IdlePrewarmMode:          prev.IdlePrewarmMode,
			PunchStrength:            prev.PunchStrength,
			PunchStrengthUpdatedAtMs: prev.PunchStrengthUpdatedAtMs,
			TunnelServer:        mergedSrv,
			RelayServers:        append([]tunnel.RelayServerEntry(nil), pairedRelays...),
			TunnelPort:          srvPort,
			TunnelRoom:          paired.Room,
			TunnelToken:         paired.Token,
			TunnelServerToken:     paired.ServerToken,
			PeerCertFingerprint:   hostFP,
			PeerClientFingerprint: peerCliFP,
			PeerPairedAtMs:        peerPairedAtMs,
			WallpaperHash:         firstNonEmptyStr(strings.TrimSpace(paired.WallpaperHash), prev.WallpaperHash),
			HostScreenWidth:       func() int { if paired.ScreenWidth > 0 { return paired.ScreenWidth }; return prev.HostScreenWidth }(),
			HostScreenHeight:      func() int { if paired.ScreenHeight > 0 { return paired.ScreenHeight }; return prev.HostScreenHeight }(),
			HostVideoEncoders:     func() *tunnel.VideoEncoderCapabilities { if paired.VideoEncoders != nil && paired.VideoEncoders.Detected { return paired.VideoEncoders }; return prev.HostVideoEncoders }(),
			AndroidResolutionMode: prev.AndroidResolutionMode,
			LinuxScaleMode:        prev.LinuxScaleMode,
			Fullscreen:            prev.Fullscreen,
			Width:               prev.Width,
			Height:              prev.Height,
			ScalePercent:        prev.ScalePercent,
			RedirectAudio:       prev.RedirectAudio,
			AudioVolume:           prev.AudioVolume,
			MicrophoneCodec:       prev.MicrophoneCodec,
			ShowMicFloatingButton: prev.ShowMicFloatingButton,
			MuteWhenUnfocused:     prev.MuteWhenUnfocused,
			RedirectClipboard:   prev.RedirectClipboard,
			DynamicResolution:   prev.DynamicResolution,
			InterceptSystemKeys: prev.InterceptSystemKeys,
			StreamFps:           prev.StreamFps,
			TargetBitrateMbps:   prev.TargetBitrateMbps,
			PreferHevc:          prev.PreferHevc,
			VideoEncoder:        prev.VideoEncoder,
			UseVirtualDisplay:   prev.UseVirtualDisplay,
			PrivacyScreen:       prev.PrivacyScreen,
			AutoUnlockWindows:   prev.AutoUnlockWindows,
			UnlockPassword:      prev.UnlockPassword,
			TerminalUsername:    prev.TerminalUsername,
			TerminalPassword:    prev.TerminalPassword,
			TerminalDomain:           prev.TerminalDomain,
			LockOnDisconnect:         prev.LockOnDisconnect,
			RequireAuthBeforeConnect: prev.RequireAuthBeforeConnect,
			BlockHostInput:           prev.BlockHostInput,
			AndroidKeepUnlocked: effOS == "android" && prev.AndroidKeepUnlocked,
			AndroidDimScreen:    effOS == "android" && prev.AndroidDimScreen,
			AndroidBottomNav:    effOS == "android" && prev.AndroidBottomNav,
			OverlayHintIPs:      mergeOverlayHintIPLists(paired.OverlayIPs, prev.OverlayHintIPs),
			PortForwards:        append([]tunnel.PortForwardRule(nil), prev.PortForwards...),
			UpdatedAtMs:         nowMs,
		})
		next.RedirectMicrophone = prev.redirectRDPMicrophone() && next.SessionProtocol == SessionProtocolRDP &&
			len(hostFP) == 64 && prev.sameRDPMicrophoneTarget(next)
		out := append([]RemoteHostProfile(nil), existing...)
		out[matchIdx] = next
		return out, next
	}

	hostName := strings.TrimSpace(paired.HostName)
	if hostName == "" {
		hostName = paired.Room
	}
	if hostName == "" {
		switch pairedOS {
		case "darwin":
			hostName = "Mac 主机"
		case "linux":
			hostName = "Linux 主机"
		case "android":
			hostName = "Android 设备"
		default:
			hostName = "Windows 主机"
		}
	}
	initProto := SessionProtocolRDP
	if pairedOS == "darwin" || pairedOS == "linux" || pairedOS == "android" || runtime.GOOS == "darwin" || runtime.GOOS == "linux" {
		initProto = SessionProtocolDirectStream
	}
	isAndroidHost := pairedOS == "android"
	created := normalizeRemoteProfile(RemoteHostProfile{
		ID:                  newRandomProfileID(),
		Name:                hostName,
		Host:                "",
		Port:                rdpPort,
		StreamPort:          streamPort,
		HostOS:              pairedOS,
		HostHeadless:        paired.Headless,
		SessionProtocol:     initProto,
		TransportMode:       TransportP2PFirst,
		AutoSwitchRelay:     true,
		AggressivePunch:     true,
		IdlePrewarmMode:     tunnel.IdlePrewarmLan,
		PunchStrength:       tunnel.PunchStrengthAuto,
		TunnelServer:        mergedSrv,
		RelayServers:        append([]tunnel.RelayServerEntry(nil), pairedRelays...),
		TunnelPort:          srvPort,
		TunnelRoom:          paired.Room,
		TunnelToken:         paired.Token,
		TunnelServerToken:     paired.ServerToken,
		PeerCertFingerprint:   hostFP,
		PeerClientFingerprint: peerCliFP,
		PeerPairedAtMs:        func() int64 { if paired.PairedAtMs > 0 { return paired.PairedAtMs }; return 0 }(),
		WallpaperHash:         strings.TrimSpace(paired.WallpaperHash),
		HostScreenWidth:       max(0, paired.ScreenWidth),
		HostScreenHeight:      max(0, paired.ScreenHeight),
		HostVideoEncoders:     paired.VideoEncoders,
		AndroidResolutionMode: func() string { if isAndroidHost { return AndroidResModeAuto }; return "" }(),
		LinuxScaleMode:        func() string { if pairedOS == "linux" { return LinuxScaleModeProportional }; return "" }(),
		Fullscreen:            !isAndroidHost,
		Width:               0,
		Height:              0,
		ScalePercent:        0,
		RedirectAudio:       true,
		AudioVolume:         100,
		MicrophoneCodec:     "pcm",
		RedirectClipboard:   true,
		DynamicResolution:   !isAndroidHost,
		InterceptSystemKeys: true,
		StreamFps:           60,
		TargetBitrateMbps:   0,
		PreferHevc:          true,
		UseVirtualDisplay:   !isAndroidHost,
		PrivacyScreen:       false,
		AutoUnlockWindows:   !isAndroidHost,
		LockOnDisconnect:    false,
		OverlayHintIPs:      tunnel.NormalizeOverlayHintIPs(paired.OverlayIPs, 0),
		UpdatedAtMs:         nowMs,
	})
	out := append(append([]RemoteHostProfile(nil), existing...), created)
	return out, created
}

func isDirWritableForClient(dir string) bool {
	if strings.TrimSpace(dir) == "" {
		return false
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false
	}
	probe, err := os.CreateTemp(dir, ".ldq-write-test-*")
	if err != nil {
		return false
	}
	name := probe.Name()
	_ = probe.Close()
	_ = os.Remove(name)
	return true
}

func (a *App) resolveClientStateDir() string {
	if strings.TrimSpace(a.stateDirOverride) != "" {
		return strings.TrimSpace(a.stateDirOverride)
	}
	userDir := tunnel.DefaultStateDir()
	stateDir, _ := a.resolveServiceMeta()
	if stateDir != "" {
		if progData := strings.TrimSpace(os.Getenv("ProgramData")); progData != "" {
			cleanProg := strings.ToLower(filepath.Clean(progData))
			cleanState := strings.ToLower(filepath.Clean(stateDir))
			if cleanState == cleanProg || strings.HasPrefix(cleanState, cleanProg+string(filepath.Separator)) {
				return userDir
			}
		}
		if isDirWritableForClient(stateDir) {
			return stateDir
		}
	}
	return userDir
}

func (a *App) loadClientIdentityCached(stateDir string) (fp, shortFP string) {
	idPath := filepath.Join(stateDir, "client_identity.json")
	if st, statErr := os.Stat(idPath); statErr == nil {
		a.clientIDMu.Lock()
		c := a.clientIDCache
		a.clientIDMu.Unlock()
		if c.path == idPath && c.modTimeNano == st.ModTime().UnixNano() && c.size == st.Size() && c.fp != "" {
			return c.fp, c.shortFP
		}
	}
	id, err := tunnel.LoadOrCreateIdentity(idPath, "ldq-rdp-client")
	if err != nil {
		return "", ""
	}
	fp = id.Fingerprint
	shortFP = tunnel.ShortFingerprint(fp)
	if st, err2 := os.Stat(idPath); err2 == nil {
		a.clientIDMu.Lock()
		a.clientIDCache = clientIDCacheEntry{
			path:        idPath,
			modTimeNano: st.ModTime().UnixNano(),
			size:        st.Size(),
			fp:          fp,
			shortFP:     shortFP,
		}
		a.clientIDMu.Unlock()
	}
	return fp, shortFP
}

func (a *App) clientProfilesFilePath() string {
	return filepath.Join(a.resolveClientStateDir(), clientProfilesFileName)
}

func loadRemoteProfilesFromPath(path string) ([]RemoteHostProfile, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return []RemoteHostProfile{}, nil
		}
		return nil, err
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return []RemoteHostProfile{}, nil
	}
	var items []RemoteHostProfile
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, err
	}
	out := make([]RemoteHostProfile, 0, len(items))
	needsMigration := false
	for _, it := range items {
		norm := normalizeRemoteProfile(it)
		secretFields := []*string{
			&norm.Password,
			&norm.UnlockPassword,
			&norm.TerminalPassword,
			&norm.TunnelToken,
			&norm.TunnelServerToken,
		}
		for i := range norm.RelayServers {
			secretFields = append(secretFields, &norm.RelayServers[i].Token)
		}
		for _, sp := range secretFields {
			plain, wasPlain, decErr := unprotectProfileSecret(*sp)
			if decErr != nil {
				return nil, fmt.Errorf("解密设备配置凭据失败: %w", decErr)
			}
			if wasPlain && plain != "" {
				needsMigration = true
			}
			*sp = plain
		}
		out = append(out, norm)
	}
	if needsMigration {
		_ = saveRemoteProfilesAtomic(path, out)
	}
	return out, nil
}

func saveRemoteProfilesAtomic(path string, profiles []RemoteHostProfile) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	diskItems := make([]RemoteHostProfile, 0, len(profiles))
	for _, p := range profiles {
		norm := normalizeRemoteProfile(p)
		secretFields := []*string{
			&norm.Password,
			&norm.UnlockPassword,
			&norm.TerminalPassword,
			&norm.TunnelToken,
			&norm.TunnelServerToken,
		}
		for i := range norm.RelayServers {
			secretFields = append(secretFields, &norm.RelayServers[i].Token)
		}
		for _, sp := range secretFields {
			enc, err := protectProfileSecret(*sp)
			if err != nil {
				return fmt.Errorf("加密设备配置凭据失败: %w", err)
			}
			*sp = enc
		}
		diskItems = append(diskItems, norm)
	}
	data, err := json.MarshalIndent(diskItems, "", "  ")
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

func (a *App) GetRemoteClientSnapshot() (RemoteClientSnapshot, error) {
	stateDir := a.resolveClientStateDir()
	_, suggestedSrv := a.resolveServiceMeta()
	profilesPath := filepath.Join(stateDir, clientProfilesFileName)

	poolSt, _ := a.ensureRelayPoolBootstrapped(nil, false)

	a.clientMu.Lock()
	profiles, loadErr := loadRemoteProfilesFromPath(profilesPath)
	sessionViews := a.buildSessionViewsLocked()
	sessionView := a.buildSessionViewLocked()
	var standalonePeer *tunnel.FilePeerSummary
	if _, sp, ok := a.standaloneFilePeerLocked(); ok {
		spCopy := sp
		standalonePeer = &spCopy
	}
	standalonePortForwards := a.buildStandalonePortForwardViewsLocked()
	a.clientMu.Unlock()

	if loadErr != nil {
		return RemoteClientSnapshot{}, loadErr
	}

	localFP, shortFP := a.loadClientIdentityCached(stateDir)
	statuses := a.snapshotHostStatuses(profiles, sessionViews, localFP)
	wallpapers := a.loadHostWallpapersLocked(stateDir, profiles)

	poolEntries := poolSt.Entries
	if poolEntries == nil {
		poolEntries = []RelayPoolEntry{}
	}
	return RemoteClientSnapshot{
		LocalDeviceName:        tunnel.DefaultHostDisplayName(),
		LocalFingerprint:       localFP,
		LocalShortFP:           shortFP,
		ProfilesPath:           profilesPath,
		SuggestedServer:        suggestedSrv,
		RelayPool:              poolEntries,
		DefaultPairRelayIDs:    poolSt.DefaultPairIDs,
		Profiles:               profiles,
		Session:                sessionView,
		Sessions:               sessionViews,
		StandaloneFilePeer:     standalonePeer,
		StandalonePortForwards: standalonePortForwards,
		StandaloneMounts:       a.buildDesktopMountStatuses(),
		LocalOS:                runtime.GOOS,
		OpenTerminalProfileIDs: a.listOpenTerminalProfileIDs(),
		HostStatuses:           statuses,
		Wallpapers:             wallpapers,
	}, nil
}

func (a *App) SaveRemoteProfile(raw RemoteHostProfile) (RemoteClientSnapshot, error) {
	if len(raw.RelayPoolIDs) > 0 {
		a.relayPoolMu.Lock()
		st, _, poolErr := loadRelayPoolStateFromPath(a.relayPoolFilePath())
		a.relayPoolMu.Unlock()
		if poolErr != nil {
			return RemoteClientSnapshot{}, poolErr
		}
		relays, validIDs := expandPoolIDsToRelayServers(st.Entries, raw.RelayPoolIDs)
		raw.RelayPoolIDs = validIDs
		raw.RelayServers = relays
		raw.TunnelServer = tunnel.RelayServerAddrsString(relays, raw.TunnelPort)
		raw.TunnelServerToken = uniformTokenFromRelayEntries(relays)
	}
	norm := normalizeRemoteProfile(raw)
	norm.UpdatedAtMs = time.Now().UnixMilli()
	if norm.TransportMode == TransportDirectTCP {
		if norm.SessionProtocol == SessionProtocolDirectStream {
			return RemoteClientSnapshot{}, errors.New("串流模式仅支持 P2P 直连或中继模式，不支持无隧道 IP 直连")
		}
		if norm.Host == "" {
			return RemoteClientSnapshot{}, errors.New("RDP 直连模式请填写被控设备 IP 或域名")
		}
	} else {
		if norm.TunnelServer == "" && len(norm.RelayServers) == 0 {
			return RemoteClientSnapshot{}, errors.New("隧道模式请至少勾选一个中转服务器（可在「设置」中添加）")
		}
		if norm.TunnelToken == "" {
			return RemoteClientSnapshot{}, errors.New("隧道模式请填写房间密钥，或使用配对自动同步密钥")
		}
	}

	stateDir := a.resolveClientStateDir()
	profilesPath := filepath.Join(stateDir, clientProfilesFileName)
	clearThumbForID := ""
	a.clientMu.Lock()
	profiles, err := loadRemoteProfilesFromPath(profilesPath)
	if err != nil {
		a.clientMu.Unlock()
		return RemoteClientSnapshot{}, err
	}
	replaced := false
	punchStrengthChanged := false
	for i, p := range profiles {
		if p.ID == norm.ID {
			if norm.PunchStrength != p.PunchStrength {
				punchStrengthChanged = true
				baseTs := p.PunchStrengthUpdatedAtMs
				if norm.PunchStrengthUpdatedAtMs > baseTs {
					baseTs = norm.PunchStrengthUpdatedAtMs
				}
				norm.PunchStrengthUpdatedAtMs = nextPunchStrengthTimestampMs(baseTs)
			} else if norm.PunchStrengthUpdatedAtMs < p.PunchStrengthUpdatedAtMs {
				norm.PunchStrengthUpdatedAtMs = p.PunchStrengthUpdatedAtMs
			}
			endpointChanged := !strings.EqualFold(p.TunnelRoom, norm.TunnelRoom) ||
				(p.PeerCertFingerprint != "" && norm.PeerCertFingerprint != "" &&
					!strings.EqualFold(p.PeerCertFingerprint, norm.PeerCertFingerprint))
			if !p.sameRDPMicrophoneTarget(norm) {
				norm.RedirectMicrophone = false
			}
			if endpointChanged {
				norm.WallpaperHash = ""
				clearThumbForID = p.ID
			} else {
				if norm.WallpaperHash == "" && p.WallpaperHash != "" {
					norm.WallpaperHash = p.WallpaperHash
				}
				if !raw.HostHeadless && p.HostHeadless {
					norm.HostHeadless = true
				}
			}
			// Preserve existing port forwarding rules when callers (e.g. legacy profile form) omit the field.
			if raw.PortForwards == nil && len(p.PortForwards) > 0 {
				norm.PortForwards = append([]tunnel.PortForwardRule(nil), p.PortForwards...)
			}
			// Preserve saved terminal credentials when edited from the general profile modal.
			if strings.TrimSpace(raw.TerminalUsername) == "" && strings.TrimSpace(p.TerminalUsername) != "" {
				norm.TerminalUsername = p.TerminalUsername
			}
			if raw.TerminalPassword == "" && p.TerminalPassword != "" {
				norm.TerminalPassword = p.TerminalPassword
			}
			if strings.TrimSpace(raw.TerminalDomain) == "" && strings.TrimSpace(p.TerminalDomain) != "" {
				norm.TerminalDomain = p.TerminalDomain
			}
			// Preserve per-display selection and overrides when the profile editor omits them.
			if raw.DisplayOverrides == nil && len(p.DisplayOverrides) > 0 {
				norm.DisplayOverrides = cloneDisplayOverrides(p.DisplayOverrides)
			}
			if strings.TrimSpace(raw.SelectedDisplayID) == "" && p.SelectedDisplayID != "" {
				norm.SelectedDisplayID = p.SelectedDisplayID
			}
			if raw.HostVideoEncoders == nil && p.HostVideoEncoders != nil {
				norm.HostVideoEncoders = cloneVideoEncoderCapsPtr(p.HostVideoEncoders)
			}
			// Always preserve requireAuthBeforeConnect; toggling it must go through SetProfileRequireAuthBeforeConnect.
			norm.RequireAuthBeforeConnect = p.RequireAuthBeforeConnect
			if (!p.UseVirtualDisplay && norm.UseVirtualDisplay) || (norm.UseVirtualDisplay && norm.PrivacyScreen) {
				norm.SelectedDisplayID = "vdd"
			} else if p.UseVirtualDisplay && !norm.UseVirtualDisplay && norm.SelectedDisplayID == "vdd" {
				norm.SelectedDisplayID = ""
			}
			profiles[i] = norm
			replaced = true
			break
		}
	}
	if !replaced {
		norm.RequireAuthBeforeConnect = false
		if norm.PunchStrengthUpdatedAtMs == 0 && norm.PunchStrength != tunnel.PunchStrengthAuto && norm.PunchStrength != tunnel.PunchStrengthNone {
			norm.PunchStrengthUpdatedAtMs = time.Now().UnixMilli()
			punchStrengthChanged = true
		}
		profiles = append(profiles, norm)
	}
	if err := saveRemoteProfilesAtomic(profilesPath, profiles); err != nil {
		a.clientMu.Unlock()
		return RemoteClientSnapshot{}, err
	}
	var liveBridge *viewerSessionBridge
	var liveHub *tunnel.PortForwardHub
	var liveActive *activeClientSession
	var liveSess *tunnel.ClientSession
	var dropStandby bool
	if s := a.activeClients[norm.ID]; s != nil && !s.closed {
		s.profile = norm
		liveBridge = s.viewerBridge
		liveHub = s.fwdHub
		liveActive = s
		liveSess = s.sess
	}
	if a.standaloneFile != nil && !a.standaloneFile.closed && a.standaloneFile.profile.ID == norm.ID {
		a.standaloneFile.profile = norm
	}
	if qs := a.quickSendSessions[norm.ID]; qs != nil && !qs.closed {
		qs.profile = norm
	}
	if spf := a.standalonePortForwards[norm.ID]; spf != nil && !spf.closed {
		spf.profile = norm
		liveHub = spf.fwdHub
	}
	if slot := a.sharedTunnels[norm.ID]; slot != nil && !slot.closed {
		if slot.holders == 0 && (norm.TransportMode != TransportP2PFirst || !isTunnelProfileReusableMatch(slot.profile, norm)) {
			dropStandby = true
		} else {
			slot.profile = norm
			if liveSess == nil {
				liveSess = slot.sess
			}
		}
	}
	a.clientMu.Unlock()

	if dropStandby {
		a.CloseSharedTunnelForProfile(norm.ID)
	}
	a.resetPrewarmBackoff(norm.ID)

	if clearThumbForID != "" {
		a.deleteHostWallpaperThumbnail(stateDir, clearThumbForID)
	}

	if liveSess != nil {
		liveSess.SetAutoSwitchRelay(norm.AutoSwitchRelay)
		liveSess.SetMeteredNetwork(a.IsEffectiveMeteredNetwork())
		if norm.TransportMode == TransportP2PFirst {
			liveSess.SetPunchStrengthWithTimestamp(norm.PunchStrength, norm.PunchStrengthUpdatedAtMs)
			if punchStrengthChanged {
				go liveSess.SyncPunchStrengthToPeer()
			}
		} else {
			liveSess.SetAggressivePunch(false)
		}
	}
	if punchStrengthChanged && (strings.TrimSpace(norm.PeerClientFingerprint) != "" || strings.TrimSpace(norm.PeerCertFingerprint) != "") {
		a.updateLocalHostPeerPunchStrength(stateDir, norm.PeerClientFingerprint, norm.PeerCertFingerprint, norm.PunchStrength, norm.PunchStrengthUpdatedAtMs)
	}
	if punchStrengthChanged && norm.TransportMode != TransportDirectTCP {
		a.syncPunchStrengthViaSignalingAsync(norm, stateDir)
	}
	if liveHub != nil && raw.PortForwards != nil {
		_ = liveHub.SetRules(norm.PortForwards)
	}
	if liveBridge != nil {
		liveBridge.SendSetIntercept(norm.InterceptSystemKeys)
		if norm.SessionProtocol == SessionProtocolDirectStream {
			liveBridge.SendStreamConfig(norm)
		}
		if liveActive != nil && liveHub != nil && raw.PortForwards != nil {
			liveBridge.SendStats(a.buildSessionViewSnapshot(liveActive))
		}
	}

	return a.GetRemoteClientSnapshot()
}

func (a *App) applyPassiveUnpair(matchFn func(RemoteHostProfile) bool, unpairedAtMs int64) []RemoteHostProfile {
	if matchFn == nil {
		return nil
	}
	stateDir := a.resolveClientStateDir()
	profilesPath := filepath.Join(stateDir, clientProfilesFileName)

	var toClose []*activeClientSession
	var toCloseFile *standaloneFileSession
	var toCloseQuick []*quickSendFileSession
	var toCloseForwards []*standalonePortForwardSession
	var removed []RemoteHostProfile

	a.clientMu.Lock()
	profiles, err := loadRemoteProfilesFromPath(profilesPath)
	if err != nil {
		a.clientMu.Unlock()
		return nil
	}
	kept := make([]RemoteHostProfile, 0, len(profiles))
	for _, p := range profiles {
		matched := matchFn(p)
		if matched && unpairedAtMs > 0 && p.PeerPairedAtMs > 0 && unpairedAtMs <= p.PeerPairedAtMs {
			matched = false
		}
		if !matched {
			kept = append(kept, p)
			continue
		}
		removed = append(removed, p)
		if s := a.activeClients[p.ID]; s != nil {
			toClose = append(toClose, s)
			_ = a.detachActiveSessionLocked(s)
		}
		if a.standaloneFile != nil && a.standaloneFile.profile.ID == p.ID {
			toCloseFile = a.standaloneFile
			a.standaloneFile = nil
		}
		if qs := a.detachQuickSendSessionLocked(p.ID); qs != nil {
			toCloseQuick = append(toCloseQuick, qs)
		}
		if spf := a.detachStandalonePortForwardLocked(p.ID); spf != nil {
			toCloseForwards = append(toCloseForwards, spf)
		}
	}
	if len(removed) > 0 {
		_ = saveRemoteProfilesAtomic(profilesPath, kept)
	}
	a.clientMu.Unlock()

	for _, s := range toClose {
		a.teardownClientSession(s, true)
	}
	if toCloseFile != nil {
		a.teardownStandaloneFileSession(toCloseFile)
	}
	for _, qs := range toCloseQuick {
		a.teardownQuickSendSession(qs)
	}
	for _, spf := range toCloseForwards {
		a.teardownStandalonePortForwardSession(spf)
	}
	for _, rp := range removed {
		a.stopAndRemoveDesktopMountsForProfile(rp.ID)
		a.CloseSharedTunnelForProfile(rp.ID)
	}
	if len(removed) > 0 {
		localFP, _ := a.loadClientIdentityCached(stateDir)
		a.hostStateMu.Lock()
		a.ensureHostStatusesLoadedLocked(stateDir, localFP)
		for _, rp := range removed {
			delete(a.hostStatuses, rp.ID)
			delete(a.wallpaperCache, rp.ID)
		}
		persistStatuses := cloneHostStatusesMap(a.hostStatuses)
		a.hostStateMu.Unlock()
		_ = saveHostStatusesCacheAtomic(hostStatusesCacheFilePath(stateDir), persistStatuses, localFP)
		for _, rp := range removed {
			a.deleteHostWallpaperThumbnail(stateDir, rp.ID)
		}
		if snap, sErr := a.GetRemoteClientSnapshot(); sErr == nil && a.ctx != nil {
			wailsruntime.EventsEmit(a.ctx, "ldq:remote-hosts-updated", snap)
		}
	}
	return removed
}

func (a *App) resolveAuthorizedClientMatchForProfile(p RemoteHostProfile) (clientFP string, pairedAtMs int64) {
	normCli := tunnel.NormalizeFingerprint(p.PeerClientFingerprint)
	normHost := tunnel.NormalizeFingerprint(p.PeerCertFingerprint)

	var clients []tunnel.AuthorizedClientInfo
	if strings.TrimSpace(a.stateDirOverride) != "" {
		if strings.TrimSpace(a.pipeName) != "" {
			pipeCtx, cancel := context.WithTimeout(context.Background(), 350*time.Millisecond)
			reply, err := a.callStatusPipe(pipeCtx, 1)
			cancel()
			if err == nil && reply.OK && reply.Status != nil {
				clients = reply.Status.AuthorizedClients
			}
		}
		if len(clients) == 0 {
			clients = tunnel.BuildAuthorizedClientList(tunnel.ServiceConfig{StateDir: a.stateDirOverride})
		}
	} else {
		pipeCtx, cancel := context.WithTimeout(context.Background(), 350*time.Millisecond)
		reply, err := a.callStatusPipe(pipeCtx, 1)
		cancel()
		if err == nil && reply.OK && reply.Status != nil {
			clients = reply.Status.AuthorizedClients
		} else {
			svcInfo, _ := tunnel.QueryServiceStatus()
			cfg := tunnel.ResolveInstalledServiceConfig(svcInfo)
			clients = tunnel.BuildAuthorizedClientList(cfg)
		}
	}
	if len(normCli) == 64 {
		for _, c := range clients {
			if tunnel.NormalizeFingerprint(c.Fingerprint) == normCli {
				return normCli, c.PairedAtMs
			}
		}
		return normCli, 0
	}
	if len(normHost) == 64 {
		for _, c := range clients {
			if tunnel.NormalizeFingerprint(c.PeerHostFingerprint) == normHost {
				return tunnel.NormalizeFingerprint(c.Fingerprint), c.PairedAtMs
			}
		}
	}
	return "", 0
}

func (a *App) unpinLocalHostClientBestEffort(fp string, passive bool) {
	norm := tunnel.NormalizeFingerprint(fp)
	if len(norm) != 64 {
		return
	}
	req := tunnel.PipeRequest{
		Action:        tunnel.PipeActionUnpinClient,
		Fingerprint:   norm,
		SkipTombstone: passive,
	}
	if strings.TrimSpace(a.stateDirOverride) != "" {
		if strings.TrimSpace(a.pipeName) != "" {
			ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
			_, _ = tunnel.CallControlPipe(ctx, a.pipeName, req)
			cancel()
		}
		if isDirWritableForClient(a.stateDirOverride) {
			store := tunnel.NewTrustedClientStore(tunnel.AuthorizedClientsFilePath(a.stateDirOverride), nil)
			_ = store.UnpinWithOptions(norm, !passive)
		}
		return
	}

	if passive {
		if strings.TrimSpace(a.pipeName) != "" {
			ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
			resp, err := tunnel.CallControlPipe(ctx, a.pipeName, req)
			cancel()
			if err == nil && resp.OK {
				return
			}
		}
		svcInfo, _ := tunnel.QueryServiceStatus()
		cfg := tunnel.ResolveInstalledServiceConfig(svcInfo)
		if isDirWritableForClient(cfg.StateDir) {
			store := tunnel.NewTrustedClientStore(tunnel.AuthorizedClientsFilePath(cfg.StateDir), cfg.AllowClients)
			_ = store.UnpinPassive(norm)
		}
		return
	}

	if strings.TrimSpace(a.pipeName) != "" {
		resp, pipeErr := a.execAdminPipeActionWithTimeout(req, 4*time.Second)
		if pipeErr == nil && resp.OK {
			return
		}
		if tunnel.IsAccessDeniedError(pipeErr) {
			return
		}
	}
	svcInfo, _ := tunnel.QueryServiceStatus()
	cfg := tunnel.ResolveInstalledServiceConfig(svcInfo)
	if isDirWritableForClient(cfg.StateDir) {
		store := tunnel.NewTrustedClientStore(tunnel.AuthorizedClientsFilePath(cfg.StateDir), cfg.AllowClients)
		_ = store.Unpin(norm)
	}
}

func (a *App) DeleteRemoteProfile(id string) (RemoteClientSnapshot, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return RemoteClientSnapshot{}, errors.New("无效的设备 ID")
	}

	var toClose *activeClientSession
	var toCloseFile *standaloneFileSession
	var toCloseQuick *quickSendFileSession
	var toCloseForward *standalonePortForwardSession
	var deletedTarget *RemoteHostProfile
	stateDir := a.resolveClientStateDir()
	profilesPath := filepath.Join(stateDir, clientProfilesFileName)
	a.clientMu.Lock()
	if s := a.activeClients[id]; s != nil {
		toClose = s
		_ = a.detachActiveSessionLocked(s)
	}
	if a.standaloneFile != nil && a.standaloneFile.profile.ID == id {
		toCloseFile = a.standaloneFile
		a.standaloneFile = nil
	}
	toCloseQuick = a.detachQuickSendSessionLocked(id)
	toCloseForward = a.detachStandalonePortForwardLocked(id)
	profiles, err := loadRemoteProfilesFromPath(profilesPath)
	if err != nil {
		a.clientMu.Unlock()
		if toClose != nil {
			a.teardownClientSession(toClose, true)
		}
		if toCloseFile != nil {
			a.teardownStandaloneFileSession(toCloseFile)
		}
		if toCloseQuick != nil {
			a.teardownQuickSendSession(toCloseQuick)
		}
		if toCloseForward != nil {
			a.teardownStandalonePortForwardSession(toCloseForward)
		}
		return RemoteClientSnapshot{}, err
	}
	filtered := make([]RemoteHostProfile, 0, len(profiles))
	for _, p := range profiles {
		if p.ID == id {
			cp := p
			deletedTarget = &cp
			continue
		}
		filtered = append(filtered, p)
	}
	if err := saveRemoteProfilesAtomic(profilesPath, filtered); err != nil {
		a.clientMu.Unlock()
		if toClose != nil {
			a.teardownClientSession(toClose, true)
		}
		if toCloseFile != nil {
			a.teardownStandaloneFileSession(toCloseFile)
		}
		if toCloseQuick != nil {
			a.teardownQuickSendSession(toCloseQuick)
		}
		if toCloseForward != nil {
			a.teardownStandalonePortForwardSession(toCloseForward)
		}
		return RemoteClientSnapshot{}, err
	}
	a.clientMu.Unlock()
	a.removePersistedStandalonePortForwardID(id)
	if toCloseFile != nil {
		a.teardownStandaloneFileSession(toCloseFile)
	}
	if toCloseQuick != nil {
		a.teardownQuickSendSession(toCloseQuick)
	}
	if toCloseForward != nil {
		a.teardownStandalonePortForwardSession(toCloseForward)
	}

	a.deleteHostWallpaperThumbnail(stateDir, id)
	if toClose != nil {
		a.teardownClientSession(toClose, true)
	}
	a.CloseSharedTunnelForProfile(id)
	if deletedTarget != nil {
		matchedClientFP, matchedPairedAtMs := a.resolveAuthorizedClientMatchForProfile(*deletedTarget)
		unpairedAtMs := time.Now().UnixMilli()
		if matchedPairedAtMs >= unpairedAtMs {
			unpairedAtMs = matchedPairedAtMs + 1
		}
		if strings.ToUpper(strings.TrimSpace(deletedTarget.TransportMode)) != TransportDirectTCP &&
			len(tunnel.NormalizeFingerprint(deletedTarget.PeerCertFingerprint)) == 64 &&
			strings.TrimSpace(deletedTarget.TunnelToken) != "" {
			localHostFP := a.localHostFingerprintBestEffort(stateDir)
			localDevName := tunnel.DefaultHostDisplayName()
			unpairFn := a.unpairRemotePeerFn
			if unpairFn == nil {
				unpairFn = tunnel.UnpairRemotePeer
			}
			req := tunnel.UnpairRemotePeerRequest{
				ServerAddr:           tunnel.MergeJNIServerAddr(deletedTarget.TunnelServer, deletedTarget.TunnelPort),
				RelayServers:         append([]tunnel.RelayServerEntry(nil), deletedTarget.RelayServers...),
				Room:                 deletedTarget.TunnelRoom,
				Token:                deletedTarget.TunnelToken,
				ServerToken:          deletedTarget.TunnelServerToken,
				PeerFingerprint:      deletedTarget.PeerCertFingerprint,
				IdentityDir:          stateDir,
				LocalHostFingerprint: localHostFP,
				DeviceName:           localDevName,
				UnpairedAtMs:         unpairedAtMs,
			}
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 2200*time.Millisecond)
				defer cancel()
				_, _ = unpairFn(ctx, req)
			}()
		}
		if matchedClientFP != "" {
			a.unpinLocalHostClientBestEffort(matchedClientFP, false)
		}
	}
	return a.GetRemoteClientSnapshot()
}

func (a *App) PairRemoteHost(req PairRemoteHostRequest) (PairRemoteHostResponse, error) {
	pin := tunnel.NormalizePinCode(req.PinCode)
	qr := strings.TrimSpace(req.QRURI)
	if qr == "" && !tunnel.IsValidPinCode(pin) {
		return PairRemoteHostResponse{}, errors.New("请输入完整的配对码或粘贴 ldq://pair 二维码链接")
	}
	deviceName := tunnel.SanitizeDeviceName(req.DeviceName)
	if deviceName == "" {
		deviceName = tunnel.DefaultHostDisplayName()
	}

	srvPort := req.ServerPort
	if srvPort <= 0 || srvPort > 65535 {
		srvPort = 34880
	}
	var pairRelays []tunnel.RelayServerEntry
	srvAddr := ""
	if qr == "" && len(req.RelayPoolIDs) > 0 {
		poolPath := a.relayPoolFilePath()
		a.relayPoolMu.Lock()
		st, _, poolErr := loadRelayPoolStateFromPath(poolPath)
		if poolErr == nil {
			relays, validIDs := expandPoolIDsToRelayServers(st.Entries, req.RelayPoolIDs)
			pairRelays = tunnel.NormalizeRelayServerEntries(relays, srvPort)
			srvAddr = tunnel.RelayServerAddrsString(pairRelays, srvPort)
			if !stringSlicesEqual(st.DefaultPairIDs, validIDs) {
				st.DefaultPairIDs = validIDs
				st.BootstrappedFromV1 = true
				_ = saveRelayPoolStateAtomic(poolPath, st)
			}
		}
		a.relayPoolMu.Unlock()
	}
	if strings.TrimSpace(req.ServerAddr) != "" {
		mergedOverride := tunnel.MergeJNIServerAddr(req.ServerAddr, srvPort)
		if srvAddr == "" {
			srvAddr = mergedOverride
		} else if mergedOverride != "" {
			srvAddr = tunnel.MergeServerAddrStrings(srvAddr, strings.Split(mergedOverride, ","), srvPort)
		}
		if qr == "" && mergedOverride != "" {
			pairRelays = tunnel.MergeDiscoveredRelayEntries(pairRelays, strings.Split(mergedOverride, ","), "", srvPort)
		}
	}

	timeout := time.Duration(req.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 18 * time.Second
	}

	stateDir := a.resolveClientStateDir()
	localFP, _ := a.loadClientIdentityCached(stateDir)
	res, pairedViaPipe, err := a.pairOutboundViaPipeOrDirect(stateDir, localFP, tunnel.PairHostRequest{
		IdentityDir:             stateDir,
		DeviceName:              deviceName,
		DeviceType:              "pc",
		QRURI:                   qr,
		PinCode:                 pin,
		ServerAddr:              srvAddr,
		RelayServers:            pairRelays,
		AllowPeerControlMe:      req.AllowPeerControlMe,
		PeerHintIPs:             splitManualHintIPs(req.PeerHintIP),
		DisableOverlayDiscovery: !tunnel.IsOverlayDiscoveryEnabled(),
		Timeout:                 timeout,
	})
	if err != nil {
		return PairRemoteHostResponse{}, err
	}

	// Guard against accidentally pairing this PC to itself and causing a recursive loop.
	if localHostFP := a.localHostFingerprintBestEffort(stateDir); localHostFP != "" &&
		tunnel.NormalizeFingerprint(res.HostFingerprint) == tunnel.NormalizeFingerprint(localHostFP) {
		return PairRemoteHostResponse{}, errors.New("不能将本机配对为远控目标，请填写另一台被控设备的配对码或二维码")
	}

	pairedProfile, saveErr := a.persistPairedRemoteResult(stateDir, res)
	if saveErr != nil {
		return PairRemoteHostResponse{}, saveErr
	}
	if !pairedViaPipe {
		if bCliFP := tunnel.NormalizeFingerprint(res.HostClientFingerprint); len(bCliFP) == 64 {
			if hostDir := a.localHostStateDirForClientFallback(stateDir); hostDir != "" {
				store := tunnel.NewTrustedClientStore(tunnel.AuthorizedClientsFilePath(hostDir), nil)
				_ = store.PinOrUpdatePeer(bCliFP, pairedProfile.Name, "", res.HostFingerprint, req.AllowPeerControlMe)
			}
		}
	}

	snap, snapErr := a.GetRemoteClientSnapshot()
	if snapErr != nil {
		return PairRemoteHostResponse{}, snapErr
	}
	return PairRemoteHostResponse{
		Profile:  pairedProfile,
		Snapshot: snap,
	}, nil
}

func parseDesktopHostPort(raw string, defPort int) (string, int) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", defPort
	}
	if h, pStr, err := net.SplitHostPort(trimmed); err == nil {
		if p, pErr := strconv.Atoi(strings.TrimSpace(pStr)); pErr == nil && p > 0 && p <= 65535 {
			return strings.Trim(h, "[]"), p
		}
		return strings.Trim(h, "[]"), defPort
	}
	return strings.Trim(trimmed, "[]"), defPort
}

func (a *App) pairOutboundViaPipeOrDirect(stateDir, localClientFP string, pairReq tunnel.PairHostRequest) (*tunnel.PairHostResult, bool, error) {
	if strings.TrimSpace(a.stateDirOverride) == "" {
		svcInfo, _ := tunnel.QueryServiceStatus()
		svcRunning := strings.Contains(svcInfo.State, "Running") || strings.Contains(svcInfo.State, "运行中")
		if svcRunning {
			timeout := pairReq.Timeout + 6*time.Second
			if timeout < 25*time.Second {
				timeout = 25 * time.Second
			}
			pipeResp, pipeErr := a.execAdminPipeActionWithTimeout(tunnel.PipeRequest{
				Action:             tunnel.PipeActionPairOutbound,
				ClientFingerprint:  localClientFP,
				AllowPeerControlMe: pairReq.AllowPeerControlMe,
				PairRequest:        &pairReq,
			}, timeout)
			if pipeErr == nil {
				if !pipeResp.OK {
					if !strings.Contains(pipeResp.Error, "未知控制指令") &&
						!strings.Contains(pipeResp.Error, "暂不支持控制动作") {
						return nil, true, errors.New(pipeResp.Error)
					}
				} else if pipeResp.PairResult != nil {
					return pipeResp.PairResult, true, nil
				}
			}
			fallbackInit := a.buildLocalInitiatorHostFallback(stateDir)
			if fallbackInit == nil && pipeErr != nil {
				return nil, false, fmt.Errorf("通过后台服务完成双向配对失败（请在管理员授权弹窗中点击允许，或重启控制台为管理员身份后重试）: %w", pipeErr)
			}
			pairReq.InitiatorHost = fallbackInit
		}
	}
	if pairReq.InitiatorHost == nil {
		pairReq.InitiatorHost = a.buildLocalInitiatorHostFallback(stateDir)
	}
	res, err := tunnel.PairHost(context.Background(), pairReq)
	return res, false, err
}

func (a *App) localHostStateDirForClientFallback(clientStateDir string) string {
	pipeCtx, cancel := context.WithTimeout(context.Background(), 350*time.Millisecond)
	pipeReply, pipeErr := a.callStatusPipe(pipeCtx, 1)
	cancel()
	if pipeErr == nil && pipeReply.OK && pipeReply.Status != nil && strings.TrimSpace(pipeReply.Status.StateDir) != "" {
		return strings.TrimSpace(pipeReply.Status.StateDir)
	}
	return clientStateDir
}

func (a *App) buildLocalInitiatorHostFallback(clientStateDir string) *tunnel.PeerHostDescriptor {
	if strings.TrimSpace(a.stateDirOverride) != "" {
		return nil
	}
	pipeCtx, cancel := context.WithTimeout(context.Background(), 350*time.Millisecond)
	pipeReply, pipeErr := a.callStatusPipe(pipeCtx, 1)
	cancel()
	if pipeErr != nil || !pipeReply.OK || pipeReply.Status == nil {
		return nil
	}
	st := pipeReply.Status
	cfg := st.Config
	if strings.TrimSpace(cfg.Token) == "" && strings.TrimSpace(st.StateDir) != "" {
		if tok, err := tunnel.LoadOrCreateHostToken(tunnel.HostTokenFilePath(st.StateDir)); err == nil {
			cfg.Token = tok
		}
	}
	if strings.TrimSpace(cfg.Token) == "" || strings.TrimSpace(st.HostFingerprint) == "" {
		return nil
	}
	_, targetPort := parseDesktopHostPort(cfg.TargetAddr, 3389)
	_, streamPort := parseDesktopHostPort(cfg.StreamTargetAddr, DefaultDirectStreamPort)
	return tunnel.NormalizePeerHostDescriptor(&tunnel.PeerHostDescriptor{
		HostName:        firstNonEmptyStr(st.HostName, tunnel.DefaultHostDisplayName()),
		HostFingerprint: st.HostFingerprint,
		HostOS:          runtime.GOOS,
		ServerAddr:      cfg.ServerAddr,
		RelayServers:    append([]tunnel.RelayServerEntry(nil), cfg.RelayServers...),
		Room:            cfg.Room,
		Token:           cfg.Token,
		ServerToken:     cfg.ServerToken,
		TargetPort:      targetPort,
		StreamPort:      streamPort,
		PairedAtMs:      time.Now().UnixMilli(),
	})
}

func (a *App) persistPairedRemoteResult(stateDir string, res *tunnel.PairHostResult) (RemoteHostProfile, error) {
	if res == nil {
		return RemoteHostProfile{}, errors.New("配对结果为空")
	}
	profilesPath := filepath.Join(stateDir, clientProfilesFileName)
	poolPath := a.relayPoolFilePath()
	a.clientMu.Lock()
	existing, loadErr := loadRemoteProfilesFromPath(profilesPath)
	if loadErr != nil {
		a.clientMu.Unlock()
		return RemoteHostProfile{}, loadErr
	}
	updated, pairedProfile := mergePairedRemoteProfile(existing, res)

	a.relayPoolMu.Lock()
	poolSt, _, poolErr := loadRelayPoolStateFromPath(poolPath)
	if poolErr == nil && len(pairedProfile.RelayServers) > 0 {
		matchedIDs, poolChanged := ensurePoolEntriesForRelaysLocked(&poolSt, pairedProfile.RelayServers, pairedProfile.Name)
		if len(matchedIDs) > 0 {
			pairedProfile.RelayPoolIDs = matchedIDs
			for i := range updated {
				if updated[i].ID == pairedProfile.ID {
					updated[i] = pairedProfile
					break
				}
			}
		}
		if poolChanged {
			_ = saveRelayPoolStateAtomic(poolPath, poolSt)
		}
	}
	a.relayPoolMu.Unlock()

	if err := saveRemoteProfilesAtomic(profilesPath, updated); err != nil {
		a.clientMu.Unlock()
		return RemoteHostProfile{}, err
	}
	a.clientMu.Unlock()

	if res.WallpaperBase64 != "" {
		a.savePairedWallpaperFromBase64(stateDir, pairedProfile.ID, res.WallpaperHash, res.WallpaperBase64)
	}
	return pairedProfile, nil
}

func (a *App) upsertProfileFromPairedPeerHost(peerHost *tunnel.PeerHostDescriptor, peerClientFP string, peerAllowControl bool) (RemoteHostProfile, bool) {
	norm := tunnel.NormalizePeerHostDescriptor(peerHost)
	if norm == nil {
		return RemoteHostProfile{}, false
	}
	stateDir := a.resolveClientStateDir()
	localFP, _ := a.loadClientIdentityCached(stateDir)
	if localHostFP := a.localHostFingerprintBestEffort(stateDir); localHostFP != "" &&
		tunnel.NormalizeFingerprint(norm.HostFingerprint) == tunnel.NormalizeFingerprint(localHostFP) {
		return RemoteHostProfile{}, false
	}
	srvPort := 34880
	var srvHost string
	if len(norm.RelayServers) > 0 {
		srvHost, srvPort = parseDesktopHostPort(norm.RelayServers[0].Addr, 34880)
	} else if len(norm.ServerAddrs) > 0 {
		srvHost, srvPort = parseDesktopHostPort(norm.ServerAddrs[0], 34880)
	} else if norm.ServerAddr != "" {
		srvHost, srvPort = parseDesktopHostPort(norm.ServerAddr, 34880)
	}
	paired := &tunnel.PairHostResult{
		HostName:              norm.HostName,
		HostFingerprint:       norm.HostFingerprint,
		HostClientFingerprint: tunnel.NormalizeFingerprint(peerClientFP),
		LocalFP:               localFP,
		ServerHost:            srvHost,
		ServerPort:            srvPort,
		ServerAddrs:           append([]string(nil), norm.ServerAddrs...),
		RelayServers:          append([]tunnel.RelayServerEntry(nil), norm.RelayServers...),
		Room:                  norm.Room,
		Token:                 norm.Token,
		ServerToken:           norm.ServerToken,
		TargetPort:            norm.TargetPort,
		StreamPort:            norm.StreamPort,
		WallpaperBase64:       norm.WallpaperBase64,
		WallpaperHash:         norm.WallpaperHash,
		HostOS:                norm.HostOS,
		Headless:              norm.Headless,
		ScreenWidth:           norm.ScreenWidth,
		ScreenHeight:          norm.ScreenHeight,
		PairedAtMs:            norm.PairedAtMs,
	}
	prof, err := a.persistPairedRemoteResult(stateDir, paired)
	if err != nil {
		return RemoteHostProfile{}, false
	}
	a.hostStateMu.Lock()
	if a.hostStatuses == nil {
		a.hostStatuses = make(map[string]RemoteHostLiveStatus)
	}
	cur := a.hostStatuses[prof.ID]
	cur.ProfileID = prof.ID
	cur.HostOS = tunnel.NormalizeHostOS(norm.HostOS)
	cur.Headless = norm.Headless
	cur.ScreenWidth = norm.ScreenWidth
	cur.ScreenHeight = norm.ScreenHeight
	cur.WallpaperHash = firstNonEmptyStr(norm.WallpaperHash, cur.WallpaperHash)
	cur.ControlDenied = !peerAllowControl
	cur.IdleAccessDenied = !peerAllowControl
	a.hostStatuses[prof.ID] = cur
	a.hostStateMu.Unlock()
	return prof, true
}

func (a *App) isProfileControlDenied(profileID string) bool {
	id := strings.TrimSpace(profileID)
	if id == "" {
		return false
	}
	a.hostStateMu.Lock()
	defer a.hostStateMu.Unlock()
	st, ok := a.hostStatuses[id]
	return ok && st.Online && st.ControlDenied
}

func (a *App) isProfileIdleAccessDenied(profileID string) bool {
	id := strings.TrimSpace(profileID)
	if id == "" {
		return false
	}
	a.hostStateMu.Lock()
	defer a.hostStateMu.Unlock()
	st, ok := a.hostStatuses[id]
	return ok && st.Online && (st.ControlDenied || st.IdleAccessDenied)
}

func (a *App) isProfileIdleTerminalAllowed(profileID string) bool {
	id := strings.TrimSpace(profileID)
	if id == "" {
		return false
	}
	a.hostStateMu.Lock()
	defer a.hostStateMu.Unlock()
	st, ok := a.hostStatuses[id]
	return ok && st.Online && !st.ControlDenied && st.IdleTerminalAllowed
}

func (a *App) localHostFingerprintBestEffort(stateDir string) string {
	if strings.TrimSpace(a.stateDirOverride) == "" {
		pipeCtx, cancel := context.WithTimeout(context.Background(), 350*time.Millisecond)
		pipeReply, pipeErr := a.callStatusPipe(pipeCtx, 1)
		cancel()
		if pipeErr == nil && pipeReply.OK && pipeReply.Status != nil && pipeReply.Status.HostFingerprint != "" {
			return pipeReply.Status.HostFingerprint
		}
	}
	if id, err := tunnel.LoadOrCreateIdentity(tunnel.HostIdentityFilePath(stateDir), "ldq-rdp-host-win-pc"); err == nil {
		return id.Fingerprint
	}
	return ""
}

func (a *App) ConnectRemoteHost(id string) (RemoteClientSnapshot, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return RemoteClientSnapshot{}, errors.New("请选择要连接的远端设备")
	}
	if a.isProfileControlDenied(id) {
		return RemoteClientSnapshot{}, errors.New("对方未允许你控制此设备")
	}

	stateDir := a.resolveClientStateDir()
	profilesPath := filepath.Join(stateDir, clientProfilesFileName)

	a.clientMu.Lock()
	profiles, err := loadRemoteProfilesFromPath(profilesPath)
	if err != nil {
		a.clientMu.Unlock()
		return RemoteClientSnapshot{}, err
	}
	var targetProfile *RemoteHostProfile
	for i := range profiles {
		if profiles[i].ID == id {
			cp := profiles[i]
			targetProfile = &cp
			break
		}
	}
	if targetProfile == nil {
		a.clientMu.Unlock()
		return RemoteClientSnapshot{}, errors.New("未找到指定的远端设备配置")
	}
	if targetProfile.HostHeadless {
		a.clientMu.Unlock()
		return RemoteClientSnapshot{}, errors.New("该设备为无桌面模式，不支持远程桌面，请使用远程终端、文件传输或端口映射")
	}
	authCheckProfile := *targetProfile
	a.clientMu.Unlock()

	if err := a.verifyProfileConnectAuth(authCheckProfile, "连接", false); err != nil {
		return RemoteClientSnapshot{}, err
	}

	a.clientMu.Lock()
	profiles, err = loadRemoteProfilesFromPath(profilesPath)
	if err != nil {
		a.clientMu.Unlock()
		return RemoteClientSnapshot{}, err
	}
	targetProfile = nil
	for i := range profiles {
		if profiles[i].ID == id {
			cp := profiles[i]
			targetProfile = &cp
			break
		}
	}
	if targetProfile == nil {
		a.clientMu.Unlock()
		return RemoteClientSnapshot{}, errors.New("未找到指定的远端设备配置")
	}
	var prevActive *activeClientSession
	if cur := a.activeClients[id]; cur != nil {
		prevActive = cur
		_ = a.detachActiveSessionLocked(cur)
	}
	var prevStandaloneFile *standaloneFileSession
	if a.standaloneFile != nil && a.standaloneFile.profile.ID == id {
		prevStandaloneFile = a.standaloneFile
		a.standaloneFile = nil
	}
	hasStandalonePF := a.hasStandalonePortForwardLocked(id)
	a.clientMu.Unlock()

	if prevActive != nil {
		a.teardownClientSession(prevActive, true)
	}
	defer func() {
		if prevStandaloneFile != nil {
			a.teardownStandaloneFileSession(prevStandaloneFile)
		}
	}()

	profile := normalizeRemoteProfile(*targetProfile)
	var (
		sess            *tunnel.ClientSession
		tCtx            context.Context
		tunnelCancel    context.CancelFunc
		localRdpLn      net.Listener
		localPort       int
		localStreamPort int
		rdpTargetIP     string
		rdpPort         int
	)

	var fwdHub *tunnel.PortForwardHub
	var fileHub *tunnel.FileHub
	if profile.TransportMode == TransportDirectTCP {
		if profile.SessionProtocol == SessionProtocolDirectStream {
			return RemoteClientSnapshot{}, errors.New("串流模式仅支持 P2P 直连或中继模式，不支持无隧道 IP 直连")
		}
		if profile.Host == "" {
			return RemoteClientSnapshot{}, errors.New("RDP 直连模式请先填写被控设备 IP 或域名")
		}
		rdpTargetIP = profile.Host
		rdpPort = profile.Port
	} else {
		if (profile.TunnelServer == "" && len(profile.RelayServers) == 0) || profile.TunnelToken == "" {
			return RemoteClientSnapshot{}, errors.New("请先完善中转服务器地址和房间密钥，或使用配对码绑定")
		}
		initialFwdRules := profile.PortForwards
		if hasStandalonePF {
			initialFwdRules = nil
		}
		fwdHub = tunnel.NewPortForwardHub(initialFwdRules)
		if pipes := a.resolveForwardLoopPipeNames(); len(pipes) > 0 {
			fwdHub.SetLocalPipeNames(pipes...)
		}
		fileHub = tunnel.NewFileHub()
		var fwdHubForPool *tunnel.PortForwardHub
		if !hasStandalonePF {
			fwdHubForPool = fwdHub
		}
		started, acquiredCtx, _, dialErr := a.acquireSharedTunnelForHolder(profile, holderDesktop, fwdHubForPool, fileHub)
		if prevStandaloneFile != nil {
			a.teardownStandaloneFileSession(prevStandaloneFile)
			prevStandaloneFile = nil
		}
		if dialErr != nil {
			fwdHub.Close()
			fileHub.Close()
			return RemoteClientSnapshot{}, dialErr
		}
		if fwdHubForPool != nil {
			fwdHub.AttachSession(started)
		}
		fileHub.AttachConn(started.QUICConn(), "client:"+profile.ID, profile.Name)
		sess = started
		tCtx = acquiredCtx
		tunnelCancel = nil // Owned by shared tunnel pool
		localPort = sess.LocalPort()
		localStreamPort = sess.LocalStreamPort()
		rdpTargetIP = "127.0.0.1"

		st := sess.Status()
		profileDirty := false
		if st.PeerFingerprint != "" && profile.PeerCertFingerprint == "" {
			profile.PeerCertFingerprint = tunnel.NormalizeFingerprint(st.PeerFingerprint)
			profileDirty = true
		}
		if peerOS := tunnel.NormalizeHostOS(st.PeerHostOS); peerOS != "" && peerOS != profile.HostOS {
			profile.HostOS = peerOS
			if (peerOS == "darwin" || peerOS == "linux" || peerOS == "android") && profile.SessionProtocol != SessionProtocolDirectStream {
				profile.SessionProtocol = SessionProtocolDirectStream
			}
			profileDirty = true
		}
		if st.PeerHeadless && !profile.HostHeadless {
			profile.HostHeadless = true
			profileDirty = true
		}
		if st.PeerScreenWidth > 0 && st.PeerScreenHeight > 0 &&
			(st.PeerScreenWidth != profile.HostScreenWidth || st.PeerScreenHeight != profile.HostScreenHeight) {
			profile.HostScreenWidth = st.PeerScreenWidth
			profile.HostScreenHeight = st.PeerScreenHeight
			profile = normalizeRemoteProfile(profile)
			profileDirty = true
		}
		if len(st.OverlayIPs) > 0 {
			if mergedHints := mergeOverlayHintIPLists(st.OverlayIPs, profile.OverlayHintIPs); !stringSlicesEqual(mergedHints, profile.OverlayHintIPs) {
				profile.OverlayHintIPs = mergedHints
				profileDirty = true
			}
		}
		if profileDirty {
			a.persistUpdatedRemoteProfile(profilesPath, profile)
		}

		if profile.SessionProtocol == SessionProtocolDirectStream {
			if localStreamPort <= 0 {
				if fwdHub != nil {
					if sess.ForwardHub() == fwdHub {
						sess.SetForwardHub(nil)
					}
					fwdHub.Close()
				}
				if fileHub != nil {
					if sess.FileHub() == fileHub {
						sess.SetFileHub(nil)
					}
					fileHub.Close()
				}
				a.releaseSharedTunnelHolder(profile.ID, sess, holderDesktop, false)
				return RemoteClientSnapshot{}, errors.New("当前隧道会话未启用串流端口，请升级或重启客户端")
			}
			rdpPort = localStreamPort
		} else {
			if stableLn, lnErr := net.Listen("tcp", "127.0.0.1:0"); lnErr == nil {
				localRdpLn = stableLn
				localPort = stableLn.Addr().(*net.TCPAddr).Port
			}
			rdpPort = localPort
		}
	}

	launchRes, launchErr := a.launchRemoteRdp(profile, rdpTargetIP, rdpPort)
	if launchErr != nil {
		if localRdpLn != nil {
			_ = localRdpLn.Close()
		}
		if fwdHub != nil {
			if sess != nil && sess.ForwardHub() == fwdHub {
				sess.SetForwardHub(nil)
			}
			fwdHub.Close()
		}
		if fileHub != nil {
			if sess != nil && sess.FileHub() == fileHub {
				sess.SetFileHub(nil)
			}
			fileHub.Close()
		}
		if tunnelCancel != nil {
			tunnelCancel()
		}
		if sess != nil {
			a.releaseSharedTunnelHolder(profile.ID, sess, holderDesktop, false)
		}
		return RemoteClientSnapshot{}, launchErr
	}

	monCtx, monCancel := context.WithCancel(context.Background())
	active := &activeClientSession{
		profile:         profile,
		sess:            sess,
		tunnelCtx:       tCtx,
		tunnelCancel:    tunnelCancel,
		localPort:       localPort,
		localStreamPort: localStreamPort,
		localRdpLn:      localRdpLn,
		rdpCmd:          launchRes.Cmd,
		rdpFilePath:     launchRes.RdpFilePath,
		credTarget:      launchRes.CredTarget,
		viewerBridge:    launchRes.ViewerBridge,
		fwdHub:          fwdHub,
		fileHub:         fileHub,
		usingBuiltIn:    launchRes.UsingBuiltIn,
		startedAtMs:     time.Now().UnixMilli(),
		retryNotifyCh:   make(chan struct{}, 1),
		monitorCancel:   monCancel,
	}

	a.clientMu.Lock()
	a.ensureActiveClientsLocked()
	a.activeClients[sessionKeyForProfileID(active.profile.ID)] = active
	a.focusedSessionID = sessionKeyForProfileID(active.profile.ID)
	restoreFwdOnConnect := hasStandalonePF && !a.hasStandalonePortForwardLocked(active.profile.ID) && fwdHub != nil && len(profile.PortForwards) > 0
	a.clientMu.Unlock()

	if fwdHub != nil {
		if restoreFwdOnConnect {
			if sess != nil {
				sess.SetForwardHub(fwdHub)
				fwdHub.AttachSession(sess)
			}
			_ = fwdHub.SetRules(profile.PortForwards)
		}
		a.bindActiveSessionForwardHubCallback(active, fwdHub)
	}
	if fileHub != nil {
		fileHub.SetOnTaskEvent(func(task tunnel.FileTransferTask) {
			a.clientMu.Lock()
			var br *viewerSessionBridge
			if a.isActiveSessionLocked(active) {
				br = active.viewerBridge
			}
			a.clientMu.Unlock()
			if br != nil {
				br.SendFileTransferNotice(tunnel.SummarizeFinishedTask(task))
			}
		})
	}

	if localRdpLn != nil {
		go a.serveLocalRdpForwarder(active)
	}

	if launchRes.ViewerBridge != nil {
		launchRes.ViewerBridge.bindSession(active)
		view := a.buildSessionViewSnapshot(active)
		launchRes.ViewerBridge.SendStats(view)
		go a.refreshTrayLightweight()
	}
	if launchRes.Cmd != nil {
		go a.watchRdpProcessExit(active, launchRes.Cmd)
	}
	if sess != nil {
		a.syncSessionWallpaperAsync(stateDir, profile, sess)
		go a.monitorClientSession(monCtx, active)
	}

	return a.GetRemoteClientSnapshot()
}

func (a *App) applyViewerDisplayUpdate(cmd viewerInboundCmd) {
	a.clientMu.Lock()
	active := a.primaryActiveSessionLocked()
	a.clientMu.Unlock()
	a.applyViewerDisplayUpdateForSession(active, cmd)
}

func (a *App) applyViewerDisplayUpdateForSession(active *activeClientSession, cmd viewerInboundCmd) {
	a.clientMu.Lock()
	if !a.isActiveSessionLocked(active) {
		a.clientMu.Unlock()
		return
	}
	updated := active.profile
	updated.Width = cmd.Width
	updated.Height = cmd.Height
	if cmd.HostScreenWidth > 0 && cmd.HostScreenHeight > 0 {
		updated.HostScreenWidth = cmd.HostScreenWidth
		updated.HostScreenHeight = cmd.HostScreenHeight
	}
	if cmd.AndroidResolutionMode != "" {
		updated.AndroidResolutionMode = NormalizeAndroidResolutionMode(cmd.AndroidResolutionMode)
	}
	if cmd.LinuxScaleMode != "" {
		updated.LinuxScaleMode = NormalizeLinuxScaleMode(cmd.LinuxScaleMode)
	}
	updated.ScalePercent = cmd.ScalePercent
	updated.Fullscreen = cmd.Fullscreen
	if cmd.InterceptSystemKeys != nil {
		updated.InterceptSystemKeys = *cmd.InterceptSystemKeys
	}
	if cmd.StreamFps != nil {
		updated.StreamFps = *cmd.StreamFps
	}
	if cmd.TargetBitrateMbps != nil {
		updated.TargetBitrateMbps = *cmd.TargetBitrateMbps
	}
	if cmd.PreferHevc != nil {
		updated.PreferHevc = *cmd.PreferHevc
	}
	if cmd.VideoEncoder != nil {
		updated.VideoEncoder = tunnel.NormalizeVideoEncoder(*cmd.VideoEncoder)
	}
	if cmd.HostVideoEncoders != nil && cmd.HostVideoEncoders.Detected {
		updated.HostVideoEncoders = cloneVideoEncoderCapsPtr(cmd.HostVideoEncoders)
	}
	if cmd.UseVirtualDisplay != nil {
		updated.UseVirtualDisplay = *cmd.UseVirtualDisplay
	}
	if cmd.PrivacyScreen != nil {
		updated.PrivacyScreen = *cmd.PrivacyScreen
	}
	if cmd.RedirectAudio != nil {
		updated.RedirectAudio = *cmd.RedirectAudio
	}
	if cmd.AudioVolume != nil {
		updated.AudioVolume = clampAudioVolume(*cmd.AudioVolume)
	}
	if cmd.MicrophoneCodec != nil {
		updated.MicrophoneCodec = normalizeMicrophoneCodec(*cmd.MicrophoneCodec)
	}
	if cmd.ShowMicFloatingButton != nil {
		updated.ShowMicFloatingButton = *cmd.ShowMicFloatingButton
	}
	if cmd.LockOnDisconnect != nil {
		updated.LockOnDisconnect = *cmd.LockOnDisconnect
	}
	if cmd.MuteWhenUnfocused != nil {
		updated.MuteWhenUnfocused = *cmd.MuteWhenUnfocused
	}
	if cmd.RedirectClipboard != nil {
		updated.RedirectClipboard = *cmd.RedirectClipboard
	}
	if cmd.BlockHostInput != nil {
		updated.BlockHostInput = *cmd.BlockHostInput
	}
	if cmd.AndroidKeepUnlocked != nil {
		updated.AndroidKeepUnlocked = *cmd.AndroidKeepUnlocked
	}
	if cmd.AndroidDimScreen != nil {
		updated.AndroidDimScreen = *cmd.AndroidDimScreen
	}
	if cmd.AndroidBottomNav != nil {
		updated.AndroidBottomNav = *cmd.AndroidBottomNav
	}
	if cmd.SelectedDisplayID != nil {
		updated.SelectedDisplayID = strings.TrimSpace(*cmd.SelectedDisplayID)
	}
	if cmd.DisplayOverrides != nil {
		updated.DisplayOverrides = normalizeDisplayOverrides(*cmd.DisplayOverrides)
	}
	updated.UpdatedAtMs = time.Now().UnixMilli()
	updated = normalizeRemoteProfile(updated)
	active.profile = updated
	a.clientMu.Unlock()

	a.persistUpdatedRemoteProfile(a.clientProfilesFilePath(), updated)
}

func sessionKeyForProfileID(id string) string {
	clean := strings.TrimSpace(id)
	if clean == "" {
		return "__default__"
	}
	return clean
}

func (a *App) ensureActiveClientsLocked() {
	if a.activeClients == nil {
		a.activeClients = make(map[string]*activeClientSession)
	}
}

func (a *App) isActiveSessionLocked(active *activeClientSession) bool {
	if a == nil || active == nil || active.closed || len(a.activeClients) == 0 {
		return false
	}
	return a.activeClients[sessionKeyForProfileID(active.profile.ID)] == active
}

func (a *App) orderedActiveSessionsLocked() []*activeClientSession {
	if a == nil || len(a.activeClients) == 0 {
		return nil
	}
	list := make([]*activeClientSession, 0, len(a.activeClients))
	for _, s := range a.activeClients {
		if s != nil && !s.closed {
			list = append(list, s)
		}
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].startedAtMs != list[j].startedAtMs {
			return list[i].startedAtMs < list[j].startedAtMs
		}
		return list[i].profile.ID < list[j].profile.ID
	})
	return list
}

func (a *App) primaryActiveSessionLocked() *activeClientSession {
	if a == nil || len(a.activeClients) == 0 {
		return nil
	}
	if fk := strings.TrimSpace(a.focusedSessionID); fk != "" {
		if s := a.activeClients[fk]; s != nil && !s.closed {
			return s
		}
	}
	ordered := a.orderedActiveSessionsLocked()
	if len(ordered) == 0 {
		return nil
	}
	return ordered[len(ordered)-1]
}

func (a *App) activeSessionByIDLocked(id string) *activeClientSession {
	clean := strings.TrimSpace(id)
	if clean == "" {
		return a.primaryActiveSessionLocked()
	}
	if a == nil || len(a.activeClients) == 0 {
		return nil
	}
	if s := a.activeClients[clean]; s != nil && !s.closed {
		return s
	}
	return nil
}

func (a *App) detachActiveSessionLocked(active *activeClientSession) bool {
	if a == nil || active == nil || len(a.activeClients) == 0 {
		return false
	}
	key := sessionKeyForProfileID(active.profile.ID)
	if a.activeClients[key] != active {
		return false
	}
	delete(a.activeClients, key)
	if a.focusedSessionID == key {
		a.focusedSessionID = ""
		if next := a.primaryActiveSessionLocked(); next != nil {
			a.focusedSessionID = sessionKeyForProfileID(next.profile.ID)
		}
	}
	return true
}

func (a *App) setActiveSessionForTest(active *activeClientSession) {
	a.clientMu.Lock()
	defer a.clientMu.Unlock()
	if active == nil {
		a.activeClients = nil
		a.focusedSessionID = ""
		return
	}
	a.activeClients = map[string]*activeClientSession{
		sessionKeyForProfileID(active.profile.ID): active,
	}
	a.focusedSessionID = sessionKeyForProfileID(active.profile.ID)
}

func (a *App) buildSessionViewSnapshot(active *activeClientSession) RemoteClientSessionView {
	a.clientMu.Lock()
	defer a.clientMu.Unlock()
	if !a.isActiveSessionLocked(active) {
		return RemoteClientSessionView{}
	}
	return a.buildSessionViewForSessionLocked(active)
}

func (a *App) FocusRemoteHost(id string) bool {
	if a == nil {
		return false
	}
	a.clientMu.Lock()
	active := a.activeSessionByIDLocked(id)
	if active == nil || active.viewerBridge == nil {
		a.clientMu.Unlock()
		return false
	}
	a.focusedSessionID = sessionKeyForProfileID(active.profile.ID)
	bridge := active.viewerBridge
	viewerPID := 0
	if active.rdpCmd != nil && active.rdpCmd.Process != nil {
		viewerPID = active.rdpCmd.Process.Pid
	}
	a.clientMu.Unlock()
	if viewerPID > 0 {
		allowProcessForeground(viewerPID)
	}
	bridge.SendFocus()
	return true
}

func (a *App) ReopenRemoteRDPWindow() (RemoteClientSnapshot, error) {
	return a.ReopenRemoteHostWindow("")
}

func (a *App) ReopenRemoteHostWindow(id string) (RemoteClientSnapshot, error) {
	a.clientMu.Lock()
	active := a.activeSessionByIDLocked(id)
	if active == nil {
		a.clientMu.Unlock()
		return RemoteClientSnapshot{}, errors.New("当前没有进行中的远控连接")
	}
	a.focusedSessionID = sessionKeyForProfileID(active.profile.ID)
	profile := active.profile
	localPort := active.localPort
	localStreamPort := active.localStreamPort
	oldBridge := active.viewerBridge
	oldCmd := active.rdpCmd
	a.clientMu.Unlock()

	if oldBridge != nil {
		oldBridge.Close()
	}
	if oldCmd != nil && oldCmd.Process != nil {
		_ = oldCmd.Process.Kill()
	}

	targetHost := profile.Host
	targetPort := profile.Port
	if profile.SessionProtocol == SessionProtocolDirectStream {
		if profile.TransportMode == TransportDirectTCP {
			targetPort = profile.StreamPort
		} else {
			if localStreamPort <= 0 {
				return RemoteClientSnapshot{}, errors.New("隧道尚未分配串流端口")
			}
			targetHost = "127.0.0.1"
			targetPort = localStreamPort
		}
	} else if profile.TransportMode != TransportDirectTCP {
		if localPort <= 0 {
			return RemoteClientSnapshot{}, errors.New("隧道尚未分配本地转发端口")
		}
		targetHost = "127.0.0.1"
		targetPort = localPort
	}

	res, err := a.launchRemoteRdp(profile, targetHost, targetPort)
	if err != nil {
		return RemoteClientSnapshot{}, err
	}

	a.clientMu.Lock()
	stillActive := a.isActiveSessionLocked(active)
	if stillActive {
		if active.rdpFilePath != "" {
			_ = os.Remove(active.rdpFilePath)
		}
		active.rdpCmd = res.Cmd
		active.rdpFilePath = res.RdpFilePath
		active.credTarget = res.CredTarget
		active.viewerBridge = res.ViewerBridge
		active.usingBuiltIn = res.UsingBuiltIn
		active.setTransientNoticeLocked("", 0)
	} else {
		if res.ViewerBridge != nil {
			res.ViewerBridge.Close()
		}
		if res.RdpFilePath != "" {
			_ = os.Remove(res.RdpFilePath)
		}
	}
	a.clientMu.Unlock()

	if res.ViewerBridge != nil && stillActive {
		res.ViewerBridge.bindSession(active)
		res.ViewerBridge.SendStats(a.buildSessionViewSnapshot(active))
	}
	if res.Cmd != nil && stillActive {
		go a.watchRdpProcessExit(active, res.Cmd)
	}
	return a.GetRemoteClientSnapshot()
}

func (a *App) viewerRelayPoolEntries() []viewerRelayPoolEntry {
	if a == nil {
		return nil
	}
	st, err := a.ensureRelayPoolBootstrapped(nil, false)
	if err != nil {
		a.relayPoolMu.Lock()
		st, _, err = loadRelayPoolStateFromPath(a.relayPoolFilePath())
		a.relayPoolMu.Unlock()
		if err != nil {
			return nil
		}
	}
	return collapseViewerRelayPoolEntries(st.Entries)
}

func (a *App) viewerRelayPoolIDs(ids []string) []string {
	if a == nil || len(ids) == 0 {
		return append([]string(nil), ids...)
	}
	a.relayPoolMu.Lock()
	st, _, err := loadRelayPoolStateFromPath(a.relayPoolFilePath())
	a.relayPoolMu.Unlock()
	if err != nil {
		return append([]string(nil), ids...)
	}
	return collapseViewerRelayPoolIDs(st.Entries, ids)
}

func (a *App) SwitchRemoteRoute(routeKind, routeAddr string) (RemoteClientSnapshot, error) {
	return a.SwitchRemoteRouteForHost("", routeKind, routeAddr)
}

func (a *App) SwitchRemoteRouteForHost(id, routeKind, routeAddr string) (RemoteClientSnapshot, error) {
	a.clientMu.Lock()
	active := a.activeSessionByIDLocked(id)
	a.clientMu.Unlock()
	return a.switchRemoteRouteForSession(active, routeKind, routeAddr)
}

func (a *App) switchRemoteRouteForSession(active *activeClientSession, routeKind, routeAddr string) (RemoteClientSnapshot, error) {
	a.clientMu.Lock()
	if !a.isActiveSessionLocked(active) {
		a.clientMu.Unlock()
		return RemoteClientSnapshot{}, errors.New("当前没有进行中的远控连接")
	}
	sess := active.sess
	prof := active.profile
	a.clientMu.Unlock()

	cleanKind := strings.TrimSpace(routeKind)
	cleanAddr := strings.TrimSpace(routeAddr)
	lowerKind := strings.ToLower(cleanKind)

	if sess == nil {
		if prof.TransportMode == TransportDirectTCP {
			nextMode := TransportP2PFirst
			if strings.HasPrefix(lowerKind, "relay") {
				nextMode = TransportRelayOnly
			}
			if err := a.applyViewerNetworkConfigForSession(active, viewerInboundCmd{
				Cmd:           "apply_network_config",
				TransportMode: &nextMode,
				ReconnectNow:  true,
			}); err != nil {
				return RemoteClientSnapshot{}, err
			}
			return a.GetRemoteClientSnapshot()
		}
		return RemoteClientSnapshot{}, errors.New("当前连接未使用 P2P/中继隧道，无法切换线路")
	}

	if err := sess.ValidateRouteSwitch(cleanKind, cleanAddr); err != nil {
		return RemoteClientSnapshot{}, err
	}

	if prof.TransportMode == TransportRelayOnly &&
		(strings.HasPrefix(lowerKind, "p2p") || strings.HasPrefix(lowerKind, "lan") || strings.HasPrefix(lowerKind, "overlay") || strings.HasPrefix(lowerKind, "direct")) {
		a.clientMu.Lock()
		if a.isActiveSessionLocked(active) {
			active.profile.TransportMode = TransportP2PFirst
			updated := active.profile
			a.clientMu.Unlock()
			a.persistUpdatedRemoteProfile(a.clientProfilesFilePath(), updated)
		} else {
			a.clientMu.Unlock()
		}
	}

	if err := a.rebuildActiveTunnel(active, cleanKind, cleanAddr, "已手动切换通信线路，会话将自动恢复"); err != nil {
		return RemoteClientSnapshot{}, err
	}
	return a.GetRemoteClientSnapshot()
}

func (a *App) ReconnectActiveSession() error {
	a.clientMu.Lock()
	active := a.primaryActiveSessionLocked()
	a.clientMu.Unlock()
	return a.reconnectSession(active)
}

func (a *App) reconnectSession(active *activeClientSession) error {
	a.clientMu.Lock()
	if !a.isActiveSessionLocked(active) {
		a.clientMu.Unlock()
		return errors.New("当前没有进行中的远控连接")
	}
	prof := active.profile
	bridge := active.viewerBridge
	a.clientMu.Unlock()

	if prof.TransportMode == TransportDirectTCP {
		if bridge != nil {
			p := prof.Port
			if p <= 0 {
				p = 3389
			}
			bridge.SendReconnect(prof.Host, p)
		}
		return nil
	}
	return a.rebuildActiveTunnel(active, "", "", "正在重新连接远控会话")
}

func (a *App) ApplyViewerNetworkConfig(cmd viewerInboundCmd) error {
	a.clientMu.Lock()
	active := a.primaryActiveSessionLocked()
	a.clientMu.Unlock()
	return a.applyViewerNetworkConfigForSession(active, cmd)
}

func (a *App) applyViewerNetworkConfigForSession(active *activeClientSession, cmd viewerInboundCmd) error {
	a.clientMu.Lock()
	if !a.isActiveSessionLocked(active) {
		a.clientMu.Unlock()
		return errors.New("当前没有进行中的远控连接")
	}
	prev := active.profile
	a.clientMu.Unlock()

	candidate := prev
	if cmd.SessionProtocol != nil {
		nextProto := normalizeSessionProtocol(*cmd.SessionProtocol)
		normHostOS := tunnel.NormalizeHostOS(prev.HostOS)
		if (normHostOS == "darwin" || normHostOS == "linux" || normHostOS == "android") && nextProto != SessionProtocolDirectStream {
			return errors.New("当前被控端仅支持视频串流模式")
		}
		if runtime.GOOS != "windows" && nextProto != SessionProtocolDirectStream {
			return errors.New("当前平台控制端仅支持视频串流模式")
		}
		candidate.SessionProtocol = nextProto
	}
	if cmd.TransportMode != nil {
		candidate.TransportMode = normalizeTransportMode(*cmd.TransportMode)
	}
	if candidate.SessionProtocol == SessionProtocolDirectStream && candidate.TransportMode == TransportDirectTCP {
		candidate.TransportMode = TransportP2PFirst
	}
	if cmd.AutoSwitchRelay != nil {
		candidate.AutoSwitchRelay = *cmd.AutoSwitchRelay
	}
	if cmd.IdlePrewarmMode != nil {
		candidate.IdlePrewarmMode = tunnel.NormalizeIdlePrewarmMode(*cmd.IdlePrewarmMode)
	}
	if cmd.PunchStrength != nil {
		candidate.PunchStrength = tunnel.NormalizePunchStrength(*cmd.PunchStrength, true)
		candidate.AggressivePunch = candidate.PunchStrength != tunnel.PunchStrengthNone && candidate.PunchStrength != tunnel.PunchStrengthGentle
	} else if cmd.AggressivePunch != nil {
		candidate.AggressivePunch = *cmd.AggressivePunch
		candidate.PunchStrength = tunnel.NormalizePunchStrength("", *cmd.AggressivePunch)
	}
	if cmd.RelayPoolIDs != nil {
		candidate.RelayPoolIDs = append([]string(nil), (*cmd.RelayPoolIDs)...)
		if len(candidate.RelayPoolIDs) == 0 {
			candidate.RelayServers = nil
			candidate.TunnelServer = ""
			candidate.TunnelServerToken = ""
		} else {
			a.relayPoolMu.Lock()
			st, _, poolErr := loadRelayPoolStateFromPath(a.relayPoolFilePath())
			a.relayPoolMu.Unlock()
			if poolErr != nil {
				return poolErr
			}
			relays, validIDs := expandPoolIDsToRelayServers(st.Entries, candidate.RelayPoolIDs)
			candidate.RelayPoolIDs = validIDs
			candidate.RelayServers = relays
			candidate.TunnelServer = tunnel.RelayServerAddrsString(relays, candidate.TunnelPort)
			candidate.TunnelServerToken = uniformTokenFromRelayEntries(relays)
		}
	} else if cmd.TunnelServer != nil {
		candidate.TunnelServer = strings.TrimSpace(*cmd.TunnelServer)
		candidate.RelayServers = nil
		candidate.RelayPoolIDs = nil
	}
	if cmd.TunnelRoom != nil {
		cleanRoom := strings.TrimSpace(*cmd.TunnelRoom)
		if cleanRoom != "" {
			candidate.TunnelRoom = cleanRoom
		}
	}
	if cmd.Host != nil {
		candidate.Host = strings.TrimSpace(*cmd.Host)
	}
	if cmd.Port != nil && *cmd.Port > 0 && *cmd.Port <= 65535 {
		candidate.Port = *cmd.Port
	}
	if cmd.Username != nil {
		candidate.Username = strings.TrimSpace(*cmd.Username)
	}
	if cmd.Domain != nil {
		candidate.Domain = strings.TrimSpace(*cmd.Domain)
	}
	if cmd.Password != nil && *cmd.Password != "" {
		candidate.Password = *cmd.Password
	}

	norm := normalizeRemoteProfile(candidate)
	if !prev.sameRDPMicrophoneTarget(norm) {
		norm.RedirectMicrophone = false
	}
	norm.UpdatedAtMs = time.Now().UnixMilli()
	punchStrengthChanged := norm.PunchStrength != prev.PunchStrength
	if punchStrengthChanged {
		baseTs := prev.PunchStrengthUpdatedAtMs
		if norm.PunchStrengthUpdatedAtMs > baseTs {
			baseTs = norm.PunchStrengthUpdatedAtMs
		}
		norm.PunchStrengthUpdatedAtMs = nextPunchStrengthTimestampMs(baseTs)
	} else {
		norm.PunchStrengthUpdatedAtMs = prev.PunchStrengthUpdatedAtMs
	}

	if norm.TransportMode == TransportDirectTCP {
		if norm.SessionProtocol == SessionProtocolDirectStream {
			return errors.New("串流模式仅支持 P2P 直连或中继模式，不支持无隧道 IP 直连")
		}
		if norm.Host == "" {
			return errors.New("RDP 直连模式请填写被控设备 IP 或域名")
		}
	} else {
		if norm.TunnelToken == "" {
			return errors.New("未配对主机请先填写房间密钥，或使用配对自动同步密钥")
		}
		if norm.TransportMode == TransportRelayOnly && norm.TunnelServer == "" && len(norm.RelayServers) == 0 {
			return errors.New("当前为「中继模式」，请至少选择一个中转节点")
		}
		if norm.TunnelServer == "" && len(norm.RelayServers) == 0 {
			return errors.New("隧道模式请至少选择一个中转服务器（可在「设置」中添加）")
		}
	}

	if norm.TransportMode == TransportRelayOnly && prev.TransportMode != TransportRelayOnly {
		a.clientMu.Lock()
		curSess := active.sess
		a.clientMu.Unlock()
		if curSess != nil {
			if err := curSess.ValidateRouteSwitch("relay-v4", ""); err != nil {
				return err
			}
		}
	}

	protocolChanged := norm.SessionProtocol != prev.SessionProtocol
	credentialsChanged := norm.SessionProtocol == SessionProtocolRDP &&
		(norm.Username != prev.Username || norm.Domain != prev.Domain || norm.Password != prev.Password)
	transportModeChanged := norm.TransportMode != prev.TransportMode
	tunnelChanged := norm.TransportMode != TransportDirectTCP &&
		(norm.TunnelServer != prev.TunnelServer || norm.TunnelRoom != prev.TunnelRoom)
	directTargetChanged := norm.TransportMode == TransportDirectTCP &&
		(norm.Host != prev.Host || norm.Port != prev.Port)

	a.clientMu.Lock()
	if !a.isActiveSessionLocked(active) {
		a.clientMu.Unlock()
		return errors.New("会话已关闭")
	}
	active.profile = norm
	if slot := a.sharedTunnels[norm.ID]; slot != nil && !slot.closed {
		slot.profile = norm
	}
	liveSess := active.sess
	liveBridge := active.viewerBridge
	hostUpdating := active.hostUpdating
	a.clientMu.Unlock()

	a.persistUpdatedRemoteProfile(a.clientProfilesFilePath(), norm)

	if liveSess != nil {
		liveSess.SetAutoSwitchRelay(norm.AutoSwitchRelay)
		liveSess.SetMeteredNetwork(a.IsEffectiveMeteredNetwork())
		if norm.TransportMode == TransportP2PFirst {
			liveSess.SetPunchStrengthWithTimestamp(norm.PunchStrength, norm.PunchStrengthUpdatedAtMs)
			if punchStrengthChanged {
				go liveSess.SyncPunchStrengthToPeer()
			}
		} else {
			liveSess.SetAggressivePunch(false)
		}
	}
	if punchStrengthChanged && (strings.TrimSpace(norm.PeerClientFingerprint) != "" || strings.TrimSpace(norm.PeerCertFingerprint) != "") {
		a.updateLocalHostPeerPunchStrength(a.resolveClientStateDir(), norm.PeerClientFingerprint, norm.PeerCertFingerprint, norm.PunchStrength, norm.PunchStrengthUpdatedAtMs)
	}
	if punchStrengthChanged && norm.TransportMode != TransportDirectTCP {
		a.syncPunchStrengthViaSignalingAsync(norm, a.resolveClientStateDir())
	}

	needProcessRestart := protocolChanged ||
		credentialsChanged ||
		prev.TransportMode == TransportDirectTCP ||
		norm.TransportMode == TransportDirectTCP ||
		directTargetChanged
	if needProcessRestart {
		go func(profileID string) {
			_, _ = a.ConnectRemoteHost(profileID)
		}(norm.ID)
		return nil
	}

	needTunnelRebuild := cmd.ReconnectNow || transportModeChanged || tunnelChanged
	if needTunnelRebuild && !hostUpdating {
		return a.rebuildActiveTunnel(active, "", "", "已应用新通道参数，正在重新连接")
	}

	if liveBridge != nil {
		liveBridge.SendStats(a.buildSessionViewSnapshot(active))
	}
	return nil
}

func (a *App) SetActiveClientAggressivePunch(enabled bool) {
	type punchTarget struct {
		sess      *tunnel.ClientSession
		allowLive bool
	}
	a.clientMu.Lock()
	targets := make([]punchTarget, 0, len(a.activeClients))
	for _, s := range a.orderedActiveSessionsLocked() {
		s.profile.AggressivePunch = enabled
		if s.sess != nil {
			targets = append(targets, punchTarget{
				sess:      s.sess,
				allowLive: enabled && s.profile.TransportMode == TransportP2PFirst,
			})
		}
	}
	a.clientMu.Unlock()
	for _, tgt := range targets {
		tgt.sess.SetAggressivePunch(tgt.allowLive)
	}
}

func (a *App) disconnectSession(active *activeClientSession) (RemoteClientSnapshot, error) {
	if active != nil {
		a.clientMu.Lock()
		_ = a.detachActiveSessionLocked(active)
		a.clientMu.Unlock()
		a.teardownClientSession(active, true)
	}
	return a.GetRemoteClientSnapshot()
}

func (a *App) DisconnectRemoteHost(id string) (RemoteClientSnapshot, error) {
	cleanID := strings.TrimSpace(id)
	a.clientMu.Lock()
	active := a.activeClients[cleanID]
	if active != nil {
		_ = a.detachActiveSessionLocked(active)
	}
	a.clientMu.Unlock()
	if active != nil {
		a.teardownClientSession(active, true)
	}
	return a.GetRemoteClientSnapshot()
}

func (a *App) DisconnectRemoteClient() (RemoteClientSnapshot, error) {
	a.clientMu.Lock()
	toClose := make([]*activeClientSession, 0, len(a.activeClients))
	for _, s := range a.activeClients {
		if s != nil {
			toClose = append(toClose, s)
		}
	}
	a.activeClients = nil
	a.focusedSessionID = ""
	a.clientMu.Unlock()

	for _, s := range toClose {
		a.teardownClientSession(s, true)
	}
	return a.GetRemoteClientSnapshot()
}

func (a *App) launchRemoteRdp(profile RemoteHostProfile, targetHost string, targetPort int) (rdpLaunchResult, error) {
	if a.clientLaunchRdp != nil {
		return a.clientLaunchRdp(profile, targetHost, targetPort)
	}
	return LaunchPreferredRemoteViewer(a, profile, targetHost, targetPort)
}

func defaultStartTunnelClient(ctx context.Context, cfg tunnel.ClientConfig) (*tunnel.ClientSession, error) {
	return tunnel.StartClient(ctx, cfg)
}

func (a *App) cachedDirectHintsForProfile(profileID string) []string {
	cleanID := strings.TrimSpace(profileID)
	if a == nil || cleanID == "" {
		return nil
	}
	a.hostStateMu.Lock()
	st, ok := a.hostStatuses[cleanID]
	a.hostStateMu.Unlock()
	if !ok || !st.Online {
		return nil
	}
	addr := strings.TrimSpace(st.DirectAddr)
	if addr == "" {
		return nil
	}
	return []string{addr}
}

func buildClientTunnelConfig(profile RemoteHostProfile, stateDir, prefRoute, prefAddr, listenAddr string) tunnel.ClientConfig {
	return buildClientTunnelConfigWithStream(profile, stateDir, prefRoute, prefAddr, listenAddr, "127.0.0.1:0")
}

func buildClientTunnelConfigWithStream(profile RemoteHostProfile, stateDir, prefRoute, prefAddr, listenAddr, streamListenAddr string) tunnel.ClientConfig {
	mode := tunnel.ModeP2P
	if profile.TransportMode == TransportRelayOnly {
		mode = tunnel.ModeRelay
	}
	// Honor explicit route preference so P2P <-> Relay switches override profile default mode during Dial.
	lowerPrefRoute := strings.ToLower(strings.TrimSpace(prefRoute))
	if lowerPrefRoute == "relay-v4" || lowerPrefRoute == "relay-v6" {
		mode = tunnel.ModeRelay
	} else if strings.HasPrefix(lowerPrefRoute, "p2p") || strings.HasPrefix(lowerPrefRoute, "lan") || strings.HasPrefix(lowerPrefRoute, "overlay") || strings.HasPrefix(lowerPrefRoute, "direct") {
		mode = tunnel.ModeP2P
	}
	if listenAddr == "" {
		listenAddr = "127.0.0.1:0"
	}
	if streamListenAddr == "" {
		streamListenAddr = "127.0.0.1:0"
	}
	return tunnel.ClientConfig{
		ServerAddr:              tunnel.MergeJNIServerAddr(profile.TunnelServer, profile.TunnelPort),
		RelayServers:            append([]tunnel.RelayServerEntry(nil), profile.RelayServers...),
		Room:                    profile.TunnelRoom,
		Token:                   profile.TunnelToken,
		ServerToken:             profile.TunnelServerToken,
		Mode:                    mode,
		PreferredRoute:          prefRoute,
		PreferredAddr:           prefAddr,
		AllowRelayFallback:      profile.AutoSwitchRelay || mode == tunnel.ModeRelay,
		DisableAutoRelaySwitch:  !profile.AutoSwitchRelay,
		AggressivePunch:          tunnel.NormalizePunchStrength(profile.PunchStrength, profile.AggressivePunch) != tunnel.PunchStrengthNone && tunnel.NormalizePunchStrength(profile.PunchStrength, profile.AggressivePunch) != tunnel.PunchStrengthGentle && mode == tunnel.ModeP2P,
		PunchStrength:            tunnel.NormalizePunchStrength(profile.PunchStrength, profile.AggressivePunch),
		PunchStrengthUpdatedAtMs: profile.PunchStrengthUpdatedAtMs,
		IdlePrewarmMode:          tunnel.NormalizeIdlePrewarmMode(profile.IdlePrewarmMode),
		OverlayHintIPs:          append([]string(nil), profile.OverlayHintIPs...),
		DisableOverlayDiscovery: !tunnel.IsOverlayDiscoveryEnabled(),
		ListenAddr:              listenAddr,
		StreamListenAddr:       streamListenAddr,
		PunchTimeout:           2800 * time.Millisecond,
		IdentityDir:            stateDir,
		PeerFingerprint:        profile.PeerCertFingerprint,
		DeviceName:             tunnel.DefaultHostDisplayName(),
		DeviceType:             "pc",
	}
}

func (a *App) persistUpdatedRemoteProfile(path string, updated RemoteHostProfile) {
	a.clientMu.Lock()
	defer a.clientMu.Unlock()
	profiles, err := loadRemoteProfilesFromPath(path)
	if err != nil {
		return
	}
	for i := range profiles {
		if profiles[i].ID == updated.ID {
			profiles[i] = normalizeRemoteProfile(updated)
			_ = saveRemoteProfilesAtomic(path, profiles)
			break
		}
	}
}

func nextPunchStrengthTimestampMs(prev int64) int64 {
	now := time.Now().UnixMilli()
	if now <= prev {
		return prev + 1
	}
	return now
}

func (a *App) resolveReadableHostStateDirForPolicy(clientStateDir string) string {
	if a == nil {
		return ""
	}
	if strings.TrimSpace(a.stateDirOverride) != "" {
		return strings.TrimSpace(a.stateDirOverride)
	}
	return a.localHostStateDirForClientFallback(clientStateDir)
}

func (a *App) syncPunchStrengthViaSignalingAsync(profile RemoteHostProfile, stateDir string) {
	if a == nil || strings.TrimSpace(a.stateDirOverride) != "" {
		return
	}
	if profile.PunchStrengthUpdatedAtMs <= 0 || strings.TrimSpace(profile.PeerCertFingerprint) == "" || strings.TrimSpace(profile.TunnelToken) == "" {
		return
	}
	enriched := a.enrichProfileRelaysFromPool(profile)
	if strings.TrimSpace(enriched.TunnelServer) == "" && len(enriched.RelayServers) == 0 {
		return
	}
	go func(p RemoteHostProfile, dir string) {
		ctx, cancel := context.WithTimeout(context.Background(), 2600*time.Millisecond)
		defer cancel()
		res, err := tunnel.SyncPeerPunchStrengthViaSignaling(ctx, tunnel.SyncPunchStrengthRequest{
			ServerAddr:      tunnel.MergeJNIServerAddr(p.TunnelServer, p.TunnelPort),
			RelayServers:    append([]tunnel.RelayServerEntry(nil), p.RelayServers...),
			Room:            p.TunnelRoom,
			Token:           p.TunnelToken,
			ServerToken:     p.TunnelServerToken,
			PeerFingerprint: p.PeerCertFingerprint,
			IdentityDir:     dir,
			PunchStrength:   p.PunchStrength,
			UpdatedAtMs:     p.PunchStrengthUpdatedAtMs,
		})
		if err != nil {
			log.Printf("[policy-sync] 信令同步打洞能力未完成: profile=%s err=%v", p.ID, err)
			return
		}
		if res.UpdatedAtMs > p.PunchStrengthUpdatedAtMs && res.PunchStrength != "" {
			a.applySyncedPunchStrengthFromTunnel(p.ID, res.PunchStrength, res.UpdatedAtMs)
		}
	}(enriched, stateDir)
}

func (a *App) updateLocalHostPeerPunchStrength(clientStateDir, peerClientFP, peerHostFP, strength string, updatedAtMs int64) {
	normCli := tunnel.NormalizeFingerprint(peerClientFP)
	normHost := tunnel.NormalizeFingerprint(peerHostFP)
	if a == nil || (len(normCli) != 64 && len(normHost) != 64) || updatedAtMs <= 0 {
		return
	}
	if strings.TrimSpace(a.stateDirOverride) == "" && strings.TrimSpace(a.pipeName) != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
		resp, err := tunnel.CallControlPipe(ctx, a.pipeName, tunnel.PipeRequest{
			Action:                   tunnel.PipeActionSetPeerPunchStrength,
			Fingerprint:              normCli,
			PeerHostFingerprint:      normHost,
			PunchStrength:            strength,
			PunchStrengthUpdatedAtMs: updatedAtMs,
		})
		cancel()
		if err == nil && resp.OK {
			return
		}
	}
	hostDir := a.resolveReadableHostStateDirForPolicy(clientStateDir)
	if hostDir == "" || !isDirWritableForClient(hostDir) {
		return
	}
	store := tunnel.NewTrustedClientStore(tunnel.AuthorizedClientsFilePath(hostDir), nil)
	_, _, _ = store.UpdatePeerPunchStrengthForPeer(normCli, normHost, strength, updatedAtMs)
}

func (a *App) reconcilePunchStrengthFromHostStore(clientStateDir string, profile *RemoteHostProfile) {
	if a == nil || profile == nil {
		return
	}
	normCli := tunnel.NormalizeFingerprint(profile.PeerClientFingerprint)
	normHost := tunnel.NormalizeFingerprint(profile.PeerCertFingerprint)
	if len(normCli) != 64 && len(normHost) != 64 {
		return
	}
	hostDir := a.resolveReadableHostStateDirForPolicy(clientStateDir)
	if hostDir == "" {
		return
	}
	store := tunnel.NewTrustedClientStore(tunnel.AuthorizedClientsFilePath(hostDir), nil)
	hs, ht := store.GetPeerPunchStrengthForPeer(normCli, normHost)
	normStr := tunnel.NormalizePunchStrength(hs, true)
	if hs == "" || normStr == tunnel.PunchStrengthNone || ht <= profile.PunchStrengthUpdatedAtMs {
		return
	}
	profile.PunchStrength = normStr
	profile.AggressivePunch = normStr != tunnel.PunchStrengthGentle
	profile.PunchStrengthUpdatedAtMs = ht
}

func (a *App) maybeConsumePeerPunchStrengths(clients []tunnel.AuthorizedClientInfo) {
	if a == nil || len(clients) == 0 {
		return
	}
	hasAny := false
	for _, c := range clients {
		if c.PunchStrengthUpdatedAtMs > 0 && c.PunchStrength != "" {
			hasAny = true
			break
		}
	}
	if !hasAny {
		return
	}
	stateDir := a.resolveClientStateDir()
	profilesPath := filepath.Join(stateDir, clientProfilesFileName)
	a.clientMu.Lock()
	profiles, err := loadRemoteProfilesFromPath(profilesPath)
	a.clientMu.Unlock()
	if err != nil || len(profiles) == 0 {
		return
	}
	for _, p := range profiles {
		pCli := tunnel.NormalizeFingerprint(p.PeerClientFingerprint)
		pHost := tunnel.NormalizeFingerprint(p.PeerCertFingerprint)
		bestStr := ""
		bestTs := p.PunchStrengthUpdatedAtMs
		for _, c := range clients {
			if c.PunchStrengthUpdatedAtMs <= bestTs || c.PunchStrength == "" {
				continue
			}
			cCli := tunnel.NormalizeFingerprint(c.Fingerprint)
			cHost := tunnel.NormalizeFingerprint(c.PeerHostFingerprint)
			if (len(pCli) == 64 && cCli == pCli) || (len(pHost) == 64 && cHost == pHost) {
				bestStr = c.PunchStrength
				bestTs = c.PunchStrengthUpdatedAtMs
			}
		}
		if bestStr != "" && bestTs > p.PunchStrengthUpdatedAtMs {
			a.applySyncedPunchStrengthFromTunnelWithHostWrite(p.ID, bestStr, bestTs, false)
		}
	}
}

func (a *App) attachPunchStrengthSyncCallback(cfg *tunnel.ClientConfig, profileID string) {
	if a == nil || cfg == nil {
		return
	}
	cleanID := strings.TrimSpace(profileID)
	if cleanID == "" {
		return
	}
	cfg.OnPunchStrengthSynced = func(strength string, updatedAtMs int64) {
		a.applySyncedPunchStrengthFromTunnel(cleanID, strength, updatedAtMs)
	}
}

func (a *App) applySyncedPunchStrengthFromTunnel(profileID, strength string, updatedAtMs int64) {
	a.applySyncedPunchStrengthFromTunnelWithHostWrite(profileID, strength, updatedAtMs, true)
}

func (a *App) applySyncedPunchStrengthFromTunnelWithHostWrite(profileID, strength string, updatedAtMs int64, writeBackHost bool) {
	cleanID := strings.TrimSpace(profileID)
	cleanStr := strings.ToLower(strings.TrimSpace(strength))
	switch cleanStr {
	case tunnel.PunchStrengthAuto, tunnel.PunchStrengthGentle, tunnel.PunchStrengthAggressive:
	case "standard":
		cleanStr = tunnel.PunchStrengthGentle
	default:
		return
	}
	if a == nil || cleanID == "" || updatedAtMs <= 0 {
		return
	}
	stateDir := a.resolveClientStateDir()
	profilesPath := filepath.Join(stateDir, clientProfilesFileName)

	var (
		adopted    bool
		peerCliFP  string
		peerHostFP string
		liveBridge *viewerSessionBridge
		liveActive *activeClientSession
	)
	a.clientMu.Lock()
	profiles, err := loadRemoteProfilesFromPath(profilesPath)
	if err == nil {
		for i := range profiles {
			if profiles[i].ID != cleanID {
				continue
			}
			if updatedAtMs <= profiles[i].PunchStrengthUpdatedAtMs {
				break
			}
			profiles[i].PunchStrength = cleanStr
			profiles[i].AggressivePunch = cleanStr != tunnel.PunchStrengthGentle
			profiles[i].PunchStrengthUpdatedAtMs = updatedAtMs
			peerCliFP = profiles[i].PeerClientFingerprint
			peerHostFP = profiles[i].PeerCertFingerprint
			if saveRemoteProfilesAtomic(profilesPath, profiles) == nil {
				adopted = true
			}
			break
		}
	}
	if adopted {
		if s := a.activeClients[cleanID]; s != nil && !s.closed && updatedAtMs > s.profile.PunchStrengthUpdatedAtMs {
			s.profile.PunchStrength = cleanStr
			s.profile.AggressivePunch = cleanStr != tunnel.PunchStrengthGentle
			s.profile.PunchStrengthUpdatedAtMs = updatedAtMs
			liveBridge = s.viewerBridge
			liveActive = s
		}
		if a.standaloneFile != nil && !a.standaloneFile.closed && a.standaloneFile.profile.ID == cleanID && updatedAtMs > a.standaloneFile.profile.PunchStrengthUpdatedAtMs {
			a.standaloneFile.profile.PunchStrength = cleanStr
			a.standaloneFile.profile.AggressivePunch = cleanStr != tunnel.PunchStrengthGentle
			a.standaloneFile.profile.PunchStrengthUpdatedAtMs = updatedAtMs
		}
		if qs := a.quickSendSessions[cleanID]; qs != nil && !qs.closed && updatedAtMs > qs.profile.PunchStrengthUpdatedAtMs {
			qs.profile.PunchStrength = cleanStr
			qs.profile.AggressivePunch = cleanStr != tunnel.PunchStrengthGentle
			qs.profile.PunchStrengthUpdatedAtMs = updatedAtMs
		}
		if spf := a.standalonePortForwards[cleanID]; spf != nil && !spf.closed && updatedAtMs > spf.profile.PunchStrengthUpdatedAtMs {
			spf.profile.PunchStrength = cleanStr
			spf.profile.AggressivePunch = cleanStr != tunnel.PunchStrengthGentle
			spf.profile.PunchStrengthUpdatedAtMs = updatedAtMs
		}
		if slot := a.sharedTunnels[cleanID]; slot != nil && !slot.closed && updatedAtMs > slot.profile.PunchStrengthUpdatedAtMs {
			slot.profile.PunchStrength = cleanStr
			slot.profile.AggressivePunch = cleanStr != tunnel.PunchStrengthGentle
			slot.profile.PunchStrengthUpdatedAtMs = updatedAtMs
		}
	}
	a.clientMu.Unlock()

	if !adopted {
		return
	}
	if writeBackHost && (strings.TrimSpace(peerCliFP) != "" || strings.TrimSpace(peerHostFP) != "") {
		a.updateLocalHostPeerPunchStrength(stateDir, peerCliFP, peerHostFP, cleanStr, updatedAtMs)
	}
	if liveBridge != nil && liveActive != nil {
		liveBridge.SendStats(a.buildSessionViewSnapshot(liveActive))
	}
	if a.ctx != nil {
		if snap, err := a.GetRemoteClientSnapshot(); err == nil {
			wailsruntime.EventsEmit(a.ctx, "ldq:remote-hosts-updated", snap)
		}
	}
}

func (a *App) serveLocalRdpForwarder(active *activeClientSession) {
	if active == nil || active.localRdpLn == nil {
		return
	}
	for {
		c, err := active.localRdpLn.Accept()
		if err != nil {
			return
		}
		a.clientMu.Lock()
		closed := !a.isActiveSessionLocked(active)
		sess := active.sess
		tCtx := active.tunnelCtx
		a.clientMu.Unlock()
		if closed || sess == nil {
			_ = c.Close()
			if closed {
				return
			}
			continue
		}
		active.trackRdpConn(c, sess)
		go func(conn net.Conn, targetSess *tunnel.ClientSession, ctx context.Context) {
			defer active.untrackRdpConn(conn)
			if ctx == nil {
				ctx = context.Background()
			}
			targetSess.ForwardTCP(ctx, conn)
		}(c, sess, tCtx)
	}
}

func (a *App) rebuildActiveTunnel(active *activeClientSession, prefRoute, prefAddr, notice string) error {
	return a.rebuildActiveTunnelWithOptions(active, prefRoute, prefAddr, notice, 0, 0, 0, false)
}

func (a *App) rebuildActiveTunnelWithTimeout(active *activeClientSession, prefRoute, prefAddr, notice string, punchTimeout time.Duration) error {
	return a.rebuildActiveTunnelWithOptions(active, prefRoute, prefAddr, notice, punchTimeout, 0, 0, false)
}

func (s *activeClientSession) setTransientNoticeLocked(msg string, ttl time.Duration) {
	if s == nil {
		return
	}
	clean := strings.TrimSpace(msg)
	s.lastNotice = clean
	if clean == "" || ttl <= 0 {
		s.lastNoticeUntil = time.Time{}
		return
	}
	s.lastNoticeUntil = time.Now().Add(ttl)
}

func (s *activeClientSession) effectiveNoticeLocked(now time.Time) string {
	if s == nil || s.lastNotice == "" {
		return ""
	}
	if !s.lastNoticeUntil.IsZero() && !s.hostUpdating && !s.sessionEnded && now.After(s.lastNoticeUntil) {
		s.lastNotice = ""
		s.lastNoticeUntil = time.Time{}
		return ""
	}
	return s.lastNotice
}

func (a *App) rebuildActiveTunnelWithOptions(
	active *activeClientSession,
	prefRoute, prefAddr, notice string,
	punchTimeout, dialTimeout, totalTimeout time.Duration,
	skipUnreachableRelays bool,
) error {
	if active == nil {
		return errors.New("会话不存在")
	}
	active.switchMu.Lock()
	defer active.switchMu.Unlock()

	a.clientMu.Lock()
	if !a.isActiveSessionLocked(active) {
		a.clientMu.Unlock()
		return errors.New("会话已关闭")
	}
	profile := active.profile
	oldSess := active.sess
	oldCancel := active.tunnelCancel
	fixedPort := active.localPort
	fixedStreamPort := active.localStreamPort
	hasStableRdpLn := active.localRdpLn != nil
	wasUpdating := active.hostUpdating
	a.clientMu.Unlock()

	if !wasUpdating && oldSess != nil && oldSess.IsHostUpdating() {
		a.enterHostUpdating(active)
		return errors.New("host updating")
	}
	if oldSess != nil {
		if err := oldSess.ValidateRouteSwitch(prefRoute, prefAddr); err != nil {
			return err
		}
	}

	var oldStats tunnel.TunnelStatus
	if oldSess != nil {
		oldStats = oldSess.Status()
	}
	oldHealthy := oldSess != nil && oldStats.Connected
	if !oldHealthy {
		var deadSlotCancel context.CancelFunc
		if oldSess != nil {
			a.clientMu.Lock()
			if a.isActiveSessionLocked(active) {
				active.bankRetiredSessionLocked(oldSess, oldStats)
			}
			deadSlotCancel = a.detachDeadSharedSlotCancelLocked(profile.ID, oldSess)
			a.clientMu.Unlock()
		}
		if deadSlotCancel != nil {
			deadSlotCancel()
		}
		if oldCancel != nil {
			oldCancel()
		}
		if oldSess != nil {
			_ = oldSess.Close()
		}
		active.closeRdpConnsForSession(oldSess)
	}

	if !oldHealthy && prefRoute == "" && prefAddr == "" {
		// Reuse a live compatible tunnel already maintained in sharedTunnels (e.g. established by
		// standalone port forwarding or file transfer during host-update recovery) instead of
		// punching a duplicate tunnel against hard symmetric NAT.
		a.clientMu.Lock()
		a.ensureSharedTunnelsLocked()
		slot := a.sharedTunnels[profile.ID]
		var (
			reusedSess     *tunnel.ClientSession
			reusedCtx      context.Context
			hasStandPF     bool
			reuseFileHub   *tunnel.FileHub
			reuseFwdHub    *tunnel.PortForwardHub
			reuseBridge    *viewerSessionBridge
			reuseTargetRdp int
			reuseStreamP   int
			reuseViewSnap  RemoteClientSessionView
		)
		if slot != nil && !slot.closed && slot.sess != nil && slot.sess != oldSess &&
			isTunnelProfileReusableMatch(slot.profile, profile) {
			st := slot.sess.Status()
			portReady := (profile.SessionProtocol == SessionProtocolDirectStream && slot.sess.LocalStreamPort() > 0) ||
				(profile.SessionProtocol != SessionProtocolDirectStream && slot.sess.LocalPort() > 0)
			if st.Connected && !st.HostUpdating && st.SessionEndedReason == "" && portReady {
				slot.holders |= holderDesktop
				slot.profile = profile
				reusedSess = slot.sess
				reusedCtx = slot.tunnelCtx
				active.bankRetiredSessionLocked(oldSess, oldStats)
				newPort := reusedSess.LocalPort()
				reuseStreamP = reusedSess.LocalStreamPort()
				active.sess = reusedSess
				active.tunnelCtx = reusedCtx
				active.tunnelCancel = nil // Owned by shared tunnel pool
				if !hasStableRdpLn {
					active.localPort = newPort
				}
				active.localStreamPort = reuseStreamP
				active.preferredRoute = ""
				active.preferredAddr = ""
				active.lastSwitchAt = time.Now()
				active.lastError = ""
				active.hostUpdating = false
				active.hostUpdatingConfirmed = false
				active.hostUpdatingSince = time.Time{}
				active.hostUpdatingSettle = time.Time{}
				active.hostUpdatingOnlineSince = time.Time{}
				active.hostUpdatingOnlineTries = 0
				active.hostUpdatingPrevSeenMs = -1
				active.lastUpdateProbeAt = time.Time{}
				active.sessionEnded = false
				active.sessionEndedReason = ""
				active.sessionEndedBy = ""
				active.resetReconnectStateLocked()
				active.setTransientNoticeLocked(notice, 4*time.Second)
				reuseTargetRdp = active.localPort
				reuseBridge = active.viewerBridge
				reuseFwdHub = active.fwdHub
				hasStandPF = a.hasStandalonePortForwardLocked(profile.ID)
				reuseFileHub = active.fileHub
				reuseViewSnap = a.buildSessionViewForSessionLocked(active)
			}
		}
		a.clientMu.Unlock()

		if reusedSess != nil {
			reusedSess.SetIdleStandby(false)
			reusedSess.SetAutoSwitchRelay(profile.AutoSwitchRelay)
			if profile.TransportMode == TransportP2PFirst {
				reusedSess.SetPunchStrengthWithTimestamp(profile.PunchStrength, profile.PunchStrengthUpdatedAtMs)
				go reusedSess.SyncPunchStrengthToPeer()
			} else {
				reusedSess.SetAggressivePunch(false)
			}
			if !hasStandPF && reuseFwdHub != nil {
				reusedSess.SetForwardHub(reuseFwdHub)
				reuseFwdHub.AttachSession(reusedSess)
			}
			if reuseFileHub != nil {
				reusedSess.SetFileHub(reuseFileHub)
				reuseFileHub.AttachConn(reusedSess.QUICConn(), "client:"+profile.ID, profile.Name)
			}
			a.resetPrewarmBackoff(profile.ID)
			log.Printf("[tunnel-pool] ⚡ 恢复远控会话时直接复用已有共享长连接: profile=%s route=%s addr=%s",
				profile.ID, reusedSess.Status().ActiveRoute, reusedSess.Status().ActiveAddr)
			if reuseBridge != nil {
				if profile.SessionProtocol == SessionProtocolDirectStream {
					if reuseStreamP > 0 {
						reuseBridge.SendReconnect("127.0.0.1", reuseStreamP)
					}
				} else if reuseTargetRdp > 0 {
					reuseBridge.SendReconnect("127.0.0.1", reuseTargetRdp)
				}
				reuseBridge.SendStats(reuseViewSnap)
			}
			return nil
		}
	}

	stateDir := a.resolveClientStateDir()
	listenAddr := "127.0.0.1:0"
	if !hasStableRdpLn && fixedPort > 0 {
		listenAddr = fmt.Sprintf("127.0.0.1:%d", fixedPort)
	}
	streamListenAddr := "127.0.0.1:0"
	if profile.SessionProtocol == SessionProtocolDirectStream && fixedStreamPort > 0 {
		streamListenAddr = fmt.Sprintf("127.0.0.1:%d", fixedStreamPort)
	}
	if a.clientDialFn == nil {
		a.clientDialFn = defaultStartTunnelClient
	}

	newContext := func() (context.Context, context.CancelFunc) {
		return context.WithCancel(context.Background())
	}
	applyDialTimeouts := func(c *tunnel.ClientConfig) {
		if punchTimeout > 0 {
			c.PunchTimeout = punchTimeout
		}
		if dialTimeout > 0 {
			c.DialTimeout = dialTimeout
		}
		if totalTimeout > 0 {
			c.MaxTotalTimeout = totalTimeout
		}
		if skipUnreachableRelays {
			c.SkipUnreachableRelays = true
		}
	}

	a.relayPoolMu.Lock()
	poolSt, _, poolErr := loadRelayPoolStateFromPath(a.relayPoolFilePath())
	a.relayPoolMu.Unlock()
	if poolErr == nil && len(poolSt.Entries) > 0 {
		if len(profile.RelayServers) == 0 && strings.TrimSpace(profile.TunnelServer) != "" {
			profile.RelayServers = tunnel.ResolveEffectiveRelayEntries(nil, tunnel.MergeJNIServerAddr(profile.TunnelServer, profile.TunnelPort), profile.TunnelServerToken, profile.TunnelToken, profile.TunnelPort)
		}
		if enriched, changed := enrichRelayEntriesFromPool(poolSt.Entries, profile.RelayServers, profile.RelayPoolIDs, profile.TunnelPort); changed {
			profile.RelayServers = enriched
		}
	}

	var dialFwdHub *tunnel.PortForwardHub
	a.clientMu.Lock()
	if pfHub, ok := a.standalonePortForwardHubForProfileLocked(profile.ID); ok {
		dialFwdHub = pfHub
	} else {
		dialFwdHub = active.fwdHub
	}
	a.clientMu.Unlock()

	a.reconcilePunchStrengthFromHostStore(stateDir, &profile)
	dialCfg := buildClientTunnelConfigWithStream(profile, stateDir, prefRoute, prefAddr, listenAddr, streamListenAddr)
	dialCfg.DirectHintAddrs = a.cachedDirectHintsForProfile(profile.ID)
	dialCfg.MeteredNetwork = a.IsEffectiveMeteredNetwork()
	a.attachPunchStrengthSyncCallback(&dialCfg, profile.ID)
	applyDialTimeouts(&dialCfg)
	if dialFwdHub != nil {
		dialCfg.ForwardHub = dialFwdHub
		dialCfg.DeferForwardHubAttach = true
	}
	if active.fileHub != nil {
		dialCfg.FileHub = active.fileHub
		dialCfg.DeferFileHubAttach = true
	}
	nextCtx, nextCancel := newContext()
	nextSess, err := a.clientDialFn(nextCtx, dialCfg)
	if err != nil && (streamListenAddr != "127.0.0.1:0" || listenAddr != "127.0.0.1:0") {
		// Retry on ephemeral ports if old socket lingered briefly.
		nextCancel()
		ephemCfg := buildClientTunnelConfigWithStream(profile, stateDir, prefRoute, prefAddr, "127.0.0.1:0", "127.0.0.1:0")
		ephemCfg.DirectHintAddrs = a.cachedDirectHintsForProfile(profile.ID)
		ephemCfg.MeteredNetwork = a.IsEffectiveMeteredNetwork()
		a.attachPunchStrengthSyncCallback(&ephemCfg, profile.ID)
		applyDialTimeouts(&ephemCfg)
		if dialFwdHub != nil {
			ephemCfg.ForwardHub = dialFwdHub
			ephemCfg.DeferForwardHubAttach = true
		}
		if active.fileHub != nil {
			ephemCfg.FileHub = active.fileHub
			ephemCfg.DeferFileHubAttach = true
		}
		nextCtx, nextCancel = newContext()
		nextSess, err = a.clientDialFn(nextCtx, ephemCfg)
	}
	if err != nil {
		nextCancel()
		if oldHealthy && oldSess.Status().Connected {
			a.clientMu.Lock()
			if a.isActiveSessionLocked(active) {
				active.lastError = err.Error()
			}
			a.clientMu.Unlock()
			return err
		}
		var retireStats tunnel.TunnelStatus
		if oldSess != nil && oldHealthy {
			retireStats = oldSess.Status()
		}
		a.clientMu.Lock()
		if a.isActiveSessionLocked(active) {
			active.bankRetiredSessionLocked(oldSess, retireStats)
			active.sess = nil
			active.tunnelCtx = nil
			active.tunnelCancel = nil
			if !active.hostUpdating {
				active.lastError = err.Error()
			}
		}
		a.clientMu.Unlock()
		return err
	}

	var retireStats tunnel.TunnelStatus
	if oldSess != nil && oldHealthy {
		retireStats = oldSess.Status()
	}
	a.clientMu.Lock()
	if !a.isActiveSessionLocked(active) {
		a.clientMu.Unlock()
		nextCancel()
		_ = nextSess.Close()
		return nil
	}
	active.bankRetiredSessionLocked(oldSess, retireStats)
	newPort := nextSess.LocalPort()
	newStreamPort := nextSess.LocalStreamPort()
	active.sess = nextSess
	active.tunnelCtx = nextCtx
	active.tunnelCancel = nil // Owned by shared tunnel pool
	if !hasStableRdpLn {
		active.localPort = newPort
	}
	active.localStreamPort = newStreamPort
	active.preferredRoute = prefRoute
	active.preferredAddr = prefAddr
	active.lastSwitchAt = time.Now()
	active.lastError = ""
	active.hostUpdating = false
	active.hostUpdatingConfirmed = false
	active.hostUpdatingSince = time.Time{}
	active.hostUpdatingSettle = time.Time{}
	active.hostUpdatingOnlineSince = time.Time{}
	active.hostUpdatingOnlineTries = 0
	active.hostUpdatingPrevSeenMs = -1
	active.lastUpdateProbeAt = time.Time{}
	active.sessionEnded = false
	active.sessionEndedReason = ""
	active.sessionEndedBy = ""
	active.resetReconnectStateLocked()
	active.setTransientNoticeLocked(notice, 4*time.Second)
	targetRdpPort := active.localPort
	bridge := active.viewerBridge
	fwdHub := active.fwdHub
	hasStandalonePF := a.hasStandalonePortForwardLocked(profile.ID)
	fileHub := active.fileHub
	a.clientMu.Unlock()

	oldSlotCancel := a.adoptSessionIntoSharedPool(profile, oldSess, nextSess, nextCtx, nextCancel, holderDesktop)

	if oldHealthy {
		// Swap completed cleanly; now drop superseded QUIC tunnel and its proxied TCP sockets
		// so MsTscAx reconnects onto the already-ready nextSess in 0ms over stable localPort.
		active.closeRdpConnsForSession(oldSess)
		if oldSlotCancel != nil {
			oldSlotCancel()
		}
		if oldCancel != nil {
			oldCancel()
		}
		if oldSess != nil {
			_ = oldSess.Close()
		}
	} else if oldSlotCancel != nil {
		oldSlotCancel()
	}
	if !hasStandalonePF && fwdHub != nil {
		nextSess.SetForwardHub(fwdHub)
		fwdHub.AttachSession(nextSess)
	}
	if fileHub != nil {
		nextSess.SetFileHub(fileHub)
		fileHub.AttachConn(nextSess.QUICConn(), "client:"+profile.ID, profile.Name)
	}

	if bridge != nil {
		if profile.SessionProtocol == SessionProtocolDirectStream {
			if newStreamPort > 0 {
				bridge.SendReconnect("127.0.0.1", newStreamPort)
			}
		} else if targetRdpPort > 0 {
			bridge.SendReconnect("127.0.0.1", targetRdpPort)
		}
		bridge.SendStats(a.buildSessionViewSnapshot(active))
	}
	return nil
}

func normalizeDesktopSessionEndedReason(reason string) string {
	switch strings.ToLower(strings.TrimSpace(reason)) {
	case tunnel.SessionEndedReasonTakenOver:
		return tunnel.SessionEndedReasonTakenOver
	case tunnel.SessionEndedReasonConsentRejected:
		return tunnel.SessionEndedReasonConsentRejected
	case tunnel.SessionEndedReasonConsentTimeout:
		return tunnel.SessionEndedReasonConsentTimeout
	case tunnel.SessionEndedReasonHostLocked:
		return tunnel.SessionEndedReasonHostLocked
	case tunnel.SessionEndedReasonControlDenied:
		return tunnel.SessionEndedReasonControlDenied
	case tunnel.SessionEndedReasonIdleAccessDenied:
		return tunnel.SessionEndedReasonIdleAccessDenied
	case tunnel.SessionEndedReasonHostHeadless:
		return tunnel.SessionEndedReasonHostHeadless
	case tunnel.SessionEndedReasonPeerUnpaired:
		return tunnel.SessionEndedReasonPeerUnpaired
	default:
		return tunnel.SessionEndedReasonKicked
	}
}

func formatDesktopSessionEndedNotice(reason, by string) string {
	cleanBy := strings.TrimSpace(by)
	switch normalizeDesktopSessionEndedReason(reason) {
	case tunnel.SessionEndedReasonTakenOver:
		if cleanBy != "" {
			return fmt.Sprintf("当前远控已被 %s 接管", cleanBy)
		}
		return "当前远控已被其他设备接管"
	case tunnel.SessionEndedReasonConsentRejected:
		if cleanBy != "" {
			return fmt.Sprintf("%s 拒绝了屏幕共享授权", cleanBy)
		}
		return "对方拒绝了屏幕共享授权"
	case tunnel.SessionEndedReasonConsentTimeout:
		if cleanBy != "" {
			return fmt.Sprintf("等待 %s 确认屏幕共享超时", cleanBy)
		}
		return "等待对方确认屏幕共享超时"
	case tunnel.SessionEndedReasonHostLocked:
		if cleanBy != "" {
			return fmt.Sprintf("%s 已锁屏，无法启用屏幕共享", cleanBy)
		}
		return "被控端已锁屏，无法启用屏幕共享"
	case tunnel.SessionEndedReasonControlDenied:
		if cleanBy != "" {
			return fmt.Sprintf("%s 未允许你控制此设备", cleanBy)
		}
		return "对方未允许你控制此设备"
	case tunnel.SessionEndedReasonIdleAccessDenied:
		return "对方未开启“允许未远控本机时查看文件或转发端口”"
	case tunnel.SessionEndedReasonTerminalDenied:
		return "对方未开启“允许未远控本机时使用终端”"
	case tunnel.SessionEndedReasonHostHeadless:
		if cleanBy != "" {
			return fmt.Sprintf("%s 当前为无桌面仅被控模式，请使用远程终端、文件传输或端口映射", cleanBy)
		}
		return "对方当前为无桌面仅被控模式，请使用远程终端、文件传输或端口映射"
	case tunnel.SessionEndedReasonPeerUnpaired:
		if cleanBy != "" {
			return fmt.Sprintf("%s 已解除与本机的配对，连接已断开", cleanBy)
		}
		return "对方已解除与本机的配对，连接已断开"
	default:
		if cleanBy != "" {
			return fmt.Sprintf("当前远控已被 %s 远程断开", cleanBy)
		}
		return "当前远控已被远程断开"
	}
}

func (a *App) enterSessionEnded(active *activeClientSession, reason, by string) {
	if active == nil {
		return
	}
	cleanReason := normalizeDesktopSessionEndedReason(reason)
	cleanBy := tunnel.SanitizeDeviceName(by)
	msg := formatDesktopSessionEndedNotice(cleanReason, cleanBy)

	a.clientMu.Lock()
	if !a.isActiveSessionLocked(active) {
		a.clientMu.Unlock()
		return
	}
	active.sessionEnded = true
	active.sessionEndedReason = cleanReason
	active.sessionEndedBy = cleanBy
	active.hostUpdating = false
	active.hostUpdatingSince = time.Time{}
	active.hostUpdatingSettle = time.Time{}
	active.lastUpdateProbeAt = time.Time{}
	active.resetReconnectStateLocked()
	active.lastError = ""
	active.setTransientNoticeLocked(msg, 0)
	oldSess := active.sess
	oldCancel := active.tunnelCancel
	active.sess = nil
	active.tunnelCtx = nil
	active.tunnelCancel = nil
	bridge := active.viewerBridge
	a.clientMu.Unlock()

	if oldCancel != nil {
		oldCancel()
	}
	if oldSess != nil {
		_ = oldSess.Close()
		active.closeRdpConnsForSession(oldSess)
	}
	if bridge != nil {
		bridge.SendSessionEnded(cleanReason, cleanBy, msg)
		bridge.SendStats(a.buildSessionViewSnapshot(active))
	}
}

type KickRemoteHostSessionResult struct {
	KickedCount int                           `json:"kickedCount"`
	Controllers []tunnel.RemoteControllerInfo `json:"controllers"`
	Snapshot    RemoteClientSnapshot          `json:"snapshot"`
}

func (a *App) KickRemoteHostSession(profileID string, sessionID string) (KickRemoteHostSessionResult, error) {
	profileID = strings.TrimSpace(profileID)
	sessionID = strings.TrimSpace(sessionID)
	if profileID == "" {
		return KickRemoteHostSessionResult{}, errors.New("未指定远端设备")
	}
	if a.isProfileControlDenied(profileID) {
		return KickRemoteHostSessionResult{}, errors.New("对方未允许你控制此设备")
	}

	stateDir := a.resolveClientStateDir()
	profilesPath := filepath.Join(stateDir, clientProfilesFileName)
	a.clientMu.Lock()
	profiles, loadErr := loadRemoteProfilesFromPath(profilesPath)
	a.clientMu.Unlock()
	if loadErr != nil {
		return KickRemoteHostSessionResult{}, loadErr
	}
	var target *RemoteHostProfile
	for i := range profiles {
		if profiles[i].ID == profileID {
			cp := profiles[i]
			target = &cp
			break
		}
	}
	if target == nil {
		return KickRemoteHostSessionResult{}, errors.New("未找到指定的远端设备配置")
	}
	norm := normalizeRemoteProfile(*target)
	if norm.TransportMode == TransportDirectTCP {
		return KickRemoteHostSessionResult{}, errors.New("RDP 直连模式不支持远程控制状态管理")
	}
	if (norm.TunnelServer == "" && len(norm.RelayServers) == 0) || norm.TunnelToken == "" {
		return KickRemoteHostSessionResult{}, errors.New("请先完善中转服务器地址和房间密钥")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2600*time.Millisecond)
	defer cancel()
	res, err := tunnel.KickRemoteSession(ctx, tunnel.KickRemoteSessionRequest{
		ServerAddr:      tunnel.MergeJNIServerAddr(norm.TunnelServer, norm.TunnelPort),
		RelayServers:    append([]tunnel.RelayServerEntry(nil), norm.RelayServers...),
		Room:            norm.TunnelRoom,
		Token:           norm.TunnelToken,
		ServerToken:     norm.TunnelServerToken,
		PeerFingerprint: norm.PeerCertFingerprint,
		IdentityDir:     stateDir,
		SessionID:       sessionID,
		DeviceName:      tunnel.DefaultHostDisplayName(),
	})
	if err != nil {
		return KickRemoteHostSessionResult{}, err
	}

	localFP, _ := a.loadClientIdentityCached(stateDir)
	a.hostStateMu.Lock()
	a.ensureHostStatusesLoadedLocked(stateDir, localFP)
	if a.hostStatuses == nil {
		a.hostStatuses = make(map[string]RemoteHostLiveStatus)
	}
	cur := a.hostStatuses[profileID]
	cur.ProfileID = profileID
	cur.Online = true
	cur.Probed = true
	cur.ProbedAtMs = time.Now().UnixMilli()
	cur.ActiveControllers = visibleControllersForDesktopHost(res.Controllers, localFP, false)
	a.hostStatuses[profileID] = cur
	persistCopy := cloneHostStatusesMap(a.hostStatuses)
	a.hostStateMu.Unlock()
	_ = saveHostStatusesCacheAtomic(hostStatusesCacheFilePath(stateDir), persistCopy, localFP)

	snap, snapErr := a.GetRemoteClientSnapshot()
	if snapErr != nil {
		return KickRemoteHostSessionResult{}, snapErr
	}
	ctrls := res.Controllers
	if ctrls == nil {
		ctrls = []tunnel.RemoteControllerInfo{}
	}
	return KickRemoteHostSessionResult{
		KickedCount: res.KickedCount,
		Controllers: ctrls,
		Snapshot:    snap,
	}, nil
}

func (a *App) enterHostUpdating(active *activeClientSession) {
	if active == nil {
		return
	}
	a.clientMu.Lock()
	if !a.isActiveSessionLocked(active) {
		a.clientMu.Unlock()
		return
	}
	now := time.Now()
	if !active.hostUpdating {
		active.hostUpdating = true
		active.hostUpdatingConfirmed = false
		active.hostUpdatingSince = now
		active.hostUpdatingSettle = now.Add(2000 * time.Millisecond)
		active.hostUpdatingOnlineSince = time.Time{}
		active.hostUpdatingOnlineTries = 0
		active.hostUpdatingPrevSeenMs = -1
		active.lastUpdateProbeAt = time.Time{}
	}
	active.lastError = ""
	active.resetReconnectStateLocked()
	active.setTransientNoticeLocked("更新完成后将自动重连", 0)
	oldSess := active.sess
	oldCancel := active.tunnelCancel
	active.sess = nil
	active.tunnelCtx = nil
	active.tunnelCancel = nil
	bridge := active.viewerBridge
	notice := active.lastNotice
	waitSec := int(now.Sub(active.hostUpdatingSince).Seconds())
	a.clientMu.Unlock()

	if oldCancel != nil {
		oldCancel()
	}
	if oldSess != nil {
		_ = oldSess.Close()
		active.closeRdpConnsForSession(oldSess)
	}
	if bridge != nil {
		bridge.SendHostUpdating(waitSec, notice)
		bridge.SendStats(a.buildSessionViewSnapshot(active))
	}
}

type desktopRecoveryDialPolicy struct {
	HostConfirmedOnline   bool
	PunchTimeout          time.Duration
	DialTimeout           time.Duration
	MaxTotalTimeout       time.Duration
	SkipUnreachableRelays bool
}

const (
	desktopStaleRegisterClockSkew = 1500 * time.Millisecond
	desktopServerRegistrationTTL  = 62 * time.Second
)

func resolveDesktopRecoveryDialPolicy(
	profile RemoteHostProfile,
	res tunnel.HostProbeResult,
	elapsedSinceStart time.Duration,
	refreshedHeartbeat bool,
) desktopRecoveryDialPolicy {
	registeredAfterUpdateStart := elapsedSinceStart > desktopStaleRegisterClockSkew &&
		time.Duration(res.HostLastSeenMs)*time.Millisecond+desktopStaleRegisterClockSkew < elapsedSinceStart
	confirmedOnline := res.LatencyMs > 0 ||
		res.ProbeRoute == "lan" ||
		res.ProbeRoute == "relay" ||
		refreshedHeartbeat ||
		registeredAfterUpdateStart ||
		elapsedSinceStart >= desktopServerRegistrationTTL
	if !confirmedOnline {
		return desktopRecoveryDialPolicy{
			HostConfirmedOnline:   false,
			PunchTimeout:          1100 * time.Millisecond,
			DialTimeout:           1500 * time.Millisecond,
			MaxTotalTimeout:       3200 * time.Millisecond,
			SkipUnreachableRelays: true,
		}
	}
	mode := strings.ToUpper(strings.TrimSpace(profile.TransportMode))
	maxTotal := 5000 * time.Millisecond
	if mode != TransportRelayOnly && profile.AggressivePunch {
		maxTotal = 16000 * time.Millisecond
	}
	return desktopRecoveryDialPolicy{
		HostConfirmedOnline:   true,
		PunchTimeout:          1600 * time.Millisecond,
		DialTimeout:           2800 * time.Millisecond,
		MaxTotalTimeout:       maxTotal,
		SkipUnreachableRelays: false,
	}
}

func computeDesktopReconnectBackoff(attempt int) time.Duration {
	switch {
	case attempt <= 1:
		return 1 * time.Second
	case attempt == 2:
		return 2 * time.Second
	case attempt == 3:
		return 5 * time.Second
	case attempt == 4:
		return 10 * time.Second
	case attempt == 5:
		return 15 * time.Second
	default:
		return 30 * time.Second
	}
}

func resolveDesktopTransientReconnectDialPolicy(profile RemoteHostProfile, attempt int, useFallback bool) desktopRecoveryDialPolicy {
	if attempt <= 0 && !useFallback {
		return desktopRecoveryDialPolicy{
			PunchTimeout:          1100 * time.Millisecond,
			DialTimeout:           1400 * time.Millisecond,
			MaxTotalTimeout:       3600 * time.Millisecond,
			SkipUnreachableRelays: true,
		}
	}
	mode := strings.ToUpper(strings.TrimSpace(profile.TransportMode))
	maxTotal := 5000 * time.Millisecond
	if mode != TransportRelayOnly && profile.AggressivePunch {
		maxTotal = 16000 * time.Millisecond
	}
	return desktopRecoveryDialPolicy{
		PunchTimeout:          1600 * time.Millisecond,
		DialTimeout:           2800 * time.Millisecond,
		MaxTotalTimeout:       maxTotal,
		SkipUnreachableRelays: false,
	}
}

func (a *App) probeSingleProfileForRecoveryResult(profile RemoteHostProfile) (tunnel.HostProbeResult, bool) {
	stateDir := a.resolveClientStateDir()
	target := tunnel.HostProbeTarget{
		ProfileID:               profile.ID,
		TransportMode:           profile.TransportMode,
		Host:                    profile.Host,
		Port:                    profile.Port,
		ServerAddr:              tunnel.MergeJNIServerAddr(profile.TunnelServer, profile.TunnelPort),
		RelayServers:            append([]tunnel.RelayServerEntry(nil), profile.RelayServers...),
		Room:                    profile.TunnelRoom,
		Token:                   profile.TunnelToken,
		ServerToken:             profile.TunnelServerToken,
		PeerFingerprint:         profile.PeerCertFingerprint,
		OverlayHintIPs:          append([]string(nil), profile.OverlayHintIPs...),
		ForceOverlayScan:        true,
		DisableOverlayDiscovery: !tunnel.IsOverlayDiscoveryEnabled(),
		IdentityDir:             stateDir,
	}
	probeFn := a.hostProbeFn
	if probeFn == nil {
		probeFn = tunnel.ProbeRemoteHosts
	}
	pCtx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	results := probeFn(pCtx, []tunnel.HostProbeTarget{target})
	if len(results) == 0 {
		return tunnel.HostProbeResult{}, false
	}
	return results[0], results[0].Online
}

func (a *App) probeSingleProfileForRecovery(profile RemoteHostProfile) bool {
	_, ok := a.probeSingleProfileForRecoveryResult(profile)
	return ok
}

func splitManualHintIPs(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n' || r == '\r'
	})
	return tunnel.NormalizeManualHintIPs(parts, 0)
}

func mergeOverlayHintIPLists(preferred []string, existing []string) []string {
	if len(preferred) == 0 && len(existing) == 0 {
		return nil
	}
	combined := make([]string, 0, len(preferred)+len(existing))
	combined = append(combined, preferred...)
	combined = append(combined, existing...)
	return tunnel.NormalizeOverlayHintIPs(combined, 0)
}

func (a *App) monitorClientSession(ctx context.Context, active *activeClientSession) {
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()

	tickCount := 0
	for {
		forceRetry := false
		var qDone <-chan struct{}
		a.clientMu.Lock()
		if a.isActiveSessionLocked(active) && !active.sessionEnded && !active.hostUpdating && active.sess != nil {
			if qc := active.sess.QUICConn(); qc != nil && qc.Context().Err() == nil {
				qDone = qc.Context().Done()
			}
		}
		a.clientMu.Unlock()

		a.clientMu.Lock()
		isUpdatingNow := a.isActiveSessionLocked(active) && active.hostUpdating && !active.sessionEnded
		inFlightNow := active.recoveryInFlight.Load()
		a.clientMu.Unlock()

		var fastPollCh <-chan time.Time
		var fastTimer *time.Timer
		if isUpdatingNow && !inFlightNow {
			fastTimer = time.NewTimer(400 * time.Millisecond)
			fastPollCh = fastTimer.C
		}

		select {
		case <-ctx.Done():
			if fastTimer != nil {
				fastTimer.Stop()
			}
			return
		case <-active.retryNotifyCh:
			forceRetry = true
		case <-qDone:
		case <-fastPollCh:
		case <-ticker.C:
			tickCount++
		}
		if fastTimer != nil {
			fastTimer.Stop()
		}

		a.clientMu.Lock()
		if !a.isActiveSessionLocked(active) {
			a.clientMu.Unlock()
			return
		}
		sess := active.sess
		profile := active.profile
		lastSwitch := active.lastSwitchAt
		prefRoute := active.preferredRoute
		prefAddr := active.preferredAddr
		bridge := active.viewerBridge
		reconnecting := active.reconnecting
		nextReconnectAt := active.nextReconnectAt
		lastForceRetryAt := active.lastForceRetryAt
		updating := active.hostUpdating
		updatingConfirmed := active.hostUpdatingConfirmed
		updatingSince := active.hostUpdatingSince
		settleUntil := active.hostUpdatingSettle
		updatingOnlineSince := active.hostUpdatingOnlineSince
		updatingOnlineTries := active.hostUpdatingOnlineTries
		lastProbeAt := active.lastUpdateProbeAt
		ended := active.sessionEnded
		endedReason := active.sessionEndedReason
		endedBy := active.sessionEndedBy
		a.clientMu.Unlock()

		if ended {
			if !forceRetry {
				continue
			}
			if active.recoveryInFlight.CompareAndSwap(false, true) {
				go func(prefR, prefA, prevReason, prevBy string) {
					defer active.recoveryInFlight.Store(false)
					rErr := a.rebuildActiveTunnelWithOptions(
						active,
						prefR,
						prefA,
						"已重新接管远控会话",
						1100*time.Millisecond,
						1400*time.Millisecond,
						3600*time.Millisecond,
						false,
					)
					if rErr != nil && (prefR != "" || prefA != "") {
						rErr = a.rebuildActiveTunnelWithOptions(
							active,
							"",
							"",
							"已重新接管远控会话",
							1100*time.Millisecond,
							1500*time.Millisecond,
							4000*time.Millisecond,
							false,
						)
					}
					if rErr != nil {
						errMsg := "重新接管失败：" + rErr.Error()
						a.clientMu.Lock()
						if a.isActiveSessionLocked(active) {
							active.sessionEnded = true
							active.setTransientNoticeLocked(errMsg, 0)
						}
						curBridge := active.viewerBridge
						a.clientMu.Unlock()
						if curBridge != nil {
							curBridge.SendSessionEnded(prevReason, prevBy, errMsg)
							curBridge.SendStats(a.buildSessionViewSnapshot(active))
						}
					}
				}(active.preferredRoute, active.preferredAddr, endedReason, endedBy)
			}
			continue
		}

		if updating {
			waitSec := 0
			if !updatingSince.IsZero() {
				waitSec = int(time.Since(updatingSince).Seconds())
				if waitSec < 0 {
					waitSec = 0
				}
			}
			timedOut := !updatingSince.IsZero() && time.Since(updatingSince) >= 5*time.Minute
			onlineTimedOut := updatingConfirmed &&
				!updatingOnlineSince.IsZero() &&
				updatingOnlineTries >= 3 &&
				!active.recoveryInFlight.Load() &&
				time.Since(updatingOnlineSince) >= 75*time.Second
			msg := "更新完成后将自动重连"
			if updatingConfirmed {
				msg = "服务已上线，正在重新连接"
			}
			if (timedOut || onlineTimedOut) && !forceRetry {
				msg = "等待超时，请点击重试"
				if onlineTimedOut {
					msg = "服务已上线，但自动重连超时，请点击立即重试"
				}
				a.clientMu.Lock()
				if a.isActiveSessionLocked(active) {
					active.lastError = msg
				}
				a.clientMu.Unlock()
				if bridge != nil {
					bridge.SendHostUpdating(waitSec, msg)
				}
				continue
			}

			a.clientMu.Lock()
			if a.isActiveSessionLocked(active) {
				active.lastError = ""
				active.setTransientNoticeLocked(msg, 0)
			}
			a.clientMu.Unlock()
			if bridge != nil {
				bridge.SendHostUpdating(waitSec, msg)
			}

			now := time.Now()
			if (forceRetry || (now.After(settleUntil) && (lastProbeAt.IsZero() || now.Sub(lastProbeAt) >= 400*time.Millisecond))) &&
				active.recoveryInFlight.CompareAndSwap(false, true) {
				a.clientMu.Lock()
				if a.isActiveSessionLocked(active) {
					active.lastUpdateProbeAt = now
					if forceRetry {
						active.hostUpdatingSince = now
						if !active.hostUpdatingOnlineSince.IsZero() {
							active.hostUpdatingOnlineSince = now
						}
						active.hostUpdatingOnlineTries = 0
					}
				}
				a.clientMu.Unlock()

				go func(p RemoteHostProfile, bypassProbe bool) {
					defer active.recoveryInFlight.Store(false)
					var probeRes tunnel.HostProbeResult
					online := bypassProbe
					if !bypassProbe {
						probeRes, online = a.probeSingleProfileForRecoveryResult(p)
					}
					if !online {
						a.clientMu.Lock()
						if a.isActiveSessionLocked(active) {
							active.hostUpdatingConfirmed = false
							active.hostUpdatingOnlineSince = time.Time{}
							active.hostUpdatingOnlineTries = 0
							active.hostUpdatingPrevSeenMs = -1
							active.setTransientNoticeLocked("更新完成后将自动重连", 0)
						}
						curBridge := active.viewerBridge
						waitS := 0
						if !active.hostUpdatingSince.IsZero() {
							waitS = int(time.Since(active.hostUpdatingSince).Seconds())
						}
						a.clientMu.Unlock()
						if curBridge != nil {
							curBridge.SendHostUpdating(waitS, "更新完成后将自动重连")
						}
						return
					}

					a.clientMu.Lock()
					prevSeen := active.hostUpdatingPrevSeenMs
					curSeen := probeRes.HostLastSeenMs
					if curSeen > 0 {
						active.hostUpdatingPrevSeenMs = curSeen
					}
					refreshed := prevSeen > 0 && curSeen > 0 && curSeen < prevSeen
					elapsedSinceStart := time.Duration(0)
					if !active.hostUpdatingSince.IsZero() {
						elapsedSinceStart = time.Since(active.hostUpdatingSince)
						if elapsedSinceStart < 0 {
							elapsedSinceStart = 0
						}
					}
					a.clientMu.Unlock()

					policy := resolveDesktopRecoveryDialPolicy(p, probeRes, elapsedSinceStart, refreshed)
					if bypassProbe {
						policy = resolveDesktopRecoveryDialPolicy(p, tunnel.HostProbeResult{Online: true}, 0, true)
					}

					var curBridge *viewerSessionBridge
					waitS := 0
					a.clientMu.Lock()
					if a.isActiveSessionLocked(active) {
						if policy.HostConfirmedOnline {
							active.hostUpdatingConfirmed = true
							active.hostUpdatingOnlineTries++
							if active.hostUpdatingOnlineSince.IsZero() {
								active.hostUpdatingOnlineSince = time.Now()
							}
							active.setTransientNoticeLocked("服务已上线，正在重新连接", 0)
							curBridge = active.viewerBridge
							if !active.hostUpdatingSince.IsZero() {
								waitS = int(time.Since(active.hostUpdatingSince).Seconds())
							}
						}
					}
					a.clientMu.Unlock()
					if curBridge != nil {
						curBridge.SendHostUpdating(waitS, "服务已上线，正在重新连接")
					}

					_ = a.rebuildActiveTunnelWithOptions(
						active,
						"",
						"",
						"被控端更新完成，已自动恢复远控连接",
						policy.PunchTimeout,
						policy.DialTimeout,
						policy.MaxTotalTimeout,
						policy.SkipUnreachableRelays,
					)
					a.clientMu.Lock()
					if a.isActiveSessionLocked(active) {
						active.lastUpdateProbeAt = time.Now()
					}
					a.clientMu.Unlock()
				}(profile, forceRetry)
			}
			continue
		}

		var st tunnel.TunnelStatus
		if sess != nil {
			st = sess.Status()
			if st.SessionEndedReason != "" {
				a.enterSessionEnded(active, st.SessionEndedReason, st.SessionEndedBy)
				continue
			}
			if endR, endB := sess.SessionEnded(); endR != "" {
				a.enterSessionEnded(active, endR, endB)
				continue
			}
		}
		if sess == nil || !st.Connected {
			if sess != nil && st.HostUpdating {
				a.enterHostUpdating(active)
				continue
			}
			now := time.Now()
			shouldAttempt := false
			if forceRetry {
				if lastForceRetryAt.IsZero() || now.Sub(lastForceRetryAt) >= 1800*time.Millisecond {
					shouldAttempt = true
				}
			} else if nextReconnectAt.IsZero() || !now.Before(nextReconnectAt) {
				shouldAttempt = true
			}

			if !reconnecting || tickCount%2 == 0 || shouldAttempt {
				var (
					viewSnap  RemoteClientSessionView
					sendStats bool
				)
				a.clientMu.Lock()
				if a.isActiveSessionLocked(active) {
					active.reconnecting = true
					active.setTransientNoticeLocked("网络波动，正在尝试恢复", 6*time.Second)
					if bridge != nil {
						viewSnap = a.buildSessionViewForSessionLocked(active)
						sendStats = true
					}
				}
				a.clientMu.Unlock()
				if sendStats {
					bridge.SendStats(viewSnap)
				}
			}
			if shouldAttempt && active.recoveryInFlight.CompareAndSwap(false, true) {
				a.clientMu.Lock()
				if !a.isActiveSessionLocked(active) {
					a.clientMu.Unlock()
					active.recoveryInFlight.Store(false)
					return
				}
				attemptIdx := active.reconnectAttempts
				active.reconnecting = true
				if forceRetry {
					active.lastForceRetryAt = now
				}
				a.clientMu.Unlock()

				go func(curSess *tunnel.ClientSession, curProf RemoteHostProfile, prefR, prefA string, attempt int, isForced bool) {
					defer active.recoveryInFlight.Store(false)
					if curSess != nil {
						if endR, endB := curSess.SessionEnded(); endR != "" {
							a.enterSessionEnded(active, endR, endB)
							return
						}
					}
					policy := resolveDesktopTransientReconnectDialPolicy(curProf, attempt, isForced)
					rErr := a.rebuildActiveTunnelWithOptions(
						active,
						prefR,
						prefA,
						"隧道连接中断，已自动重建传输链路",
						policy.PunchTimeout,
						policy.DialTimeout,
						policy.MaxTotalTimeout,
						policy.SkipUnreachableRelays,
					)
					if rErr != nil && curSess != nil {
						if endR, endB := curSess.SessionEnded(); endR != "" {
							a.enterSessionEnded(active, endR, endB)
							return
						}
						if curSess.IsHostUpdating() {
							a.enterHostUpdating(active)
							return
						}
					}
					if rErr != nil && (prefR != "" || prefA != "") {
						fallbackPolicy := resolveDesktopTransientReconnectDialPolicy(curProf, attempt+1, true)
						rErr = a.rebuildActiveTunnelWithOptions(
							active,
							"",
							"",
							"隧道连接中断，已自动重建传输链路",
							fallbackPolicy.PunchTimeout,
							fallbackPolicy.DialTimeout,
							fallbackPolicy.MaxTotalTimeout,
							fallbackPolicy.SkipUnreachableRelays,
						)
					}
					if rErr != nil {
						a.clientMu.Lock()
						replaced := active.sess != nil && active.sess != curSess
						stillActive := a.isActiveSessionLocked(active) && !active.hostUpdating && !active.sessionEnded && !replaced
						if stillActive {
							active.reconnecting = true
							active.reconnectAttempts++
							active.nextReconnectAt = time.Now().Add(computeDesktopReconnectBackoff(active.reconnectAttempts))
						}
						a.clientMu.Unlock()
					}
				}(sess, profile, prefRoute, prefAddr, attemptIdx, forceRetry)
			}
			continue
		}
		if forceRetry && active.recoveryInFlight.CompareAndSwap(false, true) {
			go func() {
				defer active.recoveryInFlight.Store(false)
				a.clientMu.Lock()
				tooSoon := !active.lastForceRetryAt.IsZero() && time.Since(active.lastForceRetryAt) < 1800*time.Millisecond
				if !tooSoon {
					active.lastForceRetryAt = time.Now()
				}
				targetPort := active.localPort
				if profile.SessionProtocol == SessionProtocolDirectStream && active.localStreamPort > 0 {
					targetPort = active.localStreamPort
				}
				a.clientMu.Unlock()
				if tooSoon && bridge != nil && targetPort > 0 {
					bridge.SendReconnect("127.0.0.1", targetPort)
					return
				}
				_ = a.rebuildActiveTunnelWithOptions(
					active,
					active.preferredRoute,
					active.preferredAddr,
					"已重新建立串流传输链路",
					1100*time.Millisecond,
					1500*time.Millisecond,
					4000*time.Millisecond,
					false,
				)
			}()
			continue
		}

		if tickCount%2 != 0 {
			continue
		}

		if bridge != nil {
			bridge.SendStats(a.buildSessionViewSnapshot(active))
		}

		isRelayTarget := strings.HasPrefix(strings.ToLower(strings.TrimSpace(st.RecommendedRoute)), "relay")
		if profile.TransportMode == TransportP2PFirst &&
			(profile.AutoSwitchRelay || !isRelayTarget) &&
			st.SuggestSwitch &&
			st.RecommendedRoute != "" &&
			time.Since(lastSwitch) >= 20*time.Second {
			reason := st.SwitchReason
			if reason == "" {
				reason = "检测到更优传输链路，已自动切换"
			}
			_ = a.rebuildActiveTunnel(active, st.RecommendedRoute, st.RecommendedAddr, reason)
		}
	}
}

func (a *App) watchRdpProcessExit(active *activeClientSession, cmd *exec.Cmd) {
	_ = cmd.Wait()
	a.clientMu.Lock()
	shouldCleanup := a.isActiveSessionLocked(active) && active.rdpCmd == cmd
	if shouldCleanup {
		_ = a.detachActiveSessionLocked(active)
	}
	a.clientMu.Unlock()

	if shouldCleanup {
		a.teardownClientSession(active, false)
	}
}

func (a *App) teardownClientSession(active *activeClientSession, killProcess bool) {
	if active == nil {
		return
	}
	a.clientMu.Lock()
	if active.closed {
		a.clientMu.Unlock()
		return
	}
	_ = a.detachActiveSessionLocked(active)
	active.closed = true
	monCancel := active.monitorCancel
	tunCancel := active.tunnelCancel
	sess := active.sess
	rdpLn := active.localRdpLn
	active.localRdpLn = nil
	cmd := active.rdpCmd
	rdpPath := active.rdpFilePath
	credTarget := active.credTarget
	bridge := active.viewerBridge
	fwdHub := active.fwdHub
	active.fwdHub = nil
	fileHub := active.fileHub
	active.fileHub = nil
	profileID := active.profile.ID
	forceCloseTunnel := a.quitting.Load() || (active.sessionEnded && active.sessionEndedReason != "")
	a.clientMu.Unlock()

	if rdpLn != nil {
		_ = rdpLn.Close()
	}
	if fwdHub != nil {
		if sess != nil && sess.ForwardHub() == fwdHub {
			sess.SetForwardHub(nil)
		}
		fwdHub.Close()
	}
	if fileHub != nil {
		if sess != nil && sess.FileHub() == fileHub {
			sess.SetFileHub(nil)
		}
		fileHub.Close()
	}
	active.closeRdpConnsForSession(nil)
	if monCancel != nil {
		monCancel()
	}
	if bridge != nil {
		bridge.Close()
	}
	if tunCancel != nil {
		tunCancel()
	}
	if sess != nil {
		a.releaseSharedTunnelHolder(profileID, sess, holderDesktop, forceCloseTunnel)
	}
	if killProcess && cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
	go a.refreshTrayLightweight()
	if rdpPath != "" {
		_ = os.Remove(rdpPath)
	}
	if credTarget != "" && strings.EqualFold(credTarget, "TERMSRV/127.0.0.1") {
		otherUsesCred := false
		a.clientMu.Lock()
		for _, s := range a.activeClients {
			if s != nil && !s.closed && strings.EqualFold(s.credTarget, credTarget) {
				otherUsesCred = true
				break
			}
		}
		a.clientMu.Unlock()
		if !otherUsesCred {
			DeleteTemporaryRdpCredential(credTarget)
		}
	}
	if pid := strings.TrimSpace(active.profile.ID); pid != "" {
		stateDir := a.resolveClientStateDir()
		localFP, _ := a.loadClientIdentityCached(stateDir)
		var persistCopy map[string]RemoteHostLiveStatus
		changed := false
		a.hostStateMu.Lock()
		if cur, ok := a.hostStatuses[pid]; ok && len(cur.ActiveControllers) > 0 {
			cur.ActiveControllers = filterCachedExternalControllersDesktop(cur.ActiveControllers, localFP)
			a.hostStatuses[pid] = cur
			persistCopy = cloneHostStatusesMap(a.hostStatuses)
			changed = true
		}
		a.hostStateMu.Unlock()
		if changed {
			_ = saveHostStatusesCacheAtomic(hostStatusesCacheFilePath(stateDir), persistCopy, localFP)
		}
	}
}

func (a *App) buildSessionViewsLocked() []RemoteClientSessionView {
	ordered := a.orderedActiveSessionsLocked()
	if len(ordered) == 0 {
		return []RemoteClientSessionView{}
	}
	out := make([]RemoteClientSessionView, 0, len(ordered))
	for _, s := range ordered {
		out = append(out, a.buildSessionViewForSessionLocked(s))
	}
	return out
}

func (a *App) buildSessionViewLocked() RemoteClientSessionView {
	return a.buildSessionViewForSessionLocked(a.primaryActiveSessionLocked())
}

func (a *App) buildSessionViewForSessionLocked(active *activeClientSession) RemoteClientSessionView {
	if active == nil || active.closed {
		return RemoteClientSessionView{Active: false}
	}
	view := RemoteClientSessionView{
		Active:             true,
		ProfileID:          active.profile.ID,
		ProfileName:        active.profile.Name,
		SessionProtocol:    active.profile.SessionProtocol,
		TransportMode:      active.profile.TransportMode,
		AutoSwitchRelay:    active.profile.AutoSwitchRelay,
		AggressivePunch:          active.profile.AggressivePunch,
		IdlePrewarmMode:          tunnel.NormalizeIdlePrewarmMode(active.profile.IdlePrewarmMode),
		PunchStrength:            tunnel.NormalizePunchStrength(active.profile.PunchStrength, active.profile.AggressivePunch),
		PunchStrengthUpdatedAtMs: active.profile.PunchStrengthUpdatedAtMs,
		TunnelServer:       active.profile.TunnelServer,
		TunnelPort:         active.profile.TunnelPort,
		TunnelRoom:         active.profile.TunnelRoom,
		HasTunnelToken:     strings.TrimSpace(active.profile.TunnelToken) != "",
		HasPassword:        strings.TrimSpace(active.profile.Password) != "",
		Host:               active.profile.Host,
		Port:               active.profile.Port,
		RelayPoolIDs:       append([]string(nil), active.profile.RelayPoolIDs...),
		LocalPort:          active.localPort,
		LocalStreamPort:    active.localStreamPort,
		RdpRunning:         active.rdpCmd != nil && active.rdpCmd.Process != nil && active.rdpCmd.ProcessState == nil,
		UsingBuiltIn:       active.usingBuiltIn,
		HostUpdating:       active.hostUpdating,
		SessionEnded:       active.sessionEnded,
		SessionEndedReason: active.sessionEndedReason,
		SessionEndedBy:     active.sessionEndedBy,
		StartedAtMs:        active.startedAtMs,
		LastNotice:      active.effectiveNoticeLocked(time.Now()),
		Error:           active.lastError,
		BytesSent:       active.closedBytesSent,
		BytesReceived:   active.closedBytesRecv,
		PortForwards:    append([]tunnel.PortForwardRule(nil), active.profile.PortForwards...),
	}
	if spfHub, ok := a.standalonePortForwardHubForProfileLocked(active.profile.ID); ok {
		view.PortForwardStatuses = spfHub.Statuses()
		view.ReverseForwardUnsupported = spfHub.ReverseForwardUnsupported()
		if spf := a.standalonePortForwards[active.profile.ID]; spf != nil && !spf.closed {
			view.PortForwards = append([]tunnel.PortForwardRule(nil), spf.profile.PortForwards...)
		}
	} else if active.fwdHub != nil {
		view.PortForwardStatuses = active.fwdHub.Statuses()
		view.ReverseForwardUnsupported = active.fwdHub.ReverseForwardUnsupported()
	}
	if active.hostUpdating && !active.hostUpdatingSince.IsZero() {
		sec := int(time.Since(active.hostUpdatingSince).Seconds())
		if sec < 0 {
			sec = 0
		}
		view.HostUpdatingWaitSec = sec
	}
	if active.rdpCmd != nil && active.rdpCmd.Process != nil {
		view.RdpPid = active.rdpCmd.Process.Pid
	}
	if active.profile.TransportMode == TransportDirectTCP {
		view.ModeLabel = "RDP 直连"
		p := active.profile.Port
		if active.profile.SessionProtocol == SessionProtocolDirectStream {
			p = active.profile.StreamPort
		}
		view.TargetEndpoint = fmt.Sprintf("%s:%d", active.profile.Host, p)
	} else if active.sess != nil {
		st := active.sess.Status()
		view.ModeLabel = st.ModeLabel
		view.ActiveRoute = st.ActiveRoute
		view.ActiveAddr = st.ActiveAddr
		view.ActiveFamily = st.ActiveFamily
		view.RemoteAddr = st.RemoteAddr
		if active.profile.SessionProtocol == SessionProtocolDirectStream {
			view.TargetEndpoint = fmt.Sprintf("127.0.0.1:%d", st.LocalStreamPort)
		} else if active.localPort > 0 {
			view.TargetEndpoint = fmt.Sprintf("127.0.0.1:%d", active.localPort)
		} else {
			view.TargetEndpoint = fmt.Sprintf("127.0.0.1:%d", st.LocalPort)
		}
		view.RttMs = st.RttMs
		view.MinRttMs = st.MinRttMs
		view.JitterMs = st.JitterMs
		view.LossPercent = st.LossPercent
		view.BytesSent += st.BytesSent
		view.BytesReceived += st.BytesReceived
		view.RelayDisabled = st.RelayDisabled
		view.CandidateStats = st.CandidateStats
		if active.fwdHub == nil && !a.hasStandalonePortForwardLocked(active.profile.ID) {
			view.PortForwardStatuses = st.PortForwardStatuses
			view.ReverseForwardUnsupported = st.ReverseForwardUnsupported
		}
		if st.PeerFingerprint != "" {
			view.PeerFingerprintShort = tunnel.ShortFingerprint(st.PeerFingerprint)
		} else if active.profile.PeerCertFingerprint != "" {
			view.PeerFingerprintShort = tunnel.ShortFingerprint(active.profile.PeerCertFingerprint)
		}
		if st.Error != "" && view.Error == "" {
			view.Error = st.Error
		}
	}
	return view
}

func (a *App) applyViewerPortForwards(rules []tunnel.PortForwardRule) error {
	a.clientMu.Lock()
	active := a.primaryActiveSessionLocked()
	a.clientMu.Unlock()
	return a.applyViewerPortForwardsForSession(active, rules)
}

func (a *App) applyViewerPortForwardsForSession(active *activeClientSession, rules []tunnel.PortForwardRule) error {
	if a == nil {
		return errors.New("app unavailable")
	}
	norm := tunnel.NormalizePortForwardRules(rules)
	if norm == nil {
		norm = []tunnel.PortForwardRule{}
	}
	if err := tunnel.ValidatePortForwardRules(norm); err != nil {
		a.clientMu.Lock()
		var bridge *viewerSessionBridge
		if a.isActiveSessionLocked(active) {
			bridge = active.viewerBridge
		}
		a.clientMu.Unlock()
		if bridge != nil {
			bridge.SendPortForwardsFailed(err.Error())
		}
		return err
	}

	a.clientMu.Lock()
	if !a.isActiveSessionLocked(active) {
		a.clientMu.Unlock()
		return errors.New("当前未在远控会话中")
	}
	profileID := active.profile.ID
	transport := active.profile.TransportMode
	hub := active.fwdHub
	if spfHub, ok := a.standalonePortForwardHubForProfileLocked(profileID); ok {
		hub = spfHub
	}
	sessFallback := active.sess
	bridge := active.viewerBridge
	if transport != TransportDirectTCP && (hub != nil || sessFallback != nil) {
		if cErr := a.checkStandaloneForwardPortConflictLocked(profileID, norm); cErr != nil {
			a.clientMu.Unlock()
			if bridge != nil {
				bridge.SendPortForwardsFailed(cErr.Error())
			}
			return cErr
		}
	}
	a.clientMu.Unlock()

	if transport == TransportDirectTCP || (hub == nil && sessFallback == nil) {
		err := errors.New("直连 TCP 模式未使用加密隧道，暂不支持端口映射")
		if bridge != nil {
			bridge.SendPortForwardsFailed(err.Error())
		}
		return err
	}

	if hub != nil {
		if err := hub.SetRules(norm); err != nil {
			if bridge != nil {
				bridge.SendPortForwardsFailed(err.Error())
			}
			return err
		}
	} else if _, err := sessFallback.SetPortForwardRules(norm); err != nil {
		if bridge != nil {
			bridge.SendPortForwardsFailed(err.Error())
		}
		return err
	}

	profilesPath := a.clientProfilesFilePath()
	a.clientMu.Lock()
	if a.isActiveSessionLocked(active) {
		active.profile.PortForwards = append([]tunnel.PortForwardRule(nil), norm...)
	}
	if spf := a.standalonePortForwards[profileID]; spf != nil && !spf.closed {
		spf.profile.PortForwards = append([]tunnel.PortForwardRule(nil), norm...)
	}
	profiles, loadErr := loadRemoteProfilesFromPath(profilesPath)
	if loadErr == nil {
		for i := range profiles {
			if profiles[i].ID == profileID {
				profiles[i].PortForwards = append([]tunnel.PortForwardRule(nil), norm...)
				profiles[i].UpdatedAtMs = time.Now().UnixMilli()
				break
			}
		}
		_ = saveRemoteProfilesAtomic(profilesPath, profiles)
	}
	curBridge := active.viewerBridge
	a.clientMu.Unlock()

	if curBridge != nil {
		curBridge.SendStats(a.buildSessionViewSnapshot(active))
	}
	return nil
}
