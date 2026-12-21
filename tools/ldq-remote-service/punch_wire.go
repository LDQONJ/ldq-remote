package tunnel

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"time"
)

const (
	wireCapEncPunchV2 = "e2"
	wireCapALPNV2     = "a2"
	currentWireCaps   = wireCapEncPunchV2 + "," + wireCapALPNV2

	encPunchVersion       byte = 2
	encPunchTypePing      byte = 1
	encPunchTypePong      byte = 2
	encPunchFlagAgg       byte = 1 << 0
	encPunchFlagRoleHost  byte = 1 << 1
	encPunchFlagModeRelay byte = 1 << 2

	encPunchHeaderBytes   = 1
	encPunchNonceBytes    = 12
	encPunchTagBytes      = 16
	encPunchFixedPTBytes  = 57 // [1B ver][1B type][1B flags][1B route][4B seq][8B sentNs][8B tsMs][32B rawFP][1B pidLen]
	encPunchMaxPIDBytes   = 32
	encPunchMinWireBytes  = encPunchHeaderBytes + encPunchNonceBytes + encPunchFixedPTBytes + encPunchTagBytes
	encPunchMaxWireBytes  = encPunchMinWireBytes + encPunchMaxPIDBytes
	encPunchKeyCacheLimit = 128
)

var (
	encPunchCacheMu sync.Mutex
	encPunchCache   = make(map[string]cipher.AEAD)
)

func hasWireCap(caps, flag string) bool {
	if caps == "" || flag == "" {
		return false
	}
	for _, part := range strings.Split(caps, ",") {
		if strings.EqualFold(strings.TrimSpace(part), flag) {
			return true
		}
	}
	return false
}

func encPunchAEADFor(purpose, room, secret string) (cipher.AEAD, error) {
	if purpose == "" {
		purpose = "ldq-punch"
	}
	cacheKey := purpose + "\x00" + room + "\x00" + secret
	encPunchCacheMu.Lock()
	if aead, ok := encPunchCache[cacheKey]; ok {
		encPunchCacheMu.Unlock()
		return aead, nil
	}
	encPunchCacheMu.Unlock()

	key := sha256.Sum256([]byte("ldq-p2p-enc-v2|" + purpose + "|" + room + "|" + secret))
	blk, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(blk)
	if err != nil {
		return nil, err
	}
	encPunchCacheMu.Lock()
	if len(encPunchCache) >= encPunchKeyCacheLimit {
		for k := range encPunchCache {
			delete(encPunchCache, k)
			break
		}
	}
	encPunchCache[cacheKey] = aead
	encPunchCacheMu.Unlock()
	return aead, nil
}

func routeKindToByte(kind string) byte {
	switch kind {
	case RouteLanV4:
		return 1
	case RouteLanV6:
		return 2
	case RouteP2PV4:
		return 3
	case RouteP2PV6:
		return 4
	case RouteOverlayV4:
		return 5
	case RouteOverlayV6:
		return 6
	case RouteRelayV4:
		return 7
	case RouteRelayV6:
		return 8
	default:
		return 0
	}
}

func byteToRouteKind(code byte) string {
	switch code {
	case 1:
		return RouteLanV4
	case 2:
		return RouteLanV6
	case 3:
		return RouteP2PV4
	case 4:
		return RouteP2PV6
	case 5:
		return RouteOverlayV4
	case 6:
		return RouteOverlayV6
	case 7:
		return RouteRelayV4
	case 8:
		return RouteRelayV6
	default:
		return ""
	}
}

// isCandidateEncryptedPunchPacket reports whether raw could be an AES-GCM encrypted v2
// peer-to-peer punch datagram (no ASCII magic, QUIC Fixed Bit 0x40 and Long Header 0x80 clear,
// and non-overlapping with legacy control, media, relay-mux, and STUN packets).
func isCandidateEncryptedPunchPacket(raw []byte) bool {
	if len(raw) < encPunchMinWireBytes || len(raw) > encPunchMaxWireBytes {
		return false
	}
	b0 := raw[0]
	if b0 < 0x02 || (b0&0xC0) != 0 {
		return false
	}
	return !isControlPacket(raw) && !isMediaPacket(raw) && !isRelayMuxPacket(raw)
}

