//go:build linux && !android

package tunnel

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"hash/fnv"
	"io"
	"log"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

type managedStreamerProc struct {
	sessionID    uint32
	listenTarget string
	cmd          *exec.Cmd
	stdin        io.WriteCloser
	authToken    string
	vddCtl       *linuxX11VDDController
	vddCtlParent *os.File
	doneCh       chan struct{}
	killOnce     sync.Once
}

type linuxLoginctlSession struct {
	ID         string
	UID        uint32
	User       string
	Type       string // x11 | wayland | tty | unspecified
	Class      string // user | greeter | manager | ...
	Seat       string
	State      string // active | online | closing | ...
	Active     bool
	LockedHint bool
	Display    string
	LeaderPID  int
}

type linuxGraphicalEnv struct {
	sessionID      uint32
	loginctlID     string
	uid            uint32
	gid            uint32
	groups         []uint32
	username       string
	home           string
	sessType       string // x11 | wayland
	sessClass      string // greeter | user
	display        string
	xauthority     string
	waylandDisplay string
	runtimeDir     string
	dbusAddr       string
	pulseServer    string
	desktop        string
}

func parseLoginctlShowSession(raw string) linuxLoginctlSession {
	var s linuxLoginctlSession
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch k {
		case "Id":
			s.ID = strings.TrimSpace(v)
		case "User":
			if u, err := strconv.ParseUint(strings.TrimSpace(v), 10, 32); err == nil {
				s.UID = uint32(u)
			}
		case "Name":
			s.User = strings.TrimSpace(v)
		case "Type":
			s.Type = strings.ToLower(strings.TrimSpace(v))
		case "Class":
			s.Class = strings.ToLower(strings.TrimSpace(v))
		case "Seat":
			s.Seat = strings.TrimSpace(v)
		case "State":
			s.State = strings.ToLower(strings.TrimSpace(v))
		case "Active":
			s.Active = strings.EqualFold(strings.TrimSpace(v), "yes")
		case "LockedHint":
			s.LockedHint = strings.EqualFold(strings.TrimSpace(v), "yes")
		case "Display":
			s.Display = strings.TrimSpace(v)
		case "Leader":
			if pid, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
				s.LeaderPID = pid
			}
		}
	}
	return s
}

func isLinuxGraphicalSession(s linuxLoginctlSession) bool {
	if s.Type != "x11" && s.Type != "wayland" {
		return false
	}
	if s.Class != "user" && s.Class != "greeter" {
		return false
	}
	return s.State == "active" || s.Active
}

func pickPreferredLinuxSession(sessions []linuxLoginctlSession) (linuxLoginctlSession, bool) {
	bestIdx := -1
	bestScore := -1
	for i, s := range sessions {
		if !isLinuxGraphicalSession(s) {
			continue
		}
		score := 0
		if s.Seat == "seat0" {
			score += 100
		} else if s.Seat != "" {
			score += 50
		}
		if s.Active {
			score += 40
		}
		if s.State == "active" {
			score += 20
		}
		if s.Class == "user" {
			score += 5
		}
		if s.Type == "wayland" || s.Type == "x11" {
			score += 1
		}
		if score > bestScore {
			bestScore = score
			bestIdx = i
		}
	}
	if bestIdx < 0 {
		return linuxLoginctlSession{}, false
	}
	return sessions[bestIdx], true
}

func computeLinuxConsoleSessionID(s linuxLoginctlSession, display, wayland string) uint32 {
	h := fnv.New32a()
	_, _ = fmt.Fprintf(h, "%s:%d:%s:%s:%s:%s", s.ID, s.UID, s.Type, s.Class, display, wayland)
	v := h.Sum32()
	if v == 0 {
		return 1
	}
	return v
}

func parseProcEnvironBytes(raw []byte) map[string]string {
	out := make(map[string]string, 24)
	for _, entry := range bytes.Split(raw, []byte{0}) {
		if len(entry) == 0 {
			continue
		}
		k, v, ok := bytes.Cut(entry, []byte{'='})
		if !ok || len(k) == 0 {
			continue
		}
		out[string(k)] = string(v)
	}
	return out
}

