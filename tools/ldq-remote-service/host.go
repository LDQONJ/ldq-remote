package tunnel

import (
	"context"
	"crypto/hmac"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quic-go/quic-go"
)

type HostConfig struct {
	ServerAddr          string
	RelayServers        []RelayServerEntry
	Room                string
	HostName            string
	Token               string
	ServerToken         string // Optional separate server token; defaults to Token when empty
	TargetAddr          string
	StreamTargetAddr    string // Local DirectStream encoder TCP target (defaults to 127.0.0.1:34890; "off" disables)
	DisableAutoStreamer bool   // Disable auto-launching sibling ldq-remote-streamer.exe when StreamTargetAddr is offline
	BindIP              string
	UseUPnP             bool
	StateDir            string // Persistent identity & trusted clients directory
	AllowClients        []string
	StrictMTLS          bool // If true, reject any client cert not already in TrustedClientStore during TLS handshake
	AutoPinClients      bool // Automatically pin client cert fingerprint after mutual EKM+token proof succeeds
	LanPairPort         int  // 0 = default 34881, -1 = disabled, -2 = ephemeral port :0
	EnableHostPipe      bool
	InServiceMode       bool                       // True when HostService runs in-process inside LdqTunnelService
	OnSendSAS           func() error               // Optional Session 0 SendSAS hook for Ctrl+Alt+Del
	WallpaperProvider   func() ([]byte, string, error) // Optional custom wallpaper snapshot provider for tests
	StopEventHandle     uint64
	SASEventHandle      uint64
	SessionEventHandle  uint64
}

type familyRegHealth struct {
	createdAt           time.Time
	lastAckAt           time.Time
	lastRebindAt        time.Time
	missingDesiredSince time.Time
	sendCountSinceAck   int
	consecutiveTimeouts int
}

type HostService struct {
	cfg                HostConfig
	hostName           string
	identity           *DeviceIdentity
	trusted            *TrustedClientStore
	pairing            *PairingManager
	replay             *ReplayGuard
	limiter            *FailLimiter
	dsMu               sync.RWMutex
	ds                 *dualStackTransport
	slot4              *familyTransportSlot
	slot6              *familyTransportSlot
	rebindMu           sync.Mutex
	srvMu              sync.RWMutex
	relayEntries       []RelayServerEntry
	configuredSrv4     []*net.UDPAddr
	configuredSrv6     []*net.UDPAddr
	srvAddrs4          []*net.UDPAddr
	srvAddrs6          []*net.UDPAddr
	srvAddrSet         map[string]bool
	configuredSecrets  map[string]string
	srvSecrets         map[string]string
	upnpMu             sync.Mutex
	upnp               *upnpMapping
	upnpBusy           atomic.Bool
	upnpWarned         atomic.Bool
	ignorePunch        bool
	pairNotifyCh       chan struct{}
	regNotifyCh        chan struct{}
	lanPairPortMu      sync.Mutex
	lanPairPortBound   int
	lanPairConn        *net.UDPConn
	extend             *ExtendDisplayManager
	activeConnsMu              sync.Mutex
	activeConns                map[*quic.Conn]string
	filePeersMu                sync.Mutex
	filePeers                  map[string]*hostFilePeer
	hostFileHub                *FileHub
	revPortsMu                 sync.Mutex
	revPorts                   map[int]*hostReverseClaim
	activeCtrlStreams          atomic.Int32
	streamerMu                 sync.Mutex
	streamerProc               *managedStreamerProc
	streamerExited             atomic.Bool
	updatingUntilNano          atomic.Int64
	activeStreamMu             sync.Mutex
	activeStreamCancel         func()
	activeStreamNotifyUpdating func()
	activeStreamDone           chan struct{}
	wallpaperMu         sync.Mutex
	wallpaperSrc        wallpaperCandidateSource
	wallpaperSnap       WallpaperSnapshot
	wallpaperCheckedAt  time.Time
	wallpaperRefreshing atomic.Bool
	regProbeMu         sync.Mutex
	regRttMs           map[string]int64
	regFirstDone       bool
	healthMu           sync.Mutex
	lastObservedPub    map[string]string
	lastJoinSig        string
	lastJoinLogAt      time.Time
	punchBurstsMu      sync.Mutex
	punchBursts        map[string]time.Time
	famHealth          map[string]*familyRegHealth
	registerInterval   time.Duration
	ackTimeout         time.Duration
	rebindCooldownBase time.Duration
	desiredBindIPsFn   func(bindIP string, wantV4, wantV6 bool) (string, string, bool, bool)
	rebindNewSlotFn    func(fam, bindIP string) (*familyTransportSlot, error)
	runCtx             context.Context
	runTLSCfg          *tls.Config
	runQCfg            *quic.Config
	runOnControl       func(raw []byte, remote *net.UDPAddr, fam string)
	runOnConn          func(conn *quic.Conn, mux *mediaMuxPacketConn, fam string)
	closeCh            chan struct{}
	closeOne           sync.Once
}

func StartHost(cfg HostConfig) (*HostService, error) {
	if cfg.TargetAddr == "" {
		cfg.TargetAddr = "127.0.0.1:3389"
	}
	if cfg.StreamTargetAddr == "" {
		cfg.StreamTargetAddr = "127.0.0.1:34890"
	}
	stateDir := strings.TrimSpace(cfg.StateDir)
	if stateDir == "" {
		stateDir = DefaultStateDir()
	}

	cfg.Room = strings.TrimSpace(cfg.Room)
	var identity *DeviceIdentity
	var err error
	if cfg.Room == "" {
		if diskCfg, lErr := LoadServiceConfig(ServiceConfigPath(stateDir)); lErr == nil && strings.TrimSpace(diskCfg.Room) != "" {
			cfg.Room = strings.TrimSpace(diskCfg.Room)
		} else if defRoom, defID, rErr := LoadOrCreateHostRoom(stateDir); rErr == nil && defRoom != "" {
			cfg.Room = defRoom
			identity = defID
		}
	}

	idPath := filepath.Join(stateDir, "host_identity.json")
	if identity == nil {
		commonName := "ldq-rdp-host"
		if cfg.Room != "" {
			commonName = "ldq-rdp-host-" + cfg.Room
		}
		identity, err = LoadOrCreateIdentity(idPath, commonName)
		if err != nil {
			return nil, fmt.Errorf("load/create host identity: %w", err)
		}
	}
	if cfg.Room == "" {
		cfg.Room = FormatDefaultRoom("", identity.Fingerprint)
	}

	allowPath := filepath.Join(stateDir, "authorized_clients.json")
	trusted := NewTrustedClientStore(allowPath, cfg.AllowClients)

	// Refuse anonymous unauthenticated exposure when neither token nor pinned client cert is provided:
	// auto-generate a strong persistent random token instead of leaving access open.
	if cfg.Token == "" && trusted.Count() == 0 {
		tokPath := filepath.Join(stateDir, "host.token")
		genTok, tokErr := LoadOrCreateHostToken(tokPath)
		if tokErr != nil {
			return nil, fmt.Errorf("generate host token: %w", tokErr)
		}
		cfg.Token = genTok
		log.Printf("[host] ⚠️ 未指定 -token 且无已绑定客户端指纹，已自动生成持久房间密钥并写入 %s", tokPath)
	}

	// Strict mTLS at handshake level activates automatically when StrictMTLS=true, static allowlist is set,
	// or dynamic paired devices exist without AutoPinClients.
	strictHandshake := cfg.StrictMTLS || trusted.HasStaticAllowlist() || (!cfg.AutoPinClients && trusted.Count() > 0)

	effRelays := ResolveEffectiveRelayEntries(cfg.RelayServers, cfg.ServerAddr, cfg.ServerToken, cfg.Token, 34880)
	if len(effRelays) > 0 {
		cfg.ServerAddr = RelayServerAddrsString(effRelays, 34880)
	}

	hostName := SanitizeDeviceName(cfg.HostName)
	if hostName == "" {
		hostName = DefaultHostDisplayName()
	}

	var srv4, srv6 []*net.UDPAddr
	var cfgSecrets map[string]string
	if len(effRelays) > 0 {
		var rErr error
		srv4, srv6, _, _, cfgSecrets, rErr = resolveRelayServerEndpointsOrdered(context.Background(), effRelays, 34880)
		if rErr != nil {
			log.Printf("[host] ⚠️ 暂无法解析中转服务器 %q (%v)，先以局域网直连模式启动并在后台持续重试解析", cfg.ServerAddr, rErr)
		}
	}

	ds, err := newDualStackTransport(cfg.BindIP, true, true)
	if err != nil {
		return nil, fmt.Errorf("bind dual-stack udp: %w", err)
	}
	srvSet := make(map[string]bool)
	for _, a := range srv4 {
		srvSet[a.String()] = true
	}
	for _, a := range srv6 {
		srvSet[a.String()] = true
	}

	var bindDesc []string
	if ds.conn4 != nil {
		if ds.boundV4 != "" {
			bindDesc = append(bindDesc, fmt.Sprintf("v4=%s:%d(物理绑定)", ds.boundV4, ds.port4()))
		} else {
			bindDesc = append(bindDesc, fmt.Sprintf("v4=0.0.0.0:%d", ds.port4()))
		}
	}
	if ds.conn6 != nil {
		if ds.boundV6 != "" {
			bindDesc = append(bindDesc, fmt.Sprintf("v6=[%s]:%d(物理GUA)", ds.boundV6, ds.port6()))
		} else {
			bindDesc = append(bindDesc, fmt.Sprintf("v6=[::]:%d", ds.port6()))
		}
	}
	log.Printf("[host] 绑定 UDP 通道: %s", strings.Join(bindDesc, ", "))
	log.Printf("[host] 电脑端证书指纹 (SHA-256): %s", identity.Fingerprint)
	log.Printf("[host] 双向 mTLS=%v | 严格白名单模式=%v | 已信任设备数=%d",
		true, strictHandshake, trusted.Count())

	if (cfg.InServiceMode || cfg.StopEventHandle != 0) && !cfg.DisableAutoStreamer &&
		!strings.EqualFold(strings.TrimSpace(cfg.StreamTargetAddr), "off") &&
		!strings.EqualFold(strings.TrimSpace(cfg.StreamTargetAddr), "none") {
		CleanupStaleUserStreamer()
		if rErr := RestorePhysicalDisplaysViaStreamer(); rErr != nil {
			log.Printf("[host] ⚠️ 启动前恢复物理显示器状态失败: %v", rErr)
		}
	}

	var mapping *upnpMapping
	if cfg.UseUPnP && ds.conn4 != nil {
		if m, uerr := setupUPnPMapping(ds.boundV4, ds.port4()); uerr != nil {
			log.Printf("[host] ⚠️ UPnP 映射未开启 (%v)，仍继续常规打洞与中继", uerr)
		} else {
			mapping = m
			log.Printf("[host] ✅ 路由器 UPnP 映射已开启: WAN=%s:%d -> 本机=%s:%d",
				m.externalIP, m.externalPort, m.internalIP, m.internalPort)
		}
	}

	var s4, s6 *familyTransportSlot
	if ds.conn4 != nil {
		s4 = &familyTransportSlot{fam: "v4", conn: ds.conn4, mux: ds.mux4, tr: ds.tr4, bound: ds.boundV4}
	}
	if ds.conn6 != nil {
		s6 = &familyTransportSlot{fam: "v6", conn: ds.conn6, mux: ds.mux6, tr: ds.tr6, bound: ds.boundV6}
	}
	ds = buildDualStackSnapshot(s4, s6)

	now := time.Now()
	svc := &HostService{
		cfg:                cfg,
		hostName:           hostName,
		identity:           identity,
		trusted:            trusted,
		pairing:            NewPairingManager(),
		replay:             NewReplayGuard(),
		limiter:            NewFailLimiter(6, 2*time.Minute, 3*time.Minute),
		ds:                 ds,
		slot4:              s4,
		slot6:              s6,
		relayEntries:       effRelays,
		configuredSrv4:     append([]*net.UDPAddr(nil), srv4...),
		configuredSrv6:     append([]*net.UDPAddr(nil), srv6...),
		configuredSecrets:  cfgSecrets,
		srvSecrets:         make(map[string]string),
		srvAddrSet:         srvSet,
		upnp:               mapping,
		pairNotifyCh:       make(chan struct{}, 2),
		regNotifyCh:        make(chan struct{}, 2),
		activeConns:        make(map[*quic.Conn]string),
		filePeers:          make(map[string]*hostFilePeer),
		hostFileHub:        NewFileHub(),
		regRttMs:           make(map[string]int64),
		lastObservedPub:    make(map[string]string),
		punchBursts:        make(map[string]time.Time),
		famHealth: map[string]*familyRegHealth{
			"v4": {createdAt: now},
			"v6": {createdAt: now},
		},
		registerInterval:   12 * time.Second,
		ackTimeout:         45 * time.Second,
		rebindCooldownBase: 90 * time.Second,
		desiredBindIPsFn:   desiredAutoBindIPs,
		rebindNewSlotFn:    newFamilyTransportSlot,
		closeCh:            make(chan struct{}),
	}
	svc.srvMu.Lock()
	svc.rebuildServerTargetsLocked()
	svc.srvMu.Unlock()
	svc.extend = NewExtendDisplayManager(ExtendHostDeps{
		HostIdentity: func() (string, string, string, string, string, []string) {
			return svc.cfg.Room, svc.cfg.Token, svc.uniformRelaySecret(), svc.identity.Fingerprint, svc.hostName, svc.collectAdvertiseLocalAddrs()
		},
		IsTrusted: func(fp string) bool {
			return !svc.isStrictAllowlistActive() || svc.trusted.IsAllowed(fp)
		},
		ListTrusted: func() []AuthorizedClientInfo {
			return BuildAuthorizedClientList(ServiceConfig{
				StateDir:     svc.cfg.StateDir,
				AllowClients: svc.cfg.AllowClients,
			})
		},
		QueryVDD:           QueryVDDStatus,
		IsRemoteControlled: svc.IsRemoteControlled,
		SendPacket: func(pkt ControlPacket, lanDst *net.UDPAddr, sendRelay bool) {
			if lanDst != nil {
				if raw, err := encodeControlPacket(pkt); err == nil {
					svc.lanPairPortMu.Lock()
					lanConn := svc.lanPairConn
					svc.lanPairPortMu.Unlock()
					if lanConn != nil {
						_, _ = lanConn.WriteToUDP(raw, lanDst)
					} else {
						if dsCur := svc.currentTransport(); dsCur != nil {
							_ = dsCur.writeRaw(raw, lanDst)
						}
					}
				}
			}
			if sendRelay && svc.hasServerTargets() {
				svc.sendSignedServerMsg(pkt)
			}
		},
	})
	return svc, nil
}

