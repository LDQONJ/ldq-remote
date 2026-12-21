package tunnel

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/quic-go/quic-go"
)

// relayMuxAddr wraps a relay UDP endpoint + server-assigned client slotID so quic-go
// isolates connections from multiple clients routed through the same relay server IP:port.
type relayMuxAddr struct {
	server *net.UDPAddr
	slotID uint32
}

func (a *relayMuxAddr) Network() string {
	return "udp-relay-mux"
}

func (a *relayMuxAddr) String() string {
	if a == nil || a.server == nil {
		return "relaymux://"
	}
	return fmt.Sprintf("relaymux://%s#%d", a.server.String(), a.slotID)
}

var (
	mediaMagic       = [4]byte{0x1E, 'L', 'D', 'M'}
	mediaNonceHost   = [4]byte{'L', 'H', '2', 'C'}
	mediaNonceClient = [4]byte{'L', 'C', '2', 'H'}
)

const (
	mediaHeaderBytes  = 20 // [4B magic][8B sessionID][8B counter]
	mediaGCMTagBytes  = 16
	mediaMinWireBytes = mediaHeaderBytes + mediaGCMTagBytes + 1
	mediaEKMLabel     = "ldq-media-aead-v1"
	mediaRxChanCap    = 2048
	ctrlRxChanCap     = 256
)

func isMediaPacket(b []byte) bool {
	return len(b) >= mediaHeaderBytes &&
		b[0] == mediaMagic[0] &&
		b[1] == mediaMagic[1] &&
		b[2] == mediaMagic[2] &&
		b[3] == mediaMagic[3]
}

type mediaCipher struct {
	sessionID uint64
	isHost    bool
	txAEAD    cipher.AEAD
	rxAEAD    cipher.AEAD
	txPrefix  [4]byte
	rxPrefix  [4]byte

	txCounter atomic.Uint64

	rxMu     sync.Mutex
	rxMax    uint64
	rxBitmap [4]uint64 // 256-packet sliding anti-replay window
}

func newMediaCipherFromEKM(conn *quic.Conn, isHost bool) (*mediaCipher, error) {
	if conn == nil {
		return nil, errors.New("nil QUIC connection for media cipher")
	}
	tlsState := conn.ConnectionState().TLS
	ekm, err := tlsState.ExportKeyingMaterial(mediaEKMLabel, nil, 72)
	if err != nil {
		return nil, err
	}
	var txKey, rxKey []byte
	var txPrefix, rxPrefix [4]byte
	if isHost {
		txKey, rxKey = ekm[0:32], ekm[32:64]
		txPrefix, rxPrefix = mediaNonceHost, mediaNonceClient
	} else {
		txKey, rxKey = ekm[32:64], ekm[0:32]
		txPrefix, rxPrefix = mediaNonceClient, mediaNonceHost
	}
	txBlock, err := aes.NewCipher(txKey)
	if err != nil {
		return nil, err
	}
	txAEAD, err := cipher.NewGCM(txBlock)
	if err != nil {
		return nil, err
	}
	rxBlock, err := aes.NewCipher(rxKey)
	if err != nil {
		return nil, err
	}
	rxAEAD, err := cipher.NewGCM(rxBlock)
	if err != nil {
		return nil, err
	}
	sessID := binary.BigEndian.Uint64(ekm[64:72])
	if sessID == 0 {
		sessID = 1
	}
	return &mediaCipher{
		sessionID: sessID,
		isHost:    isHost,
		txAEAD:    txAEAD,
		rxAEAD:    rxAEAD,
		txPrefix:  txPrefix,
		rxPrefix:  rxPrefix,
	}, nil
}

func (c *mediaCipher) Seal(plaintext []byte) (counter uint64, wire []byte) {
	counter = c.txCounter.Add(1)
	wire = make([]byte, mediaHeaderBytes+len(plaintext)+mediaGCMTagBytes)
	copy(wire[0:4], mediaMagic[:])
	binary.BigEndian.PutUint64(wire[4:12], c.sessionID)
	binary.BigEndian.PutUint64(wire[12:20], counter)

	var nonce [12]byte
	copy(nonce[0:4], c.txPrefix[:])
	binary.BigEndian.PutUint64(nonce[4:12], counter)
	c.txAEAD.Seal(wire[mediaHeaderBytes:mediaHeaderBytes], nonce[:], plaintext, wire[:mediaHeaderBytes])
	return counter, wire
}