func readLinuxSessionEnvFromProcs(targetUID uint32, sessType string) map[string]string {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	preferredComms := []string{
		"gnome-shell",
		"kwin_wayland",
		"plasmashell",
		"sway",
		"Hyprland",
		"xfce4-session",
		"mate-session",
		"cinnamon",
		"gnome-session-b",
		"mutter-x11-fram",
		"Xorg",
		"Xwayland",
	}
	commRank := func(comm string) int {
		for idx, name := range preferredComms {
			if comm == name {
				return len(preferredComms) - idx
			}
		}
		return 0
	}

	var bestEnv map[string]string
	bestScore := -1
	for _, de := range entries {
		if !de.IsDir() {
			continue
		}
		pidStr := de.Name()
		if _, pErr := strconv.Atoi(pidStr); pErr != nil {
			continue
		}
		procDir := filepath.Join("/proc", pidStr)
		st, sErr := os.Stat(procDir)
		if sErr != nil {
			continue
		}
		statT, ok := st.Sys().(*syscall.Stat_t)
		if !ok || statT.Uid != targetUID {
			continue
		}
		commRaw, cErr := os.ReadFile(filepath.Join(procDir, "comm"))
		if cErr != nil {
			continue
		}
		comm := strings.TrimSpace(string(commRaw))
		rank := commRank(comm)
		if rank == 0 {
			continue
		}
		envRaw, eErr := os.ReadFile(filepath.Join(procDir, "environ"))
		if eErr != nil || len(envRaw) == 0 {
			continue
		}
		env := parseProcEnvironBytes(envRaw)
		hasDisp := env["DISPLAY"] != ""
		hasWayland := env["WAYLAND_DISPLAY"] != ""
		if sessType == "x11" && !hasDisp {
			continue
		}
		if sessType == "wayland" && !hasWayland {
			continue
		}
		if !hasDisp && !hasWayland {
			continue
		}
		score := rank * 10
		if env["DBUS_SESSION_BUS_ADDRESS"] != "" {
			score += 4
		}
		if env["XAUTHORITY"] != "" {
			score += 3
		}
		if env["XDG_RUNTIME_DIR"] != "" {
			score += 2
		}
		if env["XDG_SESSION_TYPE"] == sessType {
			score += 2
		}
		if score > bestScore {
			bestScore = score
			bestEnv = env
		}
	}
	return bestEnv
}

func listLinuxLoginctlSessions() []linuxLoginctlSession {
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	out, err := exec.CommandContext(ctx, "loginctl", "list-sessions", "--no-legend").Output()
	if err != nil {
		return nil
	}
	var sessions []linuxLoginctlSession
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		id := fields[0]
		sCtx, sCancel := context.WithTimeout(context.Background(), 1*time.Second)
		sOut, sErr := exec.CommandContext(sCtx, "loginctl", "show-session", id,
			"-p", "Id",
			"-p", "User",
			"-p", "Name",
			"-p", "Type",
			"-p", "Class",
			"-p", "Seat",
			"-p", "State",
			"-p", "Active",
			"-p", "LockedHint",
			"-p", "Display",
			"-p", "Leader",
		).Output()
		sCancel()
		if sErr != nil {
			continue
		}
		sessions = append(sessions, parseLoginctlShowSession(string(sOut)))
	}
	return sessions
}

func resolveLinuxUserIdentity(uid uint32, fallbackName string) (gid uint32, groups []uint32, username, home string) {
	username = fallbackName
	u, err := user.LookupId(strconv.FormatUint(uint64(uid), 10))
	if err == nil && u != nil {
		username = u.Username
		home = u.HomeDir
		if g, gErr := strconv.ParseUint(u.Gid, 10, 32); gErr == nil {
			gid = uint32(g)
		}
		if gids, lErr := u.GroupIds(); lErr == nil {
			for _, gs := range gids {
				if gv, pErr := strconv.ParseUint(gs, 10, 32); pErr == nil && uint32(gv) != gid {
					groups = append(groups, uint32(gv))
				}
			}
		}
	}
	if home == "" {
		if uid == 0 {
			home = "/root"
		} else if username != "" {
			home = filepath.Join("/home", username)
		}
	}
	return gid, groups, username, home
}

