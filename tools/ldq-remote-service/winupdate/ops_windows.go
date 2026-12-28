//go:build windows

package winupdate

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

const (
	createNoWindow              = 0x08000000
	movefileReplaceExisting     = 0x1
	movefileDelayUntilReboot    = 0x4
	movefileWriteThrough        = 0x8
	processQueryLimitedInfo     = 0x1000
	clsctxInprocServer          = 0x1
	coinitApartmentThreaded     = 0x2
	csidlCommonPrograms         = 0x0017
	csidlCommonDesktopDirectory = 0x0019
)

var (
	modOle32          = windows.NewLazySystemDLL("ole32.dll")
	procCoInitialize  = modOle32.NewProc("CoInitializeEx")
	procCoUninit      = modOle32.NewProc("CoUninitialize")
	procCoCreateInst  = modOle32.NewProc("CoCreateInstance")
	modShell32              = windows.NewLazySystemDLL("shell32.dll")
	procSHGetFolderP        = modShell32.NewProc("SHGetFolderPathW")
	modUser32Env            = windows.NewLazySystemDLL("user32.dll")
	procSendMessageTimeoutW = modUser32Env.NewProc("SendMessageTimeoutW")
	clsidShellLink    = windows.GUID{Data1: 0x00021401, Data2: 0x0000, Data3: 0x0000, Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
	iidIShellLinkW    = windows.GUID{Data1: 0x000214F9, Data2: 0x0000, Data3: 0x0000, Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
	iidIPersistFile   = windows.GUID{Data1: 0x0000010B, Data2: 0x0000, Data3: 0x0000, Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
	desktopAppProcess = []string{DesktopExeName, ViewerExeName, TermViewerExeName, StreamerExeName}
)

// Logger writes timestamped lines to an installer log file (best-effort).
type Logger struct {
	Path string
	f    *os.File
}

func OpenLogger(preferredPath string) *Logger {
	candidates := make([]string, 0, 3)
	if strings.TrimSpace(preferredPath) != "" {
		candidates = append(candidates, preferredPath)
	}
	if pd := strings.TrimSpace(os.Getenv("ProgramData")); pd != "" {
		candidates = append(candidates, filepath.Join(pd, "ldq-remote", InstallerLogFileName))
	}
	candidates = append(candidates, filepath.Join(os.TempDir(), "ldq-remote-"+InstallerLogFileName))

	for _, p := range candidates {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			continue
		}
		// Keep log bounded to avoid unbounded growth across upgrades.
		if st, err := os.Stat(p); err == nil && st.Size() > 2<<20 {
			_ = os.Remove(p)
		}
		f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err == nil {
			return &Logger{Path: p, f: f}
		}
	}
	return &Logger{}
}

func (l *Logger) Logf(format string, args ...any) {
	if l == nil || l.f == nil {
		return
	}
	line := fmt.Sprintf("[%s] %s\r\n", time.Now().Format("2006-01-02 15:04:05.000"), fmt.Sprintf(format, args...))
	_, _ = l.f.WriteString(line)
}

func (l *Logger) Close() {
	if l != nil && l.f != nil {
		_ = l.f.Close()
		l.f = nil
	}
}

func clearReadOnlyBestEffort(path string) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return
	}
	attrs, err := windows.GetFileAttributes(p)
	if err != nil {
		return
	}
	if attrs&windows.FILE_ATTRIBUTE_READONLY != 0 {
		_ = windows.SetFileAttributes(p, attrs&^windows.FILE_ATTRIBUTE_READONLY)
	}
}

func AtomicMoveFile(src, dst string) error {
	srcPtr, err := windows.UTF16PtrFromString(src)
	if err != nil {
		return err
	}
	dstPtr, err := windows.UTF16PtrFromString(dst)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(srcPtr, dstPtr, movefileReplaceExisting|movefileWriteThrough)
}

func ScheduleDeleteOnReboot(path string) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return
	}
	_ = windows.MoveFileEx(p, nil, movefileDelayUntilReboot)
}

// CleanupDirOrDefer removes a directory tree immediately when possible; any locked files
// (e.g., old executables still mapped by PcaSvc) are scheduled for removal on reboot.
func CleanupDirOrDefer(dir string, logf func(string, ...any)) {
	if strings.TrimSpace(dir) == "" {
		return
	}
	if err := os.RemoveAll(dir); err == nil {
		return
	}
	var leftovers []string
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if !d.IsDir() {
			clearReadOnlyBestEffort(p)
			if rmErr := os.Remove(p); rmErr != nil {
				ScheduleDeleteOnReboot(p)
				leftovers = append(leftovers, p)
			}
		}
		return nil
	})
	// Remove empty directories bottom-up best-effort.
	_ = os.RemoveAll(dir)
	if len(leftovers) > 0 {
		ScheduleDeleteOnReboot(dir)
		if logf != nil {
			logf("部分备份文件仍被系统短暂引用，已标记重启后清理 (%d 项): %s", len(leftovers), dir)
		}
	}
}

