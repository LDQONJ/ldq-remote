package tunnel

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	maxCtrlStatusBlobLen   = 1400
	maxE2EBlobLen          = 1200
	ctrlStatusBucketBytes  = 256
	maxReportedControllers = 6
	ctrlStatusAEADNonceLen = 12
)

type hostControlStatusWire struct {
	V  uint8                  `json:"v"`
	G  uint64                 `json:"g"`
	H  string                 `json:"hos,omitempty"`
	U  bool                   `json:"u,omitempty"`
	SW int                    `json:"sw,omitempty"`
	SH int                    `json:"sh,omitempty"`
	S  []RemoteControllerInfo `json:"s"`
	D  []string               `json:"d,omitempty"`
}

func normalizeShortStatusFP(raw string) string {
	cleanFP := strings.ToLower(NormalizeFingerprint(raw))
	if len(cleanFP) > 16 {
		cleanFP = cleanFP[:16]
	}
	return cleanFP
}

func deriveCtrlStatusAEAD(room, hostFP, roomToken string) (cipher.AEAD, []byte, error) {
	normFP := NormalizeFingerprint(hostFP)
	if len(normFP) != 64 || strings.TrimSpace(roomToken) == "" {
		return nil, nil, errors.New("missing room token or host fingerprint")
	}
	key := sha256.Sum256([]byte("ldq-ctrl-status-key-v1|" + room + "|" + normFP + "|" + roomToken))
	blk, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, nil, err
	}
	aead, err := cipher.NewGCM(blk)
	if err != nil {
		return nil, nil, err
	}
	aad := []byte("ldq-ctrl-status-aad-v1|" + room + "|" + normFP)
	return aead, aad, nil
}

// SealHostControlStatus end-to-end encrypts the host's active controller list using the room token
// and pads the plaintext to fixed buckets so public relays cannot distinguish idle vs controlled hosts
// or infer controller count/device names. Returns "" when roomToken or hostFP is unavailable.
func SealHostControlStatus(room, hostFP, roomToken string, gen uint64, controllers []RemoteControllerInfo) string {
	return SealHostControlStatusWithMeta(room, hostFP, roomToken, gen, "", controllers)
}

// SealHostControlStatusWithMeta end-to-end encrypts host OS metadata and the active controller
// list using the room token, padded to fixed 256-byte buckets so relays cannot infer state.
func SealHostControlStatusWithMeta(room, hostFP, roomToken string, gen uint64, hostOS string, controllers []RemoteControllerInfo) string {
	return SealHostControlStatusFull(room, hostFP, roomToken, gen, hostOS, false, controllers)
}

// SealHostControlStatusFull end-to-end encrypts host OS metadata, shutdown-updating status, and the
// active controller list using the room token, padded to fixed 256-byte buckets.
func SealHostControlStatusFull(room, hostFP, roomToken string, gen uint64, hostOS string, updating bool, controllers []RemoteControllerInfo) string {
	return SealHostControlStatusFullWithScreen(room, hostFP, roomToken, gen, hostOS, updating, 0, 0, controllers)
}

// SealHostControlStatusFullWithScreen end-to-end encrypts host OS metadata, shutdown-updating status,
// physical screen dimensions, and active controller list using the room token, padded to 256-byte buckets.
func SealHostControlStatusFullWithScreen(room, hostFP, roomToken string, gen uint64, hostOS string, updating bool, screenW, screenH int, controllers []RemoteControllerInfo) string {
	return SealHostControlStatusFullWithScreenAndDenied(room, hostFP, roomToken, gen, hostOS, updating, screenW, screenH, controllers, nil)
}