func findFirstExistingFile(paths ...string) string {
	for _, p := range paths {
		if strings.TrimSpace(p) == "" {
			continue
		}
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

func findOwnedX11DisplayInDir(dir string, targetUID uint32, allowAnyForGreeter bool) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	bestOwnedNum := -1
	hasZero := false
	for _, de := range entries {
		name := de.Name()
		if !strings.HasPrefix(name, "X") || len(name) < 2 {
			continue
		}
		num, nErr := strconv.Atoi(name[1:])
		if nErr != nil || num < 0 {
			continue
		}
		if num == 0 {
			hasZero = true
		}
		st, sErr := os.Stat(filepath.Join(dir, name))
		if sErr != nil {
			continue
		}
		statT, ok := st.Sys().(*syscall.Stat_t)
		if !ok || statT.Uid != targetUID {
			continue
		}
		if bestOwnedNum < 0 || num < bestOwnedNum {
			bestOwnedNum = num
		}
	}
	if bestOwnedNum >= 0 {
		return fmt.Sprintf(":%d", bestOwnedNum)
	}
	if allowAnyForGreeter && hasZero {
		return ":0"
	}
	return ""
}

func findOwnedX11Display(targetUID uint32, allowAnyForGreeter bool) string {
	return findOwnedX11DisplayInDir("/tmp/.X11-unix", targetUID, allowAnyForGreeter)
}

func normalizeX11DisplayName(disp string) string {
	d := strings.TrimSpace(disp)
	if !strings.HasPrefix(d, ":") {
		return ""
	}
	if dot := strings.IndexByte(d, '.'); dot > 1 {
		d = d[:dot]
	}
	numStr := d[1:]
	if numStr == "" {
		return ""
	}
	for i := 0; i < len(numStr); i++ {
		if numStr[i] < '0' || numStr[i] > '9' {
			return ""
		}
	}
	return d
}

// extractXorgAuthFromCmdline extracts the `-auth <path>` argument from an Xorg/X
// server command line matching wantDisplay (e.g. ":0", ":1").
func extractXorgAuthFromCmdline(args []string, wantDisplay string) string {
	if len(args) < 3 {
		return ""
	}
	base := filepath.Base(strings.TrimSpace(args[0]))
	switch base {
	case "X", "Xorg", "Xorg.bin", "Xorg.wrap", "Xwayland":
	default:
		return ""
	}
	wantNorm := normalizeX11DisplayName(wantDisplay)
	foundDisp := ""
	authPath := ""
	for i := 1; i < len(args); i++ {
		a := strings.TrimSpace(args[i])
		if a == "-auth" && i+1 < len(args) {
			authPath = strings.TrimSpace(args[i+1])
			i++
			continue
		}
		if foundDisp == "" {
			if norm := normalizeX11DisplayName(a); norm != "" {
				foundDisp = norm
			}
		}
	}
	if authPath == "" {
		return ""
	}
	if foundDisp == "" {
		foundDisp = ":0"
	}
	if wantNorm != "" && foundDisp != wantNorm {
		return ""
	}
	return authPath
}

func findXorgAuthInProcDir(procRoot, wantDisplay string) string {
	entries, err := os.ReadDir(procRoot)
	if err != nil {
		return ""
	}
	for _, de := range entries {
		if !de.IsDir() {
			continue
		}
		name := de.Name()
		if len(name) == 0 || name[0] < '0' || name[0] > '9' {
			continue
		}
		raw, rErr := os.ReadFile(filepath.Join(procRoot, name, "cmdline"))
		if rErr != nil || len(raw) == 0 {
			continue
		}
		parts := strings.Split(string(raw), "\x00")
		if auth := extractXorgAuthFromCmdline(parts, wantDisplay); auth != "" {
			if st, sErr := os.Stat(auth); sErr == nil && !st.IsDir() {
				return auth
			}
		}
	}
	return ""
}

func isFileReadableByCred(path string, uid, gid uint32, groups []uint32) bool {
	st, err := os.Stat(strings.TrimSpace(path))
	if err != nil || st.IsDir() {
		return false
	}
	if uid == 0 {
		return true
	}
	statT, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return false
	}
	perm := st.Mode().Perm()
	if statT.Uid == uid {
		return (perm & 0o400) != 0
	}
	if statT.Gid == gid {
		return (perm & 0o040) != 0
	}
	for _, g := range groups {
		if statT.Gid == g {
			return (perm & 0o040) != 0
		}
	}
	return (perm & 0o004) != 0
}