// CleanupStalePortableTempDirs removes abandoned ldq-remote-update-* temp directories older than maxAge.
func CleanupStalePortableTempDirs(maxAge time.Duration) {
	tmpDir := os.TempDir()
	entries, err := os.ReadDir(tmpDir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-maxAge)
	for _, ent := range entries {
		if !ent.IsDir() || !strings.HasPrefix(ent.Name(), PortableUpdateTempPrefix) {
			continue
		}
		info, err := ent.Info()
		if err != nil || info.ModTime().After(cutoff) {
			continue
		}
		_ = os.RemoveAll(filepath.Join(tmpDir, ent.Name()))
	}
}

// GetFreeDiskBytes returns available bytes for the caller on the drive containing dir.
func GetFreeDiskBytes(dir string) (uint64, error) {
	probe := dir
	for {
		if st, err := os.Stat(probe); err == nil && st.IsDir() {
			break
		}
		parent := filepath.Dir(probe)
		if parent == probe {
			break
		}
		probe = parent
	}
	p, err := windows.UTF16PtrFromString(probe)
	if err != nil {
		return 0, err
	}
	var freeAvail, totalBytes, totalFree uint64
	if err := windows.GetDiskFreeSpaceEx(p, &freeAvail, &totalBytes, &totalFree); err != nil {
		return 0, err
	}
	return freeAvail, nil
}

// DetectDefaultInstallDir finds an existing installation or portable directory via SCM / Run key,
// falling back to %ProgramFiles%\LDQ Remote.
func DetectDefaultInstallDir() string {
	for _, svcName := range []string{ServiceName, LegacyServiceName} {
		if img := queryServiceImagePath(svcName); img != "" {
			exe := ExtractExePathFromCommandLine(img)
			dir := strings.TrimRight(filepath.Dir(exe), `\/`)
			if dir != "" && dirExists(dir) {
				if fileExists(filepath.Join(dir, ServiceExeName)) ||
					fileExists(filepath.Join(dir, DesktopExeName)) ||
					fileExists(filepath.Join(dir, "ldq-tunnel.exe")) {
					return dir
				}
			}
		}
	}
	if runVal := queryRegString(registry.CURRENT_USER, AutostartRegPath, AutostartValueName); runVal != "" {
		exe := ExtractExePathFromCommandLine(runVal)
		dir := strings.TrimRight(filepath.Dir(exe), `\/`)
		if dir != "" && dirExists(dir) && fileExists(filepath.Join(dir, DesktopExeName)) {
			return dir
		}
	}
	pf := strings.TrimSpace(os.Getenv("ProgramFiles"))
	if pf == "" {
		pf = `C:\Program Files`
	}
	return filepath.Join(pf, DefaultInstallFolderName)
}

func HasExistingInstallInDir(dir string) bool {
	if strings.TrimSpace(dir) == "" {
		return false
	}
	return fileExists(filepath.Join(dir, DesktopExeName)) || fileExists(filepath.Join(dir, ServiceExeName))
}

func GetAutostartEnabled() bool {
	return strings.TrimSpace(queryRegString(registry.CURRENT_USER, AutostartRegPath, AutostartValueName)) != ""
}

func SetAutostartEnabled(appDir string, enabled bool) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, AutostartRegPath, registry.SET_VALUE|registry.QUERY_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if !enabled {
		err = k.DeleteValue(AutostartValueName)
		if errors.Is(err, registry.ErrNotExist) {
			return nil
		}
		return err
	}
	exe := filepath.Join(appDir, DesktopExeName)
	return k.SetStringValue(AutostartValueName, syscall.EscapeArg(exe)+" -minimized")
}

// GetInstallDirInSystemPath reports whether appDir is currently present in HKLM system PATH.
func GetInstallDirInSystemPath(appDir string) bool {
	if strings.TrimSpace(appDir) == "" {
		return false
	}
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, SystemEnvRegPath, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	val, _, err := k.GetStringValue(SystemPathValueName)
	if err != nil {
		return false
	}
	_, wouldAdd := AddDirToPathValue(val, appDir)
	return !wouldAdd
}

// SetInstallDirInSystemPath idempotently adds or removes appDir in HKLM system PATH
// (preserving REG_EXPAND_SZ and unexpanded variables like %SystemRoot%) and notifies
// Windows shells via WM_SETTINGCHANGE.
func SetInstallDirInSystemPath(appDir string, enabled bool) error {
	cleanDir := strings.TrimRight(strings.TrimSpace(appDir), `\/`)
	if cleanDir == "" {
		return nil
	}
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, SystemEnvRegPath, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()

	cur, _, err := k.GetStringValue(SystemPathValueName)
	if err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	var (
		next    string
		changed bool
	)
	if enabled {
		next, changed = AddDirToPathValue(cur, cleanDir)
	} else {
		next, changed = RemoveDirFromPathValue(cur, cleanDir)
	}
	if !changed {
		return nil
	}
	if err := k.SetExpandStringValue(SystemPathValueName, next); err != nil {
		return err
	}
	broadcastEnvironmentChanged()
	return nil
}

func broadcastEnvironmentChanged() {
	const (
		hwndBroadcast   = 0xFFFF
		wmSettingChange = 0x001A
		smtoAbortIfHung = 0x0002
	)
	envPtr, err := windows.UTF16PtrFromString("Environment")
	if err != nil {
		return
	}
	var result uintptr
	_, _, _ = procSendMessageTimeoutW.Call(
		hwndBroadcast,
		wmSettingChange,
		0,
		uintptr(unsafe.Pointer(envPtr)),
		smtoAbortIfHung,
		3000,
		uintptr(unsafe.Pointer(&result)),
	)
}

