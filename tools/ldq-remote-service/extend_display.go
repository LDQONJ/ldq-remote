package tunnel

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	extendBeaconTTL        = 25 * time.Second
	extendInviteTTL        = 35 * time.Second
	extendBeaconInterval   = 4 * time.Second
	extendInviteBurstCount = 4

	// ErrExtendBlockedByRemoteControl is returned when an incoming remote-control session
	// is currently controlling the Windows host, preventing wireless extend display start.
	ErrExtendBlockedByRemoteControl = "本机被控中，无法使用无线副屏功能，请断开远控后尝试。"
)

type ExtendControlMessage struct {
	Action    string                `json:"action"` // "update" | "disconnect"
	SessionID string                `json:"sessionId,omitempty"`
	Options   *ExtendDisplayOptions `json:"options,omitempty"`
	Reason    string                `json:"reason,omitempty"`
}

func NormalizeExtendPlacement(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "left":
		return "left"
	case "top":
		return "top"
	case "bottom":
		return "bottom"
	default:
		return "right"
	}
}

func ExtendPlacementByte(raw string) byte {
	switch NormalizeExtendPlacement(raw) {
	case "left":
		return 1
	case "top":
		return 2
	case "bottom":
		return 3
	default:
		return 0
	}
}

func ExtendPlacementFromByte(b byte) string {
	switch b {
	case 1:
		return "left"
	case 2:
		return "top"
	case 3:
		return "bottom"
	default:
		return "right"
	}
}

func NormalizeExtendOrientation(raw string, width, height int) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "portrait":
		return "portrait"
	case "landscape":
		return "landscape"
	}
	if height > width && width > 0 {
		return "portrait"
	}
	return "landscape"
}

func defaultExtendScaleForResolution(w, h int) int {
	longEdge := w
	if h > longEdge {
		longEdge = h
	}
	if longEdge >= 2200 {
		return 150
	}
	return 125
}

func EncodeExtendVideoConfigPacket(opts ExtendDisplayOptions, extraFlags byte) []byte {
	w := opts.Width
	h := opts.Height
	if w < 480 {
		w = 1920
	}
	if h < 480 {
		h = 1080
	}
	if w > 3840 {
		w = 3840
	}
	if h > 3840 {
		h = 3840
	}
	fps := opts.FPS
	if fps < 15 || fps > 120 {
		fps = 60
	}
	mbps := opts.BitrateMbps
	if mbps < 1 || mbps > 200 {
		mbps = 14
	}
	scale := opts.ScalePercent
	if scale != 0 {
		if scale < 100 {
			scale = 100
		} else if scale > 300 {
			scale = 300
		}
	}
	// ExtraFlags carry codec/cursor/audio bits while forcing extend + vdd flags ON and clearing lock/privacy/input-block.
	flags := (extraFlags &^ (0x04 | 0x20 | streamCfgFlagBlockHost)) | 0x02 | streamCfgFlagExtend
	var buf [10]byte
	binary.BigEndian.PutUint16(buf[0:2], uint16(w))
	binary.BigEndian.PutUint16(buf[2:4], uint16(h))
	buf[4] = byte(fps)
	buf[5] = byte(mbps)
	buf[6] = flags
	binary.BigEndian.PutUint16(buf[7:9], uint16(scale))
	buf[9] = ExtendPlacementByte(opts.Placement)
	return buf[:]
}

type ExtendHostDeps struct {
	HostIdentity       func() (room, token, serverSecret, hostFP, hostName string, localAddrs []string)
	IsTrusted          func(fp string) bool
	ListTrusted        func() []AuthorizedClientInfo
	QueryVDD           func() (bool, string)
	IsRemoteControlled func() bool
	SendPacket         func(pkt ControlPacket, lanDst *net.UDPAddr, sendRelay bool)
}

type extendStandbyDevice struct {
	fp            string
	name          string
	screenW       int
	screenH       int
	transport     string // "lan" | "relay"
	lanAddr       *net.UDPAddr
	relayObserved string
	lastSeen      time.Time
}

type extendAuthorization struct {
	sessionID    string
	deviceFP     string
	deviceName   string
	nativeW      int
	nativeH      int
	options      ExtendDisplayOptions
	expiresAt    time.Time
	ackReceived  bool
	cancelInvite func()
}

type extendActiveState struct {
	streamToken    uint64
	sessionID      string
	deviceFP       string
	deviceName     string
	nativeW        int
	nativeH        int
	options        ExtendDisplayOptions
	lastVideoFlags byte
	updatedAt      time.Time
	sendToClient   func(msgType byte, payload []byte) error
	sendToStreamer func(msgType byte, payload []byte) error
	disconnect     func()
}

// ExtendDisplayManager tracks paired mobile standby beacons, enforces the host-initiated
// authorization gate for extended virtual displays, and proxies live bidirectional updates.
type ExtendDisplayManager struct {
	deps ExtendHostDeps

	mu        sync.Mutex
	placement string
	standby   map[string]*extendStandbyDevice
	pending   *extendAuthorization
	active    *extendActiveState
	tokenSeq  uint64
}