// SealHostControlStatusFullWithScreenAndDenied end-to-end encrypts host OS metadata, shutdown-updating status,
// physical screen dimensions, active controller list, and denied client short fingerprints using the room token.
func SealHostControlStatusFullWithScreenAndDenied(room, hostFP, roomToken string, gen uint64, hostOS string, updating bool, screenW, screenH int, controllers []RemoteControllerInfo, deniedShortFPs []string) string {
	aead, aad, err := deriveCtrlStatusAEAD(room, hostFP, roomToken)
	if err != nil {
		return ""
	}
	normHostOS := NormalizeHostOS(hostOS)
	if screenW <= 0 || screenH <= 0 {
		screenW, screenH = 0, 0
	}
	trimmed := make([]RemoteControllerInfo, 0, minInt(len(controllers), maxReportedControllers))
	for _, c := range controllers {
		if len(trimmed) >= maxReportedControllers {
			break
		}
		proto := strings.ToLower(strings.TrimSpace(c.Protocol))
		if proto != "stream" && proto != "rdp" {
			proto = "stream"
		}
		trimmed = append(trimmed, RemoteControllerInfo{
			SessionID:   strings.TrimSpace(c.SessionID),
			ClientFP:    normalizeShortStatusFP(c.ClientFP),
			DeviceName:  SanitizeDeviceName(c.DeviceName),
			DeviceType:  strings.ToLower(strings.TrimSpace(c.DeviceType)),
			HostOS:      NormalizeHostOS(c.HostOS),
			Protocol:    proto,
			StartedAtMs: c.StartedAtMs,
		})
	}
	var cleanDenied []string
	if len(deniedShortFPs) > 0 {
		seen := make(map[string]struct{}, len(deniedShortFPs))
		cleanDenied = make([]string, 0, len(deniedShortFPs))
		for _, fp := range deniedShortFPs {
			shortFP := normalizeShortStatusFP(fp)
			if shortFP == "" {
				continue
			}
			if _, ok := seen[shortFP]; ok {
				continue
			}
			seen[shortFP] = struct{}{}
			cleanDenied = append(cleanDenied, shortFP)
		}
	}

	marshalWire := func(ctrls []RemoteControllerInfo, denied []string) ([]byte, error) {
		return json.Marshal(hostControlStatusWire{
			V:  1,
			G:  gen,
			H:  normHostOS,
			U:  updating,
			SW: screenW,
			SH: screenH,
			S:  ctrls,
			D:  denied,
		})
	}
	rawJSON, err := marshalWire(trimmed, cleanDenied)
	if err != nil {
		return ""
	}
	for len(rawJSON)+2 > maxCtrlStatusBlobLen && len(trimmed) > 0 {
		trimmed = trimmed[:len(trimmed)-1]
		rawJSON, err = marshalWire(trimmed, cleanDenied)
		if err != nil {
			return ""
		}
	}
	for len(rawJSON)+2 > maxCtrlStatusBlobLen && len(cleanDenied) > 0 {
		cleanDenied = cleanDenied[:len(cleanDenied)-1]
		rawJSON, err = marshalWire(trimmed, cleanDenied)
		if err != nil {
			return ""
		}
	}

	plainLen := len(rawJSON)
	totalLen := 2 + plainLen
	bucketLen := ((totalLen + ctrlStatusBucketBytes - 1) / ctrlStatusBucketBytes) * ctrlStatusBucketBytes
	if bucketLen < ctrlStatusBucketBytes {
		bucketLen = ctrlStatusBucketBytes
	}
	padded := make([]byte, bucketLen)
	binary.BigEndian.PutUint16(padded[0:2], uint16(plainLen))
	copy(padded[2:], rawJSON)

	var nonce [ctrlStatusAEADNonceLen]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return ""
	}
	ct := aead.Seal(nil, nonce[:], padded, aad)
	wire := make([]byte, ctrlStatusAEADNonceLen+len(ct))
	copy(wire[:ctrlStatusAEADNonceLen], nonce[:])
	copy(wire[ctrlStatusAEADNonceLen:], ct)
	encoded := base64.RawStdEncoding.EncodeToString(wire)
	if len(encoded) > maxCtrlStatusBlobLen {
		return ""
	}
	return encoded
}

