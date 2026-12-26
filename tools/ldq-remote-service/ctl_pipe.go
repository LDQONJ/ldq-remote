package tunnel

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

const (
	ControlPipeName     = `\\.\pipe\ldq-tunnel-ctl`
	StatusPipeName      = `\\.\pipe\ldq-tunnel-status`
	HostControlPipeName = `\\.\pipe\ldq-tunnel-host-ctl`
)

type PipeAction string

const (
	PipeActionPing            PipeAction = "ping"
	PipeActionGetStatus       PipeAction = "get_status"
	PipeActionApplyConfig     PipeAction = "apply_config"
	PipeActionRestartHost     PipeAction = "restart_host"
	PipeActionRestoreDisplays PipeAction = "restore_displays"
	PipeActionUnpinClient     PipeAction = "unpin_client"
	PipeActionRenameClient    PipeAction = "rename_client"
	PipeActionStartPairing    PipeAction = "start_pairing"
	PipeActionCancelPairing   PipeAction = "cancel_pairing"
	PipeActionGetPairing        PipeAction = "get_pairing"
	PipeActionSyncClients          PipeAction = "sync_clients"
	PipeActionSetClientControl      PipeAction = "set_client_control"
	PipeActionSetClientIdleAccess   PipeAction = "set_client_idle_access"
	PipeActionSetClientIdleTerminal PipeAction = "set_client_idle_terminal"
	PipeActionSetPeerPunchStrength  PipeAction = "set_peer_punch_strength"
	PipeActionTerminalKill          PipeAction = "terminal_kill"
	PipeActionTerminalRename        PipeAction = "terminal_rename"
	PipeActionTerminalReorder       PipeAction = "terminal_reorder"
	PipeActionAckPendingUnpairs PipeAction = "ack_pending_unpairs"
	PipeActionPairOutbound      PipeAction = "pair_outbound"
	PipeActionSyncLocalClientFP PipeAction = "sync_local_client_fp"
	PipeActionLaunchDesktopTray PipeAction = "launch_desktop_tray"
	PipeActionHostUpdating      PipeAction = "host_updating"
	PipeActionExtendStatus       PipeAction = "extend_status"
	PipeActionExtendConnect      PipeAction = "extend_connect"
	PipeActionExtendUpdate       PipeAction = "extend_update"
	PipeActionExtendDisconnect   PipeAction = "extend_disconnect"
	PipeActionFilePeers          PipeAction = "file_peers"
	PipeActionFileRoots          PipeAction = "file_roots"
	PipeActionFileList           PipeAction = "file_list"
	PipeActionFileMkdir          PipeAction = "file_mkdir"
	PipeActionFileRename         PipeAction = "file_rename"
	PipeActionFileDelete         PipeAction = "file_delete"
	PipeActionFileStartTransfer  PipeAction = "file_start_transfer"
	PipeActionFileCancelTransfer PipeAction = "file_cancel_transfer"
	PipeActionFileRetryTransfer  PipeAction = "file_retry_transfer"
	PipeActionFileClearTransfers         PipeAction = "file_clear_transfers"
	PipeActionFileTransfers              PipeAction = "file_transfers"
	PipeActionKickController             PipeAction = "kick_controller"
	PipeActionForwardSyncClientListeners PipeAction = "forward_sync_client_listeners"
	PipeActionForwardLoopTrace           PipeAction = "forward_loop_trace"
	PipeActionHeadlessPeersList          PipeAction = "headless_peers_list"
	PipeActionHeadlessPeerCreds          PipeAction = "headless_peer_creds"
	PipeActionHeadlessPeerManage         PipeAction = "headless_peer_manage"
	PipeActionHeadlessForwardStatus      PipeAction = "headless_forward_status"
	PipeActionHeadlessForwardOp          PipeAction = "headless_forward_op"
	PipeActionHeadlessMountStatus        PipeAction = "headless_mount_status"
	PipeActionHeadlessMountOp            PipeAction = "headless_mount_op"
)

