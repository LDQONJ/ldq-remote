package tunnel

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/qlog"
	"github.com/quic-go/quic-go/qlogwriter"
)

const (
	quicALPNV2 = "qtp-1"
	quicALPN   = "ldq-rdp-v1"
)

// serverMutualTLSConfig enforces mandatory TLS 1.3 client certificates (mTLS).
// If strictAllowlist is true (or allowlist has static entries and token is empty),
// unknown client certificates are rejected directly during the TLS handshake.
func serverMutualTLSConfig(
	hostID *DeviceIdentity,
	trusted *TrustedClientStore,
	strictAllowlist bool,
) *tls.Config {
	return serverMutualTLSConfigWithPairing(hostID, trusted, func() bool { return strictAllowlist }, nil)
}

func serverMutualTLSConfigWithPairing(
	hostID *DeviceIdentity,
	trusted *TrustedClientStore,
	isStrictAllowlist func() bool,
	allowTemporaryPairing func() bool,
) *tls.Config {
	return &tls.Config{
		Certificates: []tls.Certificate{hostID.TLSCert},
		ClientAuth:   tls.RequireAnyClientCert,
		MinVersion:   tls.VersionTLS13,
		NextProtos:   []string{quicALPNV2, quicALPN},
		VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			_, clientFP, err := VerifyLeafCertificate(rawCerts)
			if err != nil {
				return err
			}
			strict := isStrictAllowlist != nil && isStrictAllowlist()
			if strict && (trusted == nil || !trusted.IsAllowed(clientFP)) {
				if allowTemporaryPairing == nil || !allowTemporaryPairing() {
					return fmt.Errorf("未受信任的客户端证书指纹: %s", ShortFingerprint(clientFP))
				}
			}
			return nil
		},
	}
}

// clientMutualTLSConfig always presents the client's device certificate and verifies
// the host's certificate (strictly pinning expectedHostFP when non-empty).
func clientMutualTLSConfig(
	clientID *DeviceIdentity,
	expectedHostFP string,
	onVerifiedHostFP func(fp string),
) *tls.Config {
	return clientMutualTLSConfigWithALPN(clientID, expectedHostFP, onVerifiedHostFP, quicALPNV2)
}

func clientMutualTLSConfigWithALPN(
	clientID *DeviceIdentity,
	expectedHostFP string,
	onVerifiedHostFP func(fp string),
	alpn string,
) *tls.Config {
	if alpn == "" {
		alpn = quicALPNV2
	}
	wantFP := NormalizeFingerprint(expectedHostFP)
	return &tls.Config{
		Certificates:       []tls.Certificate{clientID.TLSCert},
		InsecureSkipVerify: true, // Root CA skipped; cryptographic verification handled in VerifyPeerCertificate + TLS EKM binding
		MinVersion:         tls.VersionTLS13,
		NextProtos:         []string{alpn},
		VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			_, hostFP, err := VerifyLeafCertificate(rawCerts)
			if err != nil {
				return err
			}
			if wantFP != "" && hostFP != wantFP {
				return fmt.Errorf("电脑端证书指纹不匹配 (期望 %s, 收到 %s)，可能遭遇中间人或电脑重置了证书",
					ShortFingerprint(wantFP), ShortFingerprint(hostFP))
			}
			if onVerifiedHostFP != nil {
				onVerifiedHostFP(hostFP)
			}
			return nil
		},
	}
}

func extractPeerCertFingerprint(conn *quic.Conn) (string, error) {
	certs := conn.ConnectionState().TLS.PeerCertificates
	if len(certs) == 0 {
		return "", errors.New("missing peer TLS certificate")
	}
	return CertFingerprint(certs[0].Raw), nil
}

// isALPNMismatchError detects TLS 1.3 alert 120 (no_application_protocol, 0x178) so clients
// dialing with neutral quicALPNV2 fall back seamlessly to legacy hosts speaking quicALPN.
func isALPNMismatchError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no application protocol") ||
		strings.Contains(msg, "crypto_error 0x178") ||
		strings.Contains(msg, "crypto_error 376")
}

// dialQUICWithALPNFallback dials using neutral quicALPNV2 ("qtp-1") first so "ldq-rdp-v1"
// never appears in ClientHello against upgraded hosts, falling back once to legacy quicALPN
// only when the peer explicitly rejects ALPN.
func dialQUICWithALPNFallback(
	ctx context.Context,
	dialDS *dualStackTransport,
	dst *net.UDPAddr,
	clientID *DeviceIdentity,
	expectedHostFP string,
	onVerifiedHostFP func(fp string),
	qCfg *quic.Config,
	skipLegacyFallback bool,
) (*quic.Conn, *mediaMuxPacketConn, error) {
	v2TLS := clientMutualTLSConfigWithALPN(clientID, expectedHostFP, onVerifiedHostFP, quicALPNV2)
	c, mux, err := dialDS.dial(ctx, dst, v2TLS, qCfg)
	if err == nil || skipLegacyFallback || !isALPNMismatchError(err) || ctx.Err() != nil {
		return c, mux, err
	}
	legacyTLS := clientMutualTLSConfigWithALPN(clientID, expectedHostFP, onVerifiedHostFP, quicALPN)
	return dialDS.dial(ctx, dst, legacyTLS, qCfg)
}

