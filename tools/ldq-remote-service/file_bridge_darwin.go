//go:build darwin

package tunnel

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quic-go/quic-go"
)

const (
	agentFileBridgeHdrMsg        byte = 1
	darwinFilePermPromptCooldown      = 60 * time.Second
)

type agentFileBridgeHeader struct {
	Token    string `json:"token"`
	Kind     string `json:"kind"` // "ctrl" | "data"
	PeerName string `json:"peerName,omitempty"`
}

var (
	darwinFilePermHandlerMu sync.RWMutex
	darwinFilePermHandler   func(peerName, targetPath string)

	darwinFilePermPromptMu       sync.Mutex
	darwinFilePermPromptLastAt   time.Time
	darwinFilePermPromptInFlight atomic.Bool
	darwinFDAProbeOnce           sync.Once
)

// SetDarwinFilePermissionPromptHandler registers the Aqua-session native alert handler
// invoked when a remote peer hits macOS TCC EPERM during file access.
func SetDarwinFilePermissionPromptHandler(fn func(peerName, targetPath string)) {
	darwinFilePermHandlerMu.Lock()
	darwinFilePermHandler = fn
	darwinFilePermHandlerMu.Unlock()
}

func darwinFilePermissionHint(targetPath string) string {
	clean := strings.TrimSpace(targetPath)
	if clean == "" {
		return "macOS 被控端尚未授予「LDQ远程」磁盘访问权限。已在 Mac 端弹出授权提示；也可在 Mac 上打开「系统设置 → 隐私与安全性 → 完全磁盘访问权限」并开启「LDQ远程」。"
	}
	return fmt.Sprintf("macOS 被控端尚未授予「LDQ远程」访问 %s 的权限。已在 Mac 端弹出授权提示；也可在 Mac 上打开「系统设置 → 隐私与安全性 → 完全磁盘访问权限」并开启「LDQ远程」。", clean)
}

func resolveDarwinFallbackUserHomeDir() string {
	if os.Geteuid() != 0 {
		return ""
	}
	loginUser := resolveDarwinConfiguredLoginUser("")
	if loginUser != "" && loginUser != "root" {
		if u, err := user.Lookup(loginUser); err == nil && u != nil && strings.TrimSpace(u.HomeDir) != "" {
			return filepath.Clean(u.HomeDir)
		}
	}
	if uid, ok := currentDarwinConsoleUID(); ok && uid > 0 {
		if u, err := user.LookupId(strconv.FormatUint(uint64(uid), 10)); err == nil && u != nil && strings.TrimSpace(u.HomeDir) != "" {
			return filepath.Clean(u.HomeDir)
		}
	}
	return ""
}

// ProbeDarwinFullDiskAccessNonPrompting checks whether the current macOS process has
// Full Disk Access (kTCCServiceSystemPolicyAllFiles) without touching Desktop/Documents/Downloads
// or triggering any interactive per-folder TCC popup.
func ProbeDarwinFullDiskAccessNonPrompting() bool {
	home, _ := os.UserHomeDir()
	type probeItem struct {
		path  string
		isDir bool
	}
	candidates := make([]probeItem, 0, 4)
	if strings.TrimSpace(home) != "" {
		candidates = append(candidates,
			probeItem{path: filepath.Join(home, "Library", "Application Support", "com.apple.TCC", "TCC.db"), isDir: false},
			probeItem{path: filepath.Join(home, "Library", "Safari"), isDir: true},
		)
	}
	candidates = append(candidates,
		probeItem{path: "/Library/Application Support/com.apple.TCC/TCC.db", isDir: false},
		probeItem{path: "/Library/Preferences/com.apple.TimeMachine.plist", isDir: false},
	)

	for _, c := range candidates {
		if c.isDir {
			f, err := os.Open(c.path)
			if err != nil {
				if errors.Is(err, os.ErrNotExist) {
					continue
				}
				if isPermissionError(err) {
					return false
				}
				continue
			}
			_, rdErr := f.Readdirnames(1)
			_ = f.Close()
			if rdErr == nil || errors.Is(rdErr, io.EOF) {
				return true
			}
			if isPermissionError(rdErr) {
				return false
			}
			continue
		}
		f, err := os.Open(c.path)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if isPermissionError(err) {
				return false
			}
			continue
		}
		_ = f.Close()
		return true
	}
	return false
}

