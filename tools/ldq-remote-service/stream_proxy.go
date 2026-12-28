package tunnel

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quic-go/quic-go"
)

const (
	QuicAppErrHostUpdating     quic.ApplicationErrorCode = 0x4C51
	QuicAppErrSessionTakenOver quic.ApplicationErrorCode = 0x4C52
	QuicAppErrSessionKicked    quic.ApplicationErrorCode = 0x4C53
	QuicAppErrControlDenied    quic.ApplicationErrorCode = 0x4C54
	QuicAppErrPeerUnpaired     quic.ApplicationErrorCode = 0x4C55
	QuicAppErrIdleAccessDenied quic.ApplicationErrorCode = 0x4C56
	QuicAppErrTerminalDenied   quic.ApplicationErrorCode = 0x4C57
	HostUpdatingReason                                   = "host_updating"
	SessionEndedReasonTakenOver         = "taken_over"
	SessionEndedReasonKicked            = "kicked"
	SessionEndedReasonConsentRejected   = "consent_rejected"
	SessionEndedReasonConsentTimeout    = "consent_timeout"
	SessionEndedReasonHostLocked        = "host_locked"
	SessionEndedReasonControlDenied     = "control_denied"
	SessionEndedReasonPeerUnpaired      = "peer_unpaired"
	SessionEndedReasonIdleAccessDenied  = "idle_access_denied"
	SessionEndedReasonTerminalDenied    = "terminal_denied"
	SessionEndedReasonHostHeadless      = "host_headless"

	streamTypeTCP             byte = 1
	streamTypeAuthPing        byte = 2
	streamTypeStreamCtrl      byte = 3
	streamTypeStreamVideoUni  byte = 4
	streamTypeStreamCtrlMedia byte = 5
	streamTypeWallpaper       byte = 7
	streamTypeForwardCtrl     byte = 8
	streamTypeForwardTCP      byte = 9
	streamTypeFileCtrl        byte = 10
	streamTypeFileData        byte = 11
	streamTypePunchCoord      byte = 12
	streamTypeClientMeta      byte = 13
	streamTypeTerminal        byte = 14
	streamTypeP2PPolicySync   byte = 15
	maxWallpaperFrameBytes         = 256 * 1024

	fwdCtrlSyncReverse   byte = 0x01
	fwdCtrlReverseStatus byte = 0x02
	fwdCtrlLoopProbe     byte = 0x03
	fwdCtrlLoopDetected  byte = 0x04

	streamMsgVideoFrame      byte = 0x01
	streamMsgCursorState     byte = 0x03
	streamMsgAudioInfo       byte = 0x05
	streamMsgAudioFrame      byte = 0x06
	streamMsgClipboardText   byte = 0x07
	streamMsgHostUpdating    byte = 0x09
	streamMsgExtendControl   byte = 0x0A
	streamMsgSessionEnded        byte = 0x0B
	streamMsgHostAwaitingConsent byte = 0x0D
	streamMsgDisplayList         byte = 0x0E
	streamMsgEncoderList         byte = 0x0F
	streamMsgHello               byte = 0x10
	streamMsgSetVideoCfg     byte = 0x11
	streamMsgRequestIDR      byte = 0x12
	streamMsgInputKey        byte = 0x13
	streamMsgInputMouseMove  byte = 0x14
	streamMsgInputMouseBtn   byte = 0x15
	streamMsgInputMouseWheel byte = 0x16
	streamMsgSpecialAction   byte = 0x17
	streamMsgSetBitrateCap   byte = 0x18
	streamMsgTunnelMetrics   byte = 0x19
	streamMsgUnlockSession   byte = 0x1A
	streamMsgTouchInput      byte = 0x1C
	streamMsgPenInput        byte = 0x1D
	streamMsgSelectDisplay   byte = 0x1E
	streamMsgAuth            byte = 0x1F
	streamMsgSetVideoEncoder byte = 0x20
	streamCfgFlagExtend      byte = 0x40
	streamCfgFlagBlockHost   byte = 0x80
	streamSpecialCtrlAltDel  byte = 0x02
	streamSpecialDiscLock    byte = 0x03
	streamSpecialExtendDisc  byte = 0x04
	streamVideoFlagIDR       byte = 0x01
	dgramKindFramed          byte = 0xD1
	maxStreamPacketBytes          = 16 * 1024 * 1024

	tlsExporterLabel = "ldq-rdp-mutual-auth-v2"
)

var streamerStartupWatchdogTimeout = 20 * time.Second

func isHostUpdatingQUICError(err error) bool {
	if err == nil {
		return false
	}
	var appErr *quic.ApplicationError
	return errors.As(err, &appErr) && appErr.ErrorCode == QuicAppErrHostUpdating
}

// IsHostUpdatingError reports whether err was caused by the remote host shutting down
// cleanly for an in-place upgrade/reinstall (QuicAppErrHostUpdating / 0x4C51).
func IsHostUpdatingError(err error) bool {
	if err == nil {
		return false
	}
	if isHostUpdatingQUICError(err) {
		return true
	}
	return strings.Contains(strings.ToLower(err.Error()), HostUpdatingReason)
}

type sessionEndedWirePayload struct {
	Reason string `json:"reason"`
	By     string `json:"by,omitempty"`
}

type hostAwaitingConsentWirePayload struct {
	TimeoutSec int    `json:"timeoutSec"`
	HostName   string `json:"hostName,omitempty"`
}

func normalizeSessionEndedReason(reason string) string {
	switch strings.TrimSpace(reason) {
	case SessionEndedReasonTakenOver:
		return SessionEndedReasonTakenOver
	case SessionEndedReasonConsentRejected:
		return SessionEndedReasonConsentRejected
	case SessionEndedReasonConsentTimeout:
		return SessionEndedReasonConsentTimeout
	case SessionEndedReasonHostLocked:
		return SessionEndedReasonHostLocked
	case SessionEndedReasonControlDenied:
		return SessionEndedReasonControlDenied
	case SessionEndedReasonPeerUnpaired:
		return SessionEndedReasonPeerUnpaired
	case SessionEndedReasonIdleAccessDenied:
		return SessionEndedReasonIdleAccessDenied
	case SessionEndedReasonTerminalDenied:
		return SessionEndedReasonTerminalDenied
	case SessionEndedReasonHostHeadless:
		return SessionEndedReasonHostHeadless
	case SessionEndedReasonKicked:
		return SessionEndedReasonKicked
	default:
		return ""
	}
}

func encodeHostAwaitingConsentPayload(timeoutSec int, hostName string) []byte {
	if timeoutSec <= 0 {
		timeoutSec = 45
	}
	b, _ := json.Marshal(hostAwaitingConsentWirePayload{
		TimeoutSec: timeoutSec,
		HostName:   SanitizeDeviceName(hostName),
	})
	return b
}

func encodeSessionEndedPayload(reason, by string) []byte {
	cleanReason := normalizeSessionEndedReason(reason)
	if cleanReason == "" {
		cleanReason = SessionEndedReasonKicked
	}
	b, _ := json.Marshal(sessionEndedWirePayload{
		Reason: cleanReason,
		By:     SanitizeDeviceName(by),
	})
	return b
}

func decodeSessionEndedPayload(payload []byte) (reason, by string) {
	if len(payload) == 0 {
		return "", ""
	}
	var p sessionEndedWirePayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return "", ""
	}
	return normalizeSessionEndedReason(p.Reason), SanitizeDeviceName(p.By)
}

func encodeSessionEndedCloseReason(reason, by string) string {
	cleanReason := normalizeSessionEndedReason(reason)
	if cleanReason == "" {
		cleanReason = SessionEndedReasonKicked
	}
	cleanBy := SanitizeDeviceName(by)
	if cleanBy == "" {
		return cleanReason
	}
	full := cleanReason + ":" + cleanBy
	// Truncate cleanly on rune boundary so QUIC CONNECTION_CLOSE reason stays compact.
	if len(full) <= 128 {
		return full
	}
	var b strings.Builder
	for _, r := range full {
		if b.Len()+len(string(r)) > 128 {
			break
		}
		b.WriteRune(r)
	}
	return b.String()
}

func isSessionEndedQUICError(err error) (reason, by string, ok bool) {
	if err == nil {
		return "", "", false
	}
	var appErr *quic.ApplicationError
	if !errors.As(err, &appErr) {
		return "", "", false
	}
	switch appErr.ErrorCode {
	case QuicAppErrSessionTakenOver:
		reason = SessionEndedReasonTakenOver
	case QuicAppErrSessionKicked:
		reason = SessionEndedReasonKicked
	case QuicAppErrControlDenied:
		reason = SessionEndedReasonControlDenied
	case QuicAppErrPeerUnpaired:
		reason = SessionEndedReasonPeerUnpaired
	case QuicAppErrIdleAccessDenied:
		reason = SessionEndedReasonIdleAccessDenied
	case QuicAppErrTerminalDenied:
		reason = SessionEndedReasonTerminalDenied
	default:
		return "", "", false
	}
	msg := strings.TrimSpace(appErr.ErrorMessage)
	if idx := strings.IndexByte(msg, ':'); idx >= 0 {
		by = SanitizeDeviceName(msg[idx+1:])
	}
	return reason, by, true
}

