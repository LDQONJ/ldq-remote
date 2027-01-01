//go:build linux

package termhostproto

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// LookupLinuxActiveUID returns SUDO_UID when invoked via sudo, or the first non-root /run/user/<uid>
// owner directory when running as root; returns 0 if none is active.
func LookupLinuxActiveUID() int {
	if raw := strings.TrimSpace(os.Getenv("SUDO_UID")); raw != "" {
		if uid, err := strconv.Atoi(raw); err == nil && uid > 0 {
			return uid
		}
	}
	entries, err := os.ReadDir("/run/user")
	if err != nil {
		return 0
	}
	best := 0
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		uid, pErr := strconv.Atoi(e.Name())
		if pErr != nil || uid < 1000 {
			continue
		}
		if st, sErr := os.Stat("/run/user/" + e.Name()); sErr == nil {
			if sys, ok := st.Sys().(*syscall.Stat_t); ok && int(sys.Uid) == uid {
				if best == 0 || uid < best {
					best = uid
				}
			}
		}
	}
	return best
}

// ParsePasswdUserShell extracts the login shell for username from /etc/passwd content.
func ParsePasswdUserShell(passwdContent, username string) string {
	want := strings.TrimSpace(username)
	if want == "" {
		return ""
	}
	sc := bufio.NewScanner(strings.NewReader(passwdContent))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.Split(line, ":")
		if len(parts) < 7 {
			continue
		}
		if parts[0] == want {
			sh := strings.TrimSpace(parts[6])
			if strings.HasPrefix(sh, "/") && !strings.HasSuffix(sh, "/nologin") && !strings.HasSuffix(sh, "/false") {
				return sh
			}
			return ""
		}
	}
	return ""
}

func LookupLinuxUserShell(username string) string {
	u := strings.TrimSpace(username)
	if u != "" {
		if data, err := os.ReadFile("/etc/passwd"); err == nil {
			if sh := ParsePasswdUserShell(string(data), u); sh != "" {
				return sh
			}
		}
		if getentPath, err := exec.LookPath("getent"); err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
			out, gErr := exec.CommandContext(ctx, getentPath, "passwd", u).Output()
			cancel()
			if gErr == nil {
				if sh := ParsePasswdUserShell(string(out), u); sh != "" {
					return sh
				}
			}
		}
	}
	if env := strings.TrimSpace(os.Getenv("SHELL")); env != "" && !strings.HasSuffix(env, "/nologin") {
		return env
	}
	if isExecutableFile("/bin/bash") {
		return "/bin/bash"
	}
	return "/bin/sh"
}

func LookupUserGroups(u *user.User) []uint32 {
	if u == nil {
		return nil
	}
	primaryGID := uint32(0)
	if g, pErr := strconv.ParseUint(u.Gid, 10, 32); pErr == nil {
		primaryGID = uint32(g)
	}
	gids, err := u.GroupIds()
	if err != nil {
		return []uint32{primaryGID}
	}
	seen := make(map[uint32]struct{}, len(gids)+1)
	out := make([]uint32, 0, len(gids)+1)
	seen[primaryGID] = struct{}{}
	out = append(out, primaryGID)
	for _, s := range gids {
		v, pErr := strconv.ParseUint(s, 10, 32)
		if pErr != nil {
			continue
		}
		gv := uint32(v)
		if _, dup := seen[gv]; dup {
			continue
		}
		seen[gv] = struct{}{}
		out = append(out, gv)
	}
	return out
}

// ChownPTYSlaveForUser transfers ownership of the PTY slave to targetUID while preserving
// the tty group and 0620 mode so the unprivileged shell can claim TIOCSCTTY and /dev/tty.
func ChownPTYSlaveForUser(slave *os.File, targetUID int) error {
	if slave == nil || os.Geteuid() != 0 || targetUID <= 0 {
		return nil
	}
	fd := int(slave.Fd())
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return err
	}
	if err := unix.Fchown(fd, targetUID, int(st.Gid)); err != nil {
		return err
	}
	return unix.Fchmod(fd, 0o620)
}

