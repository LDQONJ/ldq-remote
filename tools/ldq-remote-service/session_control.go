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
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	maxCtrlStatusBlobLen           = 1400
	defaultMaxSealedCtrlStatusBlob = 920
	maxE2EBlobLen                  = 1200
	ctrlStatusMinBucketBytes       = 256
	ctrlStatusBucketBytes          = 128
	maxReportedControllers         = 6
	ctrlStatusAEADNonceLen         = 12
)

type revokedClientWire struct {
	F string `json:"f"`
	T int64  `json:"t"`
}

type hostControlStatusWire struct {
	V  uint8                  `json:"v"`
	G  uint64                 `json:"g"`
	H  string                 `json:"hos,omitempty"`
	HD bool                   `json:"hd,omitempty"`
	U  bool                   `json:"u,omitempty"`
	SW int                    `json:"sw,omitempty"`
	SH int                    `json:"sh,omitempty"`
	ED bool                   `json:"ed,omitempty"`
	HE []string               `json:"he,omitempty"`
	S  []RemoteControllerInfo `json:"s"`
	D  []string               `json:"d,omitempty"`
	ID []string               `json:"id,omitempty"`
	TA []string               `json:"ta,omitempty"`
	R  []revokedClientWire    `json:"r,omitempty"`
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
	return SealHostControlStatusFullWithScreenDeniedAndRevoked(room, hostFP, roomToken, gen, hostOS, updating, screenW, screenH, controllers, deniedShortFPs, nil)
}

func ctrlStatusWireFits(plainLen int) bool {
	return ctrlStatusWireFitsLimit(plainLen, maxCtrlStatusBlobLen)
}

func ctrlStatusBucketLen(plainLen int) int {
	totalLen := 2 + plainLen
	if totalLen <= ctrlStatusMinBucketBytes {
		return ctrlStatusMinBucketBytes
	}
	return ((totalLen + ctrlStatusBucketBytes - 1) / ctrlStatusBucketBytes) * ctrlStatusBucketBytes
}

func ctrlStatusWireFitsLimit(plainLen, maxBlobLen int) bool {
	if maxBlobLen <= 0 || maxBlobLen > maxCtrlStatusBlobLen {
		maxBlobLen = maxCtrlStatusBlobLen
	}
	bucketLen := ctrlStatusBucketLen(plainLen)
	return base64.RawStdEncoding.EncodedLen(ctrlStatusAEADNonceLen+bucketLen+16) <= maxBlobLen
}

// SealHostControlStatusFullWithScreenDeniedAndRevoked end-to-end encrypts host OS metadata, shutdown-updating status,
// physical screen dimensions, active controller list, denied client short fingerprints, and unpair tombstones.
func SealHostControlStatusFullWithScreenDeniedAndRevoked(room, hostFP, roomToken string, gen uint64, hostOS string, updating bool, screenW, screenH int, controllers []RemoteControllerInfo, deniedShortFPs []string, revoked []RevokedClientRecord) string {
	return SealHostControlStatusFullWithScreenDeniedIdleAndRevoked(room, hostFP, roomToken, gen, hostOS, updating, screenW, screenH, controllers, deniedShortFPs, nil, revoked)
}

// SealHostControlStatusFullWithScreenDeniedIdleAndRevoked end-to-end encrypts host OS metadata, shutdown-updating status,
// physical screen dimensions, active controller list, denied client short fingerprints, idle file/port denied short fingerprints, and unpair tombstones.
func SealHostControlStatusFullWithScreenDeniedIdleAndRevoked(room, hostFP, roomToken string, gen uint64, hostOS string, updating bool, screenW, screenH int, controllers []RemoteControllerInfo, deniedShortFPs []string, idleDeniedShortFPs []string, revoked []RevokedClientRecord) string {
	return SealHostControlStatusFullWithEncoders(room, hostFP, roomToken, gen, hostOS, updating, screenW, screenH, controllers, deniedShortFPs, idleDeniedShortFPs, revoked, VideoEncoderCapabilities{})
}

