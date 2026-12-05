//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	autostartRegPath   = `SOFTWARE\Microsoft\Windows\CurrentVersion\Run`
	autostartValueName = "LdqRemoteDesktop"
	seeMaskNoCloseProc = 0x00000040
	swHide             = 0
)

var (
	shell32DLL         = windows.NewLazySystemDLL("shell32.dll")
	procShellExecuteEx = shell32DLL.NewProc("ShellExecuteExW")
	procShellExecuteW  = shell32DLL.NewProc("ShellExecuteW")
)

type shellExecuteInfoW struct {
	cbSize       uint32
	fMask        uint32
	hwnd         uintptr
	lpVerb       *uint16
	lpFile       *uint16
	lpParameters *uint16
	lpDirectory  *uint16
	nShow        int32
	hInstApp     uintptr
	lpIDList     uintptr
	lpClass      *uint16
	hkeyClass    uintptr
	dwHotKey     uint32
	hMonitor     uintptr
	hProcess     windows.Handle
}

func IsProcessElevated() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}

func findFirstBinaryCandidate(candidates []string) string {
	for _, p := range candidates {
		abs, err := filepath.Abs(p)
		if err != nil {
			continue
		}
		if st, err := os.Stat(abs); err == nil && !st.IsDir() {
			return abs
		}
	}
	return ""
}

func appendBinaryCandidates(dst []string, dirs []string, names []string) []string {
	for _, dir := range dirs {
		for _, name := range names {
			if name != "" {
				dst = append(dst, filepath.Join(dir, name))
			}
		}
	}
	return dst
}

func appendDistBinaryCandidates(dst []string, names []string) []string {
	stageDir := filepath.Join("build", "stage", "windows-"+runtime.GOARCH)
	archDir := filepath.Join("dist", "windows-"+runtime.GOARCH)
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		dst = appendBinaryCandidates(dst, []string{
			dir,
			filepath.Join(dir, stageDir),
			filepath.Join(dir, "..", "..", stageDir),
			filepath.Join(dir, archDir),
			filepath.Join(dir, "..", "..", archDir),
			filepath.Join(dir, "..", "ldq-remote-service"),
		}, names)
	}
	if wd, err := os.Getwd(); err == nil {
		dst = appendBinaryCandidates(dst, []string{
			wd,
			filepath.Join(wd, stageDir),
			filepath.Join(wd, "..", "..", stageDir),
			filepath.Join(wd, archDir),
			filepath.Join(wd, "..", "..", archDir),
			filepath.Join(wd, "dist"),
		}, names)
	}
	return dst
}

func currentHostUserShortName() string {
	return ""
}

// FindTunnelBinaryPath locates the Windows service/host executable (ldq-remote-service.exe).
func FindTunnelBinaryPath() string {
	names := []string{"ldq-remote-service.exe", "ldq-tunnel.exe", "ldq-tunnel-windows-amd64.exe"}
	if runtime.GOARCH != "amd64" {
		names = []string{
			"ldq-remote-service-windows-" + runtime.GOARCH + ".exe",
			"ldq-remote-service.exe",
			"ldq-tunnel-windows-" + runtime.GOARCH + ".exe",
			"ldq-tunnel.exe",
			"ldq-tunnel-windows-amd64.exe",
		}
	}
	return findFirstBinaryCandidate(appendDistBinaryCandidates(make([]string, 0, 24), names))
}

// FindViewerBinaryPath locates the built-in native ldq-remote-viewer executable next to the desktop binary.
func FindViewerBinaryPath() string {
	names := []string{"ldq-remote-viewer.exe", "ldq-viewer.exe"}
	if runtime.GOARCH != "amd64" {
		names = []string{
			"ldq-remote-viewer-windows-" + runtime.GOARCH + ".exe",
			"ldq-remote-viewer.exe",
			"ldq-viewer-windows-" + runtime.GOARCH + ".exe",
			"ldq-viewer.exe",
		}
	}
	return findFirstBinaryCandidate(appendDistBinaryCandidates(make([]string, 0, 24), names))
}