type ExtendDeviceInfo struct {
	Fingerprint      string `json:"fingerprint"`
	ShortFingerprint string `json:"shortFingerprint"`
	Name             string `json:"name"`
	DeviceType       string `json:"deviceType,omitempty"`
	ScreenWidth      int    `json:"screenWidth"`
	ScreenHeight     int    `json:"screenHeight"`
	Transport        string `json:"transport"` // "lan" | "relay"
	Online           bool   `json:"online"`
	Connected        bool   `json:"connected"`
	LastSeenMs       int64  `json:"lastSeenMs,omitempty"`
}

type ExtendActiveSessionInfo struct {
	SessionID    string               `json:"sessionId"`
	DeviceFP     string               `json:"deviceFingerprint"`
	DeviceName   string               `json:"deviceName"`
	NativeWidth  int                  `json:"nativeWidth"`
	NativeHeight int                  `json:"nativeHeight"`
	Options      ExtendDisplayOptions `json:"options"`
	State        string               `json:"state"` // "inviting" | "connected"
	UpdatedAtMs  int64                `json:"updatedAtMs"`
}

type ExtendDisplayStatusReply struct {
	VDDInstalled     bool                     `json:"vddInstalled"`
	VDDDetail        string                   `json:"vddDetail,omitempty"`
	RemoteControlled bool                     `json:"remoteControlled,omitempty"`
	Placement        string                   `json:"placement"` // "right" | "left" | "top" | "bottom"
	Devices          []ExtendDeviceInfo       `json:"devices"`
	Active           *ExtendActiveSessionInfo `json:"active,omitempty"`
}

type PipeRequest struct {
	Action                   PipeAction            `json:"action"`
	Config                   *ServiceConfig        `json:"config,omitempty"`
	Fingerprint              string                `json:"fingerprint,omitempty"`
	ClientName               string                `json:"clientName,omitempty"`
	ClientDeviceType         string                `json:"clientDeviceType,omitempty"`
	UpdateDeviceType         bool                  `json:"updateDeviceType,omitempty"`
	AllowControl             bool                  `json:"allowControl,omitempty"`
	AllowIdleAccess          bool                  `json:"allowIdleAccess,omitempty"`
	AllowIdleTerminal        bool                  `json:"allowIdleTerminal,omitempty"`
	SkipTombstone            bool                  `json:"skipTombstone,omitempty"`
	Fingerprints             []string              `json:"fingerprints,omitempty"`
	MaxUnpairedAtMs          int64                 `json:"maxUnpairedAtMs,omitempty"`
	ClientFingerprint        string                `json:"clientFingerprint,omitempty"`
	PeerHostFingerprint      string                `json:"peerHostFingerprint,omitempty"`
	PunchStrength            string                `json:"punchStrength,omitempty"`
	PunchStrengthUpdatedAtMs int64                 `json:"punchStrengthUpdatedAtMs,omitempty"`
	PairRequest              *PairHostRequest      `json:"pairRequest,omitempty"`
	AllowPeerControlMe       bool                  `json:"allowPeerControlMe,omitempty"`
	ServerAddr               string                `json:"serverAddr,omitempty"`
	LogLines                 int                   `json:"logLines,omitempty"`
	ShowWindow               bool                  `json:"showWindow,omitempty"`
	PreserveEmptyToken       bool                  `json:"preserveEmptyToken,omitempty"`
	PreserveEmptyServerToken bool                  `json:"preserveEmptyServerToken,omitempty"`
	PreserveEmptyRelayAddrs  []string              `json:"preserveEmptyRelayAddrs,omitempty"`
	ExtendOptions            *ExtendDisplayOptions `json:"extendOptions,omitempty"`
	ExtendPlacement          string                `json:"extendPlacement,omitempty"`
	FileDirection            string                        `json:"fileDirection,omitempty"` // "upload" | "download"
	FileReq                  *FilePipeRequest              `json:"fileReq,omitempty"`
	SessionID                string                        `json:"sessionId,omitempty"`
	SessionIDs               []string                      `json:"sessionIds,omitempty"`
	Title                    string                        `json:"title,omitempty"`
	FwdSync                  *ForwardSyncListenersRequest  `json:"fwdSync,omitempty"`
	FwdTrace                 *ForwardLoopTraceRequest      `json:"fwdTrace,omitempty"`
	PeerSelector             string                        `json:"peerSelector,omitempty"`
	HeadlessPeerManage       *HeadlessPeerManageRequest    `json:"headlessPeerManage,omitempty"`
	HeadlessForwardOp        *HeadlessForwardOpRequest     `json:"headlessForwardOp,omitempty"`
	HeadlessMountOp          *HeadlessMountOpRequest       `json:"headlessMountOp,omitempty"`
}