// stageGreeterXauthorityIfNeeded copies a root-only Display Manager xauth file
// (such as SDDM /var/run/sddm/{uuid} or LightDM /var/run/lightdm/root/:0) into
// /run/ldq-remote/greeter-xauth-<uid> owned by the greeter UID so the unprivileged
// streamer child can authenticate without running as root.
func stageGreeterXauthorityIfNeeded(xauthPath string, uid, gid uint32, groups []uint32) string {
	clean := strings.TrimSpace(xauthPath)
	if clean == "" || isFileReadableByCred(clean, uid, gid, groups) || os.Geteuid() != 0 {
		return clean
	}
	f, err := os.Open(clean)
	if err != nil {
		return clean
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 64*1024))
	if err != nil || len(data) == 0 {
		return clean
	}
	if mkErr := os.MkdirAll(LinuxSystemRunDir, 0o755); mkErr != nil {
		return clean
	}
	_ = os.Chmod(LinuxSystemRunDir, 0o755)
	dst := filepath.Join(LinuxSystemRunDir, fmt.Sprintf("greeter-xauth-%d", uid))
	tmp := dst + ".tmp"
	if wErr := os.WriteFile(tmp, data, 0o600); wErr != nil {
		return clean
	}
	_ = os.Chown(tmp, int(uid), int(gid))
	_ = os.Chmod(tmp, 0o600)
	if rErr := os.Rename(tmp, dst); rErr != nil {
		_ = os.Remove(tmp)
		return clean
	}
	return dst
}

