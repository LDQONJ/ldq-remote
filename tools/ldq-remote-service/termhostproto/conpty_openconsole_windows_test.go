//go:build windows

package termhostproto

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestOpenConsoleVersionParsingAndSelection(t *testing.T) {
	v122, ok := parseOpenConsoleVersion("1.22.10731.0")
	if !ok || isModernOpenConsoleVersion(v122) {
		t.Fatalf("expected 1.22 to be parsed and rejected as pre-1.23, got ok=%v v=%v", ok, v122)
	}
	v123, ok := parseOpenConsoleVersion("1.23.20211.0")
	if !ok || !isModernOpenConsoleVersion(v123) {
		t.Fatalf("expected 1.23.20211.0 to be accepted, got ok=%v v=%v", ok, v123)
	}
	v124, ok := parseOpenConsoleVersion("1.24.11321.0")
	if !ok || !isModernOpenConsoleVersion(v124) {
		t.Fatalf("expected 1.24.11321.0 to be accepted, got ok=%v v=%v", ok, v124)
	}
	if compareOpenConsoleVersion(v124, v123) <= 0 {
		t.Fatalf("expected 1.24 > 1.23")
	}

	if _, ok := parseWTPackageCandidate("Microsoft.WindowsTerminal_3001.24.11321.0_neutral_~_8wekyb3d8bbwe", `C:\foo`, "amd64"); ok {
		t.Fatalf("neutral resource package must be rejected")
	}
	if _, ok := parseWTPackageCandidate("Microsoft.WindowsTerminal_1.24.11321.0_arm64__8wekyb3d8bbwe", `C:\foo`, "amd64"); ok {
		t.Fatalf("arm64 package must be rejected on amd64")
	}
	if _, ok := parseWTPackageCandidate("Microsoft.WindowsTerminal_1.22.10731.0_x64__8wekyb3d8bbwe", `C:\foo`, "amd64"); ok {
		t.Fatalf("pre-1.23 package must be rejected")
	}
	cand, ok := parseWTPackageCandidate("Microsoft.WindowsTerminal_1.23.20211.0_x64__8wekyb3d8bbwe", `C:\wt`, "amd64")
	if !ok || cand.ver != v123 {
		t.Fatalf("expected valid 1.23 x64 package, got ok=%v cand=%+v", ok, cand)
	}
}

func TestVerifyOpenConsolePEArchAndStagingTamperCheck(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	if !verifyOpenConsolePEArch(exe, runtime.GOARCH) {
		t.Fatalf("expected current test binary %s to match %s", exe, runtime.GOARCH)
	}
	otherArch := "arm64"
	if runtime.GOARCH == "arm64" {
		otherArch = "amd64"
	}
	if verifyOpenConsolePEArch(exe, otherArch) {
		t.Fatalf("expected current binary to NOT match %s", otherArch)
	}

	// Verify staging copies, reuses verified cache, and rejects tampered cache files.
	tmpRoot := t.TempDir()
	t.Setenv("LOCALAPPDATA", tmpRoot)
	t.Setenv("ProgramData", filepath.Join(tmpRoot, "pd"))

	staged := stageOpenConsoleFromWindowsApps(exe, "Microsoft.WindowsTerminal_1.24.99999.0_x64__8wekyb3d8bbwe")
	if staged == "" {
		t.Fatalf("expected staging of test PE binary to succeed")
	}
	// Warm reuse should return the exact same path.
	staged2 := stageOpenConsoleFromWindowsApps(exe, "Microsoft.WindowsTerminal_1.24.99999.0_x64__8wekyb3d8bbwe")
	if staged2 != staged {
		t.Fatalf("expected warm cache reuse %s, got %s", staged, staged2)
	}
	// Tamper with the cached binary while preserving file size; staging must NOT reuse it blindly.
	raw, err := os.ReadFile(staged)
	if err != nil {
		t.Fatalf("read staged: %v", err)
	}
	raw[len(raw)-1] ^= 0xFF
	if err := os.WriteFile(staged, raw, 0o755); err != nil {
		t.Fatalf("tamper staged: %v", err)
	}
	staged3 := stageOpenConsoleFromWindowsApps(exe, "Microsoft.WindowsTerminal_1.24.99999.0_x64__8wekyb3d8bbwe")
	if staged3 == "" {
		t.Fatalf("expected re-stage after tamper")
	}
	wantSz, wantSHA, _ := ComputeFileSHA256AndSize(exe)
	if !matchesVerifiedBinary(staged3, wantSz, wantSHA) {
		t.Fatalf("expected re-staged binary %s to match original SHA-256", staged3)
	}
}