type PipeResponse struct {
	OK               bool                        `json:"ok"`
	Error            string                      `json:"error,omitempty"`
	Status           *PipeStatusReply            `json:"status,omitempty"`
	Pairing          *PairingStatusReply         `json:"pairing,omitempty"`
	PairResult       *PairHostResult             `json:"pairResult,omitempty"`
	Extend           *ExtendDisplayStatusReply   `json:"extend,omitempty"`
	FileResp         *FilePipeResponse           `json:"fileResp,omitempty"`
	FwdResp          *ForwardLoopPipeResponse    `json:"fwdResp,omitempty"`
	HeadlessPeers    []HeadlessPeerSummary       `json:"headlessPeers,omitempty"`
	HeadlessPeer     *HeadlessPeerProfile        `json:"headlessPeer,omitempty"`
	HeadlessForwards []HeadlessForwardPeerStatus `json:"headlessForwards,omitempty"`
	HeadlessMounts   []HeadlessMountStatus       `json:"headlessMounts,omitempty"`
}

type AuthorizedClientInfo struct {
	Fingerprint         string `json:"fingerprint"`
	ShortFingerprint    string `json:"shortFingerprint"`
	Name                string `json:"name,omitempty"`
	DeviceType          string `json:"deviceType,omitempty"`          // Explicit type: "" (auto) | "pc" | "tablet" | "mobile"
	EffectiveDeviceType string `json:"effectiveDeviceType,omitempty"` // Resolved type: "pc" | "tablet" | "mobile"
	PairedAtMs          int64  `json:"pairedAtMs,omitempty"`
	LastSeenMs          int64  `json:"lastSeenMs,omitempty"`
	Source              string `json:"source"` // "static" | "pinned" | "both"
	ControlDenied       bool   `json:"controlDenied,omitempty"`
	IdleAccessDenied    bool   `json:"idleAccessDenied,omitempty"`
	IdleTerminalAllowed      bool   `json:"idleTerminalAllowed,omitempty"`
	PeerHostFingerprint      string `json:"peerHostFingerprint,omitempty"`
	PunchStrength            string `json:"punchStrength,omitempty"`
	PunchStrengthUpdatedAtMs int64  `json:"punchStrengthUpdatedAtMs,omitempty"`
}

type PipeStatusReply struct {
	PipeReachable         bool                      `json:"pipeReachable"`
	ServiceRunning        bool                      `json:"serviceRunning"`
	HostRunning           bool                      `json:"hostRunning"`
	RemoteControlled      bool                      `json:"remoteControlled,omitempty"`
	ActiveControllers     []RemoteControllerInfo    `json:"activeControllers,omitempty"`
	ActiveSessionID       uint32                    `json:"activeSessionId"`
	HostName              string                    `json:"hostName,omitempty"`
	StateDir              string                    `json:"stateDir"`
	ConfigPath            string                    `json:"configPath"`
	LogPath               string                    `json:"logPath"`
	HostFingerprint       string                    `json:"hostFingerprint"`
	HostShortFP           string                    `json:"hostShortFingerprint"`
	Config                ServiceConfig             `json:"config"`
	TokenConfigured       bool                      `json:"tokenConfigured,omitempty"`
	ServerTokenConfigured bool                      `json:"serverTokenConfigured,omitempty"`
	SecretsRedacted       bool                      `json:"secretsRedacted,omitempty"`
	AuthorizedClients     []AuthorizedClientInfo    `json:"authorizedClients"`
	PendingUnpairs        []PendingUnpairRecord     `json:"pendingUnpairs,omitempty"`
	Pairing               *PairingStatusReply       `json:"pairing,omitempty"`
	ExtendDisplay         *ExtendDisplayStatusReply `json:"extendDisplay,omitempty"`
	ActiveFilePeers        []FilePeerSummary           `json:"activeFilePeers,omitempty"`
	ActiveTerminalSessions []TerminalSessionInfo       `json:"activeTerminalSessions,omitempty"`
	HeadlessPeers          []HeadlessPeerSummary       `json:"headlessPeers,omitempty"`
	HeadlessForwards       []HeadlessForwardPeerStatus `json:"headlessForwards,omitempty"`
	HeadlessMounts         []HeadlessMountStatus       `json:"headlessMounts,omitempty"`
	RecentLogs             []string                    `json:"recentLogs"`
	LastHostExitCode      uint32                    `json:"lastHostExitCode"`
	UpdatedAtUnixMs       int64                     `json:"updatedAtUnixMs"`
}