func formatDarwinPermissionAlertText(peerName, targetPath string) (title, message string) {
	title = "LDQ远程：远程文件访问需要磁盘权限"
	who := strings.TrimSpace(peerName)
	if who == "" {
		who = "远程设备"
	} else {
		who = fmt.Sprintf("远程设备「%s」", who)
	}
	where := strings.TrimSpace(targetPath)
	if where != "" {
		where = filepath.Base(where)
		if where == "" || where == "." || where == "/" {
			where = strings.TrimSpace(targetPath)
		}
	}
	if where != "" {
		message = fmt.Sprintf("%s正在访问「%s」，但 macOS 尚未授予「LDQ远程」相应访问权限。\n\n请点击「前往系统设置」，在「完全磁盘访问权限」列表中开启「LDQ远程」（若列表中暂无，可点左下角“+”添加「应用程序/LDQ远程」）。", who, where)
	} else {
		message = fmt.Sprintf("%s正在访问此 Mac 的文件，但 macOS 尚未授予「LDQ远程」完全磁盘访问权限。\n\n请点击「前往系统设置」，在「完全磁盘访问权限」列表中开启「LDQ远程」（若列表中暂无，可点左下角“+”添加「应用程序/LDQ远程」）。", who)
	}
	return title, message
}

func showDarwinFilePermissionPromptFallback(peerName, targetPath string) {
	title, msg := formatDarwinPermissionAlertText(peerName, targetPath)
	escapeAS := func(s string) string {
		r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\r", "")
		return `"` + r.Replace(s) + `"`
	}
	script := fmt.Sprintf(
		`display dialog %s with title %s buttons {"稍后", "前往系统设置"} default button "前往系统设置" cancel button "稍后" giving up after 60`,
		escapeAS(msg),
		escapeAS(title),
	)
	out, err := exec.Command("/usr/bin/osascript", "-e", script).CombinedOutput()
	if err == nil && strings.Contains(string(out), "前往系统设置") {
		_ = exec.Command("/usr/bin/open", "x-apple.systempreferences:com.apple.preference.security?Privacy_AllFiles").Start()
	}
}

func notifyDarwinFilePermissionDenied(peerName, targetPath string) {
	if os.Geteuid() == 0 {
		// Daemon hit EPERM (e.g., fallback path): forward notification to active Aqua session-agent if present.
		if bridge := currentDarwinSessionBridge(); bridge != nil {
			if agent := bridge.pickAquaAgent(); agent != nil {
				_ = agent.sendMsg(bridgeAgentMsg{
					Type:       "notify_file_perm",
					PeerName:   strings.TrimSpace(peerName),
					TargetPath: strings.TrimSpace(targetPath),
				})
			}
		}
		return
	}

	now := time.Now()
	darwinFilePermPromptMu.Lock()
	if !darwinFilePermPromptLastAt.IsZero() && now.Sub(darwinFilePermPromptLastAt) < darwinFilePermPromptCooldown {
		darwinFilePermPromptMu.Unlock()
		return
	}
	if !darwinFilePermPromptInFlight.CompareAndSwap(false, true) {
		darwinFilePermPromptMu.Unlock()
		return
	}
	darwinFilePermPromptLastAt = now
	darwinFilePermPromptMu.Unlock()

	darwinFilePermHandlerMu.RLock()
	handler := darwinFilePermHandler
	darwinFilePermHandlerMu.RUnlock()

	go func(pName, tPath string, fn func(string, string)) {
		defer darwinFilePermPromptInFlight.Store(false)
		// Perform a silent FDA probe once so macOS TCC pre-populates LDQ远程 in the Full Disk Access list if absent.
		darwinFDAProbeOnce.Do(func() {
			_ = ProbeDarwinFullDiskAccessNonPrompting()
		})
		if fn != nil {
			fn(pName, tPath)
			return
		}
		showDarwinFilePermissionPromptFallback(pName, tPath)
	}(strings.TrimSpace(peerName), strings.TrimSpace(targetPath), handler)
}