func BuildLinuxPTYEnv(targetUser, homeDir, shellPath, sessionID string) []string {
	envMap := make(map[string]string)
	for _, kv := range os.Environ() {
		if idx := strings.IndexByte(kv, '='); idx > 0 {
			envMap[kv[:idx]] = kv[idx+1:]
		}
	}
	for _, k := range []string{
		"LDQ_SHELL_LOGIN",
		"LDQ_ZDOTDIR",
		"LDQ_ORIG_ZDOTDIR",
		"ENV",
		"BASH_ENV",
		"SHLVL",
		"OLDPWD",
		"PWD",
	} {
		delete(envMap, k)
	}
	if targetUser != "" {
		if cur, err := user.LookupId(strconv.Itoa(os.Geteuid())); err == nil && cur != nil && cur.Username != targetUser {
			for _, k := range []string{
				"ZDOTDIR",
				"XDG_CONFIG_HOME",
				"XDG_DATA_HOME",
				"XDG_CACHE_HOME",
				"XDG_STATE_HOME",
				"XDG_RUNTIME_DIR",
				"DBUS_SESSION_BUS_ADDRESS",
				"MAIL",
				"SUDO_COMMAND",
				"SUDO_USER",
				"SUDO_UID",
				"SUDO_GID",
			} {
				delete(envMap, k)
			}
		}
	}
	const defaultPath = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
	if curPath := strings.TrimSpace(envMap["PATH"]); curPath == "" {
		envMap["PATH"] = defaultPath
	} else {
		for _, p := range []string{"/usr/local/bin", "/usr/bin", "/bin"} {
			if !strings.Contains(curPath, p) {
				curPath += ":" + p
			}
		}
		envMap["PATH"] = curPath
	}
	if homeDir != "" {
		envMap["HOME"] = homeDir
	}
	if targetUser != "" {
		envMap["USER"] = targetUser
		envMap["LOGNAME"] = targetUser
	}
	if shellPath != "" {
		envMap["SHELL"] = shellPath
	}
	if lang := strings.TrimSpace(envMap["LANG"]); lang == "" || !strings.Contains(strings.ToUpper(lang), "UTF") {
		envMap["LANG"] = "C.UTF-8"
	}
	envMap["TERM"] = "xterm-256color"
	envMap["COLORTERM"] = "truecolor"
	envMap["TERM_PROGRAM"] = "ldq-term"
	if sessionID != "" {
		envMap["LDQ_TERM_SESSION"] = sessionID
	}
	out := make([]string, 0, len(envMap))
	for k, v := range envMap {
		out = append(out, k+"="+v)
	}
	return out
}

// OpenLinuxPTY opens a pure-Go Linux PTY pair via /dev/ptmx, TIOCSPTLCK, and TIOCGPTN.
func OpenLinuxPTY() (master *os.File, slave *os.File, err error) {
	mfd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("open /dev/ptmx: %w", err)
	}
	cleanupMaster := func() { _ = unix.Close(mfd) }

	var unlock int32
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(mfd), unix.TIOCSPTLCK, uintptr(unsafe.Pointer(&unlock))); errno != 0 {
		cleanupMaster()
		return nil, nil, fmt.Errorf("TIOCSPTLCK: %w", errno)
	}
	var ptyNum uint32
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(mfd), unix.TIOCGPTN, uintptr(unsafe.Pointer(&ptyNum))); errno != 0 {
		cleanupMaster()
		return nil, nil, fmt.Errorf("TIOCGPTN: %w", errno)
	}
	slaveName := fmt.Sprintf("/dev/pts/%d", ptyNum)
	sfd, err := unix.Open(slaveName, unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		cleanupMaster()
		return nil, nil, fmt.Errorf("open slave %s: %w", slaveName, err)
	}
	return os.NewFile(uintptr(mfd), "/dev/ptmx"), os.NewFile(uintptr(sfd), slaveName), nil
}

// ResolveLinuxSpawnUser computes target uid/gid/groups/username/homeDir for launching a PTY shell.
func ResolveLinuxSpawnUser(targetUID, targetGID int, targetUser string) (uid, gid int, groups []uint32, username, homeDir string) {
	euid := os.Geteuid()
	egid := os.Getegid()
	uid, gid = euid, egid

	var u *user.User
	if targetUID >= 0 && euid == 0 {
		if looked, err := user.LookupId(strconv.Itoa(targetUID)); err == nil {
			u = looked
		}
		uid = targetUID
		if targetGID >= 0 {
			gid = targetGID
		} else if u != nil {
			if g, pErr := strconv.Atoi(u.Gid); pErr == nil {
				gid = g
			}
		}
	} else if strings.TrimSpace(targetUser) != "" && euid == 0 {
		if looked, err := user.Lookup(strings.TrimSpace(targetUser)); err == nil {
			u = looked
			if v, pErr := strconv.Atoi(u.Uid); pErr == nil {
				uid = v
			}
			if g, pErr := strconv.Atoi(u.Gid); pErr == nil {
				gid = g
			}
		}
	}
	if u == nil {
		if looked, err := user.LookupId(strconv.Itoa(uid)); err == nil {
			u = looked
		} else if cur, err := user.Current(); err == nil {
			u = cur
		}
	}
	if u != nil {
		username = u.Username
		homeDir = u.HomeDir
		groups = LookupUserGroups(u)
	}
	if len(groups) == 0 {
		groups = []uint32{uint32(gid)}
	}
	if username == "" {
		username = strings.TrimSpace(os.Getenv("USER"))
	}
	if homeDir == "" {
		homeDir, _ = os.UserHomeDir()
	}
	if homeDir == "" && username == "root" {
		homeDir = "/root"
	}
	return uid, gid, groups, username, homeDir
}