func NewExtendDisplayManager(deps ExtendHostDeps) *ExtendDisplayManager {
	if deps.QueryVDD == nil {
		deps.QueryVDD = QueryVDDStatus
	}
	return &ExtendDisplayManager{
		deps:      deps,
		placement: "right",
		standby:   make(map[string]*extendStandbyDevice),
	}
}

func (m *ExtendDisplayManager) Close() {
	m.mu.Lock()
	var cancel func()
	if m.pending != nil {
		cancel = m.pending.cancelInvite
		m.pending = nil
	}
	var disc func()
	if m.active != nil {
		disc = m.active.disconnect
		m.active = nil
	}
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if disc != nil {
		disc()
	}
}

func (m *ExtendDisplayManager) HandleBeacon(pkt ControlPacket, remote *net.UDPAddr, transport string) {
	normFP := NormalizeFingerprint(pkt.CertFP)
	if len(normFP) != 64 {
		return
	}
	if m.deps.IsTrusted != nil && !m.deps.IsTrusted(normFP) {
		return
	}
	now := time.Now()
	cleanName := SanitizeDeviceName(pkt.ExtendDeviceName)
	w := pkt.ExtendScreenW
	h := pkt.ExtendScreenH
	if w < 480 || w > 3840 {
		w = 1920
	}
	if h < 480 || h > 3840 {
		h = 1080
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	rec := m.standby[normFP]
	if rec == nil {
		rec = &extendStandbyDevice{fp: normFP}
		m.standby[normFP] = rec
	}
	if cleanName != "" {
		rec.name = cleanName
	}
	rec.screenW = w
	rec.screenH = h
	rec.lastSeen = now
	if transport == "lan" {
		rec.transport = "lan"
		if remote != nil {
			rec.lanAddr = copyUDPAddr(remote)
		}
	} else {
		if rec.transport != "lan" {
			rec.transport = "relay"
		}
		if remote != nil {
			rec.relayObserved = remote.String()
		}
	}
}

func (m *ExtendDisplayManager) HandleAck(pkt ControlPacket, remote *net.UDPAddr, transport string) {
	normFP := NormalizeFingerprint(pkt.CertFP)
	if len(normFP) != 64 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.pending != nil && m.pending.deviceFP == normFP {
		if pkt.ExtendSessionID == "" || pkt.ExtendSessionID == m.pending.sessionID {
			m.pending.ackReceived = true
			if m.pending.cancelInvite != nil {
				m.pending.cancelInvite()
				m.pending.cancelInvite = nil
			}
		}
	}
	if rec := m.standby[normFP]; rec != nil {
		rec.lastSeen = time.Now()
		if transport == "lan" && remote != nil {
			rec.lanAddr = copyUDPAddr(remote)
		}
	}
}

func (m *ExtendDisplayManager) pruneStandbyLocked(now time.Time) {
	for fp, rec := range m.standby {
		if rec == nil || now.Sub(rec.lastSeen) > extendBeaconTTL {
			delete(m.standby, fp)
		}
	}
}

func (m *ExtendDisplayManager) Status() ExtendDisplayStatusReply {
	vddOK, vddDetail := m.deps.QueryVDD()
	var trusted []AuthorizedClientInfo
	if m.deps.ListTrusted != nil {
		trusted = m.deps.ListTrusted()
	}
	now := time.Now()

	m.mu.Lock()
	m.pruneStandbyLocked(now)
	placement := m.placement
	activeFP := ""
	var activeInfo *ExtendActiveSessionInfo
	if m.active != nil {
		activeFP = m.active.deviceFP
		cp := *m.active
		activeInfo = &ExtendActiveSessionInfo{
			SessionID:    cp.sessionID,
			DeviceFP:     cp.deviceFP,
			DeviceName:   cp.deviceName,
			NativeWidth:  cp.nativeW,
			NativeHeight: cp.nativeH,
			Options:      cp.options,
			State:        "connected",
			UpdatedAtMs:  cp.updatedAt.UnixMilli(),
		}
	} else if m.pending != nil && now.Before(m.pending.expiresAt) {
		activeFP = m.pending.deviceFP
		cp := *m.pending
		activeInfo = &ExtendActiveSessionInfo{
			SessionID:    cp.sessionID,
			DeviceFP:     cp.deviceFP,
			DeviceName:   cp.deviceName,
			NativeWidth:  cp.nativeW,
			NativeHeight: cp.nativeH,
			Options:      cp.options,
			State:        "inviting",
			UpdatedAtMs:  now.UnixMilli(),
		}
	} else if m.pending != nil && !now.Before(m.pending.expiresAt) {
		if m.pending.cancelInvite != nil {
			m.pending.cancelInvite()
		}
		m.pending = nil
	}

	trustedMap := make(map[string]AuthorizedClientInfo, len(trusted))
	order := make([]string, 0, len(trusted)+len(m.standby))
	seen := make(map[string]struct{}, len(trusted)+len(m.standby))
	for _, c := range trusted {
		nf := NormalizeFingerprint(c.Fingerprint)
		trustedMap[nf] = c
		if _, ok := seen[nf]; !ok {
			seen[nf] = struct{}{}
			order = append(order, nf)
		}
	}
	for fp := range m.standby {
		if _, ok := seen[fp]; !ok {
			seen[fp] = struct{}{}
			order = append(order, fp)
		}
	}

	devices := make([]ExtendDeviceInfo, 0, len(order))
	for _, fp := range order {
		tInfo := trustedMap[fp]
		sb := m.standby[fp]
		online := sb != nil && now.Sub(sb.lastSeen) <= extendBeaconTTL
		connected := activeFP == fp && activeInfo != nil && activeInfo.State == "connected"
		name := strings.TrimSpace(tInfo.Name)
		if sb != nil && sb.name != "" {
			name = sb.name
		}
		if name == "" {
			name = "移动设备 (" + ShortFingerprint(fp) + ")"
		}
		var w, h int
		var tran string
		var lastMs int64
		if sb != nil {
			w = sb.screenW
			h = sb.screenH
			tran = sb.transport
			lastMs = sb.lastSeen.UnixMilli()
		}
		if connected && w == 0 && activeInfo != nil {
			w = activeInfo.NativeWidth
			h = activeInfo.NativeHeight
			online = true
		}
		devices = append(devices, ExtendDeviceInfo{
			Fingerprint:      fp,
			ShortFingerprint: ShortFingerprint(fp),
			Name:             name,
			DeviceType:       ResolveClientDeviceType(name, tInfo.DeviceType),
			ScreenWidth:      w,
			ScreenHeight:     h,
			Transport:        tran,
			Online:           online,
			Connected:        connected,
			LastSeenMs:       lastMs,
		})
	}
	m.mu.Unlock()

	sort.SliceStable(devices, func(i, j int) bool {
		if devices[i].Connected != devices[j].Connected {
			return devices[i].Connected
		}
		if devices[i].Online != devices[j].Online {
			return devices[i].Online
		}
		return devices[i].Name < devices[j].Name
	})

	remoteCtrl := m.deps.IsRemoteControlled != nil && m.deps.IsRemoteControlled()
	return ExtendDisplayStatusReply{
		VDDInstalled:     vddOK,
		VDDDetail:        vddDetail,
		RemoteControlled: remoteCtrl,
		Placement:        placement,
		Devices:          devices,
		Active:           activeInfo,
	}
}

func (m *ExtendDisplayManager) Connect(fp, placement string) (ExtendDisplayStatusReply, error) {
	if m.deps.IsRemoteControlled != nil && m.deps.IsRemoteControlled() {
		return ExtendDisplayStatusReply{}, errors.New(ErrExtendBlockedByRemoteControl)
	}
	normFP := NormalizeFingerprint(fp)
	if len(normFP) != 64 {
		return ExtendDisplayStatusReply{}, errors.New("无效的设备证书指纹")
	}
	if m.deps.IsTrusted != nil && !m.deps.IsTrusted(normFP) {
		return ExtendDisplayStatusReply{}, errors.New("目标设备不在已配对信任列表中")
	}
	vddOK, vddDetail := m.deps.QueryVDD()
	if !vddOK {
		msg := "本机未安装虚拟显示器驱动（ParsecVDD），无法开启无线副屏"
		if strings.TrimSpace(vddDetail) != "" {
			msg += ": " + vddDetail
		}
		return ExtendDisplayStatusReply{}, errors.New(msg)
	}
	if m.deps.HostIdentity == nil {
		return ExtendDisplayStatusReply{}, errors.New("主机身份信息不可用")
	}
	room, token, serverSecret, hostFP, hostName, localAddrs := m.deps.HostIdentity()
	if room == "" || token == "" {
		return ExtendDisplayStatusReply{}, errors.New("主机房间或认证密钥未就绪")
	}

	now := time.Now()
	m.mu.Lock()
	m.pruneStandbyLocked(now)
	if placement != "" {
		m.placement = NormalizeExtendPlacement(placement)
	}
	curPlacement := m.placement
	sb := m.standby[normFP]
	if sb == nil || now.Sub(sb.lastSeen) > extendBeaconTTL {
		m.mu.Unlock()
		return ExtendDisplayStatusReply{}, errors.New("目标设备未处于副屏待机状态，请确认客户端已打开并处于前台")
	}
	devName := sb.name
	if devName == "" && m.deps.ListTrusted != nil {
		for _, c := range m.deps.ListTrusted() {
			if NormalizeFingerprint(c.Fingerprint) == normFP && c.Name != "" {
				devName = c.Name
				break
			}
		}
	}
	if devName == "" {
		devName = "移动设备 (" + ShortFingerprint(normFP) + ")"
	}
	nativeW := sb.screenW
	nativeH := sb.screenH
	lanDst := copyUDPAddr(sb.lanAddr)

	// Landscape default matches desktop extend convention; user can rotate live.
	w := nativeW
	h := nativeH
	if h > w {
		w, h = h, w
	}
	if w < 480 {
		w = 1920
	}
	if h < 480 {
		h = 1080
	}
	sessionID := NewNonceHex()[:16]
	opts := ExtendDisplayOptions{
		Width:        w,
		Height:       h,
		FPS:          60,
		BitrateMbps:  14,
		ScalePercent: defaultExtendScaleForResolution(w, h),
		Orientation:  "landscape",
		Placement:    curPlacement,
		NativeMode:   true,
	}

	var prevCancel func()
	if m.pending != nil {
		prevCancel = m.pending.cancelInvite
	}
	var prevDisc func()
	var prevSendClient func(byte, []byte) error
	var prevSendStreamer func(byte, []byte) error
	if m.active != nil {
		prevDisc = m.active.disconnect
		prevSendClient = m.active.sendToClient
		prevSendStreamer = m.active.sendToStreamer
		m.active = nil
	}

	burstCtx, cancelBurst := context.WithCancel(context.Background())
	m.pending = &extendAuthorization{
		sessionID:    sessionID,
		deviceFP:     normFP,
		deviceName:   devName,
		nativeW:      nativeW,
		nativeH:      nativeH,
		options:      opts,
		expiresAt:    now.Add(extendInviteTTL),
		cancelInvite: cancelBurst,
	}
	m.mu.Unlock()

	if prevCancel != nil {
		prevCancel()
	}
	if prevSendClient != nil {
		if msg, mErr := json.Marshal(ExtendControlMessage{Action: "disconnect", Reason: "replaced"}); mErr == nil {
			_ = prevSendClient(streamMsgExtendControl, msg)
		}
	}
	if prevSendStreamer != nil {
		_ = prevSendStreamer(streamMsgSpecialAction, []byte{streamSpecialExtendDisc})
	}
	if prevDisc != nil {
		prevDisc()
	}

	sendInviteOnce := func() {
		pkt := ControlPacket{
			Type:             MsgExtendInvite,
			Room:             room,
			Role:             "host",
			CertFP:           hostFP,
			PeerFP:           normFP,
			HostName:         hostName,
			LocalAddrs:       append([]string(nil), localAddrs...),
			ExtendDeviceName: devName,
			ExtendScreenW:    nativeW,
			ExtendScreenH:    nativeH,
			ExtendSessionID:  sessionID,
			ExtendOptions:    &opts,
		}
		SignExtendPeerPacket(&pkt, token)
		_ = serverSecret
		if m.deps.SendPacket != nil {
			m.deps.SendPacket(pkt, lanDst, true)
		}
	}

	sendInviteOnce()
	go func() {
		delays := []time.Duration{160 * time.Millisecond, 320 * time.Millisecond, 600 * time.Millisecond}
		for i := 0; i < len(delays) && i < extendInviteBurstCount-1; i++ {
			timer := time.NewTimer(delays[i])
			select {
			case <-burstCtx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			m.mu.Lock()
			stillPending := m.pending != nil && m.pending.sessionID == sessionID && !m.pending.ackReceived && m.active == nil
			m.mu.Unlock()
			if !stillPending {
				return
			}
			sendInviteOnce()
		}
	}()

	log.Printf("[extend] 已向设备 %s (%s) 发起无线副屏邀请 (session=%s placement=%s %dx%d)",
		devName, ShortFingerprint(normFP), sessionID, curPlacement, w, h)
	return m.Status(), nil
}

func (m *ExtendDisplayManager) Update(opts ExtendDisplayOptions) (ExtendDisplayStatusReply, error) {
	m.mu.Lock()
	if opts.Placement != "" {
		m.placement = NormalizeExtendPlacement(opts.Placement)
	}
	curPlacement := m.placement

	var sendClient func(byte, []byte) error
	var sendStreamer func(byte, []byte) error
	var merged ExtendDisplayOptions
	var sessID string
	var flags byte
	placementChanged := false

	mergeOpts := func(dst *ExtendDisplayOptions) {
		if opts.Placement != "" {
			if dst.Placement != curPlacement {
				placementChanged = true
			}
			dst.Placement = curPlacement
		}
		if opts.Orientation != "" {
			dst.Orientation = NormalizeExtendOrientation(opts.Orientation, opts.Width, opts.Height)
		}
		if opts.Width >= 480 && opts.Height >= 480 {
			dst.Width = opts.Width
			dst.Height = opts.Height
		} else if opts.Orientation != "" {
			// Flip existing width/height if caller switched orientation without overriding dims.
			if dst.Orientation == "portrait" && dst.Width > dst.Height {
				dst.Width, dst.Height = dst.Height, dst.Width
			} else if dst.Orientation == "landscape" && dst.Height > dst.Width {
				dst.Width, dst.Height = dst.Height, dst.Width
			}
		}
		if opts.FPS >= 15 && opts.FPS <= 120 {
			dst.FPS = opts.FPS
		}
		if opts.BitrateMbps >= 1 && opts.BitrateMbps <= 200 {
			dst.BitrateMbps = opts.BitrateMbps
		}
		if opts.ScalePercent >= 100 && opts.ScalePercent <= 300 {
			dst.ScalePercent = opts.ScalePercent
		}
		if opts.NativeMode {
			dst.NativeMode = true
		} else if opts.Width >= 480 && opts.Height >= 480 {
			dst.NativeMode = false
		}
	}

	if m.active != nil {
		mergeOpts(&m.active.options)
		m.active.updatedAt = time.Now()
		merged = m.active.options
		sessID = m.active.sessionID
		flags = m.active.lastVideoFlags
		sendClient = m.active.sendToClient
		sendStreamer = m.active.sendToStreamer
	} else if m.pending != nil {
		mergeOpts(&m.pending.options)
		merged = m.pending.options
	}
	m.mu.Unlock()

	if sendClient != nil {
		ctrl := ExtendControlMessage{
			Action:    "update",
			SessionID: sessID,
			Options:   &merged,
		}
		if raw, err := json.Marshal(ctrl); err == nil {
			_ = sendClient(streamMsgExtendControl, raw)
		}
	}
	if placementChanged && sendStreamer != nil && flags != 0 {
		pkt := EncodeExtendVideoConfigPacket(merged, flags)
		_ = sendStreamer(streamMsgSetVideoCfg, pkt)
	}
	return m.Status(), nil
}

func (m *ExtendDisplayManager) Disconnect() (ExtendDisplayStatusReply, error) {
	m.mu.Lock()
	var cancel func()
	if m.pending != nil {
		cancel = m.pending.cancelInvite
		m.pending = nil
	}
	var (
		sendClient   func(byte, []byte) error
		sendStreamer func(byte, []byte) error
		disc         func()
		sessID       string
	)
	if m.active != nil {
		sessID = m.active.sessionID
		sendClient = m.active.sendToClient
		sendStreamer = m.active.sendToStreamer
		disc = m.active.disconnect
		m.active = nil
	}
	m.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if sendClient != nil {
		if raw, err := json.Marshal(ExtendControlMessage{
			Action:    "disconnect",
			SessionID: sessID,
			Reason:    "host_disconnected",
		}); err == nil {
			_ = sendClient(streamMsgExtendControl, raw)
		}
	}
	if sendStreamer != nil {
		_ = sendStreamer(streamMsgSpecialAction, []byte{streamSpecialExtendDisc})
	}
	if disc != nil {
		time.AfterFunc(80*time.Millisecond, disc)
	}
	return m.Status(), nil
}

func (m *ExtendDisplayManager) AuthorizeExtendStream(clientFP string) bool {
	normFP := NormalizeFingerprint(clientFP)
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.active != nil && m.active.deviceFP == normFP {
		return true
	}
	return m.pending != nil && m.pending.deviceFP == normFP && now.Before(m.pending.expiresAt)
}

func (m *ExtendDisplayManager) NewStreamHooks(clientFP string) *ExtendStreamHooks {
	normFP := NormalizeFingerprint(clientFP)
	m.mu.Lock()
	m.tokenSeq++
	streamTok := m.tokenSeq
	m.mu.Unlock()

	var (
		hookMu       sync.Mutex
		sendClient   func(byte, []byte) error
		sendStreamer func(byte, []byte) error
		disconnect   func()
	)

	return &ExtendStreamHooks{
		OnRegisterControl: func(sc, ss func(byte, []byte) error, disc func()) {
			hookMu.Lock()
			sendClient = sc
			sendStreamer = ss
			disconnect = disc
			hookMu.Unlock()
		},
		AuthorizeExtend: func(payload []byte) bool {
			hasExtend := len(payload) >= 7 && (payload[6]&streamCfgFlagExtend) != 0
			if !hasExtend {
				return true
			}
			now := time.Now()
			var cancel func()
			m.mu.Lock()
			hookMu.Lock()
			sc := sendClient
			ss := sendStreamer
			disc := disconnect
			hookMu.Unlock()

			if m.active != nil && m.active.deviceFP == normFP {
				m.active.streamToken = streamTok
				m.active.sendToClient = sc
				m.active.sendToStreamer = ss
				m.active.disconnect = disc
				m.active.updatedAt = now
				m.mu.Unlock()
				return true
			}
			if m.pending != nil && m.pending.deviceFP == normFP && now.Before(m.pending.expiresAt) {
				cancel = m.pending.cancelInvite
				m.active = &extendActiveState{
					streamToken:    streamTok,
					sessionID:      m.pending.sessionID,
					deviceFP:       m.pending.deviceFP,
					deviceName:     m.pending.deviceName,
					nativeW:        m.pending.nativeW,
					nativeH:        m.pending.nativeH,
					options:        m.pending.options,
					updatedAt:      now,
					sendToClient:   sc,
					sendToStreamer: ss,
					disconnect:     disc,
				}
				m.pending = nil
				m.mu.Unlock()
				if cancel != nil {
					cancel()
				}
				return true
			}
			m.mu.Unlock()
			return false
		},
		OnVideoConfig: func(payload []byte) {
			if len(payload) < 7 || (payload[6]&streamCfgFlagExtend) == 0 {
				return
			}
			w := int(binary.BigEndian.Uint16(payload[0:2]))
			h := int(binary.BigEndian.Uint16(payload[2:4]))
			fps := int(payload[4])
			mbps := int(payload[5])
			flags := payload[6]
			scale := 0
			if len(payload) >= 9 {
				scale = int(binary.BigEndian.Uint16(payload[7:9]))
			}
			place := ""
			if len(payload) >= 10 {
				place = ExtendPlacementFromByte(payload[9])
			}

			m.mu.Lock()
			if m.active != nil && m.active.streamToken == streamTok {
				m.active.lastVideoFlags = flags
				if w > 0 && h > 0 {
					m.active.options.Width = w
					m.active.options.Height = h
					m.active.options.Orientation = NormalizeExtendOrientation("", w, h)
				}
				if fps > 0 {
					m.active.options.FPS = fps
				}
				if mbps > 0 {
					m.active.options.BitrateMbps = mbps
				}
				if len(payload) >= 9 {
					m.active.options.ScalePercent = scale
				}
				if place != "" {
					m.active.options.Placement = place
					m.placement = place
				}
				m.active.updatedAt = time.Now()
			}
			m.mu.Unlock()
		},
		OnSessionClosed: func() {
			m.mu.Lock()
			if m.active != nil && m.active.streamToken == streamTok {
				m.active = nil
			}
			m.mu.Unlock()
		},
	}
}

// --- Mobile Standby Beacon Client (shared by Android JNI & tests) ---

type ExtendStandbyHostTarget struct {
	ProfileID       string             `json:"profileId"`
	Room            string             `json:"room"`
	Token           string             `json:"token"`
	ServerToken     string             `json:"serverToken,omitempty"`
	ServerAddr      string             `json:"serverAddr,omitempty"`
	RelayServers    []RelayServerEntry `json:"relayServers,omitempty"`
	HostFingerprint string             `json:"hostFingerprint"`
	HostName        string             `json:"hostName,omitempty"`
	LanPort         int                `json:"lanPort,omitempty"`
	LanDirectAddrs  []string           `json:"lanDirectAddrs,omitempty"`
}

type ExtendStandbyConfig struct {
	IdentityDir  string                    `json:"identityDir"`
	DeviceName   string                    `json:"deviceName"`
	ScreenWidth  int                       `json:"screenWidth"`
	ScreenHeight int                       `json:"screenHeight"`
	LanPort      int                       `json:"lanPort,omitempty"`
	BindIP       string                    `json:"bindIp,omitempty"`
	Hosts        []ExtendStandbyHostTarget `json:"hosts"`
}

type ExtendInviteEvent struct {
	ProfileID       string               `json:"profileId"`
	Room            string               `json:"room"`
	HostName        string               `json:"hostName"`
	HostFingerprint string               `json:"hostFingerprint"`
	SessionID       string               `json:"sessionId"`
	Options         ExtendDisplayOptions `json:"options"`
	Transport       string               `json:"transport"` // "lan" | "relay"
	PreferredRoute  string               `json:"preferredRoute,omitempty"`
	PreferredAddr   string               `json:"preferredAddr,omitempty"`
	ReceivedAtMs    int64                `json:"receivedAtMs"`
}

type ExtendStandbyClient struct {
	cfg      ExtendStandbyConfig
	identity *DeviceIdentity
	conn4    *net.UDPConn
	lanConn4 *net.UDPConn
	wifiHint AndroidWifiHint
	replay   *ReplayGuard
	hostsByR map[string]ExtendStandbyHostTarget

	ctx      context.Context
	cancel   context.CancelFunc
	closeOne sync.Once
	inviteCh chan ExtendInviteEvent

	seenMu      sync.Mutex
	seenInvites map[string]int64
}

func StartExtendStandby(parent context.Context, cfg ExtendStandbyConfig) (*ExtendStandbyClient, error) {
	if parent == nil {
		parent = context.Background()
	}
	if cfg.LanPort <= 0 {
		cfg.LanPort = LanPairDiscoveryPort
	}
	if cfg.ScreenWidth < 480 || cfg.ScreenWidth > 3840 {
		cfg.ScreenWidth = 1920
	}
	if cfg.ScreenHeight < 480 || cfg.ScreenHeight > 3840 {
		cfg.ScreenHeight = 1080
	}
	devName := SanitizeDeviceName(cfg.DeviceName)
	if devName == "" {
		devName = "移动设备"
	}
	cfg.DeviceName = devName

	idDir := strings.TrimSpace(cfg.IdentityDir)
	if idDir == "" {
		idDir = DefaultStateDir()
	}
	idPath := filepath.Join(idDir, "client_identity.json")
	identity, err := LoadOrCreateIdentity(idPath, "ldq-rdp-client")
	if err != nil {
		return nil, fmt.Errorf("load/create client identity: %w", err)
	}

	var conn4 *net.UDPConn
	if strings.TrimSpace(cfg.BindIP) == "127.0.0.1" {
		conn4, err = net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	} else {
		conn4, _, err = listenUDPWithBind(cfg.BindIP)
	}
	if err != nil {
		return nil, fmt.Errorf("listen standby udp4: %w", err)
	}
	var lanConn4 *net.UDPConn
	wifiHint := getAndroidWifiHint()
	if wifiHint.NetworkHandle != 0 && strings.TrimSpace(cfg.BindIP) != "127.0.0.1" {
		if lc4, lErr := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0}); lErr == nil {
			if bErr := bindUDPConnToAndroidNetwork(lc4, wifiHint.NetworkHandle); bErr == nil {
				lanConn4 = lc4
			} else {
				_ = lc4.Close()
			}
		}
	}

	ctx, cancel := context.WithCancel(parent)
	hostsByR := make(map[string]ExtendStandbyHostTarget, len(cfg.Hosts))
	for _, h := range cfg.Hosts {
		h.Room = strings.TrimSpace(h.Room)
		h.HostFingerprint = NormalizeFingerprint(h.HostFingerprint)
		if h.Room != "" && h.Token != "" {
			hostsByR[h.Room] = h
		}
	}

	c := &ExtendStandbyClient{
		cfg:         cfg,
		identity:    identity,
		conn4:       conn4,
		lanConn4:    lanConn4,
		wifiHint:    wifiHint,
		replay:      NewReplayGuard(),
		hostsByR:    hostsByR,
		ctx:         ctx,
		cancel:      cancel,
		inviteCh:    make(chan ExtendInviteEvent, 8),
		seenInvites: make(map[string]int64),
	}

	go c.recvLoopOn(c.conn4)
	if c.lanConn4 != nil {
		go c.recvLoopOn(c.lanConn4)
	}
	go c.beaconLoop()
	return c, nil
}

