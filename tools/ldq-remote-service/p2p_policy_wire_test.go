package tunnel

import (
	"bytes"
	"errors"
	"net"
	"strings"
	"testing"
	"time"
)

func TestEncryptedPunchRoundTripAndNoPlaintextLeak(t *testing.T) {
	fp := strings.Repeat("AB", 32)
	pkt := ControlPacket{
		Type:            MsgPunchPing,
		Room:            "secret-room-42",
		Role:            "client",
		Mode:            ModeP2P,
		ProbeRoute:      RouteP2PV6,
		CertFP:          fp,
		Seq:             77,
		SentNs:          123456789012345,
		Timestamp:       time.Now().UnixMilli(),
		AggressivePunch: true,
		PunchID:         "0123456789abcdef",
	}

	raw, err := encodeEncryptedPunchPacket(pkt, "ldq-punch", "room-secret-key")
	if err != nil {
		t.Fatalf("encodeEncryptedPunchPacket failed: %v", err)
	}
	if !isCandidateEncryptedPunchPacket(raw) {
		t.Fatalf("expected encoded packet to be recognized as candidate encrypted punch (len=%d, b0=0x%02x)", len(raw), raw[0])
	}
	if (raw[0] & 0xC0) != 0 {
		t.Fatalf("byte 0 must clear QUIC Long Header (0x80) and Fixed Bit (0x40), got 0x%02x", raw[0])
	}
	if raw[0] < 0x02 {
		t.Fatalf("byte 0 must avoid STUN 0x00/0x01 prefix, got 0x%02x", raw[0])
	}
	if isControlPacket(raw) || isMediaPacket(raw) || isRelayMuxPacket(raw) {
		t.Fatalf("encrypted punch packet must not collide with legacy magic headers")
	}
	for _, needle := range []string{"LDQ", "rdp", "punch", "secret-room-42", "p2p-v6", "0123456789abcdef", `"t":`} {
		if bytes.Contains(bytes.ToLower(raw), bytes.ToLower([]byte(needle))) {
			t.Fatalf("encrypted punch wire leaked plaintext substring %q", needle)
		}
	}

	decoded, isEnc, ok := decodePunchPacketCompat(raw, "secret-room-42", fp, "ldq-punch", "room-secret-key")
	if !ok || !isEnc {
		t.Fatalf("decodePunchPacketCompat failed: ok=%v isEnc=%v", ok, isEnc)
	}
	if decoded.Type != pkt.Type || decoded.Room != pkt.Room || decoded.Role != pkt.Role ||
		decoded.Mode != pkt.Mode || decoded.ProbeRoute != pkt.ProbeRoute ||
		decoded.Seq != pkt.Seq || decoded.SentNs != pkt.SentNs ||
		decoded.AggressivePunch != pkt.AggressivePunch || decoded.PunchID != pkt.PunchID ||
		decoded.CertFP != fp {
		t.Fatalf("round-trip mismatch: got=%+v want=%+v", decoded, pkt)
	}

	if _, _, ok := decodePunchPacketCompat(raw, "wrong-room", fp, "ldq-punch", "room-secret-key"); ok {
		t.Fatalf("expected wrong room to fail decryption")
	}
	if _, _, ok := decodePunchPacketCompat(raw, "secret-room-42", fp, "ldq-punch", "wrong-secret"); ok {
		t.Fatalf("expected wrong secret to fail decryption")
	}
	if _, _, ok := decodePunchPacketCompat(raw, "secret-room-42", strings.Repeat("CD", 32), "ldq-punch", "room-secret-key"); ok {
		t.Fatalf("expected wrong peer fingerprint to be rejected")
	}
	tampered := append([]byte(nil), raw...)
	tampered[len(tampered)-1] ^= 0x01
	if _, _, ok := decodePunchPacketCompat(tampered, "secret-room-42", fp, "ldq-punch", "room-secret-key"); ok {
		t.Fatalf("expected tampered ciphertext to fail authentication")
	}

	// Legacy control packet must still decode cleanly for backward compatibility.
	legacy := pkt
	SignControlPacket(&legacy, "ldq-punch", "room-secret-key")
	legacyRaw, err := encodeControlPacket(legacy)
	if err != nil {
		t.Fatalf("encodeControlPacket failed: %v", err)
	}
	decLegacy, isEncLegacy, okLegacy := decodePunchPacketCompat(legacyRaw, "secret-room-42", fp, "ldq-punch", "room-secret-key")
	if !okLegacy || isEncLegacy || decLegacy.Seq != pkt.Seq {
		t.Fatalf("legacy compat failed: ok=%v isEnc=%v seq=%d", okLegacy, isEncLegacy, decLegacy.Seq)
	}
}