func resolveUDP4(addr string) (*net.UDPAddr, error) {
	v4, _, err := resolveServerEndpoints(addr, 34880)
	if err != nil {
		return nil, err
	}
	if len(v4) > 0 {
		return v4[0], nil
	}
	return nil, fmt.Errorf("no IPv4 address resolved for %q", addr)
}

type countingReader struct {
	r   io.Reader
	add func(uint64)
}

func (c countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if n > 0 && c.add != nil {
		c.add(uint64(n))
	}
	return n, err
}

// closeQUICStreamBothHalves closes the send half (FIN) and cancels the receive half
// (STOP_SENDING if not already at EOF) so quic-go always removes the stream from its
// stream map and replenishes MAX_STREAMS credit even on early or error exits.
func closeQUICStreamBothHalves(st *quic.Stream) {
	if st == nil {
		return
	}
	st.CancelRead(0)
	_ = st.Close()
}

func proxyStreamTCP(stream *quic.Stream, tcpConn net.Conn) {
	proxyStreamTCPWithCounters(stream, tcpConn, nil, nil)
}

func proxyStreamTCPWithCounters(stream *quic.Stream, tcpConn net.Conn, onRx, onTx func(uint64)) {
	defer closeQUICStreamBothHalves(stream)
	defer tcpConn.Close()

	var wg sync.WaitGroup
	wg.Add(2)

	go func() {
		defer wg.Done()
		var src io.Reader = stream
		if onRx != nil {
			src = countingReader{r: stream, add: onRx}
		}
		_, _ = io.Copy(tcpConn, src)
		if tc, ok := tcpConn.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		} else {
			_ = tcpConn.Close()
		}
	}()

	go func() {
		defer wg.Done()
		var src io.Reader = tcpConn
		if onTx != nil {
			src = countingReader{r: tcpConn, add: onTx}
		}
		_, _ = io.Copy(stream, src)
		_ = stream.Close()
	}()

	wg.Wait()
}

func readFramedPacket(r io.Reader) (byte, []byte, error) {
	var hdr [5]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	totalLen := binary.BigEndian.Uint32(hdr[:4])
	if totalLen < 1 || totalLen > maxStreamPacketBytes {
		return 0, nil, fmt.Errorf("invalid framed packet length: %d", totalLen)
	}
	msgType := hdr[4]
	payloadLen := totalLen - 1
	var payload []byte
	if payloadLen > 0 {
		payload = make([]byte, payloadLen)
		if _, err := io.ReadFull(r, payload); err != nil {
			return 0, nil, err
		}
	}
	return msgType, payload, nil
}

func writeFramedPacket(w io.Writer, msgType byte, payload []byte) error {
	if len(payload) <= 16*1024 {
		buf := make([]byte, 5+len(payload))
		binary.BigEndian.PutUint32(buf[:4], uint32(1+len(payload)))
		buf[4] = msgType
		copy(buf[5:], payload)
		return writeAll(w, buf)
	}
	var hdr [5]byte
	binary.BigEndian.PutUint32(hdr[:4], uint32(1+len(payload)))
	hdr[4] = msgType
	if err := writeAll(w, hdr[:]); err != nil {
		return err
	}
	return writeAll(w, payload)
}

func writeAll(w io.Writer, data []byte) error {
	for len(data) > 0 {
		n, err := w.Write(data)
		if err != nil {
			return err
		}
		if n <= 0 {
			return io.ErrShortWrite
		}
		data = data[n:]
	}
	return nil
}

// proxyStreamHost bridges a local Windows streamer TCP connection with one QUIC control stream
// (control/input/cursor/metadata) plus per-GOP unidirectional QUIC streams for video frames.
// It performs closed-loop AIMD congestion control and bounded queue pacing against qConn stats
// so WAN latency stays close to path propagation RTT without multi-frame bufferbloat.
func proxyStreamHost(conn *quic.Conn, ctrlStream *quic.Stream, streamerConn net.Conn, onSpecial ...func(action byte) bool) {
	var specialHook func(action byte) bool
	if len(onSpecial) > 0 {
		specialHook = onSpecial[0]
	}
	proxyStreamHostWithOpts(conn, ctrlStream, streamerConn, false, specialHook)
}

func proxyStreamHostWithOpts(
	conn *quic.Conn,
	ctrlStream *quic.Stream,
	streamerConn net.Conn,
	isRelay bool,
	specialHook func(action byte) bool,
) {
	proxyStreamHostInternal(conn, ctrlStream, streamerConn, isRelay, nil, nil, nil, 0, specialHook, nil)
}

func proxyStreamHostWithMedia(
	conn *quic.Conn,
	ctrlStream *quic.Stream,
	streamerConn net.Conn,
	mediaMux *mediaMuxPacketConn,
	mediaCipher *mediaCipher,
	peerUDP *net.UDPAddr,
	initLossHintPct float64,
	specialHook func(action byte) bool,
) {
	proxyStreamHostInternal(conn, ctrlStream, streamerConn, false, mediaMux, mediaCipher, peerUDP, initLossHintPct, specialHook, nil)
}

func proxyStreamHostInternal(
	conn *quic.Conn,
	ctrlStream *quic.Stream,
	streamerConn net.Conn,
	isRelay bool,
	mediaMux *mediaMuxPacketConn,
	mediaCipher *mediaCipher,
	peerUDP *net.UDPAddr,
	initLossHintPct float64,
	specialHook func(action byte) bool,
	onStartupStall func(),
) {
	proxyStreamHostWithRebind(
		conn, ctrlStream, streamerConn, isRelay, mediaMux, mediaCipher, peerUDP, initLossHintPct,
		specialHook, onStartupStall, nil,
	)
}

func proxyStreamHostWithRebind(
	conn *quic.Conn,
	ctrlStream *quic.Stream,
	streamerConn net.Conn,
	isRelay bool,
	mediaMux *mediaMuxPacketConn,
	mediaCipher *mediaCipher,
	peerUDP *net.UDPAddr,
	initLossHintPct float64,
	specialHook func(action byte) bool,
	onStartupStall func(),
	rebindStreamer func(ctx context.Context) (net.Conn, error),
) {
	proxyStreamHostWithCallbacks(
		conn, ctrlStream, streamerConn, isRelay, mediaMux, mediaCipher, peerUDP, initLossHintPct,
		specialHook, onStartupStall, rebindStreamer, nil,
	)
}

type ExtendStreamHooks struct {
	AuthorizeExtend    func(payload []byte) bool
	OnVideoConfig      func(payload []byte)
	OnRegisterControl  func(sendToClient func(msgType byte, payload []byte) error, sendToStreamer func(msgType byte, payload []byte) error, disconnect func())
	OnSessionClosed    func()
	RegisterNotifyEnded func(func(reason, by string))
	MediaRxCh          <-chan mediaRawPacket
}

func proxyStreamHostWithCallbacks(
	conn *quic.Conn,
	ctrlStream *quic.Stream,
	streamerConn net.Conn,
	isRelay bool,
	mediaMux *mediaMuxPacketConn,
	mediaCipher *mediaCipher,
	peerUDP *net.UDPAddr,
	initLossHintPct float64,
	specialHook func(action byte) bool,
	onStartupStall func(),
	rebindStreamer func(ctx context.Context) (net.Conn, error),
	registerNotifyUpdating func(func()),
) {
	proxyStreamHostWithExtend(
		conn, ctrlStream, streamerConn, isRelay, mediaMux, mediaCipher, peerUDP, initLossHintPct,
		specialHook, onStartupStall, rebindStreamer, registerNotifyUpdating, nil,
	)
}