func detectActiveLinuxGraphicalSession() (linuxGraphicalEnv, bool) {
	if !isLinuxSystemMode() {
		return linuxGraphicalEnv{}, false
	}
	sessions := listLinuxLoginctlSessions()
	chosen, ok := pickPreferredLinuxSession(sessions)
	if !ok {
		return linuxGraphicalEnv{}, false
	}
	procEnv := readLinuxSessionEnvFromProcs(chosen.UID, chosen.Type)
	gid, groups, username, home := resolveLinuxUserIdentity(chosen.UID, chosen.User)

	rtDir := strings.TrimSpace(procEnv["XDG_RUNTIME_DIR"])
	if rtDir == "" && chosen.UID > 0 {
		cand := fmt.Sprintf("/run/user/%d", chosen.UID)
		if st, err := os.Stat(cand); err == nil && st.IsDir() {
			rtDir = cand
		}
	}

	disp := strings.TrimSpace(procEnv["DISPLAY"])
	if disp == "" {
		disp = chosen.Display
	}
	if disp == "" && chosen.Type == "x11" {
		// Only pick an X11 socket owned by chosen.UID (do NOT fall back to GDM's :0
		// while a user session's own Xorg :1 is still starting up).
		disp = findOwnedX11Display(chosen.UID, chosen.Class == "greeter")
	}
	if chosen.Type == "x11" && disp == "" {
		return linuxGraphicalEnv{}, false
	}

	xauth := strings.TrimSpace(procEnv["XAUTHORITY"])
	if xauth == "" && chosen.Type == "x11" {
		cands := []string{}
		if rtDir != "" {
			cands = append(cands,
				filepath.Join(rtDir, "gdm", "Xauthority"),
				filepath.Join(rtDir, "xauth"),
			)
			if matches, mErr := filepath.Glob(filepath.Join(rtDir, "xauth_*")); mErr == nil {
				cands = append(cands, matches...)
			}
		}
		if home != "" {
			cands = append(cands, filepath.Join(home, ".Xauthority"))
		}
		xauth = findFirstExistingFile(cands...)
		if xauth == "" && chosen.Class == "greeter" {
			// Universal Xorg `-auth <path>` discovery covers GDM/GDM3, SDDM, LightDM, LXDM, etc.
			if procAuth := findXorgAuthInProcDir("/proc", disp); procAuth != "" {
				xauth = procAuth
			}
		}
		if xauth == "" && chosen.Class == "greeter" {
			var dmCands []string
			for _, pat := range []string{
				"/run/gdm3/auth-for-gdm-*/database",
				"/run/gdm/auth-for-gdm-*/database",
				"/run/sddm/xauth_*",
				"/var/run/sddm/*",
				"/var/run/lightdm/root/" + disp,
				"/run/lightdm/root/" + disp,
				"/var/run/lightdm/root/:*",
				"/run/lightdm/root/:*",
			} {
				if matches, mErr := filepath.Glob(pat); mErr == nil {
					dmCands = append(dmCands, matches...)
				}
			}
			xauth = findFirstExistingFile(dmCands...)
		}
		if xauth == "" && chosen.Class != "greeter" {
			// For user sessions whose XAUTHORITY wasn't in /proc environ, only accept Xorg's
			// `-auth` file if it is actually readable by the session's own UID/GID.
			if procAuth := findXorgAuthInProcDir("/proc", disp); procAuth != "" &&
				isFileReadableByCred(procAuth, chosen.UID, gid, groups) {
				xauth = procAuth
			}
		}
	}
	if xauth != "" && chosen.Type == "x11" && chosen.Class == "greeter" {
		xauth = stageGreeterXauthorityIfNeeded(xauth, chosen.UID, gid, groups)
	}

	waylandDisp := strings.TrimSpace(procEnv["WAYLAND_DISPLAY"])
	if waylandDisp == "" && chosen.Type == "wayland" && rtDir != "" {
		if st, err := os.Stat(filepath.Join(rtDir, "wayland-0")); err == nil && !st.IsDir() {
			waylandDisp = "wayland-0"
		}
	}
	if chosen.Type == "wayland" && waylandDisp == "" {
		return linuxGraphicalEnv{}, false
	}

	dbusAddr := strings.TrimSpace(procEnv["DBUS_SESSION_BUS_ADDRESS"])
	if dbusAddr == "" && rtDir != "" {
		if _, err := os.Stat(filepath.Join(rtDir, "bus")); err == nil {
			dbusAddr = "unix:path=" + filepath.Join(rtDir, "bus")
		}
	}

	pulseServer := strings.TrimSpace(procEnv["PULSE_SERVER"])
	if pulseServer == "" && rtDir != "" {
		if _, err := os.Stat(filepath.Join(rtDir, "pulse", "native")); err == nil {
			pulseServer = "unix:" + filepath.Join(rtDir, "pulse", "native")
		}
	}

	env := linuxGraphicalEnv{
		loginctlID:     chosen.ID,
		uid:            chosen.UID,
		gid:            gid,
		groups:         groups,
		username:       username,
		home:           home,
		sessType:       chosen.Type,
		sessClass:      chosen.Class,
		display:        disp,
		xauthority:     xauth,
		waylandDisplay: waylandDisp,
		runtimeDir:     rtDir,
		dbusAddr:       dbusAddr,
		pulseServer:    pulseServer,
		desktop:        strings.TrimSpace(procEnv["XDG_CURRENT_DESKTOP"]),
	}
	env.sessionID = computeLinuxConsoleSessionID(chosen, disp, waylandDisp)
	return env, true
}