// OpenHostControlStatus decrypts and authenticates an opaque CtrlStatusBlob from a host status reply
// or LAN offer. Returns (0, nil, false) on any authentication, padding, or format error.
func OpenHostControlStatus(room, hostFP, roomToken, blob string) (gen uint64, controllers []RemoteControllerInfo, ok bool) {
	g, _, ctrls, decOk := OpenHostControlStatusWithMeta(room, hostFP, roomToken, blob)
	return g, ctrls, decOk
}

// OpenHostControlStatusWithMeta decrypts and authenticates an opaque CtrlStatusBlob from a host status
// reply or LAN offer, returning hostOS and active controllers when valid.
func OpenHostControlStatusWithMeta(room, hostFP, roomToken, blob string) (gen uint64, hostOS string, controllers []RemoteControllerInfo, ok bool) {
	g, hos, _, ctrls, decOk := OpenHostControlStatusFull(room, hostFP, roomToken, blob)
	return g, hos, ctrls, decOk
}

// OpenHostControlStatusFull decrypts and authenticates an opaque CtrlStatusBlob from a host status
// reply or LAN offer, returning generation, hostOS, shutdown-updating state, and active controllers.
func OpenHostControlStatusFull(room, hostFP, roomToken, blob string) (gen uint64, hostOS string, updating bool, controllers []RemoteControllerInfo, ok bool) {
	g, hos, upd, _, _, ctrls, decOk := OpenHostControlStatusFullWithScreen(room, hostFP, roomToken, blob)
	return g, hos, upd, ctrls, decOk
}

// OpenHostControlStatusFullWithScreen decrypts and authenticates an opaque CtrlStatusBlob and also returns
// the host's encrypted physical screen dimensions when present.
func OpenHostControlStatusFullWithScreen(room, hostFP, roomToken, blob string) (gen uint64, hostOS string, updating bool, screenW int, screenH int, controllers []RemoteControllerInfo, ok bool) {
	g, hos, upd, sw, sh, ctrls, _, decOk := OpenHostControlStatusFullWithScreenAndDenied(room, hostFP, roomToken, blob)
	return g, hos, upd, sw, sh, ctrls, decOk
}