func (h *HostService) currentTransport() *dualStackTransport {
	if h == nil {
		return nil
	}
	h.dsMu.RLock()
	ds := h.ds
	h.dsMu.RUnlock()
	return ds
}

func (h *HostService) hasActiveConns() bool {
	if h == nil {
		return false
	}
	h.activeConnsMu.Lock()
	n := len(h.activeConns)
	h.activeConnsMu.Unlock()
	return n > 0
}

func (h *HostService) isClosed() bool {
	if h == nil {
		return true
	}
	select {
	case <-h.closeCh:
		return true
	default:
		return false
	}
}

func (h *HostService) Fingerprint() string {
	return h.identity.Fingerprint
}

func (h *HostService) LocalPort() int {
	ds := h.currentTransport()
	if p4 := ds.port4(); p4 > 0 {
		return p4
	}
	return ds.port6()
}

func (h *HostService) LocalPort6() int {
	return h.currentTransport().port6()
}

func (h *HostService) BoundLanPairPort() int {
	h.lanPairPortMu.Lock()
	defer h.lanPairPortMu.Unlock()
	return h.lanPairPortBound
}

func (h *HostService) isServerAddr(addr net.Addr) bool {
	if addr == nil {
		return false
	}
	key := addr.String()
	if ua, ok := addr.(*net.UDPAddr); ok {
		if norm := normalizeUDPAddr(ua); norm != nil {
			key = norm.String()
		}
	}
	h.srvMu.RLock()
	ok := h.srvAddrSet[key]
	h.srvMu.RUnlock()
	return ok
}

func (h *HostService) limitKeyForPeer(addr net.Addr, clientFP string) string {
	normFP := NormalizeFingerprint(clientFP)
	if h.isServerAddr(addr) {
		// Relay/signaling server IPs are shared across clients; rate-limit per client fingerprint instead.
		if len(normFP) == 64 {
			return "fp:" + normFP
		}
		return ""
	}
	return ipLimiterKey(addr)
}

func (h *HostService) isPeerBlocked(addr net.Addr, clientFP string) bool {
	if key := h.limitKeyForPeer(addr, clientFP); key != "" && h.limiter.IsBlockedKey(key) {
		return true
	}
	if normFP := NormalizeFingerprint(clientFP); len(normFP) == 64 && h.limiter.IsBlockedKey("fp:"+normFP) {
		return true
	}
	return false
}

func (h *HostService) recordAuthFailure(addr net.Addr, clientFP string) bool {
	return h.limiter.RecordFailureKey(h.limitKeyForPeer(addr, clientFP))
}

func (h *HostService) recordAuthSuccess(addr net.Addr, clientFP string) {
	if key := h.limitKeyForPeer(addr, clientFP); key != "" {
		h.limiter.RecordSuccessKey(key)
	}
	if normFP := NormalizeFingerprint(clientFP); len(normFP) == 64 {
		h.limiter.RecordSuccessKey("fp:" + normFP)
	}
}

func (h *HostService) getServerTargets() (v4 []*net.UDPAddr, v6 []*net.UDPAddr) {
	h.srvMu.RLock()
	v4 = append(v4, h.srvAddrs4...)
	v6 = append(v6, h.srvAddrs6...)
	h.srvMu.RUnlock()
	return v4, v6
}

func (h *HostService) hasServerTargets() bool {
	h.srvMu.RLock()
	has := len(h.srvAddrs4) > 0 || len(h.srvAddrs6) > 0
	h.srvMu.RUnlock()
	return has
}

func (h *HostService) rebuildServerTargetsLocked() {
	set := make(map[string]bool)
	secrets := make(map[string]string, len(h.configuredSecrets))
	for k, v := range h.configuredSecrets {
		secrets[k] = v
	}
	v4 := make([]*net.UDPAddr, 0, len(h.configuredSrv4))
	v6 := make([]*net.UDPAddr, 0, len(h.configuredSrv6))
	for _, a := range h.configuredSrv4 {
		if a == nil {
			continue
		}
		key := a.String()
		if set[key] {
			continue
		}
		set[key] = true
		v4 = append(v4, a)
	}
	for _, a := range h.configuredSrv6 {
		if a == nil {
			continue
		}
		key := a.String()
		if set[key] {
			continue
		}
		set[key] = true
		v6 = append(v6, a)
	}
	h.srvAddrs4 = v4
	h.srvAddrs6 = v6
	h.srvAddrSet = set
	h.srvSecrets = secrets
}

func (h *HostService) secretForServerAddr(addr *net.UDPAddr) (string, bool) {
	if h == nil || addr == nil {
		return "", false
	}
	key := addr.String()
	if norm := normalizeUDPAddr(addr); norm != nil {
		key = norm.String()
	}
	h.srvMu.RLock()
	known := h.srvAddrSet[key]
	sec := h.srvSecrets[key]
	h.srvMu.RUnlock()
	return sec, known
}

func (h *HostService) verifyServerPacket(addr *net.UDPAddr, pkt *ControlPacket) (string, bool) {
	sec, known := h.secretForServerAddr(addr)
	if !known {
		return "", false
	}
	if sec != "" && !VerifyControlHMAC(pkt, "ldq-server", sec) {
		return "", false
	}
	return sec, true
}

func (h *HostService) signServerPacketForAddr(pkt *ControlPacket, addr *net.UDPAddr) {
	sec, _ := h.secretForServerAddr(addr)
	signServerControlPacket(pkt, sec)
}

func (h *HostService) uniformRelaySecret() string {
	h.srvMu.RLock()
	entries := append([]RelayServerEntry(nil), h.relayEntries...)
	h.srvMu.RUnlock()
	if tok, ok := uniformRelayServerToken(entries); ok {
		return tok
	}
	return ""
}

func sameUDPAddrSlice(a, b []*net.UDPAddr) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] == nil || b[i] == nil {
			if a[i] != b[i] {
				return false
			}
			continue
		}
		if a[i].String() != b[i].String() {
			return false
		}
	}
	return true
}

func (h *HostService) refreshConfiguredServers(ctx context.Context) bool {
	if len(h.relayEntries) == 0 {
		return false
	}
	v4s, v6s, _, _, cfgSecrets, err := resolveRelayServerEndpointsOrdered(ctx, h.relayEntries, 34880)
	if err != nil {
		return false
	}
	h.srvMu.Lock()
	changed := !sameUDPAddrSlice(h.configuredSrv4, v4s) || !sameUDPAddrSlice(h.configuredSrv6, v6s)
	h.configuredSrv4 = v4s
	h.configuredSrv6 = v6s
	h.configuredSecrets = cfgSecrets
	h.rebuildServerTargetsLocked()
	h.srvMu.Unlock()
	if changed {
		select {
		case h.regNotifyCh <- struct{}{}:
		default:
		}
	}
	return changed
}

func (h *HostService) effectiveRelayEntries() []RelayServerEntry {
	h.srvMu.RLock()
	base := append([]RelayServerEntry(nil), h.relayEntries...)
	h.srvMu.RUnlock()
	return NormalizeRelayServerEntries(base, 34880)
}

func (h *HostService) effectiveServerAddrString() string {
	return RelayServerAddrsString(h.effectiveRelayEntries(), 34880)
}

func (h *HostService) collectAdvertiseLocalAddrs() []string {
	ds := h.currentTransport()
	addrs := collectLocalDualStackAddrs(ds.port4(), ds.port6())
	if ds != nil {
		if ds.boundV4 == "127.0.0.1" && ds.port4() > 0 {
			addrs = append(addrs, net.JoinHostPort("127.0.0.1", strconv.Itoa(ds.port4())))
		}
		if ds.boundV6 == "::1" && ds.port6() > 0 {
			addrs = append(addrs, formatHostPort("::1", ds.port6()))
		}
	}
	return addrs
}

func (h *HostService) StartPairing() (PairingStatusReply, error) {
	effRelays := h.effectiveRelayEntries()
	effAddr := RelayServerAddrsString(effRelays, 34880)
	legacyTok := ""
	if common, ok := uniformRelayServerToken(effRelays); ok {
		legacyTok = common
	}
	opts := PairingStartOptions{
		HostName:        h.hostName,
		ServerAddr:      effAddr,
		RelayServers:    effRelays,
		Room:            h.cfg.Room,
		Token:           h.cfg.Token,
		ServerToken:     legacyTok,
		HostFingerprint: h.identity.Fingerprint,
		LocalAddrs:      h.collectAdvertiseLocalAddrs(),
	}
	reply, err := h.pairing.Start(opts)
	if err != nil {
		return reply, err
	}
	log.Printf("[host] 🔗 已开启设备配对窗口 (host=%s, expires=%ds)",
		h.hostName, reply.RemainingSec)
	h.notifyPairServerSync()
	return reply, nil
}

func (h *HostService) CancelPairing() PairingStatusReply {
	_, oldKey, _, _, _, _ := h.pairing.ActiveCredentials()
	reply := h.pairing.Cancel()
	if oldKey != "" && h.hasServerTargets() {
		h.sendPairRegisterPacket(oldKey, 0)
	}
	return reply
}

func (h *HostService) PairingStatus() PairingStatusReply {
	return h.pairing.Status()
}

func (h *HostService) SyncTrustedClients() {
	h.trusted.Reload()
	type revokeTarget struct {
		conn *quic.Conn
		fp   string
	}
	h.activeConnsMu.Lock()
	var revoke []revokeTarget
	for c, fp := range h.activeConns {
		if !h.trusted.IsAllowed(fp) {
			revoke = append(revoke, revokeTarget{conn: c, fp: fp})
		}
	}
	h.activeConnsMu.Unlock()
	for _, target := range revoke {
		log.Printf("[host] 🔌 检测到设备已从白名单移除，主动断开活跃隧道: fp=%s", ShortFingerprint(target.fp))
		_ = target.conn.CloseWithError(403, "device unpaired")
	}
}

const hostUpdateLeaseDuration = 45 * time.Second