func buildLinuxStreamerEnv(sess linuxGraphicalEnv) []string {
	pathVal := os.Getenv("PATH")
	if pathVal == "" {
		pathVal = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
	}
	env := []string{
		"PATH=" + pathVal,
		"HOME=" + sess.home,
		"USER=" + sess.username,
		"LOGNAME=" + sess.username,
		"XDG_SESSION_TYPE=" + sess.sessType,
		"XDG_SESSION_CLASS=" + sess.sessClass,
	}
	if sess.runtimeDir != "" {
		env = append(env, "XDG_RUNTIME_DIR="+sess.runtimeDir)
	}
	if sess.dbusAddr != "" {
		env = append(env, "DBUS_SESSION_BUS_ADDRESS="+sess.dbusAddr)
	}
	if sess.display != "" {
		env = append(env, "DISPLAY="+sess.display)
	}
	if sess.xauthority != "" {
		env = append(env, "XAUTHORITY="+sess.xauthority)
	}
	if sess.waylandDisplay != "" {
		env = append(env, "WAYLAND_DISPLAY="+sess.waylandDisplay)
	}
	if sess.pulseServer != "" {
		env = append(env, "PULSE_SERVER="+sess.pulseServer)
	}
	if sess.desktop != "" {
		env = append(env, "XDG_CURRENT_DESKTOP="+sess.desktop)
	}
	if lang := os.Getenv("LANG"); lang != "" {
		env = append(env, "LANG="+lang)
	} else {
		env = append(env, "LANG=C.UTF-8")
	}
	return env
}

func currentConsoleSessionID() uint32 {
	if sess, ok := detectActiveLinuxGraphicalSession(); ok {
		return sess.sessionID
	}
	return 0
}

func startLinuxSessionWatcher(ctx context.Context, hostSvc *HostService) {
	if !isLinuxSystemMode() || hostSvc == nil {
		return
	}
	lastSID := currentConsoleSessionID()
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			nextSID := currentConsoleSessionID()
			if nextSID != 0 && nextSID != lastSID {
				log.Printf("[service] 🔄 检测到活跃图形会话变更 (0x%08x -> 0x%08x)，迁移串流会话", lastSID, nextSID)
				lastSID = nextSID
				hostSvc.NotifyConsoleSessionChanged()
			} else if nextSID != 0 {
				lastSID = nextSID
			}
		}
	}
}

