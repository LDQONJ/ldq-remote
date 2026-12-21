//go:build darwin

package termhostproto

import "testing"

func TestDarwinSocketNameAndPathLength(t *testing.T) {
	id := "term-0123456789abcdef01234567"
	name := SocketNameForSession(id)
	got, ok := SessionIDFromSocketName(name)
	if !ok || got != id {
		t.Fatalf("unexpected parsed id: %q %v", got, ok)
	}
	if _, ok := SessionIDFromSocketName("other.sock"); ok {
		t.Fatalf("should reject unrelated socket name")
	}
	sysPath := SocketPathForSession(SystemSocketDir, id)
	if len(sysPath) >= 103 {
		t.Fatalf("system socket path too long (%d): %s", len(sysPath), sysPath)
	}
	usrPath := SocketPathForSession(UserSocketDir(501), id)
	if len(usrPath) >= 103 {
		t.Fatalf("user socket path too long (%d): %s", len(usrPath), usrPath)
	}
}

func TestDarwinDefaultTitleAndShellArgs(t *testing.T) {
	if got := FormatDefaultTitleForOS("Zsh", false, "darwin"); got != "Zsh" {
		t.Fatalf("unexpected user title: %q", got)
	}
	if got := FormatDefaultTitleForOS("Zsh", true, "darwin"); got != "root:Zsh" {
		t.Fatalf("unexpected root title: %q", got)
	}
	if args := ShellArgsForDarwin("zsh"); len(args) != 1 || args[0] != "-l" {
		t.Fatalf("expected login flag for zsh, got %v", args)
	}
	if args := ShellArgsForDarwin("pwsh"); len(args) != 1 || args[0] != "-NoLogo" {
		t.Fatalf("expected -NoLogo for pwsh, got %v", args)
	}
}

func TestClampDarwinGroups(t *testing.T) {
	raw := []uint32{20, 12, 61, 79, 80, 81, 399, 33, 98, 100, 204, 250, 395, 398, 400, 702, 701, 20}
	got := ClampDarwinGroups(20, raw, 16)
	if len(got) != 16 {
		t.Fatalf("expected 16 groups, got %d (%v)", len(got), got)
	}
	if got[0] != 20 || got[1] != 80 {
		t.Fatalf("expected primary gid 20 and admin gid 80 prioritized, got %v", got)
	}
	seen := make(map[uint32]bool)
	for _, g := range got {
		if seen[g] {
			t.Fatalf("duplicate gid %d in %v", g, got)
		}
		seen[g] = true
	}
}
