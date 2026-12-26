package tunnel

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const headlessPeersFileName = "headless_peers.json"

// HeadlessPeerProfile stores a paired remote host target on a headless Linux controller
// so `ldq-agent term` and `ldq-agent forward` can connect to other devices over LDQ tunnels.
type HeadlessPeerProfile struct {
	ID                    string             `json:"id"`
	Name                  string             `json:"name"`
	HostOS                string             `json:"hostOs,omitempty"`
	HostHeadless          bool               `json:"hostHeadless,omitempty"`
	TransportMode         string             `json:"transportMode,omitempty"` // "P2P_FIRST" (default) | "RELAY_ONLY"
	AutoSwitchRelay       bool               `json:"autoSwitchRelay"`
	PunchStrength         string             `json:"punchStrength,omitempty"` // "auto" | "gentle" | "aggressive"
	TunnelServer          string             `json:"tunnelServer,omitempty"`
	RelayServers          []RelayServerEntry `json:"relayServers,omitempty"`
	TunnelPort            int                `json:"tunnelPort,omitempty"`
	TunnelRoom            string             `json:"tunnelRoom"`
	TunnelToken           string             `json:"tunnelToken"`
	TunnelServerToken     string             `json:"tunnelServerToken,omitempty"`
	PeerCertFingerprint   string             `json:"peerCertFingerprint,omitempty"`
	PeerClientFingerprint string             `json:"peerClientFingerprint,omitempty"`
	PeerPairedAtMs        int64              `json:"peerPairedAtMs,omitempty"`
	OverlayHintIPs        []string           `json:"overlayHintIps,omitempty"`
	PortForwards          []PortForwardRule  `json:"portForwards,omitempty"`
	PortForwardAutoStart  bool               `json:"portForwardAutoStart,omitempty"`
	Mounts                []MountRule        `json:"mounts,omitempty"`
	CreatedAtMs           int64              `json:"createdAtMs,omitempty"`
	UpdatedAtMs           int64              `json:"updatedAtMs,omitempty"`
}

// HeadlessPeerSummary is the redacted view of a HeadlessPeerProfile safe to return over
// read-only status pipes (omits TunnelToken, TunnelServerToken, and relay entry tokens).
type HeadlessPeerSummary struct {
	ID                    string             `json:"id"`
	Name                  string             `json:"name"`
	HostOS                string             `json:"hostOs,omitempty"`
	HostHeadless          bool               `json:"hostHeadless,omitempty"`
	TransportMode         string             `json:"transportMode"`
	AutoSwitchRelay       bool               `json:"autoSwitchRelay"`
	PunchStrength         string             `json:"punchStrength"`
	TunnelRoom            string             `json:"tunnelRoom"`
	PeerCertFingerprint   string             `json:"peerCertFingerprint,omitempty"`
	PeerShortFingerprint  string             `json:"peerShortFingerprint,omitempty"`
	PeerClientFingerprint string             `json:"peerClientFingerprint,omitempty"`
	RelayServers          []RelayServerEntry `json:"relayServers,omitempty"`
	PortForwards          []PortForwardRule  `json:"portForwards,omitempty"`
	PortForwardAutoStart  bool               `json:"portForwardAutoStart,omitempty"`
	Mounts                []MountRule        `json:"mounts,omitempty"`
	UpdatedAtMs           int64              `json:"updatedAtMs,omitempty"`
}

// HeadlessForwardPeerStatus reports persistent port-forwarding rules and live daemon status for one peer.
type HeadlessForwardPeerStatus struct {
	PeerID                    string                  `json:"peerId"`
	PeerName                  string                  `json:"peerName"`
	PeerShortFingerprint      string                  `json:"peerShortFingerprint,omitempty"`
	AutoStart                 bool                    `json:"autoStart"`
	Running                   bool                    `json:"running"`
	Connected                 bool                    `json:"connected"`
	Connecting                bool                    `json:"connecting"`
	ModeLabel                 string                  `json:"modeLabel,omitempty"`
	ActiveRoute               string                  `json:"activeRoute,omitempty"`
	RttMs                     float64                 `json:"rttMs,omitempty"`
	Error                     string                  `json:"error,omitempty"`
	ReverseForwardUnsupported bool                    `json:"reverseForwardUnsupported,omitempty"`
	Rules                     []PortForwardRule       `json:"rules,omitempty"`
	Statuses                  []PortForwardRuleStatus `json:"statuses,omitempty"`
}

