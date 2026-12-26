package tunnel

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/argon2"
)

const (
	pairingDefaultTTL    = 3 * time.Minute
	pairingMaxAttempts   = 5
	LanPairDiscoveryPort = 34881

	pairingPinCharset = "23456789ABCDEFGHJKMNPQRSTUVWXYZ" // 31 unambiguous chars (excludes 0/O/1/I/L)
	pairingPinGenLen  = 10
	pairingPinMinLen  = 8
	pairingPinMaxLen  = 12

	streamTypePairEnroll byte = 6
	tlsExporterLabelPair      = "ldq-rdp-pair-enroll-v1"
	maxPairStreamBytes        = 256 * 1024
	pairProtocolSPAKE2        = "spake2-v1"
)

const maxPairDescriptorWallpaperBytes = 180 * 1024

// PeerHostDescriptor describes a paired peer's own HostService so the partner can add it
// back for bidirectional control without a second QR/PIN exchange.
type PeerHostDescriptor struct {
	HostName        string             `json:"hostName,omitempty"`
	HostFingerprint string             `json:"hostFingerprint,omitempty"`
	HostOS          string             `json:"hostOs,omitempty"`
	Headless        bool               `json:"headless,omitempty"`
	DeviceType      string             `json:"deviceType,omitempty"`
	ServerAddr      string             `json:"serverAddr,omitempty"`
	ServerAddrs     []string           `json:"serverAddrs,omitempty"`
	RelayServers    []RelayServerEntry `json:"relayServers,omitempty"`
	Room            string             `json:"room,omitempty"`
	Token           string             `json:"token,omitempty"`
	ServerToken     string             `json:"serverToken,omitempty"`
	TargetPort      int                `json:"targetPort,omitempty"`
	StreamPort      int                `json:"streamPort,omitempty"`
	WallpaperBase64 string             `json:"wallpaperBase64,omitempty"`
	WallpaperHash   string             `json:"wallpaperHash,omitempty"`
	ScreenWidth     int                `json:"screenWidth,omitempty"`
	ScreenHeight    int                `json:"screenHeight,omitempty"`
	PairedAtMs      int64              `json:"pairedAtMs,omitempty"`
}

// NormalizePeerHostDescriptor validates and normalizes a bidirectional host descriptor,
// returning nil when required host identity/room/token fields are absent.
func NormalizePeerHostDescriptor(d *PeerHostDescriptor) *PeerHostDescriptor {
	if d == nil {
		return nil
	}
	hostFP := NormalizeFingerprint(d.HostFingerprint)
	room := sanitizePersistedRoom(d.Room)
	tok := strings.TrimSpace(d.Token)
	if len(hostFP) != 64 || room == "" || tok == "" {
		return nil
	}
	mergedRelays := NormalizeRelayServerEntries(d.RelayServers, 34880)
	var allSpecs []string
	if len(mergedRelays) > 0 {
		allSpecs = splitServerSpecs(RelayServerAddrsString(mergedRelays, 34880))
	} else {
		mergedServer := mergeServerAddrStrings(d.ServerAddr, d.ServerAddrs, 34880)
		if mergedServer != "" {
			allSpecs = splitServerSpecs(mergedServer)
			mergedRelays = ResolveEffectiveRelayEntries(nil, mergedServer, d.ServerToken, tok, 34880)
		}
	}
	serverAddr := RelayServerAddrsString(mergedRelays, 34880)
	if serverAddr == "" && len(allSpecs) > 0 {
		serverAddr = strings.Join(allSpecs, ",")
	}
	legacySrvTok := strings.TrimSpace(d.ServerToken)
	if common, ok := uniformRelayServerToken(mergedRelays); ok {
		legacySrvTok = common
	}
	wpB64 := strings.TrimSpace(d.WallpaperBase64)
	if len(wpB64) > maxPairDescriptorWallpaperBytes {
		wpB64 = ""
	}
	sw, sh := d.ScreenWidth, d.ScreenHeight
	if sw <= 0 || sh <= 0 {
		sw, sh = 0, 0
	}
	pairedAtMs := d.PairedAtMs
	if pairedAtMs < 0 {
		pairedAtMs = 0
	}
	return &PeerHostDescriptor{
		HostName:        SanitizeDeviceName(d.HostName),
		HostFingerprint: hostFP,
		HostOS:          NormalizeHostOS(d.HostOS),
		Headless:        d.Headless,
		DeviceType:      NormalizeDeviceType(d.DeviceType),
		ServerAddr:      serverAddr,
		ServerAddrs:     allSpecs,
		RelayServers:    mergedRelays,
		Room:            room,
		Token:           tok,
		ServerToken:     legacySrvTok,
		TargetPort:      d.TargetPort,
		StreamPort:      d.StreamPort,
		WallpaperBase64: wpB64,
		WallpaperHash:   strings.TrimSpace(d.WallpaperHash),
		ScreenWidth:     sw,
		ScreenHeight:    sh,
		PairedAtMs:      pairedAtMs,
	}
}