func (h *HostService) isUpdating() bool {
	if h == nil {
		return false
	}
	until := h.updatingUntilNano.Load()
	return until > 0 && time.Now().UnixNano() < until
}

// BeginHostUpdate notifies all active remote sessions that the host is shutting down for
// an in-place upgrade/reinstall so clients switch to an updating wait state instead of failing.
func (h *HostService) BeginHostUpdate() {
	if h == nil {
		return
	}
	nowNano := time.Now().UnixNano()
	until := nowNano + int64(hostUpdateLeaseDuration)
	prev := h.updatingUntilNano.Swap(until)
	if prev == 0 || nowNano >= prev {
		log.Printf("[host] 🔄 收到安装/升级通知，正在通知活跃远控客户端进入更新等待状态...")
	}

	h.activeStreamMu.Lock()
	notifyStream := h.activeStreamNotifyUpdating
	h.activeStreamMu.Unlock()
	if notifyStream != nil {
		notifyStream()
		time.Sleep(150 * time.Millisecond)
	}

	h.activeConnsMu.Lock()
	conns := make([]*quic.Conn, 0, len(h.activeConns))
	for c := range h.activeConns {
		if c != nil {
			conns = append(conns, c)
		}
	}
	h.activeConnsMu.Unlock()

	if len(conns) > 0 {
		for _, c := range conns {
			_ = c.CloseWithError(QuicAppErrHostUpdating, HostUpdatingReason)
		}
		// Give quic-go a brief window to flush CONNECTION_CLOSE frames onto the UDP socket before stop.
		time.Sleep(120 * time.Millisecond)
	}
}

// IsRemoteControlled reports whether an incoming remote-control stream (DirectStream
// control or RDP TCP proxy, excluding wireless extended display sessions) is currently active.
func (h *HostService) IsRemoteControlled() bool {
	return h != nil && h.activeCtrlStreams.Load() > 0
}

func (h *HostService) ExtendDisplayStatus() ExtendDisplayStatusReply {
	if h == nil || h.extend == nil {
		return ExtendDisplayStatusReply{
			RemoteControlled: h.IsRemoteControlled(),
			Placement:        "right",
		}
	}
	st := h.extend.Status()
	st.RemoteControlled = st.RemoteControlled || h.IsRemoteControlled()
	return st
}

func (h *HostService) HandleControlPipeRequest(req PipeRequest) PipeResponse {
	switch req.Action {
	case PipeActionPing:
		return PipeResponse{OK: true}
	case PipeActionStartPairing:
		st, err := h.StartPairing()
		if err != nil {
			return PipeResponse{OK: false, Error: err.Error()}
		}
		return PipeResponse{OK: true, Pairing: &st}
	case PipeActionCancelPairing:
		st := h.CancelPairing()
		return PipeResponse{OK: true, Pairing: &st}
	case PipeActionGetPairing:
		st := h.pairing.Status()
		return PipeResponse{OK: true, Pairing: &st}
	case PipeActionSyncClients:
		h.SyncTrustedClients()
		return PipeResponse{OK: true}
	case PipeActionHostUpdating:
		h.BeginHostUpdate()
		return PipeResponse{OK: true}
	case PipeActionExtendStatus:
		st := h.ExtendDisplayStatus()
		return PipeResponse{OK: true, Extend: &st}
	case PipeActionExtendConnect:
		if h.extend == nil {
			return PipeResponse{OK: false, Error: "无线副屏模块未初始化"}
		}
		st, err := h.extend.Connect(req.Fingerprint, req.ExtendPlacement)
		if err != nil {
			return PipeResponse{OK: false, Error: err.Error()}
		}
		return PipeResponse{OK: true, Extend: &st}
	case PipeActionExtendUpdate:
		if h.extend == nil {
			return PipeResponse{OK: false, Error: "无线副屏模块未初始化"}
		}
		opts := ExtendDisplayOptions{}
		if req.ExtendOptions != nil {
			opts = *req.ExtendOptions
		}
		if req.ExtendPlacement != "" {
			opts.Placement = req.ExtendPlacement
		}
		st, err := h.extend.Update(opts)
		if err != nil {
			return PipeResponse{OK: false, Error: err.Error()}
		}
		return PipeResponse{OK: true, Extend: &st}
	case PipeActionExtendDisconnect:
		if h.extend == nil {
			return PipeResponse{OK: false, Error: "无线副屏模块未初始化"}
		}
		st, err := h.extend.Disconnect()
		if err != nil {
			return PipeResponse{OK: false, Error: err.Error()}
		}
		return PipeResponse{OK: true, Extend: &st}
	case PipeActionFilePeers, PipeActionFileRoots, PipeActionFileList,
		PipeActionFileMkdir, PipeActionFileRename, PipeActionFileDelete,
		PipeActionFileStartTransfer, PipeActionFileCancelTransfer, PipeActionFileRetryTransfer,
		PipeActionFileClearTransfers, PipeActionFileTransfers:
		return h.handleFilePipeRequest(req)
	default:
		return PipeResponse{OK: false, Error: fmt.Sprintf("host unsupported pipe action: %s", req.Action)}
	}
}

func (h *HostService) notifyPairServerSync() {
	select {
	case h.pairNotifyCh <- struct{}{}:
	default:
	}
}

func (h *HostService) recordServerRegisterRTT(addr string, sentNs int64) bool {
	if h == nil || addr == "" || sentNs <= 0 {
		return false
	}
	diffNs := time.Now().UnixNano() - sentNs
	if diffNs <= 0 || diffNs > int64(5*time.Second) {
		return false
	}
	sampleMs := (diffNs + 500_000) / 1_000_000
	if sampleMs < 1 {
		sampleMs = 1
	}
	h.regProbeMu.Lock()
	if h.regRttMs == nil {
		h.regRttMs = make(map[string]int64)
	}
	prev := h.regRttMs[addr]
	if prev > 0 {
		h.regRttMs[addr] = (prev*6 + sampleMs*4 + 5) / 10
	} else {
		h.regRttMs[addr] = sampleMs
	}
	needQuickNotify := !h.regFirstDone
	h.regFirstDone = true
	h.regProbeMu.Unlock()
	return needQuickNotify
}

func (h *HostService) getServerRegisterRTT(addr string) int64 {
	if h == nil || addr == "" {
		return 0
	}
	h.regProbeMu.Lock()
	defer h.regProbeMu.Unlock()
	return h.regRttMs[addr]
}

func (h *HostService) recordRegisterSent(fam string) {
	if h == nil || fam == "" {
		return
	}
	h.healthMu.Lock()
	if h.famHealth == nil {
		h.famHealth = make(map[string]*familyRegHealth)
	}
	fh := h.famHealth[fam]
	if fh == nil {
		fh = &familyRegHealth{createdAt: time.Now()}
		h.famHealth[fam] = fh
	}
	fh.sendCountSinceAck++
	h.healthMu.Unlock()
}

func (h *HostService) recordRegisterAck(fam string, now time.Time) {
	if h == nil || fam == "" {
		return
	}
	h.healthMu.Lock()
	if h.famHealth == nil {
		h.famHealth = make(map[string]*familyRegHealth)
	}
	fh := h.famHealth[fam]
	if fh == nil {
		fh = &familyRegHealth{createdAt: now}
		h.famHealth[fam] = fh
	}
	fh.lastAckAt = now
	fh.sendCountSinceAck = 0
	fh.consecutiveTimeouts = 0
	h.healthMu.Unlock()
}

func (h *HostService) sendRegisterPerServer(base ControlPacket) {
	ds := h.currentTransport()
	if ds == nil {
		return
	}
	srv4, srv6 := h.getServerTargets()
	sendToList := func(fam string, tr *quic.Transport, list []*net.UDPAddr) {
		if tr == nil || len(list) == 0 {
			return
		}
		h.recordRegisterSent(fam)
		for _, sa := range list {
			if sa == nil {
				continue
			}
			pkt := base
			pkt.SentNs = time.Now().UnixNano()
			pkt.RelayRttMs = h.getServerRegisterRTT(sa.String())
			h.signServerPacketForAddr(&pkt, sa)
			if raw, err := encodeControlPacket(pkt); err == nil {
				_ = ds.writeRaw(raw, sa)
			}
		}
	}
	sendToList("v4", ds.tr4, srv4)
	sendToList("v6", ds.tr6, srv6)
}

func (h *HostService) sendSignedServerMsg(pkt ControlPacket) {
	ds := h.currentTransport()
	if ds == nil {
		return
	}
	srv4, srv6 := h.getServerTargets()
	sendList := func(list []*net.UDPAddr) {
		for _, a := range list {
			if a == nil {
				continue
			}
			perPkt := pkt
			perPkt.Sig = ""
			h.signServerPacketForAddr(&perPkt, a)
			if raw, err := encodeControlPacket(perPkt); err == nil {
				_ = ds.writeRaw(raw, a)
			}
		}
	}
	if ds.tr4 != nil {
		sendList(srv4)
	}
	if ds.tr6 != nil {
		sendList(srv6)
	}
}

func (h *HostService) sendPairRegisterPacket(pairKey string, remSec int) {
	if !h.hasServerTargets() || pairKey == "" {
		return
	}
	h.sendSignedServerMsg(ControlPacket{
		Type:         MsgPairRegister,
		Room:         h.cfg.Room,
		Role:         "host",
		CertFP:       h.identity.Fingerprint,
		LocalAddrs:   h.collectAdvertiseLocalAddrs(),
		PairKey:      pairKey,
		HostName:     h.hostName,
		RemainingSec: remSec,
	})
}

func (h *HostService) renewUPnPAsync() {
	if h == nil || !h.cfg.UseUPnP || h.isClosed() {
		return
	}
	if !h.upnpBusy.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer h.upnpBusy.Store(false)
		h.upnpMu.Lock()
		cur := h.upnp
		h.upnpMu.Unlock()
		if cur == nil || h.isClosed() {
			return
		}
		if err := cur.Renew(); err != nil {
			ds := h.currentTransport()
			if ds != nil && ds.port4() > 0 {
				if fresh, rErr := setupUPnPMapping(ds.boundV4, ds.port4()); rErr == nil && fresh != nil {
					h.upnpMu.Lock()
					prev := h.upnp
					h.upnp = fresh
					h.upnpMu.Unlock()
					if prev != nil && prev != cur {
						_ = prev.Close()
					}
					h.upnpWarned.Store(false)
					log.Printf("[host] ✅ 路由器 UPnP 映射已重连恢复: WAN=%s:%d -> 本机=%s:%d",
						fresh.externalIP, fresh.externalPort, fresh.internalIP, fresh.internalPort)
					return
				}
			}
			if h.upnpWarned.CompareAndSwap(false, true) {
				log.Printf("[host] UPnP 续租失败: %v", err)
			}
		} else {
			h.upnpWarned.Store(false)
		}
	}()
}

func (h *HostService) refreshUPnPAsync(boundV4 string, port4 int) {
	if h == nil || !h.cfg.UseUPnP || port4 <= 0 || h.isClosed() {
		return
	}
	go func() {
		h.upnpMu.Lock()
		old := h.upnp
		h.upnp = nil
		h.upnpMu.Unlock()
		if old != nil {
			_ = old.Close()
		}
		if h.isClosed() {
			return
		}
		fresh, err := setupUPnPMapping(boundV4, port4)
		if err != nil {
			if h.upnpWarned.CompareAndSwap(false, true) {
				log.Printf("[host] ⚠️ UDP 通道重建后 UPnP 映射更新失败 (%v)，仍继续打洞与中继", err)
			}
			return
		}
		if h.isClosed() {
			_ = fresh.Close()
			return
		}
		h.upnpMu.Lock()
		h.upnp = fresh
		h.upnpMu.Unlock()
		h.upnpWarned.Store(false)
		log.Printf("[host] ✅ 路由器 UPnP 映射已更新: WAN=%s:%d -> 本机=%s:%d",
			fresh.externalIP, fresh.externalPort, fresh.internalIP, fresh.internalPort)
	}()
}

