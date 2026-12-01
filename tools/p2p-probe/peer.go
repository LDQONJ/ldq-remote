package main

import (
	"fmt"
	"log"
	"net"
	"sync"
	"time"
)

type PeerConfig struct {
	ServerHost string
	Port1      int
	Port2      int
	Room       string
	Role       string
	Token      string
	BindIP     string
	Interval   time.Duration
	MaxProbes  int
	PingCount  int
	WaitPeer   time.Duration
	TryLan     bool
	UseUPnP    bool
}

type ProbeReport struct {
	LocalPort       int
	UPnPExternal    string
	ObservedPublic1 string
	ObservedPublic2 string
	NatType         NatType
	RelayAvgRttMs   float64
	PeerPublic      string
	PeerNatType     NatType
	DirectAddr      string
	P2PSucceeded    bool
	DirectSent      int
	DirectReceived  int
	DirectMinRttMs  float64
	DirectAvgRttMs  float64
	DirectMaxRttMs  float64
}

func RunPeer(cfg PeerConfig) (ProbeReport, error) {
	var report ProbeReport

	srvIPs, err := net.LookupIP(cfg.ServerHost)
	if err != nil || len(srvIPs) == 0 {
		return report, fmt.Errorf("resolve server %q: %w", cfg.ServerHost, err)
	}
	var srvIP net.IP
	for _, ip := range srvIPs {
		if v4 := ip.To4(); v4 != nil {
			srvIP = v4
			break
		}
	}
	if srvIP == nil {
		return report, fmt.Errorf("no IPv4 address for %q", cfg.ServerHost)
	}

	srvAddr1 := &net.UDPAddr{IP: srvIP, Port: cfg.Port1}
	srvAddr2 := &net.UDPAddr{IP: srvIP, Port: cfg.Port2}

	// Single UDP socket reused across server registration, NAT check, and 1-to-1 P2P punch.
	conn, err := listenUDPWithOptionalBind(cfg.BindIP)
	if err != nil {
		return report, fmt.Errorf("bind udp socket: %w", err)
	}
	defer conn.Close()

	report.LocalPort = conn.LocalAddr().(*net.UDPAddr).Port
	localHints := collectLocalIPv4s(report.LocalPort)
	log.Printf("[%s] 单 Socket 绑定本地端口 UDP :%d, 服务器 %s / %s", cfg.Role, report.LocalPort, srvAddr1, srvAddr2)

	if cfg.UseUPnP {
		if mapping, upnpErr := setupUPnPMapping(cfg.BindIP, report.LocalPort); upnpErr != nil {
			log.Printf("[%s] ⚠️ UPnP 映射失败 (继续正常打洞): %v", cfg.Role, upnpErr)
		} else {
			defer func() {
				if err := mapping.Close(); err != nil {
					log.Printf("[%s] 清理 UPnP 映射失败: %v", cfg.Role, err)
				} else {
					log.Printf("[%s] 已清理 UPnP 端口映射 UDP :%d", cfg.Role, mapping.externalPort)
				}
			}()
			report.UPnPExternal = fmt.Sprintf("%s:%d", mapping.externalIP, mapping.externalPort)
			log.Printf("[%s] ✅ UPnP 端口映射成功: 网关WAN=%s -> 本机=%s:%d",
				cfg.Role, report.UPnPExternal, mapping.internalIP, mapping.internalPort)
		}
	}

	var (
		mu             sync.Mutex
		welcome1       string
		welcome2       string
		peerInfo       *Packet
		directAddr     *net.UDPAddr
		gotPunchPong   bool
		relayRtts      []float64
		echoSent       int
		echoRtts       = make(map[int]float64)
		punchSentCount int
	)

	stopCh := make(chan struct{})
	go func() {
		buf := make([]byte, 4096)
		for {
			_ = conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
			n, remote, err := conn.ReadFromUDP(buf)
			if err != nil {
				select {
				case <-stopCh:
					return
				default:
					if ne, ok := err.(net.Error); ok && ne.Timeout() {
						continue
					}
					return
				}
			}
			pkt, err := decodePacket(buf[:n])
			if err != nil {
				continue
			}
			if !VerifyProbePacket(&pkt, cfg.Token, time.Now().UnixMilli()) {
				continue
			}
			nowNs := time.Now().UnixNano()

			switch pkt.Type {
			case MsgWelcome:
				mu.Lock()
				welcome1 = pkt.Observed
				mu.Unlock()
			case MsgNatResult:
				mu.Lock()
				welcome2 = pkt.Observed
				mu.Unlock()
			case MsgRelayPong:
				if pkt.SentNs > 0 {
					rttMs := float64(nowNs-pkt.SentNs) / 1e6
					mu.Lock()
					relayRtts = append(relayRtts, rttMs)
					mu.Unlock()
				}
			case MsgPeerInfo:
				mu.Lock()
				if peerInfo == nil || peerInfo.PeerPublic != pkt.PeerPublic || peerInfo.PeerPublic2 != pkt.PeerPublic2 {
					first := peerInfo == nil
					cp := pkt
					peerInfo = &cp
					if first {
						log.Printf("[%s] 收到对端信息: role=%s pub=%s pub2=%s", cfg.Role, pkt.PeerRole, pkt.PeerPublic, pkt.PeerPublic2)
					}
				}
				mu.Unlock()
			case MsgPunchPing:
				pong, _ := encodeSignedPacket(Packet{
					Type:   MsgPunchPong,
					Room:   cfg.Room,
					Role:   cfg.Role,
					Seq:    pkt.Seq,
					SentNs: pkt.SentNs,
				}, cfg.Token)
				_, _ = conn.WriteToUDP(pong, remote)
				mu.Lock()
				if directAddr == nil {
					cp := *remote
					directAddr = &cp
					log.Printf("[%s] 收到对端直连请求! 对端真实地址=%s", cfg.Role, remote)
				}
				mu.Unlock()
			case MsgPunchPong:
				rttMs := float64(nowNs-pkt.SentNs) / 1e6
				mu.Lock()
				isFirst := !gotPunchPong
				gotPunchPong = true
				cp := *remote
				directAddr = &cp
				mu.Unlock()
				if isFirst {
					log.Printf("[%s] ✅ P2P 打洞成功! 直连地址=%s 首包RTT=%.1fms", cfg.Role, remote, rttMs)
				}
			case MsgEchoPing:
				pong, _ := encodeSignedPacket(Packet{
					Type:   MsgEchoPong,
					Room:   cfg.Room,
					Role:   cfg.Role,
					Seq:    pkt.Seq,
					SentNs: pkt.SentNs,
				}, cfg.Token)
				_, _ = conn.WriteToUDP(pong, remote)
			case MsgEchoPong:
				if pkt.SentNs > 0 {
					rttMs := float64(nowNs-pkt.SentNs) / 1e6
					mu.Lock()
					if _, exists := echoRtts[pkt.Seq]; !exists {
						echoRtts[pkt.Seq] = rttMs
						log.Printf("[%s] 直连 Echo seq=%d rtt=%.1f ms", cfg.Role, pkt.Seq, rttMs)
					}
					mu.Unlock()
				}
			}
		}
	}()
	defer close(stopCh)

	// Phase 1: Register on port1 + NAT port check on port2 (2~4 tiny packets total).
	for i := 0; i < 6; i++ {
		regBytes, _ := encodeSignedPacket(Packet{
			Type:       MsgRegister,
			Room:       cfg.Room,
			Role:       cfg.Role,
			LocalAddrs: localHints,
		}, cfg.Token)
		natBytes, _ := encodeSignedPacket(Packet{
			Type: MsgNatCheck,
			Room: cfg.Room,
			Role: cfg.Role,
		}, cfg.Token)
		_, _ = conn.WriteToUDP(regBytes, srvAddr1)
		_, _ = conn.WriteToUDP(natBytes, srvAddr2)
		time.Sleep(150 * time.Millisecond)
		mu.Lock()
		doneNat := welcome1 != "" && welcome2 != ""
		mu.Unlock()
		if doneNat {
			break
		}
	}

	mu.Lock()
	report.ObservedPublic1 = welcome1
	report.ObservedPublic2 = welcome2
	mu.Unlock()

	if report.ObservedPublic1 == "" {
		return report, fmt.Errorf("未收到公网服务器 (%s) 的 UDP 回包，请确认服务器安全组/防火墙已放行 UDP %d/%d", srvAddr1, cfg.Port1, cfg.Port2)
	}
	report.NatType = ClassifyNat(report.ObservedPublic1, report.ObservedPublic2)
	log.Printf("[%s] 公网映射1=%s 公网映射2=%s => NAT=%s", cfg.Role, report.ObservedPublic1, report.ObservedPublic2, report.NatType)

	// Measure server relay RTT cleanly for comparison (3 packets).
	for seq := 1; seq <= 3; seq++ {
		rp, _ := encodeSignedPacket(Packet{
			Type:   MsgRelayPing,
			Room:   cfg.Room,
			Role:   cfg.Role,
			Seq:    seq,
			SentNs: time.Now().UnixNano(),
		}, cfg.Token)
		_, _ = conn.WriteToUDP(rp, srvAddr1)
		time.Sleep(120 * time.Millisecond)
	}

	// Phase 2: Wait for peer to join the room (refresh registration every 1.5s).
	waitDeadline := time.Now().Add(cfg.WaitPeer)
	lastReg := time.Now()
	log.Printf("[%s] 正在房间 [%s] 等待对端加入 (最多等待 %s)...", cfg.Role, cfg.Room, cfg.WaitPeer)
	for time.Now().Before(waitDeadline) {
		mu.Lock()
		pi := peerInfo
		mu.Unlock()
		if pi != nil {
			break
		}
		if time.Since(lastReg) >= 1500*time.Millisecond {
			regBytes, _ := encodeSignedPacket(Packet{
				Type:       MsgRegister,
				Room:       cfg.Room,
				Role:       cfg.Role,
				LocalAddrs: localHints,
			}, cfg.Token)
			_, _ = conn.WriteToUDP(regBytes, srvAddr1)
			lastReg = time.Now()
		}
		time.Sleep(100 * time.Millisecond)
	}

	mu.Lock()
	pi := peerInfo
	mu.Unlock()
	if pi == nil {
		return report, fmt.Errorf("等待对端加入房间 [%s] 超时", cfg.Room)
	}

	report.PeerPublic = pi.PeerPublic
	report.PeerNatType = ClassifyNat(pi.PeerPublic, pi.PeerPublic2)

	var targets []*net.UDPAddr
	if pubAddr, err := net.ResolveUDPAddr("udp4", pi.PeerPublic); err == nil {
		targets = append(targets, pubAddr)
	}
	if cfg.TryLan {
		for _, hint := range pi.LocalAddrs {
			if la, err := net.ResolveUDPAddr("udp4", hint); err == nil {
				targets = append(targets, la)
			}
		}
	}

	// Phase 3: Ultra-conservative UDP hole punching (single target, low frequency, hard cap).
	log.Printf("[%s] 开始定向打洞 (目标=%s, 对端NAT=%s, 间隔=%s, 上限=%d包)...",
		cfg.Role, pi.PeerPublic, report.PeerNatType, cfg.Interval, cfg.MaxProbes)

	for seq := 1; seq <= cfg.MaxProbes; seq++ {
		mu.Lock()
		ready := gotPunchPong && directAddr != nil
		discovered := directAddr
		mu.Unlock()
		if ready {
			break
		}

		// Once we receive a packet from the peer's true NAT egress IP (which may differ
		// from the signaling IP under multi-egress CGNAT), punch that address directly.
		sendTargets := targets
		if discovered != nil {
			sendTargets = []*net.UDPAddr{discovered}
		}

		punchSentCount++
		for _, t := range sendTargets {
			ping, _ := encodeSignedPacket(Packet{
				Type:   MsgPunchPing,
				Room:   cfg.Room,
				Role:   cfg.Role,
				Seq:    seq,
				SentNs: time.Now().UnixNano(),
			}, cfg.Token)
			_, _ = conn.WriteToUDP(ping, t)
		}
		time.Sleep(cfg.Interval)
	}
	_ = punchSentCount

	// Give the partner a short window to finish receiving our pong if they discovered us slightly later.
	graceDeadline := time.Now().Add(600 * time.Millisecond)
	for time.Now().Before(graceDeadline) {
		mu.Lock()
		ready := gotPunchPong && directAddr != nil
		mu.Unlock()
		if ready {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}

	mu.Lock()
	confirmedTarget := directAddr
	succeeded := gotPunchPong && confirmedTarget != nil
	mu.Unlock()

	if !succeeded && confirmedTarget != nil {
		// One final direct ping if we saw peer's ping but hadn't confirmed pong yet.
		for seq := cfg.MaxProbes + 1; seq <= cfg.MaxProbes+3; seq++ {
			ping, _ := encodeSignedPacket(Packet{
				Type:   MsgPunchPing,
				Room:   cfg.Room,
				Role:   cfg.Role,
				Seq:    seq,
				SentNs: time.Now().UnixNano(),
			}, cfg.Token)
			_, _ = conn.WriteToUDP(ping, confirmedTarget)
			time.Sleep(cfg.Interval)
			mu.Lock()
			succeeded = gotPunchPong
			mu.Unlock()
			if succeeded {
				break
			}
		}
	}

	// Phase 4: If P2P succeeded, run sustained direct echo test and stay briefly so partner finishes cleanly.
	if confirmedTarget != nil && cfg.PingCount > 0 {
		for seq := 1; seq <= cfg.PingCount; seq++ {
			echo, _ := encodeSignedPacket(Packet{
				Type:   MsgEchoPing,
				Room:   cfg.Room,
				Role:   cfg.Role,
				Seq:    seq,
				SentNs: time.Now().UnixNano(),
			}, cfg.Token)
			_, _ = conn.WriteToUDP(echo, confirmedTarget)
			echoSent++
			time.Sleep(250 * time.Millisecond)
		}
		// Keep answering partner's final echo packets before closing socket.
		time.Sleep(1500 * time.Millisecond)
	}

	mu.Lock()
	if peerInfo != nil {
		report.PeerPublic = peerInfo.PeerPublic
		report.PeerNatType = ClassifyNat(peerInfo.PeerPublic, peerInfo.PeerPublic2)
	}
	report.P2PSucceeded = gotPunchPong || len(echoRtts) > 0
	if directAddr != nil {
		report.DirectAddr = directAddr.String()
	}
	if len(relayRtts) > 0 {
		var sum float64
		for _, v := range relayRtts {
			sum += v
		}
		report.RelayAvgRttMs = sum / float64(len(relayRtts))
	}
	report.DirectSent = echoSent
	report.DirectReceived = len(echoRtts)
	if len(echoRtts) > 0 {
		minV, maxV, sum := 1e9, 0.0, 0.0
		for _, v := range echoRtts {
			if v < minV {
				minV = v
			}
			if v > maxV {
				maxV = v
			}
			sum += v
		}
		report.DirectMinRttMs = minV
		report.DirectMaxRttMs = maxV
		report.DirectAvgRttMs = sum / float64(len(echoRtts))
	}
	mu.Unlock()

	return report, nil
}
