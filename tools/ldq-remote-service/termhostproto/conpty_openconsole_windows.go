//go:build windows

package termhostproto

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	ptySignalResizeWindow uint16 = 8

	winFileSyncNonAlert       uint32 = 0x00000020
	winObjInherit             uint32 = 0x00000002
	winObjCaseInsensitive     uint32 = 0x00000040
	winSystemConsoleInfoClass        = 132
	winHeapZeroMemory         uint32 = 0x00000008

	peMachineAMD64 uint16 = 0x8664
	peMachineARM64 uint16 = 0xAA64
	peMachine386   uint16 = 0x014C
)

var (
	modConNtdll                 = windows.NewLazySystemDLL("ntdll.dll")
	procConNtOpenFile           = modConNtdll.NewProc("NtOpenFile")
	procConNtSetSystemInfo      = modConNtdll.NewProc("NtSetSystemInformation")
	procConRtlMoveMemory        = modConNtdll.NewProc("RtlMoveMemory")
	modConKernel32              = windows.NewLazySystemDLL("kernel32.dll")
	procConUpdateProcThreadAttr = modConKernel32.NewProc("UpdateProcThreadAttribute")
	procConGetProcessHeap       = modConKernel32.NewProc("GetProcessHeap")
	procConHeapAlloc            = modConKernel32.NewProc("HeapAlloc")
	procConHeapFree             = modConKernel32.NewProc("HeapFree")
	procGetPackagesByFamily     = modConKernel32.NewProc("GetPackagesByPackageFamily")
	procGetPackagePathByFull    = modConKernel32.NewProc("GetPackagePathByFullName")

	openConsoleResolveMu sync.Mutex
)

// pseudoConsoleABI matches Microsoft's shared OS ABI struct _PseudoConsole
// defined in microsoft/terminal src/winconpty/winconpty.h.
type pseudoConsoleABI struct {
	hSignal        windows.Handle
	hPtyReference  windows.Handle
	hConPtyProcess windows.Handle
}

type ntUnicodeString struct {
	Length        uint16
	MaximumLength uint16
	Buffer        *uint16
}

type ntObjectAttributes struct {
	Length                   uint32
	RootDirectory            windows.Handle
	ObjectName               *ntUnicodeString
	Attributes               uint32
	SecurityDescriptor       uintptr
	SecurityQualityOfService uintptr
}

type ntIOStatusBlock struct {
	Status      uintptr
	Information uintptr
}

// PseudoConsole wraps either a modern OpenConsole.exe ConPTY (via ConDrv,
// matching Windows Terminal's winconpty implementation) or the Windows inbox
// CreatePseudoConsole (conhost.exe) fallback.
type PseudoConsole struct {
	mu           sync.Mutex
	inboxHPC     windows.Handle
	customABIPtr uintptr // HeapAlloc'd *pseudoConsoleABI for PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE
	hSignal      windows.Handle
	hPtyRef      windows.Handle
	hConProc     windows.Handle
	backend      string // "openconsole" | "conhost"
	hostPath     string
	closed       bool
}

// Handle returns the opaque HPCON value suitable for UpdateProcThreadAttribute
// with PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE.
func (p *PseudoConsole) Handle() uintptr {
	if p == nil {
		return 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return 0
	}
	if p.customABIPtr != 0 {
		return p.customABIPtr
	}
	return uintptr(p.inboxHPC)
}

// Backend reports which ConPTY host is backing this pseudo console ("openconsole" or "conhost").
func (p *PseudoConsole) Backend() string {
	if p == nil {
		return ""
	}
	return p.backend
}

// HostPath reports the OpenConsole.exe path when Backend() == "openconsole".
func (p *PseudoConsole) HostPath() string {
	if p == nil {
		return ""
	}
	return p.hostPath
}

// Resize updates the ConPTY dimensions.
func (p *PseudoConsole) Resize(cols, rows uint16) error {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	inbox := p.inboxHPC
	sig := p.hSignal
	p.mu.Unlock()

	if sig != 0 {
		var pkt [6]byte
		binary.LittleEndian.PutUint16(pkt[0:2], ptySignalResizeWindow)
		binary.LittleEndian.PutUint16(pkt[2:4], cols)
		binary.LittleEndian.PutUint16(pkt[4:6], rows)
		var written uint32
		return windows.WriteFile(sig, pkt[:], &written, nil)
	}
	if inbox != 0 {
		return windows.ResizePseudoConsole(inbox, windows.Coord{X: int16(cols), Y: int16(rows)})
	}
	return nil
}