type ControlPipeHandler interface {
	HandleControlPipeRequest(req PipeRequest) PipeResponse
}

func BuildAuthorizedClientList(cfg ServiceConfig) []AuthorizedClientInfo {
	staticSet := make(map[string]bool, len(cfg.AllowClients))
	for _, fp := range cfg.AllowClients {
		if norm := NormalizeFingerprint(fp); len(norm) == 64 {
			staticSet[norm] = true
		}
	}

	dynamicRecs := make(map[string]AuthorizedClientRecord)
	if cfg.StateDir != "" {
		store := NewTrustedClientStore(AuthorizedClientsFilePath(cfg.StateDir), nil)
		dynamicRecs = store.DynamicRecords()
	}

	seen := make(map[string]struct{}, len(staticSet)+len(dynamicRecs))
	order := make([]string, 0, len(staticSet)+len(dynamicRecs))
	for _, fp := range cfg.AllowClients {
		norm := NormalizeFingerprint(fp)
		if len(norm) == 64 {
			if _, ok := seen[norm]; !ok {
				seen[norm] = struct{}{}
				order = append(order, norm)
			}
		}
	}
	if cfg.StateDir != "" {
		store := NewTrustedClientStore(AuthorizedClientsFilePath(cfg.StateDir), nil)
		for _, fp := range store.DynamicList() {
			if _, ok := seen[fp]; !ok {
				seen[fp] = struct{}{}
				order = append(order, fp)
			}
		}
	}

	out := make([]AuthorizedClientInfo, 0, len(order))
	for _, fp := range order {
		rec, hasDyn := dynamicRecs[fp]
		src := "pinned"
		switch {
		case staticSet[fp] && hasDyn:
			src = "both"
		case staticSet[fp]:
			src = "static"
		}
		out = append(out, AuthorizedClientInfo{
			Fingerprint:         fp,
			ShortFingerprint:    ShortFingerprint(fp),
			Name:                rec.Name,
			DeviceType:          NormalizeDeviceType(rec.DeviceType),
			EffectiveDeviceType: ResolveClientDeviceType(rec.Name, rec.DeviceType),
			PairedAtMs:          rec.PairedAtMs,
			LastSeenMs:          rec.LastSeenMs,
			Source:              src,
			ControlDenied:       rec.ControlDenied,
			IdleAccessDenied:    rec.ControlDenied || rec.IdleAccessDenied,
			IdleTerminalAllowed:      !rec.ControlDenied && rec.IdleTerminalAllowed,
			PeerHostFingerprint:      NormalizeFingerprint(rec.PeerHostFingerprint),
			PunchStrength:            normalizeSyncablePunchStrength(rec.PunchStrength),
			PunchStrengthUpdatedAtMs: rec.PunchStrengthUpdatedAtMs,
		})
	}
	return out
}

func QueryServiceControlPipe(ctx context.Context, logLines int) (PipeStatusReply, error) {
	if logLines <= 0 {
		logLines = 120
	}
	resp, err := CallControlPipe(ctx, ControlPipeName, PipeRequest{
		Action:   PipeActionGetStatus,
		LogLines: logLines,
	})
	if err != nil {
		return PipeStatusReply{}, err
	}
	if !resp.OK || resp.Status == nil {
		return PipeStatusReply{}, pipeErrorOrDefault(resp.Error, "服务控制通道返回错误")
	}
	return *resp.Status, nil
}

