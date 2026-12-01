package main

import (
	"fmt"
	"log"
	"net"
	"sync"
	"time"
)

const (
	maxProbeRooms      = 256
	maxProbePktsPerSec = 30
	maxProbeNonces     = 4096
)

type ServerConfig struct {
	ListenIP  string
	Port1     int
	Port2     int
	Token     string
	AllowOpen bool
}

type probeRateBucket struct {
	windowStart time.Time
	count       int
}

type peerEntry struct {
	role       string
	addr1      *net.UDPAddr
	addr2      *net.UDPAddr
	localAddrs []string
	lastSeen   time.Time
}

type roomState struct {
	peers map[string]*peerEntry
}

type ProbeServer struct {
	cfg        ServerConfig
	conn1      *net.UDPConn
	conn2      *net.UDPConn
	mu         sync.Mutex
	rooms      map[string]*roomState
	ipRates    map[string]*probeRateBucket
	seenNonces map[string]int64
}

func StartProbeServer(cfg ServerConfig) (*ProbeServer, error) {
	c1, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP(cfg.ListenIP), Port: cfg.Port1})
	if err != nil {
		return nil, fmt.Errorf("listen primary port %d: %w", cfg.Port1, err)
	}
	c2, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP(cfg.ListenIP), Port: cfg.Port2})
	if err != nil {
		_ = c1.Close()
		return nil, fmt.Errorf("listen secondary port %d: %w", cfg.Port2, err)
	}

	s := &ProbeServer{
		cfg:        cfg,
		conn1:      c1,
		conn2:      c2,
		rooms:      make(map[string]*roomState),
		ipRates:    make(map[string]*probeRateBucket),
		seenNonces: make(map[string]int64),
	}
	return s, nil
}

func (s *ProbeServer) Addr1() *net.UDPAddr { return s.conn1.LocalAddr().(*net.UDPAddr) }
func (s *ProbeServer) Addr2() *net.UDPAddr { return s.conn2.LocalAddr().(*net.UDPAddr) }

func (s *ProbeServer) Close() {
	_ = s.conn1.Close()
	_ = s.conn2.Close()
}

func (s *ProbeServer) Run() {
	log.Printf("p2p-probe server listening on UDP %s (primary) & %s (nat-check)", s.conn1.LocalAddr(), s.conn2.LocalAddr())
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		s.servePrimary()
	}()
	go func() {
		defer wg.Done()
		s.serveSecondary()
	}()
	wg.Wait()
}

func (s *ProbeServer) acceptPacket(pkt Packet, remote *net.UDPAddr) bool {
	if remote == nil || remote.IP == nil {
		return false
	}
	now := time.Now()
	nowMs := now.UnixMilli()
	ipKey := remote.IP.String()

	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.allowRateLocked(ipKey, now) {
		return false
	}
	if s.cfg.Token != "" {
		if !VerifyProbePacket(&pkt, s.cfg.Token, nowMs) {
			return false
		}
		if s.seenNonces == nil {
			s.seenNonces = make(map[string]int64)
		}
		if len(s.seenNonces) >= maxProbeNonces {
			for k, exp := range s.seenNonces {
				if exp <= nowMs {
					delete(s.seenNonces, k)
				}
			}
			if len(s.seenNonces) >= maxProbeNonces {
				return false
			}
		}
		nonceKey := ipKey + "|" + pkt.Nonce
		if exp, exists := s.seenNonces[nonceKey]; exists && exp > nowMs {
			return false
		}
		s.seenNonces[nonceKey] = nowMs + 180*1000
	}
	return true
}

func (s *ProbeServer) allowRateLocked(ipKey string, now time.Time) bool {
	if s.ipRates == nil {
		s.ipRates = make(map[string]*probeRateBucket)
	}
	b, ok := s.ipRates[ipKey]
	if !ok && len(s.ipRates) >= 4096 {
		for k, v := range s.ipRates {
			if now.Sub(v.windowStart) >= time.Second {
				delete(s.ipRates, k)
			}
		}
	}
	if !ok || now.Sub(b.windowStart) >= time.Second {
		b = &probeRateBucket{windowStart: now}
		s.ipRates[ipKey] = b
	}
	b.count++
	return b.count <= maxProbePktsPerSec
}

func (s *ProbeServer) servePrimary() {
	buf := make([]byte, 4096)
	for {
		n, remote, err := s.conn1.ReadFromUDP(buf)
		if err != nil {
			return
		}
		pkt, err := decodePacket(buf[:n])
		if err != nil || !s.acceptPacket(pkt, remote) {
			continue
		}
		switch pkt.Type {
		case MsgRegister:
			s.handleRegister(pkt, remote)
		case MsgRelayPing:
			s.replyRelayPong(pkt, remote)
		}
	}
}

func (s *ProbeServer) serveSecondary() {
	buf := make([]byte, 4096)
	for {
		n, remote, err := s.conn2.ReadFromUDP(buf)
		if err != nil {
			return
		}
		pkt, err := decodePacket(buf[:n])
		if err != nil || !s.acceptPacket(pkt, remote) {
			continue
		}
		if pkt.Type == MsgNatCheck {
			s.handleNatCheck(pkt, remote)
		}
	}
}