// HeadlessPeerManageRequest is sent over the root control pipe to mutate headless_peers.json.
type HeadlessPeerManageRequest struct {
	Op              string `json:"op"` // "rename" | "remove" | "set_transport"
	Selector        string `json:"selector"`
	NewName         string `json:"newName,omitempty"`
	TransportMode   string `json:"transportMode,omitempty"` // "P2P_FIRST" | "RELAY_ONLY"
	AutoSwitchRelay *bool  `json:"autoSwitchRelay,omitempty"`
	PunchStrength   string `json:"punchStrength,omitempty"` // "auto" | "gentle" | "aggressive"
}

// HeadlessForwardOpRequest is sent over the root control pipe to manage persistent port forwards.
type HeadlessForwardOpRequest struct {
	Op           string           `json:"op"` // "add" | "remove" | "enable" | "disable" | "start" | "stop" | "stop_all"
	PeerSelector string           `json:"peerSelector,omitempty"`
	RuleSelector string           `json:"ruleSelector,omitempty"`
	Rule         *PortForwardRule `json:"rule,omitempty"`
	StartNow     bool             `json:"startNow,omitempty"`
}

var headlessPeersFileMu sync.Mutex

func HeadlessPeersFilePath(stateDir string) string {
	dir := strings.TrimSpace(stateDir)
	if dir == "" {
		dir = DefaultStateDir()
	}
	return filepath.Join(dir, headlessPeersFileName)
}

func newHeadlessPeerID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err == nil {
		return "peer-" + hex.EncodeToString(b[:])
	}
	return fmt.Sprintf("peer-%d", time.Now().UnixNano())
}

func normalizeHeadlessTransportMode(raw string) string {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "RELAY", "RELAY_ONLY":
		return "RELAY_ONLY"
	default:
		return "P2P_FIRST"
	}
}

func normalizeHeadlessPunchStrength(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "gentle", "standard":
		return "gentle"
	case "aggressive":
		return "aggressive"
	default:
		return "auto"
	}
}

// NormalizeHeadlessPeer sanitizes fields and fills safe defaults for a HeadlessPeerProfile.
func NormalizeHeadlessPeer(p HeadlessPeerProfile) HeadlessPeerProfile {
	p.ID = strings.TrimSpace(p.ID)
	if p.ID == "" {
		p.ID = newHeadlessPeerID()
	}
	p.HostOS = NormalizeHostOS(p.HostOS)
	p.TransportMode = normalizeHeadlessTransportMode(p.TransportMode)
	p.PunchStrength = normalizeHeadlessPunchStrength(p.PunchStrength)
	if p.TunnelPort <= 0 || p.TunnelPort > 65535 {
		p.TunnelPort = 34880
	}
	if len(p.RelayServers) > 0 {
		p.RelayServers = NormalizeRelayServerEntries(p.RelayServers, p.TunnelPort)
		if len(p.RelayServers) > 0 {
			p.TunnelServer = RelayServerAddrsString(p.RelayServers, p.TunnelPort)
			if common, ok := uniformRelayServerToken(p.RelayServers); ok {
				p.TunnelServerToken = common
			} else {
				p.TunnelServerToken = ""
			}
		} else {
			p.RelayServers = nil
		}
	} else {
		p.TunnelServer = strings.TrimSpace(p.TunnelServer)
	}
	p.TunnelRoom = strings.TrimSpace(p.TunnelRoom)
	p.TunnelToken = strings.TrimSpace(p.TunnelToken)
	p.TunnelServerToken = strings.TrimSpace(p.TunnelServerToken)
	p.PeerCertFingerprint = NormalizeFingerprint(p.PeerCertFingerprint)
	if cliFP := NormalizeFingerprint(p.PeerClientFingerprint); len(cliFP) == 64 {
		p.PeerClientFingerprint = cliFP
	} else {
		p.PeerClientFingerprint = ""
	}
	if len(p.OverlayHintIPs) > 0 {
		p.OverlayHintIPs = NormalizeOverlayHintIPs(p.OverlayHintIPs, 0)
	}
	if len(p.PortForwards) > 0 {
		p.PortForwards = NormalizePortForwardRules(p.PortForwards)
	} else {
		p.PortForwards = nil
	}
	if len(p.Mounts) > 0 {
		normMounts := make([]MountRule, 0, len(p.Mounts))
		for _, mr := range p.Mounts {
			normMounts = append(normMounts, NormalizeMountRule(mr, p.Name))
		}
		p.Mounts = normMounts
	} else {
		p.Mounts = nil
	}
	p.Name = SanitizeDeviceName(p.Name)
	if p.Name == "" {
		switch {
		case p.TunnelRoom != "":
			p.Name = p.TunnelRoom
		case p.HostOS == "darwin":
			p.Name = "Mac 主机"
		case p.HostOS == "linux":
			p.Name = "Linux 主机"
		case p.HostOS == "android":
			p.Name = "Android 设备"
		default:
			p.Name = "远端主机"
		}
	}
	now := time.Now().UnixMilli()
	if p.CreatedAtMs <= 0 {
		p.CreatedAtMs = now
	}
	if p.UpdatedAtMs <= 0 {
		p.UpdatedAtMs = now
	}
	return p
}