func (h *HostService) rebindTransportFamily(fam string, consecutiveTimeoutBump bool) (oldPort, newPort int, oldBound, newBound string, ok bool) {
	if h == nil || (fam != "v4" && fam != "v6") {
		return 0, 0, "", "", false
	}
	h.rebindMu.Lock()
	defer h.rebindMu.Unlock()

	h.dsMu.RLock()
	parentCtx := h.runCtx
	tlsCfg := h.runTLSCfg
	qCfg := h.runQCfg
	onControl := h.runOnControl
	onConn := h.runOnConn
	curSlot := h.slot4
	if fam == "v6" {
		curSlot = h.slot6
	}
	h.dsMu.RUnlock()

	if h.isClosed() || parentCtx == nil || parentCtx.Err() != nil || tlsCfg == nil || qCfg == nil || onControl == nil || onConn == nil {
		return 0, 0, "", "", false
	}
	if h.isUpdating() || h.hasActiveConns() || h.pairing.HasActiveSession() {
		return 0, 0, "", "", false
	}

	oldPort = curSlot.port()
	if curSlot != nil {
		oldBound = curSlot.bound
	}

	newSlotFn := h.rebindNewSlotFn
	if newSlotFn == nil {
		newSlotFn = newFamilyTransportSlot
	}
	// Allocate and bind the fresh UDP socket BEFORE closing the stale one so the OS assigns
	// a brand-new ephemeral source port and escapes any broken router/CGNAT conntrack mapping.
	nextSlot, err := newSlotFn(fam, h.cfg.BindIP)
	if err != nil {
		log.Printf("[host] ⚠️ 自动重建 UDP %s 通道失败: %v", fam, err)
		return oldPort, 0, oldBound, "", false
	}
	if err := nextSlot.start(parentCtx, tlsCfg, qCfg, onControl, onConn); err != nil {
		nextSlot.close()
		log.Printf("[host] ⚠️ 启动新建 UDP %s 监听失败: %v", fam, err)
		return oldPort, 0, oldBound, "", false
	}
	newPort = nextSlot.port()
	newBound = nextSlot.bound

	h.dsMu.Lock()
	if h.isClosed() || h.runCtx == nil || h.runCtx.Err() != nil {
		h.dsMu.Unlock()
		nextSlot.close()
		return oldPort, 0, oldBound, "", false
	}
	var prevSlot *familyTransportSlot
	if fam == "v4" {
		prevSlot = h.slot4
		h.slot4 = nextSlot
	} else {
		prevSlot = h.slot6
		h.slot6 = nextSlot
	}
	h.ds = buildDualStackSnapshot(h.slot4, h.slot6)
	h.dsMu.Unlock()

	now := time.Now()
	h.healthMu.Lock()
	if h.lastObservedPub != nil {
		delete(h.lastObservedPub, fam)
	}
	if h.famHealth == nil {
		h.famHealth = make(map[string]*familyRegHealth)
	}
	fh := h.famHealth[fam]
	if fh == nil {
		fh = &familyRegHealth{}
		h.famHealth[fam] = fh
	}
	fh.createdAt = now
	fh.lastRebindAt = now
	fh.missingDesiredSince = time.Time{}
	fh.sendCountSinceAck = 0
	if consecutiveTimeoutBump {
		fh.consecutiveTimeouts++
	} else {
		fh.consecutiveTimeouts = 0
	}
	h.healthMu.Unlock()

	if prevSlot != nil {
		prevSlot.close()
	}
	if fam == "v4" {
		h.refreshUPnPAsync(newBound, newPort)
	}
	select {
	case h.regNotifyCh <- struct{}{}:
	default:
	}
	return oldPort, newPort, oldBound, newBound, true
}

func formatBoundAddrDesc(bound string, port int, fallbackHost string) string {
	host := strings.TrimSpace(bound)
	if host == "" {
		host = fallbackHost
	}
	return formatHostPort(host, port)
}

func (h *HostService) evaluateTransportHealth(ctx context.Context) {
	if h == nil || ctx == nil || ctx.Err() != nil || h.isClosed() || h.isUpdating() || h.hasActiveConns() || h.pairing.HasActiveSession() {
		return
	}
	h.dsMu.RLock()
	s4, s6 := h.slot4, h.slot6
	h.dsMu.RUnlock()

	hasV4, hasV6 := s4 != nil, s6 != nil
	var boundV4, boundV6 string
	if s4 != nil {
		boundV4 = s4.bound
	}
	if s6 != nil {
		boundV6 = s6.bound
	}

	desiredFn := h.desiredBindIPsFn
	if desiredFn == nil {
		desiredFn = desiredAutoBindIPs
	}
	wantV4IP, wantV6IP, trackV4, trackV6 := desiredFn(h.cfg.BindIP, hasV4, hasV6)

	now := time.Now()
	ackTimeout := h.ackTimeout
	if ackTimeout <= 0 {
		ackTimeout = 45 * time.Second
	}
	cooldownBase := h.rebindCooldownBase
	if cooldownBase <= 0 {
		cooldownBase = 90 * time.Second
	}
	reboundFam := make(map[string]bool)

	checkIPChange := func(fam, curBound, wantIP string, tracked bool) {
		if !tracked {
			return
		}
		h.healthMu.Lock()
		fh := h.famHealth[fam]
		if fh == nil {
			fh = &familyRegHealth{createdAt: now}
			h.famHealth[fam] = fh
		}
		lastRebind := fh.lastRebindAt
		missingSince := fh.missingDesiredSince
		h.healthMu.Unlock()

		if wantIP != "" {
			if !missingSince.IsZero() {
				h.healthMu.Lock()
				if cur := h.famHealth[fam]; cur != nil {
					cur.missingDesiredSince = time.Time{}
				}
				h.healthMu.Unlock()
			}
			if wantIP != curBound && (lastRebind.IsZero() || now.Sub(lastRebind) >= 3*time.Second) {
				oldPort, newPort, oldB, newB, ok := h.rebindTransportFamily(fam, false)
				if ok {
					reboundFam[fam] = true
					fallbackHost := "::"
					if fam == "v4" {
						fallbackHost = "0.0.0.0"
					}
					log.Printf("[host] 🔄 检测到本机物理 %s 地址变更 (%s -> %s)，已自动重建 UDP 通道",
						strings.ToUpper(fam),
						formatBoundAddrDesc(oldB, oldPort, fallbackHost),
						formatBoundAddrDesc(newB, newPort, fallbackHost))
				}
			}
			return
		}

		// Bound GUA disappeared completely (e.g. modem dropped IPv6): clear dead binding after brief grace.
		if curBound != "" {
			if missingSince.IsZero() {
				h.healthMu.Lock()
				if cur := h.famHealth[fam]; cur != nil && cur.missingDesiredSince.IsZero() {
					cur.missingDesiredSince = now
				}
				h.healthMu.Unlock()
				return
			}
			if now.Sub(missingSince) >= 20*time.Second && (lastRebind.IsZero() || now.Sub(lastRebind) >= 15*time.Second) {
				oldPort, newPort, oldB, newB, ok := h.rebindTransportFamily(fam, false)
				if ok {
					reboundFam[fam] = true
					fallbackHost := "::"
					if fam == "v4" {
						fallbackHost = "0.0.0.0"
					}
					log.Printf("[host] 🔄 检测到原绑定 %s 地址已失效，已切换通道 %s -> %s",
						strings.ToUpper(fam),
						formatBoundAddrDesc(oldB, oldPort, fallbackHost),
						formatBoundAddrDesc(newB, newPort, fallbackHost))
				}
			}
		}
	}

	if hasV6 {
		checkIPChange("v6", boundV6, wantV6IP, trackV6)
	}
	if hasV4 {
		checkIPChange("v4", boundV4, wantV4IP, trackV4)
	}

	// Watchdog for router/CGNAT UDP blackholes where packets leave the same port cleanly
	// without server MsgRegistered ACKs coming back.
	srv4, srv6 := h.getServerTargets()
	checkHeartbeatTimeout := func(fam string, hasSlot bool, targetCount int) {
		if !hasSlot || targetCount == 0 || reboundFam[fam] {
			return
		}
		h.healthMu.Lock()
		fh := h.famHealth[fam]
		if fh == nil {
			fh = &familyRegHealth{createdAt: now}
			h.famHealth[fam] = fh
		}
		ref := fh.createdAt
		if fh.lastAckAt.After(ref) {
			ref = fh.lastAckAt
		}
		sends := fh.sendCountSinceAck
		timeouts := fh.consecutiveTimeouts
		lastRebind := fh.lastRebindAt
		h.healthMu.Unlock()

		if sends < 3 || now.Sub(ref) < ackTimeout {
			return
		}
		var cd time.Duration
		if timeouts == 1 {
			cd = cooldownBase
		} else if timeouts >= 2 {
			cd = cooldownBase * 2
		}
		if cd > 0 && !lastRebind.IsZero() && now.Sub(lastRebind) < cd {
			return
		}

		if strings.TrimSpace(h.cfg.ServerAddr) != "" {
			dnsCtx, dnsCancel := context.WithTimeout(ctx, 5*time.Second)
			_ = h.refreshConfiguredServers(dnsCtx)
			dnsCancel()
		}
		fresh4, fresh6 := h.getServerTargets()
		freshCnt := len(fresh4)
		if fam == "v6" {
			freshCnt = len(fresh6)
		}
		if freshCnt == 0 {
			return
		}
		oldPort, newPort, _, _, ok := h.rebindTransportFamily(fam, true)
		if ok {
			reboundFam[fam] = true
			log.Printf("[host] ⚠️ UDP %s 通道连续 %d 次心跳未收到中转站确认 (已 %s 无回执)，已自动重建端口 :%d -> :%d 以摆脱 NAT 黑洞",
				fam, sends, now.Sub(ref).Round(time.Second), oldPort, newPort)
		}
	}

	checkHeartbeatTimeout("v4", hasV4, len(srv4))
	checkHeartbeatTimeout("v6", hasV6, len(srv6))
}

func (h *HostService) Close() error {
	h.closeOne.Do(func() {
		close(h.closeCh)
		if h.extend != nil {
			h.extend.Close()
		}
		if h.hostFileHub != nil {
			h.hostFileHub.Close()
		}
		h.killStreamerProcess()
		h.upnpMu.Lock()
		u := h.upnp
		h.upnp = nil
		h.upnpMu.Unlock()
		if u != nil {
			if err := u.Close(); err != nil {
				log.Printf("[host] 清理 UPnP 映射失败: %v", err)
			} else {
				log.Printf("[host] 已清理 UPnP UDP 映射 :%d", u.externalPort)
			}
		}
		h.dsMu.Lock()
		s4, s6, d := h.slot4, h.slot6, h.ds
		h.slot4, h.slot6, h.ds = nil, nil, nil
		h.dsMu.Unlock()
		if s4 != nil {
			s4.close()
		}
		if s6 != nil {
			s6.close()
		}
		if d != nil {
			d.close()
		}
	})
	return nil
}