func (c *mediaCipher) Open(wire []byte, dst []byte) (counter uint64, plaintext []byte, ok bool) {
	if len(wire) < mediaMinWireBytes || !isMediaPacket(wire) {
		return 0, nil, false
	}
	if binary.BigEndian.Uint64(wire[4:12]) != c.sessionID {
		return 0, nil, false
	}
	counter = binary.BigEndian.Uint64(wire[12:20])
	if counter == 0 {
		return 0, nil, false
	}

	var nonce [12]byte
	copy(nonce[0:4], c.rxPrefix[:])
	binary.BigEndian.PutUint64(nonce[4:12], counter)

	plain, err := c.rxAEAD.Open(dst[:0], nonce[:], wire[mediaHeaderBytes:], wire[:mediaHeaderBytes])
	if err != nil {
		return 0, nil, false
	}
	if !c.acceptCounter(counter) {
		return 0, nil, false
	}
	return counter, plain, true
}

func (c *mediaCipher) acceptCounter(counter uint64) bool {
	c.rxMu.Lock()
	defer c.rxMu.Unlock()

	if counter > c.rxMax {
		shift := counter - c.rxMax
		if c.rxMax == 0 || shift >= 256 {
			c.rxBitmap = [4]uint64{1, 0, 0, 0}
		} else {
			wordShift := int(shift / 64)
			bitShift := uint(shift % 64)
			for i := 3; i >= 0; i-- {
				var v uint64
				if i >= wordShift {
					v = c.rxBitmap[i-wordShift] << bitShift
					if bitShift > 0 && i-wordShift-1 >= 0 {
						v |= c.rxBitmap[i-wordShift-1] >> (64 - bitShift)
					}
				}
				c.rxBitmap[i] = v
			}
			c.rxBitmap[0] |= 1
		}
		c.rxMax = counter
		return true
	}

	d := c.rxMax - counter
	if d >= 256 {
		return false
	}
	word := d / 64
	mask := uint64(1) << (d % 64)
	if (c.rxBitmap[word] & mask) != 0 {
		return false
	}
	c.rxBitmap[word] |= mask
	return true
}

type mediaRawPacket struct {
	data      []byte
	addr      *net.UDPAddr
	relaySlot uint32
}

func (p mediaRawPacket) peerNetAddr() net.Addr {
	if p.addr == nil {
		return nil
	}
	if p.relaySlot > 0 {
		return &relayMuxAddr{server: copyUDPAddr(p.addr), slotID: p.relaySlot}
	}
	return copyUDPAddr(p.addr)
}

// mediaMuxPacketConn wraps *net.UDPConn so quic.Transport reads QUIC & control packets
// normally while encrypted 0x1E 'L' 'D' 'M' P2P media datagrams bypass quic-go's 32-pkt
// non-QUIC queue and Reno congestion window completely.
type mediaMuxPacketConn struct {
	udp *net.UDPConn

	mu       sync.RWMutex
	sessions map[uint64]chan mediaRawPacket
	dropped  atomic.Uint64

	ctrlEnabled    atomic.Bool
	ctrlCh         chan mediaRawPacket
	ctrlDropped    atomic.Uint64
	stunPending    atomic.Int32
	stunMu         sync.Mutex
	stunWaiters    map[[12]byte]chan stunRespPacket
	netem          atomic.Pointer[mediaNetemController]
	relayMuxFilter atomic.Pointer[func(*net.UDPAddr) bool]
	closeOnce      sync.Once
	closedCh       chan struct{}
}

type stunRespPacket struct {
	txID   [12]byte
	mapped *net.UDPAddr
}