// RedactHeadlessPeerSummary strips room and relay secrets so a peer entry can be safely
// displayed or returned over the non-root read-only status socket.
func RedactHeadlessPeerSummary(p HeadlessPeerProfile) HeadlessPeerSummary {
	norm := NormalizeHeadlessPeer(p)
	redactedRelays := make([]RelayServerEntry, 0, len(norm.RelayServers))
	for _, re := range norm.RelayServers {
		redactedRelays = append(redactedRelays, RelayServerEntry{
			Name:            re.Name,
			Addr:            re.Addr,
			Token:           "",
			TokenConfigured: strings.TrimSpace(re.Token) != "" || re.TokenConfigured,
			PresetKey:       re.PresetKey,
			P2POnly:         re.P2POnly,
		})
	}
	return HeadlessPeerSummary{
		ID:                    norm.ID,
		Name:                  norm.Name,
		HostOS:                norm.HostOS,
		HostHeadless:          norm.HostHeadless,
		TransportMode:         norm.TransportMode,
		AutoSwitchRelay:       norm.AutoSwitchRelay,
		PunchStrength:         norm.PunchStrength,
		TunnelRoom:            norm.TunnelRoom,
		PeerCertFingerprint:   norm.PeerCertFingerprint,
		PeerShortFingerprint:  ShortFingerprint(norm.PeerCertFingerprint),
		PeerClientFingerprint: norm.PeerClientFingerprint,
		RelayServers:          redactedRelays,
		PortForwards:          append([]PortForwardRule(nil), norm.PortForwards...),
		PortForwardAutoStart:  norm.PortForwardAutoStart,
		Mounts:                append([]MountRule(nil), norm.Mounts...),
		UpdatedAtMs:           norm.UpdatedAtMs,
	}
}

func LoadHeadlessPeers(stateDir string) ([]HeadlessPeerProfile, error) {
	headlessPeersFileMu.Lock()
	defer headlessPeersFileMu.Unlock()
	return loadHeadlessPeersUnlocked(stateDir)
}

func loadHeadlessPeersUnlocked(stateDir string) ([]HeadlessPeerProfile, error) {
	p := HeadlessPeersFilePath(stateDir)
	raw, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var list []HeadlessPeerProfile
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("解析 headless_peers.json 失败: %w", err)
	}
	out := make([]HeadlessPeerProfile, 0, len(list))
	for _, item := range list {
		out = append(out, NormalizeHeadlessPeer(item))
	}
	return out, nil
}

func SaveHeadlessPeersAtomic(stateDir string, peers []HeadlessPeerProfile) error {
	headlessPeersFileMu.Lock()
	defer headlessPeersFileMu.Unlock()
	return saveHeadlessPeersUnlocked(stateDir, peers)
}