// SealHostControlStatusFullWithEncoders extends SealHostControlStatusFullWithScreenDeniedIdleAndRevoked with compact host video encoder capabilities.
func SealHostControlStatusFullWithEncoders(room, hostFP, roomToken string, gen uint64, hostOS string, updating bool, screenW, screenH int, controllers []RemoteControllerInfo, deniedShortFPs []string, idleDeniedShortFPs []string, revoked []RevokedClientRecord, encCaps VideoEncoderCapabilities) string {
	return SealHostControlStatusFullWithEncodersAndTerminal(room, hostFP, roomToken, gen, hostOS, updating, screenW, screenH, controllers, deniedShortFPs, idleDeniedShortFPs, nil, revoked, encCaps)
}

// SealHostControlStatusFullWithEncodersAndTerminal extends SealHostControlStatusFullWithEncoders with
// idle remote terminal allowed client short fingerprints.
func SealHostControlStatusFullWithEncodersAndTerminal(room, hostFP, roomToken string, gen uint64, hostOS string, updating bool, screenW, screenH int, controllers []RemoteControllerInfo, deniedShortFPs []string, idleDeniedShortFPs []string, idleTerminalAllowedShortFPs []string, revoked []RevokedClientRecord, encCaps VideoEncoderCapabilities) string {
	return sealHostControlStatusWithLimit(room, hostFP, roomToken, gen, hostOS, updating, screenW, screenH, controllers, deniedShortFPs, idleDeniedShortFPs, idleTerminalAllowedShortFPs, revoked, encCaps, defaultMaxSealedCtrlStatusBlob)
}

func sealHostControlStatusWithLimit(room, hostFP, roomToken string, gen uint64, hostOS string, updating bool, screenW, screenH int, controllers []RemoteControllerInfo, deniedShortFPs []string, idleDeniedShortFPs []string, idleTerminalAllowedShortFPs []string, revoked []RevokedClientRecord, encCaps VideoEncoderCapabilities, maxBlobLen int) string {
	return sealHostControlStatusWithCapabilitiesLimit(room, hostFP, roomToken, gen, hostOS, false, updating, screenW, screenH, controllers, deniedShortFPs, idleDeniedShortFPs, idleTerminalAllowedShortFPs, revoked, encCaps, maxBlobLen)
}