// Close releases the PseudoConsole handles and shuts down the backing host process.
func (p *PseudoConsole) Close() {
	if p == nil {
		return
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	inbox := p.inboxHPC
	p.inboxHPC = 0
	abiPtr := p.customABIPtr
	p.customABIPtr = 0
	sig := p.hSignal
	p.hSignal = 0
	ref := p.hPtyRef
	p.hPtyRef = 0
	proc := p.hConProc
	p.hConProc = 0
	p.mu.Unlock()

	if inbox != 0 {
		windows.ClosePseudoConsole(inbox)
		return
	}
	if sig != 0 {
		_ = windows.CloseHandle(sig)
	}
	if ref != 0 {
		_ = windows.CloseHandle(ref)
	}
	if proc != 0 {
		_ = windows.CloseHandle(proc)
	}
	if abiPtr != 0 {
		heap, _, _ := procConGetProcessHeap.Call()
		if heap != 0 {
			_, _, _ = procConHeapFree.Call(heap, 0, abiPtr)
		}
	}
}

// CreatePseudoConsole creates a Windows PseudoConsole, preferring a modern
// OpenConsole.exe (>= 1.23, which fixes inbox conhost.exe's #17833/#19083
// bracketed-paste double-encoding bugs under win32-input-mode) and falling back
// seamlessly to kernel32!CreatePseudoConsole (inbox conhost.exe).
func CreatePseudoConsole(cols, rows uint16, inRead, outWrite windows.Handle) (*PseudoConsole, error) {
	if ocPath := ResolveOpenConsolePath(); ocPath != "" {
		if pc, err := createOpenConsolePTY(ocPath, int16(cols), int16(rows), inRead, outWrite); err == nil {
			return pc, nil
		}
	}
	var hpc windows.Handle
	coord := windows.Coord{X: int16(cols), Y: int16(rows)}
	if err := windows.CreatePseudoConsole(coord, inRead, outWrite, 0, &hpc); err != nil {
		return nil, err
	}
	return &PseudoConsole{
		inboxHPC: hpc,
		backend:  "conhost",
	}, nil
}

// CreateInboxPseudoConsole creates a PseudoConsole strictly via inbox kernel32!CreatePseudoConsole.
func CreateInboxPseudoConsole(cols, rows uint16, inRead, outWrite windows.Handle) (*PseudoConsole, error) {
	var hpc windows.Handle
	coord := windows.Coord{X: int16(cols), Y: int16(rows)}
	if err := windows.CreatePseudoConsole(coord, inRead, outWrite, 0, &hpc); err != nil {
		return nil, err
	}
	return &PseudoConsole{
		inboxHPC: hpc,
		backend:  "conhost",
	}, nil
}

// CreateOpenConsolePseudoConsole creates a PseudoConsole explicitly backed by the given OpenConsole.exe path.
func CreateOpenConsolePseudoConsole(openConsolePath string, cols, rows uint16, inRead, outWrite windows.Handle) (*PseudoConsole, error) {
	return createOpenConsolePTY(openConsolePath, int16(cols), int16(rows), inRead, outWrite)
}

func ntOpenConDrv(name string, desiredAccess uint32, parent windows.Handle, inheritable bool, openOptions uint32) (windows.Handle, error) {
	u16, err := windows.UTF16FromString(name)
	if err != nil {
		return 0, err
	}
	byteLen := uint16((len(u16) - 1) * 2)
	us := ntUnicodeString{
		Length:        byteLen,
		MaximumLength: byteLen + 2,
		Buffer:        &u16[0],
	}
	flags := winObjCaseInsensitive
	if inheritable {
		flags |= winObjInherit
	}
	oa := ntObjectAttributes{
		Length:        uint32(unsafe.Sizeof(ntObjectAttributes{})),
		RootDirectory: parent,
		ObjectName:    &us,
		Attributes:    flags,
	}
	var iosb ntIOStatusBlock
	var h windows.Handle
	const shareAll = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
	r1, _, _ := procConNtOpenFile.Call(
		uintptr(unsafe.Pointer(&h)),
		uintptr(desiredAccess),
		uintptr(unsafe.Pointer(&oa)),
		uintptr(unsafe.Pointer(&iosb)),
		uintptr(shareAll),
		uintptr(openOptions),
	)
	if r1 != 0 {
		return 0, fmt.Errorf("NtOpenFile(%s): NTSTATUS 0x%08x", name, uint32(r1))
	}
	return h, nil
}

func ensureConDrvLoaded() {
	if procConNtSetSystemInfo.Find() != nil {
		return
	}
	var info uint32 = 1 // SYSTEM_CONSOLE_INFORMATION{DriverLoaded: 1}
	_, _, _ = procConNtSetSystemInfo.Call(
		uintptr(winSystemConsoleInfoClass),
		uintptr(unsafe.Pointer(&info)),
		unsafe.Sizeof(info),
	)
}

func createOpenConsolePTY(openConsolePath string, cols, rows int16, inRead, outWrite windows.Handle) (*PseudoConsole, error) {
	if cols <= 0 || rows <= 0 {
		return nil, errors.New("invalid ConPTY dimensions")
	}
	if strings.TrimSpace(openConsolePath) == "" {
		return nil, errors.New("empty OpenConsole path")
	}
	if !verifyOpenConsolePEArch(openConsolePath, runtime.GOARCH) {
		return nil, fmt.Errorf("incompatible PE arch for %s", openConsolePath)
	}

	serverH, err := ntOpenConDrv(`\Device\ConDrv\Server`, windows.GENERIC_ALL, 0, true, 0)
	if err != nil {
		ensureConDrvLoaded()
		serverH, err = ntOpenConDrv(`\Device\ConDrv\Server`, windows.GENERIC_ALL, 0, true, 0)
		if err != nil {
			return nil, err
		}
	}
	defer windows.CloseHandle(serverH)

	refH, err := ntOpenConDrv(
		`\Reference`,
		windows.GENERIC_READ|windows.GENERIC_WRITE|windows.SYNCHRONIZE,
		serverH,
		false,
		winFileSyncNonAlert,
	)
	if err != nil {
		return nil, err
	}
	cleanupRef := true
	defer func() {
		if cleanupRef {
			_ = windows.CloseHandle(refH)
		}
	}()

	var sigConhost, sigOurs windows.Handle
	if err := windows.CreatePipe(&sigConhost, &sigOurs, nil, 0); err != nil {
		return nil, fmt.Errorf("create OpenConsole signal pipe: %w", err)
	}
	defer windows.CloseHandle(sigConhost)
	cleanupSig := true
	defer func() {
		if cleanupSig {
			_ = windows.CloseHandle(sigOurs)
		}
	}()
	if err := windows.SetHandleInformation(sigConhost, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT); err != nil {
		return nil, fmt.Errorf("inherit OpenConsole signal handle: %w", err)
	}

	curProc := windows.CurrentProcess()
	var dupIn, dupOut windows.Handle
	if err := windows.DuplicateHandle(curProc, inRead, curProc, &dupIn, 0, true, windows.DUPLICATE_SAME_ACCESS); err != nil {
		return nil, fmt.Errorf("dup ConPTY input handle: %w", err)
	}
	defer windows.CloseHandle(dupIn)
	if err := windows.DuplicateHandle(curProc, outWrite, curProc, &dupOut, 0, true, windows.DUPLICATE_SAME_ACCESS); err != nil {
		return nil, fmt.Errorf("dup ConPTY output handle: %w", err)
	}
	defer windows.CloseHandle(dupOut)

	cmdStr := fmt.Sprintf(`"%s" --headless --width %d --height %d --signal 0x%x --server 0x%x`,
		openConsolePath, cols, rows, uintptr(sigConhost), uintptr(serverH))
	appPtr, err := windows.UTF16PtrFromString(openConsolePath)
	if err != nil {
		return nil, err
	}
	cmdPtr, err := windows.UTF16PtrFromString(cmdStr)
	if err != nil {
		return nil, err
	}

	attrList, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		return nil, err
	}
	defer attrList.Delete()

	inherited := [4]windows.Handle{serverH, dupIn, dupOut, sigConhost}
	r1, _, callErr := procConUpdateProcThreadAttr.Call(
		uintptr(unsafe.Pointer(attrList.List())),
		0,
		windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST,
		uintptr(unsafe.Pointer(&inherited[0])),
		unsafe.Sizeof(inherited),
		0,
		0,
	)
	if r1 == 0 {
		return nil, fmt.Errorf("UpdateProcThreadAttribute HANDLE_LIST: %w", callErr)
	}

	var si windows.StartupInfoEx
	si.StartupInfo.Cb = uint32(unsafe.Sizeof(si))
	si.StartupInfo.Flags = windows.STARTF_USESTDHANDLES
	si.StartupInfo.StdInput = dupIn
	si.StartupInfo.StdOutput = dupOut
	si.StartupInfo.StdErr = dupOut
	si.ProcThreadAttributeList = attrList.List()

	var pi windows.ProcessInformation
	if err := windows.CreateProcess(appPtr, cmdPtr, nil, nil, true, windows.EXTENDED_STARTUPINFO_PRESENT, nil, nil, &si.StartupInfo, &pi); err != nil {
		return nil, fmt.Errorf("CreateProcess OpenConsole: %w", err)
	}
	_ = windows.CloseHandle(pi.Thread)

	// Allocate _PseudoConsole in unmanaged process heap (matching winconpty.cpp)
	// so Go's GC cannot move or reclaim the ABI struct passed to UpdateProcThreadAttribute.
	heap, _, _ := procConGetProcessHeap.Call()
	if heap == 0 {
		_ = windows.CloseHandle(pi.Process)
		return nil, errors.New("GetProcessHeap failed")
	}
	abiPtr, _, _ := procConHeapAlloc.Call(heap, uintptr(winHeapZeroMemory), unsafe.Sizeof(pseudoConsoleABI{}))
	if abiPtr == 0 {
		_ = windows.CloseHandle(pi.Process)
		return nil, errors.New("HeapAlloc PseudoConsole failed")
	}
	abi := pseudoConsoleABI{
		hSignal:        sigOurs,
		hPtyReference:  refH,
		hConPtyProcess: pi.Process,
	}
	_, _, _ = procConRtlMoveMemory.Call(abiPtr, uintptr(unsafe.Pointer(&abi)), unsafe.Sizeof(abi))

	cleanupRef = false
	cleanupSig = false
	return &PseudoConsole{
		customABIPtr: abiPtr,
		hSignal:      sigOurs,
		hPtyRef:      refH,
		hConProc:     pi.Process,
		backend:      "openconsole",
		hostPath:     openConsolePath,
	}, nil
}