func TestEffectivePunchStrengthPolicy(t *testing.T) {
	cases := []struct {
		name     string
		raw      string
		legacy   bool
		idle     bool
		metered  bool
		prewarm  string
		bothV6   bool
		expected string
	}{
		{"active auto unmetered no-v6 -> aggressive", "auto", true, false, false, "lan", false, PunchStrengthAggressive},
		{"active auto unmetered both-v6 -> gentle", "auto", true, false, false, "lan", true, PunchStrengthGentle},
		{"active auto metered no-v6 -> gentle", "auto", true, false, true, "lan", false, PunchStrengthGentle},
		{"active auto metered both-v6 -> gentle", "auto", true, false, true, "lan", true, PunchStrengthGentle},
		{"active default empty legacy true -> aggressive", "", true, false, false, "lan", false, PunchStrengthAggressive},
		{"active legacy false -> none", "", false, false, false, "lan", false, PunchStrengthNone},
		{"active manual gentle unmetered -> gentle", "gentle", false, false, false, "lan", false, PunchStrengthGentle},
		{"active legacy standard maps to gentle", "standard", false, false, false, "lan", false, PunchStrengthGentle},
		{"active manual aggressive metered -> aggressive", "aggressive", true, false, true, "lan", true, PunchStrengthAggressive},
		{"idle lan forbids aggressive punch", "aggressive", true, true, false, "lan", false, PunchStrengthNone},
		{"idle legacy light maps to lan -> none", "aggressive", true, true, false, "light", false, PunchStrengthNone},
		{"idle off forbids aggressive punch", "aggressive", true, true, false, "off", false, PunchStrengthNone},
		{"idle full auto unmetered no-v6 -> aggressive", "auto", true, true, false, "full", false, PunchStrengthAggressive},
		{"idle full auto unmetered both-v6 -> gentle", "auto", true, true, false, "full", true, PunchStrengthGentle},
		{"idle full auto metered -> gentle", "auto", true, true, true, "full", false, PunchStrengthGentle},
		{"idle full manual gentle -> gentle", "gentle", false, true, false, "full", false, PunchStrengthGentle},
		{"idle full manual aggressive metered -> aggressive", "aggressive", true, true, true, "full", true, PunchStrengthAggressive},
	}
	for _, tc := range cases {
		got := EffectivePunchStrength(tc.raw, tc.legacy, tc.idle, tc.metered, tc.prewarm, tc.bothV6)
		if got != tc.expected {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.expected)
		}
	}
	if got := NormalizeIdlePrewarmMode("light"); got != IdlePrewarmLan {
		t.Errorf("legacy light should normalize to %q, got %q", IdlePrewarmLan, got)
	}
}

func TestNeutralALPNFallbackDetection(t *testing.T) {
	if quicALPNV2 == quicALPN || strings.Contains(strings.ToLower(quicALPNV2), "rdp") || strings.Contains(strings.ToLower(quicALPNV2), "ldq") {
		t.Fatalf("quicALPNV2 must be neutral and distinct from legacy ALPN, got %q", quicALPNV2)
	}
	if !isALPNMismatchError(errors.New("CRYPTO_ERROR 0x178 (remote): tls: no application protocol")) {
		t.Fatalf("expected alert 120 error to trigger ALPN fallback")
	}
	if isALPNMismatchError(errors.New("timeout: no recent network activity")) {
		t.Fatalf("timeout error must not trigger legacy ALPN fallback")
	}
}

func TestDefaultSTUNAndDNSAreDomesticOnly(t *testing.T) {
	for _, addr := range defaultSTUNProbeAddrs {
		lower := strings.ToLower(addr)
		if strings.HasSuffix(lower, ":443") {
			t.Fatalf("unexpected UDP/443 STUN default: %s", addr)
		}
		for _, overseas := range []string{"cloudflare", "google", "twilio", "nextcloud", "freeswitch", "blackberry"} {
			if strings.Contains(lower, overseas) {
				t.Fatalf("overseas STUN should not be in defaults: %s", addr)
			}
		}
	}
	for _, dns := range directPublicDNSServers {
		if strings.HasPrefix(dns, "1.1.1.1") || strings.HasPrefix(dns, "8.8.8.8") {
			t.Fatalf("overseas DNS should not be in directPublicDNSServers: %s", dns)
		}
	}
}

func TestServerDNSCacheStoreAndInvalidate(t *testing.T) {
	InvalidateServerDNSCache()
	storeServerDNSCache("relay-test.example", []net.IP{net.IPv4(1, 2, 3, 4)})
	serverDNSCacheMu.Lock()
	ent, ok := serverDNSCache["relay-test.example"]
	serverDNSCacheMu.Unlock()
	if !ok || len(ent.ips) != 1 || !time.Now().Before(ent.expiresAt) {
		t.Fatalf("expected cached DNS entry with future expiry, got ok=%v ent=%+v", ok, ent)
	}
	InvalidateServerDNSCache()
	serverDNSCacheMu.Lock()
	_, ok = serverDNSCache["relay-test.example"]
	serverDNSCacheMu.Unlock()
	if ok {
		t.Fatalf("expected InvalidateServerDNSCache to clear entries")
	}
}