func ApplyConfigViaControlPipe(ctx context.Context, cfg ServiceConfig) (PipeStatusReply, error) {
	norm, err := cfg.Normalized()
	if err != nil {
		return PipeStatusReply{}, err
	}
	resp, err := CallControlPipe(ctx, ControlPipeName, PipeRequest{
		Action: PipeActionApplyConfig,
		Config: &norm,
	})
	if err != nil {
		return PipeStatusReply{}, err
	}
	if !resp.OK {
		return PipeStatusReply{}, pipeErrorOrDefault(resp.Error, "应用配置失败")
	}
	if resp.Status != nil {
		return *resp.Status, nil
	}
	return PipeStatusReply{PipeReachable: true, UpdatedAtUnixMs: time.Now().UnixMilli()}, nil
}

func RestartHostViaControlPipe(ctx context.Context) error {
	resp, err := CallControlPipe(ctx, ControlPipeName, PipeRequest{Action: PipeActionRestartHost})
	if err != nil {
		return err
	}
	if !resp.OK {
		return pipeErrorOrDefault(resp.Error, "重启服务进程失败")
	}
	return nil
}

func RestoreDisplaysViaControlPipe(ctx context.Context) error {
	resp, err := CallControlPipe(ctx, ControlPipeName, PipeRequest{Action: PipeActionRestoreDisplays})
	if err != nil {
		return err
	}
	if !resp.OK {
		return pipeErrorOrDefault(resp.Error, "恢复显示器失败")
	}
	return nil
}

func UnpinClientViaControlPipe(ctx context.Context, fp string) error {
	resp, err := CallControlPipe(ctx, ControlPipeName, PipeRequest{
		Action:      PipeActionUnpinClient,
		Fingerprint: NormalizeFingerprint(fp),
	})
	if err != nil {
		return err
	}
	if !resp.OK {
		return pipeErrorOrDefault(resp.Error, "移除设备失败")
	}
	return nil
}

// NotifyServiceHostUpdating notifies the running LdqRemoteService (or fallback host pipe)
// that an installer/upgrade is about to stop and overwrite the host binaries.
func NotifyServiceHostUpdating(ctx context.Context) error {
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 2500*time.Millisecond)
		defer cancel()
	}
	resp, err := CallControlPipe(ctx, ControlPipeName, PipeRequest{Action: PipeActionHostUpdating})
	if err == nil {
		if !resp.OK {
			return pipeErrorOrDefault(resp.Error, "通知被控端进入更新等待状态失败")
		}
		return nil
	}
	// Fallback for standalone host running with HostControlPipeName.
	resp2, err2 := CallControlPipe(ctx, HostControlPipeName, PipeRequest{Action: PipeActionHostUpdating})
	if err2 == nil {
		if !resp2.OK {
			return pipeErrorOrDefault(resp2.Error, "通知被控端进入更新等待状态失败")
		}
		return nil
	}
	return err
}

func pipeErrorOrDefault(msg, fallback string) error {
	if msg != "" {
		return pipeRPCError(msg)
	}
	return pipeRPCError(fallback)
}

type pipeRPCError string

func (e pipeRPCError) Error() string { return string(e) }

func encodePipeMessage(v any) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

type redactedStatusPipeHandler struct {
	inner ControlPipeHandler
}

// NewRedactedStatusPipeHandler wraps handler to expose read-only status/pairing state
// with tokens, active pairing credentials, and sensitive log lines redacted.
func NewRedactedStatusPipeHandler(inner ControlPipeHandler) ControlPipeHandler {
	return &redactedStatusPipeHandler{inner: inner}
}