func (s *ProbeServer) handleRegister(pkt Packet, remote *net.UDPAddr) {
	if pkt.Room == "" || pkt.Role == "" {
		return
	}

	var notify [2]struct {
		target *net.UDPAddr
		pkt    Packet
	}
	var notifyCount int

	s.mu.Lock()
	now := time.Now()
	s.pruneLocked(now)

	room := s.rooms[pkt.Room]
	if room == nil {
		if len(s.rooms) >= maxProbeRooms {
			s.mu.Unlock()
			return
		}
		room = &roomState{peers: make(map[string]*peerEntry)}
		s.rooms[pkt.Room] = room
	}

	entry := room.peers[pkt.Role]
	if entry == nil {
		entry = &peerEntry{role: pkt.Role}
		room.peers[pkt.Role] = entry
		log.Printf("[room=%s] peer joined role=%s endpoint=%s", pkt.Room, pkt.Role, remote)
	} else if entry.addr1 == nil || entry.addr1.String() != remote.String() {
		log.Printf("[room=%s] peer updated role=%s endpoint=%s", pkt.Room, pkt.Role, remote)
	}
	entry.addr1 = remote
	entry.localAddrs = pkt.LocalAddrs
	entry.lastSeen = now

	if len(room.peers) >= 2 {
		var list []*peerEntry
		for _, p := range room.peers {
			if p.addr1 != nil {
				list = append(list, p)
			}
		}
		if len(list) == 2 {
			a, b := list[0], list[1]
			notify[0].target = a.addr1
			notify[0].pkt = buildPeerInfo(pkt.Room, b)
			notify[1].target = b.addr1
			notify[1].pkt = buildPeerInfo(pkt.Room, a)
			notifyCount = 2
		}
	}
	token := s.cfg.Token
	s.mu.Unlock()

	if welcome, err := encodeSignedPacket(Packet{
		Type:     MsgWelcome,
		Room:     pkt.Room,
		Role:     pkt.Role,
		Observed: remote.String(),
	}, token); err == nil {
		_, _ = s.conn1.WriteToUDP(welcome, remote)
	}

	for i := 0; i < notifyCount; i++ {
		if b, err := encodeSignedPacket(notify[i].pkt, token); err == nil {
			_, _ = s.conn1.WriteToUDP(b, notify[i].target)
		}
	}
}

func (s *ProbeServer) handleNatCheck(pkt Packet, remote *net.UDPAddr) {
	if pkt.Room == "" || pkt.Role == "" {
		return
	}
	var notify [2]struct {
		target *net.UDPAddr
		pkt    Packet
	}
	var notifyCount int

	s.mu.Lock()
	if room := s.rooms[pkt.Room]; room != nil {
		if entry := room.peers[pkt.Role]; entry != nil {
			entry.addr2 = remote
			entry.lastSeen = time.Now()
		}
		if len(room.peers) == 2 {
			var list []*peerEntry
			for _, p := range room.peers {
				if p.addr1 != nil {
					list = append(list, p)
				}
			}
			if len(list) == 2 {
				a, b := list[0], list[1]
				notify[0].target = a.addr1
				notify[0].pkt = buildPeerInfo(pkt.Room, b)
				notify[1].target = b.addr1
				notify[1].pkt = buildPeerInfo(pkt.Room, a)
				notifyCount = 2
			}
		}
	}
	token := s.cfg.Token
	s.mu.Unlock()

	resp, err := encodeSignedPacket(Packet{
		Type:     MsgNatResult,
		Room:     pkt.Room,
		Role:     pkt.Role,
		Observed: remote.String(),
	}, token)
	if err == nil {
		_, _ = s.conn2.WriteToUDP(resp, remote)
	}
	for i := 0; i < notifyCount; i++ {
		if b, err := encodeSignedPacket(notify[i].pkt, token); err == nil {
			_, _ = s.conn1.WriteToUDP(b, notify[i].target)
		}
	}
}

func (s *ProbeServer) replyRelayPong(pkt Packet, remote *net.UDPAddr) {
	resp, err := encodeSignedPacket(Packet{
		Type:   MsgRelayPong,
		Room:   pkt.Room,
		Role:   pkt.Role,
		Seq:    pkt.Seq,
		SentNs: pkt.SentNs,
	}, s.cfg.Token)
	if err == nil {
		_, _ = s.conn1.WriteToUDP(resp, remote)
	}
}

func (s *ProbeServer) pruneLocked(now time.Time) {
	for roomName, room := range s.rooms {
		for role, entry := range room.peers {
			if now.Sub(entry.lastSeen) > 3*time.Minute {
				delete(room.peers, role)
			}
		}
		if len(room.peers) == 0 {
			delete(s.rooms, roomName)
		}
	}
	for ipKey, b := range s.ipRates {
		if now.Sub(b.windowStart) >= 5*time.Second {
			delete(s.ipRates, ipKey)
		}
	}
	nowMs := now.UnixMilli()
	for k, exp := range s.seenNonces {
		if exp <= nowMs {
			delete(s.seenNonces, k)
		}
	}
}

func buildPeerInfo(room string, peer *peerEntry) Packet {
	pub2 := ""
	if peer.addr2 != nil {
		pub2 = peer.addr2.String()
	}
	return Packet{
		Type:        MsgPeerInfo,
		Room:        room,
		PeerRole:    peer.role,
		PeerPublic:  peer.addr1.String(),
		PeerPublic2: pub2,
		LocalAddrs:  peer.localAddrs,
	}
}