func proxyStreamHostWithExtend(
	conn *quic.Conn,
	ctrlStream *quic.Stream,
	streamerConn net.Conn,
	isRelay bool,
	mediaMux *mediaMuxPacketConn,
	mediaCipher *mediaCipher,
	peerUDP net.Addr,
	initLossHintPct float64,
	specialHook func(action byte) bool,
	onStartupStall func(),
	rebindStreamer func(ctx context.Context) (net.Conn, error),
	registerNotifyUpdating func(func()),
	extendHooks *ExtendStreamHooks,
) {
	var (
		scMu           sync.RWMutex
		activeStreamer = streamerConn
		reqWriteMu     sync.Mutex
		cfgCacheMu     sync.Mutex
		cachedHello           []byte
		cachedVideoCfg        []byte
		cachedSelectDisplay   []byte
		cachedSetVideoEncoder []byte
		cachedBitrate         []byte
		clientDiscLock atomic.Bool
	)
	getStreamer := func() net.Conn {
		scMu.RLock()
		c := activeStreamer
		scMu.RUnlock()
		return c
	}
	setStreamer := func(next net.Conn) {
		scMu.Lock()
		activeStreamer = next
		scMu.Unlock()
	}
	writeToStreamer := func(msgType byte, payload []byte, timeout time.Duration) error {
		reqWriteMu.Lock()
		defer reqWriteMu.Unlock()
		c := getStreamer()
		if c == nil {
			return io.ErrClosedPipe
		}
		if timeout > 0 {
			_ = c.SetWriteDeadline(time.Now().Add(timeout))
			defer func() { _ = c.SetWriteDeadline(time.Time{}) }()
		}
		return writeFramedPacket(c, msgType, payload)
	}

	var closeOnce sync.Once
	var closedFlag atomic.Bool
	closeBoth := func() {
		closeOnce.Do(func() {
			closedFlag.Store(true)
			_ = ctrlStream.Close()
			ctrlStream.CancelRead(0)
			if c := getStreamer(); c != nil {
				_ = c.Close()
			}
		})
	}
	defer closeBoth()

	var gotStreamerFirstPkt atomic.Bool
	if onStartupStall != nil {
		watchdogTimeout := streamerStartupWatchdogTimeout
		go func() {
			timer := time.NewTimer(watchdogTimeout)
			defer timer.Stop()
			select {
			case <-timer.C:
				if !closedFlag.Load() && !gotStreamerFirstPkt.Load() && conn.Context().Err() == nil {
					onStartupStall()
					closeBoth()
				}
			case <-conn.Context().Done():
			}
		}()
	}

	if tc, ok := streamerConn.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
	}

	var (
		ctrlWriteMu sync.Mutex
		cfgMu       sync.Mutex

		userMaxBps     uint32 = 15_000_000
		adaptiveBps    uint32 = 15_000_000
		softCeilingBps uint32 = 0
		softCeilingAt  time.Time
		lastSentCap    uint32 = 0
		lastSentPace   uint16 = 0
		lastCutAt      time.Time
		lastGrowAt     time.Time
	)
	if isRelay {
		adaptiveBps = 6_000_000
	}

	if registerNotifyUpdating != nil {
		registerNotifyUpdating(func() {
			clientDiscLock.Store(true)
			ctrlWriteMu.Lock()
			_ = ctrlStream.SetWriteDeadline(time.Now().Add(350 * time.Millisecond))
			_ = writeFramedPacket(ctrlStream, streamMsgHostUpdating, nil)
			_ = ctrlStream.SetWriteDeadline(time.Time{})
			ctrlWriteMu.Unlock()
		})
	}
	if extendHooks != nil && extendHooks.RegisterNotifyEnded != nil {
		extendHooks.RegisterNotifyEnded(func(reason, by string) {
			clientDiscLock.Store(true)
			ctrlWriteMu.Lock()
			_ = ctrlStream.SetWriteDeadline(time.Now().Add(350 * time.Millisecond))
			_ = writeFramedPacket(ctrlStream, streamMsgSessionEnded, encodeSessionEndedPayload(reason, by))
			_ = ctrlStream.SetWriteDeadline(time.Time{})
			ctrlWriteMu.Unlock()
		})
	}
	if extendHooks != nil {
		if extendHooks.OnSessionClosed != nil {
			defer extendHooks.OnSessionClosed()
		}
		if extendHooks.OnRegisterControl != nil {
			sendClientFn := func(msgType byte, payload []byte) error {
				if closedFlag.Load() {
					return io.ErrClosedPipe
				}
				ctrlWriteMu.Lock()
				defer ctrlWriteMu.Unlock()
				_ = ctrlStream.SetWriteDeadline(time.Now().Add(800 * time.Millisecond))
				defer func() { _ = ctrlStream.SetWriteDeadline(time.Time{}) }()
				return writeFramedPacket(ctrlStream, msgType, payload)
			}
			sendStreamerFn := func(msgType byte, payload []byte) error {
				return writeToStreamer(msgType, payload, 500*time.Millisecond)
			}
			discFn := func() {
				clientDiscLock.Store(true)
				closeBoth()
			}
			extendHooks.OnRegisterControl(sendClientFn, sendStreamerFn, discFn)
		}
	}

	sendBitrateCap := func(bps uint32, paceMs uint16) {
		var body [6]byte
		binary.BigEndian.PutUint32(body[:4], bps)
		binary.BigEndian.PutUint16(body[4:6], paceMs)
		cfgCacheMu.Lock()
		cachedBitrate = append([]byte(nil), body[:]...)
		cfgCacheMu.Unlock()
		_ = writeToStreamer(streamMsgSetBitrateCap, body[:], 200*time.Millisecond)
	}

	var mediaHost *p2pMediaHost
	var mHostMu sync.Mutex

	updateUserCeiling := func(payload []byte) {
		if len(payload) < 6 {
			return
		}
		w := int(binary.BigEndian.Uint16(payload[0:2]))
		h := int(binary.BigEndian.Uint16(payload[2:4]))
		fps := int(payload[4])
		mbps := uint32(payload[5])
		if mbps == 0 {
			return
		}
		if mbps > 200 {
			mbps = 200
		}
		bps := mbps * 1_000_000
		isHevc := len(payload) >= 7 && (payload[6]&0x01) != 0
		if w == 0 || h == 0 {
			w = 1920
			h = 1080
		}
		if fps == 0 {
			fps = 60
		}
		mHostMu.Lock()
		mh := mediaHost
		mHostMu.Unlock()
		if mh != nil {
			mh.SetVideoProfile(w, h, fps, bps, isHevc)
			return
		}

		initCap := bps
		if isRelay && initCap > 6_000_000 {
			// Relay paths often traverse bandwidth-policed cloud nodes; start at 6 Mbps and ramp up cleanly.
			initCap = 6_000_000
		}
		cfgMu.Lock()
		userMaxBps = bps
		adaptiveBps = initCap
		softCeilingBps = 0
		softCeilingAt = time.Time{}
		lastSentCap = initCap
		lastSentPace = 0
		lastCutAt = time.Time{}
		lastGrowAt = time.Now()
		cfgMu.Unlock()
		if initCap < bps {
			sendBitrateCap(initCap, 0)
		}
	}

	requestIDR := func() {
		_ = writeToStreamer(streamMsgRequestIDR, nil, 200*time.Millisecond)
	}

	if mediaPeer := cloneMediaPeerAddr(peerUDP); mediaMux != nil && mediaCipher != nil && mediaPeer != nil {
		var preMediaRxCh <-chan mediaRawPacket
		if extendHooks != nil {
			preMediaRxCh = extendHooks.MediaRxCh
		}
		mh := newP2PMediaHostWithMode(
			conn.Context(),
			mediaMux,
			mediaCipher,
			preMediaRxCh,
			mediaPeer,
			isRelay,
			initLossHintPct,
			userMaxBps,
			func(pl []byte) {
				_ = writeToStreamer(streamMsgInputMouseMove, pl, 80*time.Millisecond)
			},
			func(msgType byte, pl []byte) {
				_ = writeToStreamer(msgType, pl, 150*time.Millisecond)
			},
			requestIDR,
			sendBitrateCap,
			func(m p2pMediaMetrics) {
				// Defer TunnelMetrics until ldq-streamer emits its first packet (MSG_VIDEO_INFO)
				// so client initial handshake read timeouts cannot be reset by empty telemetry.
				if !gotStreamerFirstPkt.Load() {
					return
				}
				var body [16]byte
				binary.BigEndian.PutUint16(body[0:2], clampPercentX100(m.rawLossPct))
				cwnd := m.bdpKB
				if cwnd < 0 {
					cwnd = 0
				} else if cwnd > 65535 {
					cwnd = 65535
				}
				binary.BigEndian.PutUint16(body[2:4], uint16(cwnd))
				rtt := int(m.rttMs + 0.5)
				if rtt < 0 {
					rtt = 0
				} else if rtt > 65535 {
					rtt = 65535
				}
				binary.BigEndian.PutUint16(body[4:6], uint16(rtt))
				binary.BigEndian.PutUint32(body[6:10], m.capKbps)
				binary.BigEndian.PutUint16(body[10:12], clampPercentX100(m.effLossPct))
				binary.BigEndian.PutUint32(body[12:16], uint32(minUint64(m.nackTxTotal, uint64(^uint32(0)))))
				ctrlWriteMu.Lock()
				_ = ctrlStream.SetWriteDeadline(time.Now().Add(500 * time.Millisecond))
				_ = writeFramedPacket(ctrlStream, streamMsgTunnelMetrics, body[:])
				_ = ctrlStream.SetWriteDeadline(time.Time{})
				ctrlWriteMu.Unlock()
			},
		)
		mh.SetIdleTimeout(8*time.Second, func() {
			log.Printf("[host] P2P 媒体通道连续 8s 未收到控制端心跳反馈，判定对端已离线并断开会话")
			go func() {
				closeBoth()
				_ = conn.CloseWithError(0, "media peer idle timeout")
			}()
		})
		mHostMu.Lock()
		mediaHost = mh
		mHostMu.Unlock()
		defer mh.Close()
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer closeBoth()
		for {
			msgType, payload, err := readFramedPacket(ctrlStream)
			if err != nil {
				return
			}
			if msgType == streamMsgAuth {
				continue
			}
			if (msgType == streamMsgHello || msgType == streamMsgSetVideoCfg) && extendHooks != nil && extendHooks.AuthorizeExtend != nil {
				if !extendHooks.AuthorizeExtend(payload) {
					log.Printf("[host] ⛔ 拒绝未经主机端授权的无线副屏会话请求")
					clientDiscLock.Store(true)
					if conn != nil {
						_ = conn.CloseWithError(403, "extend unauthorized")
					}
					return
				}
			}
			if msgType == streamMsgHello {
				cfgCacheMu.Lock()
				cachedHello = append([]byte(nil), payload...)
				cfgCacheMu.Unlock()
			} else if msgType == streamMsgSetVideoCfg {
				cfgCacheMu.Lock()
				cachedVideoCfg = append([]byte(nil), payload...)
				cfgCacheMu.Unlock()
			} else if msgType == streamMsgSelectDisplay {
				cfgCacheMu.Lock()
				cachedSelectDisplay = append([]byte(nil), payload...)
				cfgCacheMu.Unlock()
			} else if msgType == streamMsgSetVideoEncoder {
				cfgCacheMu.Lock()
				cachedSetVideoEncoder = append([]byte(nil), payload...)
				cfgCacheMu.Unlock()
			}
			if msgType == streamMsgSpecialAction && len(payload) > 0 {
				if payload[0] == streamSpecialDiscLock || payload[0] == streamSpecialExtendDisc {
					clientDiscLock.Store(true)
				}
				if specialHook != nil && specialHook(payload[0]) {
					continue
				}
			}
			if msgType == streamMsgRequestIDR {
				mHostMu.Lock()
				mh := mediaHost
				mHostMu.Unlock()
				if mh != nil {
					mh.RequestIDR()
					continue
				}
			}
			wErr := writeToStreamer(msgType, payload, 0)
			if wErr != nil {
				if rebindStreamer != nil && !clientDiscLock.Load() && !closedFlag.Load() && conn.Context().Err() == nil {
					continue
				}
				return
			}
			if msgType == streamMsgHello || msgType == streamMsgSetVideoCfg {
				updateUserCeiling(payload)
				if extendHooks != nil && extendHooks.OnVideoConfig != nil {
					extendHooks.OnVideoConfig(payload)
				}
			}
		}
	}()

	var (
		curGop           *quic.SendStream
		awaitingIDR      bool
		needImmediateIDR bool
		lastIdrReqAt     time.Time
		idrAbortStreak   int
	)
	closeGop := func(abort bool) {
		if curGop == nil {
			return
		}
		if abort {
			curGop.CancelWrite(42)
		} else {
			_ = curGop.Close()
		}
		curGop = nil
	}
	triggerIDR := func(urgent bool) {
		now := time.Now()
		cooldown := 750 * time.Millisecond
		if urgent {
			cooldown = 200 * time.Millisecond
		}
		if lastIdrReqAt.IsZero() || now.Sub(lastIdrReqAt) >= cooldown {
			lastIdrReqAt = now
			needImmediateIDR = false
			requestIDR()
		} else if urgent {
			needImmediateIDR = true
		}
	}
	defer func() {
		closeGop(false)
		closeBoth()
		wg.Wait()
	}()

	initStats := conn.ConnectionStats()
	prevBytesSent := initStats.BytesSent
	prevBytesLost := initStats.BytesLost
	prevPktsSent := initStats.PacketsSent
	prevPktsLost := initStats.PacketsLost
	lastStatsEval := time.Now()
	lastMetricsPushAt := lastStatsEval
	lastPerfLogAt := lastStatsEval
	var perfFrames, perfIDRs, perfAborts int
	var perfBytes int64
	var queuedEstimate int64
	var ewmaLossPct float64

	sendTunnelMetrics := func(lossPct float64, st quic.ConnectionStats, capBps uint32) {
		var body [10]byte
		lossX100 := uint16(0)
		if lossPct > 0 {
			v := int(lossPct*100.0 + 0.5)
			if v > 65535 {
				v = 65535
			}
			lossX100 = uint16(v)
		}
		cwndKB := uint16(minUint64(st.CongestionWindow/1024, 65535))
		rttMs := uint16(minUint64(uint64(maxInt64(st.SmoothedRTT.Milliseconds(), 0)), 65535))
		binary.BigEndian.PutUint16(body[0:2], lossX100)
		binary.BigEndian.PutUint16(body[2:4], cwndKB)
		binary.BigEndian.PutUint16(body[4:6], rttMs)
		binary.BigEndian.PutUint32(body[6:10], capBps/1000)
		ctrlWriteMu.Lock()
		_ = ctrlStream.SetWriteDeadline(time.Now().Add(500 * time.Millisecond))
		_ = writeFramedPacket(ctrlStream, streamMsgTunnelMetrics, body[:])
		_ = ctrlStream.SetWriteDeadline(time.Time{})
		ctrlWriteMu.Unlock()
	}

	refreshQueueEstimate := func() quic.ConnectionStats {
		st := conn.ConnectionStats()
		sentDelta := int64(0)
		if st.BytesSent >= prevBytesSent {
			sentDelta = int64(st.BytesSent - prevBytesSent)
		}
		lostDelta := int64(0)
		if st.BytesLost >= prevBytesLost {
			lostDelta = int64(st.BytesLost - prevBytesLost)
		}
		progress := sentDelta - lostDelta
		if progress > 0 {
			queuedEstimate -= progress
			if queuedEstimate < 0 {
				queuedEstimate = 0
			}
		}
		prevBytesSent = st.BytesSent
		prevBytesLost = st.BytesLost
		return st
	}

	maybeAdaptBitrate := func(st quic.ConnectionStats, forceCut bool, writeStallMs int64, maxQueue int64) {
		now := time.Now()

		// Compute real-time upstream pacing delay directly from excess in-flight backlog without
		// blocking streamerConn reads (keeps 120Hz cursor updates & control flow unblocked).
		var wantPace uint16
		if queuedEstimate > maxQueue {
			excess := queuedEstimate - maxQueue
			cfgMu.Lock()
			curBps := maxUint32(adaptiveBps, 800_000)
			cfgMu.Unlock()
			ms := (excess * 8000) / int64(curBps)
			if ms < 8 {
				ms = 8
			} else if ms > 45 {
				ms = 45
			}
			wantPace = uint16(ms)
		}

		needEval := forceCut || queuedEstimate > maxQueue || now.Sub(lastStatsEval) >= 220*time.Millisecond
		if !needEval {
			cfgMu.Lock()
			changedPace := wantPace == 0 && lastSentPace != 0 && queuedEstimate <= maxQueue/2
			bpsNow := adaptiveBps
			if changedPace {
				lastSentPace = 0
			}
			cfgMu.Unlock()
			if changedPace {
				sendBitrateCap(bpsNow, 0)
			}
			return
		}
		lastStatsEval = now

		dPktsSent := uint64(0)
		dPktsLost := uint64(0)
		if st.PacketsSent >= prevPktsSent {
			dPktsSent = st.PacketsSent - prevPktsSent
		}
		if st.PacketsLost >= prevPktsLost {
			dPktsLost = st.PacketsLost - prevPktsLost
		}
		prevPktsSent = st.PacketsSent
		prevPktsLost = st.PacketsLost

		lossCongestion := (dPktsLost >= 2 && dPktsSent >= 10 && float64(dPktsLost)/float64(dPktsSent) > 0.02) ||
			(dPktsLost >= 2 && dPktsSent >= 4 && float64(dPktsLost)/float64(dPktsSent) > 0.05)
		ewmaLossPct = updateStreamLossEWMA(ewmaLossPct, dPktsSent, dPktsLost)
		rttBloat := st.MinRTT >= 10*time.Millisecond &&
			st.SmoothedRTT > st.MinRTT*2+25*time.Millisecond &&
			queuedEstimate > 32<<10
		queueCongestion := queuedEstimate > maxQueue

		rttSec := st.SmoothedRTT.Seconds()
		if rttSec < 0.015 {
			rttSec = 0.015
		}
		cwndBytes := float64(maxUint64(st.CongestionWindow, 24<<10))
		bdpBps := uint32(cwndBytes * 8.0 / rttSec * 0.85)

		cfgMu.Lock()
		ceiling := userMaxBps
		if softCeilingBps > 0 && softCeilingBps < ceiling {
			if now.Sub(softCeilingAt) < 6*time.Second {
				ceiling = softCeilingBps
			} else {
				softCeilingBps += 1_000_000
				if softCeilingBps >= userMaxBps {
					softCeilingBps = 0
				} else {
					ceiling = softCeilingBps
				}
				softCeilingAt = now
			}
		}
		curCap := adaptiveBps
		prevSentCap := lastSentCap
		prevPace := lastSentPace

		pushCap := uint32(0)
		push := false
		if forceCut || lossCongestion || rttBloat || queueCongestion || writeStallMs > 80 {
			if lastCutAt.IsZero() || now.Sub(lastCutAt) >= 220*time.Millisecond {
				nextCap := uint32((uint64(curCap) * 78) / 100)
				if (dPktsSent >= 8 || queuedEstimate > 24<<10 || forceCut) && bdpBps > 0 && bdpBps < nextCap {
					nextCap = bdpBps
				}
				if lossCongestion && isRelay && curCap >= 4_500_000 {
					sc := uint32((uint64(curCap) * 85) / 100)
					if sc < 4_200_000 {
						sc = 4_200_000
					}
					softCeilingBps = sc
					softCeilingAt = now
				}
				floorBps := uint32(1_000_000)
				if isRelay {
					floorBps = 800_000
				}
				if nextCap < floorBps {
					nextCap = floorBps
				}
				if ceiling < nextCap {
					nextCap = ceiling
				}
				adaptiveBps = nextCap
				lastCutAt = now
				lastGrowAt = now
				if prevSentCap == 0 || absDiffU32(nextCap, prevSentCap) >= prevSentCap/12 || nextCap == floorBps || wantPace != prevPace {
					lastSentCap = nextCap
					lastSentPace = wantPace
					pushCap = nextCap
					push = true
				}
			} else if wantPace != prevPace && (wantPace == 0 || wantPace > prevPace+4) {
				lastSentPace = wantPace
				pushCap = curCap
				push = true
			}
		} else if curCap < ceiling && dPktsSent >= 6 && queuedEstimate <= maxQueue/2 && ewmaLossPct < 1.2 && now.Sub(lastGrowAt) >= 400*time.Millisecond {
			step := uint32(1_000_000)
			if isRelay {
				step = 750_000
			}
			nextCap := curCap + step
			// Allow probing modestly above current BDP so QUIC exits app-limited state cleanly without bursting.
			bdpProbeLimit := bdpBps + 1_500_000
			if bdpProbeLimit > ceiling {
				bdpProbeLimit = ceiling
			}
			if nextCap > bdpProbeLimit && bdpProbeLimit > curCap {
				nextCap = bdpProbeLimit
			}
			if nextCap > ceiling {
				nextCap = ceiling
			}
			adaptiveBps = nextCap
			lastGrowAt = now
			if prevSentCap == 0 || absDiffU32(nextCap, prevSentCap) >= prevSentCap/12 || nextCap == ceiling || wantPace != prevPace {
				lastSentCap = nextCap
				lastSentPace = wantPace
				pushCap = nextCap
				push = true
			}
		} else if wantPace != prevPace {
			lastSentPace = wantPace
			pushCap = curCap
			push = true
		}
		capSnapshot := adaptiveBps
		cfgMu.Unlock()

		if push {
			sendBitrateCap(pushCap, wantPace)
		}
		if now.Sub(lastMetricsPushAt) >= 500*time.Millisecond {
			lastMetricsPushAt = now
			if gotStreamerFirstPkt.Load() {
				sendTunnelMetrics(ewmaLossPct, st, capSnapshot)
			}
		}
	}

	dgramCaps := conn.ConnectionState().SupportsDatagrams
	canSendDatagram := dgramCaps.Local && dgramCaps.Remote

	mHostMu.Lock()
	activeMedia := mediaHost
	mHostMu.Unlock()

	var (
		frameSeqOffset  uint32
		maxAdjFrameSeq  uint32
		prevRawFrameSeq uint32
		hasPrevRawSeq   bool
		gotVideoFrame   bool
		rebindCount     int
		rebindStreak    int
		preFrameRebinds int
	)

	replayCachedConfig := func(dst net.Conn) error {
		cfgCacheMu.Lock()
		hCopy := append([]byte(nil), cachedHello...)
		vCopy := append([]byte(nil), cachedVideoCfg...)
		dCopy := append([]byte(nil), cachedSelectDisplay...)
		eCopy := append([]byte(nil), cachedSetVideoEncoder...)
		bCopy := append([]byte(nil), cachedBitrate...)
		cfgCacheMu.Unlock()

		reqWriteMu.Lock()
		defer reqWriteMu.Unlock()
		_ = dst.SetWriteDeadline(time.Now().Add(1500 * time.Millisecond))
		defer func() { _ = dst.SetWriteDeadline(time.Time{}) }()
		if len(hCopy) > 0 {
			if err := writeFramedPacket(dst, streamMsgHello, hCopy); err != nil {
				return err
			}
		}
		if len(vCopy) > 0 {
			if err := writeFramedPacket(dst, streamMsgSetVideoCfg, vCopy); err != nil {
				return err
			}
		}
		if len(dCopy) > 0 {
			if err := writeFramedPacket(dst, streamMsgSelectDisplay, dCopy); err != nil {
				return err
			}
		}
		if len(eCopy) > 0 {
			if err := writeFramedPacket(dst, streamMsgSetVideoEncoder, eCopy); err != nil {
				return err
			}
		}
		if len(bCopy) > 0 {
			if err := writeFramedPacket(dst, streamMsgSetBitrateCap, bCopy); err != nil {
				return err
			}
		}
		return nil
	}

	sConn := streamerConn
	sawSessionEnded := false
	for {
		var st quic.ConnectionStats
		var maxQueue int64
		if activeMedia == nil {
			// Target <= 0.75 BDP queued inside quic-go [24KB, 128KB]; throttle upstream cleanly via
			// paceMs hints instead of blocking streamerConn reads, only sleeping briefly on extreme backlog.
			st = refreshQueueEstimate()
			maxQueue = int64(maxUint64((st.CongestionWindow*3)/4, 24<<10))
			if maxQueue > 128<<10 {
				maxQueue = 128 << 10
			}
			if queuedEstimate > maxQueue*3 {
				select {
				case <-conn.Context().Done():
					return
				case <-time.After(8 * time.Millisecond):
				}
				st = refreshQueueEstimate()
			}
			maybeAdaptBitrate(st, false, 0, maxQueue)
		}

		msgType, payload, err := readFramedPacket(sConn)
		if err != nil {
			canRebind := !sawSessionEnded && rebindStreak < 2 &&
				(gotVideoFrame || (!gotStreamerFirstPkt.Load() && preFrameRebinds < 1))
			if canRebind && rebindStreamer != nil && !clientDiscLock.Load() && !closedFlag.Load() &&
				conn.Context().Err() == nil && rebindCount < 8 {
				rebindCount++
				rebindStreak++
				if !gotVideoFrame {
					preFrameRebinds++
				}
				_ = sConn.Close()
				closeGop(false)
				awaitingIDR = false
				idrAbortStreak = 0
				backoff := time.Duration(rebindStreak) * 250 * time.Millisecond
				select {
				case <-conn.Context().Done():
					return
				case <-time.After(backoff):
				}
				if clientDiscLock.Load() || closedFlag.Load() || conn.Context().Err() != nil {
					return
				}
				nextConn, rErr := rebindStreamer(conn.Context())
				if rErr == nil && nextConn != nil {
					if tc, ok := nextConn.(*net.TCPConn); ok {
						_ = tc.SetNoDelay(true)
					}
					if repErr := replayCachedConfig(nextConn); repErr == nil {
						frameSeqOffset = maxAdjFrameSeq
						prevRawFrameSeq = 0
						hasPrevRawSeq = false
						setStreamer(nextConn)
						sConn = nextConn
						log.Printf("[host] 🔁 已重连串流捕获端，等待首帧 (attempt=%d streak=%d seqOffset=%d)",
							rebindCount, rebindStreak, frameSeqOffset)
						continue
					}
					_ = nextConn.Close()
				} else if rErr != nil {
					log.Printf("[host] ⚠️ 迁移串流捕获端失败: %v", rErr)
				}
			}
			return
		}
		gotStreamerFirstPkt.Store(true)
		if msgType == streamMsgVideoFrame {
			gotVideoFrame = true
			rebindStreak = 0
		}
		if msgType == streamMsgVideoFrame && len(payload) >= 13 {
			rawSeq := binary.BigEndian.Uint32(payload[9:13])
			if hasPrevRawSeq && rawSeq > 0 && rawSeq <= prevRawFrameSeq {
				frameSeqOffset = maxAdjFrameSeq
			}
			prevRawFrameSeq = rawSeq
			hasPrevRawSeq = true
			adjSeq := frameSeqOffset + rawSeq
			binary.BigEndian.PutUint32(payload[9:13], adjSeq)
			if adjSeq > maxAdjFrameSeq {
				maxAdjFrameSeq = adjSeq
			}
		}
		if msgType != streamMsgVideoFrame {
			if msgType == streamMsgSessionEnded {
				sawSessionEnded = true
			}
			if msgType == streamMsgCursorState && len(payload) <= 64 && (len(payload) == 0 || (payload[0]&0x02) == 0) {
				if activeMedia != nil {
					activeMedia.EnqueueCursor(payload)
					continue
				}
				if canSendDatagram {
					dgram := make([]byte, 2+len(payload))
					dgram[0] = dgramKindFramed
					dgram[1] = msgType
					copy(dgram[2:], payload)
					if conn.SendDatagram(dgram) == nil {
						continue
					}
				}
			}
			ctrlWriteMu.Lock()
			_ = ctrlStream.SetWriteDeadline(time.Now().Add(1500 * time.Millisecond))
			wErr := writeFramedPacket(ctrlStream, msgType, payload)
			_ = ctrlStream.SetWriteDeadline(time.Time{})
			ctrlWriteMu.Unlock()
			if wErr != nil {
				return
			}
			continue
		}

		if activeMedia != nil {
			activeMedia.EnqueueVideoFrame(payload)
			continue
		}

		logPerfIfDue := func(st quic.ConnectionStats) {
			if nowPerf := time.Now(); nowPerf.Sub(lastPerfLogAt) >= time.Second {
				dtSec := nowPerf.Sub(lastPerfLogAt).Seconds()
				cfgMu.Lock()
				capKbps := adaptiveBps / 1000
				paceNow := lastSentPace
				cfgMu.Unlock()
				avgKB := 0
				if perfFrames > 0 {
					avgKB = int(perfBytes/int64(perfFrames)) / 1024
				}
				log.Printf("[host-perf] fps=%.1f mbps=%.2f avgKB=%d idr=%d aborts=%d awaitIDR=%v capKbps=%d paceMs=%d qKB=%d cwndKB=%d rttMs=%.1f minRttMs=%.1f lostPkts=%d",
					float64(perfFrames)/dtSec, (float64(perfBytes)*8.0/dtSec)/1_000_000.0, avgKB, perfIDRs, perfAborts,
					awaitingIDR, capKbps, paceNow, queuedEstimate/1024, st.CongestionWindow/1024,
					float64(st.SmoothedRTT.Microseconds())/1000.0, float64(st.MinRTT.Microseconds())/1000.0,
					st.PacketsLost)
				lastPerfLogAt = nowPerf
				perfFrames, perfIDRs, perfAborts, perfBytes = 0, 0, 0, 0
			}
		}

		isIDR := len(payload) > 0 && (payload[0]&streamVideoFlagIDR) != 0
		if awaitingIDR && !isIDR {
			triggerIDR(needImmediateIDR)
			logPerfIfDue(refreshQueueEstimate())
			continue
		}
		if isIDR || curGop == nil {
			closeGop(false)
			uni, uErr := conn.OpenUniStream()
			if uErr != nil {
				log.Printf("[host] OpenUniStream failed: %v", uErr)
				return
			}
			if _, wErr := uni.Write([]byte{streamTypeStreamVideoUni}); wErr != nil {
				uni.CancelWrite(42)
				return
			}
			curGop = uni
		}

		writeTimeout := computeStreamWriteTimeoutWithCwnd(isIDR, isRelay, idrAbortStreak, st.SmoothedRTT, st.CongestionWindow)
		_ = curGop.SetWriteDeadline(time.Now().Add(writeTimeout))
		wStart := time.Now()
		wErr := writeFramedPacket(curGop, msgType, payload)
		wElapsed := time.Since(wStart)
		if wErr != nil {
			perfAborts++
			closeGop(true)
			awaitingIDR = true
			if isIDR {
				idrAbortStreak++
			}
			stAfter := refreshQueueEstimate()
			maybeAdaptBitrate(stAfter, true, wElapsed.Milliseconds(), maxQueue)
			triggerIDR(true)
			logPerfIfDue(stAfter)
		} else {
			_ = curGop.SetWriteDeadline(time.Time{})
			if isIDR || curGop != nil {
				awaitingIDR = false
				needImmediateIDR = false
			}
			if isIDR {
				idrAbortStreak = 0
			}
			perfFrames++
			perfBytes += int64(len(payload))
			if isIDR {
				perfIDRs++
			}
			queuedEstimate += int64(5 + len(payload))
			stAfter := refreshQueueEstimate()
			if wElapsed > 80*time.Millisecond {
				maybeAdaptBitrate(stAfter, true, wElapsed.Milliseconds(), maxQueue)
			}
			logPerfIfDue(stAfter)
		}
	}
}