type openConsoleVersion [4]int

func parseOpenConsoleVersion(raw string) (openConsoleVersion, bool) {
	parts := strings.Split(strings.TrimSpace(raw), ".")
	if len(parts) < 2 || len(parts) > 4 {
		return openConsoleVersion{}, false
	}
	var out openConsoleVersion
	for i, p := range parts {
		v, err := strconv.Atoi(p)
		if err != nil || v < 0 {
			return openConsoleVersion{}, false
		}
		out[i] = v
	}
	return out, true
}

func compareOpenConsoleVersion(a, b openConsoleVersion) int {
	for i := 0; i < 4; i++ {
		if a[i] < b[i] {
			return -1
		}
		if a[i] > b[i] {
			return 1
		}
	}
	return 0
}

// isModernOpenConsoleVersion requires >= 1.23.0.0 so we only auto-select
// Windows Terminal OpenConsole builds containing PR #17833 & PR #19083
// (bracketed paste passthrough without win32-input-mode double-encoding).
func isModernOpenConsoleVersion(v openConsoleVersion) bool {
	return v[0] > 1 || (v[0] == 1 && v[1] >= 23)
}

func expectedPEMachineForGoArch(goarch string) uint16 {
	switch strings.ToLower(strings.TrimSpace(goarch)) {
	case "amd64":
		return peMachineAMD64
	case "arm64":
		return peMachineARM64
	case "386":
		return peMachine386
	default:
		return 0
	}
}