func (h *HostService) Run(ctx context.Context) error {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	if h.cfg.StopEventHandle != 0 {
		WatchStopEventHandle(runCtx, h.cfg.StopEventHandle, cancel)
	}
	if h.cfg.SessionEventHandle != 0 {
		WatchSignalEventHandle(runCtx, h.cfg.SessionEventHandle, h.handleConsoleSessionSwitch)
	}

	stopHostPipe, pipeErr := h.startInternalPipeServer(runCtx)
	if pipeErr != nil {
		log.Printf("[host] ⚠️ 内部配对控制管道启动失败: %v", pipeErr)
	} else if stopHostPipe != nil {
		defer stopHostPipe()
	}

	tlsCfg := serverMutualTLSConfigWithPairing(h.identity, h.trusted, h.isStrictAllowlistActive, h.pairing.HasActiveSession)
	qCfg := defaultQUICConfig()

	onConn := func(conn *quic.Conn, mux *mediaMuxPacketConn, _ string) {
		if h.isUpdating() {
			_ = conn.CloseWithError(QuicAppErrHostUpdating, HostUpdatingReason)
			return
		}
		if !h.isServerAddr(conn.RemoteAddr()) && !h.pairing.HasActiveSession() && h.limiter.IsBlocked(conn.RemoteAddr()) {
			log.Printf("[host] ⛔ 拒绝已限流直连请求 (remote=%s)", conn.RemoteAddr())
			_ = conn.CloseWithError(403, "rate limited")
			return
		}
		go h.serveQUICConn(conn, mux)
	}

	onControl := func(raw []byte, udpRemote *net.UDPAddr, fam string) {
		if h.isUpdating() {
			return
		}
		if (!h.isServerAddr(udpRemote) && h.limiter.IsBlocked(udpRemote)) || !isControlPacket(raw) {
			return
		}
		pkt, decErr := decodeControlPacket(raw)
		if decErr != nil {
			return
		}
		if pkt.Type != MsgLanPairDiscover && pkt.Room != h.cfg.Room {
			return
		}

		switch pkt.Type {
		case MsgRegistered, MsgPeerInfo, MsgPairPeerInfo:
			_, ok := h.verifyServerPacket(udpRemote, &pkt)
			if !ok {
				return
			}
			if h.replay.CheckAndRecord("srv:"+udpRemote.String(), pkt.Timestamp, pkt.Nonce) != nil {
				return
			}
			if pkt.Type == MsgRegistered {
				h.recordRegisterAck(fam, time.Now())
				if pkt.SentNs > 0 && h.recordServerRegisterRTT(udpRemote.String(), pkt.SentNs) {
					time.AfterFunc(90*time.Millisecond, func() {
						select {
						case h.regNotifyCh <- struct{}{}:
						default:
						}
					})
				}
				h.healthMu.Lock()
				if h.lastObservedPub == nil {
					h.lastObservedPub = make(map[string]string)
				}
				changed := pkt.Observed != "" && pkt.Observed != h.lastObservedPub[fam]
				if pkt.Observed != "" {
					h.lastObservedPub[fam] = pkt.Observed
				}
				h.healthMu.Unlock()
				if changed {
					log.Printf("[host] 公网映射已确认 [%s]: %s (房间=%s -> 目标=%s)",
						fam, pkt.Observed, h.cfg.Room, h.cfg.TargetAddr)
				}
			} else {
				peerAllowed := h.trusted.IsAllowed(pkt.PeerFP)
				pairingOpen := h.pairing.HasActiveSession()
				if h.isStrictAllowlistActive() && !peerAllowed && !pairingOpen {
					log.Printf("[host] 忽略未在白名单内的控制端打洞请求 (fp=%s)", ShortFingerprint(pkt.PeerFP))
					return
				}
				sig := fmt.Sprintf("%s|%s|%s|%d|%v", pkt.PeerPublic, pkt.PeerFP, pkt.Mode, len(pkt.Candidates), pkt.Type == MsgPairPeerInfo)
				h.healthMu.Lock()
				shouldLogJoin := sig != h.lastJoinSig || time.Since(h.lastJoinLogAt) >= 60*time.Second
				if shouldLogJoin {
					h.lastJoinSig = sig
					h.lastJoinLogAt = time.Now()
				}
				h.healthMu.Unlock()
				if shouldLogJoin {
					log.Printf("[host] 收到控制端信令加入: peer=%s fp=%s mode=%s cands=%d pair=%v",
						pkt.PeerPublic, ShortFingerprint(pkt.PeerFP), pkt.Mode, len(pkt.Candidates), pkt.Type == MsgPairPeerInfo)
				}
				if !h.ignorePunch && pkt.Mode != ModeRelay {
					var punchTargets []*net.UDPAddr
					seenPunch := make(map[string]bool)
					addTarget := func(rawAddr string) {
						if rawAddr == "" {
							return
						}
						if dst, err := net.ResolveUDPAddr("udp", rawAddr); err == nil {
							dst = normalizeUDPAddr(dst)
							if dst != nil && !seenPunch[dst.String()] {
								seenPunch[dst.String()] = true
								punchTargets = append(punchTargets, dst)
							}
						}
					}
					for _, c := range pkt.Candidates {
						if !isRelayRoute(c.Kind) {
							addTarget(c.Addr)
						}
					}
					for _, l := range pkt.LocalAddrs {
						addTarget(l)
					}
					addTarget(pkt.PeerPublic)

					if len(punchTargets) > 0 {
						var punchPurpose, punchSecret, sessionKey string
						isPairingPunch := !peerAllowed
						if peerAllowed {
							punchPurpose = "ldq-punch"
							punchSecret = h.cfg.Token
						} else if active, lanKeyHex, _, qr, _ := h.pairing.ActiveLanPairKeys(); active {
							punchSecret = qr
							if pkt.Type == MsgPairPeerInfo && lanKeyHex != "" {
								punchSecret = lanKeyHex
							}
							punchPurpose = "ldq-pair-punch"
							sessionKey = punchSecret
						}
						if punchPurpose != "" && punchSecret != "" {
							h.launchHostPunchBurst(punchTargets, pkt.PeerFP, punchPurpose, punchSecret, isPairingPunch, sessionKey)
						}
					}
				}
			}

		case MsgPunchPing:
			isRelayedProbe := pkt.Mode == ModeRelay && h.isServerAddr(udpRemote)
			if h.ignorePunch && !isRelayedProbe {
				return
			}
			if isRelayedProbe && h.isPeerBlocked(udpRemote, pkt.CertFP) {
				return
			}
			if h.replay.ValidateFreshness(pkt.Timestamp, pkt.Nonce) != nil {
				return
			}
			strictNow := h.isStrictAllowlistActive()
			peerTrusted := h.trusted.IsAllowed(pkt.CertFP)
			pairingOpen := h.pairing.HasActiveSession()
			if strictNow && !peerTrusted && !pairingOpen {
				return
			}

			pongPurpose := "ldq-punch"
			pongSecret := h.cfg.Token
			verified := false

			if (!strictNow || peerTrusted) && VerifyControlHMAC(&pkt, "ldq-punch", h.cfg.Token) {
				verified = true
			} else if pairingOpen && !isRelayedProbe {
				if active, lanKeyHex, altLanKeyHex, qr, _ := h.pairing.ActiveLanPairKeys(); active {
					if VerifyControlHMAC(&pkt, "ldq-pair-punch", qr) {
						verified = true
						pongPurpose = "ldq-pair-punch"
						pongSecret = qr
					} else if lanKeyHex != "" && VerifyControlHMAC(&pkt, "ldq-pair-punch", lanKeyHex) {
						verified = true
						pongPurpose = "ldq-pair-punch"
						pongSecret = lanKeyHex
					} else if altLanKeyHex != "" && VerifyControlHMAC(&pkt, "ldq-pair-punch", altLanKeyHex) {
						verified = true
						pongPurpose = "ldq-pair-punch"
						pongSecret = altLanKeyHex
					}
				}
			}
			if !verified {
				if blocked := h.recordAuthFailure(udpRemote, pkt.CertFP); blocked {
					log.Printf("[host] ⛔ 打洞探测连续鉴权失败，已临时限流 (remote=%s fp=%s relayed=%v)",
						udpRemote, ShortFingerprint(pkt.CertFP), isRelayedProbe)
				}
				return
			}
			if h.replay.CheckAndRecord("punch:"+ipKeyFromAddr(udpRemote), pkt.Timestamp, pkt.Nonce) != nil {
				return
			}
			if (!strictNow || peerTrusted) && pongPurpose == "ldq-punch" {
				h.recordAuthSuccess(udpRemote, pkt.CertFP)
			}
			pong := ControlPacket{
				Type:       MsgPunchPong,
				Room:       h.cfg.Room,
				Role:       "host",
				Mode:       pkt.Mode,
				ProbeRoute: pkt.ProbeRoute,
				CertFP:     h.identity.Fingerprint,
				Seq:        pkt.Seq,
				SentNs:     pkt.SentNs,
			}
			SignControlPacket(&pong, pongPurpose, pongSecret)
			if dsCur := h.currentTransport(); dsCur != nil {
				_ = dsCur.writeControl(pong, udpRemote)
			}
			if !isRelayedProbe && pkt.Seq <= 2 {
				log.Printf("[host] 通过防重放与 HMAC 验签，已直连回包控制端 (真实来源=%s fp=%s)",
					udpRemote, ShortFingerprint(pkt.CertFP))
			}

		case MsgExtendBeacon, MsgExtendAck:
			if h.cfg.Token == "" || h.extend == nil {
				return
			}
			isSrv := h.isServerAddr(udpRemote)
			if isSrv {
				_, ok := h.verifyServerPacket(udpRemote, &pkt)
				if !ok {
					return
				}
				if h.replay.CheckAndRecord("srv:"+udpRemote.String(), pkt.Timestamp, pkt.Nonce) != nil {
					return
				}
			}
			strictNow := h.isStrictAllowlistActive()
			peerTrusted := h.trusted.IsAllowed(pkt.CertFP)
			if strictNow && !peerTrusted {
				return
			}
			if !VerifyExtendPeerPacket(&pkt, h.cfg.Token) {
				if blocked := h.recordAuthFailure(udpRemote, pkt.CertFP); blocked {
					log.Printf("[host] ⛔ 副屏信令 HMAC 验签失败，已限流 (remote=%s fp=%s)",
						udpRemote, ShortFingerprint(pkt.CertFP))
				}
				return
			}
			if h.replay.CheckAndRecord("ext:"+NormalizeFingerprint(pkt.CertFP), pkt.Timestamp, pkt.Nonce) != nil {
				return
			}
			h.recordAuthSuccess(udpRemote, pkt.CertFP)
			tran := "lan"
			if isSrv || pkt.ExtendTransport == "relay" {
				tran = "relay"
			}
			if pkt.Type == MsgExtendBeacon {
				h.extend.HandleBeacon(pkt, udpRemote, tran)
			} else {
				h.extend.HandleAck(pkt, udpRemote, tran)
			}
		}
	}

	h.dsMu.Lock()
	h.runCtx = runCtx
	h.runTLSCfg = tlsCfg
	h.runQCfg = qCfg
	h.runOnControl = onControl
	h.runOnConn = onConn
	s4 := h.slot4
	s6 := h.slot6
	h.dsMu.Unlock()

	startedSlots := 0
	if s4 != nil {
		if err := s4.start(runCtx, tlsCfg, qCfg, onControl, onConn); err != nil {
			s4.close()
			return err
		}
		startedSlots++
	}
	if s6 != nil {
		if err := s6.start(runCtx, tlsCfg, qCfg, onControl, onConn); err != nil {
			if s4 != nil {
				s4.close()
			}
			s6.close()
			return err
		}
		startedSlots++
	}
	if startedSlots == 0 {
		return fmt.Errorf("no UDP transport available to listen")
	}
	defer func() {
		h.dsMu.RLock()
		cur4, cur6 := h.slot4, h.slot6
		h.dsMu.RUnlock()
		if cur4 != nil {
			cur4.close()
		}
		if cur6 != nil {
			cur6.close()
		}
	}()

	h.startLanPairListener(runCtx)
	go func() {
		_ = h.cachedWallpaperSnapshotNonBlocking()
	}()

	sendRegister := func() {
		if !h.hasServerTargets() {
			return
		}
		wp := h.currentWallpaperSnapshot()
		h.sendRegisterPerServer(ControlPacket{
			Type:          MsgRegister,
			Room:          h.cfg.Room,
			Role:          "host",
			CertFP:        h.identity.Fingerprint,
			HostName:      h.hostName,
			WallpaperHash: wp.Hash,
			LocalAddrs:    h.collectAdvertiseLocalAddrs(),
		})
		if active, pairKey, _, _, _, remSec := h.pairing.ActiveCredentials(); active && pairKey != "" {
			h.sendPairRegisterPacket(pairKey, remSec)
		}
	}

	sendRegister()

	go func() {
		regInt := h.registerInterval
		if regInt <= 0 {
			regInt = 12 * time.Second
		}
		regTicker := time.NewTicker(regInt)
		dnsTicker := time.NewTicker(60 * time.Second)
		upnpTicker := time.NewTicker(4 * time.Minute)
		defer regTicker.Stop()
		defer dnsTicker.Stop()
		defer upnpTicker.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-h.closeCh:
				return
			case <-h.pairNotifyCh:
				if active, pairKey, _, _, _, remSec := h.pairing.ActiveCredentials(); active && pairKey != "" {
					h.sendPairRegisterPacket(pairKey, remSec)
				}
			case <-h.regNotifyCh:
				sendRegister()
			case <-regTicker.C:
				if strings.TrimSpace(h.cfg.ServerAddr) != "" && !h.hasServerTargets() {
					dnsCtx, dnsCancel := context.WithTimeout(runCtx, 5*time.Second)
					h.refreshConfiguredServers(dnsCtx)
					dnsCancel()
				}
				h.evaluateTransportHealth(runCtx)
				sendRegister()
			case <-dnsTicker.C:
				dnsCtx, dnsCancel := context.WithTimeout(runCtx, 5*time.Second)
				h.refreshConfiguredServers(dnsCtx)
				dnsCancel()
				h.replay.PruneExpired(time.Now().UnixMilli())
				h.limiter.PruneExpired()
			case <-upnpTicker.C:
				h.renewUPnPAsync()
			}
		}
	}()

	<-runCtx.Done()
	return nil
}

