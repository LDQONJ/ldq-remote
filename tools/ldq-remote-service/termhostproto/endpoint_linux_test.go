//go:build linux

package termhostproto

import (
	"os"
	"strings"
	"testing"
)

func TestLinuxSocketPathsAndTitle(t *testing.T) {
	sysPath := SocketPathForSession(SystemSocketDir, "term-1234567890abcdef")
	if len(sysPath) >= 107 {
		t.Fatalf("system socket path too long (%d): %s", len(sysPath), sysPath)
	}
	usrPath := SocketPathForSession(UserSocketDir(1000), "term-1234567890abcdef")
	if len(usrPath) >= 107 {
		t.Fatalf("user socket path too long (%d): %s", len(usrPath), usrPath)
	}
	if got := FormatDefaultTitleForOS("Bash", false, "linux"); got != "Bash" {
		t.Fatalf("unexpected user title: %q", got)
	}
	if got := FormatDefaultTitleForOS("", true, "linux"); got != "root:Bash" {
		t.Fatalf("unexpected root title: %q", got)
	}
}

func TestParsePasswdUserShellAndPTY(t *testing.T) {
	sample := "root:x:0:0:root:/root:/bin/bash\nldq:x:1000:1000::/home/ldq:/usr/bin/zsh\nsvc:x:999:999::/nonexistent:/usr/sbin/nologin\n"
	if got := ParsePasswdUserShell(sample, "ldq"); got != "/usr/bin/zsh" {
		t.Fatalf("ldq shell = %q, want /usr/bin/zsh", got)
	}
	if got := ParsePasswdUserShell(sample, "svc"); got != "" {
		t.Fatalf("nologin shell should be empty, got %q", got)
	}
	shells := DiscoverLinuxShells("")
	if len(shells) == 0 {
		t.Fatalf("expected at least one shell on Linux")
	}
	m, s, err := OpenLinuxPTY()
	if err != nil {
		t.Fatalf("OpenLinuxPTY failed: %v", err)
	}
	defer m.Close()
	defer s.Close()
	if !strings.HasPrefix(s.Name(), "/dev/pts/") {
		t.Fatalf("unexpected slave name: %q", s.Name())
	}
	if _, err := os.Stat(s.Name()); err != nil {
		t.Fatalf("slave stat failed: %v", err)
	}
}
