package tunnel

import (
	"context"
	"net"
	"path/filepath"
	"testing"
	"time"
)

func TestClientSessionIdleStandbySwitchAndCloseControlStreams(t *testing.T) {
	srv, err := StartServer(ServerConfig{
		ListenAddr: "127.0.0.1:0",
		Token:      "idle-standby-srv-tok",
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Run(ctx) }()

	// Start local echo TCP backend acting as host RDP/control target + port-forward target.
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen echo: %v", err)
	}
	defer echoLn.Close()
	go func() {
		for {
			c, aErr := echoLn.Accept()
			if aErr != nil {
				return
			}
			go func(nc net.Conn) {
				defer nc.Close()
				buf := make([]byte, 512)
				for {
					n, rErr := nc.Read(buf)
					if n > 0 {
						_, _ = nc.Write(buf[:n])
					}
					if rErr != nil {
						return
					}
				}
			}(c)
		}
	}()
	echoPort := echoLn.Addr().(*net.TCPAddr).Port

	hostStateDir := t.TempDir()
	clientStateDir := t.TempDir()

	clientID, err := LoadOrCreateIdentity(filepath.Join(clientStateDir, "client_identity.json"), "idle-standby-client")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}

	host, err := StartHost(HostConfig{
		ServerAddr:  srv.Addr().String(),
		Room:        "idle-standby-room",
		Token:       "idle-standby-room-tok",
		ServerToken: "idle-standby-srv-tok",
		TargetAddr:  echoLn.Addr().String(),
		BindIP:      "127.0.0.1",
		StateDir:    hostStateDir,
		HostOS:      "windows",
		AllowClients: []string{
			clientID.Fingerprint,
		},
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer host.Close()
	go func() { _ = host.Run(ctx) }()

	// Wait briefly for host registration with relay server.
	time.Sleep(200 * time.Millisecond)

	// 1. Start client directly in IdleStandby mode.
	sess, err := StartClient(ctx, ClientConfig{
		ServerAddr:              srv.Addr().String(),
		Room:                    "idle-standby-room",
		Token:                   "idle-standby-room-tok",
		ServerToken:             "idle-standby-srv-tok",
		Mode:                    ModeP2P,
		AllowRelayFallback:      true,
		IdleStandby:             true,
		BindIP:                  "127.0.0.1",
		PunchTimeout:            1200 * time.Millisecond,
		IdentityDir:             clientStateDir,
		PeerFingerprint:         host.Fingerprint(),
		DisableOverlayDiscovery: true,
	})
	if err != nil {
		t.Fatalf("StartClient(IdleStandby): %v", err)
	}
	defer sess.Close()

	st := sess.Status()
	if !st.Connected || !st.IdleStandby || !sess.IsIdleStandby() {
		t.Fatalf("expected connected idle standby session, got connected=%v idle=%v method=%v",
			st.Connected, st.IdleStandby, sess.IsIdleStandby())
	}
	if host.IsRemoteControlled() {
		t.Fatalf("expected host NOT remote-controlled during pure idle standby")
	}

	// 2. Promote to active, attach FileHub + PortForwardHub dynamically, and open control TCP stream.
	sess.SetIdleStandby(false)
	if sess.IsIdleStandby() || sess.Status().IdleStandby {
		t.Fatalf("expected IdleStandby=false after promotion")
	}

	fileHub := NewFileHub()
	defer fileHub.Close()
	sess.SetFileHub(fileHub)
	fileHub.AttachConn(sess.QUICConn(), "client:idle-test", "IdleTestHost")

	reserveLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve fwd port: %v", err)
	}
	localFwdPort := reserveLn.Addr().(*net.TCPAddr).Port
	_ = reserveLn.Close()

	fwdHub := NewPortForwardHub([]PortForwardRule{
		{
			ID:         "r1",
			Direction:  PortForwardForward,
			LocalPort:  localFwdPort,
			RemoteHost: "127.0.0.1",
			RemotePort: echoPort,
			Enabled:    true,
		},
	})
	defer fwdHub.Close()
	sess.SetForwardHub(fwdHub)
	fwdHub.AttachSession(sess)

	ctrlConn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", itoaPort(sess.LocalPort())), 2*time.Second)
	if err != nil {
		t.Fatalf("dial local control port: %v", err)
	}
	defer ctrlConn.Close()
	if _, err := ctrlConn.Write([]byte("ping-ctrl")); err != nil {
		t.Fatalf("write ctrl: %v", err)
	}
	ctrlBuf := make([]byte, 32)
	_ = ctrlConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, err := ctrlConn.Read(ctrlBuf)
	if err != nil || string(ctrlBuf[:n]) != "ping-ctrl" {
		t.Fatalf("expected ping-ctrl echo, got n=%d data=%q err=%v", n, string(ctrlBuf[:n]), err)
	}

	// Verify host now reports active remote control.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !host.IsRemoteControlled() {
		time.Sleep(25 * time.Millisecond)
	}
	if !host.IsRemoteControlled() {
		t.Fatalf("expected host.IsRemoteControlled() == true while control stream is open")
	}

	// Verify FileHub + PortForwardHub work over the same shared QUIC tunnel.
	rootsCtx, rootsCancel := context.WithTimeout(ctx, 3*time.Second)
	roots, err := fileHub.RemoteRoots(rootsCtx)
	rootsCancel()
	if err != nil || len(roots.Roots) == 0 {
		t.Fatalf("expected FileHub.RemoteRoots over shared tunnel, got roots=%+v err=%v", roots, err)
	}

	fwdConn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", itoaPort(localFwdPort)), 2*time.Second)
	if err != nil {
		t.Fatalf("dial local forward port: %v", err)
	}
	defer fwdConn.Close()
	if _, err := fwdConn.Write([]byte("ping-fwd")); err != nil {
		t.Fatalf("write fwd: %v", err)
	}
	fwdBuf := make([]byte, 32)
	_ = fwdConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	fn, err := fwdConn.Read(fwdBuf)
	if err != nil || string(fwdBuf[:fn]) != "ping-fwd" {
		t.Fatalf("expected ping-fwd echo, got n=%d data=%q err=%v", fn, string(fwdBuf[:fn]), err)
	}

	// 3. CloseControlStreams() MUST close ctrlConn and release host.IsRemoteControlled()
	//    while preserving the QUIC tunnel, FileHub, and PortForwardHub completely uninterrupted!
	sess.CloseControlStreams()

	_ = ctrlConn.SetReadDeadline(time.Now().Add(1500 * time.Millisecond))
	if _, rErr := ctrlConn.Read(ctrlBuf); rErr == nil {
		t.Fatalf("expected ctrlConn closed after CloseControlStreams()")
	}

	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && host.IsRemoteControlled() {
		time.Sleep(30 * time.Millisecond)
	}
	if host.IsRemoteControlled() {
		t.Fatalf("expected host.IsRemoteControlled() == false after CloseControlStreams()")
	}
	if !sess.Status().Connected {
		t.Fatalf("expected underlying QUIC tunnel still connected after CloseControlStreams()")
	}

	// Existing port forward connection and FileHub must STILL work on the exact same tunnel!
	if _, err := fwdConn.Write([]byte("after-close-ctrl")); err != nil {
		t.Fatalf("write fwd after CloseControlStreams: %v", err)
	}
	_ = fwdConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	fn, err = fwdConn.Read(fwdBuf)
	if err != nil || string(fwdBuf[:fn]) != "after-close-ctrl" {
		t.Fatalf("expected after-close-ctrl echo, got n=%d data=%q err=%v", fn, string(fwdBuf[:fn]), err)
	}

	rootsCtx2, rootsCancel2 := context.WithTimeout(ctx, 3*time.Second)
	roots2, err := fileHub.RemoteRoots(rootsCtx2)
	rootsCancel2()
	if err != nil || len(roots2.Roots) == 0 {
		t.Fatalf("expected FileHub.RemoteRoots still working after CloseControlStreams, got roots=%+v err=%v", roots2, err)
	}

	// 4. Demote back to IdleStandby(true), then re-promote and establish a 2nd control stream with 0 redial.
	sess.SetIdleStandby(true)
	if !sess.IsIdleStandby() || !sess.Status().IdleStandby {
		t.Fatalf("expected IdleStandby=true after demotion")
	}

	sess.SetIdleStandby(false)
	ctrlConn2, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", itoaPort(sess.LocalPort())), 2*time.Second)
	if err != nil {
		t.Fatalf("dial 2nd control stream on retained tunnel: %v", err)
	}
	defer ctrlConn2.Close()
	if _, err := ctrlConn2.Write([]byte("second-rc")); err != nil {
		t.Fatalf("write 2nd ctrl: %v", err)
	}
	_ = ctrlConn2.SetReadDeadline(time.Now().Add(2 * time.Second))
	n2, err := ctrlConn2.Read(ctrlBuf)
	if err != nil || string(ctrlBuf[:n2]) != "second-rc" {
		t.Fatalf("expected second-rc echo, got n=%d data=%q err=%v", n2, string(ctrlBuf[:n2]), err)
	}
}