func sealHostControlStatusWithCapabilitiesLimit(room, hostFP, roomToken string, gen uint64, hostOS string, headless bool, updating bool, screenW, screenH int, controllers []RemoteControllerInfo, deniedShortFPs []string, idleDeniedShortFPs []string, idleTerminalAllowedShortFPs []string, revoked []RevokedClientRecord, encCaps VideoEncoderCapabilities, maxBlobLen int) string {
	if maxBlobLen <= 0 {
		return ""
	}
	if maxBlobLen > maxCtrlStatusBlobLen {
		maxBlobLen = maxCtrlStatusBlobLen
	}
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
	var cleanIdleDenied []string
	if len(idleDeniedShortFPs) > 0 {
		seen := make(map[string]struct{}, len(idleDeniedShortFPs))
		cleanIdleDenied = make([]string, 0, len(idleDeniedShortFPs))
		for _, fp := range idleDeniedShortFPs {
			shortFP := normalizeShortStatusFP(fp)
			if shortFP == "" {
				continue
			}
			if _, ok := seen[shortFP]; ok {
				continue
			}
			seen[shortFP] = struct{}{}
			cleanIdleDenied = append(cleanIdleDenied, shortFP)
		}
	}
	var cleanIdleTermAllowed []string
	if len(idleTerminalAllowedShortFPs) > 0 {
		seen := make(map[string]struct{}, len(idleTerminalAllowedShortFPs))
		cleanIdleTermAllowed = make([]string, 0, len(idleTerminalAllowedShortFPs))
		for _, fp := range idleTerminalAllowedShortFPs {
			shortFP := normalizeShortStatusFP(fp)
			if shortFP == "" {
				continue
			}
			if _, ok := seen[shortFP]; ok {
				continue
			}
			seen[shortFP] = struct{}{}
			cleanIdleTermAllowed = append(cleanIdleTermAllowed, shortFP)
		}
	}
	var cleanRevoked []revokedClientWire
	if len(revoked) > 0 {
		byShort := make(map[string]int64, len(revoked))
		for _, rec := range revoked {
			shortFP := normalizeShortStatusFP(rec.Fingerprint)
			if shortFP == "" || rec.UnpairedAtMs <= 0 {
				continue
			}
			if prev, ok := byShort[shortFP]; !ok || rec.UnpairedAtMs > prev {
				byShort[shortFP] = rec.UnpairedAtMs
			}
		}
		if len(byShort) > 0 {
			cleanRevoked = make([]revokedClientWire, 0, len(byShort))
			for shortFP, ts := range byShort {
				cleanRevoked = append(cleanRevoked, revokedClientWire{F: shortFP, T: ts})
			}
			sort.Slice(cleanRevoked, func(i, j int) bool {
				if cleanRevoked[i].T != cleanRevoked[j].T {
					return cleanRevoked[i].T > cleanRevoked[j].T
				}
				return cleanRevoked[i].F < cleanRevoked[j].F
			})
		}
	}

	encDetected, encEntries := encodeCtrlStatusEncoders(encCaps)

	marshalWire := func(ctrls []RemoteControllerInfo, denied []string, idleDenied []string, idleTermAllowed []string, rev []revokedClientWire, ed bool, he []string) ([]byte, error) {
		return json.Marshal(hostControlStatusWire{
			V:  1,
			G:  gen,
			H:  normHostOS,
			HD: headless,
			U:  updating,
			SW: screenW,
			SH: screenH,
			ED: ed,
			HE: he,
			S:  ctrls,
			D:  denied,
			ID: idleDenied,
			TA: idleTermAllowed,
			R:  rev,
		})
	}
	rawJSON, err := marshalWire(trimmed, cleanDenied, cleanIdleDenied, cleanIdleTermAllowed, cleanRevoked, encDetected, encEntries)
	if err != nil {
		return ""
	}
	fits := func(n int) bool { return ctrlStatusWireFitsLimit(n, maxBlobLen) }
	for !fits(len(rawJSON)) && len(encEntries) > 0 {
		encEntries = encEntries[:len(encEntries)-1]
		rawJSON, err = marshalWire(trimmed, cleanDenied, cleanIdleDenied, cleanIdleTermAllowed, cleanRevoked, encDetected, encEntries)
		if err != nil {
			return ""
		}
	}
	if !fits(len(rawJSON)) && encDetected {
		encDetected = false
		encEntries = nil
		rawJSON, err = marshalWire(trimmed, cleanDenied, cleanIdleDenied, cleanIdleTermAllowed, cleanRevoked, encDetected, encEntries)
		if err != nil {
			return ""
		}
	}
	// Drop oldest unpair tombstones (sorted newest-first) before shedding live controller state or permission lists.
	for !fits(len(rawJSON)) && len(cleanRevoked) > 0 {
		cleanRevoked = cleanRevoked[:len(cleanRevoked)-1]
		rawJSON, err = marshalWire(trimmed, cleanDenied, cleanIdleDenied, cleanIdleTermAllowed, cleanRevoked, encDetected, encEntries)
		if err != nil {
			return ""
		}
	}
	for !fits(len(rawJSON)) && len(trimmed) > 0 {
		trimmed = trimmed[:len(trimmed)-1]
		rawJSON, err = marshalWire(trimmed, cleanDenied, cleanIdleDenied, cleanIdleTermAllowed, cleanRevoked, encDetected, encEntries)
		if err != nil {
			return ""
		}
	}
	for !fits(len(rawJSON)) && len(cleanIdleTermAllowed) > 0 {
		cleanIdleTermAllowed = cleanIdleTermAllowed[:len(cleanIdleTermAllowed)-1]
		rawJSON, err = marshalWire(trimmed, cleanDenied, cleanIdleDenied, cleanIdleTermAllowed, cleanRevoked, encDetected, encEntries)
		if err != nil {
			return ""
		}
	}
	for !fits(len(rawJSON)) && len(cleanIdleDenied) > 0 {
		cleanIdleDenied = cleanIdleDenied[:len(cleanIdleDenied)-1]
		rawJSON, err = marshalWire(trimmed, cleanDenied, cleanIdleDenied, cleanIdleTermAllowed, cleanRevoked, encDetected, encEntries)
		if err != nil {
			return ""
		}
	}
	for !fits(len(rawJSON)) && len(cleanDenied) > 0 {
		cleanDenied = cleanDenied[:len(cleanDenied)-1]
		rawJSON, err = marshalWire(trimmed, cleanDenied, cleanIdleDenied, cleanIdleTermAllowed, cleanRevoked, encDetected, encEntries)
		if err != nil {
			return ""
		}
	}

	plainLen := len(rawJSON)
	bucketLen := ctrlStatusBucketLen(plainLen)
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
	if len(encoded) > maxBlobLen {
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
	g, hos, upd, sw, sh, ctrls, denied, _, decOk := OpenHostControlStatusFullWithScreenDeniedAndRevoked(room, hostFP, roomToken, blob)
	return g, hos, upd, sw, sh, ctrls, denied, decOk
}

// OpenHostControlStatusFullWithScreenDeniedAndRevoked decrypts an opaque CtrlStatusBlob and returns host metadata,
// screen dimensions, active controllers, denied client short fingerprints, and unpair tombstones.
func OpenHostControlStatusFullWithScreenDeniedAndRevoked(room, hostFP, roomToken, blob string) (gen uint64, hostOS string, updating bool, screenW int, screenH int, controllers []RemoteControllerInfo, deniedShortFPs []string, revoked []RevokedClientRecord, ok bool) {
	g, hos, upd, sw, sh, ctrls, denied, _, rev, decOk := OpenHostControlStatusFullWithScreenDeniedIdleAndRevoked(room, hostFP, roomToken, blob)
	return g, hos, upd, sw, sh, ctrls, denied, rev, decOk
}

// OpenHostControlStatusFullWithScreenDeniedIdleAndRevoked decrypts an opaque CtrlStatusBlob and returns host metadata,
// screen dimensions, active controllers, denied client short fingerprints, idle file/port denied short fingerprints, and unpair tombstones.
func OpenHostControlStatusFullWithScreenDeniedIdleAndRevoked(room, hostFP, roomToken, blob string) (gen uint64, hostOS string, updating bool, screenW int, screenH int, controllers []RemoteControllerInfo, deniedShortFPs []string, idleDeniedShortFPs []string, revoked []RevokedClientRecord, ok bool) {
	g, hos, upd, sw, sh, ctrls, denied, idleDenied, rev, _, decOk := OpenHostControlStatusFullWithEncoders(room, hostFP, roomToken, blob)
	return g, hos, upd, sw, sh, ctrls, denied, idleDenied, rev, decOk
}

// OpenHostControlStatusFullWithEncoders decrypts an opaque CtrlStatusBlob including compact host video encoder capabilities.
func OpenHostControlStatusFullWithEncoders(room, hostFP, roomToken, blob string) (gen uint64, hostOS string, updating bool, screenW int, screenH int, controllers []RemoteControllerInfo, deniedShortFPs []string, idleDeniedShortFPs []string, revoked []RevokedClientRecord, encCaps VideoEncoderCapabilities, ok bool) {
	g, hos, upd, sw, sh, ctrls, denied, idleDenied, _, rev, caps, decOk := OpenHostControlStatusFullWithEncodersAndTerminal(room, hostFP, roomToken, blob)
	return g, hos, upd, sw, sh, ctrls, denied, idleDenied, rev, caps, decOk
}

// OpenHostControlStatusFullWithEncodersAndTerminal decrypts an opaque CtrlStatusBlob including encoder caps and idle terminal allowlist.
func OpenHostControlStatusFullWithEncodersAndTerminal(room, hostFP, roomToken, blob string) (gen uint64, hostOS string, updating bool, screenW int, screenH int, controllers []RemoteControllerInfo, deniedShortFPs []string, idleDeniedShortFPs []string, idleTerminalAllowedShortFPs []string, revoked []RevokedClientRecord, encCaps VideoEncoderCapabilities, ok bool) {
	g, hos, _, upd, sw, sh, ctrls, denied, idleDenied, idleTerm, rev, caps, decOk := OpenHostControlStatusFullWithCapabilities(room, hostFP, roomToken, blob)
	return g, hos, upd, sw, sh, ctrls, denied, idleDenied, idleTerm, rev, caps, decOk
}

// OpenHostControlStatusFullWithCapabilities decrypts an opaque CtrlStatusBlob including headless capability, encoder caps, and idle terminal allowlist.
func OpenHostControlStatusFullWithCapabilities(room, hostFP, roomToken, blob string) (gen uint64, hostOS string, headless bool, updating bool, screenW int, screenH int, controllers []RemoteControllerInfo, deniedShortFPs []string, idleDeniedShortFPs []string, idleTerminalAllowedShortFPs []string, revoked []RevokedClientRecord, encCaps VideoEncoderCapabilities, ok bool) {
	if len(blob) == 0 || len(blob) > maxCtrlStatusBlobLen {
		return 0, "", false, false, 0, 0, nil, nil, nil, nil, nil, VideoEncoderCapabilities{}, false
	}
	aead, aad, err := deriveCtrlStatusAEAD(room, hostFP, roomToken)
	if err != nil {
		return 0, "", false, false, 0, 0, nil, nil, nil, nil, nil, VideoEncoderCapabilities{}, false
	}
	wire, err := base64.RawStdEncoding.Strict().DecodeString(blob)
	if err != nil || len(wire) <= ctrlStatusAEADNonceLen+aead.Overhead() {
		return 0, "", false, false, 0, 0, nil, nil, nil, nil, nil, VideoEncoderCapabilities{}, false
	}
	padded, err := aead.Open(nil, wire[:ctrlStatusAEADNonceLen], wire[ctrlStatusAEADNonceLen:], aad)
	if err != nil || len(padded) < 2 {
		return 0, "", false, false, 0, 0, nil, nil, nil, nil, nil, VideoEncoderCapabilities{}, false
	}
	plainLen := int(binary.BigEndian.Uint16(padded[0:2]))
	if plainLen < 2 || 2+plainLen > len(padded) {
		return 0, "", false, false, 0, 0, nil, nil, nil, nil, nil, VideoEncoderCapabilities{}, false
	}
	var payload hostControlStatusWire
	if err := json.Unmarshal(padded[2:2+plainLen], &payload); err != nil || payload.V != 1 {
		return 0, "", false, false, 0, 0, nil, nil, nil, nil, nil, VideoEncoderCapabilities{}, false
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
	var idleDeniedOut []string
	if len(payload.ID) > 0 {
		idleDeniedOut = make([]string, 0, len(payload.ID))
		for _, fp := range payload.ID {
			if clean := normalizeShortStatusFP(fp); clean != "" {
				idleDeniedOut = append(idleDeniedOut, clean)
			}
		}
	}
	var idleTermAllowedOut []string
	if len(payload.TA) > 0 {
		idleTermAllowedOut = make([]string, 0, len(payload.TA))
		for _, fp := range payload.TA {
			if clean := normalizeShortStatusFP(fp); clean != "" {
				idleTermAllowedOut = append(idleTermAllowedOut, clean)
			}
		}
	}
	var revokedOut []RevokedClientRecord
	if len(payload.R) > 0 {
		revokedOut = make([]RevokedClientRecord, 0, len(payload.R))
		for _, rev := range payload.R {
			cleanFP := normalizeShortStatusFP(rev.F)
			if cleanFP != "" && rev.T > 0 {
				revokedOut = append(revokedOut, RevokedClientRecord{
					Fingerprint:  cleanFP,
					UnpairedAtMs: rev.T,
				})
			}
		}
	}
	sw, sh := payload.SW, payload.SH
	if sw <= 0 || sh <= 0 {
		sw, sh = 0, 0
	}
	normOS := NormalizeHostOS(payload.H)
	decodedEnc := decodeCtrlStatusEncoders(payload.ED, payload.HE, normOS)
	return payload.G, normOS, payload.HD, payload.U, sw, sh, out, deniedOut, idleDeniedOut, idleTermAllowedOut, revokedOut, decodedEnc, true
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

type sessionKickReqWire struct {
	Action                   string `json:"act"` // "kick" | "unpair" | "p2p_policy_sync"
	SessionID                string `json:"sid"` // "*" or specific sessionId (for kick)
	ByDeviceName             string `json:"by,omitempty"`
	PeerHostFP               string `json:"hfp,omitempty"`
	UnpairedAtMs             int64  `json:"ts,omitempty"`
	PunchStrength            string `json:"ps,omitempty"`
	PunchStrengthUpdatedAtMs int64  `json:"pts,omitempty"`
}

type sessionKickAckWire struct {
	Ok                       bool                   `json:"ok"`
	KickedCount              int                    `json:"kicked"`
	Controllers              []RemoteControllerInfo `json:"s,omitempty"`
	PunchStrength            string                 `json:"ps,omitempty"`
	PunchStrengthUpdatedAtMs int64                  `json:"pts,omitempty"`
	Error                    string                 `json:"err,omitempty"`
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

type UnpairRemotePeerRequest struct {
	ServerAddr           string             `json:"serverAddr,omitempty"`
	RelayServers         []RelayServerEntry `json:"relayServers,omitempty"`
	Room                 string             `json:"room"`
	Token                string             `json:"token"`
	ServerToken          string             `json:"serverToken,omitempty"`
	PeerFingerprint      string             `json:"peerFingerprint"`
	IdentityDir          string             `json:"identityDir,omitempty"`
	LocalHostFingerprint string             `json:"localHostFingerprint,omitempty"`
	DeviceName           string             `json:"deviceName,omitempty"`
	UnpairedAtMs         int64              `json:"unpairedAtMs,omitempty"`
	BindIP               string             `json:"bindIP,omitempty"`
	LanDiscoveryPort     int                `json:"lanDiscoveryPort,omitempty"`
}

type UnpairRemotePeerResult struct {
	Acked bool `json:"acked"`
}

type sessionControlTarget struct {
	ServerAddr       string
	RelayServers     []RelayServerEntry
	Room             string
	Token            string
	ServerToken      string
	PeerFingerprint  string
	IdentityDir      string
	BindIP           string
	LanDiscoveryPort int
	Timeout          time.Duration
	MissingTokenErr  string
	MissingHostFPErr string
	TimeoutErr       string
	RejectFallback   string
}

func sendSessionControlCommand(parentCtx context.Context, target sessionControlTarget, buildReq func() sessionKickReqWire) (sessionKickAckWire, error) {
	room := strings.TrimSpace(target.Room)
	if room == "" {
		room = "win-pc"
	}
	tok := strings.TrimSpace(target.Token)
	if tok == "" {
		return sessionKickAckWire{}, errors.New(target.MissingTokenErr)
	}
	hostFP := NormalizeFingerprint(target.PeerFingerprint)
	if len(hostFP) != 64 {
		return sessionKickAckWire{}, errors.New(target.MissingHostFPErr)
	}
	dir := strings.TrimSpace(target.IdentityDir)
	if dir == "" {
		dir = DefaultStateDir()
	}
	id, err := LoadOrCreateIdentity(filepath.Join(dir, "client_identity.json"), "ldq-rdp-client")
	if err != nil {
		return sessionKickAckWire{}, fmt.Errorf("加载客户端身份失败: %w", err)
	}

	if parentCtx == nil {
		parentCtx = context.Background()
	}
	timeout := target.Timeout
	if timeout <= 0 {
		timeout = 2500 * time.Millisecond
	}
	ctx, cancel := context.WithTimeout(parentCtx, timeout)
	defer cancel()

	effRelays := ResolveEffectiveRelayEntries(target.RelayServers, target.ServerAddr, target.ServerToken, tok, 34880)
	var srvAddrs []*net.UDPAddr
	srvSecrets := make(map[string]string)
	if len(effRelays) > 0 {
		srv4, srv6, _, _, resolvedSecrets, rErr := resolveRelayServerEndpointsOrdered(ctx, effRelays, 34880)
		srvAddrs = append(append([]*net.UDPAddr(nil), srv4...), srv6...)
		if resolvedSecrets != nil {
			srvSecrets = resolvedSecrets
		}
		if len(srvAddrs) == 0 && target.LanDiscoveryPort < 0 && rErr != nil {
			return sessionKickAckWire{}, rErr
		}
	}

	lanPort := target.LanDiscoveryPort
	lanEnabled := lanPort >= 0
	bindIP := strings.TrimSpace(target.BindIP)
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
		return sessionKickAckWire{}, errors.New("未找到可用的中继服务器或局域网广播目标")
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
		return sessionKickAckWire{}, err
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
		resCh   = make(chan sessionKickAckWire, 1)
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
					errMsg = target.RejectFallback
				}
				errRes = errors.New(errMsg)
			}
			resCh <- ack
		})
	}

	ds.startControlLoops(ctx, onPacket)
	if lanDS != nil {
		lanDS.startControlLoops(ctx, onPacket)
	}

	reqPayload := buildReq()
	sendRound := func() {
		roundPkt := ControlPacket{
			Type:   MsgSessionKick,
			Room:   room,
			Role:   "client",
			CertFP: id.Fingerprint,
			PeerFP: hostFP,
			Seq:    seq,
		}
		if err := SealSessionKickRequest(&roundPkt, tok, reqPayload); err != nil {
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
		case ack := <-resCh:
			if errRes != nil {
				return sessionKickAckWire{}, errRes
			}
			return ack, nil
		case <-ctx.Done():
			return sessionKickAckWire{}, errors.New(target.TimeoutErr)
		case <-retryTicker.C:
			sendRound()
		}
	}
}