func (h *HostService) isStrictAllowlistActive() bool {
	if h == nil {
		return true
	}
	return h.cfg.StrictMTLS || h.trusted.HasStaticAllowlist() || (!h.cfg.AutoPinClients && h.trusted.Count() > 0)
}

func (h *HostService) startLanPairListener(ctx context.Context) {
	port := h.cfg.LanPairPort
	if port < 0 && port != -2 {
		return
	}
	if port == 0 {
		port = LanPairDiscoveryPort
	} else if port == -2 {
		port = 0
	}
	bindIP := net.IPv4zero
	if dsCur := h.currentTransport(); dsCur != nil {
		if dsCur.boundV4 == "127.0.0.1" {
			bindIP = net.ParseIP("127.0.0.1")
		} else if dsCur.conn4 == nil && dsCur.boundV6 == "::1" {
			return
		}
	}
	lanConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: bindIP, Port: port})
	if err != nil {
		log.Printf("[host] ⚠️ 局域网配对发现端口 :%d 监听失败 (%v)，局域网仍可用扫码配对", port, err)
		return
	}
	boundPort := lanConn.LocalAddr().(*net.UDPAddr).Port
	h.lanPairPortMu.Lock()
	h.lanPairPortBound = boundPort
	h.lanPairConn = lanConn
	h.lanPairPortMu.Unlock()

	go func() {
		<-ctx.Done()
		h.lanPairPortMu.Lock()
		if h.lanPairConn == lanConn {
			h.lanPairConn = nil
		}
		h.lanPairPortMu.Unlock()
		_ = lanConn.Close()
	}()
	go func() {
		buf := make([]byte, 4096)
		for {
			n, remote, rErr := lanConn.ReadFromUDP(buf)
			if rErr != nil {
				if ctx.Err() != nil || errors.Is(rErr, net.ErrClosed) {
					return
				}
				continue
			}
			normRemote := normalizeUDPAddr(remote)
			if normRemote == nil || h.limiter.IsBlocked(normRemote) || !isControlPacket(buf[:n]) {
				continue
			}
			pkt, decErr := decodeControlPacket(buf[:n])
			if decErr != nil {
				continue
			}
			switch pkt.Type {
			case MsgLanHostDiscover:
				h.handleLanHostDiscover(lanConn, pkt, normRemote)
			case MsgExtendBeacon, MsgExtendAck:
				if h.cfg.Token == "" || h.extend == nil || pkt.Room != h.cfg.Room {
					continue
				}
				if wantFP := NormalizeFingerprint(pkt.PeerFP); wantFP != "" && wantFP != h.identity.Fingerprint {
					continue
				}
				if h.isStrictAllowlistActive() && !h.trusted.IsAllowed(pkt.CertFP) {
					continue
				}
				if !VerifyExtendPeerPacket(&pkt, h.cfg.Token) {
					_ = h.recordAuthFailure(normRemote, pkt.CertFP)
					continue
				}
				if h.replay.CheckAndRecord("extlan:"+NormalizeFingerprint(pkt.CertFP), pkt.Timestamp, pkt.Nonce) != nil {
					continue
				}
				h.recordAuthSuccess(normRemote, pkt.CertFP)
				if pkt.Type == MsgExtendBeacon {
					h.extend.HandleBeacon(pkt, normRemote, "lan")
				} else {
					h.extend.HandleAck(pkt, normRemote, "lan")
				}
			case MsgLanPairDiscover:
				if h.replay.ValidateFreshness(pkt.Timestamp, pkt.Nonce) != nil {
					continue
				}
				active, lanKeyHex, altLanKeyHex, _, hostName := h.pairing.ActiveLanPairKeys()
				if !active || lanKeyHex == "" {
					continue
				}
				offerSignKey := ""
				if VerifyLanPairProbeWithKey(lanKeyHex, pkt.Nonce, pkt.Sig) {
					offerSignKey = lanKeyHex
				} else if altLanKeyHex != "" && VerifyLanPairProbeWithKey(altLanKeyHex, pkt.Nonce, pkt.Sig) {
					offerSignKey = altLanKeyHex
				}
				if offerSignKey == "" {
					blocked := h.limiter.RecordFailure(normRemote)
					invalidated := h.pairing.RecordFailedAttempt("")
					log.Printf("[host] ⚠️ 收到错误的局域网配对码探测 (remote=%s blocked=%v invalidated=%v)", normRemote, blocked, invalidated)
					continue
				}
				if h.replay.CheckAndRecord("lan:"+ipKeyFromAddr(normRemote), pkt.Timestamp, pkt.Nonce) != nil {
					continue
				}
				h.limiter.RecordSuccess(normRemote)
				offer := ControlPacket{
					Type:       MsgLanPairOffer,
					Room:       h.cfg.Room,
					Role:       "host",
					CertFP:     h.identity.Fingerprint,
					HostName:   hostName,
					LocalAddrs: h.collectAdvertiseLocalAddrs(),
				}
				SignControlPacket(&offer, "ldq-lan-offer", offerSignKey)
				if raw, e := encodeControlPacket(offer); e == nil {
					_, _ = lanConn.WriteToUDP(raw, normRemote)
				}
			}
		}
	}()
}

func (h *HostService) handleLanHostDiscover(lanConn *net.UDPConn, pkt ControlPacket, normRemote *net.UDPAddr) {
	if h.isUpdating() || h.ignorePunch || h.cfg.Token == "" || pkt.Room != h.cfg.Room {
		return
	}
	if wantFP := NormalizeFingerprint(pkt.PeerFP); wantFP != "" && wantFP != h.identity.Fingerprint {
		return
	}
	if h.replay.ValidateFreshness(pkt.Timestamp, pkt.Nonce) != nil {
		return
	}
	strictNow := h.isStrictAllowlistActive()
	peerTrusted := h.trusted.IsAllowed(pkt.CertFP)
	if strictNow && !peerTrusted {
		return
	}
	if !VerifyControlHMAC(&pkt, "ldq-lan-discover", h.cfg.Token) {
		if blocked := h.recordAuthFailure(normRemote, pkt.CertFP); blocked {
			log.Printf("[host] ⛔ 局域网主机发现连续鉴权失败，已临时限流 (remote=%s fp=%s)",
				normRemote, ShortFingerprint(pkt.CertFP))
		}
		return
	}
	if h.replay.CheckAndRecord("lanhost:"+ipKeyFromAddr(normRemote), pkt.Timestamp, pkt.Nonce) != nil {
		return
	}
	h.recordAuthSuccess(normRemote, pkt.CertFP)

	wp := h.cachedWallpaperSnapshotNonBlocking()
	offer := ControlPacket{
		Type:          MsgLanHostOffer,
		Room:          h.cfg.Room,
		Role:          "host",
		CertFP:        h.identity.Fingerprint,
		HostName:      h.hostName,
		WallpaperHash: wp.Hash,
		LocalAddrs:    h.collectAdvertiseLocalAddrs(),
		Seq:           pkt.Seq,
		SentNs:        pkt.SentNs,
		Online:        true,
	}
	SignControlPacket(&offer, "ldq-lan-offer", h.cfg.Token)
	if raw, e := encodeControlPacket(offer); e == nil {
		_, _ = lanConn.WriteToUDP(raw, normRemote)
	}
}

func (h *HostService) launchHostPunchBurst(
	targets []*net.UDPAddr,
	peerFP string,
	purpose string,
	secret string,
	isPairingPunch bool,
	sessionKey string,
) {
	if h == nil || len(targets) == 0 || purpose == "" || secret == "" || h.ignorePunch {
		return
	}
	normPeer := NormalizeFingerprint(peerFP)
	targetParts := make([]string, 0, len(targets))
	copiedTargets := make([]*net.UDPAddr, 0, len(targets))
	for _, t := range targets {
		if t == nil {
			continue
		}
		targetParts = append(targetParts, t.String())
		copiedTargets = append(copiedTargets, copyUDPAddr(t))
	}
	if len(copiedTargets) == 0 {
		return
	}
	sort.Strings(targetParts)
	burstKey := normPeer + "|" + purpose + "|" + strings.Join(targetParts, ",")

	now := time.Now()
	h.punchBurstsMu.Lock()
	if h.punchBursts == nil {
		h.punchBursts = make(map[string]time.Time)
	}
	for k, ts := range h.punchBursts {
		if now.Sub(ts) > 5*time.Second {
			delete(h.punchBursts, k)
		}
	}
	if prev, ok := h.punchBursts[burstKey]; ok && now.Sub(prev) < 850*time.Millisecond {
		h.punchBurstsMu.Unlock()
		return
	}
	if len(h.punchBursts) >= 16 {
		h.punchBurstsMu.Unlock()
		return
	}
	h.punchBursts[burstKey] = now
	h.punchBurstsMu.Unlock()

	sendRound := func(seq int) {
		dsCur := h.currentTransport()
		if dsCur == nil {
			return
		}
		sentNs := time.Now().UnixNano()
		for _, dst := range copiedTargets {
			ping := ControlPacket{
				Type:   MsgPunchPing,
				Room:   h.cfg.Room,
				Role:   "host",
				CertFP: h.identity.Fingerprint,
				Seq:    seq,
				SentNs: sentNs,
			}
			SignControlPacket(&ping, purpose, secret)
			_ = dsCur.writeControl(ping, dst)
		}
	}

	// Send round 1 immediately so firewall pinhole opening has zero goroutine-scheduling lag.
	sendRound(1)

	const hostPunchRounds = 6
	const hostPunchInterval = 150 * time.Millisecond
	go func() {
		timer := time.NewTimer(hostPunchInterval)
		defer timer.Stop()
		for seq := 2; seq <= hostPunchRounds; seq++ {
			select {
			case <-h.closeCh:
				return
			case <-timer.C:
			}
			if h.ignorePunch || h.isUpdating() {
				return
			}
			if isPairingPunch {
				active, lanKeyHex, _, qr, _ := h.pairing.ActiveLanPairKeys()
				if !active || (sessionKey != "" && lanKeyHex != sessionKey && qr != sessionKey) {
					return
				}
			}
			sendRound(seq)
			if seq < hostPunchRounds {
				timer.Reset(hostPunchInterval)
			}
		}
	}()
}

func (h *HostService) serveQUICConn(conn *quic.Conn, mux *mediaMuxPacketConn) {
	if h.isUpdating() {
		_ = conn.CloseWithError(QuicAppErrHostUpdating, HostUpdatingReason)
		return
	}
	clientFP, err := extractPeerCertFingerprint(conn)
	if err != nil {
		_ = conn.CloseWithError(401, "missing client certificate")
		return
	}
	normFP := NormalizeFingerprint(clientFP)
	if !h.pairing.HasActiveSession() && h.isPeerBlocked(conn.RemoteAddr(), normFP) {
		log.Printf("[host] ⛔ 拒绝已限流客户端连接 (remote=%s fp=%s)", conn.RemoteAddr(), ShortFingerprint(normFP))
		_ = conn.CloseWithError(403, "rate limited")
		return
	}
	strictHandshake := h.isStrictAllowlistActive()
	if strictHandshake && !h.trusted.IsAllowed(normFP) && !h.pairing.HasActiveSession() {
		_ = conn.CloseWithError(403, "untrusted client certificate")
		return
	}

	h.activeConnsMu.Lock()
	h.activeConns[conn] = normFP
	h.activeConnsMu.Unlock()
	defer func() {
		h.activeConnsMu.Lock()
		delete(h.activeConns, conn)
		h.activeConnsMu.Unlock()
	}()

	log.Printf("[host] mTLS 握手通过: remote=%s clientFP=%s", conn.RemoteAddr(), ShortFingerprint(normFP))

	var authed atomic.Bool
	hostFwd := h.newHostForwardConn(conn, normFP)
	defer hostFwd.Close()
	filePeer := h.newHostFilePeer(conn, normFP)
	defer h.unregisterHostFilePeer(filePeer)
	authTimer := time.AfterFunc(5*time.Second, func() {
		if !authed.Load() {
			_ = conn.CloseWithError(401, "auth timeout")
		}
	})
	defer authTimer.Stop()
	defer func() {
		if h.isUpdating() {
			_ = conn.CloseWithError(QuicAppErrHostUpdating, HostUpdatingReason)
		} else {
			_ = conn.CloseWithError(0, "session closed")
		}
	}()

	for {
		stream, err := conn.AcceptStream(conn.Context())
		if err != nil {
			return
		}
		go h.handleStream(conn, mux, stream, normFP, &authed, hostFwd, filePeer)
	}
}