// OpenHostControlStatusFullWithScreenAndDenied decrypts an opaque CtrlStatusBlob and returns host metadata,
// screen dimensions, active controllers, and denied client short fingerprints.
func OpenHostControlStatusFullWithScreenAndDenied(room, hostFP, roomToken, blob string) (gen uint64, hostOS string, updating bool, screenW int, screenH int, controllers []RemoteControllerInfo, deniedShortFPs []string, ok bool) {
	if len(blob) == 0 || len(blob) > maxCtrlStatusBlobLen {
		return 0, "", false, 0, 0, nil, nil, false
	}
	aead, aad, err := deriveCtrlStatusAEAD(room, hostFP, roomToken)
	if err != nil {
		return 0, "", false, 0, 0, nil, nil, false
	}
	wire, err := base64.RawStdEncoding.DecodeString(blob)
	if err != nil || len(wire) <= ctrlStatusAEADNonceLen+aead.Overhead() {
		return 0, "", false, 0, 0, nil, nil, false
	}
	padded, err := aead.Open(nil, wire[:ctrlStatusAEADNonceLen], wire[ctrlStatusAEADNonceLen:], aad)
	if err != nil || len(padded) < 2 {
		return 0, "", false, 0, 0, nil, nil, false
	}
	plainLen := int(binary.BigEndian.Uint16(padded[0:2]))
	if plainLen < 2 || 2+plainLen > len(padded) {
		return 0, "", false, 0, 0, nil, nil, false
	}
	var payload hostControlStatusWire
	if err := json.Unmarshal(padded[2:2+plainLen], &payload); err != nil || payload.V != 1 {
		return 0, "", false, 0, 0, nil, nil, false
	}
	out := make([]RemoteControllerInfo, 0, minInt(len(payload.S), maxReportedControllers))
	for _, c := range payload.S {
		if len(out) >= maxReportedControllers {
			break
		}
		proto := strings.ToLower(strings.TrimSpace(c.Protocol))
		if proto != "stream" && proto != "rdp" {
			proto = "stream"
		}
		out = append(out, RemoteControllerInfo{
			SessionID:   strings.TrimSpace(c.SessionID),
			ClientFP:    normalizeShortStatusFP(c.ClientFP),
			DeviceName:  SanitizeDeviceName(c.DeviceName),
			DeviceType:  strings.ToLower(strings.TrimSpace(c.DeviceType)),
			HostOS:      NormalizeHostOS(c.HostOS),
			Protocol:    proto,
			StartedAtMs: c.StartedAtMs,
		})
	}
	var deniedOut []string
	if len(payload.D) > 0 {
		deniedOut = make([]string, 0, len(payload.D))
		for _, fp := range payload.D {
			if clean := normalizeShortStatusFP(fp); clean != "" {
				deniedOut = append(deniedOut, clean)
			}
		}
	}
	sw, sh := payload.SW, payload.SH
	if sw <= 0 || sh <= 0 {
		sw, sh = 0, 0
	}
	return payload.G, NormalizeHostOS(payload.H), payload.U, sw, sh, out, deniedOut, true
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

type sessionKickReqWire struct {
	Action       string `json:"act"` // "kick"
	SessionID    string `json:"sid"` // "*" or specific sessionId
	ByDeviceName string `json:"by,omitempty"`
}

type sessionKickAckWire struct {
	Ok          bool                   `json:"ok"`
	KickedCount int                    `json:"kicked"`
	Controllers []RemoteControllerInfo `json:"s,omitempty"`
	Error       string                 `json:"err,omitempty"`
}

func sessionKickAAD(pkt *ControlPacket) []byte {
	return []byte(fmt.Sprintf(
		"%s|%s|%s|%s|%d|%s|%d",
		pkt.Type,
		pkt.Room,
		NormalizeFingerprint(pkt.CertFP),
		NormalizeFingerprint(pkt.PeerFP),
		pkt.Timestamp,
		pkt.Nonce,
		pkt.Seq,
	))
}

func canonicalSessionKickString(pkt *ControlPacket) string {
	return string(sessionKickAAD(pkt)) + "|" + pkt.E2EBlob
}

func deriveSessionKickAEAD(room, roomToken string) (cipher.AEAD, error) {
	if strings.TrimSpace(roomToken) == "" {
		return nil, errors.New("missing room token")
	}
	key := sha256.Sum256([]byte("ldq-session-kick-key-v1|" + room + "|" + roomToken))
	blk, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(blk)
}

func signSessionKickPeerPacket(pkt *ControlPacket, roomToken string) {
	key := deriveHMACKey("ldq-session-kick-peer", pkt.Room, roomToken)
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(canonicalSessionKickString(pkt)))
	pkt.PeerSig = hex.EncodeToString(mac.Sum(nil))
}

// VerifySessionKickPacket verifies end-to-end PeerSig authentication on MsgSessionKick / MsgSessionKickAck.
func VerifySessionKickPacket(pkt *ControlPacket, roomToken string) bool {
	if pkt == nil || pkt.PeerSig == "" || strings.TrimSpace(roomToken) == "" {
		return false
	}
	gotBytes, err := hex.DecodeString(pkt.PeerSig)
	if err != nil {
		return false
	}
	key := deriveHMACKey("ldq-session-kick-peer", pkt.Room, roomToken)
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(canonicalSessionKickString(pkt)))
	return hmac.Equal(mac.Sum(nil), gotBytes)
}