// KickRemoteSession asks a remote host (over LAN and/or relay signaling) to terminate
// one specific controller session or all active controllers ("*"), authenticated end-to-end
// using the client's pinned identity + room token.
func KickRemoteSession(parentCtx context.Context, req KickRemoteSessionRequest) (KickRemoteSessionResult, error) {
	targetSID := strings.TrimSpace(req.SessionID)
	if targetSID == "" {
		targetSID = "*"
	}
	ack, err := sendSessionControlCommand(parentCtx, sessionControlTarget{
		ServerAddr:       req.ServerAddr,
		RelayServers:     req.RelayServers,
		Room:             req.Room,
		Token:            req.Token,
		ServerToken:      req.ServerToken,
		PeerFingerprint:  req.PeerFingerprint,
		IdentityDir:      req.IdentityDir,
		BindIP:           req.BindIP,
		LanDiscoveryPort: req.LanDiscoveryPort,
		Timeout:          2500 * time.Millisecond,
		MissingTokenErr:  "缺少房间连接密钥，无法发起远程断开",
		MissingHostFPErr: "主机证书指纹缺失，请先完成配对或探测主机",
		TimeoutErr:       "等待主机响应远程断开超时",
		RejectFallback:   "远程断开操作被主机拒绝",
	}, func() sessionKickReqWire {
		return sessionKickReqWire{
			Action:       "kick",
			SessionID:    targetSID,
			ByDeviceName: req.DeviceName,
		}
	})
	if err != nil {
		return KickRemoteSessionResult{}, err
	}
	return KickRemoteSessionResult{
		KickedCount: ack.KickedCount,
		Controllers: ack.Controllers,
	}, nil
}