// PairingStatusReply describes the live pairing window exposed to Desktop UI and tests.
type PairingStatusReply struct {
	Active                 bool                `json:"active"`
	Consumed               bool                `json:"consumed"`
	Expired                bool                `json:"expired"`
	InvalidReason          string              `json:"invalidReason,omitempty"`
	PinCode                string              `json:"pinCode,omitempty"`
	FormattedPinCode       string              `json:"formattedPinCode,omitempty"`
	URI                    string              `json:"uri,omitempty"`
	HostName               string              `json:"hostName,omitempty"`
	ServerAddr             string              `json:"serverAddr,omitempty"`
	HostFingerprint        string              `json:"hostFingerprint,omitempty"`
	ExpiresAtUnixMs        int64               `json:"expiresAtUnixMs,omitempty"`
	RemainingSec           int                 `json:"remainingSec,omitempty"`
	FailedAttempts         int                 `json:"failedAttempts"`
	MaxAttempts            int                 `json:"maxAttempts"`
	PairedDeviceName       string              `json:"pairedDeviceName,omitempty"`
	PairedDeviceType       string              `json:"pairedDeviceType,omitempty"`
	PairedFingerprint      string              `json:"pairedFingerprint,omitempty"`
	PairedPeerHost         *PeerHostDescriptor `json:"pairedPeerHost,omitempty"`
	PairedPeerAllowControl bool                `json:"pairedPeerAllowControl,omitempty"`
	PairedPeerClientFP     string              `json:"pairedPeerClientFingerprint,omitempty"`
}

// PairingStartOptions supplies host connection parameters embedded in a pairing window.
type PairingStartOptions struct {
	HostName        string
	ServerAddr      string
	RelayServers    []RelayServerEntry
	Room            string
	Token           string
	ServerToken     string
	HostFingerprint string
	LocalAddrs      []string
	TTL             time.Duration
}

// PairEnrollRequest is sent by a pairing client over streamTypePairEnroll.
type PairEnrollRequest struct {
	AuthKind         string              `json:"authKind"` // "qr" | "pin"
	Protocol         string              `json:"protocol,omitempty"`
	DeviceName       string              `json:"deviceName"`
	DeviceType       string              `json:"deviceType,omitempty"` // "" (auto) | "pc" | "tablet" | "mobile"
	ClientFP         string              `json:"clientFingerprint"`
	ClientNonce      string              `json:"clientNonce"`
	ProofHex         string              `json:"proofHex,omitempty"`
	PakeMsgAHex      string              `json:"pakeMsgAHex,omitempty"`
	InitiatorHost    *PeerHostDescriptor `json:"initiatorHost,omitempty"`
	AllowPeerControl bool                `json:"allowPeerControl,omitempty"`
}

// PairEnrollChallenge is returned by the host during 2-RTT SPAKE2 PIN pairing.
type PairEnrollChallenge struct {
	OK             bool   `json:"ok"`
	Error          string `json:"error,omitempty"`
	PakeMsgBHex    string `json:"pakeMsgBHex,omitempty"`
	HostConfirmHex string `json:"hostConfirmHex,omitempty"`
}

// PairEnrollFinish is sent by the pairing client after verifying HostConfirmHex.
type PairEnrollFinish struct {
	ClientConfirmHex string `json:"clientConfirmHex"`
}

// PairEnrollResponse is returned by the host after validating and pinning the client.
type PairEnrollResponse struct {
	OK              bool               `json:"ok"`
	Error           string             `json:"error,omitempty"`
	ServerProofHex  string             `json:"serverProofHex,omitempty"`
	HostName        string             `json:"hostName,omitempty"`
	HostFingerprint string             `json:"hostFingerprint,omitempty"`
	ServerAddr      string             `json:"serverAddr,omitempty"`
	ServerAddrs     []string           `json:"serverAddrs,omitempty"`
	RelayServers    []RelayServerEntry `json:"relayServers,omitempty"`
	Room            string             `json:"room,omitempty"`
	Token           string             `json:"token,omitempty"`
	ServerToken     string             `json:"serverToken,omitempty"`
	TargetPort      int                `json:"targetPort,omitempty"`
	StreamPort      int                `json:"streamPort,omitempty"`
	WallpaperBase64 string             `json:"wallpaperBase64,omitempty"`
	WallpaperHash   string             `json:"wallpaperHash,omitempty"`
	HostOS                string                    `json:"hostOs,omitempty"`
	Headless              bool                      `json:"headless,omitempty"`
	ScreenWidth           int                       `json:"screenWidth,omitempty"`
	ScreenHeight          int                       `json:"screenHeight,omitempty"`
	VideoEncoders         *VideoEncoderCapabilities `json:"videoEncoders,omitempty"`
	HostClientFingerprint string                    `json:"hostClientFingerprint,omitempty"`
	PairedAtMs            int64                     `json:"pairedAtMs,omitempty"`
}

// ParsedPairURI holds fields extracted from an ldq://pair?... QR payload.
type ParsedPairURI struct {
	Version         int
	ServerAddr      string
	ServerAddrs     []string
	RelayServers    []RelayServerEntry
	Room            string
	HostFingerprint string
	QRSecret        string
	ServerToken     string
	HostName        string
	LocalAddrs      []string
}

func NormalizePinCode(raw string) string {
	var b strings.Builder
	for _, r := range raw {
		switch {
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r >= 'A' && r <= 'Z':
			b.WriteRune(r)
		case r >= 'a' && r <= 'z':
			b.WriteRune(r - ('a' - 'A'))
		}
	}
	return b.String()
}

func IsValidPinCode(raw string) bool {
	n := len(NormalizePinCode(raw))
	return n >= pairingPinMinLen && n <= pairingPinMaxLen
}