func saveHeadlessPeersUnlocked(stateDir string, peers []HeadlessPeerProfile) error {
	p := HeadlessPeersFilePath(stateDir)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	normList := make([]HeadlessPeerProfile, 0, len(peers))
	for _, item := range peers {
		normList = append(normList, NormalizeHeadlessPeer(item))
	}
	blob, err := json.MarshalIndent(normList, "", "  ")
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, blob, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, p); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// MutateHeadlessPeers executes fn atomically under the file mutex and persists if changed.
func MutateHeadlessPeers(stateDir string, fn func(peers []HeadlessPeerProfile) ([]HeadlessPeerProfile, bool, error)) ([]HeadlessPeerProfile, error) {
	headlessPeersFileMu.Lock()
	defer headlessPeersFileMu.Unlock()
	cur, err := loadHeadlessPeersUnlocked(stateDir)
	if err != nil {
		return nil, err
	}
	next, changed, err := fn(cur)
	if err != nil {
		return cur, err
	}
	if changed {
		if err := saveHeadlessPeersUnlocked(stateDir, next); err != nil {
			return cur, err
		}
	}
	return next, nil
}

func matchExistingHeadlessPeerIndex(peers []HeadlessPeerProfile, hostFP, room string) int {
	normFP := NormalizeFingerprint(hostFP)
	cleanRoom := strings.TrimSpace(room)
	if len(normFP) == 64 {
		for i, p := range peers {
			if NormalizeFingerprint(p.PeerCertFingerprint) == normFP {
				return i
			}
		}
	}
	if cleanRoom != "" {
		for i, p := range peers {
			if strings.EqualFold(strings.TrimSpace(p.TunnelRoom), cleanRoom) &&
				(len(normFP) != 64 || len(NormalizeFingerprint(p.PeerCertFingerprint)) != 64) {
				return i
			}
		}
	}
	return -1
}

// UpsertHeadlessPeerFromPairResult persists a newly paired remote host into headless_peers.json
// while preserving any existing user-configured name, transport preferences, and port-forward rules.
func UpsertHeadlessPeerFromPairResult(stateDir string, res *PairHostResult) (HeadlessPeerProfile, error) {
	if res == nil || strings.TrimSpace(res.Room) == "" || strings.TrimSpace(res.Token) == "" {
		return HeadlessPeerProfile{}, errors.New("配对结果缺少房间或认证密钥")
	}
	var saved HeadlessPeerProfile
	_, err := MutateHeadlessPeers(stateDir, func(peers []HeadlessPeerProfile) ([]HeadlessPeerProfile, bool, error) {
		now := time.Now().UnixMilli()
		rawServerAddr := strings.Join(res.ServerAddrs, ",")
		if rawServerAddr == "" && strings.TrimSpace(res.ServerHost) != "" {
			port := res.ServerPort
			if port <= 0 {
				port = 34880
			}
			rawServerAddr = net.JoinHostPort(strings.TrimSpace(res.ServerHost), strconv.Itoa(port))
		}
		relays := ResolveEffectiveRelayEntries(res.RelayServers, rawServerAddr, res.ServerToken, res.Token, 34880)
		idx := matchExistingHeadlessPeerIndex(peers, res.HostFingerprint, res.Room)
		if idx >= 0 {
			prev := peers[idx]
			next := prev
			if strings.TrimSpace(prev.Name) == "" {
				next.Name = res.HostName
			}
			if osTag := NormalizeHostOS(res.HostOS); osTag != "" {
				next.HostOS = osTag
			}
			next.HostHeadless = res.Headless
			next.TunnelServer = RelayServerAddrsString(relays, 34880)
			next.RelayServers = relays
			next.TunnelRoom = strings.TrimSpace(res.Room)
			next.TunnelToken = strings.TrimSpace(res.Token)
			next.TunnelServerToken = strings.TrimSpace(res.ServerToken)
			if fp := NormalizeFingerprint(res.HostFingerprint); len(fp) == 64 {
				next.PeerCertFingerprint = fp
			}
			if cliFP := NormalizeFingerprint(res.HostClientFingerprint); len(cliFP) == 64 {
				next.PeerClientFingerprint = cliFP
			}
			if res.PairedAtMs > 0 {
				next.PeerPairedAtMs = res.PairedAtMs
			} else if next.PeerPairedAtMs == 0 {
				next.PeerPairedAtMs = now
			}
			next.UpdatedAtMs = now
			saved = NormalizeHeadlessPeer(next)
			peers[idx] = saved
			return peers, true, nil
		}

		pairedAt := res.PairedAtMs
		if pairedAt <= 0 {
			pairedAt = now
		}
		saved = NormalizeHeadlessPeer(HeadlessPeerProfile{
			ID:                    newHeadlessPeerID(),
			Name:                  res.HostName,
			HostOS:                res.HostOS,
			HostHeadless:          res.Headless,
			TransportMode:         "P2P_FIRST",
			AutoSwitchRelay:       true,
			PunchStrength:         "auto",
			TunnelServer:          RelayServerAddrsString(relays, 34880),
			RelayServers:          relays,
			TunnelPort:            34880,
			TunnelRoom:            strings.TrimSpace(res.Room),
			TunnelToken:           strings.TrimSpace(res.Token),
			TunnelServerToken:     strings.TrimSpace(res.ServerToken),
			PeerCertFingerprint:   res.HostFingerprint,
			PeerClientFingerprint: res.HostClientFingerprint,
			PeerPairedAtMs:        pairedAt,
			CreatedAtMs:           now,
			UpdatedAtMs:           now,
		})
		peers = append(peers, saved)
		return peers, true, nil
	})
	return saved, err
}

