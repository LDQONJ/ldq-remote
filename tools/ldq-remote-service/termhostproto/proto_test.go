package termhostproto

import (
	"bytes"
	"testing"
)

func TestFrameAndRingBufferAndOSC(t *testing.T) {
	var buf bytes.Buffer
	req := HelloRequest{Action: "attach", LastSeq: 42, Cols: 120, Rows: 30}
	if err := WriteJSONFrame(&buf, MsgHello, req); err != nil {
		t.Fatalf("write json frame: %v", err)
	}
	var got HelloRequest
	if err := ReadJSONFrame(&buf, MsgHello, &got); err != nil {
		t.Fatalf("read json frame: %v", err)
	}
	if got != req {
		t.Fatalf("mismatch: got=%+v want=%+v", got, req)
	}

	rb := NewRingBuffer(8)
	rb.Write([]byte("1234567890"))
	snap, base, end := rb.SnapshotFrom(5)
	if string(snap) != "67890" || base != 5 || end != 10 {
		t.Fatalf("unexpected snapshot: %q base=%d end=%d", string(snap), base, end)
	}

	var osc OSCTitleScanner
	if title, ok := osc.Feed([]byte("\x1b]0;hello")); ok || title != "" {
		t.Fatalf("unexpected early title: %q %v", title, ok)
	}
	if title, ok := osc.Feed([]byte(" world\x07")); !ok || title != "hello world" {
		t.Fatalf("expected title, got %q %v", title, ok)
	}
}

func TestNormalizeAutoTitle(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{`管理员:C:\Program Files\PowerShell\7\pwsh.exe`, `管理员:PowerShell`},
		{`管理员: C:\Program Files\PowerShell\7\pwsh.exe`, `管理员:PowerShell`},
		{`管理员："C:\Program Files\PowerShell\7\pwsh.exe"`, `管理员:PowerShell`},
		{`C:\Program Files\PowerShell\7\pwsh.exe`, `PowerShell`},
		{`管理员: C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`, `管理员:Windows PowerShell`},
		{`管理员: C:\Windows\System32\cmd.exe`, `管理员:命令提示符`},
		{`管理员: C:\Windows\System32\cmd.exe - ping 1.1.1.1`, `管理员:命令提示符 - ping 1.1.1.1`},
		{`Administrator: C:\Program Files\Git\bin\bash.exe`, `Administrator:bash`},
		{`管理员:PowerShell`, `管理员:PowerShell`},
		{`chuzu@Mac: ~/00.Dev`, `chuzu@Mac: ~/00.Dev`},
		{`C:\Users\foo\notes.txt`, `C:\Users\foo\notes.txt`},
		{`mac`, `mac`},
	}
	for _, tc := range cases {
		if got := NormalizeAutoTitle(tc.in); got != tc.want {
			t.Errorf("NormalizeAutoTitle(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