func (c *ExtendStandbyClient) Close() error {
	c.closeOne.Do(func() {
		c.cancel()
		if c.conn4 != nil {
			_ = c.conn4.Close()
		}
		if c.lanConn4 != nil {
			_ = c.lanConn4.Close()
		}
	})
	return nil
}

func (c *ExtendStandbyClient) PollInvite(timeout time.Duration) (ExtendInviteEvent, bool, error) {
	if timeout <= 0 {
		select {
		case ev := <-c.inviteCh:
			return ev, true, nil
		case <-c.ctx.Done():
			return ExtendInviteEvent{}, false, c.ctx.Err()
		default:
			return ExtendInviteEvent{}, false, nil
		}
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case ev := <-c.inviteCh:
		return ev, true, nil
	case <-timer.C:
		return ExtendInviteEvent{}, false, nil
	case <-c.ctx.Done():
		return ExtendInviteEvent{}, false, c.ctx.Err()
	}
}

func (c *ExtendStandbyClient) SendBeaconsNow() {
	c.sendAllBeacons()
}

func (c *ExtendStandbyClient) localPort() int {
	if c.conn4 == nil {
		return 0
	}
	if ua, ok := c.conn4.LocalAddr().(*net.UDPAddr); ok {
		return ua.Port
	}
	return 0
}