func FormatPinCode(pin string) string {
	norm := NormalizePinCode(pin)
	switch len(norm) {
	case 6:
		return norm[:3] + " " + norm[3:]
	case 8:
		return norm[:4] + "-" + norm[4:]
	case 9, 10:
		return norm[:5] + "-" + norm[5:]
	case 11, 12:
		return norm[:4] + "-" + norm[4:8] + "-" + norm[8:]
	default:
		return norm
	}
}

func GeneratePinCode() (string, error) {
	charsetLen := big.NewInt(int64(len(pairingPinCharset)))
	genOne := func() (string, error) {
		buf := make([]byte, pairingPinGenLen)
		for i := range buf {
			n, err := rand.Int(rand.Reader, charsetLen)
			if err != nil {
				return "", err
			}
			buf[i] = pairingPinCharset[n.Int64()]
		}
		return string(buf), nil
	}
	for i := 0; i < 16; i++ {
		code, err := genOne()
		if err != nil {
			return "", err
		}
		if !isAllSameChars(code) && hasDiversePinChars(code, 4) {
			return code, nil
		}
	}
	return genOne()
}

func isAllSameChars(code string) bool {
	if len(code) == 0 {
		return false
	}
	for i := 1; i < len(code); i++ {
		if code[i] != code[0] {
			return false
		}
	}
	return true
}

func hasDiversePinChars(code string, minDistinct int) bool {
	var seen [128]bool
	count := 0
	for i := 0; i < len(code); i++ {
		c := code[i]
		if int(c) < len(seen) && !seen[c] {
			seen[c] = true
			count++
			if count >= minDistinct {
				return true
			}
		}
	}
	return false
}

func utcDayBucket(t time.Time) string {
	return t.UTC().Format("2006-01-02")
}

func utcMidnightNeighbor(t time.Time) (time.Time, bool) {
	u := t.UTC()
	h, m := u.Hour(), u.Minute()
	if h == 0 && m < 10 {
		return u.Add(-15 * time.Minute), true
	}
	if h == 23 && m >= 50 {
		return u.Add(15 * time.Minute), true
	}
	return time.Time{}, false
}

func deriveDailyPinArgon2Key(purpose, pinCode string, t time.Time, outLen uint32) []byte {
	norm := NormalizePinCode(pinCode)
	if len(norm) < pairingPinMinLen || len(norm) > pairingPinMaxLen {
		return nil
	}
	salt := sha256.Sum256([]byte(purpose + "|" + utcDayBucket(t)))
	return argon2.IDKey([]byte(norm), salt[:], 2, 16*1024, 1, outLen)
}

func PairLookupKeyAt(pinCode string, t time.Time) string {
	raw := deriveDailyPinArgon2Key("ldq-pair-lookup-v2", pinCode, t, 12)
	if len(raw) == 0 {
		return ""
	}
	defer clear(raw)
	return hex.EncodeToString(raw)
}

func PairLookupKey(pinCode string) string {
	return PairLookupKeyAt(pinCode, time.Now())
}

func LanPairKeyAt(pinCode string, t time.Time) []byte {
	return deriveDailyPinArgon2Key("ldq-lan-pair-v2", pinCode, t, 32)
}

func LanPairKeyHexAt(pinCode string, t time.Time) string {
	raw := LanPairKeyAt(pinCode, t)
	if len(raw) == 0 {
		return ""
	}
	defer clear(raw)
	return hex.EncodeToString(raw)
}

func ComputeLanPairProbeWithKey(lanKeyHex, nonceHex string) string {
	mac := hmac.New(sha256.New, []byte("lan:"+strings.TrimSpace(lanKeyHex)))
	_, _ = mac.Write([]byte("ldq-lan-probe-v2|" + nonceHex))
	return hex.EncodeToString(mac.Sum(nil))
}

func VerifyLanPairProbeWithKey(lanKeyHex, nonceHex, gotHex string) bool {
	if strings.TrimSpace(lanKeyHex) == "" {
		return false
	}
	got, err := hex.DecodeString(strings.TrimSpace(gotHex))
	if err != nil {
		return false
	}
	want, _ := hex.DecodeString(ComputeLanPairProbeWithKey(lanKeyHex, nonceHex))
	return len(got) > 0 && hmac.Equal(want, got)
}

func ComputeLanPairProbe(pinCode, nonceHex string) string {
	keyHex := LanPairKeyHexAt(pinCode, time.Now())
	if keyHex == "" {
		return ""
	}
	return ComputeLanPairProbeWithKey(keyHex, nonceHex)
}

func VerifyLanPairProbe(pinCode, nonceHex, gotHex string) bool {
	now := time.Now()
	if VerifyLanPairProbeWithKey(LanPairKeyHexAt(pinCode, now), nonceHex, gotHex) {
		return true
	}
	if neighbor, ok := utcMidnightNeighbor(now); ok {
		return VerifyLanPairProbeWithKey(LanPairKeyHexAt(pinCode, neighbor), nonceHex, gotHex)
	}
	return false
}