type darwinAgentFileServer struct {
	sockPath     string
	token        string
	allowSameUID bool
	expectedUID  uint32
	ln           net.Listener
	ctx          context.Context
	cancel       context.CancelFunc
	wg           sync.WaitGroup
	closeOnce    sync.Once
}

func buildDarwinAgentFileSocketPath(uid uint32, suffix string) string {
	name := fmt.Sprintf("ldq-fa-%d-%s.sock", uid, suffix)
	cand := filepath.Join(os.TempDir(), name)
	// macOS sockaddr_un.sun_path limit is 104 bytes; stay comfortably below it.
	if len(cand) <= 96 {
		return cand
	}
	return filepath.Join("/tmp", name)
}

func startDarwinAgentFileServer(ctx context.Context, uid uint32) (*darwinAgentFileServer, error) {
	return startDarwinAgentFileServerWithOpts(ctx, uid, false)
}

func startDarwinAgentFileServerWithOpts(ctx context.Context, uid uint32, allowSameUID bool) (*darwinAgentFileServer, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var rawTok [32]byte
	if _, err := rand.Read(rawTok[:]); err != nil {
		return nil, fmt.Errorf("生成会话文件桥接令牌失败: %w", err)
	}
	token := hex.EncodeToString(rawTok[:])
	sockPath := buildDarwinAgentFileSocketPath(uid, token[:8])
	_ = os.Remove(sockPath)

	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		return nil, fmt.Errorf("监听会话文件代理 Socket 失败 (%s): %w", sockPath, err)
	}
	_ = os.Chmod(sockPath, 0o600)

	sCtx, cancel := context.WithCancel(ctx)
	s := &darwinAgentFileServer{
		sockPath:     sockPath,
		token:        token,
		allowSameUID: allowSameUID,
		expectedUID:  uid,
		ln:           ln,
		ctx:          sCtx,
		cancel:       cancel,
	}
	s.wg.Add(1)
	go s.acceptLoop()
	return s, nil
}

func (s *darwinAgentFileServer) SocketPath() string {
	if s == nil {
		return ""
	}
	return s.sockPath
}

func (s *darwinAgentFileServer) Token() string {
	if s == nil {
		return ""
	}
	return s.token
}

func (s *darwinAgentFileServer) Close() {
	if s == nil {
		return
	}
	s.closeOnce.Do(func() {
		s.cancel()
		_ = s.ln.Close()
		_ = os.Remove(s.sockPath)
		s.wg.Wait()
	})
}

func (s *darwinAgentFileServer) acceptLoop() {
	defer s.wg.Done()
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			if s.ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return
			}
			time.Sleep(20 * time.Millisecond)
			continue
		}
		s.wg.Add(1)
		go func(c net.Conn) {
			defer s.wg.Done()
			s.serveConn(c)
		}(conn)
	}
}