func (c *ExtendStandbyClient) lanLocalPort() int {
	if c.lanConn4 != nil {
		if ua, ok := c.lanConn4.LocalAddr().(*net.UDPAddr); ok {
			return ua.Port
		}
	}
	return c.localPort()
}

func (c *ExtendStandbyClient) beaconLoop() {
	c.sendAllBeacons()
	ticker := time.NewTicker(extendBeaconInterval)
	defer ticker.Stop()
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-ticker.C:
			c.sendAllBeacons()
		}
	}
}

func (c *ExtendStandbyClient) sendAllBeacons() {
	lanTx := c.conn4
	if c.lanConn4 != nil {
		lanTx = c.lanConn4
	}
	locals := collectLocalDualStackAddrs(c.lanLocalPort(), 0)
	for _, target := range c.cfg.Hosts {
		room := strings.TrimSpace(target.Room)
		if room == "" || target.Token == "" {
			continue
		}
		pkt := ControlPacket{
			Type:             MsgExtendBeacon,
			Room:             room,
			Role:             "client",
			CertFP:           c.identity.Fingerprint,
			PeerFP:           NormalizeFingerprint(target.HostFingerprint),
			LocalAddrs:       locals,
			ExtendDeviceName: c.cfg.DeviceName,
			ExtendScreenW:    c.cfg.ScreenWidth,
			ExtendScreenH:    c.cfg.ScreenHeight,
		}
		SignExtendPeerPacket(&pkt, target.Token)
		if lanRaw, err := encodeControlPacket(pkt); err == nil {
			lanPort := target.LanPort
			if lanPort <= 0 {
				lanPort = c.cfg.LanPort
			}
			for _, dst := range collectBroadcastTargets(lanPort, c.cfg.BindIP) {
				_, _ = lanTx.WriteToUDP(lanRaw, dst)
			}
			for _, rawAddr := range target.LanDirectAddrs {
				if ua, rErr := net.ResolveUDPAddr("udp4", strings.TrimSpace(rawAddr)); rErr == nil {
					tx := c.conn4
					if c.lanConn4 != nil && isIPv4InWifiHint(ua.IP.To4(), c.wifiHint) {
						tx = c.lanConn4
					}
					_, _ = tx.WriteToUDP(lanRaw, ua)
				}
			}
		}

		effRelays := ResolveEffectiveRelayEntries(target.RelayServers, target.ServerAddr, target.ServerToken, target.Token, 34880)
		if len(effRelays) > 0 {
			for _, re := range effRelays {
				srvPkt := pkt
				signServerControlPacket(&srvPkt, re.Token)
				if srvRaw, err := encodeControlPacket(srvPkt); err == nil {
					if v4s, _, rErr := resolveServerEndpoints(re.Addr, 34880); rErr == nil {
						for _, sa := range v4s {
							_, _ = c.conn4.WriteToUDP(srvRaw, sa)
						}
					}
				}
			}
		}
	}
}