func ComputePairEnrollProof(secret, role string, ekm []byte, clientFP, hostFP, clientNonceHex string) []byte {
	key := sha256.Sum256([]byte("ldq-pair-ekm-v1|" + secret))
	mac := hmac.New(sha256.New, key[:])
	_, _ = mac.Write(ekm)
	_, _ = mac.Write([]byte("|"))
	_, _ = mac.Write([]byte(role))
	_, _ = mac.Write([]byte("|"))
	_, _ = mac.Write([]byte(NormalizeFingerprint(clientFP)))
	_, _ = mac.Write([]byte("|"))
	_, _ = mac.Write([]byte(NormalizeFingerprint(hostFP)))
	_, _ = mac.Write([]byte("|"))
	_, _ = mac.Write([]byte(clientNonceHex))
	return mac.Sum(nil)
}

func encodeHexBase64URL(hexStr string) (string, bool) {
	clean := strings.TrimSpace(hexStr)
	if clean == "" || len(clean)%2 != 0 {
		return "", false
	}
	raw, err := hex.DecodeString(clean)
	if err != nil || len(raw) == 0 {
		return "", false
	}
	return base64.RawURLEncoding.EncodeToString(raw), true
}

func decodeBase64URLToHex(b64 string) (string, bool) {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(b64))
	if err != nil || len(raw) == 0 {
		return "", false
	}
	return hex.EncodeToString(raw), true
}

func lanIPPriorityScore(addr string) int {
	host, _ := splitHostPortOrIP(addr, 0)
	if ip := net.ParseIP(host); ip != nil && ip.To4() == nil {
		if isGlobalUnicastIPv6(ip) {
			return 2
		}
		return 5
	}
	switch {
	case strings.HasPrefix(host, "192.168."):
		return 0
	case strings.HasPrefix(host, "10."):
		return 1
	case strings.HasPrefix(host, "172."):
		return 3
	case strings.HasPrefix(host, "127."):
		return 6
	default:
		return 4
	}
}

func prioritizeLanAddrs(addrs []string, maxCount int) []string {
	if len(addrs) == 0 || maxCount <= 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(addrs))
	uniq := make([]string, 0, len(addrs))
	for _, raw := range addrs {
		clean := strings.TrimSpace(raw)
		if clean == "" {
			continue
		}
		if _, ok := seen[clean]; ok {
			continue
		}
		seen[clean] = struct{}{}
		uniq = append(uniq, clean)
	}
	sort.SliceStable(uniq, func(i, j int) bool {
		return lanIPPriorityScore(uniq[i]) < lanIPPriorityScore(uniq[j])
	})
	if len(uniq) > maxCount {
		uniq = uniq[:maxCount]
	}
	return uniq
}

func appendCompactQueryParam(parts *[]string, key, rawVal string, escapeValue bool) {
	if rawVal == "" {
		return
	}
	val := rawVal
	if escapeValue {
		val = url.QueryEscape(rawVal)
	}
	*parts = append(*parts, key+"="+val)
}

func BuildPairURI(opts PairingStartOptions, qrSecret string) string {
	// Compact v=2 QR format: reduces URI length by ~35-50% via base64url binary fields,
	// deduplicated LAN port, unescaped delimiters, and omitted display-only hostName
	// (authoritative hostName is already delivered inside PairEnrollResponse).
	var parts []string
	parts = append(parts, "v=2")
	effRelays := ResolveEffectiveRelayEntries(opts.RelayServers, opts.ServerAddr, opts.ServerToken, opts.Token, 34880)
	if len(effRelays) > 0 {
		appendCompactQueryParam(&parts, "s", effRelays[0].Addr, false)
		if len(effRelays) > 1 {
			appendCompactQueryParam(&parts, "s6", effRelays[1].Addr, false)
		}
	}
	room := strings.TrimSpace(opts.Room)
	if room != "" && room != "win-pc" {
		appendCompactQueryParam(&parts, "r", room, true)
	}
	normFP := NormalizeFingerprint(opts.HostFingerprint)
	if hB64, ok := encodeHexBase64URL(normFP); ok && len(normFP) == 64 {
		appendCompactQueryParam(&parts, "h", hB64, false)
	} else if normFP != "" {
		appendCompactQueryParam(&parts, "hfp", normFP, false)
	}
	cleanSecret := strings.TrimSpace(qrSecret)
	if pB64, ok := encodeHexBase64URL(cleanSecret); ok && len(cleanSecret) >= 16 {
		appendCompactQueryParam(&parts, "p", pB64, false)
	} else if cleanSecret != "" {
		appendCompactQueryParam(&parts, "ps", cleanSecret, true)
	}

	if len(effRelays) > 0 {
		if effRelays[0].Token != "" {
			appendCompactQueryParam(&parts, "t", effRelays[0].Token, true)
		}
		if len(effRelays) > 1 && effRelays[1].Token != effRelays[0].Token {
			if effRelays[1].Token == "" {
				parts = append(parts, "t2=")
			} else {
				appendCompactQueryParam(&parts, "t2", effRelays[1].Token, true)
			}
		}
	} else {
		st := opts.ServerToken
		if st == "" {
			st = opts.Token
		}
		if st != "" {
			appendCompactQueryParam(&parts, "t", st, true)
		}
	}

	lanAddrs := prioritizeLanAddrs(opts.LocalAddrs, 3)
	if len(lanAddrs) > 0 {
		sharedPort := ""
		allSamePort := true
		hosts := make([]string, 0, len(lanAddrs))
		for _, addr := range lanAddrs {
			h, p, splitErr := net.SplitHostPort(addr)
			if splitErr != nil || h == "" || p == "" {
				allSamePort = false
				break
			}
			if sharedPort == "" {
				sharedPort = p
			} else if sharedPort != p {
				allSamePort = false
				break
			}
			if ip := net.ParseIP(h); ip != nil && ip.To4() == nil {
				hosts = append(hosts, "["+ip.String()+"]")
			} else {
				hosts = append(hosts, h)
			}
		}
		if allSamePort && sharedPort != "" && len(hosts) > 0 {
			appendCompactQueryParam(&parts, "lp", sharedPort, false)
			appendCompactQueryParam(&parts, "l", strings.Join(hosts, ","), false)
		} else {
			appendCompactQueryParam(&parts, "l", strings.Join(lanAddrs, ","), false)
		}
	}

	return "ldq://pair?" + strings.Join(parts, "&")
}