func newMediaMuxPacketConn(udp *net.UDPConn) *mediaMuxPacketConn {
	if udp != nil {
		_ = udp.SetReadBuffer(4 << 20)
		_ = udp.SetWriteBuffer(4 << 20)
	}
	return &mediaMuxPacketConn{
		udp:         udp,
		sessions:    make(map[uint64]chan mediaRawPacket),
		ctrlCh:      make(chan mediaRawPacket, ctrlRxChanCap),
		stunWaiters: make(map[[12]byte]chan stunRespPacket),
		closedCh:    make(chan struct{}),
	}
}

func (m *mediaMuxPacketConn) RegisterSTUNWaiter(txID [12]byte, ch chan stunRespPacket) {
	if m == nil || ch == nil {
		return
	}
	m.stunMu.Lock()
	if m.stunWaiters == nil {
		m.stunWaiters = make(map[[12]byte]chan stunRespPacket)
	}
	m.stunWaiters[txID] = ch
	m.stunPending.Store(int32(len(m.stunWaiters)))
	m.stunMu.Unlock()
}

func (m *mediaMuxPacketConn) UnregisterSTUNWaiter(txID [12]byte) {
	if m == nil {
		return
	}
	m.stunMu.Lock()
	delete(m.stunWaiters, txID)
	m.stunPending.Store(int32(len(m.stunWaiters)))
	m.stunMu.Unlock()
}

func (m *mediaMuxPacketConn) WriteRawUDP(b []byte, dst *net.UDPAddr) error {
	if m == nil || m.udp == nil || dst == nil {
		return net.ErrClosed
	}
	_, err := m.udp.WriteToUDP(b, dst)
	return err
}

func (m *mediaMuxPacketConn) EnableControlChannel() {
	m.ctrlEnabled.Store(true)
}

func (m *mediaMuxPacketConn) CtrlChan() <-chan mediaRawPacket {
	return m.ctrlCh
}

func (m *mediaMuxPacketConn) ClosedChan() <-chan struct{} {
	return m.closedCh
}

func (m *mediaMuxPacketConn) SetRelayMuxFilter(fn func(*net.UDPAddr) bool) {
	if m == nil {
		return
	}
	if fn == nil {
		m.relayMuxFilter.Store(nil)
		return
	}
	f := fn
	m.relayMuxFilter.Store(&f)
}

func (m *mediaMuxPacketConn) shouldUnwrapRelayMux(addr *net.UDPAddr) bool {
	if m == nil || addr == nil {
		return false
	}
	fnPtr := m.relayMuxFilter.Load()
	if fnPtr == nil || *fnPtr == nil {
		return false
	}
	return (*fnPtr)(addr)
}

func (m *mediaMuxPacketConn) dispatchControl(raw []byte, addr *net.UDPAddr) {
	m.dispatchControlSlot(raw, addr, 0)
}

func (m *mediaMuxPacketConn) dispatchControlSlot(raw []byte, addr *net.UDPAddr, relaySlot uint32) {
	cp := make([]byte, len(raw))
	copy(cp, raw)
	var addrCopy *net.UDPAddr
	if addr != nil {
		addrCopy = copyUDPAddr(addr)
	}
	select {
	case m.ctrlCh <- mediaRawPacket{data: cp, addr: addrCopy, relaySlot: relaySlot}:
	case <-m.closedCh:
	default:
		m.ctrlDropped.Add(1)
	}
}

func (m *mediaMuxPacketConn) Register(sessionID uint64) <-chan mediaRawPacket {
	ch := make(chan mediaRawPacket, mediaRxChanCap)
	m.mu.Lock()
	m.sessions[sessionID] = ch
	m.mu.Unlock()
	return ch
}

func (m *mediaMuxPacketConn) Unregister(sessionID uint64) {
	m.UnregisterIf(sessionID, nil)
}

func (m *mediaMuxPacketConn) UnregisterIf(sessionID uint64, expected <-chan mediaRawPacket) {
	m.mu.Lock()
	if expected == nil || m.sessions[sessionID] == expected {
		delete(m.sessions, sessionID)
	}
	m.mu.Unlock()
}