func (s *darwinAgentFileServer) serveConn(conn net.Conn) {
	defer conn.Close()

	peerUID, _, ok := readUnixConnPeerCred(conn)
	if !ok {
		return
	}
	if peerUID != 0 && !(s.allowSameUID && peerUID == s.expectedUID) {
		log.Printf("[session-agent] ⛔ 拒绝非 root 进程连接文件代理 (peerUID=%d)", peerUID)
		return
	}

	_ = conn.SetReadDeadline(time.Now().Add(4 * time.Second))
	msgType, payload, err := readFramedPacket(conn)
	_ = conn.SetReadDeadline(time.Time{})
	if err != nil || msgType != agentFileBridgeHdrMsg {
		return
	}
	var hdr agentFileBridgeHeader
	if err := json.Unmarshal(payload, &hdr); err != nil {
		return
	}
	if len(hdr.Token) == 0 || subtle.ConstantTimeCompare([]byte(hdr.Token), []byte(s.token)) != 1 {
		return
	}

	switch hdr.Kind {
	case "ctrl":
		_ = conn.SetReadDeadline(time.Now().Add(fileTransferRPCTimeout))
		reqType, reqPayload, rErr := readFramedPacket(conn)
		_ = conn.SetReadDeadline(time.Time{})
		if rErr != nil || reqType != fileCtrlReqMsg {
			return
		}
		var req fileCtrlRequest
		var resp fileCtrlResponse
		if uErr := json.Unmarshal(reqPayload, &req); uErr != nil {
			resp = fileCtrlResponse{OK: false, Error: "文件控制请求格式错误: " + uErr.Error()}
		} else {
			resp = executeLocalFileCtrlRequestForPeer(req, hdr.PeerName)
		}
		raw, mErr := json.Marshal(resp)
		if mErr != nil {
			raw, _ = json.Marshal(fileCtrlResponse{OK: false, Error: mErr.Error()})
		}
		_ = conn.SetWriteDeadline(time.Now().Add(fileTransferRPCTimeout))
		_ = writeFramedPacket(conn, fileCtrlRespMsg, raw)
		_ = conn.SetWriteDeadline(time.Time{})

	case "data":
		var mode [1]byte
		if _, rErr := io.ReadFull(conn, mode[:]); rErr != nil {
			return
		}
		switch mode[0] {
		case fileDataModePush:
			handleIncomingPushStreamRW(conn, hdr.PeerName)
		case fileDataModePull:
			handleIncomingPullStreamRW(conn, hdr.PeerName)
		}
	}
}

func (b *DarwinSessionBridge) pickAquaAgent() *connectedBridgeAgent {
	if b == nil {
		return nil
	}
	consoleUID, hasConsole := currentDarwinConsoleUID()
	b.mu.Lock()
	defer b.mu.Unlock()
	var fallback *connectedBridgeAgent
	for a := range b.agents {
		if a.sessionType != "Aqua" || a.uid == 0 {
			continue
		}
		if hasConsole && consoleUID > 0 && a.uid == consoleUID {
			return a
		}
		if fallback == nil {
			fallback = a
		}
	}
	return fallback
}

func (b *DarwinSessionBridge) pickAquaFileAgent() *connectedBridgeAgent {
	if b == nil {
		return nil
	}
	if a := b.pickAquaAgent(); a != nil && strings.TrimSpace(a.fileSocketPath) != "" && strings.TrimSpace(a.fileAuthToken) != "" {
		return a
	}
	// If an Aqua console user is logged in, briefly wait for the Aqua LaunchAgent to finish connecting.
	if consoleUID, ok := currentDarwinConsoleUID(); ok && consoleUID > 0 {
		_ = b.ensureActiveAgent(1200 * time.Millisecond)
		if a := b.pickAquaAgent(); a != nil && strings.TrimSpace(a.fileSocketPath) != "" && strings.TrimSpace(a.fileAuthToken) != "" {
			return a
		}
	}
	return nil
}

func dialDarwinAquaFileAgent(agent *connectedBridgeAgent, kind, peerName string) (*net.UnixConn, error) {
	if agent == nil || strings.TrimSpace(agent.fileSocketPath) == "" || strings.TrimSpace(agent.fileAuthToken) == "" {
		return nil, errors.New("aqua file agent unavailable")
	}
	conn, err := net.DialTimeout("unix", agent.fileSocketPath, 3*time.Second)
	if err != nil {
		return nil, err
	}
	uconn, ok := conn.(*net.UnixConn)
	if !ok {
		_ = conn.Close()
		return nil, errors.New("not a unix socket connection")
	}
	peerUID, _, credOK := readUnixConnPeerCred(uconn)
	if !credOK || peerUID != agent.uid {
		_ = uconn.Close()
		return nil, fmt.Errorf("file agent peer uid mismatch (got=%d want=%d)", peerUID, agent.uid)
	}
	_ = uconn.SetWriteDeadline(time.Now().Add(3 * time.Second))
	hdrOK := writeFramedJSON(uconn, agentFileBridgeHdrMsg, agentFileBridgeHeader{
		Token:    agent.fileAuthToken,
		Kind:     kind,
		PeerName: strings.TrimSpace(peerName),
	})
	_ = uconn.SetWriteDeadline(time.Time{})
	if !hdrOK {
		_ = uconn.Close()
		return nil, errors.New("failed writing file agent auth header")
	}
	return uconn, nil
}