// SyncPunchStrengthRequest carries parameters to sync punch capability to an online peer
// over LAN and/or signaling nodes (including -p2p-only servers) without requiring a QUIC tunnel.
type SyncPunchStrengthRequest struct {
	ServerAddr       string
	RelayServers     []RelayServerEntry
	Room             string
	Token            string
	ServerToken      string
	PeerFingerprint  string
	IdentityDir      string
	BindIP           string
	LanDiscoveryPort int
	PunchStrength    string
	UpdatedAtMs      int64
}

type SyncPunchStrengthResult struct {
	PunchStrength string
	UpdatedAtMs   int64
}

// SyncPeerPunchStrengthViaSignaling sends an E2E-encrypted, PeerSig-authenticated punch capability
// update over LAN and/or signaling nodes (including -p2p-only servers) using LWW timestamps.
func SyncPeerPunchStrengthViaSignaling(parentCtx context.Context, req SyncPunchStrengthRequest) (SyncPunchStrengthResult, error) {
	cleanStr := normalizeSyncablePunchStrength(req.PunchStrength)
	if cleanStr == "" || req.UpdatedAtMs <= 0 {
		return SyncPunchStrengthResult{}, errors.New("无效打洞能力同步参数")
	}
	ack, err := sendSessionControlCommand(parentCtx, sessionControlTarget{
		ServerAddr:       req.ServerAddr,
		RelayServers:     req.RelayServers,
		Room:             req.Room,
		Token:            req.Token,
		ServerToken:      req.ServerToken,
		PeerFingerprint:  req.PeerFingerprint,
		IdentityDir:      req.IdentityDir,
		BindIP:           req.BindIP,
		LanDiscoveryPort: req.LanDiscoveryPort,
		Timeout:          2500 * time.Millisecond,
		MissingTokenErr:  "缺少房间连接密钥，无法通过信令同步打洞能力",
		MissingHostFPErr: "主机证书指纹缺失，无法通过信令同步打洞能力",
		TimeoutErr:       "等待对端响应打洞能力同步超时",
		RejectFallback:   "打洞能力同步被对端拒绝",
	}, func() sessionKickReqWire {
		return sessionKickReqWire{
			Action:                   "p2p_policy_sync",
			PunchStrength:            cleanStr,
			PunchStrengthUpdatedAtMs: req.UpdatedAtMs,
		}
	})
	if err != nil {
		return SyncPunchStrengthResult{}, err
	}
	return SyncPunchStrengthResult{
		PunchStrength: normalizeSyncablePunchStrength(ack.PunchStrength),
		UpdatedAtMs:   ack.PunchStrengthUpdatedAtMs,
	}, nil
}