func encodeEncryptedPunchPacket(pkt ControlPacket, purpose, secret string) ([]byte, error) {
	var msgType byte
	switch pkt.Type {
	case MsgPunchPing:
		msgType = encPunchTypePing
	case MsgPunchPong:
		msgType = encPunchTypePong
	default:
		return nil, errors.New("unsupported encrypted punch message type")
	}
	fpBytes, err := hex.DecodeString(NormalizeFingerprint(pkt.CertFP))
	if err != nil || len(fpBytes) != 32 {
		return nil, errors.New("invalid cert fingerprint for encrypted punch")
	}
	aead, err := encPunchAEADFor(purpose, pkt.Room, secret)
	if err != nil {
		return nil, err
	}
	pid := sanitizePunchID(pkt.PunchID)
	if len(pid) > encPunchMaxPIDBytes {
		pid = pid[:encPunchMaxPIDBytes]
	}
	tsMs := pkt.Timestamp
	if tsMs == 0 {
		tsMs = time.Now().UnixMilli()
	}
	var flags byte
	if pkt.AggressivePunch {
		flags |= encPunchFlagAgg
	}
	if pkt.Role == "host" {
		flags |= encPunchFlagRoleHost
	}
	if pkt.Mode == ModeRelay {
		flags |= encPunchFlagModeRelay
	}

	var pt [encPunchFixedPTBytes + encPunchMaxPIDBytes]byte
	pt[0] = encPunchVersion
	pt[1] = msgType
	pt[2] = flags
	pt[3] = routeKindToByte(pkt.ProbeRoute)
	binary.BigEndian.PutUint32(pt[4:8], uint32(pkt.Seq))
	binary.BigEndian.PutUint64(pt[8:16], uint64(pkt.SentNs))
	binary.BigEndian.PutUint64(pt[16:24], uint64(tsMs))
	copy(pt[24:56], fpBytes)
	pt[56] = byte(len(pid))
	copy(pt[57:], pid)
	ptSlice := pt[:encPunchFixedPTBytes+len(pid)]

	var rnd [1 + encPunchNonceBytes]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return nil, err
	}
	header := (rnd[0] % 62) + 2 // [0x02..0x3F], clearing 0x80 and 0x40
	out := make([]byte, encPunchHeaderBytes+encPunchNonceBytes, encPunchHeaderBytes+encPunchNonceBytes+len(ptSlice)+encPunchTagBytes)
	out[0] = header
	copy(out[1:13], rnd[1:13])
	out = aead.Seal(out, out[1:13], ptSlice, out[0:1])
	return out, nil
}

func decodeEncryptedPunchPacket(raw []byte, room, purpose, secret string) (ControlPacket, bool) {
	if !isCandidateEncryptedPunchPacket(raw) || room == "" || secret == "" {
		return ControlPacket{}, false
	}
	aead, err := encPunchAEADFor(purpose, room, secret)
	if err != nil {
		return ControlPacket{}, false
	}
	pt, err := aead.Open(nil, raw[1:13], raw[13:], raw[0:1])
	if err != nil || len(pt) < encPunchFixedPTBytes || pt[0] != encPunchVersion {
		return ControlPacket{}, false
	}
	pidLen := int(pt[56])
	if pidLen > encPunchMaxPIDBytes || len(pt) != encPunchFixedPTBytes+pidLen {
		return ControlPacket{}, false
	}
	var msgType MsgType
	switch pt[1] {
	case encPunchTypePing:
		msgType = MsgPunchPing
	case encPunchTypePong:
		msgType = MsgPunchPong
	default:
		return ControlPacket{}, false
	}
	flags := pt[2]
	role := "client"
	if (flags & encPunchFlagRoleHost) != 0 {
		role = "host"
	}
	mode := ModeP2P
	if (flags & encPunchFlagModeRelay) != 0 {
		mode = ModeRelay
	}
	return ControlPacket{
		Type:            msgType,
		Room:            room,
		Role:            role,
		Mode:            mode,
		ProbeRoute:      byteToRouteKind(pt[3]),
		CertFP:          strings.ToUpper(hex.EncodeToString(pt[24:56])),
		Seq:             int(binary.BigEndian.Uint32(pt[4:8])),
		SentNs:          int64(binary.BigEndian.Uint64(pt[8:16])),
		Timestamp:       int64(binary.BigEndian.Uint64(pt[16:24])),
		Nonce:           hex.EncodeToString(raw[1:13]),
		AggressivePunch: (flags & encPunchFlagAgg) != 0,
		PunchID:         string(pt[57 : 57+pidLen]),
		WireCaps:        currentWireCaps,
	}, true
}

func encodePunchPacketCompat(pkt ControlPacket, purpose, secret string, encrypted bool) ([]byte, error) {
	if encrypted && pkt.Mode != ModeRelay && secret != "" {
		if raw, err := encodeEncryptedPunchPacket(pkt, purpose, secret); err == nil {
			return raw, nil
		}
	}
	if pkt.Sig == "" {
		SignControlPacket(&pkt, purpose, secret)
	}
	return encodeControlPacket(pkt)
}

// decodePunchPacketCompat decodes either an AES-GCM encrypted v2 punch packet or a legacy
// 0x1D LDQ JSON punch packet, authenticating against room, expectedNormFP, purpose, and secret.
func decodePunchPacketCompat(raw []byte, room, expectedNormFP, purpose, secret string) (pkt ControlPacket, isEnc bool, ok bool) {
	if purpose == "" {
		purpose = "ldq-punch"
	}
	if isControlPacket(raw) {
		p, decErr := decodeControlPacket(raw)
		if decErr != nil || p.Room != room {
			return ControlPacket{}, false, false
		}
		if p.Type != MsgPunchPing && p.Type != MsgPunchPong {
			return ControlPacket{}, false, false
		}
		if expectedNormFP != "" && NormalizeFingerprint(p.CertFP) != expectedNormFP {
			return ControlPacket{}, false, false
		}
		if !VerifyControlHMAC(&p, purpose, secret) {
			return ControlPacket{}, false, false
		}
		return p, false, true
	}
	p, decOK := decodeEncryptedPunchPacket(raw, room, purpose, secret)
	if !decOK {
		return ControlPacket{}, false, false
	}
	if expectedNormFP != "" && NormalizeFingerprint(p.CertFP) != expectedNormFP {
		return ControlPacket{}, false, false
	}
	return p, true, true
}