func (h *HostService) handleStream(conn *quic.Conn, mux *mediaMuxPacketConn, stream *quic.Stream, clientFP string, authed *atomic.Bool, hostFwd *hostForwardConn, filePeer *hostFilePeer) {
	var hdr [1]byte
	if _, err := io.ReadFull(stream, hdr[:]); err != nil {
		_ = stream.Close()
		return
	}
	stype := hdr[0]

	if stype == streamTypePairEnroll {
		h.handlePairEnrollStream(conn, stream, clientFP)
		return
	}
	if h.isPeerBlocked(conn.RemoteAddr(), clientFP) {
		_ = stream.Close()
		_ = conn.CloseWithError(403, "rate limited")
		return
	}

	strictHandshake := h.isStrictAllowlistActive()
	if strictHandshake && !h.trusted.IsAllowed(clientFP) {
		h.recordAuthFailure(conn.RemoteAddr(), clientFP)
		_ = stream.Close()
		_ = conn.CloseWithError(403, "pairing required")
		return
	}

	if stype == streamTypeAuthPing {
		var challenge [48]byte
		if _, err := io.ReadFull(stream, challenge[:]); err != nil {
			_ = stream.Close()
			return
		}
		clientNonceHex := hex.EncodeToString(challenge[:16])
		gotProof := challenge[16:48]

		tlsState := conn.ConnectionState().TLS
		ekm, err := tlsState.ExportKeyingMaterial(tlsExporterLabel, nil, 32)
		if err != nil {
			_ = conn.CloseWithError(500, "ekm failed")
			return
		}
		expectedClientProof := ComputeChannelBoundProof(
			h.cfg.Token, ekm, "client", clientFP, h.identity.Fingerprint, clientNonceHex,
		)

		if !hmac.Equal(gotProof, expectedClientProof) {
			_, _ = stream.Write(make([]byte, 33))
			_ = stream.Close()
			blocked := h.recordAuthFailure(conn.RemoteAddr(), clientFP)
			log.Printf("[host] ❌ 拒绝连接: 房间密钥或 TLS 通道绑定签名验证失败 (remote=%s clientFP=%s blocked=%v)",
				conn.RemoteAddr(), ShortFingerprint(clientFP), blocked)
			_ = conn.CloseWithError(403, "unauthorized")
			return
		}

		h.recordAuthSuccess(conn.RemoteAddr(), clientFP)
		authed.Store(true)
		h.registerHostFilePeer(filePeer)
		if h.cfg.AutoPinClients && h.trusted.Pin(clientFP) {
			log.Printf("[host] 📌 已自动记录受信设备指纹: %s", clientFP)
		}
		h.trusted.TouchLastSeen(clientFP)

		serverProof := ComputeChannelBoundProof(
			h.cfg.Token, ekm, "server", clientFP, h.identity.Fingerprint, clientNonceHex,
		)
		var resp [33]byte
		resp[0] = 1
		copy(resp[1:33], serverProof)
		_, _ = stream.Write(resp[:])
		_ = stream.Close()
		log.Printf("[host] ✅ 双向 mTLS + TLS-EKM 认证通过 (remote=%s fp=%s)", conn.RemoteAddr(), ShortFingerprint(clientFP))
		return
	}

	if !authed.Load() {
		h.recordAuthFailure(conn.RemoteAddr(), clientFP)
		log.Printf("[host] ❌ 拒绝未通过双向认证的数据流请求 (remote=%s fp=%s)",
			conn.RemoteAddr(), ShortFingerprint(clientFP))
		_ = stream.Close()
		_ = conn.CloseWithError(403, "unauthenticated stream")
		return
	}

	if stype == streamTypeWallpaper {
		h.handleWallpaperStream(stream)
		return
	}
	if stype == streamTypeForwardCtrl {
		hostFwd.handleControlStream(stream)
		return
	}
	if stype == streamTypeForwardTCP {
		h.handleForwardTCPStream(stream)
		return
	}
	if stype == streamTypeFileCtrl {
		h.hostFileHub.HandleControlStream(stream)
		return
	}
	if stype == streamTypeFileData {
		h.hostFileHub.HandleDataStream(stream)
		return
	}

	if stype == streamTypeStreamCtrl || stype == streamTypeStreamCtrlMedia {
		var initLossHintPct float64
		var useMedia bool
		var mediaCipher *mediaCipher
		var mediaRxCh <-chan mediaRawPacket
		mediaOwned := false
		var peerUDP *net.UDPAddr
		isRelay := h.isServerAddr(conn.RemoteAddr())

		if stype == streamTypeStreamCtrlMedia {
			var mediaReq [2]byte
			if _, err := io.ReadFull(stream, mediaReq[:]); err != nil {
				_ = stream.Close()
				return
			}
			initLossHintPct = float64(binary.BigEndian.Uint16(mediaReq[:])) / 100.0
			if rawPeer, ok := conn.RemoteAddr().(*net.UDPAddr); ok {
				peerUDP = normalizeUDPAddr(rawPeer)
			}
			if !isRelay && mux != nil && peerUDP != nil {
				if mc, cErr := newMediaCipherFromEKM(conn, true); cErr == nil {
					mediaCipher = mc
					// Pre-register the host media session before writing ack[0]=1 so early client UDP
					// packets cannot be dropped before proxyStreamHostWithExtend starts.
					mediaRxCh = mux.Register(mc.sessionID)
					defer func() {
						if !mediaOwned {
							mux.UnregisterIf(mc.sessionID, mediaRxCh)
						}
					}()
					useMedia = true
				}
			}
			ackByte := byte(0)
			if useMedia {
				ackByte = 1
			}
			if _, err := stream.Write([]byte{ackByte}); err != nil {
				_ = stream.Close()
				return
			}
		}

		h.activeStreamMu.Lock()
		prevCancel := h.activeStreamCancel
		prevDone := h.activeStreamDone
		h.activeStreamCancel = nil
		h.activeStreamNotifyUpdating = nil
		h.activeStreamDone = nil
		h.activeStreamMu.Unlock()

		if prevCancel != nil {
			prevCancel()
			if prevDone != nil {
				select {
				case <-prevDone:
				case <-time.After(1500 * time.Millisecond):
					log.Printf("[host] ⚠️ 上一个串流会话未在 1.5s 内释放，强制重启串流捕获端以避免端口拥堵")
					h.killStreamerProcess()
				}
			}
		}

		streamerConn, err := h.dialDirectStreamer()
		if err != nil {
			log.Printf("[host] 连接本地串流编码器 %s 失败: %v", h.cfg.StreamTargetAddr, err)
			_ = stream.Close()
			return
		}

		doneCh := make(chan struct{})
		var closeOnce sync.Once
		cancelFn := func() {
			closeOnce.Do(func() {
				_ = stream.Close()
				_ = streamerConn.Close()
			})
		}

		h.activeStreamMu.Lock()
		h.activeStreamCancel = cancelFn
		h.activeStreamNotifyUpdating = nil
		h.activeStreamDone = doneCh
		h.activeStreamMu.Unlock()

		defer func() {
			h.activeStreamMu.Lock()
			if h.activeStreamDone == doneCh {
				h.activeStreamCancel = nil
				h.activeStreamNotifyUpdating = nil
				h.activeStreamDone = nil
			}
			h.activeStreamMu.Unlock()
			close(doneCh)
		}()

		registerNotifyUpdating := func(fn func()) {
			h.activeStreamMu.Lock()
			if h.activeStreamDone == doneCh {
				h.activeStreamNotifyUpdating = fn
			}
			h.activeStreamMu.Unlock()
		}

		specialHook := func(action byte) bool {
			if action == streamSpecialCtrlAltDel {
				if h.cfg.OnSendSAS != nil {
					if err := h.cfg.OnSendSAS(); err != nil {
						log.Printf("[host] 触发 Session 0 SendSAS 失败: %v", err)
						return false
					}
					return true
				}
				if h.cfg.SASEventHandle != 0 {
					if err := SignalEventHandle(h.cfg.SASEventHandle); err != nil {
						log.Printf("[host] 触发 Session 0 SendSAS 失败: %v", err)
						return false
					}
					return true
				}
			}
			return false
		}
		onStartupStall := func() {
			log.Printf("[host] ⚠️ 串流捕获端 %s 内未返回首帧/视频信息，强制重启 ldq-remote-streamer.exe", streamerStartupWatchdogTimeout.Round(time.Second))
			h.killStreamerProcess()
		}
		var rebindFn func(context.Context) (net.Conn, error)
		if !h.cfg.DisableAutoStreamer {
			rebindFn = h.redialDirectStreamerForSwitch
		}
		var extHooks *ExtendStreamHooks
		if h.extend != nil {
			extHooks = h.extend.NewStreamHooks(clientFP)
		}
		if extHooks == nil {
			extHooks = &ExtendStreamHooks{}
		}
		var countedRemoteCtrl bool
		markRemoteControlled := func() {
			if !countedRemoteCtrl {
				countedRemoteCtrl = true
				h.activeCtrlStreams.Add(1)
			}
			if filePeer != nil {
				filePeer.remoteControl.Store(true)
			}
		}
		defer func() {
			if countedRemoteCtrl {
				h.activeCtrlStreams.Add(-1)
			}
		}()
		origAuthorizeExtend := extHooks.AuthorizeExtend
		extHooks.AuthorizeExtend = func(payload []byte) bool {
			if origAuthorizeExtend != nil && !origAuthorizeExtend(payload) {
				return false
			}
			hasExtend := len(payload) >= 7 && (payload[6]&streamCfgFlagExtend) != 0
			if !hasExtend {
				markRemoteControlled()
			}
			return true
		}
		if useMedia {
			lanPeer := isSameLANPeer(peerUDP)
			initShard := mediaMaxShardPayload
			if lanPeer && initLossHintPct < 5.0 {
				initShard = mediaLanMaxShardPayload
			}
			log.Printf("[host] ✅ P2P 已启用 AEAD+RS-FEC+NACK 抗弱网媒体通道 (peer=%s lan=%v shard=%dB initLossHint=%.1f%%)",
				peerUDP, lanPeer, initShard, initLossHintPct)
			extHooks.MediaRxCh = mediaRxCh
			mediaOwned = true
			proxyStreamHostWithExtend(conn, stream, streamerConn, false, mux, mediaCipher, peerUDP, initLossHintPct, specialHook, onStartupStall, rebindFn, registerNotifyUpdating, extHooks)
		} else {
			proxyStreamHostWithExtend(conn, stream, streamerConn, isRelay, nil, nil, nil, 0, specialHook, onStartupStall, rebindFn, registerNotifyUpdating, extHooks)
		}
		return
	}

	if stype != streamTypeTCP {
		_ = stream.Close()
		return
	}

	tcpConn, err := net.DialTimeout("tcp", h.cfg.TargetAddr, 5*time.Second)
	if err != nil {
		log.Printf("[host] 连接本地 RDP 目标 %s 失败: %v", h.cfg.TargetAddr, err)
		_ = stream.Close()
		return
	}
	h.activeCtrlStreams.Add(1)
	defer h.activeCtrlStreams.Add(-1)
	if filePeer != nil {
		filePeer.remoteControl.Store(true)
	}
	proxyStreamTCP(stream, tcpConn)
}