func computeStreamWriteTimeout(isIDR bool, isRelay bool, idrAbortStreak int, rtt time.Duration) time.Duration {
	return computeStreamWriteTimeoutWithCwnd(isIDR, isRelay, idrAbortStreak, rtt, 0)
}

func computeStreamWriteTimeoutWithCwnd(isIDR bool, isRelay bool, idrAbortStreak int, rtt time.Duration, cwndBytes uint64) time.Duration {
	if !isIDR {
		timeout := 400 * time.Millisecond
		lowCwnd := cwndBytes > 0 && cwndBytes < 20<<10
		if isRelay || lowCwnd {
			// On relayed paths or starved congestion windows (< 20 KB), give P-frames slightly more
			// room for 1-2 PTO retransmissions so recoverable frames do not cascade into giant IDRs.
			timeout = 650 * time.Millisecond
			if rtt > 0 {
				scaled := rtt * 8
				if scaled > timeout {
					timeout = scaled
				}
			}
			if timeout > 1400*time.Millisecond {
				timeout = 1400 * time.Millisecond
			}
		}
		return timeout
	}

	timeout := 2200 * time.Millisecond
	switch {
	case idrAbortStreak >= 3:
		timeout = 10000 * time.Millisecond
	case idrAbortStreak == 2:
		timeout = 7000 * time.Millisecond
	case idrAbortStreak == 1:
		timeout = 4500 * time.Millisecond
	}
	if rtt > 150*time.Millisecond {
		maxCap := 3500 * time.Millisecond
		scaled := rtt * 14
		if idrAbortStreak > 0 {
			maxCap = 12000 * time.Millisecond
			scaled = rtt * 20
		}
		if scaled > maxCap {
			scaled = maxCap
		}
		if scaled > timeout {
			timeout = scaled
		}
	}
	return timeout
}

