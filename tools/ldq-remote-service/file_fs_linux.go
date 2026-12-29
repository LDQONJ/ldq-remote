//go:build linux && !android

package tunnel

import (
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"com.ldq/ldq-tunnel/termhostproto"
)

type unixDesktopDirs struct {
	desktop   string
	downloads string
	documents string
	pictures  string
}

var (
	linuxDesktopHomeCacheMu sync.Mutex
	linuxDesktopHomeCache   string
	linuxDesktopHomeCacheAt time.Time
)

const linuxDesktopHomeCacheTTL = 2 * time.Second

func isExistingDirPath(p string) bool {
	clean := strings.TrimSpace(p)
	if clean == "" {
		return false
	}
	st, err := os.Stat(clean)
	return err == nil && st.IsDir()
}

func isLinuxDisplayManagerUser(username string) bool {
	switch strings.ToLower(strings.TrimSpace(username)) {
	case "", "root", "gdm", "gdm3", "sddm", "lightdm", "lxdm", "greetd", "xdm", "mdm":
		return true
	default:
		return false
	}
}

func pickBestLinuxDesktopUserSession(sessions []linuxLoginctlSession) (linuxLoginctlSession, bool) {
	bestIdx := -1
	bestScore := -1
	for i, s := range sessions {
		if s.UID == 0 || isLinuxDisplayManagerUser(s.User) {
			continue
		}
		if s.Class == "greeter" || s.Class == "manager" || s.State == "closing" {
			continue
		}
		if s.Type != "x11" && s.Type != "wayland" {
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
		} else if s.State == "online" {
			score += 10
		}
		if s.Class == "user" {
			score += 5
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

func lookupExistingUserHomeByName(username string) string {
	clean := strings.TrimSpace(username)
	if clean == "" {
		return ""
	}
	u, err := user.Lookup(clean)
	if err != nil || u == nil {
		return ""
	}
	home := strings.TrimSpace(u.HomeDir)
	if isExistingDirPath(home) {
		return filepath.Clean(home)
	}
	return ""
}

func lookupExistingUserHomeByUID(uid uint32) string {
	u, err := user.LookupId(strconv.FormatUint(uint64(uid), 10))
	if err != nil || u == nil {
		return ""
	}
	home := strings.TrimSpace(u.HomeDir)
	if isExistingDirPath(home) {
		return filepath.Clean(home)
	}
	return ""
}

func resolveLinuxDesktopUserHomeDirUncached() string {
	if os.Geteuid() != 0 {
		return ""
	}
	// 1. Active or online graphical desktop user session (X11/Wayland).
	if sess, ok := pickBestLinuxDesktopUserSession(listLinuxLoginctlSessions()); ok {
		if home := lookupExistingUserHomeByUID(sess.UID); home != "" {
			return home
		}
		if home := lookupExistingUserHomeByName(sess.User); home != "" {
			return home
		}
	}
	// 2. Configured defaultLoginUser in system service config (covers login screen / pre-login boot).
	if cfg, err := LoadServiceConfig(ServiceConfigPath(LinuxSystemStateDir)); err == nil {
		if clean := strings.TrimSpace(cfg.DefaultLoginUser); clean != "" && !isLinuxDisplayManagerUser(clean) {
			if home := lookupExistingUserHomeByName(clean); home != "" {
				return home
			}
		}
	}
	// 3. Elevation env or active /run/user/<uid> (>=1000).
	if pkUID := strings.TrimSpace(os.Getenv("PKEXEC_UID")); pkUID != "" && pkUID != "0" {
		if uid, err := strconv.ParseUint(pkUID, 10, 32); err == nil && uid > 0 {
			if home := lookupExistingUserHomeByUID(uint32(uid)); home != "" {
				return home
			}
		}
	}
	if su := strings.TrimSpace(os.Getenv("SUDO_USER")); su != "" && !isLinuxDisplayManagerUser(su) {
		if home := lookupExistingUserHomeByName(su); home != "" {
			return home
		}
	}
	if activeUID := termhostproto.LookupLinuxActiveUID(); activeUID > 0 {
		if home := lookupExistingUserHomeByUID(uint32(activeUID)); home != "" {
			return home
		}
	}
	// 4. Headless root-only Linux server: prefer /root from passwd over "/".
	if home := lookupExistingUserHomeByUID(0); home != "" {
		return home
	}
	return ""
}

func resolveLinuxDesktopUserHomeDir() string {
	if os.Geteuid() != 0 {
		return ""
	}
	now := time.Now()
	linuxDesktopHomeCacheMu.Lock()
	if linuxDesktopHomeCache != "" && now.Sub(linuxDesktopHomeCacheAt) < linuxDesktopHomeCacheTTL {
		cached := linuxDesktopHomeCache
		linuxDesktopHomeCacheMu.Unlock()
		return cached
	}
	linuxDesktopHomeCacheMu.Unlock()

	resolved := resolveLinuxDesktopUserHomeDirUncached()

	linuxDesktopHomeCacheMu.Lock()
	linuxDesktopHomeCache = resolved
	linuxDesktopHomeCacheAt = time.Now()
	linuxDesktopHomeCacheMu.Unlock()
	return resolved
}

func unescapeXDGDoubleQuoted(s string) string {
	if !strings.ContainsRune(s, '\\') {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			b.WriteByte(s[i])
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func expandXDGUserDirValue(raw, cleanHome string) (string, bool) {
	val := strings.TrimSpace(raw)
	if val == "" {
		return "", false
	}
	// Single-quoted literal absolute path (no variable expansion).
	if len(val) >= 2 && val[0] == '\'' && val[len(val)-1] == '\'' {
		inner := val[1 : len(val)-1]
		if !strings.HasPrefix(inner, "/") {
			return "", false
		}
		return filepath.Clean(inner), true
	}

	doubleQuoted := false
	inner := val
	if len(val) >= 2 && val[0] == '"' && val[len(val)-1] == '"' {
		doubleQuoted = true
		inner = val[1 : len(val)-1]
	}

	var prefix, rest string
	switch {
	case inner == "$HOME" || inner == "${HOME}":
		if cleanHome == "" {
			return "", false
		}
		return cleanHome, true
	case strings.HasPrefix(inner, "$HOME/"):
		if cleanHome == "" {
			return "", false
		}
		prefix = cleanHome
		rest = inner[len("$HOME"):]
	case strings.HasPrefix(inner, "${HOME}/"):
		if cleanHome == "" {
			return "", false
		}
		prefix = cleanHome
		rest = inner[len("${HOME}"):]
	case strings.HasPrefix(inner, "/"):
		rest = inner
	default:
		return "", false
	}

	if doubleQuoted {
		rest = unescapeXDGDoubleQuoted(rest)
	}
	var full string
	if prefix != "" {
		full = filepath.Join(prefix, strings.TrimPrefix(rest, "/"))
	} else {
		full = filepath.Clean(rest)
	}
	if !filepath.IsAbs(full) {
		return "", false
	}
	return filepath.Clean(full), true
}

// parseXDGUserDirs parses Freedesktop user-dirs.dirs content per xdg-user-dirs(5).
// Entries resolving back to homeDir itself (the XDG convention for disabled dirs) are omitted.
func parseXDGUserDirs(content, homeDir string) map[string]string {
	cleanHome := strings.TrimSpace(homeDir)
	if cleanHome != "" {
		cleanHome = filepath.Clean(cleanHome)
	}
	out := make(map[string]string, 8)
	for _, rawLine := range strings.Split(content, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		if !strings.HasPrefix(key, "XDG_") || !strings.HasSuffix(key, "_DIR") {
			continue
		}
		resolved, ok := expandXDGUserDirValue(val, cleanHome)
		if !ok || resolved == "" {
			continue
		}
		if cleanHome != "" && resolved == cleanHome {
			continue
		}
		out[key] = resolved
	}
	return out
}

func resolveLinuxDesktopDirsWithFS(
	primary string,
	readFile func(string) ([]byte, error),
	isDir func(string) bool,
) unixDesktopDirs {
	cleanPrimary := strings.TrimSpace(primary)
	if cleanPrimary == "" || cleanPrimary == "." {
		return unixDesktopDirs{}
	}
	cleanPrimary = filepath.Clean(cleanPrimary)

	var xdg map[string]string
	cfgCandidates := make([]string, 0, 2)
	if os.Geteuid() != 0 {
		if xdgCfg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdgCfg != "" {
			if envHome := strings.TrimSpace(os.Getenv("HOME")); envHome != "" && filepath.Clean(envHome) == cleanPrimary {
				cfgCandidates = append(cfgCandidates, filepath.Join(xdgCfg, "user-dirs.dirs"))
			}
		}
	}
	cfgCandidates = append(cfgCandidates, filepath.Join(cleanPrimary, ".config", "user-dirs.dirs"))
	for _, cfgPath := range cfgCandidates {
		if raw, err := readFile(cfgPath); err == nil && len(raw) > 0 {
			xdg = parseXDGUserDirs(string(raw), cleanPrimary)
			break
		}
	}

	pick := func(xdgKey string, fallbackNames ...string) string {
		if xdg != nil {
			if p := strings.TrimSpace(xdg[xdgKey]); p != "" && isDir(p) {
				return filepath.Clean(p)
			}
		}
		for _, name := range fallbackNames {
			cand := filepath.Join(cleanPrimary, name)
			if isDir(cand) {
				return filepath.Clean(cand)
			}
		}
		return ""
	}
	return unixDesktopDirs{
		desktop:   pick("XDG_DESKTOP_DIR", "Desktop", "桌面"),
		downloads: pick("XDG_DOWNLOAD_DIR", "Downloads", "下载"),
		documents: pick("XDG_DOCUMENTS_DIR", "Documents", "文档"),
		pictures:  pick("XDG_PICTURES_DIR", "Pictures", "图片"),
	}
}

func resolveUnixDesktopDirs(primary string) unixDesktopDirs {
	return resolveLinuxDesktopDirsWithFS(primary, os.ReadFile, isExistingDirPath)
}

// lookupNonRootParentOwner returns the (uid, gid, true) of the nearest existing
// ancestor directory of path if it is owned by a non-root user (uid > 0).
func lookupNonRootParentOwner(path string) (uid, gid int, ok bool) {
	cur := filepath.Clean(strings.TrimSpace(path))
	for cur != "" && cur != "." {
		st, err := os.Lstat(cur)
		if err == nil {
			if st.IsDir() {
				if sys, sysOK := st.Sys().(*syscall.Stat_t); sysOK && sys.Uid > 0 {
					return int(sys.Uid), int(sys.Gid), true
				}
			}
			return 0, 0, false
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return 0, 0, false
}

// mkdirAllForLocalWrite creates dir (and any missing parents) with perm.
// When running as root on Linux inside a non-root user's directory tree,
// newly created directories inherit the nearest existing parent directory's uid:gid.
func mkdirAllForLocalWrite(dir string, perm os.FileMode) error {
	clean := filepath.Clean(strings.TrimSpace(dir))
	if clean == "" || clean == "." {
		return os.MkdirAll(dir, perm)
	}
	if os.Geteuid() != 0 {
		return os.MkdirAll(clean, perm)
	}
	var toCreate []string
	cur := clean
	for cur != "" && cur != "." && cur != "/" {
		if _, err := os.Lstat(cur); err == nil {
			break
		}
		toCreate = append(toCreate, cur)
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	uid, gid, inherit := lookupNonRootParentOwner(cur)
	if err := os.MkdirAll(clean, perm); err != nil {
		return err
	}
	if inherit {
		for i := len(toCreate) - 1; i >= 0; i-- {
			if st, err := os.Lstat(toCreate[i]); err == nil && st.IsDir() {
				_ = os.Chown(toCreate[i], uid, gid)
			}
		}
	}
	return nil
}

// chownFileFromParent transfers ownership of an open file descriptor to the
// nearest existing parent directory's non-root uid:gid when running as root.
func chownFileFromParent(f *os.File, parentDir string) {
	if f == nil || os.Geteuid() != 0 {
		return
	}
	if uid, gid, ok := lookupNonRootParentOwner(parentDir); ok {
		_ = f.Chown(uid, gid)
	}
}