// UpsertHeadlessPeerFromDescriptor persists a reverse bidirectional PeerHostDescriptor
// received during inbound pairing into headless_peers.json.
func UpsertHeadlessPeerFromDescriptor(stateDir string, desc *PeerHostDescriptor, peerClientFP string) (HeadlessPeerProfile, error) {
	norm := NormalizePeerHostDescriptor(desc)
	if norm == nil {
		return HeadlessPeerProfile{}, errors.New("无效的对端主机描述信息")
	}
	serverAddrs := append([]string(nil), norm.ServerAddrs...)
	if len(serverAddrs) == 0 && strings.TrimSpace(norm.ServerAddr) != "" {
		serverAddrs = splitServerSpecs(norm.ServerAddr)
	}
	res := &PairHostResult{
		HostName:              norm.HostName,
		HostFingerprint:       norm.HostFingerprint,
		HostClientFingerprint: NormalizeFingerprint(peerClientFP),
		HostOS:                norm.HostOS,
		Headless:              norm.Headless,
		ServerAddrs:           serverAddrs,
		RelayServers:          norm.RelayServers,
		Room:                  norm.Room,
		Token:                 norm.Token,
		ServerToken:           norm.ServerToken,
		PairedAtMs:            norm.PairedAtMs,
	}
	return UpsertHeadlessPeerFromPairResult(stateDir, res)
}

// ResolveHeadlessPeer resolves a user selector (1-based index, peer ID, exact/prefix name,
// or >=6 hex fingerprint prefix) against peers.
func ResolveHeadlessPeer(peers []HeadlessPeerProfile, selector string) (HeadlessPeerProfile, int, error) {
	sel := strings.TrimSpace(selector)
	if sel == "" {
		return HeadlessPeerProfile{}, -1, errors.New("请指定远端设备名称、序号或指纹前缀")
	}
	if len(peers) == 0 {
		return HeadlessPeerProfile{}, -1, errors.New("当前尚未添加任何远端设备（可运行 pair / pair-join 完成配对）")
	}
	if idx, err := strconv.Atoi(sel); err == nil && idx >= 1 && idx <= len(peers) {
		return peers[idx-1], idx - 1, nil
	}
	for i, p := range peers {
		if strings.EqualFold(strings.TrimSpace(p.ID), sel) {
			return p, i, nil
		}
	}
	normHex := NormalizeFingerprint(sel)
	if len(normHex) == 64 {
		for i, p := range peers {
			if NormalizeFingerprint(p.PeerCertFingerprint) == normHex {
				return p, i, nil
			}
		}
	}
	var exactName []int
	for i, p := range peers {
		if strings.EqualFold(strings.TrimSpace(p.Name), sel) || strings.EqualFold(strings.TrimSpace(p.TunnelRoom), sel) {
			exactName = append(exactName, i)
		}
	}
	if len(exactName) == 1 {
		return peers[exactName[0]], exactName[0], nil
	}
	var prefixMatches []int
	lowerSel := strings.ToLower(sel)
	for i, p := range peers {
		fp := NormalizeFingerprint(p.PeerCertFingerprint)
		if len(normHex) >= 6 && strings.HasPrefix(fp, normHex) {
			prefixMatches = append(prefixMatches, i)
			continue
		}
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(p.Name)), lowerSel) {
			prefixMatches = append(prefixMatches, i)
		}
	}
	if len(prefixMatches) == 1 {
		return peers[prefixMatches[0]], prefixMatches[0], nil
	}
	if len(prefixMatches) > 1 {
		hints := make([]string, 0, len(prefixMatches))
		for _, idx := range prefixMatches {
			hints = append(hints, fmt.Sprintf("%d:%s (%s)", idx+1, peers[idx].Name, ShortFingerprint(peers[idx].PeerCertFingerprint)))
		}
		return HeadlessPeerProfile{}, -1, fmt.Errorf("匹配到多个远端设备，请使用序号或更具体的名称/指纹: %s", strings.Join(hints, ", "))
	}
	return HeadlessPeerProfile{}, -1, fmt.Errorf("未找到匹配的远端设备: %q", sel)
}