func (m *mediaMuxPacketConn) dispatch(raw []byte, addr *net.UDPAddr) {
	m.dispatchSlot(raw, addr, 0)
}

func (m *mediaMuxPacketConn) dispatchSlot(raw []byte, addr *net.UDPAddr, relaySlot uint32) {
	sessID := binary.BigEndian.Uint64(raw[4:12])
	m.mu.RLock()
	ch := m.sessions[sessID]
	m.mu.RUnlock()
	if ch == nil {
		return
	}
	cp := make([]byte, len(raw))
	copy(cp, raw)
	var addrCopy *net.UDPAddr
	if addr != nil {
		addrCopy = copyUDPAddr(addr)
	}
	select {
	case ch <- mediaRawPacket{data: cp, addr: addrCopy, relaySlot: relaySlot}:
	default:
		m.dropped.Add(1)
	}
}

func (m *mediaMuxPacketConn) submitInboundMedia(raw []byte, addr *net.UDPAddr, relaySlot uint32) {
	if nc := m.netem.Load(); nc != nil && nc.matchesPeer(addr) {
		cp := make([]byte, len(raw))
		copy(cp, raw)
		from := copyUDPAddr(addr)
		slot := relaySlot
		nc.downlink.Submit(cp, from, func(b []byte, a *net.UDPAddr) {
			m.dispatchSlot(b, a, slot)
		})
		return
	}
	m.dispatchSlot(raw, addr, relaySlot)
}

func (m *mediaMuxPacketConn) SetNetem(profile NetemProfile, peer *net.UDPAddr) {
	if m == nil {
		return
	}
	clean := sanitizeNetemProfile(profile)
	var next *mediaNetemController
	if clean.IsEnabled() {
		next = newMediaNetemController(clean, peer)
	}
	prev := m.netem.Swap(next)
	if prev != nil {
		prev.Close()
	}
}

func (m *mediaMuxPacketConn) sendUDPWithNetem(wire []byte, addr *net.UDPAddr) error {
	if m == nil || m.udp == nil || addr == nil {
		return net.ErrClosed
	}
	if nc := m.netem.Load(); nc != nil && nc.matchesPeer(addr) {
		cp := make([]byte, len(wire))
		copy(cp, wire)
		to := copyUDPAddr(addr)
		nc.uplink.Submit(cp, to, func(b []byte, dst *net.UDPAddr) {
			_, _ = m.udp.WriteToUDP(b, dst)
		})
		return nil
	}
	_, err := m.udp.WriteToUDP(wire, addr)
	return err
}

func (m *mediaMuxPacketConn) SendRaw(wire []byte, addr *net.UDPAddr) error {
	if addr == nil {
		return net.ErrClosed
	}
	return m.SendRawAddr(wire, addr)
}

func (m *mediaMuxPacketConn) SendRawAddr(wire []byte, addr net.Addr) error {
	if m == nil || m.udp == nil || addr == nil {
		return net.ErrClosed
	}
	if rma, ok := addr.(*relayMuxAddr); ok && rma != nil && rma.server != nil {
		if len(wire) == 0 {
			return nil
		}
		frame := wrapRelayMuxPacket(nil, wire, rma.slotID)
		return m.sendUDPWithNetem(frame, rma.server)
	}
	if ua, ok := addr.(*net.UDPAddr); ok && ua != nil {
		return m.sendUDPWithNetem(wire, ua)
	}
	return errors.New("unsupported media destination address")
}