func queryRegString(root registry.Key, subkey, name string) string {
	k, err := registry.OpenKey(root, subkey, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	val, _, err := k.GetStringValue(name)
	if err != nil {
		return ""
	}
	return val
}

func queryServiceImagePath(svcName string) string {
	return queryRegString(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Services\`+svcName, "ImagePath")
}

// ServiceExeMatches reports whether the installed service ImagePath resolves to expectedExePath.
func ServiceExeMatches(svcName, expectedExePath string) bool {
	img := queryServiceImagePath(svcName)
	if img == "" || strings.TrimSpace(expectedExePath) == "" {
		return false
	}
	actual := ExtractExePathFromCommandLine(img)
	if actual == "" {
		return false
	}
	return strings.EqualFold(filepath.Clean(actual), filepath.Clean(expectedExePath))
}

// AreDirsIdentical reports whether dirA and dirB contain the exact same set of regular files
// (case-insensitive relative paths, sizes, and SHA-256 digests). Missing directories are treated as empty.
func AreDirsIdentical(dirA, dirB string) bool {
	collect := func(root string) (map[string]string, bool) {
		out := make(map[string]string)
		st, err := os.Stat(root)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return out, true
			}
			return nil, false
		}
		if !st.IsDir() {
			return nil, false
		}
		rels, err := CollectRegularFiles(root)
		if err != nil {
			return nil, false
		}
		for _, rel := range rels {
			sum, sz, err := FileSHA256Hex(filepath.Join(root, rel))
			if err != nil {
				return nil, false
			}
			out[strings.ToLower(filepath.ToSlash(rel))] = fmt.Sprintf("%d:%s", sz, sum)
		}
		return out, true
	}
	a, okA := collect(dirA)
	b, okB := collect(dirB)
	if !okA || !okB || len(a) != len(b) {
		return false
	}
	for k, va := range a {
		if vb, ok := b[k]; !ok || vb != va {
			return false
		}
	}
	return true
}

func ServiceQueryState(svcName string) (installed bool, active bool, state svc.State) {
	scm, err := mgr.Connect()
	if err != nil {
		// Fall back to read-only OpenSCManager so non-elevated checks still work.
		hSCM, sErr := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
		if sErr != nil {
			return false, false, 0
		}
		defer windows.CloseServiceHandle(hSCM)
		namePtr, nErr := windows.UTF16PtrFromString(svcName)
		if nErr != nil {
			return false, false, 0
		}
		hSvc, oErr := windows.OpenService(hSCM, namePtr, windows.SERVICE_QUERY_STATUS)
		if oErr != nil {
			return false, false, 0
		}
		defer windows.CloseServiceHandle(hSvc)
		var st windows.SERVICE_STATUS
		if qErr := windows.QueryServiceStatus(hSvc, &st); qErr != nil {
			return true, false, 0
		}
		sc := svc.State(st.CurrentState)
		return true, sc == svc.Running || sc == svc.StartPending || sc == svc.StopPending, sc
	}
	defer scm.Disconnect()

	s, err := scm.OpenService(svcName)
	if err != nil {
		return false, false, 0
	}
	defer s.Close()
	st, err := s.Query()
	if err != nil {
		return true, false, 0
	}
	return true, st.State == svc.Running || st.State == svc.StartPending || st.State == svc.StopPending, st.State
}

func StopServiceWait(svcName string, timeout time.Duration) error {
	scm, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer scm.Disconnect()
	s, err := scm.OpenService(svcName)
	if err != nil {
		if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
			return nil
		}
		return err
	}
	defer s.Close()

	st, err := s.Query()
	if err == nil && st.State == svc.Stopped {
		return nil
	}
	if err == nil && st.State != svc.StopPending {
		_, _ = s.Control(svc.Stop)
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		st, err = s.Query()
		if err != nil {
			return err
		}
		if st.State == svc.Stopped {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return fmt.Errorf("等待服务 %s 停止超时", svcName)
}

func StartServiceWait(svcName string, timeout time.Duration) error {
	scm, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer scm.Disconnect()
	s, err := scm.OpenService(svcName)
	if err != nil {
		return err
	}
	defer s.Close()
	st, err := s.Query()
	if err == nil && st.State == svc.Running {
		return nil
	}
	if err := s.Start(); err != nil {
		return err
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		st, err = s.Query()
		if err != nil {
			return err
		}
		if st.State == svc.Running {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return fmt.Errorf("等待服务 %s 启动超时", svcName)
}

// FindProcessIDsByExe returns PIDs matching exeName (case-insensitive) via Toolhelp32.
func FindProcessIDsByExe(exeName string) []uint32 {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snap)

	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	if err := windows.Process32First(snap, &pe); err != nil {
		return nil
	}
	selfPID := uint32(os.Getpid())
	var pids []uint32
	for {
		name := windows.UTF16ToString(pe.ExeFile[:])
		if pe.ProcessID != selfPID && strings.EqualFold(name, exeName) {
			pids = append(pids, pe.ProcessID)
		}
		if err := windows.Process32Next(snap, &pe); err != nil {
			break
		}
	}
	return pids
}

func IsProcessRunning(exeName string) bool {
	return len(FindProcessIDsByExe(exeName)) > 0
}

// TerminateProcessesByNames terminates all matching processes (excluding current PID)
// in parallel and waits up to timeout for them to fully tear down.
func TerminateProcessesByNames(names []string, timeout time.Duration, logf func(string, ...any)) {
	deadline := time.Now().Add(timeout)
	for attempt := 0; ; attempt++ {
		type targetProc struct {
			name string
			pid  uint32
			h    windows.Handle
		}
		var targets []targetProc
		alive := 0
		shouldSignal := attempt == 0 || attempt%4 == 0
		for _, name := range names {
			for _, pid := range FindProcessIDsByExe(name) {
				alive++
				h, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, pid)
				if err != nil {
					continue
				}
				if shouldSignal {
					_ = windows.TerminateProcess(h, 0)
					if logf != nil {
						logf("结束进程 %s (pid=%d)", name, pid)
					}
				}
				targets = append(targets, targetProc{name: name, pid: pid, h: h})
			}
		}
		if alive == 0 {
			break
		}
		if len(targets) > 0 {
			waitSlice := 80 * time.Millisecond
			for i, t := range targets {
				if i == 0 {
					if rem := time.Until(deadline); rem < waitSlice {
						waitSlice = rem
					}
				}
				if waitSlice > 0 {
					_, _ = windows.WaitForSingleObject(t.h, uint32(waitSlice/time.Millisecond))
					// Don't serially wait on every already-exiting process once the first wait elapsed.
					waitSlice = 0
				}
				_ = windows.CloseHandle(t.h)
			}
		}
		if !time.Now().Before(deadline) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// WaitForPIDExit waits for pid to terminate, force-terminating it once timeout elapses.
func WaitForPIDExit(pid int, timeout time.Duration, logf func(string, ...any)) {
	if pid <= 0 {
		return
	}
	h, err := windows.OpenProcess(processQueryLimitedInfo|windows.SYNCHRONIZE|windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		// Already exited or inaccessible.
		return
	}
	defer windows.CloseHandle(h)

	waitMs := uint32(timeout / time.Millisecond)
	if res, _ := windows.WaitForSingleObject(h, waitMs); res == uint32(windows.WAIT_TIMEOUT) {
		if logf != nil {
			logf("父进程 pid=%d 未在 %v 内退出，执行强制结束", pid, timeout)
		}
		_ = windows.TerminateProcess(h, 0)
		_, _ = windows.WaitForSingleObject(h, 3000)
	}
}

func RunHiddenExe(exePath string, args []string, workDir string, timeout time.Duration) (int, string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, exePath, args...)
	if strings.TrimSpace(workDir) != "" {
		cmd.Dir = workDir
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNoWindow,
	}
	out, err := cmd.CombinedOutput()
	if err == nil {
		return 0, strings.TrimSpace(string(out)), nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode(), strings.TrimSpace(string(out)), err
	}
	return -1, strings.TrimSpace(string(out)), err
}

func LaunchDesktopViaService(appDir string, minimized bool, logf func(string, ...any)) {
	svcExe := filepath.Join(appDir, ServiceExeName)
	args := []string{"desktop-launch"}
	if minimized {
		args = append(args, "-minimized")
	}
	if fileExists(svcExe) {
		rc, out, err := RunHiddenExe(svcExe, args, appDir, 10*time.Second)
		if err == nil && rc == 0 {
			return
		}
		if logf != nil {
			logf("通过 desktop-launch 启动主界面未成功 (rc=%d, err=%v, out=%s)，回退直接启动", rc, err, out)
		}
	}
	guiExe := filepath.Join(appDir, DesktopExeName)
	if !fileExists(guiExe) {
		return
	}
	cmdArgs := []string{}
	if minimized {
		cmdArgs = append(cmdArgs, "-minimized")
	}
	cmd := exec.Command(guiExe, cmdArgs...)
	cmd.Dir = appDir
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP,
	}
	if err := cmd.Start(); err != nil && logf != nil {
		logf("回退启动 %s 失败: %v", guiExe, err)
	}
}

// WriteUninstallRegistry writes the HKLM Uninstall entry reusing the existing Inno Setup AppId
// key so upgrading replaces the old entry cleanly without leaving duplicates.
func WriteUninstallRegistry(appDir, displayVersion, versionTag string, estimatedBytes uint64) error {
	k, _, err := registry.CreateKey(registry.LOCAL_MACHINE, UninstallRegSubkey, registry.SET_VALUE|registry.QUERY_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()

	uninstExe := filepath.Join(appDir, UninstallerExeName)
	guiExe := filepath.Join(appDir, DesktopExeName)
	_ = k.SetStringValue("DisplayName", AppDisplayName+" "+versionTag)
	_ = k.SetStringValue("DisplayVersion", displayVersion)
	_ = k.SetStringValue("Publisher", AppPublisher)
	_ = k.SetStringValue("InstallLocation", appDir)
	_ = k.SetStringValue("DisplayIcon", guiExe)
	_ = k.SetStringValue("UninstallString", `"`+uninstExe+`" /uninstall`)
	_ = k.SetStringValue("QuietUninstallString", `"`+uninstExe+`" /uninstall /silent`)
	_ = k.SetDWordValue("NoModify", 1)
	_ = k.SetDWordValue("NoRepair", 1)
	if estimatedBytes > 0 {
		kb := uint32(estimatedBytes / 1024)
		if kb == 0 {
			kb = 1
		}
		_ = k.SetDWordValue("EstimatedSize", kb)
	}
	return nil
}

func DeleteUninstallRegistry() {
	_ = registry.DeleteKey(registry.LOCAL_MACHINE, UninstallRegSubkey)
}

func getShellFolderPath(csidl int) string {
	buf := make([]uint16, windows.MAX_PATH)
	hr, _, _ := procSHGetFolderP.Call(0, uintptr(csidl), 0, 0, uintptr(unsafe.Pointer(&buf[0])))
	if hr != 0 {
		return ""
	}
	return windows.UTF16ToString(buf)
}

// WindowsShortcutsExist reports whether the expected Start Menu (and optionally Desktop) shortcuts exist.
func WindowsShortcutsExist(createDesktop bool) bool {
	progDir := getShellFolderPath(csidlCommonPrograms)
	if progDir == "" {
		return false
	}
	groupDir := filepath.Join(progDir, AppDisplayName)
	if !fileExists(filepath.Join(groupDir, AppDisplayName+".lnk")) ||
		!fileExists(filepath.Join(groupDir, "卸载 "+AppDisplayName+".lnk")) {
		return false
	}
	if createDesktop {
		deskDir := getShellFolderPath(csidlCommonDesktopDirectory)
		if deskDir == "" || !fileExists(filepath.Join(deskDir, AppDisplayName+".lnk")) {
			return false
		}
	}
	return true
}

func CreateWindowsShortcuts(appDir string, createDesktop bool, logf func(string, ...any)) {
	progDir := getShellFolderPath(csidlCommonPrograms)
	if progDir != "" {
		groupDir := filepath.Join(progDir, AppDisplayName)
		if err := os.MkdirAll(groupDir, 0o755); err == nil {
			if err := createShellShortcut(
				filepath.Join(groupDir, AppDisplayName+".lnk"),
				filepath.Join(appDir, DesktopExeName),
				"",
				appDir,
				AppDisplayName,
			); err != nil && logf != nil {
				logf("创建开始菜单快捷方式失败: %v", err)
			}
			if err := createShellShortcut(
				filepath.Join(groupDir, "卸载 "+AppDisplayName+".lnk"),
				filepath.Join(appDir, UninstallerExeName),
				"/uninstall",
				appDir,
				"卸载 "+AppDisplayName,
			); err != nil && logf != nil {
				logf("创建卸载快捷方式失败: %v", err)
			}
		}
	}
	if createDesktop {
		deskDir := getShellFolderPath(csidlCommonDesktopDirectory)
		if deskDir != "" {
			if err := createShellShortcut(
				filepath.Join(deskDir, AppDisplayName+".lnk"),
				filepath.Join(appDir, DesktopExeName),
				"",
				appDir,
				AppDisplayName,
			); err != nil && logf != nil {
				logf("创建桌面快捷方式失败: %v", err)
			}
		}
	}
}

func RemoveWindowsShortcuts() {
	if progDir := getShellFolderPath(csidlCommonPrograms); progDir != "" {
		_ = os.RemoveAll(filepath.Join(progDir, AppDisplayName))
	}
	if deskDir := getShellFolderPath(csidlCommonDesktopDirectory); deskDir != "" {
		_ = os.Remove(filepath.Join(deskDir, AppDisplayName+".lnk"))
	}
}

type iUnknownVtbl struct {
	QueryInterface uintptr
	AddRef         uintptr
	Release        uintptr
}

type iShellLinkWVtbl struct {
	iUnknownVtbl
	GetPath             uintptr
	GetIDList           uintptr
	SetIDList           uintptr
	GetDescription      uintptr
	SetDescription      uintptr
	GetWorkingDirectory uintptr
	SetWorkingDirectory uintptr
	GetArguments        uintptr
	SetArguments        uintptr
	GetHotkey           uintptr
	SetHotkey           uintptr
	GetShowCmd          uintptr
	SetShowCmd          uintptr
	GetIconLocation     uintptr
	SetIconLocation     uintptr
	SetRelativePath     uintptr
	Resolve             uintptr
	SetPath             uintptr
}

type iPersistFileVtbl struct {
	iUnknownVtbl
	GetClassID    uintptr
	IsDirty       uintptr
	Load          uintptr
	Save          uintptr
	SaveCompleted uintptr
	GetCurFile    uintptr
}

type comObject struct {
	vtbl uintptr
}

func createShellShortcut(lnkPath, targetPath, args, workDir, desc string) error {
	hr, _, _ := procCoInitialize.Call(0, coinitApartmentThreaded)
	// S_OK (0) or S_FALSE (1) require balanced CoUninitialize.
	if hr == 0 || hr == 1 {
		defer procCoUninit.Call()
	}

	var shellLink *comObject
	hr, _, _ = procCoCreateInst.Call(
		uintptr(unsafe.Pointer(&clsidShellLink)),
		0,
		clsctxInprocServer,
		uintptr(unsafe.Pointer(&iidIShellLinkW)),
		uintptr(unsafe.Pointer(&shellLink)),
	)
	if hr != 0 || shellLink == nil {
		return fmt.Errorf("CoCreateInstance(ShellLink) failed: 0x%x", hr)
	}
	slVtbl := (*iShellLinkWVtbl)(unsafe.Pointer(shellLink.vtbl))
	defer syscall.SyscallN(slVtbl.Release, uintptr(unsafe.Pointer(shellLink)))

	targetPtr, err := windows.UTF16PtrFromString(targetPath)
	if err != nil {
		return err
	}
	workPtr, err := windows.UTF16PtrFromString(workDir)
	if err != nil {
		return err
	}
	argsPtr, err := windows.UTF16PtrFromString(args)
	if err != nil {
		return err
	}
	descPtr, err := windows.UTF16PtrFromString(desc)
	if err != nil {
		return err
	}
	lnkPtr, err := windows.UTF16PtrFromString(lnkPath)
	if err != nil {
		return err
	}

	_, _, _ = syscall.SyscallN(slVtbl.SetPath, uintptr(unsafe.Pointer(shellLink)), uintptr(unsafe.Pointer(targetPtr)))
	_, _, _ = syscall.SyscallN(slVtbl.SetWorkingDirectory, uintptr(unsafe.Pointer(shellLink)), uintptr(unsafe.Pointer(workPtr)))
	if args != "" {
		_, _, _ = syscall.SyscallN(slVtbl.SetArguments, uintptr(unsafe.Pointer(shellLink)), uintptr(unsafe.Pointer(argsPtr)))
	}
	_, _, _ = syscall.SyscallN(slVtbl.SetDescription, uintptr(unsafe.Pointer(shellLink)), uintptr(unsafe.Pointer(descPtr)))
	_, _, _ = syscall.SyscallN(slVtbl.SetIconLocation, uintptr(unsafe.Pointer(shellLink)), uintptr(unsafe.Pointer(targetPtr)), 0)

	var persistFile *comObject
	hr, _, _ = syscall.SyscallN(
		slVtbl.QueryInterface,
		uintptr(unsafe.Pointer(shellLink)),
		uintptr(unsafe.Pointer(&iidIPersistFile)),
		uintptr(unsafe.Pointer(&persistFile)),
	)
	if hr != 0 || persistFile == nil {
		return fmt.Errorf("QueryInterface(IPersistFile) failed: 0x%x", hr)
	}
	pfVtbl := (*iPersistFileVtbl)(unsafe.Pointer(persistFile.vtbl))
	defer syscall.SyscallN(pfVtbl.Release, uintptr(unsafe.Pointer(persistFile)))

	hr, _, _ = syscall.SyscallN(pfVtbl.Save, uintptr(unsafe.Pointer(persistFile)), uintptr(unsafe.Pointer(lnkPtr)), 1)
	if hr != 0 {
		return fmt.Errorf("IPersistFile.Save failed: 0x%x", hr)
	}
	return nil
}

func deleteLdqDataDir(dirPath string, logf func(string, ...any)) {
	clean := strings.TrimRight(strings.TrimSpace(dirPath), `\/`)
	if !IsSafeLdqDataDir(clean) || !dirExists(clean) {
		return
	}
	if logf != nil {
		logf("清除数据目录: %s", clean)
	}
	CleanupDirOrDefer(clean, logf)
}

func deleteStateDirAndSiblings(stateDir string, logf func(string, ...any)) {
	clean := strings.TrimRight(strings.TrimSpace(stateDir), `\/`)
	if clean == "" {
		return
	}
	deleteLdqDataDir(clean, logf)
	parent := strings.TrimRight(filepath.Dir(clean), `\/`)
	if len(parent) >= 3 {
		for _, sib := range []string{"ldq-remote", "ldq-tunnel", "ldq-remote.exe", "ldq-tunnel.exe"} {
			deleteLdqDataDir(filepath.Join(parent, sib), logf)
		}
	}
}

// UninstallOptions configures uninstall execution.
type UninstallOptions struct {
	AppDir         string
	RemoveUserData bool
	RemoveVDD      bool
	LogPath        string
}

// RunUninstall stops/removes services, closes app processes, deletes registry/shortcuts,
// optionally removes user data and VDD, and removes app files (deferring self-exe to reboot).
func RunUninstall(opts UninstallOptions, emit func(ProgressUpdate)) error {
	logger := OpenLogger(opts.LogPath)
	defer logger.Close()
	appDir := strings.TrimRight(strings.TrimSpace(opts.AppDir), `\/`)
	if appDir == "" {
		return errors.New("卸载目录为空")
	}
	report := func(stage, detail string, pct int, cutover bool) {
		logger.Logf("[%d%%] %s: %s", pct, stage, detail)
		if emit != nil {
			emit(ProgressUpdate{Stage: stage, Detail: detail, Percent: pct, CutoverActive: cutover, LogPath: logger.Path})
		}
	}

	logger.Logf("=== 开始卸载 %s (dir=%s, removeData=%v, removeVDD=%v) ===", AppDisplayName, appDir, opts.RemoveUserData, opts.RemoveVDD)
	_ = os.Chdir(os.TempDir())

	stateDir1 := ExtractStateDirFromServiceImagePath(queryServiceImagePath(ServiceName))
	stateDir2 := ExtractStateDirFromServiceImagePath(queryServiceImagePath(LegacyServiceName))

	report("正在卸载", "停止后台服务", 20, true)
	svcExe := filepath.Join(appDir, ServiceExeName)
	if fileExists(svcExe) {
		if rc, out, err := RunHiddenExe(svcExe, []string{"service", "uninstall"}, os.TempDir(), 30*time.Second); err != nil {
			logger.Logf("service uninstall 返回 rc=%d err=%v out=%s", rc, err, out)
		}
	} else {
		_ = StopServiceWait(ServiceName, 15*time.Second)
		_ = StopServiceWait(LegacyServiceName, 10*time.Second)
	}

	report("正在卸载", "关闭相关进程", 40, true)
	ShutdownVddKeeper()
	uninstallProcs := append(append([]string(nil), desktopAppProcess...), TermHostExeName, VddKeeperExeName)
	TerminateProcessesByNames(uninstallProcs, 8*time.Second, logger.Logf)
	if _, svcActive, _ := ServiceQueryState(ServiceName); !svcActive {
		TerminateProcessesByNames([]string{ServiceExeName}, 5*time.Second, logger.Logf)
		CleanupStaleLDQWebDAVDrives(logger.Logf)
	}

	report("正在卸载", "移除快捷方式与启动项", 55, true)
	_ = SetAutostartEnabled(appDir, false)
	_ = SetInstallDirInSystemPath(appDir, false)
	RemoveWindowsShortcuts()
	DeleteUninstallRegistry()

	if opts.RemoveVDD && fileExists(svcExe) {
		report("正在卸载", "卸载虚拟显示器驱动", 70, true)
		if rc, out, err := RunHiddenExe(svcExe, []string{"vdd", "uninstall"}, os.TempDir(), 30*time.Second); err != nil {
			logger.Logf("vdd uninstall 返回 rc=%d err=%v out=%s", rc, err, out)
		}
	}

	if opts.RemoveUserData {
		report("正在卸载", "清除配对数据与配置", 80, true)
		deleteStateDirAndSiblings(stateDir1, logger.Logf)
		deleteStateDirAndSiblings(stateDir2, logger.Logf)
		if pd := os.Getenv("ProgramData"); pd != "" {
			deleteStateDirAndSiblings(filepath.Join(pd, "ldq-remote"), logger.Logf)
		}
		if ad := os.Getenv("APPDATA"); ad != "" {
			deleteStateDirAndSiblings(filepath.Join(ad, "ldq-remote"), logger.Logf)
		}
		if lad := os.Getenv("LOCALAPPDATA"); lad != "" {
			deleteStateDirAndSiblings(filepath.Join(lad, "ldq-remote"), logger.Logf)
		}
	}

	report("正在卸载", "移除程序文件", 90, true)
	selfExe, _ := os.Executable()
	selfClean := filepath.Clean(selfExe)
	entries, err := os.ReadDir(appDir)
	if err == nil {
		for _, ent := range entries {
			full := filepath.Join(appDir, ent.Name())
			if strings.EqualFold(filepath.Clean(full), selfClean) {
				ScheduleDeleteOnReboot(full)
				continue
			}
			CleanupDirOrDefer(full, logger.Logf)
		}
	}
	if err := os.Remove(appDir); err != nil {
		ScheduleDeleteOnReboot(appDir)
	}
	logger.Logf("=== 卸载完成 ===")
	if emit != nil {
		emit(ProgressUpdate{
			Stage:   "卸载完成",
			Detail:  "已卸载 " + AppDisplayName + "。",
			Percent: 100,
			Done:    true,
			LogPath: logger.Path,
		})
	}
	return nil
}

// ApplyPortableUpdate replaces files in appDir using the same Restart-Manager-free
// atomic rename-backup-rollback engine used by the full installer.
func ApplyPortableUpdate(cfg PortableUpdateConfig) error {
	logger := OpenLogger(cfg.LogPath)
	defer logger.Close()
	appDir := strings.TrimRight(strings.TrimSpace(cfg.AppDir), `\/`)
	stagingDir := strings.TrimRight(strings.TrimSpace(cfg.StagingDir), `\/`)
	if appDir == "" || stagingDir == "" {
		return errors.New("便携更新缺少 staging 或 app 目录")
	}
	logger.Logf("=== 开始便携版更新 (pid=%d, staging=%s, app=%s, minimized=%v) ===", cfg.WaitPID, stagingDir, appDir, cfg.Minimized)

	// Wait for the launching ldq-remote.exe to exit so handles release cleanly.
	WaitForPIDExit(cfg.WaitPID, 30*time.Second, logger.Logf)

	svcInstalled, wasSvcRunning, _ := ServiceQueryState(ServiceName)
	svcStopped := false
	relaunchDesktop := func() {
		LaunchDesktopViaService(appDir, cfg.Minimized, logger.Logf)
	}

	if svcInstalled && wasSvcRunning {
		logger.Logf("停止运行中的服务 %s", ServiceName)
		if err := StopServiceWait(ServiceName, 20*time.Second); err != nil {
			logger.Logf("停止服务失败: %v（尝试回滚恢复桌面端）", err)
			relaunchDesktop()
			return err
		}
		svcStopped = true
	}

	TerminateProcessesByNames(desktopAppProcess, 8*time.Second, logger.Logf)
	if !wasSvcRunning || svcStopped {
		TerminateProcessesByNames([]string{ServiceExeName}, 5*time.Second, logger.Logf)
		CleanupStaleLDQWebDAVDrives(logger.Logf)
	}

	files, err := CollectRegularFiles(stagingDir)
	if err != nil {
		logger.Logf("扫描更新文件失败: %v", err)
		if svcStopped {
			_ = StartServiceWait(ServiceName, 15*time.Second)
		}
		relaunchDesktop()
		return err
	}

	backupDir := filepath.Join(appDir, fmt.Sprintf(".ldq-backup-%d", time.Now().UnixNano()))
	ops := defaultSwapOps()
	ops.Rename = AtomicMoveFile
	ops.Log = func(msg string) { logger.Logf("%s", msg) }

	swapRes, swapErr := SwapFilesWithRollback(appDir, stagingDir, backupDir, files, nil, 16, 200*time.Millisecond, ops)
	if swapErr != nil {
		logger.Logf("便携更新替换失败，已自动回滚: %v", swapErr)
		CleanupDirOrDefer(backupDir, logger.Logf)
		if svcStopped {
			if sErr := StartServiceWait(ServiceName, 15*time.Second); sErr != nil {
				logger.Logf("回滚启动服务失败: %v", sErr)
			}
		}
		relaunchDesktop()
		return swapErr
	}

	// Clean backup right away (or defer on reboot/next run).
	logger.Logf("便携更新已替换 %d 个文件（备份 %d 个）", len(swapRes.Placed), len(swapRes.BackedUp))
	CleanupDirOrDefer(backupDir, logger.Logf)
	if svcStopped {
		if sErr := StartServiceWait(ServiceName, 15*time.Second); sErr != nil {
			logger.Logf("重启服务 %s 失败: %v", ServiceName, sErr)
		}
	}
	relaunchDesktop()

	// Clean sibling files in temp parent dir (the running updater exe itself will be cleaned on next launch).
	parentTemp := filepath.Dir(stagingDir)
	if strings.HasPrefix(filepath.Base(parentTemp), PortableUpdateTempPrefix) {
		selfExe, _ := os.Executable()
		selfClean := filepath.Clean(selfExe)
		if entries, rErr := os.ReadDir(parentTemp); rErr == nil {
			for _, ent := range entries {
				full := filepath.Join(parentTemp, ent.Name())
				if strings.EqualFold(filepath.Clean(full), selfClean) {
					ScheduleDeleteOnReboot(full)
					continue
				}
				_ = os.RemoveAll(full)
			}
		}
	}
	logger.Logf("=== 便携版更新完成 ===")
	return nil
}

// CopyFileAtomic copies src to dst cleanly using a temp file and AtomicMoveFile.
func CopyFileAtomic(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	tmp := dst + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	syncErr := out.Sync()
	closeErr := out.Close()
	if copyErr != nil || syncErr != nil || closeErr != nil {
		_ = os.Remove(tmp)
		if copyErr != nil {
			return copyErr
		}
		if syncErr != nil {
			return syncErr
		}
		return closeErr
	}
	if err := AtomicMoveFile(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func dirExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

// CleanupStaleLDQWebDAVDrives removes orphaned LDQ loopback WebDAV drive mappings whose
// backing 127.0.0.1:<port> server is no longer listening (e.g. after force-killing
// ldq-remote-service.exe during an upgrade/uninstall), preventing Explorer hangs.
func CleanupStaleLDQWebDAVDrives(logf func(string, ...any)) {
	cmd := exec.Command("net", "use")
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(out), "\n") {
		low := strings.ToLower(line)
		idx := strings.Index(low, "127.0.0.1@")
		if idx < 0 || (!strings.Contains(low, `\ldq-`) && !strings.Contains(low, `/ldq-`)) {
			continue
		}
		drive := ""
		for _, tok := range strings.Fields(line) {
			if len(tok) == 2 && tok[1] == ':' && ((tok[0] >= 'A' && tok[0] <= 'Z') || (tok[0] >= 'a' && tok[0] <= 'z')) {
				drive = strings.ToUpper(tok)
				break
			}
		}
		if drive == "" {
			continue
		}
		rest := low[idx+len("127.0.0.1@"):]
		end := 0
		for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
			end++
		}
		if end == 0 {
			continue
		}
		port, pErr := strconv.Atoi(rest[:end])
		if pErr != nil || port <= 0 || port > 65535 {
			continue
		}
		conn, dErr := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", port), 300*time.Millisecond)
		if dErr == nil {
			_ = conn.Close()
			continue
		}
		del := exec.Command("net", "use", drive, "/delete", "/y")
		del.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
		if _, uErr := del.CombinedOutput(); uErr == nil && logf != nil {
			logf("已清理失效的 LDQ 残留盘符 %s（端口 %d 已关闭）", drive, port)
		}
		mpRoot, oErr := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Explorer\MountPoints2`, registry.ENUMERATE_SUB_KEYS)
		if oErr == nil {
			prefix := fmt.Sprintf("##127.0.0.1@%d#", port)
			if subs, rErr := mpRoot.ReadSubKeyNames(-1); rErr == nil {
				for _, sub := range subs {
					if strings.HasPrefix(strings.ToLower(sub), prefix) && strings.Contains(strings.ToLower(sub), "ldq-") {
						_ = registry.DeleteKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Explorer\MountPoints2\`+sub)
					}
				}
			}
			_ = mpRoot.Close()
		}
	}
}