// ResolvePortForwardRule resolves a rule selector (1-based index or rule ID / prefix) against rules.
func ResolvePortForwardRule(rules []PortForwardRule, selector string) (PortForwardRule, int, error) {
	sel := strings.TrimSpace(selector)
	if sel == "" {
		return PortForwardRule{}, -1, errors.New("请指定规则序号或规则 ID")
	}
	if len(rules) == 0 {
		return PortForwardRule{}, -1, errors.New("该设备暂无已保存的端口映射规则")
	}
	if idx, err := strconv.Atoi(sel); err == nil && idx >= 1 && idx <= len(rules) {
		return rules[idx-1], idx - 1, nil
	}
	var matches []int
	lowerSel := strings.ToLower(sel)
	for i, r := range rules {
		if strings.EqualFold(r.ID, sel) || (r.Name != "" && strings.EqualFold(r.Name, sel)) {
			return r, i, nil
		}
		if strings.HasPrefix(strings.ToLower(r.ID), lowerSel) {
			matches = append(matches, i)
		}
	}
	if len(matches) == 1 {
		return rules[matches[0]], matches[0], nil
	}
	if len(matches) > 1 {
		return PortForwardRule{}, -1, fmt.Errorf("匹配到多条规则，请指定序号或完整规则 ID")
	}
	return PortForwardRule{}, -1, fmt.Errorf("未找到匹配的端口映射规则: %q", sel)
}

// ParsePortForwardSpec parses SSH-style port forwarding syntax:
//   - Forward (-L): "localPort:remotePort" or "localPort:remoteHost:remotePort" (supports IPv6 like "8080:[::1]:80")
//   - Reverse (-R): "remotePort:localPort" or "remotePort:localHost:localPort" (supports IPv6 like "9000:[::1]:3000")
func ParsePortForwardSpec(dir PortForwardDirection, raw string) (PortForwardRule, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return PortForwardRule{}, errors.New("端口映射参数不能为空")
	}
	firstColon := strings.IndexByte(s, ':')
	if firstColon <= 0 || firstColon >= len(s)-1 {
		return PortForwardRule{}, fmt.Errorf("无效映射格式 %q（示例: 8080:80 或 8080:127.0.0.1:80）", raw)
	}
	bindPortStr := strings.TrimSpace(s[:firstColon])
	rest := strings.TrimSpace(s[firstColon+1:])

	bindPort, err := strconv.Atoi(bindPortStr)
	if err != nil || bindPort < 1 || bindPort > 65535 {
		return PortForwardRule{}, fmt.Errorf("无效监听端口 %q（需在 1..65535 之间）", bindPortStr)
	}

	var targetHost string
	var targetPort int
	if p, pErr := strconv.Atoi(rest); pErr == nil {
		targetHost = "127.0.0.1"
		targetPort = p
	} else {
		h, pStr, splitErr := net.SplitHostPort(rest)
		if splitErr != nil {
			return PortForwardRule{}, fmt.Errorf("无效目标地址 %q（示例: 8080:127.0.0.1:80 或 8080:[::1]:80）", raw)
		}
		p, pErr := strconv.Atoi(strings.TrimSpace(pStr))
		if pErr != nil {
			return PortForwardRule{}, fmt.Errorf("无效目标端口 %q", pStr)
		}
		targetHost = normalizeForwardTargetHost(h)
		targetPort = p
	}
	if targetPort < 1 || targetPort > 65535 {
		return PortForwardRule{}, fmt.Errorf("目标端口 %d 超出范围（需在 1..65535 之间）", targetPort)
	}

	normDir := normalizePortForwardDirection(dir)
	rule := PortForwardRule{
		ID:        newPortForwardRuleID(),
		Direction: normDir,
		Enabled:   true,
	}
	if normDir == PortForwardReverse {
		rule.RemotePort = bindPort
		rule.LocalHost = targetHost
		rule.LocalPort = targetPort
		rule.RemoteHost = "127.0.0.1"
	} else {
		rule.LocalPort = bindPort
		rule.RemoteHost = targetHost
		rule.RemotePort = targetPort
		rule.LocalHost = "127.0.0.1"
	}
	if err := ValidatePortForwardRules([]PortForwardRule{rule}); err != nil {
		return PortForwardRule{}, err
	}
	return rule, nil
}