func expectedWindowsAppsArchTag(goarch string) string {
	switch strings.ToLower(strings.TrimSpace(goarch)) {
	case "amd64":
		return "_x64__"
	case "arm64":
		return "_arm64__"
	case "386":
		return "_x86__"
	default:
		return ""
	}
}

func verifyOpenConsolePEArch(path, goarch string) bool {
	want := expectedPEMachineForGoArch(goarch)
	if want == 0 {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var hdr [4096]byte
	n, err := io.ReadFull(f, hdr[:])
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return false
	}
	if n < 0x40 || hdr[0] != 'M' || hdr[1] != 'Z' {
		return false
	}
	peOff := int(binary.LittleEndian.Uint32(hdr[0x3c:0x40]))
	if peOff < 0 || peOff+6 > n {
		return false
	}
	if hdr[peOff] != 'P' || hdr[peOff+1] != 'E' || hdr[peOff+2] != 0 || hdr[peOff+3] != 0 {
		return false
	}
	machine := binary.LittleEndian.Uint16(hdr[peOff+4 : peOff+6])
	return machine == want
}

type wtPackageCandidate struct {
	fullName string
	pkgDir   string
	ver      openConsoleVersion
}

func parseWTPackageCandidate(fullName, pkgDir, goarch string) (wtPackageCandidate, bool) {
	archTag := expectedWindowsAppsArchTag(goarch)
	if archTag == "" {
		return wtPackageCandidate{}, false
	}
	lower := strings.ToLower(fullName)
	if !strings.HasPrefix(lower, "microsoft.windowsterminal") || !strings.Contains(lower, archTag) {
		return wtPackageCandidate{}, false
	}
	// Format: Microsoft.WindowsTerminal_<major>.<minor>.<build>.<rev>_<arch>__<publisherId>
	// Skip resource/stub packages like *_neutral_~_*.
	if strings.Contains(lower, "_neutral_") {
		return wtPackageCandidate{}, false
	}
	parts := strings.Split(fullName, "_")
	if len(parts) < 3 {
		return wtPackageCandidate{}, false
	}
	ver, ok := parseOpenConsoleVersion(parts[1])
	if !ok || !isModernOpenConsoleVersion(ver) {
		return wtPackageCandidate{}, false
	}
	return wtPackageCandidate{
		fullName: fullName,
		pkgDir:   pkgDir,
		ver:      ver,
	}, true
}

