package tunnel

import (
	"context"
	"encoding/json"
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
	PipeActionSyncClients       PipeAction = "sync_clients"
	PipeActionLaunchDesktopTray PipeAction = "launch_desktop_tray"
	PipeActionHostUpdating      PipeAction = "host_updating"
	PipeActionExtendStatus      PipeAction = "extend_status"
	PipeActionExtendConnect     PipeAction = "extend_connect"
	PipeActionExtendUpdate      PipeAction = "extend_update"
	PipeActionExtendDisconnect  PipeAction = "extend_disconnect"
)

type ExtendDeviceInfo struct {
	Fingerprint      string `json:"fingerprint"`
	ShortFingerprint string `json:"shortFingerprint"`
	Name             string `json:"name"`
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
	ServerAddr               string                `json:"serverAddr,omitempty"`
	LogLines                 int                   `json:"logLines,omitempty"`
	ShowWindow               bool                  `json:"showWindow,omitempty"`
	PreserveEmptyToken       bool                  `json:"preserveEmptyToken,omitempty"`
	PreserveEmptyServerToken bool                  `json:"preserveEmptyServerToken,omitempty"`
	PreserveEmptyRelayAddrs  []string              `json:"preserveEmptyRelayAddrs,omitempty"`
	ExtendOptions            *ExtendDisplayOptions `json:"extendOptions,omitempty"`
	ExtendPlacement          string                `json:"extendPlacement,omitempty"`
}

type PipeResponse struct {
	OK      bool                      `json:"ok"`
	Error   string                    `json:"error,omitempty"`
	Status  *PipeStatusReply          `json:"status,omitempty"`
	Pairing *PairingStatusReply       `json:"pairing,omitempty"`
	Extend  *ExtendDisplayStatusReply `json:"extend,omitempty"`
}

type AuthorizedClientInfo struct {
	Fingerprint      string `json:"fingerprint"`
	ShortFingerprint string `json:"shortFingerprint"`
	Name             string `json:"name,omitempty"`
	PairedAtMs       int64  `json:"pairedAtMs,omitempty"`
	LastSeenMs       int64  `json:"lastSeenMs,omitempty"`
	Source           string `json:"source"` // "static" | "pinned" | "both"
}

type PipeStatusReply struct {
	PipeReachable         bool                      `json:"pipeReachable"`
	ServiceRunning        bool                      `json:"serviceRunning"`
	HostRunning           bool                      `json:"hostRunning"`
	RemoteControlled      bool                      `json:"remoteControlled,omitempty"`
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
	Pairing               *PairingStatusReply       `json:"pairing,omitempty"`
	ExtendDisplay         *ExtendDisplayStatusReply `json:"extendDisplay,omitempty"`
	RecentLogs            []string                  `json:"recentLogs"`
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
			Fingerprint:      fp,
			ShortFingerprint: ShortFingerprint(fp),
			Name:             rec.Name,
			PairedAtMs:       rec.PairedAtMs,
			LastSeenMs:       rec.LastSeenMs,
			Source:           src,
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