func updateStreamLossEWMA(prevPct float64, dSent, dLost uint64) float64 {
	if prevPct < 0 {
		prevPct = 0
	}
	if dSent >= 6 {
		lost := minUint64(dLost, dSent)
		instLoss := float64(lost) * 100.0 / float64(dSent)
		return prevPct*0.55 + instLoss*0.45
	}
	if dLost > 0 {
		denom := dSent
		if dLost > denom {
			denom = dLost
		}
		instLoss := float64(dLost) * 100.0 / float64(denom)
		alpha := 0.20 + 0.04*float64(minUint64(dSent, 5))
		return prevPct*(1.0-alpha) + instLoss*alpha
	}
	if dSent > 0 {
		return prevPct * 0.90
	}
	// Stalled or idle interval: preserve recent path loss instead of decaying steeply.
	return prevPct * 0.96
}

func maxUint32(a, b uint32) uint32 {
	if a > b {
		return a
	}
	return b
}

func maxDuration(a, b time.Duration) time.Duration {
	if a > b {
		return a
	}
	return b
}

func maxUint64(a, b uint64) uint64 {
	if a > b {
		return a
	}
	return b
}

func minUint64(a, b uint64) uint64 {
	if a < b {
		return a
	}
	return b
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func absDiffU32(a, b uint32) uint32 {
	if a > b {
		return a - b
	}
	return b - a
}

// proxyStreamClient bridges an Android local DirectStream TCP socket to a bidirectional QUIC
// control stream while merging per-GOP incoming unidirectional video streams without tearing.
func proxyStreamClient(ctx context.Context, qConn *quic.Conn, ctrlStream *quic.Stream, tcpConn net.Conn) {
	proxyStreamClientWithMetrics(ctx, qConn, ctrlStream, tcpConn, nil)
}

func proxyStreamClientWithMetrics(
	ctx context.Context,
	qConn *quic.Conn,
	ctrlStream *quic.Stream,
	tcpConn net.Conn,
	onMetrics func(lossPct float64, cwndKB uint16, rttMs uint16, capKbps uint32),
) {
	proxyStreamClientInternal(ctx, qConn, ctrlStream, tcpConn, nil, nil, nil, nil, false, nil, func(rawLoss, _ float64, cwndKB, rttMs uint16, capKbps uint32) {
		if onMetrics != nil {
			onMetrics(rawLoss, cwndKB, rttMs, capKbps)
		}
	}, nil, nil)
}

func proxyStreamClientWithMedia(
	ctx context.Context,
	qConn *quic.Conn,
	ctrlStream *quic.Stream,
	tcpConn net.Conn,
	mediaMux *mediaMuxPacketConn,
	mediaCipher *mediaCipher,
	peerUDP *net.UDPAddr,
	onMediaSession func(mc *p2pMediaClient),
	onMetrics func(rawLossPct, effLossPct float64, cwndKB uint16, rttMs uint16, capKbps uint32),
) {
	proxyStreamClientInternal(ctx, qConn, ctrlStream, tcpConn, mediaMux, mediaCipher, nil, peerUDP, false, onMediaSession, onMetrics, nil, nil)
}

func proxyStreamClientWithCallbacks(
	ctx context.Context,
	qConn *quic.Conn,
	ctrlStream *quic.Stream,
	tcpConn net.Conn,
	mediaMux *mediaMuxPacketConn,
	mediaCipher *mediaCipher,
	peerUDP *net.UDPAddr,
	onMediaSession func(mc *p2pMediaClient),
	onMetrics func(rawLossPct, effLossPct float64, cwndKB uint16, rttMs uint16, capKbps uint32),
	onHostUpdating func(),
) {
	proxyStreamClientInternal(ctx, qConn, ctrlStream, tcpConn, mediaMux, mediaCipher, nil, peerUDP, false, onMediaSession, onMetrics, onHostUpdating, nil)
}

func proxyStreamClientWithCallbacksAndEnded(
	ctx context.Context,
	qConn *quic.Conn,
	ctrlStream *quic.Stream,
	tcpConn net.Conn,
	mediaMux *mediaMuxPacketConn,
	mediaCipher *mediaCipher,
	peerUDP *net.UDPAddr,
	onMediaSession func(mc *p2pMediaClient),
	onMetrics func(rawLossPct, effLossPct float64, cwndKB uint16, rttMs uint16, capKbps uint32),
	onHostUpdating func(),
	onSessionEnded func(reason, by string),
) {
	proxyStreamClientInternal(ctx, qConn, ctrlStream, tcpConn, mediaMux, mediaCipher, nil, peerUDP, false, onMediaSession, onMetrics, onHostUpdating, onSessionEnded)
}

func proxyStreamClientWithMediaRxCh(
	ctx context.Context,
	qConn *quic.Conn,
	ctrlStream *quic.Stream,
	tcpConn net.Conn,
	mediaMux *mediaMuxPacketConn,
	mediaCipher *mediaCipher,
	mediaRxCh <-chan mediaRawPacket,
	peerUDP *net.UDPAddr,
	onMediaSession func(mc *p2pMediaClient),
	onMetrics func(rawLossPct, effLossPct float64, cwndKB uint16, rttMs uint16, capKbps uint32),
	onHostUpdating func(),
) {
	proxyStreamClientInternal(ctx, qConn, ctrlStream, tcpConn, mediaMux, mediaCipher, mediaRxCh, peerUDP, false, onMediaSession, onMetrics, onHostUpdating, nil)
}

func proxyStreamClientWithMediaRxChAndEnded(
	ctx context.Context,
	qConn *quic.Conn,
	ctrlStream *quic.Stream,
	tcpConn net.Conn,
	mediaMux *mediaMuxPacketConn,
	mediaCipher *mediaCipher,
	mediaRxCh <-chan mediaRawPacket,
	peerUDP net.Addr,
	onMediaSession func(mc *p2pMediaClient),
	onMetrics func(rawLossPct, effLossPct float64, cwndKB uint16, rttMs uint16, capKbps uint32),
	onHostUpdating func(),
	onSessionEnded func(reason, by string),
) {
	proxyStreamClientInternal(ctx, qConn, ctrlStream, tcpConn, mediaMux, mediaCipher, mediaRxCh, peerUDP, false, onMediaSession, onMetrics, onHostUpdating, onSessionEnded)
}

func proxyStreamClientWithMediaRxChModeAndEnded(
	ctx context.Context,
	qConn *quic.Conn,
	ctrlStream *quic.Stream,
	tcpConn net.Conn,
	mediaMux *mediaMuxPacketConn,
	mediaCipher *mediaCipher,
	mediaRxCh <-chan mediaRawPacket,
	peerUDP net.Addr,
	isRelay bool,
	onMediaSession func(mc *p2pMediaClient),
	onMetrics func(rawLossPct, effLossPct float64, cwndKB uint16, rttMs uint16, capKbps uint32),
	onHostUpdating func(),
	onSessionEnded func(reason, by string),
) {
	proxyStreamClientInternal(ctx, qConn, ctrlStream, tcpConn, mediaMux, mediaCipher, mediaRxCh, peerUDP, isRelay, onMediaSession, onMetrics, onHostUpdating, onSessionEnded)
}

func proxyStreamClientInternal(
	ctx context.Context,
	qConn *quic.Conn,
	ctrlStream *quic.Stream,
	tcpConn net.Conn,
	mediaMux *mediaMuxPacketConn,
	mediaCipher *mediaCipher,
	mediaRxCh <-chan mediaRawPacket,
	peerUDP net.Addr,
	isRelay bool,
	onMediaSession func(mc *p2pMediaClient),
	onMetrics func(rawLossPct, effLossPct float64, cwndKB uint16, rttMs uint16, capKbps uint32),
	onHostUpdating func(),
	onSessionEnded func(reason, by string),
) {
	sessCtx, cancel := context.WithCancel(ctx)
	var closeOnce sync.Once
	closeBoth := func() {
		closeOnce.Do(func() {
			cancel()
			_ = ctrlStream.Close()
			ctrlStream.CancelRead(0)
			_ = tcpConn.Close()
		})
	}
	defer closeBoth()

	var (
		tcpWriteMu  sync.Mutex
		ctrlWriteMu sync.Mutex
		wg          sync.WaitGroup
		idrReqCh    chan struct{}
	)
	writeCtrl := func(msgType byte, payload []byte, timeout time.Duration) error {
		ctrlWriteMu.Lock()
		defer ctrlWriteMu.Unlock()
		if timeout > 0 {
			_ = ctrlStream.SetWriteDeadline(time.Now().Add(timeout))
			defer func() { _ = ctrlStream.SetWriteDeadline(time.Time{}) }()
		}
		return writeFramedPacket(ctrlStream, msgType, payload)
	}

	var mediaCli *p2pMediaClient
	if mediaPeer := cloneMediaPeerAddr(peerUDP); mediaMux != nil && mediaCipher != nil && mediaPeer != nil {
		idrReqCh = make(chan struct{}, 1)
		mc := newP2PMediaClientWithMode(
			sessCtx,
			mediaMux,
			mediaCipher,
			mediaRxCh,
			mediaPeer,
			isRelay,
			func(pl []byte) {
				tcpWriteMu.Lock()
				wErr := writeFramedPacket(tcpConn, streamMsgVideoFrame, pl)
				tcpWriteMu.Unlock()
				if wErr != nil {
					closeBoth()
				}
			},
			func(pl []byte) {
				tcpWriteMu.Lock()
				wErr := writeFramedPacket(tcpConn, streamMsgCursorState, pl)
				tcpWriteMu.Unlock()
				if wErr != nil {
					closeBoth()
				}
			},
		)
		mc.SetOnRequestIDR(func() {
			select {
			case idrReqCh <- struct{}{}:
			default:
			}
		})
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-sessCtx.Done():
					return
				case <-idrReqCh:
					if err := writeCtrl(streamMsgRequestIDR, nil, 300*time.Millisecond); err != nil {
						return
					}
				}
			}
		}()
		mediaCli = mc
		if onMediaSession != nil {
			onMediaSession(mc)
			defer onMediaSession(nil)
		}
		defer mc.Close()
	}

	wg.Add(3)

	// 1. Local Android app -> Host streamer
	go func() {
		defer wg.Done()
		defer closeBoth()
		if mediaCli == nil {
			_, _ = io.Copy(ctrlStream, tcpConn)
			return
		}
		for {
			msgType, payload, err := readFramedPacket(tcpConn)
			if err != nil {
				return
			}
			switch msgType {
			case streamMsgInputMouseMove:
				mediaCli.SendInputMove(payload)
			case streamMsgInputKey, streamMsgInputMouseBtn, streamMsgInputMouseWheel:
				mediaCli.SendInputDiscrete(msgType, payload)
			default:
				if wErr := writeCtrl(msgType, payload, 0); wErr != nil {
					return
				}
			}
		}
	}()

	// 2. Host control/metadata/cursor -> Local Android app
	go func() {
		defer wg.Done()
		defer closeBoth()
		var notifyOnce sync.Once
		notifyHostUpdating := func() {
			notifyOnce.Do(func() {
				if onHostUpdating != nil {
					onHostUpdating()
				}
			})
		}
		var notifyEndOnce sync.Once
		notifySessionEnded := func(reason, by string) {
			notifyEndOnce.Do(func() {
				if onSessionEnded != nil && reason != "" {
					onSessionEnded(reason, by)
				}
			})
		}
		for {
			msgType, payload, err := readFramedPacket(ctrlStream)
			if err != nil {
				if isHostUpdatingQUICError(err) || (qConn != nil && isHostUpdatingQUICError(context.Cause(qConn.Context()))) {
					notifyHostUpdating()
					tcpWriteMu.Lock()
					_ = tcpConn.SetWriteDeadline(time.Now().Add(250 * time.Millisecond))
					_ = writeFramedPacket(tcpConn, streamMsgHostUpdating, nil)
					_ = tcpConn.SetWriteDeadline(time.Time{})
					tcpWriteMu.Unlock()
				} else if endReason, endBy, ok := isSessionEndedQUICError(err); ok {
					notifySessionEnded(endReason, endBy)
					tcpWriteMu.Lock()
					_ = tcpConn.SetWriteDeadline(time.Now().Add(250 * time.Millisecond))
					_ = writeFramedPacket(tcpConn, streamMsgSessionEnded, encodeSessionEndedPayload(endReason, endBy))
					_ = tcpConn.SetWriteDeadline(time.Time{})
					tcpWriteMu.Unlock()
				} else if qConn != nil {
					if endReason, endBy, ok := isSessionEndedQUICError(context.Cause(qConn.Context())); ok {
						notifySessionEnded(endReason, endBy)
						tcpWriteMu.Lock()
						_ = tcpConn.SetWriteDeadline(time.Now().Add(250 * time.Millisecond))
						_ = writeFramedPacket(tcpConn, streamMsgSessionEnded, encodeSessionEndedPayload(endReason, endBy))
						_ = tcpConn.SetWriteDeadline(time.Time{})
						tcpWriteMu.Unlock()
					}
				}
				return
			}
			if msgType == streamMsgAuth {
				continue
			}
			if msgType == streamMsgHostUpdating {
				notifyHostUpdating()
			}
			if msgType == streamMsgSessionEnded {
				endReason, endBy := decodeSessionEndedPayload(payload)
				if endReason == "" {
					endReason = SessionEndedReasonKicked
				}
				notifySessionEnded(endReason, endBy)
			}
			if msgType == streamMsgTunnelMetrics && len(payload) >= 10 {
				rawLossPct := float64(binary.BigEndian.Uint16(payload[0:2])) / 100.0
				cwndKB := binary.BigEndian.Uint16(payload[2:4])
				rttMs := binary.BigEndian.Uint16(payload[4:6])
				capKbps := binary.BigEndian.Uint32(payload[6:10])
				effLossPct := rawLossPct
				if len(payload) >= 12 {
					effLossPct = float64(binary.BigEndian.Uint16(payload[10:12])) / 100.0
				}
				if mediaCli != nil && rttMs > 0 {
					mediaCli.UpdateRTT(float64(rttMs))
				}
				if onMetrics != nil {
					onMetrics(rawLossPct, effLossPct, cwndKB, rttMs, capKbps)
				}
			}
			tcpWriteMu.Lock()
			wErr := writeFramedPacket(tcpConn, msgType, payload)
			tcpWriteMu.Unlock()
			if wErr != nil {
				return
			}
		}
	}()

	// 2b. Unreliable datagram lane for zero-HOL cursor updates (optional; closes cleanly if disabled)
	if qConn.ConnectionState().SupportsDatagrams.Local && qConn.ConnectionState().SupportsDatagrams.Remote {
		go func() {
			for {
				dgram, err := qConn.ReceiveDatagram(sessCtx)
				if err != nil {
					return
				}
				if len(dgram) < 2 || dgram[0] != dgramKindFramed {
					continue
				}
				tcpWriteMu.Lock()
				wErr := writeFramedPacket(tcpConn, dgram[1], dgram[2:])
				tcpWriteMu.Unlock()
				if wErr != nil {
					return
				}
			}
		}()
	}

	// 3. Per-GOP unidirectional video streams -> Local Android app (strictly ordered across GOP switches)
	var activeIDRSeq uint32
	go func() {
		defer wg.Done()
		for {
			uni, err := qConn.AcceptUniStream(sessCtx)
			if err != nil {
				return
			}
			go func(us *quic.ReceiveStream) {
				var hdr [1]byte
				if _, err := io.ReadFull(us, hdr[:]); err != nil {
					us.CancelRead(0)
					return
				}
				if hdr[0] != streamTypeStreamVideoUni {
					us.CancelRead(0)
					return
				}
				var streamIDRSeq uint32
				for {
					msgType, payload, err := readFramedPacket(us)
					if err != nil {
						us.CancelRead(0)
						return
					}
					tcpWriteMu.Lock()
					stale := false
					if msgType == streamMsgVideoFrame && len(payload) >= 13 {
						seq := binary.BigEndian.Uint32(payload[9:13])
						isIDR := (payload[0] & streamVideoFlagIDR) != 0
						if isIDR {
							if seq < activeIDRSeq {
								stale = true
							} else {
								activeIDRSeq = seq
								streamIDRSeq = seq
							}
						} else if streamIDRSeq < activeIDRSeq || seq < activeIDRSeq {
							stale = true
						}
					}
					if stale {
						tcpWriteMu.Unlock()
						us.CancelRead(0)
						return
					}
					wErr := writeFramedPacket(tcpConn, msgType, payload)
					tcpWriteMu.Unlock()
					if wErr != nil {
						us.CancelRead(0)
						closeBoth()
						return
					}
				}
			}(uni)
		}
	}()

	wg.Wait()
}

