//go:build !windows

package main

import "testing"

func TestDarwinElevationQuoting(t *testing.T) {
	path := "/Users/demo user/Desktop/LDQ远程's.app/Contents/MacOS/ldq-remote-service"
	quoted := shellQuotePOSIX(path)
	wantShell := `'/Users/demo user/Desktop/LDQ远程'\''s.app/Contents/MacOS/ldq-remote-service'`
	if quoted != wantShell {
		t.Fatalf("shellQuotePOSIX = %q, want %q", quoted, wantShell)
	}

	as := appleScriptDoubleQuotedLiteral(`say "hi" \ path` + "\n" + `next`)
	wantAS := `"say \"hi\" \\ path\nnext"`
	if as != wantAS {
		t.Fatalf("appleScriptDoubleQuotedLiteral = %q, want %q", as, wantAS)
	}
}
