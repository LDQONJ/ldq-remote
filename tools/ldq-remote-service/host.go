package tunnel

import (
	"context"
	"crypto/hmac"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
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

	"com.ldq/ldq-tunnel/winupdate"
)

type hostOverlaySlot struct {
	key   string
	iface OverlayInterface
	s4    *familyTransportSlot
	s6    *familyTransportSlot
}

type HostConfig struct {
	ServerAddr          string
	RelayServers        []RelayServerEntry
	Room                string
	HostName            string
	Token               string
	ServerToken         string // Optional separate server token; defaults to Token when empty
	TargetAddr          string
	StreamTargetAddr           string // Local DirectStream encoder TCP target (defaults to 127.0.0.1:34890; "off" disables; "pending" awaits on-demand consent)
	StreamAuthToken            string // Optional auth token sent via MSG_AUTH when DisableAutoStreamer is true
	DisableAutoStreamer        bool   // Disable auto-launching sibling ldq-remote-streamer.exe when StreamTargetAddr is offline
	Headless                   bool   // Headless / server-only mode: disables desktop stream/RDP/wallpaper, enables idle terminal by default
	DefaultLoginUser           string // Optional default target username for Linux root-run remote terminals
	OnDemandStream             bool   // Hold incoming stream handshake until Android confirms MediaProjection consent
	RegisterIntervalSec        int    // Active registration heartbeat interval in seconds (defaults to 12s)
	StandbyRegisterIntervalSec int    // Low-power registration heartbeat interval while streamTarget=="pending" (defaults to 25s)
	BindIP              string
	UseUPnP             bool
	StateDir                   string // Persistent identity & trusted clients directory
	AllowClients               []string
	StrictMTLS                 bool   // If true, reject any client cert not already in TrustedClientStore during TLS handshake
	AutoPinClients             bool   // Automatically pin client cert fingerprint after mutual EKM+token proof succeeds
	HostClientFingerprint      string // Optional client certificate fingerprint of the local controller sharing this device
	LanPairPort                int  // 0 = default 34881, -1 = disabled, -2 = ephemeral port :0
	DisableOverlayDiscovery    bool // True disables overlay / mesh VPN socket binding & candidate advertisement
	EnableHostPipe      bool
	InServiceMode       bool                       // True when HostService runs in-process inside LdqTunnelService
	OnSendSAS           func() error               // Optional Session 0 SendSAS hook for Ctrl+Alt+Del
	WallpaperProvider   func() ([]byte, string, error) // Optional custom wallpaper snapshot provider for tests
	STUNProbeAddrs      []string                   // Optional override STUN servers for host NAT detection; nil uses defaults, empty non-nil disables external STUN
	ScreenWidth         int                        // Optional host physical screen width (e.g. mobile host display pixels)
	ScreenHeight        int                        // Optional host physical screen height (e.g. mobile host display pixels)
	HostOS              string                     // Optional override host OS tag for tests; defaults to CurrentHostOS()
	MeteredNetwork          bool                                                 // True when running on cellular or metered hotspot (caps aggressive spray)
	OnPeerPunchStrengthSync func(peerClientFP, strength string, updatedAtMs int64) // Optional hook invoked when a paired peer syncs a newer punch capability
	OnPairedPeerHost        func(peerClientFP string, peerHost *PeerHostDescriptor, peerAllowControl bool) // Optional hook invoked when inbound pairing carries a reverse host descriptor
	StopEventHandle     uint64
	SASEventHandle      uint64
	SessionEventHandle  uint64
}

type StreamConsentEvent struct {
	Type       string `json:"type"` // "request" | "cancelled"
	ReqID      uint64 `json:"reqId"`
	ClientFP   string `json:"clientFp,omitempty"`
	ClientName string `json:"clientName,omitempty"`
	DeviceType string `json:"deviceType,omitempty"`
	TimeoutSec int    `json:"timeoutSec,omitempty"`
	Reason     string `json:"reason,omitempty"`
}

type streamConsentDecision struct {
	accept     bool
	reason     string
	targetAddr string
	authToken  string
}

type pendingStreamConsent struct {
	reqID    uint64
	clientFP string
	respCh   chan streamConsentDecision
	doneOnce sync.Once
}

func (p *pendingStreamConsent) resolve(dec streamConsentDecision) bool {
	if p == nil {
		return false
	}
	resolved := false
	p.doneOnce.Do(func() {
		p.respCh <- dec
		resolved = true
	})
	return resolved
}

type familyRegHealth struct {
	createdAt           time.Time
	lastAckAt           time.Time
	lastRebindAt        time.Time
	missingDesiredSince time.Time
	sendCountSinceAck   int
	consecutiveTimeouts int
	unackedLogOnce      bool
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
	overlayMu          sync.RWMutex
	overlaySlots       map[string]*hostOverlaySlot
	lastOverlaySig     string
	srvMu              sync.RWMutex
	relayConfigGen     uint64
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
	regResetCh         chan time.Duration
	streamTargetMu     sync.Mutex
	streamTargetAddr   string
	streamAuthToken    string
	streamConsentMu    sync.Mutex
	pendingConsent     *pendingStreamConsent
	streamConsentSeq   atomic.Uint64
	streamConsentEvCh  chan StreamConsentEvent
	lanPairPortMu      sync.Mutex
	lanPairPortBound   int
	lanPairConn        *net.UDPConn
	extend             *ExtendDisplayManager
	activeConnsMu              sync.Mutex
	activeConns                map[*quic.Conn]string
	activeConnMuxes            map[*quic.Conn]*mediaMuxPacketConn
	activeServiceConns         map[*quic.Conn]int
	extendConns                map[*quic.Conn]bool
	fwdConns                   map[*quic.Conn]*hostForwardConn
	filePeersMu                sync.Mutex
	filePeers                  map[*quic.Conn]*hostFilePeer
	hostFileHub                *FileHub
	hostTerminalHub            *TerminalHub
	revPortsMu                 sync.Mutex
	revPorts                   map[int]*hostReverseClaim
	fwdLoop                    *ForwardLoopCoordinator
	activeCtrlStreams          atomic.Int32
	ctrlSessionsMu             sync.Mutex
	ctrlSessions               map[string]*hostControlSession
	ctrlSessionSeq             atomic.Uint64
	ctrlStatusGen              atomic.Uint64
	screenMu                   sync.RWMutex
	screenW                    int
	screenH                    int
	videoEncMu                 sync.RWMutex
	videoEncCaps               VideoEncoderCapabilities
	clientMetaMu               sync.Mutex
	clientMetaByFP             map[string]hostClientMeta
	hostClientFP               atomic.Value // stores normalized 64-hex fingerprint string
	streamerMu                 sync.Mutex
	streamerProc               *managedStreamerProc
	streamerRetireCh           chan struct{}
	streamerExited             atomic.Bool
	updatingUntilNano          atomic.Int64
	activeStreamMu             sync.Mutex
	activeStreamCancel         func()
	activeStreamNotifyUpdating func()
	activeStreamDone           chan struct{}
	activeStreamOwnerFP        string
	activeStreamIsExtend       bool
	activeStreamNotifyEnded    func(reason, by string)
	activeStreamConn           *quic.Conn
	wallpaperFetchMu    sync.Mutex
	wallpaperMu         sync.Mutex
	wallpaperSrc        wallpaperCandidateSource
	wallpaperSnap       WallpaperSnapshot
	wallpaperCheckedAt  time.Time
	wallpaperRefreshing atomic.Bool
	pairCommitMu        sync.Mutex
	activePairCommits   map[string]chan struct{}
	regProbeMu         sync.Mutex
	regRttMs           map[string]int64
	regFirstDone       bool
	regSendErrMu       sync.Mutex
	regSendErrAt       map[string]time.Time
	healthMu           sync.Mutex
	lastObservedPub    map[string]string
	lastJoinLogs       map[string]joinLogRecord
	punchBurstsMu      sync.Mutex
	punchBursts        map[string]time.Time
	aggPunchMu          sync.Mutex
	aggPunchActive      atomic.Bool
	aggSlotCancel       context.CancelFunc
	aggSlotDone         chan struct{}
	aggSlotFP           string
	aggPunchSeen        map[string]time.Time
	hostNatMu              sync.Mutex
	hostNatProbeMu         sync.Mutex
	hostNatObsByTarget     map[string]*net.UDPAddr
	hostNatSecrets         map[string]string
	hostNatProbeTargets    []*net.UDPAddr
	hostNatProbeSeen       map[string]bool
	hostNatProbeSeqGen     int
	hostNatObsCh           chan struct{}
	hostNatResult          NATDetectionResult
	hostNatUpdatedAt       time.Time
	hostNatRefreshing      atomic.Bool
	hostNatSent            map[string]time.Time
	hostNatLastLog         string
	hostStunEgress             []string
	hostExtraEgressObs         []EgressNATObservation
	hostNatHasDynamicExtra     bool
	hostStunSecondaryUpdatedAt time.Time
	hostSecondarySTUNTargets   map[string]*net.UDPAddr
	hostStunLastIPSet          string
	clientPubMu            sync.Mutex
	clientPublicEPs        map[string][]clientRecordedPubEP
	pairPunchSecretsMu  sync.Mutex
	pairPunchSecrets    map[string]string
	ephemMu             sync.Mutex
	ephemClosers        map[uint64]func()
	ephemSeq            atomic.Uint64
	ephemCount          atomic.Int32
	famHealth          map[string]*familyRegHealth
	registerInterval   time.Duration
	ackTimeout         time.Duration
	rebindCooldownBase time.Duration
	desiredBindIPsFn   func(bindIP string, wantV4, wantV6 bool) (string, string, bool, bool)
	rebindNewSlotFn    func(fam, bindIP string) (*familyTransportSlot, error)
	runCtx             context.Context
	metered            atomic.Bool
	peerEncMu          sync.RWMutex
	peerEncV2          map[string]bool
	runTLSCfg          *tls.Config
	runQCfg            *quic.Config
	runOnControl       func(raw []byte, remote *net.UDPAddr, fam string)
	runOnControlMux    func(raw []byte, remote *net.UDPAddr, fam string, relaySlot uint32)
	runOnControlMuxSlot func(replySlot *familyTransportSlot, raw []byte, remote *net.UDPAddr, fam string, relaySlot uint32)
	runOnConn          func(conn *quic.Conn, mux *mediaMuxPacketConn, fam string)
	closeCh            chan struct{}
	closeOne           sync.Once
}

