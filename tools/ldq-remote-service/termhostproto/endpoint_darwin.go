//go:build darwin

package termhostproto

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

const (
	// SystemSocketDir is kept short so paths stay well under macOS sun_path (104 bytes).
	SystemSocketDir = "/var/run/ldq-term"
	SocketSuffix    = ".sock"
)

type SessionSocket struct {
	SessionID string
	Path      string
}

func UserSocketDir(uid int) string {
	return fmt.Sprintf("/tmp/ldq-term-%d", uid)
}

func DefaultSocketDirForEUID(euid int) string {
	if euid == 0 {
		return SystemSocketDir
	}
	return UserSocketDir(euid)
}

func DefaultSocketDir() string {
	return DefaultSocketDirForEUID(os.Geteuid())
}

func SocketNameForSession(sessionID string) string {
	return PipePrefix + strings.TrimSpace(sessionID) + SocketSuffix
}

func SocketPathForSession(dir, sessionID string) string {
	cleanDir := strings.TrimSpace(dir)
	if cleanDir == "" {
		cleanDir = DefaultSocketDir()
	}
	return filepath.Join(cleanDir, SocketNameForSession(sessionID))
}

func SessionIDFromSocketName(name string) (string, bool) {
	trimmed := strings.TrimSpace(name)
	if !strings.HasPrefix(trimmed, PipePrefix) || !strings.HasSuffix(trimmed, SocketSuffix) {
		return "", false
	}
	id := strings.TrimSuffix(strings.TrimPrefix(trimmed, PipePrefix), SocketSuffix)
	if id == "" || strings.ContainsAny(id, `\/`) {
		return "", false
	}
	return id, true
}

// EnsureSocketDir creates dir if missing, refuses symlinks, verifies ownership,
// and applies mode so local Unix sockets cannot be hijacked via /tmp races.
func EnsureSocketDir(dir string, ownerUID, ownerGID int, mode os.FileMode) error {
	cleanDir := filepath.Clean(strings.TrimSpace(dir))
	if cleanDir == "" || cleanDir == "." || cleanDir == "/" {
		return fmt.Errorf("invalid socket dir: %q", dir)
	}
	st, err := os.Lstat(cleanDir)
	if err != nil {
		if !os.IsNotExist(err) {
			return err
		}
		if mErr := os.MkdirAll(cleanDir, mode); mErr != nil {
			return mErr
		}
		st, err = os.Lstat(cleanDir)
		if err != nil {
			return err
		}
	}
	if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
		return fmt.Errorf("socket dir %s is not a real directory", cleanDir)
	}
	if ownerUID >= 0 && os.Geteuid() == 0 {
		if sys, ok := st.Sys().(*syscall.Stat_t); ok && int(sys.Uid) != ownerUID {
			_ = os.Chown(cleanDir, ownerUID, ownerGID)
		}
	} else if ownerUID >= 0 {
		if sys, ok := st.Sys().(*syscall.Stat_t); ok && int(sys.Uid) != ownerUID {
			return fmt.Errorf("socket dir %s owned by uid %d, expected %d", cleanDir, sys.Uid, ownerUID)
		}
	}
	return os.Chmod(cleanDir, mode)
}

func CandidateSocketDirs(consoleUID int) []string {
	euid := os.Geteuid()
	var dirs []string
	seen := make(map[string]struct{}, 3)
	add := func(d string) {
		c := filepath.Clean(strings.TrimSpace(d))
		if c == "" {
			return
		}
		if _, ok := seen[c]; ok {
			return
		}
		seen[c] = struct{}{}
		dirs = append(dirs, c)
	}
	if euid == 0 {
		add(SystemSocketDir)
		if consoleUID > 0 {
			add(UserSocketDir(consoleUID))
		}
	} else {
		add(UserSocketDir(euid))
		add(SystemSocketDir)
	}
	return dirs
}

func isSafeUserSocketDir(dir string, expectUID int) bool {
	st, err := os.Lstat(dir)
	if err != nil || st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
		return false
	}
	if expectUID >= 0 {
		if sys, ok := st.Sys().(*syscall.Stat_t); ok {
			if int(sys.Uid) != expectUID {
				return false
			}
		}
	}
	return true
}

func DiscoverSessionSockets(consoleUID int) []SessionSocket {
	euid := os.Geteuid()
	var out []SessionSocket
	seen := make(map[string]struct{})
	for _, dir := range CandidateSocketDirs(consoleUID) {
		expectUID := -1
		if dir == SystemSocketDir {
			expectUID = 0
		} else if euid == 0 && consoleUID > 0 && dir == UserSocketDir(consoleUID) {
			expectUID = consoleUID
		} else if euid != 0 && dir == UserSocketDir(euid) {
			expectUID = euid
		}
		if !isSafeUserSocketDir(dir, expectUID) {
			continue
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			id, ok := SessionIDFromSocketName(e.Name())
			if !ok {
				continue
			}
			if _, dup := seen[id]; dup {
				continue
			}
			full := filepath.Join(dir, e.Name())
			st, err := os.Lstat(full)
			if err != nil || st.Mode()&os.ModeSymlink != 0 || st.Mode()&os.ModeSocket == 0 {
				continue
			}
			if expectUID > 0 {
				if sys, ok := st.Sys().(*syscall.Stat_t); ok && int(sys.Uid) != expectUID {
					continue
				}
			}
			seen[id] = struct{}{}
			out = append(out, SessionSocket{SessionID: id, Path: full})
		}
	}
	return out
}

func FindSocketPathForSession(sessionID string, consoleUID int) string {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return ""
	}
	for _, sock := range DiscoverSessionSockets(consoleUID) {
		if sock.SessionID == sid {
			return sock.Path
		}
	}
	return ""
}
