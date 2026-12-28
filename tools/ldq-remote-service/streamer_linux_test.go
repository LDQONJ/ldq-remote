//go:build linux

package tunnel

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseAndPickLinuxGraphicalSession(t *testing.T) {
	greeter := parseLoginctlShowSession(`
Id=c18
User=124
Name=gdm
Type=x11
Class=greeter
Seat=seat0
State=active
Active=yes
LockedHint=no
Display=
Leader=10816
`)
	if greeter.ID != "c18" || greeter.UID != 124 || greeter.Type != "x11" || greeter.Class != "greeter" || !greeter.Active {
		t.Fatalf("unexpected parsed greeter: %+v", greeter)
	}

	sshSess := parseLoginctlShowSession(`
Id=3
User=0
Name=root
Type=tty
Class=user
Seat=
State=active
Active=no
`)

	picked, ok := pickPreferredLinuxSession([]linuxLoginctlSession{sshSess, greeter})
	if !ok || picked.ID != "c18" {
		t.Fatalf("expected greeter c18 to be picked, got ok=%v %+v", ok, picked)
	}

	userX11 := parseLoginctlShowSession(`
Id=42
User=1000
Name=ldq
Type=x11
Class=user
Seat=seat0
State=active
Active=yes
LockedHint=yes
Display=:0
Leader=20001
`)
	greeterInactive := greeter
	greeterInactive.Active = false
	greeterInactive.State = "online"

	picked, ok = pickPreferredLinuxSession([]linuxLoginctlSession{greeterInactive, userX11, sshSess})
	if !ok || picked.ID != "42" {
		t.Fatalf("expected active user session 42 to be picked, got ok=%v %+v", ok, picked)
	}

	sidGreeter := computeLinuxConsoleSessionID(greeter, ":0", "")
	sidUserUnlocked := computeLinuxConsoleSessionID(userX11, ":0", "")
	userX11Locked := userX11
	userX11Locked.LockedHint = false
	sidUserLocked := computeLinuxConsoleSessionID(userX11Locked, ":0", "")
	if sidGreeter == 0 || sidUserUnlocked == 0 {
		t.Fatalf("session IDs must be non-zero")
	}
	if sidGreeter == sidUserUnlocked {
		t.Fatalf("greeter and user session IDs must differ")
	}
	if sidUserUnlocked != sidUserLocked {
		t.Fatalf("locking X11 session must not change session ID")
	}
}

func TestParseProcEnvironBytes(t *testing.T) {
	raw := []byte("DISPLAY=:0\x00XAUTHORITY=/run/user/124/gdm/Xauthority\x00\x00BADENTRY\x00DBUS_SESSION_BUS_ADDRESS=unix:path=/tmp/dbus-1,guid=abc\x00")
	env := parseProcEnvironBytes(raw)
	if env["DISPLAY"] != ":0" {
		t.Fatalf("DISPLAY=%q", env["DISPLAY"])
	}
	if env["XAUTHORITY"] != "/run/user/124/gdm/Xauthority" {
		t.Fatalf("XAUTHORITY=%q", env["XAUTHORITY"])
	}
	if env["DBUS_SESSION_BUS_ADDRESS"] != "unix:path=/tmp/dbus-1,guid=abc" {
		t.Fatalf("DBUS=%q", env["DBUS_SESSION_BUS_ADDRESS"])
	}
}

func TestFindOwnedX11DisplayInDir(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "X0"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "X2"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	myUID := uint32(os.Getuid())
	otherUID := myUID + 1001

	if got := findOwnedX11DisplayInDir(dir, myUID, false); got != ":0" {
		t.Fatalf("owned display = %q, want :0", got)
	}
	if got := findOwnedX11DisplayInDir(dir, otherUID, false); got != "" {
		t.Fatalf("non-greeter foreign X0 must not be picked, got %q", got)
	}
	if got := findOwnedX11DisplayInDir(dir, otherUID, true); got != ":0" {
		t.Fatalf("greeter fallback = %q, want :0", got)
	}
}

func TestExtractXorgAuthFromCmdline(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
		disp string
	}{
		{
			name: "gdm_xorg_display_0",
			args: []string{"/usr/lib/xorg/Xorg", "vt1", "-displayfd", "3", "-auth", "/run/user/120/gdm/Xauthority", ":0"},
			disp: ":0",
			want: "/run/user/120/gdm/Xauthority",
		},
		{
			name: "sddm_root_xauth_default_display_0",
			args: []string{"/usr/bin/X", "-nolisten", "tcp", "-auth", "/var/run/sddm/{abc-123}", "vt1"},
			disp: ":0",
			want: "/var/run/sddm/{abc-123}",
		},
		{
			name: "lightdm_root_xauth_display_0_with_screen",
			args: []string{"/usr/lib/xorg/Xorg", ":0", "-seat", "seat0", "-auth", "/var/run/lightdm/root/:0", "-nolisten", "tcp"},
			disp: ":0.0",
			want: "/var/run/lightdm/root/:0",
		},
		{
			name: "mismatched_display_ignored",
			args: []string{"/usr/lib/xorg/Xorg", ":1", "-auth", "/run/user/1000/gdm/Xauthority"},
			disp: ":0",
			want: "",
		},
		{
			name: "non_xorg_process_ignored",
			args: []string{"/usr/bin/python3", ":0", "-auth", "/tmp/fake"},
			disp: ":0",
			want: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := extractXorgAuthFromCmdline(tc.args, tc.disp); got != tc.want {
				t.Fatalf("extractXorgAuthFromCmdline(%v, %q) = %q, want %q", tc.args, tc.disp, got, tc.want)
			}
		})
	}
}
