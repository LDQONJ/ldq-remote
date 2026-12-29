//go:build linux && !android

package tunnel

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestParseXDGUserDirs(t *testing.T) {
	sample := `
# Freedesktop user-dirs.dirs sample
XDG_DESKTOP_DIR="$HOME/桌面"
XDG_DOWNLOAD_DIR="$HOME/下载"
XDG_DOCUMENTS_DIR="${HOME}/My \"Work\" Docs"
XDG_PICTURES_DIR="/mnt/data/My Pictures"
XDG_MUSIC_DIR='/srv/media/Music'
XDG_TEMPLATES_DIR="$HOME/"
XDG_PUBLICSHARE_DIR="$HOME"
XDG_VIDEOS_DIR="relative/invalid"
OTHER_KEY="/ignored"
`
	got := parseXDGUserDirs(sample, "/home/ldq")

	checks := map[string]string{
		"XDG_DESKTOP_DIR":   "/home/ldq/桌面",
		"XDG_DOWNLOAD_DIR":  "/home/ldq/下载",
		"XDG_DOCUMENTS_DIR": `/home/ldq/My "Work" Docs`,
		"XDG_PICTURES_DIR":  "/mnt/data/My Pictures",
		"XDG_MUSIC_DIR":     "/srv/media/Music",
	}
	for k, want := range checks {
		if got[k] != want {
			t.Fatalf("key %s: got %q, want %q", k, got[k], want)
		}
	}
	for _, omitted := range []string{"XDG_TEMPLATES_DIR", "XDG_PUBLICSHARE_DIR", "XDG_VIDEOS_DIR", "OTHER_KEY"} {
		if v, ok := got[omitted]; ok {
			t.Fatalf("expected %s to be omitted, got %q", omitted, v)
		}
	}
}

func TestResolveLinuxDesktopDirsWithFS(t *testing.T) {
	t.Run("prefers xdg user-dirs.dirs including custom and localized paths", func(t *testing.T) {
		files := map[string][]byte{
			"/home/ldq/.config/user-dirs.dirs": []byte(
				"XDG_DESKTOP_DIR=\"$HOME/桌面\"\n" +
					"XDG_DOWNLOAD_DIR=\"/data/downloads\"\n" +
					"XDG_DOCUMENTS_DIR=\"$HOME/文档\"\n" +
					"XDG_PICTURES_DIR=\"$HOME/图片\"\n",
			),
		}
		existing := map[string]bool{
			"/home/ldq/桌面":      true,
			"/home/ldq/Desktop": true,
			"/data/downloads":   true,
			"/home/ldq/文档":      true,
			"/home/ldq/图片":      true,
		}
		dirs := resolveLinuxDesktopDirsWithFS(
			"/home/ldq",
			func(p string) ([]byte, error) {
				if b, ok := files[p]; ok {
					return b, nil
				}
				return nil, os.ErrNotExist
			},
			func(p string) bool { return existing[p] },
		)
		if dirs.desktop != "/home/ldq/桌面" ||
			dirs.downloads != "/data/downloads" ||
			dirs.documents != "/home/ldq/文档" ||
			dirs.pictures != "/home/ldq/图片" {
			t.Fatalf("unexpected resolved dirs: %+v", dirs)
		}
	})

	t.Run("falls back cleanly when user-dirs.dirs is missing or stale", func(t *testing.T) {
		existing := map[string]bool{
			"/home/alice/Desktop": true,
			"/home/alice/下载":      true,
		}
		dirs := resolveLinuxDesktopDirsWithFS(
			"/home/alice",
			func(string) ([]byte, error) { return nil, os.ErrNotExist },
			func(p string) bool { return existing[p] },
		)
		if dirs.desktop != "/home/alice/Desktop" || dirs.downloads != "/home/alice/下载" || dirs.documents != "" {
			t.Fatalf("unexpected fallback dirs: %+v", dirs)
		}
	})
}