func probeRelayMediaHost(
	ctx context.Context,
	mux *mediaMuxPacketConn,
	cipher *mediaCipher,
	rxCh <-chan mediaRawPacket,
	peer net.Addr,
	timeout time.Duration,
) (net.Addr, bool) {
	if mux == nil || cipher == nil || rxCh == nil || peer == nil {
		return peer, false
	}
	if timeout <= 0 {
		timeout = 480 * time.Millisecond
	}
	nVal := uint32(time.Now().UnixNano()) ^ uint32(cipher.sessionID) ^ uint32(cipher.sessionID>>32)
	if nVal == 0 {
		nVal = 0x5A3C96E1
	}
	var pingPlain [6]byte
	pingPlain[0] = mediaPktProbe
	pingPlain[1] = 0x01
	binary.BigEndian.PutUint32(pingPlain[2:6], nVal)

	sendPing := func() {
		_, wire := cipher.Seal(pingPlain[:])
		_ = mux.SendRawAddr(wire, peer)
	}
	sendPing()

	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	retryTick := time.NewTicker(90 * time.Millisecond)
	defer retryTick.Stop()
	scratch := make([]byte, 256)

	for {
		select {
		case <-ctx.Done():
			return peer, false
		case <-deadline.C:
			return peer, false
		case <-retryTick.C:
			sendPing()
		case raw, ok := <-rxCh:
			if !ok {
				return peer, false
			}
			_, plain, decOK := cipher.Open(raw.data, scratch)
			if !decOK || len(plain) < 6 || plain[0] != mediaPktProbe {
				continue
			}
			if plain[1] == 0x02 &&
				plain[2] == pingPlain[2] &&
				plain[3] == pingPlain[3] &&
				plain[4] == pingPlain[4] &&
				plain[5] == pingPlain[5] {
				if updated := raw.peerNetAddr(); updated != nil {
					return updated, true
				}
				return peer, true
			}
		}
	}
}