func (m *mediaMuxPacketConn) ReadFrom(p []byte) (int, net.Addr, error) {
	// Read with a 4KB buffer so control packets > quic-go's 1452B buffer are never truncated.
	var rxBuf [4096]byte
	for {
		n, addr, err := m.udp.ReadFromUDP(rxBuf[:])
		if err != nil {
			if addr != nil && n > 0 {
				copyLen := copy(p, rxBuf[:n])
				return copyLen, addr, err
			}
			return 0, nil, err
		}
		if n > relayMuxHeaderBytes && isRelayMuxPacket(rxBuf[:n]) && m.shouldUnwrapRelayMux(addr) {
			if slotID, inner, ok := unwrapRelayMuxPacket(rxBuf[:n]); ok {
				if m.ctrlEnabled.Load() && (isControlPacket(inner) || isCandidateEncryptedPunchPacket(inner)) {
					m.dispatchControlSlot(inner, addr, slotID)
					continue
				}
				if len(inner) >= mediaHeaderBytes && isMediaPacket(inner) {
					m.submitInboundMedia(inner, addr, slotID)
					continue
				}
				copyLen := copy(p, inner)
				return copyLen, &relayMuxAddr{server: copyUDPAddr(addr), slotID: slotID}, nil
			}
		}
		if n >= mediaHeaderBytes && isMediaPacket(rxBuf[:n]) {
			m.submitInboundMedia(rxBuf[:n], addr, 0)
			continue
		}
		if m.ctrlEnabled.Load() && (isControlPacket(rxBuf[:n]) || isCandidateEncryptedPunchPacket(rxBuf[:n])) {
			m.dispatchControl(rxBuf[:n], addr)
			continue
		}
		if m.stunPending.Load() > 0 {
			if txID, ok := extractSTUNBindingRespTxID(rxBuf[:n]); ok {
				if mapped := parseSTUNBindingResponse(rxBuf[:n], txID); mapped != nil {
					m.stunMu.Lock()
					ch := m.stunWaiters[txID]
					m.stunMu.Unlock()
					if ch != nil {
						select {
						case ch <- stunRespPacket{txID: txID, mapped: mapped}:
						default:
						}
						continue
					}
				}
			}
		}
		if nc := m.netem.Load(); nc != nil && nc.matchesPeer(addr) && nc.shouldDropInboundQuic() {
			continue
		}
		copyLen := copy(p, rxBuf[:n])
		return copyLen, addr, nil
	}
}

func (m *mediaMuxPacketConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	if rma, ok := addr.(*relayMuxAddr); ok && rma != nil && rma.server != nil {
		if len(p) == 0 {
			return 0, nil
		}
		frame := wrapRelayMuxPacket(nil, p, rma.slotID)
		if _, err := m.udp.WriteToUDP(frame, rma.server); err != nil {
			return 0, err
		}
		return len(p), nil
	}
	if ua, ok := addr.(*net.UDPAddr); ok && !isControlPacket(p) && !isCandidateEncryptedPunchPacket(p) {
		if nc := m.netem.Load(); nc != nil && nc.matchesPeer(ua) {
			cp := make([]byte, len(p))
			copy(cp, p)
			to := copyUDPAddr(ua)
			nc.uplink.Submit(cp, to, func(b []byte, dst *net.UDPAddr) {
				_, _ = m.udp.WriteToUDP(b, dst)
			})
			return len(p), nil
		}
	}
	return m.udp.WriteTo(p, addr)
}

func (m *mediaMuxPacketConn) Close() error {
	if prev := m.netem.Swap(nil); prev != nil {
		prev.Close()
	}
	m.closeOnce.Do(func() {
		close(m.closedCh)
	})
	return m.udp.Close()
}

func (m *mediaMuxPacketConn) LocalAddr() net.Addr {
	return m.udp.LocalAddr()
}

func (m *mediaMuxPacketConn) SetDeadline(t time.Time) error {
	return m.udp.SetDeadline(t)
}

func (m *mediaMuxPacketConn) SetReadDeadline(t time.Time) error {
	return m.udp.SetReadDeadline(t)
}

func (m *mediaMuxPacketConn) SetWriteDeadline(t time.Time) error {
	return m.udp.SetWriteDeadline(t)
}

func (m *mediaMuxPacketConn) SetReadBuffer(bytes int) error {
	return m.udp.SetReadBuffer(bytes)
}

func (m *mediaMuxPacketConn) SetWriteBuffer(bytes int) error {
	return m.udp.SetWriteBuffer(bytes)
}

func (m *mediaMuxPacketConn) SyscallConn() (syscall.RawConn, error) {
	return m.udp.SyscallConn()
}