func (c *ExtendStandbyClient) recvLoopOn(conn *net.UDPConn) {
	if conn == nil {
		return
	}
	buf := make([]byte, 8192)
	for {
		n, remote, err := conn.ReadFromUDP(buf)
		if err != nil {
			if c.ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		if !isControlPacket(buf[:n]) {
			continue
		}
		pkt, decErr := decodeControlPacket(buf[:n])
		if decErr != nil || pkt.Type != MsgExtendInvite {
			continue
		}
		c.handleInvitePacket(pkt, normalizeUDPAddr(remote), conn)
	}
}

func (c *ExtendStandbyClient) handleInvitePacket(pkt ControlPacket, remote *net.UDPAddr, rxConn *net.UDPConn) {
	target, ok := c.hostsByR[strings.TrimSpace(pkt.Room)]
	if !ok {
		return
	}
	hostFP := NormalizeFingerprint(pkt.CertFP)
	if len(hostFP) != 64 {
		return
	}
	if target.HostFingerprint != "" && hostFP != target.HostFingerprint {
		return
	}
	if !VerifyExtendPeerPacket(&pkt, target.Token) {
		return
	}
	if err := c.replay.CheckAndRecord("invite:"+hostFP, pkt.Timestamp, pkt.Nonce); err != nil {
		return
	}

	sessKey := pkt.ExtendSessionID
	if sessKey == "" {
		sessKey = pkt.Nonce
	}
	nowMs := time.Now().UnixMilli()
	c.seenMu.Lock()
	for k, ts := range c.seenInvites {
		if nowMs-ts > 60_000 {
			delete(c.seenInvites, k)
		}
	}
	_, dup := c.seenInvites[sessKey]
	c.seenInvites[sessKey] = nowMs
	c.seenMu.Unlock()

	// Send ack back so host stops invite retransmission bursts cleanly.
	ack := ControlPacket{
		Type:            MsgExtendAck,
		Room:            target.Room,
		Role:            "client",
		CertFP:          c.identity.Fingerprint,
		PeerFP:          hostFP,
		ExtendSessionID: pkt.ExtendSessionID,
	}
	SignExtendPeerPacket(&ack, target.Token)
	if pkt.ExtendTransport == "relay" && (len(target.RelayServers) > 0 || strings.TrimSpace(target.ServerAddr) != "") {
		effRelays := ResolveEffectiveRelayEntries(target.RelayServers, target.ServerAddr, target.ServerToken, target.Token, 34880)
		ackSecret := ""
		if remote != nil {
			for _, re := range effRelays {
				if v4s, v6s, rErr := resolveServerEndpoints(re.Addr, 34880); rErr == nil {
					matched := false
					for _, a := range append(v4s, v6s...) {
						if a != nil && a.String() == normalizeUDPAddr(remote).String() {
							ackSecret = re.Token
							matched = true
							break
						}
					}
					if matched {
						break
					}
				}
			}
		} else if len(effRelays) > 0 {
			ackSecret = effRelays[0].Token
		}
		signServerControlPacket(&ack, ackSecret)
	}
	if ackRaw, err := encodeControlPacket(ack); err == nil && remote != nil && rxConn != nil {
		_, _ = rxConn.WriteToUDP(ackRaw, remote)
	}
	if dup {
		return
	}

	tran := "lan"
	if pkt.ExtendTransport == "relay" {
		tran = "relay"
	}
	prefRoute, prefAddr := chooseInviteEndpoint(pkt, remote, tran)
	var opts ExtendDisplayOptions
	if pkt.ExtendOptions != nil {
		opts = *pkt.ExtendOptions
	}
	opts.Placement = NormalizeExtendPlacement(opts.Placement)
	opts.Orientation = NormalizeExtendOrientation(opts.Orientation, opts.Width, opts.Height)
	if opts.FPS <= 0 {
		opts.FPS = 60
	}
	if opts.BitrateMbps <= 0 {
		opts.BitrateMbps = 14
	}
	if opts.ScalePercent <= 0 {
		opts.ScalePercent = defaultExtendScaleForResolution(opts.Width, opts.Height)
	}
	hostName := SanitizeDeviceName(pkt.HostName)
	if hostName == "" {
		hostName = SanitizeDeviceName(target.HostName)
	}
	if hostName == "" {
		hostName = target.Room
	}

	ev := ExtendInviteEvent{
		ProfileID:       target.ProfileID,
		Room:            target.Room,
		HostName:        hostName,
		HostFingerprint: hostFP,
		SessionID:       pkt.ExtendSessionID,
		Options:         opts,
		Transport:       tran,
		PreferredRoute:  prefRoute,
		PreferredAddr:   prefAddr,
		ReceivedAtMs:    nowMs,
	}
	select {
	case c.inviteCh <- ev:
	default:
	}
}

func chooseInviteEndpoint(pkt ControlPacket, remote *net.UDPAddr, transport string) (string, string) {
	if transport == "lan" {
		for _, a := range pkt.LocalAddrs {
			if ua, err := net.ResolveUDPAddr("udp4", a); err == nil && ua.Port > 0 && (isLocalLANOrPrivateIPv4(ua.IP) || ua.IP.IsLoopback()) {
				return RouteLanV4, ua.String()
			}
		}
		if remote != nil {
			if v4 := remote.IP.To4(); v4 != nil && (isLocalLANOrPrivateIPv4(v4) || v4.IsLoopback()) {
				return RouteLanV4, remote.String()
			}
		}
	}
	for _, c := range pkt.Candidates {
		if c.Kind == RouteLanV4 && c.Addr != "" {
			return RouteLanV4, c.Addr
		}
	}
	if pkt.PeerPublic != "" {
		return RouteP2PV4, pkt.PeerPublic
	}
	return "", ""
}