// UnpairRemotePeer notifies an online paired host over LAN and/or relay signaling
// that the local device has removed the pairing so the remote host cleans up its side too.
func UnpairRemotePeer(parentCtx context.Context, req UnpairRemotePeerRequest) (UnpairRemotePeerResult, error) {
	unpairedAtMs := req.UnpairedAtMs
	if unpairedAtMs <= 0 {
		unpairedAtMs = time.Now().UnixMilli()
	}
	normLocalHostFP := NormalizeFingerprint(req.LocalHostFingerprint)
	if len(normLocalHostFP) != 64 {
		normLocalHostFP = ""
	}
	ack, err := sendSessionControlCommand(parentCtx, sessionControlTarget{
		ServerAddr:       req.ServerAddr,
		RelayServers:     req.RelayServers,
		Room:             req.Room,
		Token:            req.Token,
		ServerToken:      req.ServerToken,
		PeerFingerprint:  req.PeerFingerprint,
		IdentityDir:      req.IdentityDir,
		BindIP:           req.BindIP,
		LanDiscoveryPort: req.LanDiscoveryPort,
		Timeout:          2000 * time.Millisecond,
		MissingTokenErr:  "缺少房间连接密钥，无法通知对方解除配对",
		MissingHostFPErr: "主机证书指纹缺失，无法通知对方解除配对",
		TimeoutErr:       "等待对方响应解除配对超时",
		RejectFallback:   "解除配对操作被对方拒绝",
	}, func() sessionKickReqWire {
		return sessionKickReqWire{
			Action:       "unpair",
			ByDeviceName: req.DeviceName,
			PeerHostFP:   normLocalHostFP,
			UnpairedAtMs: unpairedAtMs,
		}
	})
	if err != nil {
		return UnpairRemotePeerResult{}, err
	}
	return UnpairRemotePeerResult{Acked: ack.Ok}, nil
}
