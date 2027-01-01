//go:build darwin

package termhostproto

import (
	"bytes"
	"context"
	"errors"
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

func LookupDarwinConsoleUID() int {
	st, err := os.Stat("/dev/console")
	if err != nil {
		return 0
	}
	if sys, ok := st.Sys().(*syscall.Stat_t); ok && sys.Uid > 0 {
		return int(sys.Uid)
	}
	return 0
}

func lookupDarwinDsclShell(username string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/bin/dscl", ".", "-read", "/Users/"+username, "UserShell").Output()
	if err != nil {
		return ""
	}
	fields := strings.Fields(string(out))
	if len(fields) >= 2 && strings.HasPrefix(fields[1], "/") &&
		!strings.HasSuffix(fields[1], "/nologin") && !strings.HasSuffix(fields[1], "/false") {
		return fields[1]
	}
	return ""
}

func LookupDarwinUserShell(username string) string {
	u := strings.TrimSpace(username)
	if u == "root" {
		// Stock macOS sets root's UserShell to /bin/sh; honor explicit custom shells
		// (e.g. bash/zsh/fish via chsh) while keeping /bin/zsh as the interactive default.
		if sh := lookupDarwinDsclShell("root"); sh != "" && sh != "/bin/sh" {
			return sh
		}
		return "/bin/zsh"
	}
	if u != "" {
		if sh := lookupDarwinDsclShell(u); sh != "" {
			return sh
		}
	}
	if env := strings.TrimSpace(os.Getenv("SHELL")); env != "" &&
		!strings.HasSuffix(env, "/nologin") && !strings.HasSuffix(env, "/false") {
		return env
	}
	return "/bin/zsh"
}

func MaxDarwinGroups() int {
	if n, err := unix.SysctlUint32("kern.ngroups"); err == nil && n > 0 && n <= 1024 {
		return int(n)
	}
	return 16
}

// ClampDarwinGroups deduplicates supplementary group IDs, keeps primaryGID (and admin gid 80
// when present), and truncates to maxGroups so setgroups(2) never fails with EINVAL on macOS
// (where kern.ngroups defaults to 16).
func ClampDarwinGroups(primaryGID uint32, rawGroups []uint32, maxGroups int) []uint32 {
	if maxGroups <= 0 {
		maxGroups = 16
	}
	out := make([]uint32, 0, maxGroups)
	seen := make(map[uint32]struct{}, maxGroups)
	add := func(g uint32) {
		if len(out) >= maxGroups {
			return
		}
		if _, ok := seen[g]; ok {
			return
		}
		seen[g] = struct{}{}
		out = append(out, g)
	}
	add(primaryGID)
	for _, g := range rawGroups {
		if g == 80 { // admin group
			add(g)
			break
		}
	}
	for _, g := range rawGroups {
		add(g)
		if len(out) >= maxGroups {
			break
		}
	}
	return out
}

func LookupUserGroups(u *user.User) []uint32 {
	if u == nil {
		return nil
	}
	gids, err := u.GroupIds()
	if err != nil {
		return nil
	}
	raw := make([]uint32, 0, len(gids))
	for _, s := range gids {
		if v, pErr := strconv.ParseUint(s, 10, 32); pErr == nil {
			raw = append(raw, uint32(v))
		}
	}
	primaryGID := uint32(0)
	if g, pErr := strconv.ParseUint(u.Gid, 10, 32); pErr == nil {
		primaryGID = uint32(g)
	}
	return ClampDarwinGroups(primaryGID, raw, MaxDarwinGroups())
}

// ChownPTYSlaveForUser transfers ownership of the PTY slave to targetUID while preserving
// macOS's tty group and 0620 mode so the unprivileged shell can claim TIOCSCTTY and /dev/tty.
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

func BuildDarwinPTYEnv(targetUser, homeDir, shellPath, sessionID string) []string {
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
	const defaultPath = "/opt/homebrew/bin:/opt/homebrew/sbin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"
	if curPath := strings.TrimSpace(envMap["PATH"]); curPath == "" {
		envMap["PATH"] = defaultPath
	} else {
		for _, p := range []string{"/opt/homebrew/bin", "/usr/local/bin"} {
			if !strings.Contains(curPath, p) {
				curPath = p + ":" + curPath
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
		envMap["LANG"] = "en_US.UTF-8"
	}
	envMap["TERM"] = "xterm-256color"
	envMap["COLORTERM"] = "truecolor"
	envMap["TERM_PROGRAM"] = "ldq-term"
	if sessionID != "" {
		envMap["LDQ_TERM_SESSION"] = sessionID
	}
	delete(envMap, "XPC_SERVICE_NAME")
	out := make([]string, 0, len(envMap))
	for k, v := range envMap {
		out = append(out, k+"="+v)
	}
	return out
}

func OpenDarwinPTY() (master *os.File, slave *os.File, err error) {
	mfd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("open /dev/ptmx: %w", err)
	}
	cleanupMaster := func() { _ = unix.Close(mfd) }

	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(mfd), unix.TIOCPTYGRANT, 0); errno != 0 {
		cleanupMaster()
		return nil, nil, fmt.Errorf("TIOCPTYGRANT: %w", errno)
	}
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(mfd), unix.TIOCPTYUNLK, 0); errno != 0 {
		cleanupMaster()
		return nil, nil, fmt.Errorf("TIOCPTYUNLK: %w", errno)
	}
	var nameBuf [128]byte
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(mfd), unix.TIOCPTYGNAME, uintptr(unsafe.Pointer(&nameBuf[0]))); errno != 0 {
		cleanupMaster()
		return nil, nil, fmt.Errorf("TIOCPTYGNAME: %w", errno)
	}
	n := bytes.IndexByte(nameBuf[:], 0)
	if n <= 0 {
		cleanupMaster()
		return nil, nil, errors.New("TIOCPTYGNAME returned empty name")
	}
	slaveName := string(nameBuf[:n])

	sfd, err := unix.Open(slaveName, unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		cleanupMaster()
		return nil, nil, fmt.Errorf("open slave %s: %w", slaveName, err)
	}
	return os.NewFile(uintptr(mfd), "/dev/ptmx"), os.NewFile(uintptr(sfd), slaveName), nil
}

// ResolveDarwinSpawnUser computes target uid/gid/groups/username/homeDir for launching a PTY shell.
func ResolveDarwinSpawnUser(targetUID, targetGID int, targetUser string) (uid, gid int, groups []uint32, username, homeDir string) {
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
	if len(groups) > 0 {
		groups = ClampDarwinGroups(uint32(gid), groups, MaxDarwinGroups())
	} else {
		groups = []uint32{uint32(gid)}
	}
	if username == "" {
		username = strings.TrimSpace(os.Getenv("USER"))
	}
	if homeDir == "" {
		homeDir, _ = os.UserHomeDir()
	}
	if homeDir == "" && username == "root" {
		homeDir = "/var/root"
	}
	return uid, gid, groups, username, homeDir
}