func queryAppxPackagesByFamily(family string) []wtPackageCandidate {
	if procGetPackagesByFamily.Find() != nil || procGetPackagePathByFull.Find() != nil {
		return nil
	}
	famPtr, err := windows.UTF16PtrFromString(family)
	if err != nil {
		return nil
	}
	var count, bufLen uint32
	rc, _, _ := procGetPackagesByFamily.Call(
		uintptr(unsafe.Pointer(famPtr)),
		uintptr(unsafe.Pointer(&count)),
		0,
		uintptr(unsafe.Pointer(&bufLen)),
		0,
	)
	const errInsufficientBuffer = 122
	if (rc != 0 && rc != errInsufficientBuffer) || count == 0 || bufLen == 0 {
		return nil
	}
	ptrs := make([]*uint16, count)
	buf := make([]uint16, bufLen)
	rc, _, _ = procGetPackagesByFamily.Call(
		uintptr(unsafe.Pointer(famPtr)),
		uintptr(unsafe.Pointer(&count)),
		uintptr(unsafe.Pointer(&ptrs[0])),
		uintptr(unsafe.Pointer(&bufLen)),
		uintptr(unsafe.Pointer(&buf[0])),
	)
	if rc != 0 || count == 0 {
		return nil
	}
	var out []wtPackageCandidate
	for i := uint32(0); i < count; i++ {
		if ptrs[i] == nil {
			continue
		}
		fullName := windows.UTF16PtrToString(ptrs[i])
		if fullName == "" {
			continue
		}
		fnPtr, err := windows.UTF16PtrFromString(fullName)
		if err != nil {
			continue
		}
		var pathLen uint32
		rc2, _, _ := procGetPackagePathByFull.Call(
			uintptr(unsafe.Pointer(fnPtr)),
			uintptr(unsafe.Pointer(&pathLen)),
			0,
		)
		if (rc2 != 0 && rc2 != errInsufficientBuffer) || pathLen == 0 {
			continue
		}
		pbuf := make([]uint16, pathLen)
		rc2, _, _ = procGetPackagePathByFull.Call(
			uintptr(unsafe.Pointer(fnPtr)),
			uintptr(unsafe.Pointer(&pathLen)),
			uintptr(unsafe.Pointer(&pbuf[0])),
		)
		if rc2 != 0 {
			continue
		}
		pkgDir := windows.UTF16ToString(pbuf)
		if cand, ok := parseWTPackageCandidate(fullName, pkgDir, runtime.GOARCH); ok {
			out = append(out, cand)
		}
	}
	return out
}