// TestOpenConsoleHelperChild is invoked as a subprocess inside TestOpenConsoleBracketedPasteAndResize.
func TestOpenConsoleHelperChild(t *testing.T) {
	if os.Getenv("LDQ_OPENCONSOLE_HELPER_CHILD") != "1" {
		return
	}
	conIn, err := os.OpenFile("CONIN$", os.O_RDWR, 0)
	if err != nil {
		os.Exit(2)
	}
	conOut, err := os.OpenFile("CONOUT$", os.O_RDWR, 0)
	if err != nil {
		os.Exit(3)
	}
	hIn := windows.Handle(conIn.Fd())
	hOut := windows.Handle(conOut.Fd())

	var mIn, mOut uint32
	_ = windows.GetConsoleMode(hIn, &mIn)
	_ = windows.GetConsoleMode(hOut, &mOut)
	// Enable ENABLE_VIRTUAL_TERMINAL_INPUT (0x0200), disable line/echo/processed input.
	_ = windows.SetConsoleMode(hIn, (mIn&^0x0007)|0x0200)
	_ = windows.SetConsoleMode(hOut, mOut|0x0004)

	// Enable BOTH win32-input-mode (?9001h) and bracketed paste (?2004h), matching modern TUIs.
	_, _ = conOut.WriteString("\x1b[?9001h\x1b[?2004hREADY_OC_TEST\r\n")

	buf := make([]byte, 8192)
	for {
		var n uint32
		if err := windows.ReadFile(hIn, buf, &n, nil); err != nil || n == 0 {
			os.Exit(0)
		}
		chunk := buf[:n]
		if bytes.Contains(chunk, []byte("SIZE?")) {
			var info windows.ConsoleScreenBufferInfo
			if err := windows.GetConsoleScreenBufferInfo(hOut, &info); err == nil {
				w := info.Window.Right - info.Window.Left + 1
				h := info.Window.Bottom - info.Window.Top + 1
				_, _ = fmt.Fprintf(conOut, "WINSIZE=%dx%d\r\n", w, h)
			}
			continue
		}
		if bytes.Contains(chunk, []byte{3}) || bytes.Contains(chunk, []byte(";3;1;")) {
			_, _ = conOut.WriteString("GOT_CTRL_C\r\n")
			os.Exit(0)
		}
		escaped := strings.ReplaceAll(string(chunk), "\x1b", "<ESC>")
		_, _ = fmt.Fprintf(conOut, "RECV:%s\r\n", escaped)
	}
}

