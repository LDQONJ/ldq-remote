package main

import (
	"reflect"
	"testing"

	tunnel "com.ldq/ldq-tunnel"
)

func TestReorderFlagsBeforePositionals(t *testing.T) {
	in := []string{"HUAWEI", "-L", "8080:80", "-name=web", "-start", "-R", "9000:3000"}
	got := reorderFlagsBeforePositionals(in, map[string]bool{
		"L":    true,
		"R":    true,
		"name": true,
	})
	want := []string{"-L", "8080:80", "-name=web", "-start", "-R", "9000:3000", "HUAWEI"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("reorder mismatch:\ngot:  %#v\nwant: %#v", got, want)
	}
}

func TestTermEscapeFilter(t *testing.T) {
	f := &termEscapeFilter{enabled: true}

	// Normal data passes through untouched.
	out, act := f.Process([]byte("ls -la\n"))
	if string(out) != "ls -la\n" || act != termEscapeNone {
		t.Fatalf("normal pass failed: out=%q act=%v", out, act)
	}

	// Ctrl+] split across two reads followed by 'd' triggers detach.
	out, act = f.Process([]byte{'a', 0x1d})
	if string(out) != "a" || act != termEscapeNone {
		t.Fatalf("pending escape failed: out=%q act=%v", out, act)
	}
	out, act = f.Process([]byte{'d'})
	if len(out) != 0 || act != termEscapeDetach {
		t.Fatalf("detach failed: out=%q act=%v", out, act)
	}

	// Ctrl+] followed by 'k' triggers kill.
	out, act = f.Process([]byte{0x1d, 'k'})
	if len(out) != 0 || act != termEscapeKill {
		t.Fatalf("kill failed: out=%q act=%v", out, act)
	}

	// Double Ctrl+] emits literal 0x1d.
	out, act = f.Process([]byte{0x1d, 0x1d})
	if !reflect.DeepEqual(out, []byte{0x1d}) || act != termEscapeNone {
		t.Fatalf("literal 0x1d failed: out=%#v act=%v", out, act)
	}

	// Ctrl+] followed by unrelated byte forwards both bytes.
	out, act = f.Process([]byte{0x1d, 'x'})
	if !reflect.DeepEqual(out, []byte{0x1d, 'x'}) || act != termEscapeNone {
		t.Fatalf("passthrough failed: out=%#v act=%v", out, act)
	}
}

func TestResolveRemoteTerminalSessionID(t *testing.T) {
	sessions := []tunnel.TerminalSessionInfo{
		{SessionID: "term-aaaa1111", Title: "Bash"},
		{SessionID: "term-bbbb2222", Title: "PowerShell 7"},
	}
	if got, err := resolveRemoteTerminalSessionID(sessions, "1"); err != nil || got != "term-aaaa1111" {
		t.Fatalf("1-based index match failed: got=%q err=%v", got, err)
	}
	if got, err := resolveRemoteTerminalSessionID(sessions, "2"); err != nil || got != "term-bbbb2222" {
		t.Fatalf("1-based index 2 match failed: got=%q err=%v", got, err)
	}
	if got, err := resolveRemoteTerminalSessionID(sessions, "Power"); err != nil || got != "term-bbbb2222" {
		t.Fatalf("title prefix match failed: got=%q err=%v", got, err)
	}
	if got, err := resolveRemoteTerminalSessionID(sessions, "term-aaaa"); err != nil || got != "term-aaaa1111" {
		t.Fatalf("prefix match failed: got=%q err=%v", got, err)
	}
	if _, err := resolveRemoteTerminalSessionID(sessions, "term-"); err == nil {
		t.Fatalf("expected ambiguous prefix to fail")
	}
	if _, err := resolveRemoteTerminalSessionID(sessions, "nope"); err == nil {
		t.Fatalf("expected unmatched id to fail")
	}
}

func TestNormalizeLegacyDefaultCursorSeq(t *testing.T) {
	in := []byte("hello\x1b[?7h\x1b[1 q\x1b[?25h")
	got := normalizeLegacyDefaultCursorSeq(in)
	want := "hello\x1b[?7h\x1b[0 q\x1b[?25h"
	if string(got) != want {
		t.Fatalf("got %q want %q", string(got), want)
	}
	// Standalone vim block cursor must remain untouched.
	vimIn := []byte("\x1b[2 q")
	if string(normalizeLegacyDefaultCursorSeq(vimIn)) != string(vimIn) {
		t.Fatalf("unexpectedly modified standalone DECSCUSR")
	}
}

func TestResolveTermCLITarget(t *testing.T) {
	cases := []struct {
		name       string
		sub        string
		pos        []string
		flagAttach string
		flagKill   string
		want       parsedTermTarget
	}{
		{
			name: "open bare defaults to local",
			sub:  "open",
			want: parsedTermTarget{IsLocal: true},
		},
		{
			name: "open local alias",
			sub:  "open",
			pos:  []string{"local"},
			want: parsedTermTarget{IsLocal: true},
		},
		{
			name: "open remote peer",
			sub:  "open",
			pos:  []string{"HUAWEI"},
			want: parsedTermTarget{IsLocal: false, PeerSel: "HUAWEI"},
		},
		{
			name: "list bare defaults to local",
			sub:  "list",
			want: parsedTermTarget{IsLocal: true},
		},
		{
			name: "list remote peer",
			sub:  "list",
			pos:  []string{"HUAWEI"},
			want: parsedTermTarget{IsLocal: false, PeerSel: "HUAWEI"},
		},
		{
			name: "attach single arg targets local session",
			sub:  "attach",
			pos:  []string{"term-abc"},
			want: parsedTermTarget{IsLocal: true, AttachID: "term-abc"},
		},
		{
			name: "attach explicit local session",
			sub:  "attach",
			pos:  []string{"local", "term-abc"},
			want: parsedTermTarget{IsLocal: true, AttachID: "term-abc"},
		},
		{
			name: "attach remote peer session",
			sub:  "attach",
			pos:  []string{"HUAWEI", "term-abc"},
			want: parsedTermTarget{IsLocal: false, PeerSel: "HUAWEI", AttachID: "term-abc"},
		},
		{
			name: "kill single arg targets local session",
			sub:  "kill",
			pos:  []string{"term-xyz"},
			want: parsedTermTarget{IsLocal: true, KillID: "term-xyz"},
		},
		{
			name: "kill remote peer session",
			sub:  "kill",
			pos:  []string{"HUAWEI", "term-xyz"},
			want: parsedTermTarget{IsLocal: false, PeerSel: "HUAWEI", KillID: "term-xyz"},
		},
		{
			name: "attach missing id produces usage error",
			sub:  "attach",
			want: parsedTermTarget{UsageErr: "用法: term attach [peer] <session-id>"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := resolveTermCLITarget(tc.sub, tc.pos, tc.flagAttach, tc.flagKill)
			if got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestQuoteShellArg(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"HUAWEI", "HUAWEI"},
		{"ldq-sg-2", "ldq-sg-2"},
		{"HUAWEI Tab S9 Plus", `"HUAWEI Tab S9 Plus"`},
		{"MacBook Pro (M4)", `"MacBook Pro (M4)"`},
		{`A"B$C`, `"A\"B\$C"`},
		{"我的电脑 1", `"我的电脑 1"`},
	}
	for _, tc := range cases {
		if got := quoteShellArg(tc.in); got != tc.want {
			t.Fatalf("quoteShellArg(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