func sealSessionKickJSON(pkt *ControlPacket, roomToken string, body any) error {
	if pkt == nil {
		return errors.New("nil control packet")
	}
	aead, err := deriveSessionKickAEAD(pkt.Room, roomToken)
	if err != nil {
		return err
	}
	if pkt.Timestamp == 0 {
		pkt.Timestamp = time.Now().UnixMilli()
	}
	if pkt.Nonce == "" {
		pkt.Nonce = NewNonceHex()
	}
	plain, err := json.Marshal(body)
	if err != nil {
		return err
	}
	var nonce [ctrlStatusAEADNonceLen]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	ct := aead.Seal(nil, nonce[:], plain, sessionKickAAD(pkt))
	wire := make([]byte, ctrlStatusAEADNonceLen+len(ct))
	copy(wire[:ctrlStatusAEADNonceLen], nonce[:])
	copy(wire[ctrlStatusAEADNonceLen:], ct)
	encoded := base64.RawStdEncoding.EncodeToString(wire)
	if len(encoded) > maxE2EBlobLen {
		return errors.New("session kick payload too large")
	}
	pkt.E2EBlob = encoded
	signSessionKickPeerPacket(pkt, roomToken)
	return nil
}

func openSessionKickJSON(pkt *ControlPacket, roomToken string, out any) error {
	if pkt == nil {
		return errors.New("nil control packet")
	}
	if !VerifySessionKickPacket(pkt, roomToken) {
		return errors.New("session kick peer signature invalid")
	}
	if len(pkt.E2EBlob) == 0 || len(pkt.E2EBlob) > maxE2EBlobLen {
		return errors.New("invalid session kick payload size")
	}
	aead, err := deriveSessionKickAEAD(pkt.Room, roomToken)
	if err != nil {
		return err
	}
	wire, err := base64.RawStdEncoding.DecodeString(pkt.E2EBlob)
	if err != nil || len(wire) <= ctrlStatusAEADNonceLen+aead.Overhead() {
		return errors.New("invalid session kick ciphertext")
	}
	plain, err := aead.Open(nil, wire[:ctrlStatusAEADNonceLen], wire[ctrlStatusAEADNonceLen:], sessionKickAAD(pkt))
	if err != nil {
		return fmt.Errorf("decrypt session kick payload: %w", err)
	}
	return json.Unmarshal(plain, out)
}

func SealSessionKickRequest(pkt *ControlPacket, roomToken string, req sessionKickReqWire) error {
	req.ByDeviceName = SanitizeDeviceName(req.ByDeviceName)
	return sealSessionKickJSON(pkt, roomToken, req)
}

func OpenSessionKickRequest(pkt *ControlPacket, roomToken string) (sessionKickReqWire, error) {
	var req sessionKickReqWire
	err := openSessionKickJSON(pkt, roomToken, &req)
	if err != nil {
		return sessionKickReqWire{}, err
	}
	req.ByDeviceName = SanitizeDeviceName(req.ByDeviceName)
	return req, nil
}

func SealSessionKickAck(pkt *ControlPacket, roomToken string, ack sessionKickAckWire) error {
	return sealSessionKickJSON(pkt, roomToken, ack)
}

func OpenSessionKickAck(pkt *ControlPacket, roomToken string) (sessionKickAckWire, error) {
	var ack sessionKickAckWire
	err := openSessionKickJSON(pkt, roomToken, &ack)
	if err != nil {
		return sessionKickAckWire{}, err
	}
	return ack, nil
}

type KickRemoteSessionRequest struct {
	ServerAddr       string             `json:"serverAddr,omitempty"`
	RelayServers     []RelayServerEntry `json:"relayServers,omitempty"`
	Room             string             `json:"room"`
	Token            string             `json:"token"`
	ServerToken      string             `json:"serverToken,omitempty"`
	PeerFingerprint  string             `json:"peerFingerprint"`
	IdentityDir      string             `json:"identityDir,omitempty"`
	SessionID        string             `json:"sessionId,omitempty"`
	DeviceName       string             `json:"deviceName,omitempty"`
	BindIP           string             `json:"bindIP,omitempty"`
	LanDiscoveryPort int                `json:"lanDiscoveryPort,omitempty"`
}