func TestPickBestLinuxDesktopUserSession(t *testing.T) {
	sessions := []linuxLoginctlSession{
		{ID: "c1", UID: 120, User: "gdm", Type: "x11", Class: "greeter", Seat: "seat0", State: "active", Active: true},
		{ID: "2", UID: 1000, User: "ldq", Type: "x11", Class: "user", Seat: "seat0", State: "online", Active: false},
		{ID: "3", UID: 0, User: "root", Type: "tty", Class: "user", Seat: "seat0", State: "active", Active: true},
	}
	got, ok := pickBestLinuxDesktopUserSession(sessions)
	if !ok || got.User != "ldq" || got.UID != 1000 {
		t.Fatalf("expected online user session ldq, got ok=%v sess=%+v", ok, got)
	}

	// Active user session outranks online user session.
	sessions = append(sessions, linuxLoginctlSession{
		ID: "4", UID: 1001, User: "bob", Type: "wayland", Class: "user", Seat: "seat0", State: "active", Active: true,
	})
	got, ok = pickBestLinuxDesktopUserSession(sessions)
	if !ok || got.User != "bob" || got.UID != 1001 {
		t.Fatalf("expected active user session bob, got ok=%v sess=%+v", ok, got)
	}

	// Greeter/root only -> no desktop user session.
	onlyGreeter := []linuxLoginctlSession{
		{ID: "c1", UID: 120, User: "gdm", Type: "wayland", Class: "greeter", Seat: "seat0", State: "active", Active: true},
		{ID: "1", UID: 0, User: "root", Type: "x11", Class: "user", Seat: "seat0", State: "active", Active: true},
	}
	if _, ok := pickBestLinuxDesktopUserSession(onlyGreeter); ok {
		t.Fatalf("expected no user session for greeter/root only")
	}
}

func TestLocalFileOwnershipInheritanceWhenRoot(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires root euid to verify non-root ownership inheritance")
	}
	base := t.TempDir()
	userRoot := filepath.Join(base, "user-home")
	if err := os.MkdirAll(userRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	const wantUID, wantGID = 1000, 1000
	if err := os.Chown(userRoot, wantUID, wantGID); err != nil {
		t.Fatalf("chown userRoot: %v", err)
	}

	nested := filepath.Join(userRoot, "a", "b", "c")
	if err := mkdirAllForLocalWrite(nested, 0o755); err != nil {
		t.Fatalf("mkdirAllForLocalWrite: %v", err)
	}
	for _, d := range []string{
		filepath.Join(userRoot, "a"),
		filepath.Join(userRoot, "a", "b"),
		nested,
	} {
		st, err := os.Lstat(d)
		if err != nil {
			t.Fatalf("lstat %s: %v", d, err)
		}
		sys := st.Sys().(*syscall.Stat_t)
		if int(sys.Uid) != wantUID || int(sys.Gid) != wantGID {
			t.Fatalf("dir %s owner=%d:%d, want %d:%d", d, sys.Uid, sys.Gid, wantUID, wantGID)
		}
	}

	filePath := filepath.Join(nested, "received.bin")
	f, err := os.OpenFile(filePath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	chownFileFromParent(f, nested)
	_, _ = f.Write([]byte("payload"))
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	st, err := os.Lstat(filePath)
	if err != nil {
		t.Fatal(err)
	}
	sys := st.Sys().(*syscall.Stat_t)
	if int(sys.Uid) != wantUID || int(sys.Gid) != wantGID {
		t.Fatalf("file owner=%d:%d, want %d:%d", sys.Uid, sys.Gid, wantUID, wantGID)
	}

	// Root-owned parent must stay root:root.
	rootSub := filepath.Join(base, "root-sub", "child")
	if err := mkdirAllForLocalWrite(rootSub, 0o755); err != nil {
		t.Fatalf("mkdirAllForLocalWrite rootSub: %v", err)
	}
	stRoot, err := os.Lstat(rootSub)
	if err != nil {
		t.Fatal(err)
	}
	sysRoot := stRoot.Sys().(*syscall.Stat_t)
	if sysRoot.Uid != 0 || sysRoot.Gid != 0 {
		t.Fatalf("expected root-owned dir to stay 0:0, got %d:%d", sysRoot.Uid, sysRoot.Gid)
	}
}