func waitClientCtrlAckWithMediaProbe(
	ctx context.Context,
	st *quic.Stream,
	mux *mediaMuxPacketConn,
	cipher *mediaCipher,
	rxCh <-chan mediaRawPacket,
	peer net.Addr,
) (byte, error) {
	if mux == nil || cipher == nil || rxCh == nil || peer == nil {
		var ack [1]byte
		_, err := io.ReadFull(st, ack[:])
		return ack[0], err
	}
	type ackResult struct {
		val byte
		err error
	}
	ackCh := make(chan ackResult, 1)
	go func() {
		var ack [1]byte
		_, err := io.ReadFull(st, ack[:])
		ackCh <- ackResult{val: ack[0], err: err}
	}()

	scratch := make([]byte, 256)
	for {
		select {
		case res := <-ackCh:
			return res.val, res.err
		case <-ctx.Done():
			_ = st.SetReadDeadline(time.Now())
			st.CancelRead(0)
			res := <-ackCh
			if res.err != nil {
				return 0, res.err
			}
			return 0, ctx.Err()
		case raw, ok := <-rxCh:
			if !ok {
				res := <-ackCh
				return res.val, res.err
			}
			_, plain, decOK := cipher.Open(raw.data, scratch)
			if !decOK || len(plain) < 6 || plain[0] != mediaPktProbe || plain[1] != 0x01 {
				continue
			}
			var pong [6]byte
			pong[0] = mediaPktProbe
			pong[1] = 0x02
			copy(pong[2:6], plain[2:6])
			dst := raw.peerNetAddr()
			if dst == nil {
				dst = peer
			}
			for i := 0; i < 2; i++ {
				_, sealed := cipher.Seal(pong[:])
				_ = mux.SendRawAddr(sealed, dst)
			}
		}
	}
}