func StartHost(cfg HostConfig) (*HostService, error) {
	if cfg.Headless {
		cfg.TargetAddr = "off"
		cfg.StreamTargetAddr = "off"
		cfg.DisableAutoStreamer = true
	}
	if cfg.TargetAddr == "" {
		cfg.TargetAddr = "127.0.0.1:3389"
	}
	if strings.TrimSpace(cfg.StreamTargetAddr) == "" {
		if cfg.OnDemandStream {
			cfg.StreamTargetAddr = "pending"
		} else {
			cfg.StreamTargetAddr = "127.0.0.1:34890"
		}
	}
	stateDir := strings.TrimSpace(cfg.StateDir)
	if stateDir == "" {
		stateDir = DefaultStateDir()
	}

	roomPrefix := SanitizeDeviceName(cfg.HostName)
	cfg.Room = strings.TrimSpace(cfg.Room)
	var identity *DeviceIdentity
	var err error
	if cfg.Room == "" {
		if diskCfg, lErr := LoadServiceConfig(ServiceConfigPath(stateDir)); lErr == nil && strings.TrimSpace(diskCfg.Room) != "" {
			cfg.Room = strings.TrimSpace(diskCfg.Room)
		} else if defRoom, defID, rErr := LoadOrCreateHostRoom(stateDir, roomPrefix); rErr == nil && defRoom != "" {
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
		cfg.Room = FormatDefaultRoom(roomPrefix, identity.Fingerprint)
	}

	allowPath := filepath.Join(stateDir, "authorized_clients.json")
	trusted := NewTrustedClientStore(allowPath, cfg.AllowClients)

	// Refuse anonymous unauthenticated exposure when neither token nor pinned client cert is provided:
	// auto-generate a strong persistent random token instead of leaving access open, and reload any
	// persisted host.token on subsequent restarts/upgrades even after clients have paired.
	if cfg.Token == "" {
		tokPath := filepath.Join(stateDir, "host.token")
		if trusted.Count() == 0 {
			genTok, tokErr := LoadOrCreateHostToken(tokPath)
			if tokErr != nil {
				return nil, fmt.Errorf("generate host token: %w", tokErr)
			}
			cfg.Token = genTok
			log.Printf("[host] ⚠️ 未指定 -token 且无已绑定客户端指纹，已自动生成持久房间密钥并写入 %s", tokPath)
		} else if raw, rErr := os.ReadFile(tokPath); rErr == nil {
			if tok := strings.TrimSpace(string(raw)); len(tok) >= 12 {
				cfg.Token = tok
			}
		}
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

	prefV4Port, prefV6Port := loadPreferredHostUDPPorts(stateDir)
	ds, err := newDualStackTransportWithPreferredPorts(cfg.BindIP, true, true, prefV4Port, prefV6Port, 0)
	if err != nil {
		return nil, fmt.Errorf("bind dual-stack udp: %w", err)
	}
	savePreferredHostUDPPorts(stateDir, ds.port4(), ds.port6())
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

	deferRestorePhysical := false
	if (cfg.InServiceMode || cfg.StopEventHandle != 0) && !cfg.DisableAutoStreamer &&
		!strings.EqualFold(strings.TrimSpace(cfg.StreamTargetAddr), "off") &&
		!strings.EqualFold(strings.TrimSpace(cfg.StreamTargetAddr), "none") {
		CleanupStaleUserStreamer()
		if winupdate.IsVddKeeperHoldingDisplay() {
			deferRestorePhysical = true
			log.Printf("[host] 🛡️ 检测到虚拟屏保活进程仍在托管显示，跳过启动前物理显示器恢复")
		} else if consumeUpdateRestartPendingFlag(stateDir) {
			if HasPendingStreamerRestoreBackup() {
				deferRestorePhysical = true
				log.Printf("[host] ⚡ 检测到服务升级重启，暂缓恢复物理显示器（%s 内无活跃连接将自动兜底恢复）", updateRestartRestoreGrace)
			}
		} else if HasPendingStreamerRestoreBackup() {
			if rErr := RestorePhysicalDisplaysViaStreamer(); rErr != nil {
				log.Printf("[host] ⚠️ 启动前恢复物理显示器状态失败: %v", rErr)
			}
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

	activeRegInterval := 12 * time.Second
	if cfg.RegisterIntervalSec > 0 {
		activeRegInterval = time.Duration(cfg.RegisterIntervalSec) * time.Second
	}
	initRegInterval := activeRegInterval
	if strings.EqualFold(strings.TrimSpace(cfg.StreamTargetAddr), "pending") {
		standbySec := cfg.StandbyRegisterIntervalSec
		if standbySec <= 0 {
			standbySec = 25
		}
		initRegInterval = time.Duration(standbySec) * time.Second
	}

	now := time.Now()
	svc := &HostService{
		cfg:                cfg,
		hostName:           hostName,
		identity:           identity,
		trusted:            trusted,
		screenW:            max(0, cfg.ScreenWidth),
		screenH:            max(0, cfg.ScreenHeight),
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
		pairNotifyCh:       make(chan struct{}, 2),
		regNotifyCh:        make(chan struct{}, 2),
		regResetCh:         make(chan time.Duration, 4),
		streamTargetAddr:   strings.TrimSpace(cfg.StreamTargetAddr),
		streamAuthToken:    cfg.StreamAuthToken,
		streamConsentEvCh:  make(chan StreamConsentEvent, 16),
		lanPairPortBound:   0,
		overlaySlots:       make(map[string]*hostOverlaySlot),
		activeConns:        make(map[*quic.Conn]string),
		activeConnMuxes:    make(map[*quic.Conn]*mediaMuxPacketConn),
		activeServiceConns: make(map[*quic.Conn]int),
		extendConns:        make(map[*quic.Conn]bool),
		fwdConns:           make(map[*quic.Conn]*hostForwardConn),
		ctrlSessions:       make(map[string]*hostControlSession),
		clientMetaByFP:     make(map[string]hostClientMeta),
		filePeers:          make(map[*quic.Conn]*hostFilePeer),
		hostFileHub:        NewFileHub(),
		hostTerminalHub:    NewTerminalHub(),
		fwdLoop:            NewForwardLoopCoordinator(identity.Fingerprint),
		regRttMs:           make(map[string]int64),
		lastObservedPub:    make(map[string]string),
		punchBursts:        make(map[string]time.Time),
		aggPunchSeen:       make(map[string]time.Time),
		hostNatObsByTarget: make(map[string]*net.UDPAddr),
		hostNatSecrets:     make(map[string]string),
		hostNatProbeSeen:   make(map[string]bool),
		hostNatObsCh:       make(chan struct{}, 8),
		clientPublicEPs:    make(map[string][]clientRecordedPubEP),
		ephemClosers:       make(map[uint64]func()),
		famHealth: map[string]*familyRegHealth{
			"v4": {createdAt: now},
			"v6": {createdAt: now},
		},
		registerInterval:   initRegInterval,
		ackTimeout:         45 * time.Second,
		rebindCooldownBase: 90 * time.Second,
		desiredBindIPsFn:   desiredAutoBindIPs,
		rebindNewSlotFn:    newFamilyTransportSlot,
		closeCh:            make(chan struct{}),
	}
	svc.hostClientFP.Store(normalizeFullFingerprintOrEmpty(cfg.HostClientFingerprint))
	if strings.TrimSpace(cfg.DefaultLoginUser) != "" {
		svc.hostTerminalHub.SetDefaultLoginUser(cfg.DefaultLoginUser)
	}
	go svc.hostTerminalHub.SyncExternalSessions()
	if deferRestorePhysical {
		go svc.scheduleDeferredDisplayRestore(updateRestartRestoreGrace)
	}
	if cfg.UseUPnP && ds.conn4 != nil {
		svc.refreshUPnPAsync(ds.boundV4, ds.port4(), true)
	}
	if seedGen := now.UnixMicro(); seedGen > 0 {
		svc.ctrlStatusGen.Store(uint64(seedGen))
	}
	svc.srvMu.Lock()
	svc.rebuildServerTargetsLocked()
	svc.srvMu.Unlock()
	if hostOS := svc.effectiveHostOS(); (hostOS == "windows" || hostOS == "linux") &&
		!strings.EqualFold(strings.TrimSpace(cfg.StreamTargetAddr), "off") &&
		!strings.EqualFold(strings.TrimSpace(cfg.StreamTargetAddr), "none") {
		svc.refreshVideoEncodersAsync()
	}
	if s4 != nil && s4.mux != nil {
		s4.mux.SetRelayMuxFilter(svc.isServerUDPMuxAddr)
	}
	if s6 != nil && s6.mux != nil {
		s6.mux.SetRelayMuxFilter(svc.isServerUDPMuxAddr)
	}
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
	registerProcessHostLoopCoordinator(svc.fwdLoop)
	return svc, nil
}

type joinLogRecord struct {
	sig string
	at  time.Time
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

// hasActiveConnsForFamily reports whether any active QUIC session is currently riding on
// the primary transport slot for fam ("v4" or "v6"). Unclassified synthetic/test connections
// (where activeConnMuxes[conn] is nil) conservatively block all families.
func (h *HostService) hasActiveConnsForFamily(fam string) bool {
	if h == nil {
		return false
	}
	h.dsMu.RLock()
	var targetMux *mediaMuxPacketConn
	if fam == "v4" && h.slot4 != nil {
		targetMux = h.slot4.mux
	} else if fam == "v6" && h.slot6 != nil {
		targetMux = h.slot6.mux
	}
	h.dsMu.RUnlock()

	h.activeConnsMu.Lock()
	defer h.activeConnsMu.Unlock()
	for conn := range h.activeConns {
		m := h.activeConnMuxes[conn]
		if m == nil || (targetMux != nil && m == targetMux) {
			return true
		}
	}
	return false
}

func (h *HostService) acquireServiceConnActive(conn *quic.Conn) func() {
	if h == nil || conn == nil {
		return func() {}
	}
	h.activeConnsMu.Lock()
	if h.activeServiceConns == nil {
		h.activeServiceConns = make(map[*quic.Conn]int)
	}
	h.activeServiceConns[conn]++
	h.activeConnsMu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			h.activeConnsMu.Lock()
			if h.activeServiceConns != nil {
				if cur := h.activeServiceConns[conn]; cur <= 1 {
					delete(h.activeServiceConns, conn)
				} else {
					h.activeServiceConns[conn] = cur - 1
				}
			}
			h.activeConnsMu.Unlock()
		})
	}
}

func (h *HostService) hasHealthyDirectConnForPeer(peerFP string) bool {
	return h.hasHealthyDirectConnForPeerTargets(peerFP)
}

// hasHealthyDirectConnForPeerTargets reports whether peerFP already owns a healthy direct
// connection matching one of candidateAddrs. When candidateAddrs is non-empty, a new process
// (such as a standalone CLI using a different ephemeral UDP port with the same client cert)
// must not have its punch reply suppressed.
func (h *HostService) hasHealthyDirectConnForPeerTargets(peerFP string, candidateAddrs ...string) bool {
	if h == nil {
		return false
	}
	norm := NormalizeFingerprint(peerFP)
	if norm == "" {
		return false
	}
	var candSet map[string]struct{}
	if len(candidateAddrs) > 0 {
		candSet = make(map[string]struct{}, len(candidateAddrs))
		for _, raw := range candidateAddrs {
			clean := strings.TrimSpace(raw)
			if clean == "" {
				continue
			}
			if ua, err := net.ResolveUDPAddr("udp", clean); err == nil && ua != nil {
				ua = normalizeUDPAddr(ua)
				if ua != nil && ua.Port > 0 {
					candSet[normalizeAddrOrRaw(ua.String())] = struct{}{}
					continue
				}
			}
			candSet[normalizeAddrOrRaw(clean)] = struct{}{}
		}
	}
	h.activeConnsMu.Lock()
	defer h.activeConnsMu.Unlock()
	for conn, fp := range h.activeConns {
		if conn == nil || fp != norm || conn.Context().Err() != nil {
			continue
		}
		if h.isServerAddr(conn.RemoteAddr()) {
			continue
		}
		if len(candSet) == 0 {
			return true
		}
		remoteKey := normalizeAddrOrRaw(conn.RemoteAddr().String())
		if _, ok := candSet[remoteKey]; ok {
			return true
		}
	}
	return false
}

// ActiveServiceConnCount returns the number of peer QUIC connections currently
// holding long-lived service streams (remote control, port forwarding, or file transfer).
func (h *HostService) ActiveServiceConnCount() int {
	if h == nil {
		return 0
	}
	h.activeConnsMu.Lock()
	n := len(h.activeServiceConns)
	h.activeConnsMu.Unlock()
	return n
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

// LoopCoordinator returns this host's forwarding loop coordinator.
func (h *HostService) LoopCoordinator() *ForwardLoopCoordinator {
	return h.loopCoordinator()
}

func (h *HostService) loopCoordinator() *ForwardLoopCoordinator {
	if h == nil {
		return nil
	}
	h.revPortsMu.Lock()
	defer h.revPortsMu.Unlock()
	if h.fwdLoop == nil {
		var fp string
		if h.identity != nil {
			fp = h.identity.Fingerprint
		}
		h.fwdLoop = NewForwardLoopCoordinator(fp)
	}
	return h.fwdLoop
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

func (h *HostService) isServerUDPMuxAddr(addr *net.UDPAddr) bool {
	return h.isServerAddr(addr)
}

func (h *HostService) isServerAddr(addr net.Addr) bool {
	if addr == nil {
		return false
	}
	if rma, ok := addr.(*relayMuxAddr); ok && rma != nil && rma.server != nil {
		addr = rma.server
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

func sameStringMap(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, va := range a {
		if vb, ok := b[k]; !ok || vb != va {
			return false
		}
	}
	return true
}

func (h *HostService) hasConfiguredRelayEntries() bool {
	if h == nil {
		return false
	}
	h.srvMu.RLock()
	has := len(h.relayEntries) > 0 || strings.TrimSpace(h.cfg.ServerAddr) != ""
	h.srvMu.RUnlock()
	return has
}

func (h *HostService) configuredServerToken() string {
	if h == nil {
		return ""
	}
	h.srvMu.RLock()
	tok := h.cfg.ServerToken
	h.srvMu.RUnlock()
	return tok
}

func (h *HostService) refreshConfiguredServers(ctx context.Context) bool {
	h.srvMu.RLock()
	gen := h.relayConfigGen
	entries := append([]RelayServerEntry(nil), h.relayEntries...)
	h.srvMu.RUnlock()
	if len(entries) == 0 {
		return false
	}
	v4s, v6s, _, _, cfgSecrets, err := resolveRelayServerEndpointsOrdered(ctx, entries, 34880)
	if err != nil {
		return false
	}
	h.srvMu.Lock()
	if h.relayConfigGen != gen {
		h.srvMu.Unlock()
		return false
	}
	changed := !sameUDPAddrSlice(h.configuredSrv4, v4s) || !sameUDPAddrSlice(h.configuredSrv6, v6s) || !sameStringMap(h.configuredSecrets, cfgSecrets)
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

// UpdateRelayServers hot-swaps the host's configured signaling/relay server entries
// and triggers immediate MsgRegister to newly added servers without closing the
// HostService or disrupting active P2P/relay client sessions.
func (h *HostService) UpdateRelayServers(ctx context.Context, entries []RelayServerEntry) (bool, error) {
	if h == nil {
		return false, errors.New("host service is nil")
	}
	norm := NormalizeRelayServerEntries(entries, 34880)
	if len(norm) == 0 {
		return false, errors.New("relay server list cannot be empty")
	}
	addrStr := RelayServerAddrsString(norm, 34880)
	uniformTok, _ := uniformRelayServerToken(norm)

	h.srvMu.Lock()
	prevNorm := NormalizeRelayServerEntries(h.relayEntries, 34880)
	entriesChanged := !RelayServerEntriesEqual(prevNorm, norm)
	h.relayConfigGen++
	gen := h.relayConfigGen
	h.relayEntries = append([]RelayServerEntry(nil), norm...)
	h.cfg.RelayServers = append([]RelayServerEntry(nil), norm...)
	h.cfg.ServerAddr = addrStr
	h.cfg.ServerToken = uniformTok
	h.srvMu.Unlock()

	if ctx == nil {
		ctx = context.Background()
	}
	dnsCtx := ctx
	var dnsCancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		dnsCtx, dnsCancel = context.WithTimeout(ctx, 5*time.Second)
	}
	if dnsCancel != nil {
		defer dnsCancel()
	}

	v4s, v6s, _, _, cfgSecrets, err := resolveRelayServerEndpointsOrdered(dnsCtx, norm, 34880)
	if err != nil {
		log.Printf("[host] ⚠️ 热更新节点列表后暂无法解析新地址 (%v)，已保留新配置并将在后台重试解析", err)
		return entriesChanged, nil
	}

	h.srvMu.Lock()
	if h.relayConfigGen != gen {
		h.srvMu.Unlock()
		return entriesChanged, nil
	}
	targetsChanged := !sameUDPAddrSlice(h.configuredSrv4, v4s) || !sameUDPAddrSlice(h.configuredSrv6, v6s) || !sameStringMap(h.configuredSecrets, cfgSecrets)
	h.configuredSrv4 = v4s
	h.configuredSrv6 = v6s
	h.configuredSecrets = cfgSecrets
	h.rebuildServerTargetsLocked()
	h.srvMu.Unlock()

	changed := entriesChanged || targetsChanged
	if changed {
		log.Printf("[host] ⚡ 已无缝热更新中转/信令节点列表 (count=%d v4=%d v6=%d)，保持活跃会话不断连", len(norm), len(v4s), len(v6s))
		select {
		case h.regNotifyCh <- struct{}{}:
		default:
		}
	}
	return changed, nil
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

type clientRecordedPubEP struct {
	addr       *net.UDPAddr
	recordedAt time.Time
}

func (h *HostService) recordClientPublicAddrs(clientFP string, rawAddrs ...string) {
	if h == nil || len(rawAddrs) == 0 {
		return
	}
	normFP := NormalizeFingerprint(clientFP)
	if normFP == "" {
		return
	}
	eps := collectDistinctPublicEndpointsFromStrings(rawAddrs, 8)
	if len(eps) == 0 {
		return
	}
	now := time.Now()
	h.clientPubMu.Lock()
	if h.clientPublicEPs == nil {
		h.clientPublicEPs = make(map[string][]clientRecordedPubEP)
	}
	for fp, list := range h.clientPublicEPs {
		var kept []clientRecordedPubEP
		for _, item := range list {
			if item.addr != nil && now.Sub(item.recordedAt) <= 90*time.Second {
				kept = append(kept, item)
			}
		}
		if len(kept) == 0 {
			delete(h.clientPublicEPs, fp)
		} else {
			h.clientPublicEPs[fp] = kept
		}
	}
	if _, exists := h.clientPublicEPs[normFP]; !exists && len(h.clientPublicEPs) >= 16 {
		for fp := range h.clientPublicEPs {
			delete(h.clientPublicEPs, fp)
			break
		}
	}
	cur := h.clientPublicEPs[normFP]
	// Merge newly observed endpoints at the front, preserving latest port per distinct public IP.
	byIP := make(map[string]clientRecordedPubEP, len(cur)+len(eps))
	var order []string
	for i := len(eps) - 1; i >= 0; i-- {
		ep := eps[i]
		if ep == nil || ep.IP == nil {
			continue
		}
		ipStr := ep.IP.String()
		byIP[ipStr] = clientRecordedPubEP{addr: copyUDPAddr(ep), recordedAt: now}
	}
	for _, ep := range eps {
		if ep == nil || ep.IP == nil {
			continue
		}
		ipStr := ep.IP.String()
		found := false
		for _, k := range order {
			if k == ipStr {
				found = true
				break
			}
		}
		if !found {
			order = append(order, ipStr)
		}
	}
	for _, item := range cur {
		if item.addr == nil || item.addr.IP == nil {
			continue
		}
		ipStr := item.addr.IP.String()
		if _, hasNew := byIP[ipStr]; !hasNew {
			byIP[ipStr] = item
			order = append(order, ipStr)
		}
	}
	if len(order) > 6 {
		order = order[:6]
	}
	merged := make([]clientRecordedPubEP, 0, len(order))
	for _, ipStr := range order {
		merged = append(merged, byIP[ipStr])
	}
	h.clientPublicEPs[normFP] = merged
	h.clientPubMu.Unlock()
}

func (h *HostService) getClientPublicEndpoints(clientFP string) []*net.UDPAddr {
	if h == nil {
		return nil
	}
	normFP := NormalizeFingerprint(clientFP)
	if normFP == "" {
		return nil
	}
	now := time.Now()
	h.clientPubMu.Lock()
	list := h.clientPublicEPs[normFP]
	out := make([]*net.UDPAddr, 0, len(list))
	for _, item := range list {
		if item.addr != nil && now.Sub(item.recordedAt) <= 90*time.Second {
			out = append(out, copyUDPAddr(item.addr))
		}
	}
	h.clientPubMu.Unlock()
	return out
}

func (h *HostService) collectAdvertiseLocalAddrs() []string {
	ds := h.currentTransport()
	rawLocal := ds.localAddrs()
	if ds != nil {
		if ds.boundV4 == "127.0.0.1" && ds.port4() > 0 {
			rawLocal = append(rawLocal, net.JoinHostPort("127.0.0.1", strconv.Itoa(ds.port4())))
		}
		if ds.boundV6 == "::1" && ds.port6() > 0 {
			rawLocal = append(rawLocal, formatHostPort("::1", ds.port6()))
		}
	}

	h.healthMu.Lock()
	pubV4 := h.lastObservedPub["v4"]
	h.healthMu.Unlock()
	primaryIP := ""
	if pubV4 != "" {
		if ua, err := net.ResolveUDPAddr("udp4", pubV4); err == nil && ua.IP != nil {
			primaryIP = ua.IP.String()
		}
	}

	h.upnpMu.Lock()
	u := h.upnp
	h.upnpMu.Unlock()
	upnpExt := u.ExternalAddr()

	h.hostNatMu.Lock()
	stunEgress := append([]string(nil), h.hostStunEgress...)
	h.hostNatMu.Unlock()

	var secondaryWAN []string
	var primaryWAN []string
	seen := make(map[string]bool)
	appendUnique := func(dst *[]string, raw string) {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || seen[trimmed] {
			return
		}
		for k := range seen {
			if sameUDPAddrString(k, trimmed) {
				return
			}
		}
		seen[trimmed] = true
		*dst = append(*dst, trimmed)
	}

	for _, ep := range stunEgress {
		ua, err := net.ResolveUDPAddr("udp4", ep)
		if err != nil || ua == nil || ua.IP == nil || !isPublicRoutableIPv4(ua.IP) {
			continue
		}
		if primaryIP != "" && ua.IP.String() == primaryIP {
			appendUnique(&primaryWAN, ep)
		} else {
			appendUnique(&secondaryWAN, ep)
		}
	}
	if upnpExt != "" {
		appendUnique(&primaryWAN, upnpExt)
	}

	ovAddrs := h.collectOverlayLocalAddrs()
	addrs := make([]string, 0, len(secondaryWAN)+len(primaryWAN)+len(rawLocal)+len(ovAddrs))
	// Prioritize secondary policy-routed WAN endpoints ahead of private LAN addresses so
	// server.go's LocalAddrs cap never truncates secondary ISP egresses or overlay endpoints.
	addrs = append(addrs, secondaryWAN...)
	addrs = append(addrs, primaryWAN...)
	if len(ovAddrs) > 0 {
		lanCap := 0
		for _, a := range prioritizeLanAddrs(rawLocal, 4) {
			prevLen := len(addrs)
			appendUnique(&addrs, a)
			if len(addrs) > prevLen {
				lanCap++
				if lanCap >= 2 {
					break
				}
			}
		}
		ovCap := 0
		for _, a := range ovAddrs {
			prevLen := len(addrs)
			appendUnique(&addrs, a)
			if len(addrs) > prevLen {
				ovCap++
				if ovCap >= maxOverlayActiveInterfaces*2 {
					break
				}
			}
		}
	} else {
		for _, a := range rawLocal {
			appendUnique(&addrs, a)
		}
	}
	return addrs
}

func (h *HostService) collectHostCoordLocalAddrs(nat NATDetectionResult) []string {
	var raw []string
	h.hostNatMu.Lock()
	for _, ex := range h.hostExtraEgressObs {
		if ex.PublicIP != "" && ex.BasePort > 0 && ex.PublicIP != nat.PublicIP {
			raw = append(raw, net.JoinHostPort(ex.PublicIP, strconv.Itoa(ex.BasePort)))
		}
	}
	for _, ep := range h.hostStunEgress {
		raw = append(raw, ep)
	}
	h.hostNatMu.Unlock()
	raw = append(raw, nat.ObservedAddrs...)
	h.upnpMu.Lock()
	u := h.upnp
	h.upnpMu.Unlock()
	if ext := u.ExternalAddr(); ext != "" {
		raw = append(raw, ext)
	}
	return collectDistinctPublicEndpointStrings(raw, 8)
}

func (h *HostService) collectClientAggressiveTargets(
	normFP string,
	plan *AggressivePunchPlan,
	fallbackRemote *net.UDPAddr,
	extraLocalAddrs []string,
) []*net.UDPAddr {
	if len(extraLocalAddrs) > 0 {
		h.recordClientPublicAddrs(normFP, extraLocalAddrs...)
	}
	allowLoop := h.allowsLoopbackAggressiveTarget(fallbackRemote)
	targetIP := validateAggressiveTargetIP(plan.PublicIP, fallbackRemote, allowLoop)
	singlePortPerIP := plan.Action == "host_pool" || plan.Action == "reverse_easy"
	const maxDistinctIPs = 5

	var out []*net.UDPAddr
	seenAddr := make(map[string]bool)
	seenIP := make(map[string]bool)
	addEP := func(ep *net.UDPAddr) {
		norm := normalizeUDPAddr(ep)
		if norm == nil || norm.IP == nil || norm.Port <= 0 || norm.Port > 65535 {
			return
		}
		v4 := norm.IP.To4()
		if v4 == nil {
			return
		}
		if !isPublicRoutableIPv4(v4) && !(allowLoop && v4.IsLoopback()) && !(v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127) {
			return
		}
		ipStr := v4.String()
		if seenIP[ipStr] && singlePortPerIP {
			return
		}
		if !seenIP[ipStr] && len(seenIP) >= maxDistinctIPs {
			return
		}
		k := norm.String()
		if seenAddr[k] {
			return
		}
		seenIP[ipStr] = true
		seenAddr[k] = true
		out = append(out, norm)
	}

	if targetIP != nil && plan.BasePort > 0 && plan.BasePort <= 65535 {
		addEP(&net.UDPAddr{IP: targetIP, Port: plan.BasePort})
	}
	extraEPs := collectDistinctPublicEndpointsFromStrings(extraLocalAddrs, 8)
	var deferredExtra []*net.UDPAddr
	for _, ep := range extraEPs {
		if singlePortPerIP && plan.BasePort > 0 && plan.BasePort <= 65535 {
			diff := ep.Port - plan.BasePort
			if diff < -32 || diff > 32 {
				// Likely came from firstConn (clientNAT/natObsByTarget) merged into LocalAddrs; remap its IP to revConn BasePort after fresh revConn entries.
				deferredExtra = append(deferredExtra, ep)
				continue
			}
		}
		addEP(ep)
	}

	addHistorical := func(ep *net.UDPAddr) {
		norm := normalizeUDPAddr(ep)
		if norm == nil || norm.IP == nil {
			return
		}
		v4 := norm.IP.To4()
		if v4 == nil {
			return
		}
		if singlePortPerIP && plan.BasePort > 0 && plan.BasePort <= 65535 {
			// Single revConn preserves source port across destinations, so prefer active BasePort over stale historical ports.
			addEP(&net.UDPAddr{IP: net.IPv4(v4[0], v4[1], v4[2], v4[3]).To4(), Port: plan.BasePort})
			return
		}
		addEP(norm)
	}
	for _, ep := range deferredExtra {
		addHistorical(ep)
	}
	if fallbackRemote != nil && fallbackRemote.Port > 0 {
		addHistorical(fallbackRemote)
	}
	for _, ep := range h.getClientPublicEndpoints(normFP) {
		addHistorical(ep)
	}
	if !singlePortPerIP && plan.BasePort > 0 && plan.BasePort <= 65535 {
		ips := make([]string, 0, len(seenIP))
		for k := range seenIP {
			ips = append(ips, k)
		}
		sort.Strings(ips)
		for _, ipStr := range ips {
			if p := net.ParseIP(ipStr).To4(); p != nil {
				addEP(&net.UDPAddr{IP: p, Port: plan.BasePort})
			}
		}
	}
	return out
}

func normalizeFullFingerprintOrEmpty(fp string) string {
	norm := NormalizeFingerprint(fp)
	if len(norm) == 64 {
		return norm
	}
	return ""
}

// SetHostClientFingerprint updates the client certificate fingerprint advertised in bidirectional pairing.
func (h *HostService) SetHostClientFingerprint(fp string) {
	if h == nil {
		return
	}
	if norm := normalizeFullFingerprintOrEmpty(fp); norm != "" {
		h.hostClientFP.Store(norm)
	}
}

// HostClientFingerprint returns the local controller client certificate fingerprint linked to this host.
func (h *HostService) HostClientFingerprint() string {
	if h == nil {
		return ""
	}
	v, _ := h.hostClientFP.Load().(string)
	return v
}

func (h *HostService) isControlAllowedForPeer(clientFP string) bool {
	if h == nil {
		return false
	}
	norm := NormalizeFingerprint(clientFP)
	if h.isStrictAllowlistActive() {
		return h.trusted != nil && h.trusted.IsControlAllowed(norm)
	}
	return h.trusted == nil || !h.trusted.IsControlDenied(norm)
}

func (h *HostService) isIdleAccessAllowedForPeer(clientFP string) bool {
	if !h.isControlAllowedForPeer(clientFP) {
		return false
	}
	norm := NormalizeFingerprint(clientFP)
	if h.trusted != nil && h.trusted.IsIdleAccessDenied(norm) {
		return false
	}
	return true
}

func (h *HostService) hasActiveControlSessionForPeer(clientFP string) bool {
	if h == nil {
		return false
	}
	norm := NormalizeFingerprint(clientFP)
	if len(norm) != 64 {
		return false
	}
	h.ctrlSessionsMu.Lock()
	defer h.ctrlSessionsMu.Unlock()
	for _, s := range h.ctrlSessions {
		if s != nil && s.clientFP == norm {
			return true
		}
	}
	return false
}

func (h *HostService) canAccessFileOrPortForPeer(clientFP string) bool {
	return h.isIdleAccessAllowedForPeer(clientFP) || h.hasActiveControlSessionForPeer(clientFP)
}

func (h *HostService) isIdleTerminalAllowedForPeer(clientFP string) bool {
	if h == nil || h.trusted == nil {
		return false
	}
	return h.trusted.IsIdleTerminalAllowed(clientFP)
}

func (h *HostService) canAccessTerminalForPeer(clientFP string) bool {
	return h.isControlAllowedForPeer(clientFP) && (h.isIdleTerminalAllowedForPeer(clientFP) || h.hasActiveControlSessionForPeer(clientFP))
}

func (h *HostService) ActiveTerminalSessions() []TerminalSessionInfo {
	if h == nil || h.hostTerminalHub == nil {
		return nil
	}
	return h.hostTerminalHub.ListSessions()
}

func (h *HostService) KillTerminalSession(sessionID string) bool {
	if h == nil || h.hostTerminalHub == nil {
		return false
	}
	return h.hostTerminalHub.KillSession(sessionID)
}

func (h *HostService) RenameTerminalSession(sessionID, title string) (TerminalSessionInfo, bool) {
	if h == nil || h.hostTerminalHub == nil {
		return TerminalSessionInfo{}, false
	}
	sess := h.hostTerminalHub.getSession(sessionID)
	if sess == nil {
		return TerminalSessionInfo{}, false
	}
	info, changed := sess.SetCustomTitle(title)
	if changed {
		h.hostTerminalHub.notifyChange()
	}
	return info, true
}

func (h *HostService) ReorderTerminalSessions(sessionIDs []string) []TerminalSessionInfo {
	if h == nil || h.hostTerminalHub == nil {
		return nil
	}
	return h.hostTerminalHub.ReorderSessions(sessionIDs)
}

func (h *HostService) notifyHostForwardControlChanged(clientFP string) {
	if h == nil {
		return
	}
	norm := NormalizeFingerprint(clientFP)
	h.activeConnsMu.Lock()
	targets := make([]*hostForwardConn, 0, len(h.fwdConns))
	for _, hf := range h.fwdConns {
		if hf != nil && hf.clientFP == norm {
			targets = append(targets, hf)
		}
	}
	h.activeConnsMu.Unlock()
	for _, hf := range targets {
		hf.notifyControlSessionChanged()
	}
}

func (h *HostService) enforceIdleAccessPolicyForPeer(clientFP string) {
	if h == nil || !h.isControlAllowedForPeer(clientFP) || h.canAccessFileOrPortForPeer(clientFP) {
		return
	}
	norm := NormalizeFingerprint(clientFP)
	h.ctrlSessionsMu.Lock()
	ctrlConns := make(map[*quic.Conn]bool, len(h.ctrlSessions))
	for _, s := range h.ctrlSessions {
		if s != nil && s.clientFP == norm && s.conn != nil {
			ctrlConns[s.conn] = true
		}
	}
	h.ctrlSessionsMu.Unlock()

	h.activeConnsMu.Lock()
	fwdTargets := make([]*hostForwardConn, 0, len(h.fwdConns))
	for _, hf := range h.fwdConns {
		if hf != nil && hf.clientFP == norm {
			fwdTargets = append(fwdTargets, hf)
		}
	}
	closeConns := make([]*quic.Conn, 0, len(h.activeConns))
	for c, fp := range h.activeConns {
		if fp == norm && c != nil && !ctrlConns[c] && !h.extendConns[c] {
			closeConns = append(closeConns, c)
		}
	}
	h.activeConnsMu.Unlock()

	for _, hf := range fwdTargets {
		hf.disableReverseForIdleDenied()
	}
	for _, c := range closeConns {
		log.Printf("[host] ⛔ 未开启闲时文件/端口访问权限，断开非远控隧道: fp=%s", ShortFingerprint(norm))
		_ = c.CloseWithError(QuicAppErrIdleAccessDenied, encodeSessionEndedCloseReason(SessionEndedReasonIdleAccessDenied, ""))
	}
}

// BuildLocalPeerHostDescriptor returns this host's descriptor for reverse bidirectional pairing.
func (h *HostService) BuildLocalPeerHostDescriptor() *PeerHostDescriptor {
	if h == nil || h.identity == nil {
		return nil
	}
	_, targetPort := splitHostPortOrIP(h.cfg.TargetAddr, 3389)
	_, streamPort := splitHostPortOrIP(h.cfg.StreamTargetAddr, 34890)
	effRelays := h.effectiveRelayEntries()
	effServerStr := RelayServerAddrsString(effRelays, 34880)
	legacySrvToken := h.configuredServerToken()
	if common, ok := uniformRelayServerToken(effRelays); ok {
		legacySrvToken = common
	}
	wp := h.cachedWallpaperSnapshotNonBlocking()
	if len(wp.JPEG) == 0 && h.cfg.WallpaperProvider == nil {
		wp = h.currentWallpaperSnapshot()
	}
	var wpB64 string
	if len(wp.JPEG) > 0 && len(wp.JPEG) <= maxWallpaperFrameBytes {
		candidate := base64.StdEncoding.EncodeToString(wp.JPEG)
		if len(candidate) <= maxPairDescriptorWallpaperBytes {
			wpB64 = candidate
		}
	}
	sw, sh := h.currentScreenSize()
	var pairedAtMs int64
	if h.trusted != nil {
		pairedAtMs = h.trusted.NextMonotonicTimestampMs()
	} else {
		pairedAtMs = time.Now().UnixMilli()
	}
	return NormalizePeerHostDescriptor(&PeerHostDescriptor{
		HostName:        h.hostName,
		HostFingerprint: h.identity.Fingerprint,
		HostOS:          h.effectiveHostOS(),
		Headless:        h.isHeadlessMode(),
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
		ScreenWidth:     sw,
		ScreenHeight:    sh,
		PairedAtMs:      pairedAtMs,
	})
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
	h.clearPairPunchSecrets()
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
	var revokeUnpaired []revokeTarget
	var revokeControl []revokeTarget
	var enforceIdleFPs []string
	seenIdleFP := make(map[string]bool)
	for c, fp := range h.activeConns {
		if !h.trusted.IsAllowed(fp) {
			revokeUnpaired = append(revokeUnpaired, revokeTarget{conn: c, fp: fp})
		} else if !h.isControlAllowedForPeer(fp) {
			revokeControl = append(revokeControl, revokeTarget{conn: c, fp: fp})
		} else if !h.isIdleAccessAllowedForPeer(fp) && !seenIdleFP[fp] {
			seenIdleFP[fp] = true
			enforceIdleFPs = append(enforceIdleFPs, fp)
		}
	}
	for _, hf := range h.fwdConns {
		if hf == nil {
			continue
		}
		if h.isControlAllowedForPeer(hf.clientFP) && !h.isIdleAccessAllowedForPeer(hf.clientFP) && !seenIdleFP[hf.clientFP] {
			seenIdleFP[hf.clientFP] = true
			enforceIdleFPs = append(enforceIdleFPs, hf.clientFP)
		}
	}
	h.activeConnsMu.Unlock()

	h.ctrlSessionsMu.Lock()
	var unpairedCtrl []*hostControlSession
	var deniedCtrl []*hostControlSession
	for _, s := range h.ctrlSessions {
		if !h.trusted.IsAllowed(s.clientFP) {
			unpairedCtrl = append(unpairedCtrl, s)
		} else if !h.isControlAllowedForPeer(s.clientFP) {
			deniedCtrl = append(deniedCtrl, s)
		}
	}
	h.ctrlSessionsMu.Unlock()
	h.ctrlStatusGen.Add(1)
	h.notifyRegisterStatusUpdate()
	terminatedConns := make(map[*quic.Conn]bool, len(unpairedCtrl)+len(deniedCtrl))
	for _, s := range unpairedCtrl {
		if s.conn != nil {
			terminatedConns[s.conn] = true
		}
		log.Printf("[host] 🔌 设备已解除配对，立即终止活跃远控会话: sid=%s fp=%s",
			s.id, ShortFingerprint(s.clientFP))
		h.terminateControlSession(s, SessionEndedReasonPeerUnpaired, "")
	}
	for _, s := range deniedCtrl {
		if s.conn != nil {
			terminatedConns[s.conn] = true
		}
		log.Printf("[host] ⛔ 设备控制权限已关闭，立即终止活跃远控会话: sid=%s fp=%s",
			s.id, ShortFingerprint(s.clientFP))
		h.terminateControlSession(s, SessionEndedReasonControlDenied, "")
	}
	for _, target := range revokeControl {
		if terminatedConns[target.conn] {
			continue
		}
		log.Printf("[host] ⛔ 设备控制权限已关闭，断开活跃控制隧道: fp=%s", ShortFingerprint(target.fp))
		_ = target.conn.CloseWithError(QuicAppErrControlDenied, encodeSessionEndedCloseReason(SessionEndedReasonControlDenied, ""))
	}
	for _, target := range revokeUnpaired {
		if terminatedConns[target.conn] {
			continue
		}
		log.Printf("[host] 🔌 检测到设备已从白名单移除，主动断开活跃隧道: fp=%s", ShortFingerprint(target.fp))
		_ = target.conn.CloseWithError(QuicAppErrPeerUnpaired, encodeSessionEndedCloseReason(SessionEndedReasonPeerUnpaired, ""))
	}
	for _, fp := range enforceIdleFPs {
		h.enforceIdleAccessPolicyForPeer(fp)
	}
	h.ctrlStatusGen.Add(1)
	h.notifyRegisterStatusUpdate()
}

const hostUpdateLeaseDuration = 45 * time.Second

func (h *HostService) isUpdating() bool {
	if h == nil {
		return false
	}
	until := h.updatingUntilNano.Load()
	return until > 0 && time.Now().UnixNano() < until
}

func (h *HostService) isHeadlessMode() bool {
	if h == nil {
		return false
	}
	return h.cfg.Headless
}

func (h *HostService) effectiveHostOS() string {
	if h != nil {
		if hos := NormalizeHostOS(h.cfg.HostOS); hos != "" {
			return hos
		}
	}
	return CurrentHostOS()
}

func (h *HostService) sendRegisterNow(includePair bool) {
	if h == nil || !h.hasServerTargets() {
		return
	}
	wp := h.cachedWallpaperSnapshotNonBlocking()
	h.sendRegisterPerServer(ControlPacket{
		Type:           MsgRegister,
		Room:           h.cfg.Room,
		Role:           "host",
		CertFP:         h.identity.Fingerprint,
		HostName:       h.hostName,
		WallpaperHash:  wp.Hash,
		HostOS:         h.effectiveHostOS(),
		RelayMux:       true,
		CtrlStatusBlob: h.sealedControlStatusBlob(),
		LocalAddrs:     h.collectAdvertiseLocalAddrs(),
	})
	if includePair {
		if active, pairKey, _, _, _, remSec := h.pairing.ActiveCredentials(); active && pairKey != "" {
			h.sendPairRegisterPacket(pairKey, remSec)
		}
	}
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
	saveUpdateRestartPendingFlag(h.cfg.StateDir, nowNano)
	if winupdate.HoldVddKeeperForUpdate(20000) {
		log.Printf("[host] 🛡️ 已通知虚拟屏保活进程保持 20s 不断屏")
	}
	h.ctrlStatusGen.Add(1)
	h.sendRegisterNow(false)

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

type hostClientMeta struct {
	DeviceName string `json:"deviceName"`
	DeviceType string `json:"deviceType,omitempty"`
	HostOS     string `json:"hostOs,omitempty"`
}

type hostClientMetaReply struct {
	HostOS       string `json:"hostOs,omitempty"`
	Headless     bool   `json:"headless,omitempty"`
	ScreenWidth  int    `json:"screenWidth,omitempty"`
	ScreenHeight int    `json:"screenHeight,omitempty"`
}

type hostControlSession struct {
	id          string
	clientFP    string
	deviceName  string
	deviceType  string
	hostOS      string
	protocol    string // "stream" | "rdp"
	startedAtMs int64
	conn        *quic.Conn
	cancel      func()
	notifyEnded func(reason, by string)
}

func sanitizeControllerDeviceType(name, rawType string) string {
	low := strings.ToLower(strings.TrimSpace(rawType))
	switch low {
	case "android", "mobile", "tablet", "pc":
		return low
	}
	if norm := NormalizeDeviceType(rawType); norm != "" {
		return norm
	}
	return ResolveClientDeviceType(name, "")
}

func (h *HostService) notifyRegisterStatusUpdate() {
	if h == nil || h.isClosed() {
		return
	}
	select {
	case h.regNotifyCh <- struct{}{}:
	default:
	}
}

func (h *HostService) resolveClientDisplayMeta(clientFP string) (deviceName, deviceType string) {
	normFP := NormalizeFingerprint(clientFP)
	if h != nil {
		h.clientMetaMu.Lock()
		if m, ok := h.clientMetaByFP[normFP]; ok {
			deviceName = m.DeviceName
			deviceType = m.DeviceType
		}
		h.clientMetaMu.Unlock()

		if h.trusted != nil && (deviceName == "" || deviceType == "") {
			if rec, ok := h.trusted.DynamicRecords()[normFP]; ok {
				if deviceName == "" {
					deviceName = SanitizeDeviceName(rec.Name)
				}
				if deviceType == "" && rec.DeviceType != "" {
					deviceType = sanitizeControllerDeviceType(deviceName, rec.DeviceType)
				}
			}
		}
	}
	if deviceName == "" {
		if normFP != "" {
			deviceName = "设备 " + ShortFingerprint(normFP)
		} else {
			deviceName = "远控设备"
		}
	}
	if deviceType == "" {
		deviceType = sanitizeControllerDeviceType(deviceName, "")
	}
	return deviceName, deviceType
}

func (h *HostService) resolveClientHostOS(clientFP string) string {
	if h == nil {
		return ""
	}
	normFP := NormalizeFingerprint(clientFP)
	h.clientMetaMu.Lock()
	defer h.clientMetaMu.Unlock()
	if m, ok := h.clientMetaByFP[normFP]; ok {
		return NormalizeHostOS(m.HostOS)
	}
	return ""
}

func (h *HostService) handleClientMetaStream(stream *quic.Stream, clientFP string) {
	if stream == nil {
		return
	}
	defer stream.Close()
	_ = stream.SetDeadline(time.Now().Add(3 * time.Second))

	var lenBuf [2]byte
	if _, err := io.ReadFull(stream, lenBuf[:]); err != nil {
		return
	}
	sz := int(binary.BigEndian.Uint16(lenBuf[:]))
	if sz == 0 || sz > 512 {
		return
	}
	buf := make([]byte, sz)
	if _, err := io.ReadFull(stream, buf); err != nil {
		return
	}
	var meta hostClientMeta
	if err := json.Unmarshal(buf, &meta); err != nil {
		return
	}
	cleanName := SanitizeDeviceName(meta.DeviceName)
	cleanType := sanitizeControllerDeviceType(cleanName, meta.DeviceType)
	cleanHostOS := NormalizeHostOS(meta.HostOS)
	normFP := NormalizeFingerprint(clientFP)
	if len(normFP) != 64 {
		return
	}

	h.clientMetaMu.Lock()
	if h.clientMetaByFP == nil {
		h.clientMetaByFP = make(map[string]hostClientMeta)
	}
	prev, had := h.clientMetaByFP[normFP]
	next := hostClientMeta{
		DeviceName: cleanName,
		DeviceType: cleanType,
		HostOS:     cleanHostOS,
	}
	if next.DeviceName == "" && had {
		next.DeviceName = prev.DeviceName
	}
	if next.HostOS == "" && had {
		next.HostOS = prev.HostOS
	}
	h.clientMetaByFP[normFP] = next
	h.clientMetaMu.Unlock()

	if h.trusted != nil && (h.trusted.IsAllowed(normFP) || !h.isStrictAllowlistActive()) && cleanName != "" {
		h.trusted.PinWithDeviceMeta(normFP, cleanName, cleanType)
	}

	changedLive := false
	h.ctrlSessionsMu.Lock()
	for _, s := range h.ctrlSessions {
		if s != nil && s.clientFP == normFP {
			if next.DeviceName != "" && s.deviceName != next.DeviceName {
				s.deviceName = next.DeviceName
				changedLive = true
			}
			if next.DeviceType != "" && s.deviceType != next.DeviceType {
				s.deviceType = next.DeviceType
				changedLive = true
			}
			if next.HostOS != "" && s.hostOS != next.HostOS {
				s.hostOS = next.HostOS
				changedLive = true
			}
		}
	}
	if changedLive {
		h.ctrlStatusGen.Add(1)
	}
	h.ctrlSessionsMu.Unlock()
	if changedLive {
		h.notifyRegisterStatusUpdate()
	}

	replyBytes := []byte{1}
	sw, sh := h.currentScreenSize()
	if replyJSON, jErr := json.Marshal(hostClientMetaReply{
		HostOS:       h.effectiveHostOS(),
		Headless:     h.isHeadlessMode(),
		ScreenWidth:  sw,
		ScreenHeight: sh,
	}); jErr == nil && len(replyJSON) > 0 && len(replyJSON) <= 512 {
		buf := make([]byte, 3+len(replyJSON))
		buf[0] = 1
		binary.BigEndian.PutUint16(buf[1:3], uint16(len(replyJSON)))
		copy(buf[3:], replyJSON)
		replyBytes = buf
	}
	_, _ = stream.Write(replyBytes)
}

func (h *HostService) registerControlSession(
	conn *quic.Conn,
	clientFP string,
	protocol string,
	cancel func(),
	notifyEnded func(reason, by string),
) string {
	if h == nil {
		return ""
	}
	normFP := NormalizeFingerprint(clientFP)
	devName, devType := h.resolveClientDisplayMeta(normFP)
	hostOS := h.resolveClientHostOS(normFP)
	sid := fmt.Sprintf("s%d-%s", h.ctrlSessionSeq.Add(1), NewNonceHex()[:4])
	proto := strings.ToLower(strings.TrimSpace(protocol))
	if proto != "rdp" {
		proto = "stream"
	}
	sess := &hostControlSession{
		id:          sid,
		clientFP:    normFP,
		deviceName:  devName,
		deviceType:  devType,
		hostOS:      hostOS,
		protocol:    proto,
		startedAtMs: time.Now().UnixMilli(),
		conn:        conn,
		cancel:      cancel,
		notifyEnded: notifyEnded,
	}

	h.ctrlSessionsMu.Lock()
	if h.ctrlSessions == nil {
		h.ctrlSessions = make(map[string]*hostControlSession)
	}
	h.ctrlSessions[sid] = sess
	h.activeCtrlStreams.Store(int32(len(h.ctrlSessions)))
	h.ctrlStatusGen.Add(1)
	h.ctrlSessionsMu.Unlock()
	h.notifyHostForwardControlChanged(normFP)
	h.notifyRegisterStatusUpdate()
	return sid
}

func (h *HostService) unregisterControlSession(sid string) {
	if h == nil || sid == "" {
		return
	}
	h.ctrlSessionsMu.Lock()
	sess, existed := h.ctrlSessions[sid]
	var normFP string
	if existed {
		if sess != nil {
			normFP = sess.clientFP
		}
		delete(h.ctrlSessions, sid)
		h.activeCtrlStreams.Store(int32(len(h.ctrlSessions)))
		h.ctrlStatusGen.Add(1)
	}
	h.ctrlSessionsMu.Unlock()
	if existed {
		if normFP != "" && !h.canAccessFileOrPortForPeer(normFP) {
			// Allow a brief Make-Before-Break grace window so route switching (e.g. Relay -> P2P)
			// can register the replacement control stream before non-RC tunnels are closed.
			time.AfterFunc(500*time.Millisecond, func() {
				if h.isClosed() || h.canAccessFileOrPortForPeer(normFP) {
					return
				}
				h.enforceIdleAccessPolicyForPeer(normFP)
			})
		}
		h.notifyRegisterStatusUpdate()
	}
}

func (h *HostService) SnapshotControlStatus() []RemoteControllerInfo {
	if h == nil {
		return nil
	}
	h.ctrlSessionsMu.Lock()
	out := make([]RemoteControllerInfo, 0, len(h.ctrlSessions))
	for _, s := range h.ctrlSessions {
		if s == nil {
			continue
		}
		shortFP := strings.ToLower(NormalizeFingerprint(s.clientFP))
		if len(shortFP) > 16 {
			shortFP = shortFP[:16]
		}
		out = append(out, RemoteControllerInfo{
			SessionID:   s.id,
			ClientFP:    shortFP,
			DeviceName:  s.deviceName,
			DeviceType:  s.deviceType,
			HostOS:      s.hostOS,
			Protocol:    s.protocol,
			StartedAtMs: s.startedAtMs,
		})
	}
	h.ctrlSessionsMu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].StartedAtMs != out[j].StartedAtMs {
			return out[i].StartedAtMs < out[j].StartedAtMs
		}
		return out[i].SessionID < out[j].SessionID
	})
	return out
}

func (h *HostService) UpdateScreenSize(w, hPx int) {
	if h == nil || w <= 0 || hPx <= 0 {
		return
	}
	h.screenMu.Lock()
	changed := h.screenW != w || h.screenH != hPx
	h.screenW = w
	h.screenH = hPx
	h.screenMu.Unlock()
	if changed {
		h.ctrlStatusGen.Add(1)
		h.notifyRegisterStatusUpdate()
	}
}

func (h *HostService) currentScreenSize() (int, int) {
	if h == nil {
		return 0, 0
	}
	h.screenMu.RLock()
	w, hPx := h.screenW, h.screenH
	h.screenMu.RUnlock()
	if w <= 0 || hPx <= 0 {
		return 0, 0
	}
	return w, hPx
}

func (h *HostService) currentVideoEncoderCaps() VideoEncoderCapabilities {
	if h == nil {
		return VideoEncoderCapabilities{}
	}
	h.videoEncMu.RLock()
	caps := h.videoEncCaps
	h.videoEncMu.RUnlock()
	if !caps.Detected {
		return VideoEncoderCapabilities{}
	}
	out := caps
	if len(caps.HardwareEncoders) > 0 {
		out.HardwareEncoders = append([]HardwareEncoderInfo(nil), caps.HardwareEncoders...)
	}
	return out
}

func (h *HostService) refreshVideoEncodersAsync() {
	if h == nil {
		return
	}
	hostOS := h.effectiveHostOS()
	if hostOS != "windows" && hostOS != "linux" {
		return
	}
	go func() {
		caps := QueryVideoEncoderCapabilities()
		if !caps.Detected {
			log.Printf("[host] ⚠️ 未探测到本机视频编码器列表 (os=%s)", hostOS)
			return
		}
		h.videoEncMu.Lock()
		h.videoEncCaps = caps
		h.videoEncMu.Unlock()
		names := make([]string, 0, len(caps.HardwareEncoders))
		for _, hw := range caps.HardwareEncoders {
			lbl := hw.AdapterName
			if lbl == "" {
				lbl = hw.EncoderName
			}
			if lbl == "" {
				lbl = hw.ID
			}
			names = append(names, hw.ID+"="+lbl)
		}
		log.Printf("[host] 🎞️ 已探测本机视频编码器 (os=%s hw=%d cpu=%v): %s", hostOS, len(names), caps.CPUAvailable, strings.Join(names, ", "))
		h.ctrlStatusGen.Add(1)
		h.notifyRegisterStatusUpdate()
	}()
}

func (h *HostService) sealedControlStatusBlob() string {
	return h.sealedControlStatusBlobWithLimit(defaultMaxSealedCtrlStatusBlob)
}

func (h *HostService) sealedControlStatusBlobWithLimit(maxBlobLen int) string {
	if h == nil || strings.TrimSpace(h.cfg.Token) == "" {
		return ""
	}
	if h.trusted != nil && h.trusted.ReloadIfChanged() {
		log.Printf("[host] 🔄 检测到 authorized_clients.json 外部变更，已自动重新加载")
		h.ctrlStatusGen.Add(1)
	}
	sw, sh := h.currentScreenSize()
	return sealHostControlStatusWithCapabilitiesLimit(
		h.cfg.Room,
		h.identity.Fingerprint,
		h.cfg.Token,
		h.ctrlStatusGen.Load(),
		h.effectiveHostOS(),
		h.isHeadlessMode(),
		h.isUpdating(),
		sw,
		sh,
		h.SnapshotControlStatus(),
		h.trusted.DeniedClientShortFPs(),
		h.trusted.IdleDeniedClientShortFPs(),
		h.trusted.IdleTerminalAllowedClientShortFPs(),
		h.trusted.RevokedClients(),
		h.currentVideoEncoderCaps(),
		maxBlobLen,
	)
}

func (h *HostService) EffectiveRoom() string {
	if h == nil {
		return ""
	}
	return h.cfg.Room
}

func (h *HostService) EffectiveToken() string {
	if h == nil {
		return ""
	}
	return h.cfg.Token
}

func (h *HostService) HostName() string {
	if h == nil {
		return ""
	}
	return h.hostName
}

func (h *HostService) TrustedClients() []AuthorizedClientInfo {
	if h == nil {
		return nil
	}
	return BuildAuthorizedClientList(ServiceConfig{
		StateDir:     h.cfg.StateDir,
		AllowClients: h.cfg.AllowClients,
	})
}

func (h *HostService) UnpinClient(fp string) bool {
	if h == nil || h.trusted == nil {
		return false
	}
	ok := h.trusted.Unpin(fp)
	if ok {
		if h.hostTerminalHub != nil {
			h.hostTerminalHub.KillSessionsByOwner(fp)
		}
		h.SyncTrustedClients()
	}
	return ok
}

func (h *HostService) UnpinClientPassive(fp string) bool {
	if h == nil || h.trusted == nil {
		return false
	}
	ok := h.trusted.UnpinPassive(fp)
	if ok {
		h.SyncTrustedClients()
	}
	return ok
}

func (h *HostService) PendingUnpairs() []PendingUnpairRecord {
	if h == nil || h.trusted == nil {
		return nil
	}
	return h.trusted.PendingUnpairs()
}

func (h *HostService) AckPendingUnpairs(fps []string, maxUnpairedAtMs int64) bool {
	if h == nil || h.trusted == nil {
		return false
	}
	return h.trusted.AckPendingUnpairs(fps, maxUnpairedAtMs)
}

func (h *HostService) RenameClient(fp, newName string) bool {
	if h == nil || h.trusted == nil {
		return false
	}
	return h.trusted.Rename(fp, newName)
}

func (h *HostService) SetClientControlAllowed(fp string, allowed bool) bool {
	if h == nil || h.trusted == nil {
		return false
	}
	ok := h.trusted.SetControlAllowed(fp, allowed)
	if ok {
		if !allowed && h.hostTerminalHub != nil {
			h.hostTerminalHub.KillSessionsByOwner(fp)
		}
		h.SyncTrustedClients()
	}
	return ok
}

func (h *HostService) SetClientIdleAccessAllowed(fp string, allowed bool) bool {
	if h == nil || h.trusted == nil {
		return false
	}
	ok := h.trusted.SetIdleAccessAllowed(fp, allowed)
	if ok {
		h.SyncTrustedClients()
	}
	return ok
}

func (h *HostService) SetClientIdleTerminalAllowed(fp string, allowed bool) bool {
	if h == nil || h.trusted == nil {
		return false
	}
	ok := h.trusted.SetIdleTerminalAllowed(fp, allowed)
	if ok {
		h.SyncTrustedClients()
	}
	return ok
}

func (h *HostService) TrustedClientsHasControl(fp string) bool {
	return h.isControlAllowedForPeer(fp)
}

func (h *HostService) KickControlSession(sessionID, by string) int {
	if h == nil {
		return 0
	}
	targetSID := strings.TrimSpace(sessionID)
	if targetSID == "" {
		targetSID = "*"
	}
	byName := SanitizeDeviceName(by)
	if byName == "" {
		byName = SanitizeDeviceName(h.hostName)
	}
	if byName == "" {
		byName = DefaultHostDisplayName()
	}
	return h.kickMatchingControlSessions(targetSID, byName)
}

func (h *HostService) terminateControlSession(sess *hostControlSession, reason, by string) {
	if sess == nil {
		return
	}
	if sess.notifyEnded != nil {
		sess.notifyEnded(reason, by)
		time.Sleep(100 * time.Millisecond)
	}
	if sess.cancel != nil {
		sess.cancel()
	}
	if sess.conn != nil {
		code := QuicAppErrSessionKicked
		switch reason {
		case SessionEndedReasonTakenOver:
			code = QuicAppErrSessionTakenOver
		case SessionEndedReasonControlDenied:
			code = QuicAppErrControlDenied
		case SessionEndedReasonPeerUnpaired:
			code = QuicAppErrPeerUnpaired
		}
		_ = sess.conn.CloseWithError(code, encodeSessionEndedCloseReason(reason, by))
	}
}

func (h *HostService) terminateOtherControlSessions(newClientFP, newDeviceName string) {
	if h == nil {
		return
	}
	normNewFP := NormalizeFingerprint(newClientFP)
	h.ctrlSessionsMu.Lock()
	var targets []*hostControlSession
	for _, s := range h.ctrlSessions {
		if s != nil && s.clientFP != normNewFP {
			targets = append(targets, s)
		}
	}
	h.ctrlSessionsMu.Unlock()
	if len(targets) == 0 {
		return
	}
	var wg sync.WaitGroup
	for _, tgt := range targets {
		tgt := tgt
		wg.Add(1)
		go func() {
			defer wg.Done()
			h.terminateControlSession(tgt, SessionEndedReasonTakenOver, newDeviceName)
		}()
	}
	wg.Wait()
}

func (h *HostService) sendSessionKickAckReply(ackPkt ControlPacket, udpRemote *net.UDPAddr, isLan bool) {
	if isLan {
		ackPkt.Sig = ""
		h.lanPairPortMu.Lock()
		lanConn := h.lanPairConn
		h.lanPairPortMu.Unlock()
		if lanConn != nil {
			if raw, err := encodeControlPacket(ackPkt); err == nil {
				_, _ = lanConn.WriteToUDP(raw, udpRemote)
				return
			}
		}
		if dsCur := h.currentTransport(); dsCur != nil {
			_ = dsCur.writeControl(ackPkt, udpRemote)
		}
		return
	}
	ackPkt.Sig = ""
	h.signServerPacketForAddr(&ackPkt, udpRemote)
	if dsCur := h.currentTransport(); dsCur != nil {
		_ = dsCur.writeControl(ackPkt, udpRemote)
	}
}

func (h *HostService) handleSessionKickPacket(pkt ControlPacket, udpRemote *net.UDPAddr, _ string, isLan bool) {
	if h == nil || h.isUpdating() || h.cfg.Token == "" || udpRemote == nil {
		return
	}
	if pkt.Room != h.cfg.Room {
		return
	}
	if h.isPeerBlocked(udpRemote, pkt.CertFP) {
		return
	}
	if NormalizeFingerprint(pkt.PeerFP) != h.identity.Fingerprint {
		return
	}
	normCallerFP := NormalizeFingerprint(pkt.CertFP)
	if len(normCallerFP) != 64 {
		return
	}
	if h.replay.ValidateFreshness(pkt.Timestamp, pkt.Nonce) != nil {
		return
	}
	req, err := OpenSessionKickRequest(&pkt, h.cfg.Token)
	if err != nil {
		if blocked := h.recordAuthFailure(udpRemote, normCallerFP); blocked {
			log.Printf("[host] ⛔ 远程断开信令 E2E 验签失败，已临时限流 (remote=%s fp=%s)",
				udpRemote, ShortFingerprint(normCallerFP))
		}
		return
	}
	if h.replay.CheckAndRecord("kick:"+normCallerFP, pkt.Timestamp, pkt.Nonce) != nil {
		return
	}
	h.recordAuthSuccess(udpRemote, normCallerFP)

	sendAck := func(ackBody sessionKickAckWire) {
		reply := ControlPacket{
			Type:   MsgSessionKickAck,
			Room:   h.cfg.Room,
			Role:   "host",
			CertFP: h.identity.Fingerprint,
			PeerFP: normCallerFP,
			Seq:    pkt.Seq,
		}
		if sErr := SealSessionKickAck(&reply, h.cfg.Token, ackBody); sErr != nil {
			return
		}
		h.sendSessionKickAckReply(reply, udpRemote, isLan)
	}

	if req.Action == "p2p_policy_sync" {
		if h.trusted == nil || !h.trusted.IsControlAllowed(normCallerFP) {
			log.Printf("[policy-sync] 拒绝未授权控制端信令同步打洞能力: fp=%s", ShortFingerprint(normCallerFP))
			sendAck(sessionKickAckWire{
				Ok:    false,
				Error: "对方未允许你控制此设备",
			})
			return
		}
		adopted, winStr, winTs := h.trusted.UpdatePeerPunchStrengthForPeer(normCallerFP, "", req.PunchStrength, req.PunchStrengthUpdatedAtMs)
		if adopted {
			log.Printf("[policy-sync] 已通过信令接收并保存对端打洞能力: fp=%s strength=%s ts=%d", ShortFingerprint(normCallerFP), winStr, winTs)
			if h.cfg.OnPeerPunchStrengthSync != nil {
				cb := h.cfg.OnPeerPunchStrengthSync
				go cb(normCallerFP, winStr, winTs)
			}
		}
		sendAck(sessionKickAckWire{
			Ok:                       true,
			PunchStrength:            winStr,
			PunchStrengthUpdatedAtMs: winTs,
		})
		return
	}

	if req.Action == "unpair" {
		if !h.trusted.IsAllowed(normCallerFP) {
			if h.trusted.HasPendingUnpair(normCallerFP) {
				sendAck(sessionKickAckWire{Ok: true})
				return
			}
			log.Printf("[host] ⛔ 拒绝未授权设备的解除配对请求: fp=%s", ShortFingerprint(normCallerFP))
			sendAck(sessionKickAckWire{
				Ok:          false,
				Controllers: h.SnapshotControlStatus(),
				Error:       "该控制设备未在主机信任白名单内",
			})
			return
		}
		peerHostFP := NormalizeFingerprint(req.PeerHostFP)
		if len(peerHostFP) != 64 {
			if rec, ok := h.trusted.DynamicRecords()[normCallerFP]; ok {
				peerHostFP = NormalizeFingerprint(rec.PeerHostFingerprint)
			}
		}
		byName := SanitizeDeviceName(req.ByDeviceName)
		if byName == "" {
			byName, _ = h.resolveClientDisplayMeta(normCallerFP)
		}
		unpairedAtMs := req.UnpairedAtMs
		if unpairedAtMs <= 0 {
			unpairedAtMs = pkt.Timestamp
		}
		if unpairedAtMs <= 0 {
			unpairedAtMs = time.Now().UnixMilli()
		}
		h.trusted.RecordPendingUnpair(normCallerFP, peerHostFP, byName, unpairedAtMs)
		h.UnpinClientPassive(normCallerFP)
		log.Printf("[host] 🔓 收到对端解除配对信令，已自动移除信任并记录待同步解绑: name=%q fp=%s peerHostFP=%s",
			byName, ShortFingerprint(normCallerFP), ShortFingerprint(peerHostFP))
		sendAck(sessionKickAckWire{Ok: true})
		return
	}

	// Enforce strict trust allowlist without pairing-window exemption for remote session termination.
	if h.isStrictAllowlistActive() && !h.trusted.IsAllowed(normCallerFP) {
		log.Printf("[host] ⛔ 拒绝未授权设备的远程断开请求: fp=%s", ShortFingerprint(normCallerFP))
		sendAck(sessionKickAckWire{
			Ok:          false,
			Controllers: h.SnapshotControlStatus(),
			Error:       "该控制设备未在主机信任白名单内",
		})
		return
	}
	if !h.isControlAllowedForPeer(normCallerFP) {
		log.Printf("[host] ⛔ 拒绝未允许控制权限设备的远程断开请求: fp=%s", ShortFingerprint(normCallerFP))
		sendAck(sessionKickAckWire{
			Ok:          false,
			Controllers: h.SnapshotControlStatus(),
			Error:       "对方未允许你控制此设备",
		})
		return
	}

	if req.Action != "kick" {
		sendAck(sessionKickAckWire{
			Ok:          false,
			Controllers: h.SnapshotControlStatus(),
			Error:       "不支持的操作类型",
		})
		return
	}

	targetSID := strings.TrimSpace(req.SessionID)
	if targetSID == "" {
		targetSID = "*"
	}
	byName := SanitizeDeviceName(req.ByDeviceName)
	if byName == "" {
		byName, _ = h.resolveClientDisplayMeta(normCallerFP)
	}

	kicked := h.kickMatchingControlSessions(targetSID, byName)
	if kicked > 0 {
		log.Printf("[host] 🔌 已执行远程断开指令 (count=%d sid=%s by=%s fp=%s)",
			kicked, targetSID, byName, ShortFingerprint(normCallerFP))
	}

	sendAck(sessionKickAckWire{
		Ok:          true,
		KickedCount: kicked,
		Controllers: h.SnapshotControlStatus(),
	})
}

func (h *HostService) kickMatchingControlSessions(targetSID, byName string) int {
	if h == nil {
		return 0
	}
	h.ctrlSessionsMu.Lock()
	var targets []*hostControlSession
	for _, s := range h.ctrlSessions {
		if s == nil {
			continue
		}
		if targetSID == "*" || s.id == targetSID {
			targets = append(targets, s)
		}
	}
	h.ctrlSessionsMu.Unlock()

	if len(targets) == 0 {
		return 0
	}
	var wg sync.WaitGroup
	kickedIDs := make(map[string]struct{}, len(targets))
	for _, tgt := range targets {
		tgt := tgt
		kickedIDs[tgt.id] = struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			h.terminateControlSession(tgt, SessionEndedReasonKicked, byName)
		}()
	}
	wg.Wait()

	deadline := time.Now().Add(400 * time.Millisecond)
	for time.Now().Before(deadline) {
		stillAlive := false
		h.ctrlSessionsMu.Lock()
		for sid := range kickedIDs {
			if _, exists := h.ctrlSessions[sid]; exists {
				stillAlive = true
				break
			}
		}
		h.ctrlSessionsMu.Unlock()
		if !stillAlive {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	// Force-remove any lingering entry whose stream teardown lagged beyond 400ms.
	removedStale := false
	h.ctrlSessionsMu.Lock()
	for sid := range kickedIDs {
		if _, exists := h.ctrlSessions[sid]; exists {
			delete(h.ctrlSessions, sid)
			removedStale = true
		}
	}
	if removedStale {
		h.activeCtrlStreams.Store(int32(len(h.ctrlSessions)))
		h.ctrlStatusGen.Add(1)
	}
	h.ctrlSessionsMu.Unlock()
	h.notifyRegisterStatusUpdate()
	return len(targets)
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
		if strings.TrimSpace(req.ClientFingerprint) != "" {
			h.SetHostClientFingerprint(req.ClientFingerprint)
		}
		st, err := h.StartPairing()
		if err != nil {
			return PipeResponse{OK: false, Error: err.Error()}
		}
		return PipeResponse{OK: true, Pairing: &st}
	case PipeActionSetClientControl:
		if !h.SetClientControlAllowed(req.Fingerprint, req.AllowControl) {
			return PipeResponse{OK: false, Error: "未找到对应配对设备或指纹无效"}
		}
		return PipeResponse{OK: true}
	case PipeActionSetClientIdleAccess:
		if req.AllowIdleAccess && !h.isControlAllowedForPeer(req.Fingerprint) {
			return PipeResponse{OK: false, Error: "请先开启“允许该设备控制本机”"}
		}
		if !h.SetClientIdleAccessAllowed(req.Fingerprint, req.AllowIdleAccess) {
			return PipeResponse{OK: false, Error: "未找到对应配对设备或指纹无效"}
		}
		return PipeResponse{OK: true}
	case PipeActionSetClientIdleTerminal:
		if req.AllowIdleTerminal && !h.isControlAllowedForPeer(req.Fingerprint) {
			return PipeResponse{OK: false, Error: "请先开启“允许该设备控制本机”"}
		}
		if !h.SetClientIdleTerminalAllowed(req.Fingerprint, req.AllowIdleTerminal) {
			return PipeResponse{OK: false, Error: "未找到对应配对设备或指纹无效"}
		}
		return PipeResponse{OK: true}
	case PipeActionTerminalKill:
		h.KillTerminalSession(req.SessionID)
		return PipeResponse{OK: true}
	case PipeActionTerminalRename:
		if _, ok := h.RenameTerminalSession(req.SessionID, req.Title); !ok {
			return PipeResponse{OK: false, Error: "终端会话不存在或已结束"}
		}
		return PipeResponse{OK: true}
	case PipeActionTerminalReorder:
		h.ReorderTerminalSessions(req.SessionIDs)
		return PipeResponse{OK: true}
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
	case PipeActionKickController:
		h.KickControlSession(req.SessionID, "")
		return PipeResponse{OK: true}
	case PipeActionForwardSyncClientListeners:
		coord := h.loopCoordinator()
		if coord != nil && req.FwdSync != nil && strings.TrimSpace(req.FwdSync.ClientID) != "" {
			coord.SyncListeners(strings.TrimSpace(req.FwdSync.ClientID), req.FwdSync.Listeners, syncedClientListenerTTL)
		}
		var hostFP string
		if h.identity != nil {
			hostFP = NormalizeFingerprint(h.identity.Fingerprint)
		}
		return PipeResponse{
			OK:      true,
			FwdResp: &ForwardLoopPipeResponse{LocalHostFP: hostFP},
		}
	case PipeActionForwardLoopTrace:
		coord := h.loopCoordinator()
		if coord == nil || req.FwdTrace == nil {
			return PipeResponse{OK: false, Error: "invalid forward trace request"}
		}
		tr := req.FwdTrace
		switch strings.ToLower(strings.TrimSpace(tr.Op)) {
		case "begin_pending":
			coord.BeginPendingLoopbackDial(tr.TargetPort)
			return PipeResponse{OK: true}
		case "end_pending":
			coord.EndPendingLoopbackDial(tr.TargetPort)
			return PipeResponse{OK: true}
		case "register":
			coord.RegisterOutboundLoopbackDial(tr.LocalAddr, tr.RemoteAddr, tr.TargetPort, tr.Hops)
			return PipeResponse{OK: true}
		case "lookup":
			hops, found := coord.LookupInboundLoopbackTrace(tr.RemoteAddr, tr.LocalAddr, tr.TargetPort)
			return PipeResponse{
				OK:      true,
				FwdResp: &ForwardLoopPipeResponse{Found: found, Hops: hops},
			}
		default:
			return PipeResponse{OK: false, Error: "unsupported forward trace op"}
		}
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

const (
	safeRegisterDatagramBytes     = 1400
	fallbackRegisterDatagramBytes = 1200
)

func (h *HostService) encodeRegisterPacketWithinLimit(pkt ControlPacket, sa *net.UDPAddr, maxBytes int) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = safeRegisterDatagramBytes
	}
	resign := func(p *ControlPacket) {
		p.Sig = ""
		if sa != nil {
			h.signServerPacketForAddr(p, sa)
		}
	}
	resign(&pkt)
	raw, err := encodeControlPacket(pkt)
	if err != nil {
		return nil, err
	}
	if len(raw) <= maxBytes {
		return raw, nil
	}
	// Re-seal CtrlStatusBlob to fit inside the remaining UDP datagram budget (keeping
	// room for DF-enabled sockets across Ethernet/PPPoE and IPv6 minimum-MTU paths).
	basePkt := pkt
	basePkt.CtrlStatusBlob = ""
	if baseRaw, bErr := encodeControlPacket(basePkt); bErr == nil {
		// Reserve bytes for JSON key/quotes around "csb".
		avail := maxBytes - len(baseRaw) - 10
		if avail > 0 {
			pkt.CtrlStatusBlob = h.sealedControlStatusBlobWithLimit(avail)
		} else {
			pkt.CtrlStatusBlob = ""
		}
		resign(&pkt)
		if raw2, e2 := encodeControlPacket(pkt); e2 == nil {
			raw = raw2
		}
	}
	// Last resort: drop trailing advertised local addresses if a host has many NICs.
	for len(raw) > maxBytes && len(pkt.LocalAddrs) > 2 {
		pkt.LocalAddrs = pkt.LocalAddrs[:len(pkt.LocalAddrs)-1]
		resign(&pkt)
		if raw2, e2 := encodeControlPacket(pkt); e2 == nil {
			raw = raw2
		} else {
			break
		}
	}
	if len(raw) > maxBytes && pkt.CtrlStatusBlob != "" {
		pkt.CtrlStatusBlob = ""
		resign(&pkt)
		if raw2, e2 := encodeControlPacket(pkt); e2 == nil {
			raw = raw2
		}
	}
	return raw, nil
}

func (h *HostService) logRegisterSendErrRateLimited(target string, pktLen int, err error) {
	if h == nil || err == nil {
		return
	}
	now := time.Now()
	h.regSendErrMu.Lock()
	if h.regSendErrAt == nil {
		h.regSendErrAt = make(map[string]time.Time)
	}
	last := h.regSendErrAt[target]
	if !last.IsZero() && now.Sub(last) < 30*time.Second {
		h.regSendErrMu.Unlock()
		return
	}
	h.regSendErrAt[target] = now
	h.regSendErrMu.Unlock()
	log.Printf("[host] ⚠️ 发送心跳注册失败 (target=%s bytes=%d): %v", target, pktLen, err)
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
			pkt.WireCaps = currentWireCaps
			raw, err := h.encodeRegisterPacketWithinLimit(pkt, sa, safeRegisterDatagramBytes)
			if err != nil {
				continue
			}
			wErr := ds.writeRaw(raw, sa)
			if wErr != nil && isDatagramTooLargeError(wErr) {
				if compactRaw, cErr := h.encodeRegisterPacketWithinLimit(pkt, sa, fallbackRegisterDatagramBytes); cErr == nil && len(compactRaw) < len(raw) {
					raw = compactRaw
					wErr = ds.writeRaw(raw, sa)
				}
			}
			if wErr != nil {
				h.logRegisterSendErrRateLimited(sa.String(), len(raw), wErr)
			}
		}
	}
	tr4, _, _ := ds.forFamily("v4")
	tr6, _, _ := ds.forFamily("v6")
	sendToList("v4", tr4, srv4)
	sendToList("v6", tr6, srv6)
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
	if ds.hasV4() {
		sendList(srv4)
	}
	if ds.hasV6() {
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
				if fresh, rErr := setupUPnPMapping(ds.boundV4Addr(), ds.port4()); rErr == nil && fresh != nil {
					h.upnpMu.Lock()
					prev := h.upnp
					h.upnp = fresh
					h.upnpMu.Unlock()
					if prev != nil && prev != cur {
						_ = prev.Close()
					}
					h.upnpWarned.Store(false)
					fExtIP, fExtPort, fIntIP, fIntPort := fresh.Summary()
					log.Printf("[host] ✅ 路由器 UPnP 映射已重连恢复: WAN=%s:%d -> 本机=%s:%d",
						fExtIP, fExtPort, fIntIP, fIntPort)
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

func (h *HostService) refreshUPnPAsync(boundV4 string, port4 int, initial bool) {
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
				if initial {
					log.Printf("[host] ⚠️ UPnP 映射未开启 (%v)，仍继续常规打洞与中继", err)
				} else {
					log.Printf("[host] ⚠️ UDP 通道重建后 UPnP 映射更新失败 (%v)，仍继续打洞与中继", err)
				}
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
		h.sendRegisterNow(false)
		fExtIP, fExtPort, fIntIP, fIntPort := fresh.Summary()
		if initial {
			log.Printf("[host] ✅ 路由器 UPnP 映射已开启: WAN=%s:%d -> 本机=%s:%d",
				fExtIP, fExtPort, fIntIP, fIntPort)
		} else {
			log.Printf("[host] ✅ 路由器 UPnP 映射已更新: WAN=%s:%d -> 本机=%s:%d",
				fExtIP, fExtPort, fIntIP, fIntPort)
		}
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
	onControlMux := h.runOnControlMux
	onControl := h.runOnControl
	onConn := h.runOnConn
	curSlot := h.slot4
	if fam == "v6" {
		curSlot = h.slot6
	}
	h.dsMu.RUnlock()

	if h.isClosed() || parentCtx == nil || parentCtx.Err() != nil || tlsCfg == nil || qCfg == nil || (onControlMux == nil && onControl == nil) || onConn == nil {
		return 0, 0, "", "", false
	}
	if h.isUpdating() || h.hasActiveConnsForFamily(fam) || h.pairing.HasActiveSession() {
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
	if nextSlot.mux != nil {
		nextSlot.mux.SetRelayMuxFilter(h.isServerUDPMuxAddr)
	}
	var startErr error
	if onControlMux != nil {
		startErr = nextSlot.startWithMux(parentCtx, tlsCfg, qCfg, onControlMux, onConn)
	} else {
		startErr = nextSlot.start(parentCtx, tlsCfg, qCfg, onControl, onConn)
	}
	if startErr != nil {
		nextSlot.close()
		log.Printf("[host] ⚠️ 启动新建 UDP %s 监听失败: %v", fam, startErr)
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
		h.hostNatMu.Lock()
		h.hostNatObsByTarget = make(map[string]*net.UDPAddr)
		h.hostNatProbeTargets = nil
		h.hostNatProbeSeen = make(map[string]bool)
		h.hostNatResult = NATDetectionResult{}
		h.hostNatUpdatedAt = time.Time{}
		h.hostNatSent = nil
		h.hostNatLastLog = ""
		h.hostNatMu.Unlock()
		InvalidateServerDNSCache()
		h.refreshUPnPAsync(newBound, newPort, false)
	}
	select {
	case h.regNotifyCh <- struct{}{}:
	default:
	}
	if ds := h.currentTransport(); ds != nil {
		savePreferredHostUDPPorts(h.cfg.StateDir, ds.port4(), ds.port6())
	}
	return oldPort, newPort, oldBound, newBound, true
}

const (
	lastUDPPortsFileName           = "last_udp_ports.json"
	updateRestartPendingFileName   = "update_restart_pending.flag"
	updateRestartPendingTTL        = 20 * time.Second
	updateRestartRestoreGrace      = 18 * time.Second
)

func saveUpdateRestartPendingFlag(stateDir string, nowNano int64) {
	if strings.TrimSpace(stateDir) == "" {
		return
	}
	dst := filepath.Join(stateDir, updateRestartPendingFileName)
	_ = os.WriteFile(dst, []byte(fmt.Sprintf("%d", nowNano)), 0o600)
}

func consumeUpdateRestartPendingFlag(stateDir string) bool {
	if strings.TrimSpace(stateDir) == "" {
		return false
	}
	p := filepath.Join(stateDir, updateRestartPendingFileName)
	raw, err := os.ReadFile(p)
	if err != nil {
		return false
	}
	_ = os.Remove(p)
	var ts int64
	if _, sErr := fmt.Sscanf(strings.TrimSpace(string(raw)), "%d", &ts); sErr != nil || ts <= 0 {
		return false
	}
	age := time.Duration(time.Now().UnixNano() - ts)
	return age >= 0 && age <= updateRestartPendingTTL
}

func (h *HostService) scheduleDeferredDisplayRestore(grace time.Duration) {
	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case <-h.closeCh:
		return
	case <-timer.C:
	}
	if h.isClosed() || h.hasActiveConns() || winupdate.IsVddKeeperHoldingDisplay() {
		return
	}
	if HasPendingStreamerRestoreBackup() {
		log.Printf("[host] ℹ️ 升级重启后 %s 内未收到客户端重连，正在兜底恢复物理显示器...", grace)
		if rErr := RestorePhysicalDisplaysViaStreamer(); rErr != nil {
			log.Printf("[host] ⚠️ 兜底恢复物理显示器状态失败: %v", rErr)
		}
	}
}

type savedHostUDPPorts struct {
	V4 int `json:"v4,omitempty"`
	V6 int `json:"v6,omitempty"`
}

func loadPreferredHostUDPPorts(stateDir string) (int, int) {
	if strings.TrimSpace(stateDir) == "" {
		return 0, 0
	}
	raw, err := os.ReadFile(filepath.Join(stateDir, lastUDPPortsFileName))
	if err != nil {
		return 0, 0
	}
	var saved savedHostUDPPorts
	if err := json.Unmarshal(raw, &saved); err != nil {
		return 0, 0
	}
	v4, v6 := saved.V4, saved.V6
	if v4 < 1024 || v4 > 65535 {
		v4 = 0
	}
	if v6 < 1024 || v6 > 65535 {
		v6 = 0
	}
	return v4, v6
}

func savePreferredHostUDPPorts(stateDir string, v4Port, v6Port int) {
	if strings.TrimSpace(stateDir) == "" || (v4Port <= 0 && v6Port <= 0) {
		return
	}
	blob, err := json.Marshal(savedHostUDPPorts{V4: v4Port, V6: v6Port})
	if err != nil {
		return
	}
	dst := filepath.Join(stateDir, lastUDPPortsFileName)
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, blob, 0o600); err != nil {
		return
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
	}
}

func formatBoundAddrDesc(bound string, port int, fallbackHost string) string {
	host := strings.TrimSpace(bound)
	if host == "" {
		host = fallbackHost
	}
	return formatHostPort(host, port)
}

func (h *HostService) evaluateTransportHealth(ctx context.Context) {
	if h == nil || ctx == nil || ctx.Err() != nil || h.isClosed() || h.isUpdating() || h.pairing.HasActiveSession() {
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
		if !tracked || h.hasActiveConnsForFamily(fam) {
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
	v4AckedRecently := false
	if hasV4 && len(srv4) > 0 {
		h.healthMu.Lock()
		if fh4 := h.famHealth["v4"]; fh4 != nil && !fh4.lastAckAt.IsZero() && now.Sub(fh4.lastAckAt) < ackTimeout {
			v4AckedRecently = true
		}
		h.healthMu.Unlock()
	}
	checkHeartbeatTimeout := func(fam string, hasSlot bool, targetCount int) {
		if !hasSlot || targetCount == 0 || reboundFam[fam] || h.hasActiveConnsForFamily(fam) {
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
		neverAcked := fh.lastAckAt.IsZero()
		alreadyLoggedUnacked := fh.unackedLogOnce
		skipV6Churn := fam == "v6" && neverAcked && v4AckedRecently
		if skipV6Churn && sends >= 3 && now.Sub(ref) >= ackTimeout && !alreadyLoggedUnacked {
			fh.unackedLogOnce = true
		}
		h.healthMu.Unlock()

		if sends < 3 || now.Sub(ref) < ackTimeout {
			return
		}
		if skipV6Churn {
			if !alreadyLoggedUnacked {
				log.Printf("[host] ⚠️ UDP v6 暂未收到中转站回执，但 IPv4 注册通道正常；保留当前 IPv6 端口 :%d 以保持直连打洞稳定性",
					h.LocalPort6())
			}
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

		if h.hasConfiguredRelayEntries() {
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
	h.syncOverlaySlots()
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
		if h.hostTerminalHub != nil {
			h.hostTerminalHub.Close()
		}
		if h.fwdLoop != nil {
			unregisterProcessHostLoopCoordinator(h.fwdLoop)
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
				log.Printf("[host] 已清理 UPnP UDP 映射 :%d", u.ExternalPort())
			}
		}
		h.ephemMu.Lock()
		closers := make([]func(), 0, len(h.ephemClosers))
		for k, fn := range h.ephemClosers {
			if fn != nil {
				closers = append(closers, fn)
			}
			delete(h.ephemClosers, k)
		}
		h.ephemMu.Unlock()
		for _, fn := range closers {
			fn()
		}
		if !h.isUpdating() {
			h.activeConnsMu.Lock()
			activeConns := make([]*quic.Conn, 0, len(h.activeConns))
			for c := range h.activeConns {
				if c != nil {
					activeConns = append(activeConns, c)
				}
			}
			h.activeConnsMu.Unlock()
			if len(activeConns) > 0 {
				for _, c := range activeConns {
					_ = c.CloseWithError(0, "host closed")
				}
				// Allow quic-go a brief window to transmit CONNECTION_CLOSE so idle standby peers
				// detect offline immediately (e.g. mobile screen-off) instead of waiting 12s idle timeout.
				time.Sleep(40 * time.Millisecond)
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
		h.closeOverlaySlots()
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

	onControlMuxWithSlot := func(replySlot *familyTransportSlot, raw []byte, udpRemote *net.UDPAddr, fam string, relaySlot uint32) {
		if h.isUpdating() {
			return
		}
		isLegacyCtrl := isControlPacket(raw)
		isCandEnc := !isLegacyCtrl && isCandidateEncryptedPunchPacket(raw)
		if (!h.isServerAddr(udpRemote) && h.limiter.IsBlocked(udpRemote)) || (!isLegacyCtrl && !isCandEnc) {
			return
		}
		var pkt ControlPacket
		isEncPunch := false
		if isCandEnc {
			if h.ignorePunch {
				return
			}
			strictNow := h.isStrictAllowlistActive()
			pairingOpen := h.pairing.HasActiveSession()
			var ok bool
			var encPurpose, encSecret string
			if p, _, decOK := decodePunchPacketCompat(raw, h.cfg.Room, "", "ldq-punch", h.cfg.Token); decOK {
				peerTrusted := h.trusted.IsAllowed(p.CertFP)
				if !strictNow || peerTrusted {
					pkt = p
					encPurpose = "ldq-punch"
					encSecret = h.cfg.Token
					ok = true
				}
			}
			if !ok && pairingOpen {
				if active, lanKeyHex, altLanKeyHex, qr, _ := h.pairing.ActiveLanPairKeys(); active {
					for _, sec := range []string{qr, lanKeyHex, altLanKeyHex} {
						if sec == "" {
							continue
						}
						if p, _, decOK := decodePunchPacketCompat(raw, h.cfg.Room, "", "ldq-pair-punch", sec); decOK {
							pkt = p
							encPurpose = "ldq-pair-punch"
							encSecret = sec
							ok = true
							break
						}
					}
				}
			}
			if !ok || pkt.Type != MsgPunchPing {
				return
			}
			if h.replay.ValidateFreshness(pkt.Timestamp, pkt.Nonce) != nil {
				return
			}
			replayScope := "punch:" + ipKeyFromAddr(udpRemote)
			if pkt.AggressivePunch && pkt.PunchID != "" {
				if pid := sanitizePunchID(pkt.PunchID); pid != "" {
					replayScope = "apunch:" + ipKeyFromAddr(udpRemote) + ":" + pid
				}
			}
			if h.replay.CheckAndRecord(replayScope, pkt.Timestamp, pkt.Nonce) != nil {
				return
			}
			isEncPunch = true
			h.markPeerEncV2(pkt.CertFP, true)
			peerTrusted := h.trusted.IsAllowed(pkt.CertFP)
			if (!strictNow || peerTrusted) && encPurpose == "ldq-punch" {
				h.recordAuthSuccess(udpRemote, pkt.CertFP)
			}
			pong := ControlPacket{
				Type:            MsgPunchPong,
				Room:            h.cfg.Room,
				Role:            "host",
				Mode:            pkt.Mode,
				ProbeRoute:      pkt.ProbeRoute,
				CertFP:          h.identity.Fingerprint,
				HostOS:          h.effectiveHostOS(),
				Seq:             pkt.Seq,
				SentNs:          pkt.SentNs,
				AggressivePunch: pkt.AggressivePunch,
				PunchID:         pkt.PunchID,
			}
			if rawPong, eErr := encodePunchPacketCompat(pong, encPurpose, encSecret, true); eErr == nil {
				if replySlot != nil {
					_ = replySlot.writeRaw(rawPong, udpRemote)
				} else if dsCur := h.currentTransport(); dsCur != nil {
					_ = dsCur.writeRaw(rawPong, udpRemote)
				}
			}
			if pkt.Seq <= 2 {
				log.Printf("[host] 通过 AEAD 加密验签，已直连回包控制端 (真实来源=%s fp=%s)",
					udpRemote, ShortFingerprint(pkt.CertFP))
			}
			return
		}
		pkt, decErr := decodeControlPacket(raw)
		if decErr != nil {
			return
		}
		if pkt.Type != MsgLanPairDiscover && pkt.Room != h.cfg.Room {
			return
		}
		_ = isEncPunch

		switch pkt.Type {
		case MsgRegistered, MsgPeerInfo, MsgPairPeerInfo, MsgPunchCoord:
			_, ok := h.verifyServerPacket(udpRemote, &pkt)
			if !ok {
				return
			}
			if h.replay.CheckAndRecord("srv:"+udpRemote.String(), pkt.Timestamp, pkt.Nonce) != nil {
				return
			}
			if pkt.Type == MsgPunchCoord {
				peerAllowed := !h.isStrictAllowlistActive() || h.trusted.IsAllowed(pkt.CertFP)
				pairingOpen := h.pairing.HasActiveSession()
				if !peerAllowed && !pairingOpen {
					return
				}
				coordSecret, _, coordOK := h.verifyPunchCoordForPeer(&pkt, pkt.CertFP)
				if !coordOK {
					h.recordAuthFailure(udpRemote, pkt.CertFP)
					return
				}
				var fb *net.UDPAddr
				if pkt.Observed != "" {
					if ua, uErr := net.ResolveUDPAddr("udp", pkt.Observed); uErr == nil {
						fb = normalizeUDPAddr(ua)
					}
				}
				if pkt.PunchPlan != nil {
					planCopy := *pkt.PunchPlan
					go h.handleAggressivePunchPlan(&planCopy, pkt.CertFP, fb, coordSecret, pkt.LocalAddrs...)
				} else if len(pkt.LocalAddrs) > 0 {
					h.recordClientPublicAddrs(pkt.CertFP, pkt.LocalAddrs...)
				}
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
				if fam != "v6" && pkt.Observed != "" {
					if ua, uErr := net.ResolveUDPAddr("udp4", pkt.Observed); uErr == nil {
						if nu := normalizeUDPAddr(ua); nu != nil {
							if k := normUDPAddrKey(udpRemote); k != "" {
								h.hostNatMu.Lock()
								if h.hostNatObsByTarget == nil {
									h.hostNatObsByTarget = make(map[string]*net.UDPAddr)
								}
								h.hostNatObsByTarget[k] = nu
								h.hostNatMu.Unlock()
								if h.hostNatObsCh != nil {
									select {
									case h.hostNatObsCh <- struct{}{}:
									default:
									}
								}
							}
						}
					}
				}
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
				normPeer := NormalizeFingerprint(pkt.PeerFP)
				sig := fmt.Sprintf("%s|%s|%d|%v", pkt.PeerPublic, pkt.Mode, len(pkt.Candidates), pkt.Type == MsgPairPeerInfo)
				logKey := normPeer + "|" + fam
				h.healthMu.Lock()
				if h.lastJoinLogs == nil {
					h.lastJoinLogs = make(map[string]joinLogRecord)
				}
				prevJoinLog := h.lastJoinLogs[logKey]
				shouldLogJoin := sig != prevJoinLog.sig || time.Since(prevJoinLog.at) >= 60*time.Second
				if shouldLogJoin {
					h.lastJoinLogs[logKey] = joinLogRecord{sig: sig, at: time.Now()}
				}
				h.healthMu.Unlock()
				if shouldLogJoin {
					log.Printf("[host] 收到控制端信令加入: peer=%s fp=%s mode=%s cands=%d pair=%v",
						pkt.PeerPublic, ShortFingerprint(pkt.PeerFP), pkt.Mode, len(pkt.Candidates), pkt.Type == MsgPairPeerInfo)
				}
				var rawPeerPubs []string
				for _, c := range pkt.Candidates {
					if !isRelayRoute(c.Kind) && c.Addr != "" {
						rawPeerPubs = append(rawPeerPubs, c.Addr)
					}
				}
				rawPeerPubs = append(rawPeerPubs, pkt.LocalAddrs...)
				if pkt.PeerPublic != "" {
					rawPeerPubs = append(rawPeerPubs, pkt.PeerPublic)
				}
				skipPunchForHealthyDirect := pkt.Type != MsgPairPeerInfo && h.hasHealthyDirectConnForPeerTargets(normPeer, rawPeerPubs...)
				if !h.ignorePunch && pkt.Mode != ModeRelay && !skipPunchForHealthyDirect {
					if peerAllowed {
						go h.sendHostNATCoordReply(pkt.PeerFP, "", h.cfg.Token)
					} else if pairingOpen {
						if active, lanKeyHex, _, qr, _ := h.pairing.ActiveLanPairKeys(); active {
							coordSecret := qr
							if pkt.Type == MsgPairPeerInfo && lanKeyHex != "" {
								coordSecret = lanKeyHex
								h.setPairPunchSecret(pkt.PeerFP, lanKeyHex)
							} else if prevSec := h.getPairPunchSecret(pkt.PeerFP); prevSec != "" {
								coordSecret = prevSec
							}
							if coordSecret != "" {
								go h.sendHostNATCoordReply(pkt.PeerFP, "", coordSecret)
							}
						}
					}
				}
				if !h.ignorePunch && pkt.Mode != ModeRelay {
					h.recordClientPublicAddrs(pkt.PeerFP, rawPeerPubs...)
					if skipPunchForHealthyDirect {
						return
					}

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
					for _, r := range rawPeerPubs {
						addTarget(r)
					}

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
							} else if prevSec := h.getPairPunchSecret(pkt.PeerFP); prevSec != "" {
								punchSecret = prevSec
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

		case MsgNatProbeResp:
			srcKey := normUDPAddrKey(udpRemote)
			srcSecret, knownSrv := h.secretForServerAddr(udpRemote)
			if !knownSrv {
				h.hostNatMu.Lock()
				sec, ok := h.hostNatSecrets[srcKey]
				h.hostNatMu.Unlock()
				if !ok {
					return
				}
				srcSecret = sec
			}
			if srcSecret != "" && !VerifyControlHMAC(&pkt, "ldq-server", srcSecret) {
				return
			}
			if h.replay.CheckAndRecord("natp:"+udpRemote.String(), pkt.Timestamp, pkt.Nonce) != nil {
				return
			}
			var followUpTargets []*net.UDPAddr
			h.hostNatMu.Lock()
			if h.hostNatObsByTarget == nil {
				h.hostNatObsByTarget = make(map[string]*net.UDPAddr)
			}
			if h.hostNatSecrets == nil {
				h.hostNatSecrets = make(map[string]string)
			}
			if h.hostNatProbeSeen == nil {
				h.hostNatProbeSeen = make(map[string]bool)
			}
			if fam != "v6" && pkt.Observed != "" {
				if ua, uErr := net.ResolveUDPAddr("udp4", pkt.Observed); uErr == nil {
					if nu := normalizeUDPAddr(ua); nu != nil {
						h.hostNatObsByTarget[srcKey] = nu
						if h.hostNatObsCh != nil {
							select {
							case h.hostNatObsCh <- struct{}{}:
							default:
							}
						}
					}
				}
			}
			for _, spec := range pkt.ServerAddrs {
				if pa := resolveNATProbeAddrSpec(spec, udpRemote); pa != nil {
					pk := normUDPAddrKey(pa)
					if pk != "" && !h.hostNatProbeSeen[pk] {
						h.hostNatProbeSeen[pk] = true
						h.hostNatSecrets[pk] = srcSecret
						h.hostNatProbeTargets = append(h.hostNatProbeTargets, pa)
						followUpTargets = append(followUpTargets, pa)
					}
				}
			}
			h.hostNatMu.Unlock()
			if len(followUpTargets) > 0 {
				if dsCur := h.currentTransport(); dsCur != nil && dsCur.hasV4() {
					for _, ft := range followUpTargets {
						h.hostNatMu.Lock()
						h.hostNatProbeSeqGen++
						pSeq := h.hostNatProbeSeqGen
						h.hostNatMu.Unlock()
						probe := ControlPacket{
							Type:   MsgNatProbe,
							Room:   h.cfg.Room,
							Role:   "host",
							CertFP: h.identity.Fingerprint,
							Seq:    pSeq,
							SentNs: time.Now().UnixNano(),
						}
						if srcSecret != "" {
							SignControlPacket(&probe, "ldq-server", srcSecret)
						} else {
							probe.Timestamp = time.Now().UnixMilli()
							probe.Nonce = NewNonceHex()
						}
						_ = dsCur.writeControl(probe, ft)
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
			replayScope := "punch:" + ipKeyFromAddr(udpRemote)
			if isRelayedProbe {
				if normClientFP := NormalizeFingerprint(pkt.CertFP); normClientFP != "" {
					replayScope = "punch:fp:" + normClientFP
				}
			} else if pkt.AggressivePunch && pkt.PunchID != "" {
				if pid := sanitizePunchID(pkt.PunchID); pid != "" {
					replayScope = "apunch:" + ipKeyFromAddr(udpRemote) + ":" + pid
				}
			}
			if h.replay.CheckAndRecord(replayScope, pkt.Timestamp, pkt.Nonce) != nil {
				return
			}
			if (!strictNow || peerTrusted) && pongPurpose == "ldq-punch" {
				h.recordAuthSuccess(udpRemote, pkt.CertFP)
			}
			if !h.ignorePunch && (pkt.AggressivePunch || pkt.PunchPlan != nil) && pkt.PeerSig != "" && pkt.PunchPlan != nil {
				coordSec := pongSecret
				if pongPurpose == "ldq-punch" {
					coordSec = h.cfg.Token
				}
				if coordSec != "" && VerifyPunchCoordPacket(&pkt, coordSec) {
					if !peerTrusted {
						h.setPairPunchSecret(pkt.CertFP, coordSec)
					}
					planCopy := *pkt.PunchPlan
					var fb *net.UDPAddr
					if !isRelayedProbe {
						fb = udpRemote
					}
					go h.handleAggressivePunchPlan(&planCopy, pkt.CertFP, fb, coordSec, pkt.LocalAddrs...)
				}
			}
			pong := ControlPacket{
				Type:       MsgPunchPong,
				Room:       h.cfg.Room,
				Role:       "host",
				Mode:       pkt.Mode,
				ProbeRoute: pkt.ProbeRoute,
				CertFP:     h.identity.Fingerprint,
				HostOS:     h.effectiveHostOS(),
				Seq:        pkt.Seq,
				SentNs:     pkt.SentNs,
			}
			SignControlPacket(&pong, pongPurpose, pongSecret)
			if replySlot != nil && !isRelayedProbe {
				_ = replySlot.writeControl(pong, udpRemote)
			} else if dsCur := h.currentTransport(); dsCur != nil {
				if isRelayedProbe && relaySlot > 0 {
					_ = dsCur.writeControlToAddr(pong, &relayMuxAddr{server: udpRemote, slotID: relaySlot})
				} else {
					_ = dsCur.writeControl(pong, udpRemote)
				}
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

		case MsgSessionKick:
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
			h.handleSessionKickPacket(pkt, udpRemote, fam, !isSrv)
		}
	}

	onControlMux := func(raw []byte, udpRemote *net.UDPAddr, fam string, relaySlot uint32) {
		onControlMuxWithSlot(nil, raw, udpRemote, fam, relaySlot)
	}

	onControl := func(raw []byte, udpRemote *net.UDPAddr, fam string) {
		onControlMux(raw, udpRemote, fam, 0)
	}

	h.dsMu.Lock()
	h.runCtx = runCtx
	h.runTLSCfg = tlsCfg
	h.runQCfg = qCfg
	h.runOnControl = onControl
	h.runOnControlMux = onControlMux
	h.runOnControlMuxSlot = onControlMuxWithSlot
	h.runOnConn = onConn
	s4 := h.slot4
	s6 := h.slot6
	h.dsMu.Unlock()

	startedSlots := 0
	if s4 != nil {
		if err := s4.startWithMux(runCtx, tlsCfg, qCfg, onControlMux, onConn); err != nil {
			s4.close()
			return err
		}
		startedSlots++
	}
	if s6 != nil {
		if err := s6.startWithMux(runCtx, tlsCfg, qCfg, onControlMux, onConn); err != nil {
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
		h.closeOverlaySlots()
	}()

	h.startLanPairListener(runCtx)
	h.syncOverlaySlots()
	if h.cfg.WallpaperProvider == nil {
		go func() {
			_ = h.cachedWallpaperSnapshotNonBlocking()
		}()
	}

	sendRegister := func() {
		h.sendRegisterNow(true)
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
		var reconfirmTimer *time.Timer
		var reconfirmC <-chan time.Time
		defer func() {
			if reconfirmTimer != nil {
				reconfirmTimer.Stop()
			}
		}()
		scheduleReconfirm := func() {
			const delay = 350 * time.Millisecond
			if reconfirmTimer == nil {
				reconfirmTimer = time.NewTimer(delay)
			} else {
				if !reconfirmTimer.Stop() {
					select {
					case <-reconfirmTimer.C:
					default:
					}
				}
				reconfirmTimer.Reset(delay)
			}
			reconfirmC = reconfirmTimer.C
		}
		for {
			select {
			case <-runCtx.Done():
				return
			case <-h.closeCh:
				return
			case nextInt := <-h.regResetCh:
				if nextInt > 0 {
					regTicker.Reset(nextInt)
				}
			case <-h.pairNotifyCh:
				if active, pairKey, _, _, _, remSec := h.pairing.ActiveCredentials(); active && pairKey != "" {
					h.sendPairRegisterPacket(pairKey, remSec)
				}
			case <-h.regNotifyCh:
				sendRegister()
				scheduleReconfirm()
			case <-reconfirmC:
				reconfirmC = nil
				sendRegister()
			case <-regTicker.C:
				if h.hasConfiguredRelayEntries() && !h.hasServerTargets() {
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
	if h == nil || h.trusted == nil {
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

	var lanConn6 *net.UDPConn
	if bindIP.Equal(net.IPv4zero) && boundPort > 0 {
		if c6, err6 := listenUDP6Strict(&net.UDPAddr{IP: net.IPv6unspecified, Port: boundPort}); err6 == nil && c6 != nil {
			lanConn6 = c6
		}
	}

	go func() {
		<-ctx.Done()
		h.lanPairPortMu.Lock()
		if h.lanPairConn == lanConn {
			h.lanPairConn = nil
		}
		h.lanPairPortMu.Unlock()
		_ = lanConn.Close()
		if lanConn6 != nil {
			_ = lanConn6.Close()
		}
	}()
	go h.serveLanDiscoveryConn(ctx, lanConn, "v4")
	if lanConn6 != nil {
		go h.serveLanDiscoveryConn(ctx, lanConn6, "v6")
	}
}

func (h *HostService) serveLanDiscoveryConn(ctx context.Context, lanConn *net.UDPConn, fam string) {
	if h == nil || lanConn == nil {
		return
	}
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
		case MsgSessionKick:
			h.handleSessionKickPacket(pkt, normRemote, fam, true)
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
				LocalAddrs: h.prioritizeLocalAddrsForPeer(normRemote),
			}
			SignControlPacket(&offer, "ldq-lan-offer", offerSignKey)
			if raw, e := encodeControlPacket(offer); e == nil {
				_, _ = lanConn.WriteToUDP(raw, normRemote)
			}
		}
	}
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
	peerRevokedOnly := strictNow && !peerTrusted && h.trusted.IsRevoked(pkt.CertFP)
	if strictNow && !peerTrusted && !peerRevokedOnly {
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

	if peerRevokedOnly {
		offer := ControlPacket{
			Type:           MsgLanHostOffer,
			Room:           h.cfg.Room,
			Role:           "host",
			CertFP:         h.identity.Fingerprint,
			CtrlStatusBlob: h.sealedControlStatusBlob(),
			Seq:            pkt.Seq,
			SentNs:         pkt.SentNs,
			Online:         false,
		}
		SignControlPacket(&offer, "ldq-lan-offer", h.cfg.Token)
		if raw, e := encodeControlPacket(offer); e == nil {
			_, _ = lanConn.WriteToUDP(raw, normRemote)
		}
		return
	}

	wp := h.cachedWallpaperSnapshotNonBlocking()
	offer := ControlPacket{
		Type:           MsgLanHostOffer,
		Room:           h.cfg.Room,
		Role:           "host",
		CertFP:         h.identity.Fingerprint,
		HostName:       h.hostName,
		WallpaperHash:  wp.Hash,
		HostOS:         h.effectiveHostOS(),
		CtrlStatusBlob: h.sealedControlStatusBlob(),
		LocalAddrs:     h.prioritizeLocalAddrsForPeer(normRemote),
		Seq:            pkt.Seq,
		SentNs:         pkt.SentNs,
		Online:         true,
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
			_ = h.writeControlForTarget(ping, dst)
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

func (h *HostService) allowsLoopbackAggressiveTarget(fallback *net.UDPAddr) bool {
	if fallback != nil && fallback.IP != nil && fallback.IP.IsLoopback() {
		return true
	}
	h.srvMu.RLock()
	defer h.srvMu.RUnlock()
	for _, a := range h.srvAddrs4 {
		if a != nil && a.IP != nil && a.IP.IsLoopback() {
			return true
		}
	}
	return false
}

func (h *HostService) collectHostAggressiveCandidates() []CandidateEndpoint {
	var cands []CandidateEndpoint
	seen := make(map[string]bool)
	add := func(kind, raw string) {
		if raw == "" || kind == "" {
			return
		}
		ua, err := net.ResolveUDPAddr("udp", raw)
		if err != nil {
			return
		}
		ua = normalizeUDPAddr(ua)
		if ua == nil || ua.Port <= 0 {
			return
		}
		k := kind + "|" + ua.String()
		if !seen[k] {
			seen[k] = true
			cands = append(cands, CandidateEndpoint{Kind: kind, Addr: ua.String()})
		}
	}

	h.healthMu.Lock()
	pubV4 := h.lastObservedPub["v4"]
	pubV6 := h.lastObservedPub["v6"]
	h.healthMu.Unlock()
	add(RouteP2PV4, pubV4)
	add(RouteP2PV6, pubV6)

	h.upnpMu.Lock()
	u := h.upnp
	h.upnpMu.Unlock()
	if ext := u.ExternalAddr(); ext != "" {
		add(RouteP2PV4, ext)
	}

	for _, raw := range h.collectAdvertiseLocalAddrs() {
		ua, err := net.ResolveUDPAddr("udp", raw)
		if err != nil {
			continue
		}
		ua = normalizeUDPAddr(ua)
		if ua == nil || ua.Port <= 0 {
			continue
		}
		if addrFamily(ua) == "v6" {
			if isGlobalUnicastIPv6(ua.IP) || ua.IP.IsLoopback() {
				add(RouteP2PV6, ua.String())
			} else if isUniqueLocalIPv6(ua.IP) && !isFakeIPRange(ua.IP) {
				add(RouteOverlayV6, ua.String())
			}
		} else if kind := classifyDirectCandidateKind("", ua); isOverlayRoute(kind) || isCGNATRFC6598(ua.IP) {
			add(RouteOverlayV4, ua.String())
		} else if isPublicRoutableIPv4(ua.IP) {
			add(RouteP2PV4, ua.String())
		} else if isLocalLANOrPrivateIPv4(ua.IP) {
			add(RouteLanV4, ua.String())
		}
	}
	return cands
}

func hostOverlaySlotKey(oi OverlayInterface) string {
	return fmt.Sprintf("%s|%s|%v|%v|%d", oi.Name, oi.Tag, oi.IPv4s, oi.IPv6s, oi.AndroidNetHandle)
}

func overlaySlotAdvertiseAddrs(entry *hostOverlaySlot, fam string) []string {
	if entry == nil {
		return nil
	}
	var out []string
	seen := make(map[string]struct{}, 4)
	addAddr := func(host string, port int) {
		if host == "" || port <= 0 {
			return
		}
		hp := formatHostPort(host, port)
		if _, ok := seen[hp]; !ok {
			seen[hp] = struct{}{}
			out = append(out, hp)
		}
	}
	if (fam == "" || fam == "v4") && entry.s4 != nil {
		if p4 := entry.s4.port(); p4 > 0 {
			for _, p := range entry.iface.IPv4s {
				if a := p.Addr().Unmap(); a.IsValid() && a.Is4() {
					addAddr(a.String(), p4)
				}
			}
			if entry.s4.bound != "" {
				addAddr(entry.s4.bound, p4)
			}
		}
	}
	if (fam == "" || fam == "v6") && entry.s6 != nil {
		if p6 := entry.s6.port(); p6 > 0 {
			for _, p := range entry.iface.IPv6s {
				if a := p.Addr().Unmap(); a.IsValid() && a.Is6() {
					addAddr(a.String(), p6)
				}
			}
			if entry.s6.bound != "" {
				addAddr(entry.s6.bound, p6)
			}
		}
	}
	return out
}

func closeHostOverlaySlot(s *hostOverlaySlot) {
	if s == nil {
		return
	}
	if s.s4 != nil {
		s.s4.close()
	}
	if s.s6 != nil {
		s.s6.close()
	}
}

func (h *HostService) closeOverlaySlots() {
	if h == nil {
		return
	}
	h.overlayMu.Lock()
	slots := make([]*hostOverlaySlot, 0, len(h.overlaySlots))
	for k, s := range h.overlaySlots {
		slots = append(slots, s)
		delete(h.overlaySlots, k)
	}
	h.lastOverlaySig = ""
	h.overlayMu.Unlock()
	for _, s := range slots {
		closeHostOverlaySlot(s)
	}
}

func (h *HostService) syncOverlaySlots() {
	if h == nil || h.isClosed() {
		return
	}
	if h.cfg.DisableOverlayDiscovery || !IsOverlayDiscoveryEnabled() ||
		(isLoopbackBindIP(h.cfg.BindIP) && !hasOverlaySnapshotTestHook()) {
		h.closeOverlaySlots()
		return
	}

	h.dsMu.RLock()
	runCtx := h.runCtx
	tlsCfg := h.runTLSCfg
	qCfg := h.runQCfg
	onConn := h.runOnConn
	onMuxSlot := h.runOnControlMuxSlot
	h.dsMu.RUnlock()
	if runCtx == nil || runCtx.Err() != nil || tlsCfg == nil || qCfg == nil || onMuxSlot == nil {
		return
	}

	snap := GetOverlaySnapshot()
	desiredMap := make(map[string]OverlayInterface, len(snap.Interfaces))
	desiredOrder := make([]string, 0, len(snap.Interfaces))
	for _, oi := range snap.Interfaces {
		k := hostOverlaySlotKey(oi)
		if _, ok := desiredMap[k]; !ok {
			desiredMap[k] = oi
			desiredOrder = append(desiredOrder, k)
			if len(desiredOrder) >= maxOverlayActiveInterfaces {
				break
			}
		}
	}

	h.overlayMu.Lock()
	if h.overlaySlots == nil {
		h.overlaySlots = make(map[string]*hostOverlaySlot)
	}
	var toClose []*hostOverlaySlot
	var toCreateKeys []string
	for k, cur := range h.overlaySlots {
		if _, keep := desiredMap[k]; !keep {
			toClose = append(toClose, cur)
			delete(h.overlaySlots, k)
		}
	}
	for _, k := range desiredOrder {
		if _, exists := h.overlaySlots[k]; !exists {
			toCreateKeys = append(toCreateKeys, k)
		}
	}
	h.overlayMu.Unlock()

	for _, s := range toClose {
		closeHostOverlaySlot(s)
	}

	var created []*hostOverlaySlot
	for _, k := range toCreateKeys {
		oi := desiredMap[k]
		dsOv := buildOverlayDualStackTransport(oi)
		if dsOv == nil {
			continue
		}
		entry := &hostOverlaySlot{key: k, iface: oi}
		if dsOv.conn4 != nil && dsOv.tr4 != nil && dsOv.mux4 != nil {
			s4 := &familyTransportSlot{
				fam:   "v4",
				conn:  dsOv.conn4,
				mux:   dsOv.mux4,
				tr:    dsOv.tr4,
				bound: dsOv.boundV4,
			}
			if err := s4.startWithMux(runCtx, tlsCfg, qCfg, func(raw []byte, remote *net.UDPAddr, fam string, relaySlot uint32) {
				onMuxSlot(s4, raw, remote, fam, relaySlot)
			}, onConn); err == nil {
				entry.s4 = s4
			} else {
				s4.close()
			}
		}
		if dsOv.conn6 != nil && dsOv.tr6 != nil && dsOv.mux6 != nil {
			s6 := &familyTransportSlot{
				fam:   "v6",
				conn:  dsOv.conn6,
				mux:   dsOv.mux6,
				tr:    dsOv.tr6,
				bound: dsOv.boundV6,
			}
			if err := s6.startWithMux(runCtx, tlsCfg, qCfg, func(raw []byte, remote *net.UDPAddr, fam string, relaySlot uint32) {
				onMuxSlot(s6, raw, remote, fam, relaySlot)
			}, onConn); err == nil {
				entry.s6 = s6
			} else {
				s6.close()
			}
		}
		if entry.s4 == nil && entry.s6 == nil {
			continue
		}
		created = append(created, entry)
	}

	var duplicates []*hostOverlaySlot
	h.overlayMu.Lock()
	for _, entry := range created {
		if prev, exists := h.overlaySlots[entry.key]; exists && prev != nil {
			duplicates = append(duplicates, entry)
			continue
		}
		h.overlaySlots[entry.key] = entry
	}
	sig := strings.Join(desiredOrder, ";")
	sigChanged := sig != h.lastOverlaySig
	h.lastOverlaySig = sig
	h.overlayMu.Unlock()

	for _, dup := range duplicates {
		closeHostOverlaySlot(dup)
	}
	if (len(created) > 0 || len(toClose) > 0) && sigChanged {
		select {
		case h.regNotifyCh <- struct{}{}:
		default:
		}
	}
}

func (h *HostService) collectOverlayLocalAddrs() []string {
	if h == nil || h.cfg.DisableOverlayDiscovery || !IsOverlayDiscoveryEnabled() {
		return nil
	}
	h.overlayMu.RLock()
	slots := make([]*hostOverlaySlot, 0, len(h.overlaySlots))
	for _, s := range h.overlaySlots {
		if s != nil {
			slots = append(slots, s)
		}
	}
	h.overlayMu.RUnlock()
	if len(slots) == 0 {
		return nil
	}
	sort.Slice(slots, func(i, j int) bool {
		return slots[i].key < slots[j].key
	})
	seen := make(map[string]struct{}, 8)
	var out []string
	for _, slot := range slots {
		for _, a := range overlaySlotAdvertiseAddrs(slot, "") {
			if _, ok := seen[a]; !ok {
				seen[a] = struct{}{}
				out = append(out, a)
			}
		}
	}
	return out
}

func (h *HostService) prioritizeLocalAddrsForPeer(peer *net.UDPAddr) []string {
	base := h.collectAdvertiseLocalAddrs()
	if h == nil || peer == nil || peer.IP == nil {
		return base
	}
	addr, ok := netIPToNetipAddr(peer.IP)
	if !ok || !addr.IsValid() {
		return base
	}
	fam := addrFamily(peer)
	h.overlayMu.RLock()
	var matched []*hostOverlaySlot
	for _, slot := range h.overlaySlots {
		if slot != nil && overlayEntryMatchScore(slot.iface, addr, fam) > 0 {
			matched = append(matched, slot)
		}
	}
	h.overlayMu.RUnlock()
	if len(matched) == 0 {
		return base
	}
	seen := make(map[string]struct{}, len(base)+4)
	out := make([]string, 0, len(base)+4)
	for _, slot := range matched {
		for _, a := range overlaySlotAdvertiseAddrs(slot, "") {
			if _, exists := seen[a]; !exists {
				seen[a] = struct{}{}
				out = append(out, a)
			}
		}
	}
	for _, a := range base {
		if _, exists := seen[a]; !exists {
			seen[a] = struct{}{}
			out = append(out, a)
		}
	}
	return out
}

func (h *HostService) writeControlForTarget(pkt ControlPacket, dst *net.UDPAddr) error {
	if h == nil || dst == nil || dst.IP == nil {
		return net.ErrClosed
	}
	if addr, ok := netIPToNetipAddr(dst.IP); ok && addr.IsValid() {
		fam := addrFamily(dst)
		var bestSlot *familyTransportSlot
		bestScore := 0
		h.overlayMu.RLock()
		for _, entry := range h.overlaySlots {
			if entry == nil {
				continue
			}
			var s *familyTransportSlot
			if fam == "v6" {
				s = entry.s6
			} else {
				s = entry.s4
			}
			if s == nil {
				continue
			}
			if sc := overlayEntryMatchScore(entry.iface, addr, fam); sc > bestScore {
				bestScore = sc
				bestSlot = s
			}
		}
		h.overlayMu.RUnlock()
		if bestSlot != nil {
			return bestSlot.writeControl(pkt, dst)
		}
	}
	if dsCur := h.currentTransport(); dsCur != nil {
		return dsCur.writeControl(pkt, dst)
	}
	return net.ErrClosed
}

func (h *HostService) probeHostServerNATPorts(ctx context.Context) {
	if h == nil || h.isClosed() {
		return
	}
	dsCur := h.currentTransport()
	if dsCur == nil || !dsCur.hasV4() {
		return
	}
	srv4, _ := h.getServerTargets()
	if len(srv4) == 0 {
		return
	}
	h.hostNatMu.Lock()
	targets := append([]*net.UDPAddr(nil), srv4...)
	targets = append(targets, h.hostNatProbeTargets...)
	if h.hostNatSecrets == nil {
		h.hostNatSecrets = make(map[string]string)
	}
	if h.hostNatProbeSeen == nil {
		h.hostNatProbeSeen = make(map[string]bool)
	}
	h.hostNatMu.Unlock()

	for _, sa := range targets {
		if sa == nil {
			continue
		}
		sec, known := h.secretForServerAddr(sa)
		h.hostNatMu.Lock()
		pk := normUDPAddrKey(sa)
		if !known {
			if s, ok := h.hostNatSecrets[pk]; ok {
				sec = s
			}
		} else {
			h.hostNatSecrets[pk] = sec
		}
		h.hostNatProbeSeen[pk] = true
		h.hostNatProbeSeqGen++
		seq := h.hostNatProbeSeqGen
		h.hostNatMu.Unlock()

		pkt := ControlPacket{
			Type:   MsgNatProbe,
			Room:   h.cfg.Room,
			Role:   "host",
			CertFP: h.identity.Fingerprint,
			Seq:    seq,
			SentNs: time.Now().UnixNano(),
		}
		if sec != "" {
			SignControlPacket(&pkt, "ldq-server", sec)
		} else {
			pkt.Timestamp = time.Now().UnixMilli()
			pkt.Nonce = NewNonceHex()
		}
		_ = dsCur.writeControl(pkt, sa)
	}

	timer := time.NewTimer(380 * time.Millisecond)
	defer timer.Stop()
	for {
		h.hostNatMu.Lock()
		enough := len(h.hostNatObsByTarget) >= 2
		h.hostNatMu.Unlock()
		if enough {
			return
		}
		select {
		case <-h.closeCh:
			return
		case <-ctx.Done():
			return
		case <-h.hostNatObsCh:
		case <-timer.C:
			return
		}
	}
}

func hostNatCacheTTL(kind string) time.Duration {
	// Predictable sequential NAT mappings and BasePort go stale rapidly under traffic or multi-tier NAT.
	if kind == NATEasySymInc || kind == NATEasySymDec {
		return 25 * time.Second
	}
	return 2 * time.Minute
}

func hostNatAsyncRefreshInterval(kind string) time.Duration {
	if kind == NATEasySymInc || kind == NATEasySymDec {
		return 20 * time.Second
	}
	return 90 * time.Second
}

func (h *HostService) isHostNatCacheFreshLocked() bool {
	if h.hostNatResult.Kind == "" || h.hostNatResult.Kind == NATUnknown || h.hostNatUpdatedAt.IsZero() {
		return false
	}
	ttl := hostNatCacheTTL(h.hostNatResult.Kind)
	if h.hostNatHasDynamicExtra && ttl > 25*time.Second {
		ttl = 25 * time.Second
	}
	return time.Since(h.hostNatUpdatedAt) < ttl
}

func (h *HostService) maybeRefreshStaleEasyHostNAT(clientFP, punchID string) {
	h.maybeRefreshStaleEasyHostNATWithSecret(clientFP, punchID, "")
}

func (h *HostService) maybeRefreshStaleEasyHostNATWithSecret(clientFP, punchID, coordSecret string) {
	if h == nil || h.isClosed() || h.isUpdating() || !h.hasServerTargets() {
		return
	}
	h.hostNatMu.Lock()
	isDynamic := h.hostNatResult.Kind == NATEasySymInc || h.hostNatResult.Kind == NATEasySymDec || h.hostNatHasDynamicExtra
	missingMultiEgress := len(h.hostStunEgress) < 2
	shouldRefresh := false
	if isDynamic {
		shouldRefresh = h.hostNatUpdatedAt.IsZero() || time.Since(h.hostNatUpdatedAt) >= 1200*time.Millisecond
	} else if missingMultiEgress {
		shouldRefresh = h.hostNatUpdatedAt.IsZero() || time.Since(h.hostNatUpdatedAt) >= 4*time.Second
	} else if h.hostNatResult.Kind == NATCone {
		// Aggressive punch only calls this after Phase 1 direct P2P failed; refresh a stale cone cache
		// so newly activated policy-routed or symmetric secondary egresses are discovered promptly.
		shouldRefresh = h.hostNatUpdatedAt.IsZero() || time.Since(h.hostNatUpdatedAt) >= 8*time.Second
	}
	if shouldRefresh {
		h.hostNatUpdatedAt = time.Time{}
	}
	h.hostNatMu.Unlock()
	if shouldRefresh {
		go h.sendHostNATCoordReply(clientFP, punchID, coordSecret)
	}
}

func (h *HostService) detectHostNAT(ctx context.Context) NATDetectionResult {
	if h == nil {
		return NATDetectionResult{Kind: NATUnknown}
	}
	if ctx == nil {
		ctx = context.Background()
	}

	h.hostNatMu.Lock()
	if h.isHostNatCacheFreshLocked() {
		cached := h.hostNatResult
		h.hostNatMu.Unlock()
		return cached
	}
	h.hostNatMu.Unlock()

	h.hostNatProbeMu.Lock()
	defer h.hostNatProbeMu.Unlock()

	h.hostNatMu.Lock()
	if h.isHostNatCacheFreshLocked() {
		cached := h.hostNatResult
		h.hostNatMu.Unlock()
		return cached
	}
	staleFallback := h.hostNatResult
	prevStunEgress := append([]string(nil), h.hostStunEgress...)
	prevExtraObs := append([]EgressNATObservation(nil), h.hostExtraEgressObs...)
	prevHasDynamicExtra := h.hostNatHasDynamicExtra
	prevSecondaryAt := h.hostStunSecondaryUpdatedAt
	prevSecondaryTargets := make(map[string]*net.UDPAddr, len(h.hostSecondarySTUNTargets))
	for ip, ft := range h.hostSecondarySTUNTargets {
		if ft != nil {
			prevSecondaryTargets[ip] = copyUDPAddr(ft)
		}
	}
	obsCount := len(h.hostNatObsByTarget)
	h.hostNatMu.Unlock()

	if ctx.Err() != nil {
		if staleFallback.Kind != "" && staleFallback.Kind != NATUnknown {
			return staleFallback
		}
		return NATDetectionResult{Kind: NATUnknown}
	}

	if obsCount < 2 && h.hasServerTargets() {
		h.probeHostServerNATPorts(ctx)
	}

	h.hostNatMu.Lock()
	sameSockObs := make([]*net.UDPAddr, 0, len(h.hostNatObsByTarget))
	for _, ua := range h.hostNatObsByTarget {
		if ua != nil {
			sameSockObs = append(sameSockObs, ua)
		}
	}
	h.hostNatMu.Unlock()

	srv4, _ := h.getServerTargets()
	var extraSrv *net.UDPAddr
	extraSec := ""
	if len(srv4) > 0 {
		extraSrv = srv4[0]
		extraSec, _ = h.secretForServerAddr(extraSrv)
	}
	stunSpecs := h.cfg.STUNProbeAddrs
	if stunSpecs == nil {
		stunSpecs = defaultSTUNProbeAddrs
	}
	hostFP := ""
	if h.identity != nil {
		hostFP = h.identity.Fingerprint
	}
	dsCur := h.currentTransport()
	fallbackSTUNSpecs := stunSpecs
	if dsCur != nil && dsCur.hasV4() && len(stunSpecs) > 0 && len(sameSockObs) >= 2 && !hasLoopbackUDPAddr(sameSockObs) {
		// mux4 STUN probing + analyzePerEgressNAT immediately follows; skip duplicate 480ms STUN socket probe here.
		fallbackSTUNSpecs = nil
	}
	res := detectNATWithFallback(ctx, h.cfg.BindIP, sameSockObs, extraSrv, h.cfg.Room, hostFP, extraSec, fallbackSTUNSpecs)
	var stunEgress []string
	var extraEgress []EgressNATObservation
	hasDynamicExtra := false
	hasConfirmedSymExtra := false
	freshSecondaryTargets := make(map[string]*net.UDPAddr)
	if dsCur != nil && dsCur.hasV4() && len(stunSpecs) > 0 && !hasLoopbackUDPAddr(sameSockObs) {
		muxCtx, muxCancel := context.WithTimeout(ctx, 1250*time.Millisecond)
		muxObs, obsByIP, firstTargetByIP := probeSTUNTargetsViaMux(muxCtx, dsCur, h.cfg.BindIP, stunSpecs, nil, 680*time.Millisecond)
		if len(obsByIP) > 0 {
			extraEgress = analyzePerEgressNAT(muxCtx, h.cfg.BindIP, obsByIP, firstTargetByIP, res.PublicIP)
		}
		muxCancel()

		for ipStr, ft := range firstTargetByIP {
			if ipStr != "" && ipStr != res.PublicIP && ft != nil {
				freshSecondaryTargets[ipStr] = copyUDPAddr(ft)
			}
		}
		confirmedSymIP := make(map[string]bool)
		var rawObserved []*net.UDPAddr
		var rawAdvertise []*net.UDPAddr
		for _, ex := range extraEgress {
			if ex.PublicIP != "" && ex.PublicIP != res.PublicIP && ex.Kind != NATCone {
				hasDynamicExtra = true
				if ex.Confirmed && ex.Kind != "" && ex.Kind != NATUnknown {
					hasConfirmedSymExtra = true
					confirmedSymIP[ex.PublicIP] = true
				}
			}
			if ip := net.ParseIP(ex.PublicIP).To4(); ip != nil && ex.BasePort > 0 && ex.BasePort <= 65535 {
				ep := &net.UDPAddr{IP: ip, Port: ex.BasePort}
				rawObserved = append(rawObserved, ep)
				if ex.Kind == NATCone || confirmedSymIP[ex.PublicIP] {
					rawAdvertise = append(rawAdvertise, ep)
				}
			}
		}
		// Keep mux4's live listening port for Cone or unconfirmed single-hit secondary WANs so
		// Phase 1 direct P2P never replaces a live Cone port with a closed ephemeral probe port;
		// only skip mux4 mappings when >=2 same-socket probes proved that WAN is symmetric.
		for _, mo := range muxObs {
			if mo != nil {
				if v4 := mo.IP.To4(); v4 != nil && confirmedSymIP[v4.String()] {
					continue
				}
			}
			rawAdvertise = append(rawAdvertise, mo)
			rawObserved = append(rawObserved, mo)
		}
		res.ObservedAddrs = mergeObservedAddrStrings(res.ObservedAddrs, rawObserved)
		advMerged := mergeObservedAddrStrings(nil, rawAdvertise)
		advMerged = mergeObservedAddrStrings(advMerged, sameSockObs)
		stunEgress = collectDistinctPublicEndpointStrings(advMerged, 10)
	}
	if hasConfirmedSymExtra && (res.Kind == NATCone || res.Kind == NATUnknown) {
		// Primary egress to signaling servers looked Cone, but a secondary WAN egress is proven
		// symmetric / per-flow IP-hopping: advertise NATHardSym so clients immediately prioritize
		// host_pool instead of wasting rounds in Cone fallback.
		res.Kind = NATHardSym
		res.StepDir = 0
	}
	if res.Kind == "" {
		res.Kind = NATUnknown
	}
	if res.PublicIP == "" {
		h.healthMu.Lock()
		pubV4 := h.lastObservedPub["v4"]
		h.healthMu.Unlock()
		if pubV4 != "" {
			if ua, err := net.ResolveUDPAddr("udp4", pubV4); err == nil {
				res.PublicIP = ua.IP.String()
				res.BasePort = ua.Port
			}
		}
	}
	if res.Kind != NATUnknown {
		var secondaryIPs []string
		seenSecIP := make(map[string]bool)
		for _, ep := range stunEgress {
			if ua, err := net.ResolveUDPAddr("udp4", ep); err == nil && ua.IP != nil {
				ipStr := ua.IP.String()
				if ipStr != res.PublicIP && !seenSecIP[ipStr] {
					seenSecIP[ipStr] = true
					secondaryIPs = append(secondaryIPs, ipStr)
				}
			}
		}
		// Retain recently discovered secondary WAN endpoints across transient STUN jitter
		// while on the same primary public IP (cleared automatically on network switch).
		samePrimary := staleFallback.PublicIP != "" && res.PublicIP != "" && staleFallback.PublicIP == res.PublicIP
		secUpdatedAt := prevSecondaryAt
		if len(secondaryIPs) > 0 {
			secUpdatedAt = time.Now()
		}
		if len(prevStunEgress) > 0 && !prevSecondaryAt.IsZero() && time.Since(prevSecondaryAt) < 45*time.Second &&
			(samePrimary || staleFallback.PublicIP == "") {
			var kept []*net.UDPAddr
			for _, ep := range prevStunEgress {
				if ua, err := net.ResolveUDPAddr("udp4", ep); err == nil && ua.IP != nil {
					ipStr := ua.IP.String()
					if ipStr != res.PublicIP && !seenSecIP[ipStr] {
						seenSecIP[ipStr] = true
						kept = append(kept, ua)
						secondaryIPs = append(secondaryIPs, ipStr)
					}
				}
			}
			if len(kept) > 0 {
				res.ObservedAddrs = mergeObservedAddrStrings(res.ObservedAddrs, kept)
				stunEgress = collectDistinctPublicEndpointStrings(mergeObservedAddrStrings(stunEgress, kept), 10)
				if len(extraEgress) == 0 && len(prevExtraObs) > 0 {
					extraEgress = prevExtraObs
				}
				if prevHasDynamicExtra {
					hasDynamicExtra = true
				}
			}
		}
		if samePrimary && len(prevSecondaryTargets) > 0 && !prevSecondaryAt.IsZero() && time.Since(prevSecondaryAt) < 45*time.Second {
			for ipStr, ft := range prevSecondaryTargets {
				if ipStr != res.PublicIP && ft != nil {
					if _, exists := freshSecondaryTargets[ipStr]; !exists && len(freshSecondaryTargets) < 6 {
						freshSecondaryTargets[ipStr] = ft
					}
				}
			}
		}
		sort.Strings(secondaryIPs)
		ipSetSig := strings.Join(secondaryIPs, ",")
		sig := fmt.Sprintf("%s|%s|%d|%d|%s", res.Kind, res.PublicIP, res.BasePort, res.StepDir, ipSetSig)

		h.hostNatMu.Lock()
		prevIPSet := h.hostStunLastIPSet
		h.hostNatResult = res
		h.hostNatUpdatedAt = time.Now()
		h.hostStunEgress = stunEgress
		h.hostExtraEgressObs = extraEgress
		h.hostNatHasDynamicExtra = hasDynamicExtra
		h.hostStunSecondaryUpdatedAt = secUpdatedAt
		if len(freshSecondaryTargets) > 0 {
			h.hostSecondarySTUNTargets = freshSecondaryTargets
		} else if !samePrimary {
			h.hostSecondarySTUNTargets = nil
		}
		h.hostStunLastIPSet = ipSetSig
		shouldLog := sig != h.hostNatLastLog
		if shouldLog {
			h.hostNatLastLog = sig
		}
		h.hostNatMu.Unlock()
		if ipSetSig != "" && ipSetSig != prevIPSet {
			select {
			case h.regNotifyCh <- struct{}{}:
			default:
			}
		}
		if shouldLog {
			log.Printf("[host] 🔍 本机 NAT 类型已识别: kind=%s pub=%s basePort=%d step=%d obs=%v",
				res.Kind, res.PublicIP, res.BasePort, res.StepDir, res.ObservedAddrs)
		}
	}
	return res
}

func (h *HostService) maybeRefreshHostNATAsync(force bool) {
	if h == nil || h.isClosed() || h.isUpdating() || !h.hasServerTargets() {
		return
	}
	dsCur := h.currentTransport()
	if dsCur == nil || !dsCur.hasV4() {
		return
	}
	if !force {
		h.hostNatMu.Lock()
		fresh := h.hostNatResult.Kind != "" && h.hostNatResult.Kind != NATUnknown &&
			!h.hostNatUpdatedAt.IsZero() &&
			time.Since(h.hostNatUpdatedAt) < hostNatAsyncRefreshInterval(h.hostNatResult.Kind)
		h.hostNatMu.Unlock()
		if fresh {
			return
		}
	}
	if !h.hostNatRefreshing.CompareAndSwap(false, true) {
		return
	}
	h.dsMu.RLock()
	baseCtx := h.runCtx
	h.dsMu.RUnlock()
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	go func() {
		defer h.hostNatRefreshing.Store(false)
		natCtx, cancel := context.WithTimeout(baseCtx, 2400*time.Millisecond)
		defer cancel()
		_ = h.detectHostNAT(natCtx)
	}()
}

func (h *HostService) clearPairPunchSecrets() {
	if h == nil {
		return
	}
	h.pairPunchSecretsMu.Lock()
	h.pairPunchSecrets = nil
	h.pairPunchSecretsMu.Unlock()
}

func (h *HostService) setPairPunchSecret(clientFP, secret string) {
	if h == nil || secret == "" {
		return
	}
	norm := NormalizeFingerprint(clientFP)
	if norm == "" {
		return
	}
	h.pairPunchSecretsMu.Lock()
	if h.pairPunchSecrets == nil {
		h.pairPunchSecrets = make(map[string]string)
	}
	if len(h.pairPunchSecrets) >= 32 {
		for k := range h.pairPunchSecrets {
			delete(h.pairPunchSecrets, k)
			break
		}
	}
	h.pairPunchSecrets[norm] = secret
	h.pairPunchSecretsMu.Unlock()
}

func (h *HostService) getPairPunchSecret(clientFP string) string {
	if h == nil {
		return ""
	}
	norm := NormalizeFingerprint(clientFP)
	h.pairPunchSecretsMu.Lock()
	sec := h.pairPunchSecrets[norm]
	h.pairPunchSecretsMu.Unlock()
	return sec
}

func (h *HostService) verifyPunchCoordForPeer(pkt *ControlPacket, clientFP string) (coordSecret string, peerAllowed bool, ok bool) {
	if h == nil || pkt == nil {
		return "", false, false
	}
	normFP := NormalizeFingerprint(clientFP)
	trusted := !h.isStrictAllowlistActive() || h.trusted.IsAllowed(normFP)
	if trusted && VerifyPunchCoordPacket(pkt, h.cfg.Token) {
		return h.cfg.Token, true, true
	}
	if active, lanKeyHex, altLanKeyHex, qr, _ := h.pairing.ActiveLanPairKeys(); active {
		for _, cand := range []string{qr, lanKeyHex, altLanKeyHex} {
			if cand != "" && VerifyPunchCoordPacket(pkt, cand) {
				h.setPairPunchSecret(normFP, cand)
				return cand, false, true
			}
		}
	}
	return "", trusted, false
}

func (h *HostService) resolveAggressivePunchAuth(clientFP, explicitSecret string) (purpose, secret string, isPairing bool, ok bool) {
	if h == nil {
		return "", "", false, false
	}
	normFP := NormalizeFingerprint(clientFP)
	if !h.isStrictAllowlistActive() || h.trusted.IsAllowed(normFP) {
		return "ldq-punch", h.cfg.Token, false, h.cfg.Token != ""
	}
	if active, lanKeyHex, altLanKeyHex, qr, _ := h.pairing.ActiveLanPairKeys(); active {
		sec := explicitSecret
		if sec == "" {
			sec = h.getPairPunchSecret(normFP)
		}
		if sec != "" && (sec == qr || sec == lanKeyHex || sec == altLanKeyHex) {
			return "ldq-pair-punch", sec, true, true
		}
		if qr != "" {
			return "ldq-pair-punch", qr, true, true
		}
		if lanKeyHex != "" {
			return "ldq-pair-punch", lanKeyHex, true, true
		}
	}
	return "", "", false, false
}

func (h *HostService) sendHostNATCoordReply(clientFP, punchID, coordSecret string) {
	if h == nil || h.isClosed() || !h.hasServerTargets() {
		return
	}
	_, signSec, isPairing, ok := h.resolveAggressivePunchAuth(clientFP, coordSecret)
	if !ok || signSec == "" {
		return
	}
	pairKey := ""
	if isPairing {
		if active, lk, _, _, _, _ := h.pairing.ActiveCredentials(); active {
			pairKey = lk
		}
	}
	normFP := NormalizeFingerprint(clientFP)
	pid := sanitizePunchID(punchID)
	if pid == "" {
		now := time.Now()
		h.hostNatMu.Lock()
		if h.hostNatSent == nil {
			h.hostNatSent = make(map[string]time.Time)
		}
		for k, ts := range h.hostNatSent {
			if now.Sub(ts) > 10*time.Second {
				delete(h.hostNatSent, k)
			}
		}
		if prev, ok := h.hostNatSent[normFP]; ok && now.Sub(prev) < 1500*time.Millisecond {
			h.hostNatMu.Unlock()
			return
		}
		h.hostNatSent[normFP] = now
		h.hostNatMu.Unlock()
	}
	h.dsMu.RLock()
	baseCtx := h.runCtx
	h.dsMu.RUnlock()
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	natCtx, natCancel := context.WithTimeout(baseCtx, 1500*time.Millisecond)
	nat := h.detectHostNAT(natCtx)
	natCancel()
	if h.isClosed() || nat.Kind == "" || nat.Kind == NATUnknown {
		return
	}
	h.pushHostNATPacket(clientFP, pid, signSec, pairKey, nat)
}

func (h *HostService) pushHostNATPacket(clientFP, punchID, signSec, pairKey string, nat NATDetectionResult) {
	if h == nil || h.isClosed() || signSec == "" || nat.Kind == "" || nat.Kind == NATUnknown {
		return
	}
	pid := sanitizePunchID(punchID)
	if pid == "" {
		pid = NewNonceHex()[:16]
	}
	dsCur := h.currentTransport()
	if dsCur == nil {
		return
	}
	srv4, srv6 := h.getServerTargets()
	targets := srv4
	if !dsCur.hasV4() || len(targets) == 0 {
		targets = srv6
	}
	if len(targets) == 0 {
		return
	}

	basePkt := ControlPacket{
		Type:            MsgPunchCoord,
		Room:            h.cfg.Room,
		Role:            "host",
		Mode:            ModeP2P,
		CertFP:          h.identity.Fingerprint,
		PeerFP:          NormalizeFingerprint(clientFP),
		PairKey:         pairKey,
		AggressivePunch: true,
		PunchID:         pid,
		WireCaps:        currentWireCaps,
		LocalAddrs:      h.collectHostCoordLocalAddrs(nat),
		Candidates:      h.collectHostAggressiveCandidates(),
		PunchPlan: &AggressivePunchPlan{
			Action:    "host_nat",
			PunchID:   pid,
			ClientNat: nat.Kind,
			PublicIP:  nat.PublicIP,
			BasePort:  nat.BasePort,
			StepDir:   nat.StepDir,
		},
	}
	SignPunchCoordPacket(&basePkt, signSec)
	for _, sa := range targets {
		if sa == nil {
			continue
		}
		perPkt := basePkt
		perPkt.Sig = ""
		h.signServerPacketForAddr(&perPkt, sa)
		_ = dsCur.writeControl(perPkt, sa)
	}
}

func (h *HostService) handlePunchCoordStream(conn *quic.Conn, stream *quic.Stream, clientFP string) {
	defer stream.Close()
	_ = stream.SetDeadline(time.Now().Add(3 * time.Second))
	var req punchCoordStreamReq
	if err := readLenPrefixedJSON(stream, &req); err != nil {
		return
	}
	cands := h.collectHostAggressiveCandidates()
	var hostNatCopy *NATDetectionResult
	if req.Plan.Action == "discover" {
		natCtx, natCancel := context.WithTimeout(conn.Context(), 700*time.Millisecond)
		det := h.detectHostNAT(natCtx)
		natCancel()
		if det.Kind != "" {
			hostNatCopy = &det
		}
	} else {
		h.hostNatMu.Lock()
		if h.hostNatResult.Kind != "" {
			det := h.hostNatResult
			hostNatCopy = &det
		}
		h.hostNatMu.Unlock()
	}
	_ = writeLenPrefixedJSON(stream, punchCoordStreamResp{
		Ok:         true,
		Candidates: cands,
		HostNat:    hostNatCopy,
	})

	var fb *net.UDPAddr
	if conn != nil && !h.isServerAddr(conn.RemoteAddr()) {
		if ua, ok := conn.RemoteAddr().(*net.UDPAddr); ok {
			fb = normalizeUDPAddr(ua)
		}
	}
	planCopy := req.Plan
	go h.handleAggressivePunchPlan(&planCopy, clientFP, fb, h.cfg.Token, req.LocalAddrs...)
}

func (h *HostService) launchHostPunchBurstAggressive(targets []*net.UDPAddr, peerFP, punchID, purpose, secret string) {
	if purpose == "" {
		purpose = "ldq-punch"
	}
	if secret == "" {
		secret = h.cfg.Token
	}
	if h == nil || len(targets) == 0 || secret == "" || h.ignorePunch || h.isUpdating() || h.isClosed() {
		return
	}
	normPeer := NormalizeFingerprint(peerFP)
	var copied []*net.UDPAddr
	var parts []string
	seen := make(map[string]bool, len(targets))
	for _, t := range targets {
		norm := normalizeUDPAddr(t)
		if norm == nil || seen[norm.String()] {
			continue
		}
		seen[norm.String()] = true
		copied = append(copied, norm)
		parts = append(parts, norm.String())
	}
	if len(copied) == 0 {
		return
	}
	sort.Strings(parts)
	pid := sanitizePunchID(punchID)
	burstKey := "agg|" + normPeer + "|" + pid + "|" + strings.Join(parts, ",")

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
	if prev, ok := h.punchBursts[burstKey]; ok && now.Sub(prev) < 300*time.Millisecond {
		h.punchBurstsMu.Unlock()
		return
	}
	if len(h.punchBursts) >= 24 {
		h.punchBurstsMu.Unlock()
		return
	}
	h.punchBursts[burstKey] = now
	h.punchBurstsMu.Unlock()

	useEnc := h.peerSupportsEncV2(normPeer)
	sendRound := func(seq int) {
		dsCur := h.currentTransport()
		if dsCur == nil {
			return
		}
		sentNs := time.Now().UnixNano()
		for _, dst := range copied {
			ping := ControlPacket{
				Type:            MsgPunchPing,
				Room:            h.cfg.Room,
				Role:            "host",
				CertFP:          h.identity.Fingerprint,
				Seq:             seq,
				SentNs:          sentNs,
				AggressivePunch: true,
				PunchID:         pid,
			}
			if raw, eErr := encodePunchPacketCompat(ping, purpose, secret, useEnc); eErr == nil {
				_ = dsCur.writeRaw(raw, dst)
			}
		}
	}

	sendRound(1)
	go func() {
		for seq := 2; seq <= 16; seq++ {
			interval := 160 * time.Millisecond
			if seq <= 8 {
				interval = 50 * time.Millisecond
			}
			timer := time.NewTimer(interval)
			select {
			case <-h.closeCh:
				timer.Stop()
				return
			case <-timer.C:
			}
			if h.ignorePunch || h.isUpdating() || h.isClosed() {
				return
			}
			sendRound(seq)
		}
	}()
}

func (h *HostService) handleAggressivePunchPlan(plan *AggressivePunchPlan, clientFP string, fallbackRemote *net.UDPAddr, coordSecret string, extraLocalAddrs ...string) {
	if h == nil || plan == nil || h.ignorePunch || h.isUpdating() || h.isClosed() {
		return
	}
	normFP := NormalizeFingerprint(clientFP)
	if len(extraLocalAddrs) > 0 {
		h.recordClientPublicAddrs(normFP, extraLocalAddrs...)
	}
	if plan.Action == "discover" || plan.Action == "host_nat" {
		return
	}
	purpose, punchSecret, isPairing, ok := h.resolveAggressivePunchAuth(normFP, coordSecret)
	if !ok {
		return
	}

	pid := sanitizePunchID(plan.PunchID)
	dedupKey := fmt.Sprintf("%s|%s|%s|%d", normFP, pid, plan.Action, plan.Round)
	now := time.Now()
	h.aggPunchMu.Lock()
	if h.aggPunchSeen == nil {
		h.aggPunchSeen = make(map[string]time.Time)
	}
	for k, ts := range h.aggPunchSeen {
		if now.Sub(ts) > 12*time.Second {
			delete(h.aggPunchSeen, k)
		}
	}
	if prev, ok := h.aggPunchSeen[dedupKey]; ok && now.Sub(prev) < 4*time.Second {
		h.aggPunchMu.Unlock()
		return
	}
	if len(h.aggPunchSeen) >= 64 {
		h.aggPunchMu.Unlock()
		return
	}
	h.aggPunchSeen[dedupKey] = now
	h.aggPunchMu.Unlock()

	if plan.WireVer >= 2 {
		h.markPeerEncV2(normFP, true)
	}
	if plan.Action == "burst" {
		h.maybeRefreshStaleEasyHostNATWithSecret(normFP, pid, punchSecret)
		go h.sendHostNATCoordReply(normFP, pid, punchSecret)
	}

	allClientTargets := h.collectClientAggressiveTargets(normFP, plan, fallbackRemote, extraLocalAddrs)
	if len(allClientTargets) == 0 {
		return
	}
	targetIP := allClientTargets[0].IP.To4()

	if plan.Action == "reverse_easy" {
		var revTargets []*net.UDPAddr
		seenRev := make(map[string]bool)
		if plan.BasePort >= 1 && plan.BasePort <= 65535 {
			for _, ct := range allClientTargets {
				if ct == nil || ct.IP == nil {
					continue
				}
				ip4 := ct.IP.To4()
				if ip4 == nil {
					continue
				}
				ep := &net.UDPAddr{IP: ip4, Port: plan.BasePort}
				if !seenRev[ep.String()] {
					seenRev[ep.String()] = true
					revTargets = append(revTargets, ep)
				}
				if ct.Port > 0 && ct.Port != plan.BasePort {
					alt := &net.UDPAddr{IP: ip4, Port: ct.Port}
					if !seenRev[alt.String()] {
						seenRev[alt.String()] = true
						revTargets = append(revTargets, alt)
					}
				}
			}
		}
		if len(revTargets) > 0 {
			h.launchHostPunchBurstAggressive(revTargets, normFP, pid, purpose, punchSecret)
		}
		return
	}

	if plan.Action == "host_pool" {
		h.handleHostPoolPunchPlan(plan, normFP, pid, allClientTargets, purpose, punchSecret, isPairing)
		return
	}

	if plan.Action == "burst" {
		var targets []*net.UDPAddr
		seenBurst := make(map[string]bool)
		addBurst := func(ua *net.UDPAddr) {
			if ua == nil || ua.IP == nil || ua.Port <= 0 || ua.Port > 65535 {
				return
			}
			k := ua.String()
			if !seenBurst[k] {
				seenBurst[k] = true
				targets = append(targets, ua)
			}
		}
		if fallbackRemote != nil && fallbackRemote.Port > 0 {
			addBurst(copyUDPAddr(fallbackRemote))
		}
		for _, ct := range allClientTargets {
			addBurst(ct)
			if ip4 := ct.IP.To4(); ip4 != nil && plan.BasePort > 0 && plan.BasePort <= 65535 {
				for off := -2; off <= 2; off++ {
					p := plan.BasePort + off
					if p >= 1 && p <= 65535 {
						addBurst(&net.UDPAddr{IP: ip4, Port: p})
					}
				}
			}
		}
		if len(targets) > 0 {
			log.Printf("[host] 🔥 响应控制端强力 P2P 打洞协同: act=burst nat=%s basePort=%d targets=%d first=%s round=%d pairing=%v pid=%s",
				plan.ClientNat, plan.BasePort, len(targets), targets[0].String(), plan.Round, isPairing, pid)
		}
		h.launchHostPunchBurstAggressive(targets, normFP, pid, purpose, punchSecret)
		return
	}

	ports := buildAggressiveScanPorts(plan)
	if len(ports) == 0 {
		return
	}
	var scanIPs []net.IP
	seenScanIP := make(map[string]bool)
	for _, ct := range allClientTargets {
		if ct == nil || ct.IP == nil {
			continue
		}
		if ip4 := ct.IP.To4(); ip4 != nil && !seenScanIP[ip4.String()] {
			seenScanIP[ip4.String()] = true
			scanIPs = append(scanIPs, net.IPv4(ip4[0], ip4[1], ip4[2], ip4[3]).To4())
			if len(scanIPs) >= 5 {
				break
			}
		}
	}
	if len(scanIPs) == 0 && targetIP != nil {
		scanIPs = append(scanIPs, targetIP)
	}

	h.dsMu.RLock()
	runCtx := h.runCtx
	h.dsMu.RUnlock()
	if runCtx == nil {
		runCtx = context.Background()
	}
	slotCtx, releaseSlot, ok := h.acquireAggressivePunchSlot(runCtx, normFP, true)
	if !ok {
		return
	}
	defer releaseSlot()
	defer acquireHighResTimer()()

	maxDurMs := plan.DurationMs
	if maxDurMs <= 0 || maxDurMs > aggressiveMaxSprayDurMs {
		maxDurMs = aggressiveMaxSprayDurMs
	}
	if maxDurMs > 900 {
		maxDurMs -= 150
	}
	deadline := time.Now().Add(time.Duration(maxDurMs) * time.Millisecond)

	var ipLabels []string
	for _, ip := range scanIPs {
		ipLabels = append(ipLabels, ip.String())
	}
	log.Printf("[host] 🔥 响应控制端强力 P2P 打洞协同: act=%s nat=%s targets=%v ports=%d round=%d pairing=%v pid=%s",
		plan.Action, plan.ClientNat, ipLabels, len(ports), plan.Round, isPairing, pid)

	seq := 200
	isMetered := h.metered.Load()
	useEnc := h.peerSupportsEncV2(normFP)
	wireOpts := punchWireOpts{encrypt: useEnc, gentle: isMetered}
	passes := 3
	if isMetered {
		passes = 1
		if len(ports) > 280 {
			ports = ports[:280]
		}
	}
	sends := 0
	for pass := 0; pass < passes; pass++ {
		if slotCtx.Err() != nil || time.Now().After(deadline) || h.isClosed() || h.isUpdating() || h.ignorePunch {
			return
		}
		if isPairing && !h.pairing.HasActiveSession() {
			return
		}
		pacer := newPunchPacerForOpts(wireOpts)
		for _, port := range ports {
			if sends%16 == 0 && (slotCtx.Err() != nil || time.Now().After(deadline) || h.isClosed() || h.isUpdating() || h.ignorePunch) {
				return
			}
			dsCur := h.currentTransport()
			if dsCur == nil {
				return
			}
			for _, ip := range scanIPs {
				seq++
				sends++
				dst := &net.UDPAddr{IP: ip, Port: port}
				ping := ControlPacket{
					Type:            MsgPunchPing,
					Room:            h.cfg.Room,
					Role:            "host",
					CertFP:          h.identity.Fingerprint,
					Seq:             seq,
					SentNs:          time.Now().UnixNano(),
					AggressivePunch: true,
					PunchID:         pid,
				}
				if raw, eErr := encodePunchPacketCompat(ping, purpose, punchSecret, useEnc); eErr == nil {
					_ = dsCur.writeRaw(raw, dst)
				}

				if !pacer.Pace(slotCtx) {
					return
				}
			}
		}
		if pass+1 < passes {
			if !sleepWithContext(slotCtx, 180*time.Millisecond) {
				return
			}
		}
	}
	// Refresh Host NAT after heavy dsCur.c4 spray so symmetric secondary WAN BasePort reflects post-spray shifts.
	if plan.Action == "hard_sym" || plan.Action == "easy_sym" {
		h.hostNatMu.Lock()
		isDynamic := h.hostNatResult.Kind != NATCone || h.hostNatHasDynamicExtra
		if isDynamic {
			h.hostNatUpdatedAt = time.Time{}
		}
		h.hostNatMu.Unlock()
		if isDynamic && slotCtx.Err() == nil && !h.isClosed() && !h.isUpdating() {
			go h.sendHostNATCoordReply(normFP, pid, punchSecret)
		}
	}
}

func sleepWithContext(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx == nil || ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	if ctx == nil {
		<-timer.C
		return true
	}
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// acquireAggressivePunchSlot coordinates exclusive host aggressive-punch rounds and lets
// the same peer cleanly preempt a trailing previous round so rapid back-to-back rounds aren't dropped.
func (h *HostService) acquireAggressivePunchSlot(parentCtx context.Context, normFP string, preemptSamePeer bool) (context.Context, func(), bool) {
	if h == nil || h.isClosed() {
		return nil, nil, false
	}
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	for {
		h.aggPunchMu.Lock()
		prevDone := h.aggSlotDone
		prevCancel := h.aggSlotCancel
		prevFP := h.aggSlotFP
		if prevDone == nil {
			slotCtx, slotCancel := context.WithCancel(parentCtx)
			doneCh := make(chan struct{})
			h.aggSlotCancel = slotCancel
			h.aggSlotDone = doneCh
			h.aggSlotFP = normFP
			h.aggPunchActive.Store(true)
			h.aggPunchMu.Unlock()

			var once sync.Once
			release := func() {
				once.Do(func() {
					slotCancel()
					h.aggPunchMu.Lock()
					if h.aggSlotDone == doneCh {
						h.aggSlotCancel = nil
						h.aggSlotDone = nil
						h.aggSlotFP = ""
						h.aggPunchActive.Store(false)
					}
					h.aggPunchMu.Unlock()
					close(doneCh)
				})
			}
			return slotCtx, release, true
		}
		if !preemptSamePeer || prevFP != normFP {
			h.aggPunchMu.Unlock()
			return nil, nil, false
		}
		if prevCancel != nil {
			prevCancel()
		}
		h.aggPunchMu.Unlock()

		waitTimer := time.NewTimer(350 * time.Millisecond)
		select {
		case <-prevDone:
			waitTimer.Stop()
		case <-parentCtx.Done():
			waitTimer.Stop()
			return nil, nil, false
		case <-h.closeCh:
			waitTimer.Stop()
			return nil, nil, false
		case <-waitTimer.C:
			return nil, nil, false
		}
	}
}

const hostMaxEphemSockets = 6

func (h *HostService) handleHostPoolPunchPlan(plan *AggressivePunchPlan, normFP, pid string, clientTargets []*net.UDPAddr, purpose, punchSecret string, isPairing bool) {
	if len(clientTargets) == 0 {
		return
	}
	if h.ephemCount.Load() >= hostMaxEphemSockets {
		return
	}
	if isPairing && !h.pairing.HasActiveSession() {
		return
	}
	h.dsMu.RLock()
	runCtx := h.runCtx
	h.dsMu.RUnlock()
	if runCtx == nil || runCtx.Err() != nil {
		return
	}
	slotCtx, releaseSlot, ok := h.acquireAggressivePunchSlot(runCtx, normFP, true)
	if !ok {
		return
	}
	defer releaseSlot()

	isMetered := h.metered.Load()
	poolSize := plan.PortSpan
	if poolSize <= 0 || poolSize > aggressiveHostPoolMaxSize {
		poolSize = aggressiveHostPoolMaxSize
	}
	if isMetered && poolSize > 96 {
		poolSize = 96
	}
	// Bound total CGNAT port allocations when probing 3-4+ distinct client public IPs so pool ports stay inside client's forward scan window.
	if len(clientTargets) >= 4 && poolSize > 128 {
		poolSize = 128
	} else if len(clientTargets) == 3 && poolSize > 192 {
		poolSize = 192
	}

	// Synchronously measure live ephemeral BasePort (primary WAN + secondary WANs) immediately before
	// opening pool sockets, and push updated host_nat so client retargets its active scan onto the
	// exact current CGNAT port range instead of a stale hours-old main socket port.
	if !h.allowsLoopbackAggressiveTarget(clientTargets[0]) {
		h.hostNatMu.Lock()
		secCopy := make(map[string]*net.UDPAddr, len(h.hostSecondarySTUNTargets))
		for ip, ft := range h.hostSecondarySTUNTargets {
			if ft != nil {
				secCopy[ip] = copyUDPAddr(ft)
			}
		}
		primaryPubIP := h.hostNatResult.PublicIP
		primaryBasePort := h.hostNatResult.BasePort
		h.hostNatMu.Unlock()

		srv4, _ := h.getServerTargets()
		var primarySrvTarget *net.UDPAddr
		primarySrvSec := ""
		if len(srv4) > 0 && srv4[0] != nil {
			primarySrvTarget = srv4[0]
			primarySrvSec, _ = h.secretForServerAddr(primarySrvTarget)
		}
		canProbePrimary := primarySrvTarget != nil && h.identity != nil && h.cfg.Room != ""

		if len(secCopy) > 0 || canProbePrimary {
			preCtx, preCancel := context.WithTimeout(slotCtx, 450*time.Millisecond)
			var preMu sync.Mutex
			freshByIP := make(map[string]*net.UDPAddr)
			var freshPrimary *net.UDPAddr
			var preWg sync.WaitGroup
			for _, ft := range secCopy {
				preWg.Add(1)
				go func(target *net.UDPAddr) {
					defer preWg.Done()
					if ob := probeExtraSocketSTUN(preCtx, h.cfg.BindIP, target); ob != nil && ob.IP != nil && ob.Port > 0 {
						if v4 := ob.IP.To4(); v4 != nil {
							ipStr := v4.String()
							if ipStr != primaryPubIP {
								preMu.Lock()
								freshByIP[ipStr] = &net.UDPAddr{IP: v4, Port: ob.Port}
								preMu.Unlock()
							}
						}
					}
				}(ft)
			}
			if canProbePrimary {
				preWg.Add(1)
				go func(target *net.UDPAddr, sec string) {
					defer preWg.Done()
					if ob := probeExtraSocketLDQServer(preCtx, h.cfg.BindIP, h.cfg.Room, h.identity.Fingerprint, sec, target); ob != nil && ob.IP != nil && ob.Port > 0 {
						if v4 := ob.IP.To4(); v4 != nil {
							preMu.Lock()
							freshPrimary = &net.UDPAddr{IP: net.IPv4(v4[0], v4[1], v4[2], v4[3]).To4(), Port: ob.Port}
							preMu.Unlock()
						}
					}
				}(primarySrvTarget, primarySrvSec)
			}
			preWg.Wait()
			preCancel()

			pairKey := ""
			if isPairing {
				if active, lk, _, _, _, _ := h.pairing.ActiveCredentials(); active {
					pairKey = lk
				}
			}
			primaryPortShifted := freshPrimary != nil &&
				(primaryPubIP == "" || freshPrimary.IP.String() == primaryPubIP) &&
				freshPrimary.Port != primaryBasePort

			if len(freshByIP) > 0 {
				var freshList []*net.UDPAddr
				for _, ep := range freshByIP {
					freshList = append(freshList, ep)
				}
				sort.Slice(freshList, func(i, j int) bool {
					return freshList[i].IP.String() < freshList[j].IP.String()
				})

				h.hostNatMu.Lock()
				var filteredOld []string
				for _, oldRaw := range h.hostNatResult.ObservedAddrs {
					if ua, uErr := net.ResolveUDPAddr("udp4", oldRaw); uErr == nil && ua != nil && ua.IP != nil {
						if _, replaced := freshByIP[ua.IP.String()]; replaced {
							continue
						}
					}
					filteredOld = append(filteredOld, oldRaw)
				}
				mergedFresh := make([]string, 0, len(freshList)+len(filteredOld))
				for _, ep := range freshList {
					mergedFresh = append(mergedFresh, ep.String())
				}
				mergedFresh = append(mergedFresh, filteredOld...)
				h.hostNatResult.ObservedAddrs = mergeObservedAddrStrings(mergedFresh, nil)
				h.hostStunEgress = collectDistinctPublicEndpointStrings(h.hostNatResult.ObservedAddrs, 10)
				updatedObs := make(map[string]bool, len(freshByIP))
				portJumped := false
				for i, ex := range h.hostExtraEgressObs {
					if ep, ok := freshByIP[ex.PublicIP]; ok {
						if h.hostExtraEgressObs[i].BasePort > 0 && h.hostExtraEgressObs[i].BasePort != ep.Port {
							portJumped = true
							h.hostExtraEgressObs[i].Confirmed = true
							h.hostExtraEgressObs[i].Kind = NATHardSym
						}
						h.hostExtraEgressObs[i].BasePort = ep.Port
						updatedObs[ex.PublicIP] = true
					}
				}
				for ipStr, ep := range freshByIP {
					if !updatedObs[ipStr] {
						h.hostExtraEgressObs = append(h.hostExtraEgressObs, EgressNATObservation{
							PublicIP: ipStr,
							Kind:     NATHardSym,
							BasePort: ep.Port,
						})
					}
				}
				if portJumped {
					h.hostNatHasDynamicExtra = true
					if h.hostNatResult.Kind == NATCone || h.hostNatResult.Kind == NATUnknown {
						h.hostNatResult.Kind = NATHardSym
						h.hostNatResult.StepDir = 0
					}
				}
				now := time.Now()
				h.hostNatUpdatedAt = now
				h.hostStunSecondaryUpdatedAt = now
				natSnap := h.hostNatResult
				h.hostNatMu.Unlock()

				if primaryPortShifted {
					natSnap.PublicIP = freshPrimary.IP.String()
					natSnap.BasePort = freshPrimary.Port
					natSnap.ObservedAddrs = mergeObservedAddrStrings([]string{freshPrimary.String()}, collectDistinctPublicEndpointsFromStrings(natSnap.ObservedAddrs, 10))
				}
				log.Printf("[host] 📍 开池前实测副线实时端口: fresh=%v primary=%v round=%d pid=%s", freshList, freshPrimary, plan.Round, pid)
				if h.hasServerTargets() && punchSecret != "" {
					go h.pushHostNATPacket(normFP, pid, punchSecret, pairKey, natSnap)
				}
			} else if primaryPortShifted {
				h.hostNatMu.Lock()
				natSnap := h.hostNatResult
				h.hostNatMu.Unlock()
				if natSnap.Kind == "" || natSnap.Kind == NATUnknown {
					natSnap.Kind = NATCone
				}
				natSnap.PublicIP = freshPrimary.IP.String()
				natSnap.BasePort = freshPrimary.Port
				natSnap.ObservedAddrs = mergeObservedAddrStrings([]string{freshPrimary.String()}, collectDistinctPublicEndpointsFromStrings(natSnap.ObservedAddrs, 10))
				log.Printf("[host] 📍 开池前实测主线实时端口: fresh=%s (mainBase=%d) round=%d pid=%s", freshPrimary, primaryBasePort, plan.Round, pid)
				if h.hasServerTargets() && punchSecret != "" {
					go h.pushHostNATPacket(normFP, pid, punchSecret, pairKey, natSnap)
				}
				if len(secCopy) > 0 {
					h.maybeRefreshStaleEasyHostNATWithSecret(normFP, pid, punchSecret)
				}
			} else if len(secCopy) > 0 {
				log.Printf("[host] ⚠️ 开池前实测副线实时端口超时 (targets=%d round=%d pid=%s)，触发异步 NAT 重探", len(secCopy), plan.Round, pid)
				h.maybeRefreshStaleEasyHostNATWithSecret(normFP, pid, punchSecret)
			} else {
				h.maybeRefreshStaleEasyHostNATWithSecret(normFP, pid, punchSecret)
			}
		} else {
			h.maybeRefreshStaleEasyHostNATWithSecret(normFP, pid, punchSecret)
		}
	}

	maxDurMs := plan.DurationMs
	if maxDurMs <= 0 || maxDurMs > aggressiveMaxSprayDurMs {
		maxDurMs = aggressiveMaxSprayDurMs
	}
	if maxDurMs > 900 {
		maxDurMs -= 150
	}
	var targetStrs []string
	for _, t := range clientTargets {
		if t != nil {
			targetStrs = append(targetStrs, t.String())
		}
	}
	log.Printf("[host] 🔥 响应控制端主机侧对称打洞池协同: pool=%d targets=%v round=%d pairing=%v pid=%s",
		poolSize, targetStrs, plan.Round, isPairing, pid)

	poolCtx := withPunchWireOpts(slotCtx, h.peerSupportsEncV2(normFP), isMetered)
	win, err := runHostPunchPoolMultiWithPurpose(
		poolCtx,
		h.cfg.BindIP,
		poolSize,
		time.Duration(maxDurMs)*time.Millisecond,
		h.cfg.Room,
		h.identity.Fingerprint,
		normFP,
		purpose,
		punchSecret,
		pid,
		clientTargets,
	)
	if err != nil || win == nil || win.conn == nil {
		return
	}
	go h.serveEphemeralPunchedSocketWithEnc(win.conn, normFP, pid, purpose, punchSecret, win.remote, win.seq, win.sentNs, win.encrypted)
}

func (h *HostService) SetMeteredNetwork(metered bool) {
	if h == nil {
		return
	}
	h.metered.Store(metered)
}

func (h *HostService) markPeerEncV2(fp string, yes bool) {
	norm := NormalizeFingerprint(fp)
	if h == nil || norm == "" {
		return
	}
	h.peerEncMu.Lock()
	if h.peerEncV2 == nil {
		h.peerEncV2 = make(map[string]bool)
	}
	if len(h.peerEncV2) >= 256 {
		clear(h.peerEncV2)
	}
	h.peerEncV2[norm] = yes
	h.peerEncMu.Unlock()
}

func (h *HostService) peerSupportsEncV2(fp string) bool {
	norm := NormalizeFingerprint(fp)
	if h == nil || norm == "" {
		return false
	}
	h.peerEncMu.RLock()
	yes := h.peerEncV2[norm]
	h.peerEncMu.RUnlock()
	return yes
}

func (h *HostService) serveEphemeralPunchedSocket(winConn *net.UDPConn, normClientFP, punchID, purpose, punchSecret string, clientAddr *net.UDPAddr, hitSeq int, hitSentNs int64) {
	h.serveEphemeralPunchedSocketWithEnc(winConn, normClientFP, punchID, purpose, punchSecret, clientAddr, hitSeq, hitSentNs, false)
}

func (h *HostService) serveEphemeralPunchedSocketWithEnc(winConn *net.UDPConn, normClientFP, punchID, purpose, punchSecret string, clientAddr *net.UDPAddr, hitSeq int, hitSentNs int64, encrypted bool) {
	if purpose == "" {
		purpose = "ldq-punch"
	}
	if punchSecret == "" {
		punchSecret = h.cfg.Token
	}
	if winConn == nil || clientAddr == nil {
		if winConn != nil {
			_ = winConn.Close()
		}
		return
	}
	if h.ephemCount.Add(1) > hostMaxEphemSockets {
		h.ephemCount.Add(-1)
		_ = winConn.Close()
		return
	}
	defer h.ephemCount.Add(-1)

	h.dsMu.RLock()
	runCtx := h.runCtx
	tlsCfg := h.runTLSCfg
	qCfg := h.runQCfg
	h.dsMu.RUnlock()
	if runCtx == nil || runCtx.Err() != nil || tlsCfg == nil || qCfg == nil || h.isClosed() || h.isUpdating() {
		_ = winConn.Close()
		return
	}

	mux := newMediaMuxPacketConn(winConn)
	tr := &quic.Transport{Conn: mux}
	ln, err := tr.Listen(tlsCfg, qCfg)
	if err != nil {
		_ = tr.Close()
		_ = mux.Close()
		return
	}

	ephemCtx, ephemCancel := context.WithCancel(runCtx)
	ephemID := h.ephemSeq.Add(1)
	var closeOnce sync.Once
	closeEphem := func() {
		closeOnce.Do(func() {
			ephemCancel()
			_ = ln.Close()
			_ = tr.Close()
			_ = mux.Close()
		})
	}

	h.ephemMu.Lock()
	if h.isClosed() {
		h.ephemMu.Unlock()
		closeEphem()
		return
	}
	if h.ephemClosers == nil {
		h.ephemClosers = make(map[uint64]func())
	}
	h.ephemClosers[ephemID] = closeEphem
	h.ephemMu.Unlock()

	defer func() {
		h.ephemMu.Lock()
		delete(h.ephemClosers, ephemID)
		h.ephemMu.Unlock()
		closeEphem()
	}()

	pid := sanitizePunchID(punchID)
	onEphemCtrl := func(raw []byte, udpRemote *net.UDPAddr, _ string) {
		if h.isUpdating() || h.isClosed() || udpRemote == nil {
			return
		}
		pkt, isEnc, ok := decodePunchPacketCompat(raw, h.cfg.Room, normClientFP, purpose, punchSecret)
		if !ok || pkt.Type != MsgPunchPing {
			return
		}
		scope := "ephem:" + ipKeyFromAddr(udpRemote)
		if pid != "" {
			scope += ":" + pid
		}
		if h.replay.CheckAndRecord(scope, pkt.Timestamp, pkt.Nonce) != nil {
			return
		}
		pong := ControlPacket{
			Type:            MsgPunchPong,
			Room:            h.cfg.Room,
			Role:            "host",
			Mode:            pkt.Mode,
			ProbeRoute:      pkt.ProbeRoute,
			CertFP:          h.identity.Fingerprint,
			HostOS:          h.effectiveHostOS(),
			Seq:             pkt.Seq,
			SentNs:          pkt.SentNs,
			AggressivePunch: true,
			PunchID:         punchID,
		}
		if rawPong, eErr := encodePunchPacketCompat(pong, purpose, punchSecret, isEnc || encrypted); eErr == nil {
			_, _ = tr.WriteTo(rawPong, udpRemote)
		}
	}
	startControlLoopSlot(ephemCtx, tr, mux, "v4", onEphemCtrl)

	for i := 0; i < 2; i++ {
		pong := ControlPacket{
			Type:            MsgPunchPong,
			Room:            h.cfg.Room,
			Role:            "host",
			Mode:            ModeP2P,
			ProbeRoute:      RouteP2PV4,
			CertFP:          h.identity.Fingerprint,
			HostOS:          h.effectiveHostOS(),
			Seq:             hitSeq,
			SentNs:          hitSentNs,
			AggressivePunch: true,
			PunchID:         punchID,
		}
		if rawPong, eErr := encodePunchPacketCompat(pong, purpose, punchSecret, encrypted); eErr == nil {
			_, _ = tr.WriteTo(rawPong, clientAddr)
		}
	}

	acceptCtx, acceptCancel := context.WithTimeout(ephemCtx, ephemeralPunchAcceptTimeout)
	conn, aErr := ln.Accept(acceptCtx)
	acceptCancel()
	_ = ln.Close()
	if aErr != nil || conn == nil {
		return
	}
	h.serveQUICConn(conn, mux)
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
	if h.activeConnMuxes == nil {
		h.activeConnMuxes = make(map[*quic.Conn]*mediaMuxPacketConn)
	}
	h.activeConnMuxes[conn] = mux
	h.activeConnsMu.Unlock()

	log.Printf("[host] mTLS 握手通过: remote=%s clientFP=%s", conn.RemoteAddr(), ShortFingerprint(normFP))

	var authed atomic.Bool
	var pairConnExtended atomic.Bool
	hostFwd := h.newHostForwardConn(conn, normFP)
	h.activeConnsMu.Lock()
	if h.fwdConns == nil {
		h.fwdConns = make(map[*quic.Conn]*hostForwardConn)
	}
	h.fwdConns[conn] = hostFwd
	h.activeConnsMu.Unlock()
	defer func() {
		h.activeConnsMu.Lock()
		delete(h.activeConns, conn)
		delete(h.activeConnMuxes, conn)
		delete(h.activeServiceConns, conn)
		delete(h.extendConns, conn)
		delete(h.fwdConns, conn)
		h.activeConnsMu.Unlock()
	}()
	defer hostFwd.Close()
	filePeer := h.newHostFilePeer(conn, normFP)
	defer h.unregisterHostFilePeer(filePeer)
	authTimer := time.AfterFunc(5*time.Second, func() {
		if !authed.Load() {
			_ = conn.CloseWithError(401, "auth timeout")
		}
	})
	defer authTimer.Stop()
	extendPairAuth := func() {
		// Pairing streams execute multi-RTT SPAKE2 + large descriptor/wallpaper transfer
		// over potentially slow/VPN relays; keep non-pairing streams gated by !authed
		// while giving active pairing connections a 15s envelope before cleanup.
		if !authed.Load() && pairConnExtended.CompareAndSwap(false, true) {
			authTimer.Reset(15 * time.Second)
		}
	}
	defer func() {
		if h.isUpdating() {
			_ = conn.CloseWithError(QuicAppErrHostUpdating, HostUpdatingReason)
		} else if conn.Context().Err() == nil {
			_ = conn.CloseWithError(0, "session closed")
		}
	}()

	for {
		stream, err := conn.AcceptStream(conn.Context())
		if err != nil {
			return
		}
		go h.handleStream(conn, mux, stream, normFP, &authed, extendPairAuth, hostFwd, filePeer)
	}
}

func (h *HostService) handleStream(conn *quic.Conn, mux *mediaMuxPacketConn, stream *quic.Stream, clientFP string, authed *atomic.Bool, extendPairAuth func(), hostFwd *hostForwardConn, filePeer *hostFilePeer) {
	defer closeQUICStreamBothHalves(stream)
	var hdr [1]byte
	if _, err := io.ReadFull(stream, hdr[:]); err != nil {
		return
	}
	stype := hdr[0]

	if stype == streamTypePairEnroll {
		if extendPairAuth != nil {
			extendPairAuth()
		}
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

	if stype == streamTypeClientMeta {
		h.handleClientMetaStream(stream, clientFP)
		return
	}
	if stype == streamTypeP2PPolicySync {
		h.handleP2PPolicySyncStream(conn, stream, clientFP)
		return
	}
	if stype == streamTypeWallpaper {
		h.handleWallpaperStream(stream)
		return
	}
	if stype == streamTypeForwardCtrl {
		if h.rejectStreamIfControlDenied(conn, stream, clientFP, false, false) {
			return
		}
		releaseSvc := h.acquireServiceConnActive(conn)
		defer releaseSvc()
		hostFwd.handleControlStream(stream)
		return
	}
	if stype == streamTypeForwardTCP {
		if h.rejectStreamIfControlDenied(conn, stream, clientFP, false, false) {
			return
		}
		if !h.canAccessFileOrPortForPeer(clientFP) {
			log.Printf("[host] ⛔ 拒绝未允许闲时端口转发设备的 TCP 转发流: fp=%s", ShortFingerprint(clientFP))
			return
		}
		releaseSvc := h.acquireServiceConnActive(conn)
		defer releaseSvc()
		h.handleForwardTCPStream(stream)
		return
	}
	if stype == streamTypeFileCtrl {
		if h.rejectStreamIfControlDenied(conn, stream, clientFP, false, false) {
			return
		}
		if !h.canAccessFileOrPortForPeer(clientFP) {
			log.Printf("[host] ⛔ 拒绝未允许闲时文件查看设备的文件控制流: fp=%s", ShortFingerprint(clientFP))
			h.hostFileHub.RejectPermissionDeniedControlStream(stream, idleAccessDeniedErrMsg)
			return
		}
		releaseSvc := h.acquireServiceConnActive(conn)
		defer releaseSvc()
		peerName, _ := h.resolveClientDisplayMeta(clientFP)
		h.hostFileHub.HandleControlStreamForPeer(stream, peerName)
		return
	}
	if stype == streamTypeFileData {
		if h.rejectStreamIfControlDenied(conn, stream, clientFP, false, false) {
			return
		}
		if !h.canAccessFileOrPortForPeer(clientFP) {
			log.Printf("[host] ⛔ 拒绝未允许闲时文件传输设备的数据流: fp=%s", ShortFingerprint(clientFP))
			h.hostFileHub.RejectPermissionDeniedDataStream(stream, idleAccessDeniedErrMsg)
			return
		}
		releaseSvc := h.acquireServiceConnActive(conn)
		defer releaseSvc()
		peerName, _ := h.resolveClientDisplayMeta(clientFP)
		h.hostFileHub.HandleDataStreamForPeer(stream, peerName)
		return
	}
	if stype == streamTypeTerminal {
		if h.rejectStreamIfControlDenied(conn, stream, clientFP, false, false) {
			return
		}
		if !h.canAccessTerminalForPeer(clientFP) {
			log.Printf("[host] ⛔ 拒绝未允许闲时终端设备的终端流: fp=%s", ShortFingerprint(clientFP))
			h.hostTerminalHub.RejectStream(stream, TerminalErrCodeDenied, idleTerminalDeniedErrMsg)
			return
		}
		releaseSvc := h.acquireServiceConnActive(conn)
		defer releaseSvc()
		peerName, _ := h.resolveFilePeerDisplayInfo(clientFP)
		h.hostTerminalHub.HandleStream(stream, clientFP, peerName)
		return
	}
	if stype == streamTypePunchCoord {
		h.handlePunchCoordStream(conn, stream, clientFP)
		return
	}

	if stype == streamTypeStreamCtrl || stype == streamTypeStreamCtrlMedia {
		// Check control permission BEFORE touching activeStreamMu so a denied peer cannot evict a valid controller.
		if h.rejectStreamIfControlDenied(conn, stream, clientFP, true, stype == streamTypeStreamCtrlMedia) {
			return
		}
		if h.isHeadlessMode() {
			log.Printf("[host] ℹ️ 当前为无桌面仅被控模式，已拒绝桌面串流请求 (fp=%s)", ShortFingerprint(clientFP))
			if stype == streamTypeStreamCtrlMedia {
				var mediaReq [2]byte
				_ = stream.SetReadDeadline(time.Now().Add(400 * time.Millisecond))
				_, _ = io.ReadFull(stream, mediaReq[:])
				_ = stream.SetReadDeadline(time.Time{})
				_, _ = stream.Write([]byte{0})
			}
			_ = stream.SetWriteDeadline(time.Now().Add(500 * time.Millisecond))
			_ = writeFramedPacket(stream, streamMsgSessionEnded, encodeSessionEndedPayload(SessionEndedReasonHostHeadless, h.hostName))
			_ = stream.SetWriteDeadline(time.Time{})
			time.Sleep(50 * time.Millisecond)
			_ = stream.Close()
			return
		}
		releaseSvc := h.acquireServiceConnActive(conn)
		defer releaseSvc()
		var initLossHintPct float64
		var useMedia bool
		var mediaCipher *mediaCipher
		var mediaRxCh <-chan mediaRawPacket
		mediaOwned := false
		var peerAddr net.Addr
		isRelay := h.isServerAddr(conn.RemoteAddr())

		if stype == streamTypeStreamCtrlMedia {
			var mediaReq [2]byte
			if _, err := io.ReadFull(stream, mediaReq[:]); err != nil {
				_ = stream.Close()
				return
			}
			initLossHintPct = float64(binary.BigEndian.Uint16(mediaReq[:])) / 100.0
			peerAddr = normalizeMediaPeerAddr(conn.RemoteAddr())
			if mux != nil && peerAddr != nil {
				if mc, cErr := newMediaCipherFromEKM(conn, true); cErr == nil {
					mediaCipher = mc
					// Pre-register the host media session before writing ack[0]=1 (or probing relay)
					// so early client UDP packets cannot be dropped before proxyStreamHostWithExtend starts.
					mediaRxCh = mux.Register(mc.sessionID)
					defer func() {
						if !mediaOwned {
							mux.UnregisterIf(mc.sessionID, mediaRxCh)
						}
					}()
					if !isRelay {
						useMedia = true
					} else {
						probeCtx, probeCancel := context.WithTimeout(conn.Context(), 550*time.Millisecond)
						resolvedPeer, ok := probeRelayMediaHost(probeCtx, mux, mc, mediaRxCh, peerAddr, 480*time.Millisecond)
						probeCancel()
						if ok {
							peerAddr = resolvedPeer
							useMedia = true
						} else {
							log.Printf("[host] ℹ️ 中继暂不支持媒体 UDP 透传或探测超时，自动回退 QUIC 传输 (peer=%v)", peerAddr)
						}
					}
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
		prevOwnerFP := h.activeStreamOwnerFP
		prevIsExtend := h.activeStreamIsExtend
		prevNotifyEnded := h.activeStreamNotifyEnded
		prevConn := h.activeStreamConn
		h.activeStreamCancel = nil
		h.activeStreamNotifyUpdating = nil
		h.activeStreamDone = nil
		h.activeStreamOwnerFP = ""
		h.activeStreamIsExtend = false
		h.activeStreamNotifyEnded = nil
		h.activeStreamConn = nil
		h.activeStreamMu.Unlock()

		if prevCancel != nil {
			if prevOwnerFP != "" && prevOwnerFP != clientFP && !prevIsExtend {
				newByName, _ := h.resolveClientDisplayMeta(clientFP)
				if prevNotifyEnded != nil {
					prevNotifyEnded(SessionEndedReasonTakenOver, newByName)
					time.Sleep(100 * time.Millisecond)
				}
				prevCancel()
				if prevDone != nil {
					select {
					case <-prevDone:
					case <-time.After(4000 * time.Millisecond):
						log.Printf("[host] ⚠️ 上一个串流会话未在 4s 内释放，强制重启串流捕获端以避免端口拥堵")
						h.killStreamerProcess()
					}
				}
				if prevConn != nil && prevConn != conn {
					_ = prevConn.CloseWithError(QuicAppErrSessionTakenOver, encodeSessionEndedCloseReason(SessionEndedReasonTakenOver, newByName))
				}
			} else {
				prevCancel()
				if prevDone != nil {
					select {
					case <-prevDone:
					case <-time.After(4000 * time.Millisecond):
						log.Printf("[host] ⚠️ 上一个串流会话未在 4s 内释放，强制重启串流捕获端以避免端口拥堵")
						h.killStreamerProcess()
					}
				}
			}
		}

		if !h.ensureStreamTargetReady(conn.Context(), clientFP, stream) {
			_ = stream.Close()
			return
		}

		streamerConn, err := h.dialDirectStreamer()
		if err != nil {
			targetNow, _ := h.currentStreamTarget()
			log.Printf("[host] 连接本地串流编码器 %s 失败: %v", targetNow, err)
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
		h.activeStreamOwnerFP = clientFP
		h.activeStreamIsExtend = false
		h.activeStreamNotifyEnded = nil
		h.activeStreamConn = conn
		h.activeStreamMu.Unlock()

		var (
			ctrlSessID    string
			ctrlSessMu    sync.Mutex
			notifyEndedFn atomic.Value // stores func(string, string)
		)
		defer func() {
			ctrlSessMu.Lock()
			sid := ctrlSessID
			ctrlSessID = ""
			ctrlSessMu.Unlock()
			if sid != "" {
				h.unregisterControlSession(sid)
			}
			h.activeStreamMu.Lock()
			if h.activeStreamDone == doneCh {
				h.activeStreamCancel = nil
				h.activeStreamNotifyUpdating = nil
				h.activeStreamDone = nil
				h.activeStreamOwnerFP = ""
				h.activeStreamIsExtend = false
				h.activeStreamNotifyEnded = nil
				h.activeStreamConn = nil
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
		extHooks.RegisterNotifyEnded = func(fn func(reason, by string)) {
			notifyEndedFn.Store(fn)
			h.activeStreamMu.Lock()
			if h.activeStreamDone == doneCh {
				h.activeStreamNotifyEnded = fn
			}
			h.activeStreamMu.Unlock()
		}
		markRemoteControlled := func() {
			if filePeer != nil {
				filePeer.remoteControl.Store(true)
			}
			var endedHook func(reason, by string)
			if v := notifyEndedFn.Load(); v != nil {
				endedHook, _ = v.(func(reason, by string))
			}
			devName, _ := h.resolveClientDisplayMeta(clientFP)
			h.terminateOtherControlSessions(clientFP, devName)
			ctrlSessMu.Lock()
			if ctrlSessID == "" {
				ctrlSessID = h.registerControlSession(conn, clientFP, "stream", cancelFn, endedHook)
			}
			ctrlSessMu.Unlock()
		}
		origAuthorizeExtend := extHooks.AuthorizeExtend
		extHooks.AuthorizeExtend = func(payload []byte) bool {
			if origAuthorizeExtend != nil && !origAuthorizeExtend(payload) {
				return false
			}
			hasExtend := len(payload) >= 7 && (payload[6]&streamCfgFlagExtend) != 0
			if hasExtend {
				h.activeConnsMu.Lock()
				if h.extendConns == nil {
					h.extendConns = make(map[*quic.Conn]bool)
				}
				h.extendConns[conn] = true
				h.activeConnsMu.Unlock()
				h.activeStreamMu.Lock()
				if h.activeStreamDone == doneCh {
					h.activeStreamIsExtend = true
				}
				h.activeStreamMu.Unlock()
			} else {
				markRemoteControlled()
			}
			return true
		}
		if useMedia {
			modeTag := "P2P"
			if isRelay {
				modeTag = "Relay"
			}
			lanPeer := isMediaLANPeer(peerAddr, isRelay)
			initShard := mediaMaxShardPayload
			if lanPeer && initLossHintPct < 5.0 {
				initShard = mediaLanMaxShardPayload
			}
			log.Printf("[host] ✅ %s 已启用 AEAD+RS-FEC+NACK 抗弱网媒体通道 (peer=%v lan=%v shard=%dB initLossHint=%.1f%%)",
				modeTag, peerAddr, lanPeer, initShard, initLossHintPct)
			extHooks.MediaRxCh = mediaRxCh
			mediaOwned = true
			proxyStreamHostWithExtend(conn, stream, streamerConn, isRelay, mux, mediaCipher, peerAddr, initLossHintPct, specialHook, onStartupStall, rebindFn, registerNotifyUpdating, extHooks)
		} else {
			proxyStreamHostWithExtend(conn, stream, streamerConn, isRelay, nil, nil, nil, 0, specialHook, onStartupStall, rebindFn, registerNotifyUpdating, extHooks)
		}
		return
	}

	if stype != streamTypeTCP {
		_ = stream.Close()
		return
	}
	if h.rejectStreamIfControlDenied(conn, stream, clientFP, false, false) {
		return
	}

	rdpTarget := strings.TrimSpace(h.cfg.TargetAddr)
	if rdpTarget == "" || strings.EqualFold(rdpTarget, "off") || strings.EqualFold(rdpTarget, "none") {
		log.Printf("[host] ⛔ 本机未启用 RDP 目标服务 (target=%q)，已拒绝 RDP TCP 流", h.cfg.TargetAddr)
		_ = stream.Close()
		return
	}

	tcpConn, err := net.DialTimeout("tcp", rdpTarget, 5*time.Second)
	if err != nil {
		log.Printf("[host] 连接本地 RDP 目标 %s 失败: %v", h.cfg.TargetAddr, err)
		_ = stream.Close()
		return
	}
	if filePeer != nil {
		filePeer.remoteControl.Store(true)
	}
	releaseSvc := h.acquireServiceConnActive(conn)
	defer releaseSvc()
	byName, _ := h.resolveClientDisplayMeta(clientFP)
	h.terminateOtherControlSessions(clientFP, byName)
	rdpCancel := func() {
		_ = stream.Close()
		_ = tcpConn.Close()
	}
	rdpCtrlID := h.registerControlSession(conn, clientFP, "rdp", rdpCancel, nil)
	defer h.unregisterControlSession(rdpCtrlID)
	proxyStreamTCP(stream, tcpConn)
}

func (h *HostService) acquirePairCommit(clientFP string, maxWait time.Duration) func() {
	norm := NormalizeFingerprint(clientFP)
	deadline := time.Now().Add(maxWait)
	for {
		h.pairCommitMu.Lock()
		if h.activePairCommits == nil {
			h.activePairCommits = make(map[string]chan struct{})
		}
		prev := h.activePairCommits[norm]
		if prev == nil {
			doneCh := make(chan struct{})
			h.activePairCommits[norm] = doneCh
			h.pairCommitMu.Unlock()
			var once sync.Once
			return func() {
				once.Do(func() {
					h.pairCommitMu.Lock()
					if h.activePairCommits[norm] == doneCh {
						delete(h.activePairCommits, norm)
					}
					h.pairCommitMu.Unlock()
					close(doneCh)
				})
			}
		}
		h.pairCommitMu.Unlock()

		rem := time.Until(deadline)
		if rem <= 0 {
			return func() {}
		}
		timer := time.NewTimer(rem)
		select {
		case <-prev:
			timer.Stop()
		case <-timer.C:
			return func() {}
		case <-h.closeCh:
			timer.Stop()
			return func() {}
		}
	}
}

func (h *HostService) waitActivePairCommit(clientFP string, maxWait time.Duration) bool {
	norm := NormalizeFingerprint(clientFP)
	h.pairCommitMu.Lock()
	doneCh := h.activePairCommits[norm]
	h.pairCommitMu.Unlock()
	if doneCh == nil {
		return false
	}
	timer := time.NewTimer(maxWait)
	defer timer.Stop()
	select {
	case <-doneCh:
		return true
	case <-timer.C:
		return false
	case <-h.closeCh:
		return false
	}
}

func (h *HostService) recordOrDeferPairAuthRejection(remote net.Addr, clientFP string, err error) {
	if err != nil && strings.Contains(err.Error(), "已被使用") && h.waitActivePairCommit(clientFP, 3*time.Second) {
		return
	}
	h.recordAuthFailure(remote, clientFP)
}

func (h *HostService) handlePairEnrollStream(conn *quic.Conn, stream *quic.Stream, clientFP string) {
	defer stream.Close()
	_ = stream.SetReadDeadline(time.Now().Add(8 * time.Second))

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
	var finishCommit func()
	defer func() {
		if finishCommit != nil {
			finishCommit()
		}
	}()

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
			h.recordOrDeferPairAuthRejection(conn.RemoteAddr(), clientFP, bErr)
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

		_ = stream.SetReadDeadline(time.Now().Add(8 * time.Second))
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
		finishCommit = h.acquirePairCommit(clientFP, 3*time.Second)
		usedKey, fErr := h.pairing.FinishPinSPAKE2WithMeta(gotClientConfirm, wantClientConfirm, req.DeviceName, req.DeviceType, clientFP)
		if fErr != nil {
			finishCommit()
			finishCommit = nil
			h.recordOrDeferPairAuthRejection(conn.RemoteAddr(), clientFP, fErr)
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
		finishCommit = h.acquirePairCommit(clientFP, 3*time.Second)
		usedSecret, vErr := h.pairing.VerifyAndConsumeEnrollWithMeta(
			req.AuthKind, ekm, clientFP, h.identity.Fingerprint, req.ClientNonce, gotProof, req.DeviceName, req.DeviceType,
		)
		if vErr != nil {
			finishCommit()
			finishCommit = nil
			h.recordOrDeferPairAuthRejection(conn.RemoteAddr(), clientFP, vErr)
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
	peerHost := NormalizePeerHostDescriptor(req.InitiatorHost)
	peerHostFP := ""
	if peerHost != nil {
		peerHostFP = peerHost.HostFingerprint
	}
	h.trusted.PinOrUpdatePeer(clientFP, cleanName, cleanType, peerHostFP, true)
	if h.isHeadlessMode() {
		// Headless servers have no desktop GUI to toggle per-peer idle terminal access,
		// so paired controllers receive remote terminal permission immediately.
		h.trusted.SetIdleTerminalAllowed(clientFP, true)
	}
	pairedAtMs := h.trusted.PairedAtMs(clientFP)
	if peerHost != nil {
		h.pairing.SetConsumedPeerHost(clientFP, peerHost, req.AllowPeerControl)
		if h.cfg.OnPairedPeerHost != nil {
			h.cfg.OnPairedPeerHost(clientFP, peerHost, req.AllowPeerControl)
		}
	}
	h.ctrlStatusGen.Add(1)
	h.notifyRegisterStatusUpdate()

	_, targetPort := splitHostPortOrIP(h.cfg.TargetAddr, 3389)
	_, streamPort := splitHostPortOrIP(h.cfg.StreamTargetAddr, 34890)

	effRelays := h.effectiveRelayEntries()
	effServerStr := RelayServerAddrsString(effRelays, 34880)
	legacySrvToken := h.configuredServerToken()
	if common, ok := uniformRelayServerToken(effRelays); ok {
		legacySrvToken = common
	}
	wp := h.cachedWallpaperSnapshotNonBlocking()
	if len(wp.JPEG) == 0 && h.cfg.WallpaperProvider == nil {
		wp = h.currentWallpaperSnapshot()
	}
	var wpB64 string
	if len(wp.JPEG) > 0 && len(wp.JPEG) <= maxWallpaperFrameBytes {
		candidate := base64.StdEncoding.EncodeToString(wp.JPEG)
		if len(candidate) <= maxPairDescriptorWallpaperBytes {
			wpB64 = candidate
		}
	}
	resp := PairEnrollResponse{
		OK:                    true,
		ServerProofHex:        srvProofHex,
		HostName:              h.hostName,
		HostFingerprint:       h.identity.Fingerprint,
		HostClientFingerprint: h.HostClientFingerprint(),
		ServerAddr:            effServerStr,
		ServerAddrs:           splitServerSpecs(effServerStr),
		RelayServers:          effRelays,
		Room:                  h.cfg.Room,
		Token:                 h.cfg.Token,
		ServerToken:           legacySrvToken,
		TargetPort:            targetPort,
		StreamPort:            streamPort,
		WallpaperBase64:       wpB64,
		WallpaperHash:         wp.Hash,
		HostOS:                h.effectiveHostOS(),
		Headless:              h.isHeadlessMode(),
		ScreenWidth:           func() int { sw, _ := h.currentScreenSize(); return sw }(),
		ScreenHeight:          func() int { _, sh := h.currentScreenSize(); return sh }(),
		VideoEncoders:         func() *VideoEncoderCapabilities { c := h.currentVideoEncoderCaps(); if !c.Detected { return nil }; return &c }(),
		PairedAtMs:            pairedAtMs,
	}
	_ = stream.SetWriteDeadline(time.Now().Add(8 * time.Second))
	writeErr := writePairFrame(stream, resp)
	if writeErr == nil {
		_ = stream.Close()
	} else {
		log.Printf("[host] ⚠️ 配对响应写回控制端失败 (name=%q fp=%s remote=%s err=%v)",
			cleanName, ShortFingerprint(clientFP), conn.RemoteAddr(), writeErr)
	}
	// Defer MsgPairRegister(RemainingSec=0) until after the client finishes receiving
	// PairEnrollResponse and closes the pairing connection; canceling earlier purges
	// the server's pairRelays forwarding route mid-flight on relay-backed PIN pairing.
	if cancelLookupKey != "" && h.hasServerTargets() {
		h.schedulePostEnrollPairRegisterCancel(conn, cancelLookupKey, writeErr == nil)
	}
	log.Printf("[host] ✅ 设备扫码/配对成功并写入白名单: name=%q fp=%s remote=%s bidirectional=%v hostClientFP=%s",
		cleanName, ShortFingerprint(clientFP), conn.RemoteAddr(), peerHost != nil, ShortFingerprint(resp.HostClientFingerprint))
}

func (h *HostService) schedulePostEnrollPairRegisterCancel(conn *quic.Conn, lookupKey string, waitForPeerClose bool) {
	if h == nil || lookupKey == "" || !h.hasServerTargets() {
		return
	}
	if !waitForPeerClose || conn == nil {
		h.sendPairRegisterPacket(lookupKey, 0)
		return
	}
	go func() {
		timer := time.NewTimer(8 * time.Second)
		defer timer.Stop()
		select {
		case <-conn.Context().Done():
		case <-timer.C:
		case <-h.closeCh:
			return
		}
		if h.isClosed() {
			return
		}
		h.sendPairRegisterPacket(lookupKey, 0)
	}()
}

func (h *HostService) rejectStreamIfControlDenied(
	conn *quic.Conn,
	stream *quic.Stream,
	clientFP string,
	sendStreamEndedFrame bool,
	readMediaHeader bool,
) bool {
	if h.isControlAllowedForPeer(clientFP) {
		return false
	}
	log.Printf("[host] ⛔ 拒绝未允许控制权限设备的控制流请求: fp=%s streamEndedFrame=%v media=%v",
		ShortFingerprint(clientFP), sendStreamEndedFrame, readMediaHeader)
	if stream != nil {
		if readMediaHeader {
			var mediaReq [2]byte
			_ = stream.SetReadDeadline(time.Now().Add(400 * time.Millisecond))
			_, _ = io.ReadFull(stream, mediaReq[:])
			_ = stream.SetReadDeadline(time.Time{})
			_, _ = stream.Write([]byte{0})
		}
		if sendStreamEndedFrame {
			_ = writeFramedPacket(stream, streamMsgSessionEnded, encodeSessionEndedPayload(SessionEndedReasonControlDenied, ""))
			time.Sleep(40 * time.Millisecond)
		}
		_ = stream.Close()
	}
	if conn != nil {
		_ = conn.CloseWithError(QuicAppErrControlDenied, encodeSessionEndedCloseReason(SessionEndedReasonControlDenied, ""))
	}
	return true
}

func streamerBinaryCandidateNames(goos string) []string {
	if strings.EqualFold(strings.TrimSpace(goos), "windows") {
		return []string{"ldq-remote-streamer.exe", "ldq-streamer.exe"}
	}
	return []string{"ldq-remote-streamer", "ldq-streamer"}
}

func findStreamerBinary() (string, error) {
	exeNames := streamerBinaryCandidateNames(runtime.GOOS)
	platformDir := runtime.GOOS + "-" + runtime.GOARCH
	candidates := make([]string, 0, 20)
	var selfExe, selfDir string
	if exe, err := os.Executable(); err == nil {
		selfExe = exe
		selfDir = filepath.Dir(exe)
	}
	var darwinMainMacOS string
	if runtime.GOOS == "darwin" && selfExe != "" {
		darwinMainMacOS = resolveDarwinMainAppMacOSDir(selfExe)
	}
	for _, exeName := range exeNames {
		if runtime.GOOS == "darwin" {
			if darwinMainMacOS != "" {
				candidates = appendDarwinHelperBinaryCandidates(candidates, darwinMainMacOS, exeName)
			}
		}
		if selfDir != "" {
			if runtime.GOOS == "darwin" && strings.EqualFold(filepath.Base(filepath.Clean(selfDir)), "MacOS") {
				candidates = append(candidates, filepath.Join(filepath.Dir(selfDir), "Helpers", exeName))
			}
			candidates = append(candidates, filepath.Join(selfDir, exeName))
		}
		if runtime.GOOS == "darwin" {
			candidates = append(candidates,
				filepath.Join("/Applications/LDQ远程.app/Contents/Helpers", exeName),
				filepath.Join(DarwinSystemStateDir, "bin", exeName),
			)
		}
		candidates = append(
			candidates,
			exeName,
			filepath.Join("build", "stage", platformDir, exeName),
			filepath.Join("..", "..", "build", "stage", platformDir, exeName),
			filepath.Join("dist", platformDir, exeName),
			filepath.Join("..", "..", "dist", platformDir, exeName),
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
	return "", fmt.Errorf("未找到 %s", exeNames[0])
}

func (h *HostService) waitStreamerRetire(ctx context.Context) {
	for {
		h.streamerMu.Lock()
		ch := h.streamerRetireCh
		h.streamerMu.Unlock()
		if ch == nil {
			return
		}
		select {
		case <-ch:
			return
		case <-h.closeCh:
			return
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
			return
		}
	}
}

func (h *HostService) killStreamerProcess() {
	h.streamerMu.Lock()
	proc := h.streamerProc
	h.streamerProc = nil
	h.streamerExited.Store(true)
	var retireCh chan struct{}
	if proc != nil {
		retireCh = make(chan struct{})
		h.streamerRetireCh = retireCh
	}
	h.streamerMu.Unlock()

	if proc != nil {
		if h.isUpdating() {
			proc.killFast()
		} else {
			proc.kill()
		}
		h.streamerMu.Lock()
		if h.streamerRetireCh == retireCh {
			h.streamerRetireCh = nil
		}
		h.streamerMu.Unlock()
		close(retireCh)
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
	h.waitStreamerRetire(ctx)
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

func pickFallbackLoopbackTarget(preferredTarget string) (string, error) {
	hostOnly := "127.0.0.1"
	if h, _, err := net.SplitHostPort(strings.TrimSpace(preferredTarget)); err == nil {
		if ip := net.ParseIP(strings.TrimSpace(h)); ip != nil {
			if ip4 := ip.To4(); ip4 != nil {
				hostOnly = ip4.String()
			}
		}
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(hostOnly, "0"))
	if err != nil {
		return "", err
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr, nil
}

// resolveAvailableStreamerTarget verifies whether preferredTarget can be bound
// locally (Windows Hyper-V / WinNAT dynamic excludedportrange frequently reserves
// blocks containing 34890 and triggers WSAEACCES 10013) and falls back cleanly
// to an available loopback port when needed.
func resolveAvailableStreamerTarget(preferredTarget string) string {
	preferredTarget = strings.TrimSpace(preferredTarget)
	if ln, err := net.Listen("tcp", preferredTarget); err == nil {
		_ = ln.Close()
		return preferredTarget
	} else if fallbackAddr, fErr := pickFallbackLoopbackTarget(preferredTarget); fErr == nil {
		log.Printf("[host] ⚠️ 默认本地串流端口 %s 不可用 (%v)，自动切换至空闲回环端口 %s", preferredTarget, err, fallbackAddr)
		return fallbackAddr
	}
	return preferredTarget
}

func isPendingStreamTarget(target string) bool {
	t := strings.TrimSpace(target)
	return t == "" || strings.EqualFold(t, "pending")
}

func isDisabledStreamTarget(target string) bool {
	t := strings.TrimSpace(target)
	return strings.EqualFold(t, "off") || strings.EqualFold(t, "none")
}

func (h *HostService) currentStreamTarget() (string, string) {
	h.streamTargetMu.Lock()
	defer h.streamTargetMu.Unlock()
	return h.streamTargetAddr, h.streamAuthToken
}

func (h *HostService) effectiveRegIntervalForTarget(target string) time.Duration {
	if isPendingStreamTarget(target) && h.cfg.OnDemandStream {
		standbySec := h.cfg.StandbyRegisterIntervalSec
		if standbySec <= 0 {
			standbySec = 25
		}
		return time.Duration(standbySec) * time.Second
	}
	activeSec := h.cfg.RegisterIntervalSec
	if activeSec <= 0 {
		activeSec = 12
	}
	return time.Duration(activeSec) * time.Second
}

func (h *HostService) SetStreamTarget(targetAddr, authToken string) {
	if h == nil {
		return
	}
	cleanTarget := strings.TrimSpace(targetAddr)
	if cleanTarget == "" && h.cfg.OnDemandStream {
		cleanTarget = "pending"
	}
	h.streamTargetMu.Lock()
	h.streamTargetAddr = cleanTarget
	h.streamAuthToken = authToken
	h.streamTargetMu.Unlock()

	if !isPendingStreamTarget(cleanTarget) && !isDisabledStreamTarget(cleanTarget) {
		h.streamConsentMu.Lock()
		pending := h.pendingConsent
		h.pendingConsent = nil
		h.streamConsentMu.Unlock()
		if pending != nil {
			pending.resolve(streamConsentDecision{
				accept:     true,
				targetAddr: cleanTarget,
				authToken:  authToken,
			})
		}
	} else {
		h.streamConsentMu.Lock()
		pending := h.pendingConsent
		h.pendingConsent = nil
		h.streamConsentMu.Unlock()
		if pending != nil {
			pending.resolve(streamConsentDecision{
				accept: false,
				reason: SessionEndedReasonKicked,
			})
		}
	}

	nextInt := h.effectiveRegIntervalForTarget(cleanTarget)
	select {
	case h.regResetCh <- nextInt:
	default:
	}
}

func (h *HostService) pushStreamConsentEvent(ev StreamConsentEvent) {
	if h == nil || h.streamConsentEvCh == nil {
		return
	}
	select {
	case h.streamConsentEvCh <- ev:
	default:
		select {
		case <-h.streamConsentEvCh:
		default:
		}
		select {
		case h.streamConsentEvCh <- ev:
		default:
		}
	}
}

// PollStreamConsent waits up to ctx for a pending on-demand stream consent request or cancellation event.
func (h *HostService) PollStreamConsent(ctx context.Context) (StreamConsentEvent, error) {
	if h == nil || h.streamConsentEvCh == nil {
		return StreamConsentEvent{}, fmt.Errorf("host closed")
	}
	select {
	case <-ctx.Done():
		return StreamConsentEvent{}, ctx.Err()
	case <-h.closeCh:
		return StreamConsentEvent{}, fmt.Errorf("host closed")
	case ev := <-h.streamConsentEvCh:
		return ev, nil
	}
}

// RespondStreamConsent completes a pending incoming screen-capture consent prompt.
func (h *HostService) RespondStreamConsent(reqID uint64, accept bool, reason, targetAddr, authToken string) bool {
	if h == nil {
		return false
	}
	cleanTarget := strings.TrimSpace(targetAddr)
	if accept && !isPendingStreamTarget(cleanTarget) && !isDisabledStreamTarget(cleanTarget) {
		h.streamTargetMu.Lock()
		h.streamTargetAddr = cleanTarget
		h.streamAuthToken = authToken
		h.streamTargetMu.Unlock()
		nextInt := h.effectiveRegIntervalForTarget(cleanTarget)
		select {
		case h.regResetCh <- nextInt:
		default:
		}
	}

	h.streamConsentMu.Lock()
	pending := h.pendingConsent
	if pending != nil && (reqID == 0 || pending.reqID == reqID) {
		h.pendingConsent = nil
	} else {
		pending = nil
	}
	h.streamConsentMu.Unlock()

	if pending == nil {
		return false
	}
	cleanReason := normalizeSessionEndedReason(reason)
	if !accept && cleanReason == "" {
		cleanReason = SessionEndedReasonConsentRejected
	}
	return pending.resolve(streamConsentDecision{
		accept:     accept,
		reason:     cleanReason,
		targetAddr: cleanTarget,
		authToken:  authToken,
	})
}

func (h *HostService) ensureStreamTargetReady(ctx context.Context, clientFP string, stream *quic.Stream) bool {
	target, _ := h.currentStreamTarget()
	if !isPendingStreamTarget(target) {
		return true
	}
	if !h.cfg.OnDemandStream {
		return false
	}

	const consentTimeout = 45 * time.Second
	reqID := h.streamConsentSeq.Add(1)
	req := &pendingStreamConsent{
		reqID:    reqID,
		clientFP: clientFP,
		respCh:   make(chan streamConsentDecision, 1),
	}

	h.streamConsentMu.Lock()
	prev := h.pendingConsent
	h.pendingConsent = req
	h.streamConsentMu.Unlock()
	if prev != nil {
		prev.resolve(streamConsentDecision{
			accept: false,
			reason: SessionEndedReasonTakenOver,
		})
		h.pushStreamConsentEvent(StreamConsentEvent{
			Type:   "cancelled",
			ReqID:  prev.reqID,
			Reason: SessionEndedReasonTakenOver,
		})
	}

	// Re-check after registering pendingConsent in case SetStreamTarget raced just before storing req.
	latestTarget, latestAuth := h.currentStreamTarget()
	if !isPendingStreamTarget(latestTarget) && !isDisabledStreamTarget(latestTarget) {
		h.streamConsentMu.Lock()
		if h.pendingConsent == req {
			h.pendingConsent = nil
		}
		h.streamConsentMu.Unlock()
		req.resolve(streamConsentDecision{
			accept:     true,
			targetAddr: latestTarget,
			authToken:  latestAuth,
		})
		return true
	}

	devName, devType := h.resolveClientDisplayMeta(clientFP)
	h.pushStreamConsentEvent(StreamConsentEvent{
		Type:       "request",
		ReqID:      reqID,
		ClientFP:   clientFP,
		ClientName: devName,
		DeviceType: devType,
		TimeoutSec: int(consentTimeout / time.Second),
	})

	_ = stream.SetWriteDeadline(time.Now().Add(800 * time.Millisecond))
	_ = writeFramedPacket(stream, streamMsgHostAwaitingConsent, encodeHostAwaitingConsentPayload(int(consentTimeout/time.Second), h.hostName))
	_ = stream.SetWriteDeadline(time.Time{})

	timer := time.NewTimer(consentTimeout)
	defer timer.Stop()

	sendEndAndFail := func(reason string) bool {
		_ = stream.SetWriteDeadline(time.Now().Add(500 * time.Millisecond))
		_ = writeFramedPacket(stream, streamMsgSessionEnded, encodeSessionEndedPayload(reason, h.hostName))
		_ = stream.SetWriteDeadline(time.Time{})
		time.Sleep(80 * time.Millisecond)
		return false
	}

	select {
	case dec := <-req.respCh:
		if dec.accept && !isPendingStreamTarget(dec.targetAddr) && !isDisabledStreamTarget(dec.targetAddr) {
			return true
		}
		reason := dec.reason
		if reason == "" {
			reason = SessionEndedReasonConsentRejected
		}
		return sendEndAndFail(reason)
	case <-timer.C:
		h.streamConsentMu.Lock()
		if h.pendingConsent == req {
			h.pendingConsent = nil
		}
		h.streamConsentMu.Unlock()
		h.pushStreamConsentEvent(StreamConsentEvent{
			Type:   "cancelled",
			ReqID:  reqID,
			Reason: SessionEndedReasonConsentTimeout,
		})
		return sendEndAndFail(SessionEndedReasonConsentTimeout)
	case <-stream.Context().Done():
	case <-ctx.Done():
	case <-h.closeCh:
	}

	h.streamConsentMu.Lock()
	if h.pendingConsent == req {
		h.pendingConsent = nil
	}
	h.streamConsentMu.Unlock()
	h.pushStreamConsentEvent(StreamConsentEvent{
		Type:   "cancelled",
		ReqID:  reqID,
		Reason: "client_disconnected",
	})
	return false
}

func (h *HostService) dialDirectStreamer() (net.Conn, error) {
	target, authTok := h.currentStreamTarget()
	target = strings.TrimSpace(target)
	if isDisabledStreamTarget(target) {
		return nil, fmt.Errorf("串流模式已在主机端禁用")
	}
	if isPendingStreamTarget(target) {
		return nil, fmt.Errorf("被控端尚未完成屏幕共享授权")
	}
	if h.cfg.DisableAutoStreamer {
		c, err := net.DialTimeout("tcp", target, 250*time.Millisecond)
		if err != nil {
			c, err = net.DialTimeout("tcp", target, 2*time.Second)
		}
		if err != nil {
			return nil, err
		}
		if authTok != "" {
			if aErr := authenticateStreamerConn(c, authTok); aErr != nil {
				_ = c.Close()
				return nil, aErr
			}
		}
		return c, nil
	}

	h.waitStreamerRetire(context.Background())

	h.streamerMu.Lock()
	defer h.streamerMu.Unlock()

	if proc := h.streamerProc; proc != nil && !h.streamerExited.Load() {
		liveSID := currentConsoleSessionID()
		dialTarget := strings.TrimSpace(proc.listenTarget)
		if dialTarget == "" {
			dialTarget = target
		}
		if liveSID != 0 && proc.sessionID != 0 && proc.sessionID != liveSID {
			log.Printf("[host] 🔄 检测到捕获端运行在旧 Session %d (当前 %d)，重启以对齐新会话...", proc.sessionID, liveSID)
			h.streamerProc = nil
			h.streamerExited.Store(true)
			proc.kill()
		} else if c, err := net.DialTimeout("tcp", dialTarget, 200*time.Millisecond); err == nil {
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

	var lastDialErr error
	for attempt := 0; attempt < 2; attempt++ {
		if h.streamerProc != nil && !h.streamerExited.Load() {
			dialTarget := strings.TrimSpace(h.streamerProc.listenTarget)
			if dialTarget == "" {
				dialTarget = target
			}
			c, dErr := waitForStreamerDial(dialTarget, binPath, directStreamerListenTimeout, h.streamerExited.Load)
			if dErr == nil {
				if aErr := authenticateStreamerConn(c, h.streamerProc.authToken); aErr != nil {
					return nil, aErr
				}
				return c, nil
			}
			lastDialErr = dErr
			break
		}

		launchTarget := resolveAvailableStreamerTarget(target)
		if attempt > 0 {
			if fb, fErr := pickFallbackLoopbackTarget(target); fErr == nil && fb != launchTarget {
				log.Printf("[host] ⚠️ 端口 %s 启动竞争失败 (%v)，改用新空闲端口 %s 重试", launchTarget, lastDialErr, fb)
				launchTarget = fb
			}
		}

		CleanupStaleUserStreamer()
		h.streamerExited.Store(false)
		proc, sErr := startStreamerProcessForHost(binPath, launchTarget, func() {
			h.streamerExited.Store(true)
		})
		if sErr != nil {
			h.streamerExited.Store(true)
			return nil, sErr
		}
		h.streamerProc = proc

		c, dErr := waitForStreamerDial(launchTarget, binPath, directStreamerListenTimeout, h.streamerExited.Load)
		if dErr == nil {
			if aErr := authenticateStreamerConn(c, proc.authToken); aErr != nil {
				return nil, aErr
			}
			return c, nil
		}
		lastDialErr = dErr
		// Clean up failed/exited attempt before retrying with another ephemeral loopback port.
		h.streamerProc = nil
		h.streamerExited.Store(true)
		proc.kill()
		if attempt == 0 && strings.Contains(dErr.Error(), "启动后意外提前退出") {
			continue
		}
		break
	}
	return nil, lastDialErr
}