func TestIdleStandbyAndServiceLifecycleReleaseActiveServiceConnCount(t *testing.T) {
	srv, err := StartServer(ServerConfig{
		ListenAddr: "127.0.0.1:0",
		PublicV4:   "127.0.0.1",
		Token:      "idle-svc-srv-tok",
	})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Run(ctx) }()

	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen echo: %v", err)
	}
	defer echoLn.Close()
	go func() {
		for {
			c, aErr := echoLn.Accept()
			if aErr != nil {
				return
			}
			go func(nc net.Conn) {
				defer nc.Close()
				buf := make([]byte, 256)
				for {
					n, rErr := nc.Read(buf)
					if n > 0 {
						_, _ = nc.Write(buf[:n])
					}
					if rErr != nil {
						return
					}
				}
			}(c)
		}
	}()
	echoPort := echoLn.Addr().(*net.TCPAddr).Port

	hostDir := t.TempDir()
	cliDir := t.TempDir()
	clientID, err := LoadOrCreateIdentity(filepath.Join(cliDir, "client_identity.json"), "idle-svc-cli")
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}

	host, err := StartHost(HostConfig{
		ServerAddr:                 srv.Addr().String(),
		Room:                       "idle-svc-room",
		Token:                      "idle-svc-tok",
		ServerToken:                "idle-svc-srv-tok",
		RelayServers:               []RelayServerEntry{{Addr: srv.Addr().String(), Token: "idle-svc-srv-tok"}},
		TargetAddr:                 echoLn.Addr().String(),
		BindIP:                     "127.0.0.1",
		LanPairPort:                -1,
		StateDir:                   hostDir,
		HostOS:                     "android",
		RegisterIntervalSec:        12,
		StandbyRegisterIntervalSec: 25,
		AllowClients:               []string{clientID.Fingerprint},
		STUNProbeAddrs:             []string{},
	})
	if err != nil {
		t.Fatalf("StartHost: %v", err)
	}
	defer host.Close()
	go func() { _ = host.Run(ctx) }()

	time.Sleep(250 * time.Millisecond)

	// 1. Dial pure IdleStandby without DeferForwardHubAttach: empty fwdHub must NOT mark ActiveServiceConnCount > 0.
	sess, err := StartClient(ctx, ClientConfig{
		ServerAddr:              srv.Addr().String(),
		RelayServers:            []RelayServerEntry{{Addr: srv.Addr().String(), Token: "idle-svc-srv-tok"}},
		Room:                    "idle-svc-room",
		Token:                   "idle-svc-tok",
		ServerToken:             "idle-svc-srv-tok",
		Mode:                    ModeP2P,
		AllowRelayFallback:      true,
		IdleStandby:             true,
		BindIP:                  "127.0.0.1",
		LanDiscoveryPort:        -1,
		PunchTimeout:            1200 * time.Millisecond,
		IdentityDir:             cliDir,
		PeerFingerprint:         host.Fingerprint(),
		DisableOverlayDiscovery: true,
	})
	if err != nil {
		t.Fatalf("StartClient(IdleStandby): %v", err)
	}
	defer sess.Close()

	time.Sleep(150 * time.Millisecond)
	if got := host.ActiveServiceConnCount(); got != 0 {
		t.Fatalf("expected ActiveServiceConnCount=0 during pure IdleStandby, got %d", got)
	}
	if !host.hasHealthyDirectConnForPeer(clientID.Fingerprint) {
		t.Fatalf("expected hasHealthyDirectConnForPeer=true on LAN direct standby tunnel")
	}

	// 2. Enabling port forward dynamically attaches streamTypeForwardCtrl (ActiveServiceConnCount == 1),
	//    and clearing port forward rules detaches it back to ActiveServiceConnCount == 0!
	reserveLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve port: %v", err)
	}
	localFwdPort := reserveLn.Addr().(*net.TCPAddr).Port
	_ = reserveLn.Close()

	sess.SetIdleStandby(false)
	_, err = sess.SetPortForwardRules([]PortForwardRule{
		{
			ID:         "pf-1",
			Direction:  PortForwardForward,
			LocalPort:  localFwdPort,
			RemoteHost: "127.0.0.1",
			RemotePort: echoPort,
			Enabled:    true,
		},
	})
	if err != nil {
		t.Fatalf("SetPortForwardRules(enabled): %v", err)
	}

	waitForSvcCount := func(want int) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if host.ActiveServiceConnCount() == want {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("expected ActiveServiceConnCount=%d, got %d", want, host.ActiveServiceConnCount())
	}
	waitForSvcCount(1)

	_, err = sess.SetPortForwardRules(nil)
	if err != nil {
		t.Fatalf("SetPortForwardRules(nil): %v", err)
	}
	waitForSvcCount(0)

	// 3. Opening control stream marks ActiveServiceConnCount=1; CloseControlStreams drops it back to 0!
	ctrlConn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", itoaPort(sess.LocalPort())), 2*time.Second)
	if err != nil {
		t.Fatalf("dial local control port: %v", err)
	}
	if _, err := ctrlConn.Write([]byte("ping")); err != nil {
		t.Fatalf("write ctrl: %v", err)
	}
	buf := make([]byte, 16)
	_ = ctrlConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := ctrlConn.Read(buf); err != nil {
		t.Fatalf("read ctrl: %v", err)
	}
	waitForSvcCount(1)

	sess.CloseControlStreams()
	waitForSvcCount(0)
	if !sess.Status().Connected {
		t.Fatalf("expected standby tunnel still connected after service release")
	}

	_ = sess.Close()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && host.hasHealthyDirectConnForPeer(clientID.Fingerprint) {
		time.Sleep(20 * time.Millisecond)
	}
	if host.hasHealthyDirectConnForPeer(clientID.Fingerprint) {
		t.Fatalf("expected hasHealthyDirectConnForPeer=false after session close")
	}
}