// EnsureHeadlessClientIdentity loads or creates client_identity.json inside stateDir
// so a headless Linux daemon advertises a persistent controller certificate fingerprint.
func EnsureHeadlessClientIdentity(stateDir string) (string, error) {
	dir := strings.TrimSpace(stateDir)
	if dir == "" {
		dir = DefaultStateDir()
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	id, err := LoadOrCreateIdentity(filepath.Join(dir, "client_identity.json"), "ldq-rdp-client")
	if err != nil {
		return "", err
	}
	return id.Fingerprint, nil
}

// BuildClientConfigForHeadlessPeer constructs a ClientConfig for dialing a saved HeadlessPeerProfile.
func BuildClientConfigForHeadlessPeer(
	p HeadlessPeerProfile,
	stateDir string,
	modeOverride string,
	hub *PortForwardHub,
	disableOverlay bool,
) ClientConfig {
	norm := NormalizeHeadlessPeer(p)
	effRelays := ResolveEffectiveRelayEntries(norm.RelayServers, norm.TunnelServer, norm.TunnelServerToken, norm.TunnelToken, norm.TunnelPort)
	effMode := ModeP2P
	allowFallback := true
	if strings.EqualFold(strings.TrimSpace(modeOverride), ModeRelay) ||
		(strings.TrimSpace(modeOverride) == "" && norm.TransportMode == "RELAY_ONLY") {
		effMode = ModeRelay
		allowFallback = false
	}
	return ClientConfig{
		ServerAddr:              RelayServerAddrsString(effRelays, norm.TunnelPort),
		RelayServers:            effRelays,
		Room:                    norm.TunnelRoom,
		Token:                   norm.TunnelToken,
		ServerToken:             norm.TunnelServerToken,
		Mode:                    effMode,
		AllowRelayFallback:      allowFallback,
		DisableAutoRelaySwitch:  !norm.AutoSwitchRelay,
		AggressivePunch:         norm.PunchStrength != "gentle",
		PunchStrength:           norm.PunchStrength,
		OverlayHintIPs:          append([]string(nil), norm.OverlayHintIPs...),
		DisableOverlayDiscovery: disableOverlay,
		IdentityDir:             stateDir,
		PeerFingerprint:         norm.PeerCertFingerprint,
		DeviceName:              DefaultHostDisplayName(),
		DeviceType:              "pc",
		ForwardHub:              hub,
		DeferForwardHubAttach:   hub != nil,
	}
}

// BuildProbeTargetForHeadlessPeer constructs a lightweight HostProbeTarget for a saved peer.
func BuildProbeTargetForHeadlessPeer(p HeadlessPeerProfile, stateDir string, disableOverlay bool) HostProbeTarget {
	norm := NormalizeHeadlessPeer(p)
	effRelays := ResolveEffectiveRelayEntries(norm.RelayServers, norm.TunnelServer, norm.TunnelServerToken, norm.TunnelToken, norm.TunnelPort)
	return HostProbeTarget{
		ProfileID:               norm.ID,
		TransportMode:           norm.TransportMode,
		ServerAddr:              RelayServerAddrsString(effRelays, norm.TunnelPort),
		RelayServers:            effRelays,
		Room:                    norm.TunnelRoom,
		Token:                   norm.TunnelToken,
		ServerToken:             norm.TunnelServerToken,
		PeerFingerprint:         norm.PeerCertFingerprint,
		PeerPairedAtMs:          norm.PeerPairedAtMs,
		IdentityDir:             stateDir,
		OverlayHintIPs:          append([]string(nil), norm.OverlayHintIPs...),
		DisableOverlayDiscovery: disableOverlay,
	}
}