func TestOpenConsoleBracketedPasteAndResize(t *testing.T) {
	ocPath := ResolveOpenConsolePath()
	if ocPath == "" {
		t.Skip("Windows Terminal >= 1.23 OpenConsole.exe not installed on this machine")
	}
	t.Logf("Resolved OpenConsole.exe: %s", ocPath)

	var inR, inW, outR, outW windows.Handle
	if err := windows.CreatePipe(&inR, &inW, nil, 0); err != nil {
		t.Fatalf("CreatePipe in: %v", err)
	}
	defer windows.CloseHandle(inW)
	if err := windows.CreatePipe(&outR, &outW, nil, 0); err != nil {
		_ = windows.CloseHandle(inR)
		t.Fatalf("CreatePipe out: %v", err)
	}
	defer windows.CloseHandle(outR)

	startTime := time.Now()
	hpc, err := CreatePseudoConsole(100, 30, inR, outW)
	_ = windows.CloseHandle(inR)
	_ = windows.CloseHandle(outW)
	if err != nil {
		t.Fatalf("CreatePseudoConsole: %v", err)
	}
	if hpc.Backend() != "openconsole" {
		hpc.Close()
		t.Fatalf("expected backend=openconsole, got %q", hpc.Backend())
	}

	attrList, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		hpc.Close()
		t.Fatalf("NewProcThreadAttributeList: %v", err)
	}
	defer attrList.Delete()

	hpcHandle := hpc.Handle()
	r1, _, callErr := procConUpdateProcThreadAttr.Call(
		uintptr(unsafe.Pointer(attrList.List())),
		0,
		windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE,
		hpcHandle,
		unsafe.Sizeof(hpcHandle),
		0,
		0,
	)
	if r1 == 0 {
		hpc.Close()
		t.Fatalf("UpdateProcThreadAttribute: %v", callErr)
	}

	exe, err := os.Executable()
	if err != nil {
		hpc.Close()
		t.Fatalf("os.Executable: %v", err)
	}
	cmdLine := fmt.Sprintf(`"%s" -test.run=^TestOpenConsoleHelperChild$`, exe)
	cmdPtr, _ := windows.UTF16PtrFromString(cmdLine)
	envEntries := append(os.Environ(), "LDQ_OPENCONSOLE_HELPER_CHILD=1")
	var envUTF16 []uint16
	for _, kv := range envEntries {
		if u, uErr := windows.UTF16FromString(kv); uErr == nil {
			envUTF16 = append(envUTF16, u...)
		}
	}
	envUTF16 = append(envUTF16, 0)

	var si windows.StartupInfoEx
	si.StartupInfo.Cb = uint32(unsafe.Sizeof(si))
	si.StartupInfo.Flags = windows.STARTF_USESTDHANDLES
	si.ProcThreadAttributeList = attrList.List()

	var pi windows.ProcessInformation
	flags := uint32(windows.EXTENDED_STARTUPINFO_PRESENT | windows.CREATE_UNICODE_ENVIRONMENT)
	if err := windows.CreateProcess(nil, cmdPtr, nil, nil, false, flags, &envUTF16[0], nil, &si.StartupInfo, &pi); err != nil {
		hpc.Close()
		t.Fatalf("CreateProcess child: %v", err)
	}
	_ = windows.CloseHandle(pi.Thread)
	defer windows.CloseHandle(pi.Process)

	writePTY := func(s string) {
		var w uint32
		_ = windows.WriteFile(inW, []byte(s), &w, nil)
	}

	var (
		outMu      sync.Mutex
		outBuf     bytes.Buffer
		da1Sent    bool
		readyOnce  sync.Once
		readyCh    = make(chan struct{})
		readerDone = make(chan struct{})
	)
	go func() {
		defer close(readerDone)
		buf := make([]byte, 4096)
		for {
			var n uint32
			err := windows.ReadFile(outR, buf, &n, nil)
			if err != nil || n == 0 {
				return
			}
			chunk := buf[:n]
			outMu.Lock()
			outBuf.Write(chunk)
			all := outBuf.Bytes()
			if !da1Sent && bytes.Contains(all, []byte("\x1b[c")) {
				da1Sent = true
				go writePTY("\x1b[?62;1;6;22c")
			}
			if bytes.Contains(all, []byte("READY_OC_TEST")) {
				readyOnce.Do(func() { close(readyCh) })
			}
			outMu.Unlock()
		}
	}()

	select {
	case <-readyCh:
	case <-time.After(5 * time.Second):
		hpc.Close()
		t.Fatalf("timeout waiting for child READY_OC_TEST")
	}
	if elapsed := time.Since(startTime); elapsed > 2*time.Second {
		t.Fatalf("expected instant DA1 startup (<2s), took %v", elapsed)
	}

	// 1. Send atomic bracketed paste of a Windows image path while child has BOTH ?9001h & ?2004h.
	pastePath := `C:\Users\ldq\AppData\Local\Temp\ldq-paste\img-20270102-071830-9fb7ee560cd1.jpg`
	writePTY("\x1b[200~" + pastePath + "\x1b[201~")

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		outMu.Lock()
		got := outBuf.String()
		outMu.Unlock()
		if strings.Contains(got, pastePath+"<ESC>[201~") {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	outMu.Lock()
	gotAfterPaste := outBuf.String()
	outMu.Unlock()
	if !strings.Contains(gotAfterPaste, "<ESC>[200~") || !strings.Contains(gotAfterPaste, pastePath+"<ESC>[201~") {
		hpc.Close()
		t.Fatalf("expected clean bracketed paste passthrough under ?9001h+?2004h, got: %q", gotAfterPaste)
	}
	if strings.Contains(gotAfterPaste, ";16;1_") || strings.Contains(gotAfterPaste, "<ESC>[0;0;27;1;0;1_") {
		hpc.Close()
		t.Fatalf("unexpected win32-input-mode double-encoding inside bracketed paste: %q", gotAfterPaste)
	}

	// 2. Verify Resize via PTY_SIGNAL_RESIZE_WINDOW reaches the child console buffer.
	if err := hpc.Resize(132, 42); err != nil {
		hpc.Close()
		t.Fatalf("Resize(132, 42): %v", err)
	}
	time.Sleep(80 * time.Millisecond)
	writePTY("SIZE?")

	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		outMu.Lock()
		got := outBuf.String()
		outMu.Unlock()
		if strings.Contains(got, "WINSIZE=132x42") {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	outMu.Lock()
	gotAfterResize := outBuf.String()
	outMu.Unlock()
	if !strings.Contains(gotAfterResize, "WINSIZE=132x42") {
		hpc.Close()
		t.Fatalf("expected child to observe WINSIZE=132x42 after Resize, got: %q", gotAfterResize)
	}

	// 3. Verify Ctrl+C exits child and hpc.Close() shuts down OpenConsole.exe cleanly (zero leak).
	ocProc := hpc.hConProc
	var ocDup windows.Handle
	_ = windows.DuplicateHandle(windows.CurrentProcess(), ocProc, windows.CurrentProcess(), &ocDup, windows.SYNCHRONIZE, false, 0)
	if ocDup != 0 {
		defer windows.CloseHandle(ocDup)
	}

	writePTY("\x03")
	_, _ = windows.WaitForSingleObject(pi.Process, 3000)
	hpc.Close()
	if ocDup != 0 {
		waitRes, _ := windows.WaitForSingleObject(ocDup, 3000)
		if waitRes != windows.WAIT_OBJECT_0 {
			t.Fatalf("OpenConsole.exe did not exit cleanly after hpc.Close() (waitRes=%d)", waitRes)
		}
	}
	select {
	case <-readerDone:
	case <-time.After(2 * time.Second):
		t.Fatalf("output reader did not observe EOF after hpc.Close()")
	}
}