func (r *redactedStatusPipeHandler) HandleControlPipeRequest(req PipeRequest) PipeResponse {
	switch req.Action {
	case PipeActionPing, PipeActionGetStatus, PipeActionGetPairing, PipeActionSyncLocalClientFP,
		PipeActionAckPendingUnpairs,
		PipeActionSetPeerPunchStrength,
		PipeActionExtendStatus, PipeActionExtendConnect, PipeActionExtendUpdate, PipeActionExtendDisconnect,
		PipeActionFilePeers, PipeActionFileRoots, PipeActionFileList,
		PipeActionFileMkdir, PipeActionFileRename, PipeActionFileDelete,
		PipeActionFileStartTransfer, PipeActionFileCancelTransfer, PipeActionFileRetryTransfer,
		PipeActionFileClearTransfers, PipeActionFileTransfers,
		PipeActionKickController,
		PipeActionTerminalKill,
		PipeActionTerminalRename,
		PipeActionTerminalReorder,
		PipeActionForwardSyncClientListeners, PipeActionForwardLoopTrace,
		PipeActionHeadlessPeersList, PipeActionHeadlessForwardStatus, PipeActionHeadlessMountStatus:
	default:
		return PipeResponse{OK: false, Error: "需要管理员权限"}
	}
	resp := r.inner.HandleControlPipeRequest(req)
	if resp.Status != nil {
		stCopy := *resp.Status
		tok := stCopy.Config.Token
		srvTok := stCopy.Config.ServerToken
		var secretList []string
		secretList = append(secretList, tok, srvTok)
		anyRelayTok := false
		if len(stCopy.Config.RelayServers) > 0 {
			redactedRelays := make([]RelayServerEntry, len(stCopy.Config.RelayServers))
			for i, re := range stCopy.Config.RelayServers {
				hasTok := strings.TrimSpace(re.Token) != ""
				if hasTok {
					anyRelayTok = true
					secretList = append(secretList, re.Token)
				}
				redactedRelays[i] = RelayServerEntry{
					Name:            re.Name,
					Addr:            re.Addr,
					Token:           "",
					TokenConfigured: hasTok || re.TokenConfigured,
					PresetKey:       re.PresetKey,
					P2POnly:         re.P2POnly,
				}
			}
			stCopy.Config.RelayServers = redactedRelays
		}
		stCopy.TokenConfigured = stCopy.TokenConfigured || strings.TrimSpace(tok) != ""
		stCopy.ServerTokenConfigured = stCopy.ServerTokenConfigured || strings.TrimSpace(srvTok) != "" || anyRelayTok
		stCopy.Config.Token = ""
		stCopy.Config.ServerToken = ""
		stCopy.SecretsRedacted = true
		var activePin string
		if stCopy.Pairing != nil {
			pCopy, pin := redactPairingStatusReply(stCopy.Pairing)
			activePin = pin
			stCopy.Pairing = &pCopy
		}
		secretList = append(secretList, activePin)
		stCopy.RecentLogs = redactSensitiveLogLines(stCopy.RecentLogs, secretList...)
		resp.Status = &stCopy
	}
	if resp.Pairing != nil {
		pCopy, _ := redactPairingStatusReply(resp.Pairing)
		resp.Pairing = &pCopy
	}
	return resp
}

func redactPairingStatusReply(src *PairingStatusReply) (PairingStatusReply, string) {
	pCopy := *src
	pin := pCopy.PinCode
	pCopy.PinCode = ""
	pCopy.FormattedPinCode = ""
	pCopy.URI = ""
	// Note: PairedPeerHost carries the remote peer's ephemeral onboarding descriptor
	// after a pairing window is consumed so non-admin Desktop UI can persist the reverse
	// remote profile locally; keep its tokens intact while redacting local service secrets.
	return pCopy, pin
}

func redactSensitiveLogLines(lines []string, secrets ...string) []string {
	if len(lines) == 0 {
		return nil
	}
	out := make([]string, len(lines))
	for i, line := range lines {
		masked := line
		for _, sec := range secrets {
			if len(sec) >= 4 && strings.Contains(masked, sec) {
				masked = strings.ReplaceAll(masked, sec, "[已隐藏]")
			}
		}
		lower := strings.ToLower(masked)
		if strings.Contains(lower, "-token=") || strings.Contains(lower, "-server-token=") ||
			strings.Contains(lower, "pin=") || strings.Contains(lower, "房间密钥") {
			if idx := strings.Index(masked, ":"); idx > 0 && (strings.Contains(lower, "-token=") || strings.Contains(lower, "房间密钥")) {
				masked = masked[:idx+1] + " [已隐藏]"
			} else if strings.Contains(lower, "pin=") {
				masked = "[已隐藏配对敏感信息]"
			}
		}
		out[i] = masked
	}
	return out
}