// CompactPairURI re-encodes any valid v=1 pairing URI into the smaller v=2 QR format.
func CompactPairURI(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := ParsePairURI(trimmed)
	if err != nil {
		return trimmed
	}
	compact := BuildPairURI(PairingStartOptions{
		ServerAddr:      parsed.ServerAddr,
		RelayServers:    parsed.RelayServers,
		Room:            parsed.Room,
		ServerToken:     parsed.ServerToken,
		HostFingerprint: parsed.HostFingerprint,
		LocalAddrs:      parsed.LocalAddrs,
	}, parsed.QRSecret)
	if len(compact) > 0 && len(compact) < len(trimmed) {
		return compact
	}
	return trimmed
}

func ParsePairURI(raw string) (ParsedPairURI, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ParsedPairURI{}, errors.New("二维码内容为空")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return ParsedPairURI{}, fmt.Errorf("二维码格式无效: %w", err)
	}
	if !strings.EqualFold(u.Scheme, "ldq") || !strings.EqualFold(u.Host, "pair") {
		return ParsedPairURI{}, errors.New("不是 LDQ远程配对二维码")
	}
	q := u.Query()
	ver := 1
	if vRaw := strings.TrimSpace(q.Get("v")); vRaw != "" {
		v, vErr := strconv.Atoi(vRaw)
		if vErr != nil || v <= 0 {
			return ParsedPairURI{}, errors.New("二维码协议版本不支持")
		}
		ver = v
	}

	hfp := ""
	if hB64 := strings.TrimSpace(q.Get("h")); hB64 != "" {
		if hexFP, ok := decodeBase64URLToHex(hB64); ok {
			hfp = NormalizeFingerprint(hexFP)
		}
	}
	if hfp == "" {
		hfp = NormalizeFingerprint(q.Get("hfp"))
	}
	if len(hfp) != 64 {
		return ParsedPairURI{}, errors.New("二维码缺少有效的设备证书指纹")
	}

	ps := ""
	if pB64 := strings.TrimSpace(q.Get("p")); pB64 != "" {
		if hexSec, ok := decodeBase64URLToHex(pB64); ok {
			ps = hexSec
		}
	}
	if ps == "" {
		ps = strings.TrimSpace(q.Get("ps"))
	}
	if len(ps) < 16 {
		return ParsedPairURI{}, errors.New("二维码缺少配对口令")
	}

	room := strings.TrimSpace(q.Get("r"))
	if room == "" {
		room = "win-pc"
	}

	st := q.Get("t")
	if st == "" {
		st = q.Get("st")
	}
	t2 := st
	if q.Has("t2") {
		t2 = q.Get("t2")
	}

	var locals []string
	sharedPort := strings.TrimSpace(q.Get("lp"))
	rawLan := strings.TrimSpace(q.Get("l"))
	if rawLan == "" {
		rawLan = strings.TrimSpace(q.Get("lan"))
	}
	if rawLan != "" {
		for _, item := range strings.Split(rawLan, ",") {
			t := strings.TrimSpace(item)
			if t == "" {
				continue
			}
			if _, _, err := net.SplitHostPort(t); err == nil {
				locals = append(locals, t)
				continue
			}
			bare := strings.TrimSuffix(strings.TrimPrefix(t, "["), "]")
			if sharedPort != "" && net.ParseIP(bare) != nil {
				locals = append(locals, formatHostPort(bare, func() int {
					if pn, pErr := strconv.Atoi(sharedPort); pErr == nil {
						return pn
					}
					return 0
				}()))
			} else {
				locals = append(locals, t)
			}
		}
	}

	sMain := strings.TrimSpace(q.Get("s"))
	s6 := strings.TrimSpace(q.Get("s6"))
	var relayEntries []RelayServerEntry
	if sMain != "" {
		relayEntries = append(relayEntries, RelayServerEntry{Addr: sMain, Token: st})
	}
	if s6 != "" {
		relayEntries = append(relayEntries, RelayServerEntry{Addr: s6, Token: t2})
	}
	relayEntries = NormalizeRelayServerEntries(relayEntries, 34880)

	var srvExtra []string
	if s6 != "" {
		srvExtra = append(srvExtra, s6)
	}
	mergedServer := mergeServerAddrStrings(sMain, srvExtra, 34880)
	if mergedServer == "" {
		mergedServer = sMain
	}

	return ParsedPairURI{
		Version:         ver,
		ServerAddr:      mergedServer,
		ServerAddrs:     splitServerSpecs(mergedServer),
		RelayServers:    relayEntries,
		Room:            room,
		HostFingerprint: hfp,
		QRSecret:        ps,
		ServerToken:     st,
		HostName:        SanitizeDeviceName(q.Get("n")),
		LocalAddrs:      locals,
	}, nil
}