func (h *HostService) handlePairEnrollStream(conn *quic.Conn, stream *quic.Stream, clientFP string) {
	defer stream.Close()
	_ = stream.SetReadDeadline(time.Now().Add(4 * time.Second))

	var req PairEnrollRequest
	if err := readPairFrame(stream, &req); err != nil {
		return
	}

	tlsState := conn.ConnectionState().TLS
	ekm, err := tlsState.ExportKeyingMaterial(tlsExporterLabelPair, nil, 32)
	if err != nil {
		_ = writePairFrame(stream, PairEnrollResponse{OK: false, Error: "导出 TLS 通道绑定密钥失败"})
		return
	}

	authKind := strings.ToLower(strings.TrimSpace(req.AuthKind))
	var srvProofHex string
	var cancelLookupKey string

	if authKind == "pin" {
		if strings.TrimSpace(req.Protocol) != pairProtocolSPAKE2 {
			h.recordAuthFailure(conn.RemoteAddr(), clientFP)
			_ = writePairFrame(stream, PairEnrollResponse{OK: false, Error: "客户端版本过旧，请升级后使用配对码配对"})
			return
		}
		pABytes, dErr := hex.DecodeString(strings.TrimSpace(req.PakeMsgAHex))
		if dErr != nil {
			h.recordAuthFailure(conn.RemoteAddr(), clientFP)
			h.pairing.RecordFailedAttempt("")
			_ = writePairFrame(stream, PairEnrollChallenge{OK: false, Error: "无效的配对密钥交换请求"})
			return
		}
		pBBytes, hostConfirm, wantClientConfirm, bErr := h.pairing.BeginPinSPAKE2(
			ekm, clientFP, h.identity.Fingerprint, req.ClientNonce, pABytes,
		)
		if bErr != nil {
			h.recordAuthFailure(conn.RemoteAddr(), clientFP)
			log.Printf("[host] ❌ 设备配对失败 (remote=%s fp=%s err=%v)",
				conn.RemoteAddr(), ShortFingerprint(clientFP), bErr)
			_ = writePairFrame(stream, PairEnrollChallenge{OK: false, Error: bErr.Error()})
			return
		}
		if wErr := writePairFrame(stream, PairEnrollChallenge{
			OK:             true,
			PakeMsgBHex:    hex.EncodeToString(pBBytes),
			HostConfirmHex: hex.EncodeToString(hostConfirm),
		}); wErr != nil {
			h.recordAuthFailure(conn.RemoteAddr(), clientFP)
			h.pairing.RecordFailedAttempt("")
			return
		}

		_ = stream.SetReadDeadline(time.Now().Add(4 * time.Second))
		var fin PairEnrollFinish
		if rErr := readPairFrame(stream, &fin); rErr != nil {
			h.recordAuthFailure(conn.RemoteAddr(), clientFP)
			h.pairing.RecordFailedAttempt("")
			return
		}
		gotClientConfirm, cErr := hex.DecodeString(strings.TrimSpace(fin.ClientConfirmHex))
		if cErr != nil {
			gotClientConfirm = nil
		}
		usedKey, fErr := h.pairing.FinishPinSPAKE2WithMeta(gotClientConfirm, wantClientConfirm, req.DeviceName, req.DeviceType, clientFP)
		if fErr != nil {
			h.recordAuthFailure(conn.RemoteAddr(), clientFP)
			log.Printf("[host] ❌ 设备配对确认失败 (remote=%s fp=%s err=%v)",
				conn.RemoteAddr(), ShortFingerprint(clientFP), fErr)
			_ = writePairFrame(stream, PairEnrollResponse{OK: false, Error: fErr.Error()})
			return
		}
		cancelLookupKey = usedKey
	} else {
		gotProof, hErr := hex.DecodeString(strings.TrimSpace(req.ProofHex))
		if hErr != nil {
			gotProof = nil
		}
		usedSecret, vErr := h.pairing.VerifyAndConsumeEnrollWithMeta(
			req.AuthKind, ekm, clientFP, h.identity.Fingerprint, req.ClientNonce, gotProof, req.DeviceName, req.DeviceType,
		)
		if vErr != nil {
			h.recordAuthFailure(conn.RemoteAddr(), clientFP)
			log.Printf("[host] ❌ 设备配对失败 (remote=%s fp=%s err=%v)",
				conn.RemoteAddr(), ShortFingerprint(clientFP), vErr)
			_ = writePairFrame(stream, PairEnrollResponse{OK: false, Error: vErr.Error()})
			return
		}
		srvProof := ComputePairEnrollProof(usedSecret, "server", ekm, clientFP, h.identity.Fingerprint, req.ClientNonce)
		srvProofHex = hex.EncodeToString(srvProof)
	}

	h.recordAuthSuccess(conn.RemoteAddr(), clientFP)
	cleanName := SanitizeDeviceName(req.DeviceName)
	cleanType := NormalizeDeviceType(req.DeviceType)
	h.trusted.PinWithDeviceMeta(clientFP, cleanName, cleanType)

	if cancelLookupKey != "" && h.hasServerTargets() {
		h.sendPairRegisterPacket(cancelLookupKey, 0)
	}

	_, targetPort := splitHostPortOrIP(h.cfg.TargetAddr, 3389)
	_, streamPort := splitHostPortOrIP(h.cfg.StreamTargetAddr, 34890)

	effRelays := h.effectiveRelayEntries()
	effServerStr := RelayServerAddrsString(effRelays, 34880)
	legacySrvToken := h.cfg.ServerToken
	if common, ok := uniformRelayServerToken(effRelays); ok {
		legacySrvToken = common
	}
	wp := h.currentWallpaperSnapshot()
	var wpB64 string
	if len(wp.JPEG) > 0 && len(wp.JPEG) <= maxWallpaperFrameBytes {
		wpB64 = base64.StdEncoding.EncodeToString(wp.JPEG)
	}
	resp := PairEnrollResponse{
		OK:              true,
		ServerProofHex:  srvProofHex,
		HostName:        h.hostName,
		HostFingerprint: h.identity.Fingerprint,
		ServerAddr:      effServerStr,
		ServerAddrs:     splitServerSpecs(effServerStr),
		RelayServers:    effRelays,
		Room:            h.cfg.Room,
		Token:           h.cfg.Token,
		ServerToken:     legacySrvToken,
		TargetPort:      targetPort,
		StreamPort:      streamPort,
		WallpaperBase64: wpB64,
		WallpaperHash:   wp.Hash,
	}
	_ = writePairFrame(stream, resp)
	log.Printf("[host] ✅ 设备扫码/配对成功并写入白名单: name=%q fp=%s remote=%s",
		cleanName, ShortFingerprint(clientFP), conn.RemoteAddr())
}

func findStreamerBinary() (string, error) {
	exeNames := []string{"ldq-remote-streamer.exe", "ldq-streamer.exe"}
	candidates := make([]string, 0, 12)
	var selfDir string
	if selfExe, err := os.Executable(); err == nil {
		selfDir = filepath.Dir(selfExe)
	}
	for _, exeName := range exeNames {
		if selfDir != "" {
			candidates = append(candidates, filepath.Join(selfDir, exeName))
		}
		candidates = append(
			candidates,
			exeName,
			filepath.Join("dist", "windows-"+runtime.GOARCH, exeName),
			filepath.Join("..", "..", "dist", "windows-"+runtime.GOARCH, exeName),
			filepath.Join("dist", exeName),
		)
	}

	for _, cand := range candidates {
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			if abs, aerr := filepath.Abs(cand); aerr == nil {
				return abs, nil
			}
			return cand, nil
		}
	}
	return "", fmt.Errorf("未找到 ldq-remote-streamer.exe")
}

func (h *HostService) killStreamerProcess() {
	h.streamerMu.Lock()
	proc := h.streamerProc
	h.streamerProc = nil
	h.streamerExited.Store(true)
	h.streamerMu.Unlock()

	if proc != nil {
		proc.kill()
	}
}

// NotifyConsoleSessionChanged triggers DirectStream capture helper migration
// when the active Windows console session transitions.
func (h *HostService) NotifyConsoleSessionChanged() {
	h.invalidateWallpaperCache()
	select {
	case h.regNotifyCh <- struct{}{}:
	default:
	}
	h.handleConsoleSessionSwitch()
}

func (h *HostService) handleConsoleSessionSwitch() {
	liveSID := currentConsoleSessionID()
	h.streamerMu.Lock()
	proc := h.streamerProc
	var curSID uint32
	if proc != nil {
		curSID = proc.sessionID
	}
	h.streamerMu.Unlock()

	if proc != nil && !h.streamerExited.Load() && liveSID != 0 && curSID != liveSID {
		log.Printf("[host] 🔄 控制台会话切换 (Session %d -> Session %d)，迁移串流捕获端...", curSID, liveSID)
		h.killStreamerProcess()
	}
}

func (h *HostService) redialDirectStreamerForSwitch(ctx context.Context) (net.Conn, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-h.closeCh:
		return nil, fmt.Errorf("host closed")
	case <-time.After(180 * time.Millisecond):
	}
	h.handleConsoleSessionSwitch()
	var lastErr error
	for attempt := 0; attempt < 15; attempt++ {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		c, err := h.dialDirectStreamer()
		if err == nil {
			return c, nil
		}
		lastErr = err
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-h.closeCh:
			return nil, fmt.Errorf("host closed")
		case <-time.After(200 * time.Millisecond):
		}
	}
	return nil, lastErr
}

var directStreamerListenTimeout = 10 * time.Second

func waitForStreamerDial(target, binPath string, timeout time.Duration, exitedFn func() bool) (net.Conn, error) {
	if timeout <= 0 {
		timeout = 200 * time.Millisecond
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if exitedFn != nil && exitedFn() {
			return nil, fmt.Errorf("%s 启动后意外提前退出", binPath)
		}
		if c, err := net.DialTimeout("tcp", target, 200*time.Millisecond); err == nil {
			return c, nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	if exitedFn != nil && exitedFn() {
		return nil, fmt.Errorf("%s 启动后意外提前退出", binPath)
	}
	if c, err := net.DialTimeout("tcp", target, 200*time.Millisecond); err == nil {
		return c, nil
	}
	return nil, fmt.Errorf("等待 %s 监听 %s 超时", binPath, target)
}

func authenticateStreamerConn(conn net.Conn, authToken string) error {
	if conn == nil || authToken == "" {
		return nil
	}
	_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
	err := writeFramedPacket(conn, streamMsgAuth, []byte(authToken))
	_ = conn.SetWriteDeadline(time.Time{})
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("本地串流通道握手认证失败: %w", err)
	}
	return nil
}

func (h *HostService) dialDirectStreamer() (net.Conn, error) {
	target := strings.TrimSpace(h.cfg.StreamTargetAddr)
	if target == "" || strings.EqualFold(target, "off") || strings.EqualFold(target, "none") {
		return nil, fmt.Errorf("串流模式已在主机端禁用")
	}
	if h.cfg.DisableAutoStreamer {
		if c, err := net.DialTimeout("tcp", target, 250*time.Millisecond); err == nil {
			return c, nil
		}
		return net.DialTimeout("tcp", target, 2*time.Second)
	}

	h.streamerMu.Lock()
	defer h.streamerMu.Unlock()

	if proc := h.streamerProc; proc != nil && !h.streamerExited.Load() {
		liveSID := currentConsoleSessionID()
		if liveSID != 0 && proc.sessionID != 0 && proc.sessionID != liveSID {
			log.Printf("[host] 🔄 检测到捕获端运行在旧 Session %d (当前 %d)，重启以对齐新会话...", proc.sessionID, liveSID)
			h.streamerProc = nil
			h.streamerExited.Store(true)
			proc.kill()
		} else if c, err := net.DialTimeout("tcp", target, 200*time.Millisecond); err == nil {
			if aErr := authenticateStreamerConn(c, proc.authToken); aErr == nil {
				return c, nil
			}
			h.streamerProc = nil
			h.streamerExited.Store(true)
			proc.kill()
		}
	}

	binPath, err := findStreamerBinary()
	if err != nil {
		return nil, fmt.Errorf("%w 且无法连接 %s", err, target)
	}

	if h.streamerProc == nil || h.streamerExited.Load() {
		CleanupStaleUserStreamer()
		h.streamerExited.Store(false)
		proc, sErr := startStreamerProcessForHost(binPath, target, func() {
			h.streamerExited.Store(true)
		})
		if sErr != nil {
			h.streamerExited.Store(true)
			return nil, sErr
		}
		h.streamerProc = proc
	}

	c, err := waitForStreamerDial(target, binPath, directStreamerListenTimeout, h.streamerExited.Load)
	if err != nil {
		return nil, err
	}
	authTok := ""
	if h.streamerProc != nil {
		authTok = h.streamerProc.authToken
	}
	if aErr := authenticateStreamerConn(c, authTok); aErr != nil {
		return nil, aErr
	}
	return c, nil
}