func defaultQUICConfig() *quic.Config {
	cfg := &quic.Config{
		HandshakeIdleTimeout:           5 * time.Second,
		MaxIdleTimeout:                 12 * time.Second,
		KeepAlivePeriod:                2 * time.Second,
		InitialStreamReceiveWindow:     512 << 10,
		MaxStreamReceiveWindow:         2 << 20,
		InitialConnectionReceiveWindow: 1 << 20,
		MaxConnectionReceiveWindow:     4 << 20,
		MaxIncomingStreams:             256,
		MaxIncomingUniStreams:          32,
		// Cap packet size at 1200 bytes and disable PMTUD so cellular (rmnet MTU 1400),
		// Clash/WireGuard TUNs, and PPPoE links never fragment or blackhole probes.
		InitialPacketSize:       1200,
		DisablePathMTUDiscovery: true,
		EnableDatagrams:         true,
	}
	if os.Getenv("LDQ_QLOG_DIAG") == "1" {
		cfg.Tracer = func(_ context.Context, isClient bool, _ quic.ConnectionID) qlogwriter.Trace {
			if isClient {
				return nil
			}
			return &diagQlogTrace{}
		}
	}
	return cfg
}

// quicConfigForClient returns a QUIC config tuned for either active interactive sessions
// (2s keepalive) or low-frequency idle standby tunnels (4.5s keepalive, still safely under
// the host's 12s MaxIdleTimeout even if a single UDP keepalive packet is dropped).
func quicConfigForClient(idleStandby bool) *quic.Config {
	cfg := defaultQUICConfig()
	if idleStandby {
		cfg.KeepAlivePeriod = 4500 * time.Millisecond
	}
	return cfg
}

type diagQlogTrace struct {
	mu          sync.Mutex
	sentPkts    int
	sentMaxSz   int
	lostTime    int
	lostReorder int
	lostMTU     int
	spurious    int
	lostMinSz   int
	lostMaxSz   int
	mtu         int
	congState   string
	lastLog     time.Time
	sentSizes   [2048]int
}

func (d *diagQlogTrace) AddProducer() qlogwriter.Recorder { return d }

func (d *diagQlogTrace) Close() error { return nil }

func (d *diagQlogTrace) RecordEvent(ev qlogwriter.Event) {
	now := time.Now()
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.lastLog.IsZero() {
		d.lastLog = now
	}
	switch e := ev.(type) {
	case qlog.PacketSent:
		d.sentPkts++
		if e.Raw.Length > d.sentMaxSz {
			d.sentMaxSz = e.Raw.Length
		}
		d.sentSizes[uint64(e.Header.PacketNumber)&2047] = e.Raw.Length
	case *qlog.PacketSent:
		d.sentPkts++
		if e.Raw.Length > d.sentMaxSz {
			d.sentMaxSz = e.Raw.Length
		}
		d.sentSizes[uint64(e.Header.PacketNumber)&2047] = e.Raw.Length
	case qlog.PacketLost:
		if e.IsMTUProbePacket {
			d.lostMTU++
		} else if e.Trigger == qlog.PacketLossTimeThreshold {
			d.lostTime++
		} else if e.Trigger == qlog.PacketLossReorderingThreshold {
			d.lostReorder++
		}
		sz := d.sentSizes[uint64(e.Header.PacketNumber)&2047]
		if sz > 0 && (d.lostMinSz == 0 || sz < d.lostMinSz) {
			d.lostMinSz = sz
		}
		if sz > d.lostMaxSz {
			d.lostMaxSz = sz
		}
	case *qlog.PacketLost:
		if e.IsMTUProbePacket {
			d.lostMTU++
		} else if e.Trigger == qlog.PacketLossTimeThreshold {
			d.lostTime++
		} else if e.Trigger == qlog.PacketLossReorderingThreshold {
			d.lostReorder++
		}
		sz := d.sentSizes[uint64(e.Header.PacketNumber)&2047]
		if sz > 0 && (d.lostMinSz == 0 || sz < d.lostMinSz) {
			d.lostMinSz = sz
		}
		if sz > d.lostMaxSz {
			d.lostMaxSz = sz
		}
	case qlog.SpuriousLoss:
		d.spurious++
	case *qlog.SpuriousLoss:
		d.spurious++
	case qlog.MTUUpdated:
		d.mtu = e.Value
		log.Printf("[host-qlog] mtu updated=%d done=%v", e.Value, e.Done)
	case *qlog.MTUUpdated:
		d.mtu = e.Value
		log.Printf("[host-qlog] mtu updated=%d done=%v", e.Value, e.Done)
	case qlog.CongestionStateUpdated:
		d.congState = e.State.String()
	case *qlog.CongestionStateUpdated:
		d.congState = e.State.String()
	}
	if now.Sub(d.lastLog) >= time.Second {
		if d.sentPkts > 0 || d.lostTime > 0 || d.lostReorder > 0 || d.spurious > 0 {
			log.Printf("[host-qlog] sent=%d maxSz=%d lostTime=%d lostReord=%d lostMTU=%d spurious=%d lostSz=%d..%d mtu=%d cong=%s",
				d.sentPkts, d.sentMaxSz, d.lostTime, d.lostReorder, d.lostMTU, d.spurious, d.lostMinSz, d.lostMaxSz, d.mtu, d.congState)
		}
		d.sentPkts, d.sentMaxSz, d.lostTime, d.lostReorder, d.lostMTU, d.spurious, d.lostMinSz, d.lostMaxSz = 0, 0, 0, 0, 0, 0, 0, 0
		d.lastLog = now
	}
}