type pairingSession struct {
	active            bool
	consumed          bool
	invalidReason     string
	pinCode           string
	qrSecret          string
	pairLookupKey     string
	lanPairKeyHex     string
	altLanPairKeyHex  string
	hostName          string
	serverAddr        string
	hostFingerprint   string
	uri               string
	expiresAt         time.Time
	failedAttempts    int
	maxAttempts       int
	pairedDeviceName       string
	pairedDeviceType       string
	pairedFingerprint      string
	pairedPeerHost         *PeerHostDescriptor
	pairedPeerAllowControl bool
	pairedPeerClientFP     string
}

// PairingManager coordinates temporary QR and 6-digit PIN pairing sessions safely across concurrent probes.
type PairingManager struct {
	mu  sync.Mutex
	cur *pairingSession
}

func NewPairingManager() *PairingManager {
	return &PairingManager{}
}

func (m *PairingManager) Start(opts PairingStartOptions) (PairingStatusReply, error) {
	pinCode, err := GeneratePinCode()
	if err != nil {
		return PairingStatusReply{}, fmt.Errorf("生成配对码失败: %w", err)
	}
	qrSecret := NewNonceHex()
	ttl := opts.TTL
	if ttl <= 0 {
		ttl = pairingDefaultTTL
	}
	if opts.Room == "" {
		opts.Room = FormatDefaultRoom(opts.HostName, opts.HostFingerprint)
	}
	if strings.TrimSpace(opts.HostName) == "" {
		opts.HostName = DefaultHostDisplayName()
	}

	now := time.Now()
	lookupKey := PairLookupKeyAt(pinCode, now)
	lanKeyHex := LanPairKeyHexAt(pinCode, now)
	altLanKeyHex := ""
	if nb, ok := utcMidnightNeighbor(now); ok {
		altLanKeyHex = LanPairKeyHexAt(pinCode, nb)
	}

	sess := &pairingSession{
		active:           true,
		pinCode:          pinCode,
		qrSecret:         qrSecret,
		pairLookupKey:    lookupKey,
		lanPairKeyHex:    lanKeyHex,
		altLanPairKeyHex: altLanKeyHex,
		hostName:         SanitizeDeviceName(opts.HostName),
		serverAddr:       strings.TrimSpace(opts.ServerAddr),
		hostFingerprint:  NormalizeFingerprint(opts.HostFingerprint),
		uri:              BuildPairURI(opts, qrSecret),
		expiresAt:        now.Add(ttl),
		maxAttempts:      pairingMaxAttempts,
	}

	m.mu.Lock()
	m.cur = sess
	reply := m.snapshotLocked(time.Now())
	m.mu.Unlock()
	return reply, nil
}

func (m *PairingManager) Cancel() PairingStatusReply {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cur != nil && m.cur.active {
		m.cur.active = false
		m.cur.invalidReason = "配对已取消"
	}
	return m.snapshotLocked(time.Now())
}

func (m *PairingManager) Status() PairingStatusReply {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.snapshotLocked(time.Now())
}

// SetConsumedPeerHost attaches the initiator's reverse host descriptor to the consumed pairing session
// so the host UI can immediately mirror the initiator in its unified device list.
func (m *PairingManager) SetConsumedPeerHost(clientFP string, peerHost *PeerHostDescriptor, peerAllowControl bool) {
	normFP := NormalizeFingerprint(clientFP)
	normHost := NormalizePeerHostDescriptor(peerHost)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cur == nil || !m.cur.consumed {
		return
	}
	if normFP != "" && m.cur.pairedFingerprint != "" && m.cur.pairedFingerprint != normFP {
		return
	}
	m.cur.pairedPeerHost = normHost
	m.cur.pairedPeerAllowControl = peerAllowControl
	if normFP != "" {
		m.cur.pairedPeerClientFP = normFP
	}
}

func (m *PairingManager) HasActiveSession() bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.expireLocked(time.Now())
	return m.cur != nil && m.cur.active && !m.cur.consumed
}