func tryHandleDarwinDelegatedFileControlStream(st *quic.Stream, peerName string) bool {
	if os.Geteuid() != 0 {
		return false
	}
	bridge := currentDarwinSessionBridge()
	if bridge == nil {
		return false
	}
	agent := bridge.pickAquaFileAgent()
	if agent == nil {
		return false
	}
	uconn, err := dialDarwinAquaFileAgent(agent, "ctrl", peerName)
	if err != nil {
		log.Printf("[bridge] ⚠️ 连接 Aqua 会话文件代理失败，回退本地执行: %v", err)
		return false
	}
	defer uconn.Close()

	msgType, payload, err := readFramedPacket(st)
	if err != nil || msgType != fileCtrlReqMsg {
		return true
	}

	_ = uconn.SetWriteDeadline(time.Now().Add(fileTransferRPCTimeout))
	wErr := writeFramedPacket(uconn, fileCtrlReqMsg, payload)
	_ = uconn.SetWriteDeadline(time.Time{})
	if wErr != nil {
		raw, _ := json.Marshal(fileCtrlResponse{OK: false, Error: "转发文件控制请求失败: " + wErr.Error()})
		_ = writeFramedPacket(st, fileCtrlRespMsg, raw)
		return true
	}

	_ = uconn.SetReadDeadline(time.Now().Add(fileTransferRPCTimeout))
	respType, respPayload, rErr := readFramedPacket(uconn)
	_ = uconn.SetReadDeadline(time.Time{})
	if rErr != nil || respType != fileCtrlRespMsg {
		errMsg := "读取会话文件代理响应失败"
		if rErr != nil {
			errMsg += ": " + rErr.Error()
		}
		raw, _ := json.Marshal(fileCtrlResponse{OK: false, Error: errMsg})
		_ = writeFramedPacket(st, fileCtrlRespMsg, raw)
		return true
	}

	_ = st.SetWriteDeadline(time.Now().Add(fileTransferRPCTimeout))
	_ = writeFramedPacket(st, fileCtrlRespMsg, respPayload)
	_ = st.SetWriteDeadline(time.Time{})
	return true
}

func tryHandleDarwinDelegatedFileDataStream(st *quic.Stream, peerName string) bool {
	if os.Geteuid() != 0 {
		return false
	}
	bridge := currentDarwinSessionBridge()
	if bridge == nil {
		return false
	}
	agent := bridge.pickAquaFileAgent()
	if agent == nil {
		return false
	}
	uconn, err := dialDarwinAquaFileAgent(agent, "data", peerName)
	if err != nil {
		log.Printf("[bridge] ⚠️ 连接 Aqua 会话文件数据代理失败，回退本地执行: %v", err)
		return false
	}
	defer uconn.Close()

	var mode [1]byte
	if _, err := io.ReadFull(st, mode[:]); err != nil {
		return true
	}
	if err := writeAll(uconn, mode[:]); err != nil {
		return true
	}

	upDone := make(chan struct{})
	go func() {
		defer close(upDone)
		buf := make([]byte, fileTransferChunkBytes)
		_, _ = io.CopyBuffer(uconn, st, buf)
		_ = uconn.CloseWrite()
	}()

	downBuf := make([]byte, fileTransferChunkBytes)
	_, _ = io.CopyBuffer(st, uconn, downBuf)
	_ = uconn.Close()
	<-upDone
	return true
}