func startStreamerProcessForHost(binPath, target string, onExit func()) (*managedStreamerProc, error) {
	var rnd [32]byte
	_, _ = rand.Read(rnd[:])
	authToken := hex.EncodeToString(rnd[:])

	args := []string{"--listen", target, "--watch-stdin", "--require-auth-stdin"}
	var sessID uint32
	var cmd *exec.Cmd
	var logSuffix string
	var vddCtl *linuxX11VDDController
	var vddParent, vddChild *os.File

	if sess, ok := detectActiveLinuxGraphicalSession(); ok {
		sessID = sess.sessionID
		backendMode := "auto"
		if sess.sessType == "x11" {
			backendMode = "x11"
		}
		if sess.sessType == "x11" && sess.display == "" {
			return nil, fmt.Errorf("检测到 X11 会话 %s (user=%s) 但未发现 DISPLAY", sess.loginctlID, sess.username)
		}
		if sess.sessType == "wayland" && sess.waylandDisplay == "" {
			return nil, fmt.Errorf("检测到 Wayland 会话 %s (user=%s) 但未发现 WAYLAND_DISPLAY", sess.loginctlID, sess.username)
		}
		args = append(args, "--backend", backendMode)
		if sess.sessType == "x11" && sess.sessClass != "greeter" && os.Geteuid() == 0 {
			if pf, cf, spErr := createLinuxX11VDDSocketPair(); spErr == nil {
				vddCtl = newLinuxX11VDDController()
				vddParent = pf
				vddChild = cf
				args = append(args, "--vdd-ctl-fd", "3")
			} else {
				log.Printf("[host] ⚠️ 创建 X11 虚拟屏控制通道失败: %v", spErr)
			}
		}
		cmd = exec.Command(binPath, args...)
		if vddChild != nil {
			cmd.ExtraFiles = []*os.File{vddChild}
		}
		cmd.Env = buildLinuxStreamerEnv(sess)
		if sess.uid != uint32(os.Geteuid()) {
			cmd.SysProcAttr = &syscall.SysProcAttr{
				Credential: &syscall.Credential{
					Uid:    sess.uid,
					Gid:    sess.gid,
					Groups: sess.groups,
				},
			}
		}
		logSuffix = fmt.Sprintf(" (session=%s sid=0x%08x user=%s type=%s class=%s backend=%s display=%s wayland=%s)",
			sess.loginctlID, sess.sessionID, sess.username, sess.sessType, sess.sessClass, backendMode, sess.display, sess.waylandDisplay)
	} else {
		cmd = exec.Command(binPath, args...)
	}

	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	stdinPipe, pErr := cmd.StdinPipe()
	if pErr != nil {
		if vddParent != nil {
			_ = vddParent.Close()
		}
		if vddChild != nil {
			_ = vddChild.Close()
		}
		return nil, fmt.Errorf("创建 stdin 管道失败: %w", pErr)
	}
	if err := cmd.Start(); err != nil {
		_ = stdinPipe.Close()
		if vddParent != nil {
			_ = vddParent.Close()
		}
		if vddChild != nil {
			_ = vddChild.Close()
		}
		return nil, fmt.Errorf("启动 %s 失败: %w", binPath, err)
	}
	if vddChild != nil {
		_ = vddChild.Close()
	}
	if vddCtl != nil && vddParent != nil {
		go vddCtl.ServeSocketPair(vddParent)
	}
	if _, wErr := io.WriteString(stdinPipe, "AUTH "+authToken+"\n"); wErr != nil {
		_ = stdinPipe.Close()
		if vddParent != nil {
			_ = vddParent.Close()
		}
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		return nil, fmt.Errorf("传递串流密钥失败: %w", wErr)
	}
	doneCh := make(chan struct{})
	p := &managedStreamerProc{
		sessionID:    sessID,
		listenTarget: target,
		cmd:          cmd,
		stdin:        stdinPipe,
		authToken:    authToken,
		vddCtl:       vddCtl,
		vddCtlParent: vddParent,
		doneCh:       doneCh,
	}
	go func() {
		_ = cmd.Wait()
		if onExit != nil {
			onExit()
		}
		close(doneCh)
	}()
	log.Printf("[host] 🎬 已按需拉起串流捕获端: %s --listen %s%s", binPath, target, logSuffix)
	return p, nil
}

func (p *managedStreamerProc) killFast() {
	p.kill()
}

func (p *managedStreamerProc) kill() {
	if p == nil {
		return
	}
	p.killOnce.Do(func() {
		if p.stdin != nil {
			_ = p.stdin.Close()
		}
		if p.cmd != nil && p.cmd.Process != nil {
			_ = p.cmd.Process.Signal(syscall.SIGTERM)
			waitDur := 400 * time.Millisecond
			if p.vddCtl != nil && p.vddCtl.IsAcquired() {
				// Allow streamer to restore Mutter/XRandR topology before force kill.
				waitDur = 1500 * time.Millisecond
			}
			if p.doneCh != nil {
				select {
				case <-p.doneCh:
					if p.vddCtl != nil {
						_ = p.vddCtl.Release()
					}
					return
				case <-time.After(waitDur):
				}
			}
			_ = p.cmd.Process.Kill()
		}
		if p.doneCh != nil {
			select {
			case <-p.doneCh:
			case <-time.After(400 * time.Millisecond):
			}
		}
		if p.vddCtlParent != nil {
			_ = p.vddCtlParent.Close()
		}
		if p.vddCtl != nil {
			_ = p.vddCtl.Release()
		}
	})
}