func RunElevatedCommand(exePath string, args []string) (int, error) {
	if exePath == "" {
		return -1, fmt.Errorf("未找到 ldq-remote-service.exe，请确保与桌面程序同目录或位于 build/stage/windows-%s", runtime.GOARCH)
	}
	var joined strings.Builder
	for i, a := range args {
		if i > 0 {
			joined.WriteByte(' ')
		}
		joined.WriteString(syscall.EscapeArg(a))
	}

	verbPtr, err := windows.UTF16PtrFromString("runas")
	if err != nil {
		return -1, err
	}
	filePtr, err := windows.UTF16PtrFromString(exePath)
	if err != nil {
		return -1, err
	}
	paramsPtr, err := windows.UTF16PtrFromString(joined.String())
	if err != nil {
		return -1, err
	}
	dirPtr, err := windows.UTF16PtrFromString(filepath.Dir(exePath))
	if err != nil {
		return -1, err
	}

	sei := shellExecuteInfoW{
		cbSize:       uint32(unsafe.Sizeof(shellExecuteInfoW{})),
		fMask:        seeMaskNoCloseProc,
		lpVerb:       verbPtr,
		lpFile:       filePtr,
		lpParameters: paramsPtr,
		lpDirectory:  dirPtr,
		nShow:        swHide,
	}

	r1, _, callErr := procShellExecuteEx.Call(uintptr(unsafe.Pointer(&sei)))
	if r1 == 0 {
		if callErr == windows.ERROR_CANCELLED {
			return -1, fmt.Errorf("已取消管理员权限授权")
		}
		return -1, fmt.Errorf("申请管理员权限失败: %v", callErr)
	}
	if sei.hProcess == 0 {
		return 0, nil
	}
	defer windows.CloseHandle(sei.hProcess)

	_, _ = windows.WaitForSingleObject(sei.hProcess, windows.INFINITE)
	var exitCode uint32
	if err := windows.GetExitCodeProcess(sei.hProcess, &exitCode); err != nil {
		return -1, err
	}
	if exitCode != 0 {
		return int(exitCode), fmt.Errorf("管理员操作返回错误码 %d", exitCode)
	}
	return 0, nil
}

func GetAutostartEnabled() (bool, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, autostartRegPath, registry.QUERY_VALUE)
	if err != nil {
		return false, nil
	}
	defer k.Close()

	val, _, err := k.GetStringValue(autostartValueName)
	if err != nil {
		return false, nil
	}
	return strings.TrimSpace(val) != "", nil
}

func SetAutostartEnabled(enabled bool) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, autostartRegPath, registry.SET_VALUE|registry.QUERY_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()

	if !enabled {
		err = k.DeleteValue(autostartValueName)
		if err == registry.ErrNotExist {
			return nil
		}
		return err
	}

	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if abs, aErr := filepath.Abs(exe); aErr == nil {
		exe = abs
	}
	cmd := syscall.EscapeArg(exe) + " -minimized"
	return k.SetStringValue(autostartValueName, cmd)
}

func EnsureDesktopAutostartPlistSynced() {}

func EnsureDarwinAquaAgentPlistSynced() {}

func openWindowsSettingsURI(uri string) error {
	target := strings.TrimSpace(uri)
	if target == "" {
		return fmt.Errorf("empty settings URI")
	}
	verbPtr, err := windows.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	targetPtr, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	r1, _, callErr := procShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verbPtr)),
		uintptr(unsafe.Pointer(targetPtr)),
		0,
		0,
		1, // SW_SHOWNORMAL
	)
	if r1 <= 32 {
		return fmt.Errorf("ShellExecuteW(%s) failed with code %d: %v", target, r1, callErr)
	}
	return nil
}

func openDirectoryInFileManager(dir string) error {
	return exec.Command("explorer.exe", dir).Start()
}

func openSystemDisplaySettings() error {
	if err := openWindowsSettingsURI("ms-settings:display"); err != nil {
		if fbErr := exec.Command("explorer.exe", "ms-settings:display").Start(); fbErr == nil {
			return nil
		}
		return err
	}
	return nil
}