func (m *PairingManager) ActiveCredentials() (active bool, lookupKey, pinCode, qrSecret, hostName string, remSec int) {
	if m == nil {
		return false, "", "", "", "", 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	m.expireLocked(now)
	if m.cur == nil || !m.cur.active || m.cur.consumed {
		return false, "", "", "", "", 0
	}
	rem := int(time.Until(m.cur.expiresAt).Seconds())
	if rem < 1 {
		rem = 1
	}
	return true, m.cur.pairLookupKey, m.cur.pinCode, m.cur.qrSecret, m.cur.hostName, rem
}

func (m *PairingManager) ActiveLanPairKeys() (active bool, primaryHex, altHex, qrSecret, hostName string) {
	if m == nil {
		return false, "", "", "", ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	m.expireLocked(now)
	if m.cur == nil || !m.cur.active || m.cur.consumed {
		return false, "", "", "", ""
	}
	return true, m.cur.lanPairKeyHex, m.cur.altLanPairKeyHex, m.cur.qrSecret, m.cur.hostName
}

// VerifyPunchHMAC checks whether a UDP MsgPunchPing HMAC during a pairing window matches
// the active QRSecret or daily Argon2id-derived LAN/punch pairing key.
func (m *PairingManager) VerifyPunchHMAC(pkt *ControlPacket) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	m.expireLocked(now)
	if m.cur == nil || !m.cur.active || m.cur.consumed {
		return false
	}
	if VerifyControlHMAC(pkt, "ldq-pair-punch", m.cur.qrSecret) ||
		VerifyControlHMAC(pkt, "ldq-pair-punch", m.cur.lanPairKeyHex) ||
		(m.cur.altLanPairKeyHex != "" && VerifyControlHMAC(pkt, "ldq-pair-punch", m.cur.altLanPairKeyHex)) {
		return true
	}
	return false
}

// RecordFailedAttempt increments the brute-force counter on an active session and
// invalidates it immediately after MaxAttempts failures.
func (m *PairingManager) RecordFailedAttempt(reason string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	m.expireLocked(now)
	if m.cur == nil || !m.cur.active || m.cur.consumed {
		return false
	}
	m.cur.failedAttempts++
	if m.cur.failedAttempts >= m.cur.maxAttempts {
		m.cur.active = false
		if reason != "" {
			m.cur.invalidReason = reason
		} else {
			m.cur.invalidReason = fmt.Sprintf("错误次数达到 %d 次上限，配对码已自动作废", m.cur.maxAttempts)
		}
		return true
	}
	return false
}

func (m *PairingManager) sessionUnavailableErrorLocked() error {
	if m.cur == nil {
		return errors.New("被控设备尚未开启配对，请在被控端点击「添加配对设备」")
	}
	if m.cur.consumed {
		return errors.New("配对码或二维码已被使用，请在被控端重新生成")
	}
	if m.cur.invalidReason != "" {
		return errors.New(m.cur.invalidReason)
	}
	return errors.New("配对会话已过期，请在被控端重新生成")
}

// BeginPinSPAKE2 executes Round 1 of channel-bound P-256 SPAKE2 outside the session mutex.
func (m *PairingManager) BeginPinSPAKE2(
	ekm []byte,
	clientFP string,
	hostFP string,
	clientNonceHex string,
	pABytes []byte,
) (pBBytes, hostConfirm, wantClientConfirm []byte, err error) {
	if len(clientNonceHex) < 16 {
		return nil, nil, nil, errors.New("无效的配对请求签名")
	}
	m.mu.Lock()
	now := time.Now()
	m.expireLocked(now)
	if m.cur == nil || m.cur.consumed || !m.cur.active {
		err = m.sessionUnavailableErrorLocked()
		m.mu.Unlock()
		return nil, nil, nil, err
	}
	pin := m.cur.pinCode
	m.mu.Unlock()

	pBBytes, hostConfirm, wantClientConfirm, err = RespondSPAKE2Host(
		pin, ekm, clientFP, hostFP, clientNonceHex, pABytes,
	)
	if err != nil {
		m.RecordFailedAttempt("配对验证连续失败 5 次，配对码已自动作废")
		return nil, nil, nil, err
	}
	return pBBytes, hostConfirm, wantClientConfirm, nil
}

// FinishPinSPAKE2 verifies Round 2 client confirmation MAC and atomically consumes the active session.
func (m *PairingManager) FinishPinSPAKE2(
	gotClientConfirm []byte,
	wantClientConfirm []byte,
	deviceName string,
	clientFP string,
) (pairLookupKey string, err error) {
	return m.FinishPinSPAKE2WithMeta(gotClientConfirm, wantClientConfirm, deviceName, "", clientFP)
}

// FinishPinSPAKE2WithMeta verifies Round 2 client confirmation MAC, stores device type, and consumes the session.
func (m *PairingManager) FinishPinSPAKE2WithMeta(
	gotClientConfirm []byte,
	wantClientConfirm []byte,
	deviceName string,
	deviceType string,
	clientFP string,
) (pairLookupKey string, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	m.expireLocked(now)
	if m.cur == nil || m.cur.consumed || !m.cur.active {
		return "", m.sessionUnavailableErrorLocked()
	}
	if len(gotClientConfirm) != 32 || len(wantClientConfirm) != 32 || !hmac.Equal(gotClientConfirm, wantClientConfirm) {
		m.cur.failedAttempts++
		rem := m.cur.maxAttempts - m.cur.failedAttempts
		if rem <= 0 {
			m.cur.active = false
			m.cur.invalidReason = "配对验证连续失败 5 次，配对码已自动作废"
			return "", errors.New(m.cur.invalidReason)
		}
		return "", fmt.Errorf("配对码无效或通道校验失败（还可重试 %d 次）", rem)
	}

	cleanName := SanitizeDeviceName(deviceName)
	if cleanName == "" {
		cleanName = "移动设备 (" + ShortFingerprint(clientFP) + ")"
	}
	m.cur.consumed = true
	m.cur.active = false
	m.cur.pairedDeviceName = cleanName
	m.cur.pairedDeviceType = NormalizeDeviceType(deviceType)
	m.cur.pairedFingerprint = NormalizeFingerprint(clientFP)
	m.cur.invalidReason = ""
	return m.cur.pairLookupKey, nil
}

// VerifyAndConsumeEnroll atomically checks the pairing proof against TLS EKM and marks the session consumed.
// 6-digit PIN pairing requires 2-RTT SPAKE2 via BeginPinSPAKE2 / FinishPinSPAKE2 and is rejected here.
func (m *PairingManager) VerifyAndConsumeEnroll(
	authKind string,
	ekm []byte,
	clientFP string,
	hostFP string,
	clientNonceHex string,
	gotProof []byte,
	deviceName string,
) (usedSecret string, err error) {
	return m.VerifyAndConsumeEnrollWithMeta(authKind, ekm, clientFP, hostFP, clientNonceHex, gotProof, deviceName, "")
}

// VerifyAndConsumeEnrollWithMeta verifies the pairing proof, stores device type, and marks the session consumed.
func (m *PairingManager) VerifyAndConsumeEnrollWithMeta(
	authKind string,
	ekm []byte,
	clientFP string,
	hostFP string,
	clientNonceHex string,
	gotProof []byte,
	deviceName string,
	deviceType string,
) (usedSecret string, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	m.expireLocked(now)
	if m.cur == nil || m.cur.consumed || !m.cur.active {
		return "", m.sessionUnavailableErrorLocked()
	}
	switch strings.ToLower(strings.TrimSpace(authKind)) {
	case "qr":
	case "pin":
		return "", errors.New("客户端版本过旧，请升级后使用配对码配对")
	default:
		return "", errors.New("未知配对认证类型")
	}
	if len(gotProof) != 32 || len(clientNonceHex) < 16 {
		return "", errors.New("无效的配对请求签名")
	}

	secret := m.cur.qrSecret
	wantProof := ComputePairEnrollProof(secret, "client", ekm, clientFP, hostFP, clientNonceHex)
	if !hmac.Equal(gotProof, wantProof) {
		m.cur.failedAttempts++
		rem := m.cur.maxAttempts - m.cur.failedAttempts
		if rem <= 0 {
			m.cur.active = false
			m.cur.invalidReason = "配对验证连续失败 5 次，配对码已自动作废"
			return "", errors.New(m.cur.invalidReason)
		}
		return "", fmt.Errorf("配对码或二维码无效（还可重试 %d 次）", rem)
	}

	cleanName := SanitizeDeviceName(deviceName)
	if cleanName == "" {
		cleanName = "移动设备 (" + ShortFingerprint(clientFP) + ")"
	}
	m.cur.consumed = true
	m.cur.active = false
	m.cur.pairedDeviceName = cleanName
	m.cur.pairedDeviceType = NormalizeDeviceType(deviceType)
	m.cur.pairedFingerprint = NormalizeFingerprint(clientFP)
	m.cur.invalidReason = ""
	return secret, nil
}

func (m *PairingManager) expireLocked(now time.Time) {
	if m.cur != nil && m.cur.active && !m.cur.consumed && !now.Before(m.cur.expiresAt) {
		m.cur.active = false
		if m.cur.invalidReason == "" {
			m.cur.invalidReason = "配对码已超时（3 分钟有效），请重新生成"
		}
	}
}

func (m *PairingManager) snapshotLocked(now time.Time) PairingStatusReply {
	m.expireLocked(now)
	if m.cur == nil {
		return PairingStatusReply{MaxAttempts: pairingMaxAttempts}
	}
	remSec := 0
	if m.cur.active {
		remSec = int(m.cur.expiresAt.Sub(now).Seconds())
		if remSec < 0 {
			remSec = 0
		}
	}
	return PairingStatusReply{
		Active:            m.cur.active,
		Consumed:          m.cur.consumed,
		Expired:           !m.cur.active && !m.cur.consumed && now.After(m.cur.expiresAt),
		InvalidReason:     m.cur.invalidReason,
		PinCode:           m.cur.pinCode,
		FormattedPinCode:  FormatPinCode(m.cur.pinCode),
		URI:               m.cur.uri,
		HostName:          m.cur.hostName,
		ServerAddr:        m.cur.serverAddr,
		HostFingerprint:   m.cur.hostFingerprint,
		ExpiresAtUnixMs:   m.cur.expiresAt.UnixMilli(),
		RemainingSec:      remSec,
		FailedAttempts:    m.cur.failedAttempts,
		MaxAttempts:       m.cur.maxAttempts,
		PairedDeviceName:       m.cur.pairedDeviceName,
		PairedDeviceType:       m.cur.pairedDeviceType,
		PairedFingerprint:      m.cur.pairedFingerprint,
		PairedPeerHost:         m.cur.pairedPeerHost,
		PairedPeerAllowControl: m.cur.pairedPeerAllowControl,
		PairedPeerClientFP:     m.cur.pairedPeerClientFP,
	}
}

func writePairFrame(w io.Writer, v any) error {
	payload, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(payload) > maxPairStreamBytes {
		return errors.New("pairing payload too large")
	}
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(payload)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	_, err = w.Write(payload)
	return err
}

func readPairFrame(r io.Reader, dst any) error {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return err
	}
	ln := binary.BigEndian.Uint32(hdr[:])
	if ln == 0 || ln > maxPairStreamBytes {
		return fmt.Errorf("invalid pair frame length %d", ln)
	}
	buf := make([]byte, ln)
	if _, err := io.ReadFull(r, buf); err != nil {
		return err
	}
	return json.Unmarshal(buf, dst)
}