type KickRemoteSessionResult struct {
	KickedCount int                    `json:"kickedCount"`
	Controllers []RemoteControllerInfo `json:"controllers,omitempty"`
}

// KickRemoteSession asks a remote Windows host (over LAN and/or relay signaling) to terminate
// one specific controller session or all active controllers ("*"), authenticated end-to-end
// using the client's pinned identity + room token.
func KickRemoteSession(parentCtx context.Context, req KickRemoteSessionRequest) (KickRemoteSessionResult, error) {
	room := strings.TrimSpace(req.Room)
	if room == "" {
		room = "win-pc"
	}
	tok := strings.TrimSpace(req.Token)
	if tok == "" {
		return KickRemoteSessionResult{}, errors.New("缺少房间连接密钥，无法发起远程断开")
	}
	hostFP := NormalizeFingerprint(req.PeerFingerprint)
	if len(hostFP) != 64 {
		return KickRemoteSessionResult{}, errors.New("主机证书指纹缺失，请先完成配对或探测主机")
	}
	dir := strings.TrimSpace(req.IdentityDir)
	if dir == "" {
		dir = DefaultStateDir()
	}
	id, err := LoadOrCreateIdentity(filepath.Join(dir, "client_identity.json"), "ldq-rdp-client")
	if err != nil {
		return KickRemoteSessionResult{}, fmt.Errorf("加载客户端身份失败: %w", err)
	}
	targetSID := strings.TrimSpace(req.SessionID)
	if targetSID == "" {
		targetSID = "*"
	}

	if parentCtx == nil {
		parentCtx = context.Background()
	}
	ctx, cancel := context.WithTimeout(parentCtx, 2500*time.Millisecond)
	defer cancel()

	effRelays := ResolveEffectiveRelayEntries(req.RelayServers, req.ServerAddr, req.ServerToken, tok, 34880)
	var srvAddrs []*net.UDPAddr
	srvSecrets := make(map[string]string)
	if len(effRelays) > 0 {
		srv4, srv6, _, _, resolvedSecrets, rErr := resolveRelayServerEndpointsOrdered(ctx, effRelays, 34880)
		srvAddrs = append(append([]*net.UDPAddr(nil), srv4...), srv6...)
		if resolvedSecrets != nil {
			srvSecrets = resolvedSecrets
		}
		if len(srvAddrs) == 0 && req.LanDiscoveryPort < 0 && rErr != nil {
			return KickRemoteSessionResult{}, rErr
		}
	}

	lanPort := req.LanDiscoveryPort
	lanEnabled := lanPort >= 0
	bindIP := strings.TrimSpace(req.BindIP)
	if lanEnabled && lanPort == 0 {
		if bindIP == "127.0.0.1" {
			lanEnabled = false
		} else {
			lanPort = LanPairDiscoveryPort
		}
	}
	var lanTargets []*net.UDPAddr
	if lanEnabled {
		lanTargets = collectBroadcastTargets(lanPort, bindIP)
	}
	if len(srvAddrs) == 0 && len(lanTargets) == 0 {
		return KickRemoteSessionResult{}, errors.New("未找到可用的中继服务器或局域网广播目标")
	}

	sawLoopback := bindIP == "127.0.0.1"
	sawNonLoopback := bindIP != "" && bindIP != "127.0.0.1"
	hasV4 := lanEnabled
	hasV6 := false
	for _, sa := range srvAddrs {
		if sa == nil {
			continue
		}
		if sa.IP.IsLoopback() {
			sawLoopback = true
		} else {
			sawNonLoopback = true
		}
		if addrFamily(sa) == "v6" {
			hasV6 = true
		} else {
			hasV4 = true
		}
	}
	dsBind := ""
	if sawLoopback && !sawNonLoopback {
		dsBind = "127.0.0.1"
	} else if !hasV4 {
		hasV4 = true
	}

	ds, err := newDualStackTransport(dsBind, hasV4, hasV6)
	if err != nil {
		return KickRemoteSessionResult{}, err
	}
	defer ds.close()
	lanDS, _ := newAndroidWifiCompanionTransport(dsBind, hasV4, false)
	if lanDS != nil {
		defer lanDS.close()
	}

	seq := 70001
	var bseq [2]byte
	if _, rErr := rand.Read(bseq[:]); rErr == nil {
		seq = 10000 + int(binary.BigEndian.Uint16(bseq[:]))
	}

	var (
		resOnce sync.Once
		resCh   = make(chan KickRemoteSessionResult, 1)
		errRes  error
		replay  = NewReplayGuard()
	)
	onPacket := func(raw []byte, _ *net.UDPAddr, _ string) {
		if !isControlPacket(raw) {
			return
		}
		ackPkt, decErr := decodeControlPacket(raw)
		if decErr != nil || ackPkt.Type != MsgSessionKickAck {
			return
		}
		if ackPkt.Room != room || ackPkt.Seq != seq {
			return
		}
		if NormalizeFingerprint(ackPkt.CertFP) != hostFP || NormalizeFingerprint(ackPkt.PeerFP) != id.Fingerprint {
			return
		}
		if replay.ValidateFreshness(ackPkt.Timestamp, ackPkt.Nonce) != nil {
			return
		}
		ack, oErr := OpenSessionKickAck(&ackPkt, tok)
		if oErr != nil {
			return
		}
		if replay.CheckAndRecord("kickack:"+hostFP, ackPkt.Timestamp, ackPkt.Nonce) != nil {
			return
		}
		resOnce.Do(func() {
			if !ack.Ok {
				errMsg := strings.TrimSpace(ack.Error)
				if errMsg == "" {
					errMsg = "远程断开操作被主机拒绝"
				}
				errRes = errors.New(errMsg)
			}
			resCh <- KickRemoteSessionResult{
				KickedCount: ack.KickedCount,
				Controllers: ack.Controllers,
			}
		})
	}

	ds.startControlLoops(ctx, onPacket)
	if lanDS != nil {
		lanDS.startControlLoops(ctx, onPacket)
	}

	sendRound := func() {
		roundPkt := ControlPacket{
			Type:   MsgSessionKick,
			Room:   room,
			Role:   "client",
			CertFP: id.Fingerprint,
			PeerFP: hostFP,
			Seq:    seq,
		}
		if err := SealSessionKickRequest(&roundPkt, tok, sessionKickReqWire{
			Action:       "kick",
			SessionID:    targetSID,
			ByDeviceName: req.DeviceName,
		}); err != nil {
			return
		}
		lanSender := ds
		if lanDS.hasV4() {
			lanSender = lanDS
		}
		for _, bt := range lanTargets {
			lanPkt := roundPkt
			lanPkt.Sig = ""
			_ = lanSender.writeControl(lanPkt, bt)
		}
		for _, sa := range srvAddrs {
			if sa == nil {
				continue
			}
			srvPkt := roundPkt
			srvPkt.Sig = ""
			signServerControlPacket(&srvPkt, srvSecrets[sa.String()])
			_ = ds.writeControl(srvPkt, sa)
		}
	}

	sendRound()
	retryTicker := time.NewTicker(450 * time.Millisecond)
	defer retryTicker.Stop()

	for {
		select {
		case res := <-resCh:
			if errRes != nil {
				return KickRemoteSessionResult{}, errRes
			}
			return res, nil
		case <-ctx.Done():
			return KickRemoteSessionResult{}, errors.New("等待主机响应远程断开超时")
		case <-retryTicker.C:
			sendRound()
		}
	}
}