func discoverWTPackagesFallback() []wtPackageCandidate {
	progFiles := strings.TrimSpace(os.Getenv("ProgramFiles"))
	if progFiles == "" {
		progFiles = `C:\Program Files`
	}
	winApps := filepath.Join(progFiles, "WindowsApps")
	archTag := expectedWindowsAppsArchTag(runtime.GOARCH)
	if archTag == "" {
		return nil
	}

	var out []wtPackageCandidate
	seen := make(map[string]struct{})
	add := func(fullName, pkgDir string) {
		key := strings.ToLower(fullName)
		if _, dup := seen[key]; dup {
			return
		}
		if cand, ok := parseWTPackageCandidate(fullName, pkgDir, runtime.GOARCH); ok {
			seen[key] = struct{}{}
			out = append(out, cand)
		}
	}

	// 1. Registry fallback (works for non-elevated users even when WindowsApps dir listing is denied).
	if k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows\CurrentVersion\Appx\AppxAllUserStore\Applications`, registry.READ); err == nil {
		if names, nErr := k.ReadSubKeyNames(0); nErr == nil {
			for _, name := range names {
				lower := strings.ToLower(name)
				if strings.HasPrefix(lower, "microsoft.windowsterminal") && strings.Contains(lower, archTag) {
					add(name, filepath.Join(winApps, name))
				}
			}
		}
		_ = k.Close()
	}

	// 2. Direct WindowsApps glob fallback (succeeds when elevated / SYSTEM).
	if matches, err := filepath.Glob(filepath.Join(winApps, "Microsoft.WindowsTerminal*"+archTag+"*")); err == nil {
		for _, dir := range matches {
			add(filepath.Base(dir), dir)
		}
	}
	return out
}

func openConsoleCacheRoots() []string {
	var roots []string
	// Prefer per-user LOCALAPPDATA first (private to the user account), then ProgramData,
	// then TEMP. Every cached binary is SHA-256 verified against the WindowsApps source
	// before execution so stale or tampered files can never be launched.
	if la := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); la != "" {
		roots = append(roots, filepath.Join(la, "LDQRemote", "openconsole"))
	}
	if pd := strings.TrimSpace(os.Getenv("ProgramData")); pd != "" {
		roots = append(roots, filepath.Join(pd, "LDQRemote", "openconsole"))
	}
	if tmp := strings.TrimSpace(os.TempDir()); tmp != "" {
		roots = append(roots, filepath.Join(tmp, "ldq-openconsole"))
	}
	return roots
}

func sanitizeCacheDirToken(raw string) string {
	var b strings.Builder
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '-' || c == '_' {
			b.WriteByte(c)
		} else {
			b.WriteByte('_')
		}
	}
	s := strings.Trim(b.String(), "._")
	if s == "" {
		return "wt"
	}
	if len(s) > 96 {
		s = s[:96]
	}
	return s
}

func matchesVerifiedBinary(path string, wantSize int64, wantSHA256 string) bool {
	st, err := os.Stat(path)
	if err != nil || st.IsDir() || st.Size() != wantSize {
		return false
	}
	sz, shaHex, err := ComputeFileSHA256AndSize(path)
	if err != nil || sz != wantSize || shaHex != wantSHA256 {
		return false
	}
	return verifyOpenConsolePEArch(path, runtime.GOARCH)
}

func stageOpenConsoleFromWindowsApps(srcPath, pkgFullName string) string {
	srcSize, srcSHA, err := ComputeFileSHA256AndSize(srcPath)
	if err != nil || srcSize < 64*1024 || srcSHA == "" {
		return ""
	}
	if !verifyOpenConsolePEArch(srcPath, runtime.GOARCH) {
		return ""
	}

	token := sanitizeCacheDirToken(pkgFullName) + "-" + srcSHA[:12]
	roots := openConsoleCacheRoots()

	// Fast path: reuse an already-staged copy whose SHA-256 & PE arch match the signed WindowsApps source.
	for _, root := range roots {
		dst := filepath.Join(root, token, "OpenConsole.exe")
		if matchesVerifiedBinary(dst, srcSize, srcSHA) {
			return dst
		}
	}

	openConsoleResolveMu.Lock()
	defer openConsoleResolveMu.Unlock()

	for _, root := range roots {
		dst := filepath.Join(root, token, "OpenConsole.exe")
		if matchesVerifiedBinary(dst, srcSize, srcSHA) {
			return dst
		}
	}

	var randBuf [4]byte
	_, _ = rand.Read(randBuf[:])
	suffix := fmt.Sprintf(".tmp.%d.%s", os.Getpid(), hex.EncodeToString(randBuf[:]))

	for _, root := range roots {
		verDir := filepath.Join(root, token)
		if err := os.MkdirAll(verDir, 0o755); err != nil {
			continue
		}
		dst := filepath.Join(verDir, "OpenConsole.exe")
		tmp := dst + suffix
		srcF, err := os.Open(srcPath)
		if err != nil {
			return ""
		}
		tmpF, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
		if err != nil {
			_ = srcF.Close()
			continue
		}
		written, copyErr := io.Copy(tmpF, srcF)
		closeErr := tmpF.Close()
		_ = srcF.Close()
		if copyErr != nil || closeErr != nil || written != srcSize {
			_ = os.Remove(tmp)
			continue
		}
		if err := os.Rename(tmp, dst); err != nil {
			_ = os.Remove(tmp)
			if matchesVerifiedBinary(dst, srcSize, srcSHA) {
				return dst
			}
			continue
		}
		if !matchesVerifiedBinary(dst, srcSize, srcSHA) {
			_ = os.Remove(dst)
			continue
		}
		// Best-effort prune older inactive cached OpenConsole versions.
		if entries, rErr := os.ReadDir(root); rErr == nil {
			for _, ent := range entries {
				if ent.IsDir() && ent.Name() != token {
					_ = os.RemoveAll(filepath.Join(root, ent.Name()))
				}
			}
		}
		return dst
	}
	return ""
}

// ResolveOpenConsolePath locates a runnable OpenConsole.exe matching the current CPU architecture:
//  1. Side-by-side OpenConsole.exe next to the current executable (or in LDQ Remote's install dir).
//  2. Installed Windows Terminal (>= 1.23) OpenConsole.exe staged out of WindowsApps
//     (MSIX WindowsApps blocks direct CreateProcess outside the package, so it is cached once).
//
// Returns "" if no suitable OpenConsole.exe is available (caller falls back to inbox conhost.exe).
func ResolveOpenConsolePath() string {
	// 1. Explicit side-by-side OpenConsole.exe next to current binary.
	if exe, err := os.Executable(); err == nil && exe != "" {
		cand := filepath.Join(filepath.Dir(exe), "OpenConsole.exe")
		if st, sErr := os.Stat(cand); sErr == nil && !st.IsDir() && verifyOpenConsolePEArch(cand, runtime.GOARCH) {
			return cand
		}
	}

	// 2. Installed Windows Terminal Stable / Preview (>= 1.23).
	var cands []wtPackageCandidate
	cands = append(cands, queryAppxPackagesByFamily("Microsoft.WindowsTerminal_8wekyb3d8bbwe")...)
	cands = append(cands, queryAppxPackagesByFamily("Microsoft.WindowsTerminalPreview_8wekyb3d8bbwe")...)
	if len(cands) == 0 {
		cands = append(cands, discoverWTPackagesFallback()...)
	}
	if len(cands) == 0 {
		return ""
	}
	// Prefer highest version first.
	sort.Slice(cands, func(i, j int) bool {
		return compareOpenConsoleVersion(cands[i].ver, cands[j].ver) > 0
	})
	for _, c := range cands {
		src := filepath.Join(c.pkgDir, "OpenConsole.exe")
		if staged := stageOpenConsoleFromWindowsApps(src, c.fullName); staged != "" {
			return staged
		}
	}
	return ""
}
