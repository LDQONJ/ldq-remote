//go:build windows

package tunnel

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	shell32DLL          = windows.NewLazySystemDLL("shell32.dll")
	procSHChangeNotify  = shell32DLL.NewProc("SHChangeNotify")
)

const (
	shcneUpdateItem      = 0x00002000
	shcneUpdateDir       = 0x00001000
	shcnfPathW           = 0x0005
	mountCreateNoWindow  = 0x08000000
)

func hideMountCmdWindow(cmd *exec.Cmd) *exec.Cmd {
	if cmd != nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: mountCreateNoWindow}
	}
	return cmd
}

func notifyExplorerDriveUpdated(drive string) {
	root := strings.TrimRight(strings.TrimSpace(drive), `\/`) + `\`
	ptr, err := windows.UTF16PtrFromString(root)
	if err != nil {
		return
	}
	_, _, _ = procSHChangeNotify.Call(shcneUpdateItem, shcnfPathW, uintptr(unsafe.Pointer(ptr)), 0)
	_, _, _ = procSHChangeNotify.Call(shcneUpdateDir, shcnfPathW, uintptr(unsafe.Pointer(ptr)), 0)
}

func parseStaleLDQWebDAVPort(netUseOut string) (int, bool) {
	low := strings.ToLower(netUseOut)
	idx := strings.Index(low, `127.0.0.1@`)
	if idx < 0 || (!strings.Contains(low, `\ldq-`) && !strings.Contains(low, `/ldq-`)) {
		return 0, false
	}
	rest := low[idx+len(`127.0.0.1@`):]
	end := 0
	for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
		end++
	}
	if end == 0 {
		return 0, false
	}
	port, err := strconv.Atoi(rest[:end])
	if err != nil || port <= 0 || port > 65535 {
		return 0, false
	}
	return port, true
}

func reclaimStaleLDQDrive(drive string) {
	out, err := hideMountCmdWindow(exec.Command("net", "use", drive)).CombinedOutput()
	if err != nil {
		return
	}
	port, ok := parseStaleLDQWebDAVPort(string(out))
	if !ok {
		return
	}
	// Only reclaim when the loopback WebDAV server on that port is no longer listening.
	conn, dErr := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", port), 300*time.Millisecond)
	if dErr == nil {
		_ = conn.Close()
		return
	}
	log.Printf("[mount] 检测到盘符 %s 为已失效的 LDQ 残留映射（端口 %d 已关闭），正在自动回收...", drive, port)
	_ = unmountWindowsDrive(drive)
}

type HeadlessMountManager struct{}

func NewHeadlessMountManager(_ string, _ func() ServiceConfig) *HeadlessMountManager {
	return &HeadlessMountManager{}
}

func (m *HeadlessMountManager) SetTunnelPool(_ *HeadlessTunnelPool) {}
func (m *HeadlessMountManager) StartAutoMounts()                    {}
func (m *HeadlessMountManager) StopPeer(_ string)                   {}
func (m *HeadlessMountManager) SyncPeer(_ HeadlessPeerProfile)      {}
func (m *HeadlessMountManager) Statuses() []HeadlessMountStatus     { return nil }
func (m *HeadlessMountManager) Close()                              {}

func (m *HeadlessMountManager) HandleMountOp(_ HeadlessMountOpRequest) ([]HeadlessMountStatus, error) {
	return nil, errors.New("Windows 暂不支持后台挂载托管，请直接运行 `ldq mount <设备> [盘符]`（零驱动 WebDAV 前台挂载）")
}

func normalizeWindowsDriveLetter(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		mask, err := windows.GetLogicalDrives()
		if err != nil {
			return "", fmt.Errorf("枚举本机可用盘符失败: %w", err)
		}
		for ch := 'Z'; ch >= 'D'; ch-- {
			bit := uint32(1) << uint(ch-'A')
			if (mask & bit) == 0 {
				return fmt.Sprintf("%c:", ch), nil
			}
		}
		return "", errors.New("未找到空闲盘符 (D: ~ Z: 均已被占用)")
	}
	s = strings.TrimRight(s, `\/`)
	if len(s) == 1 && isASCIILetter(s[0]) {
		return strings.ToUpper(s) + ":", nil
	}
	if len(s) == 2 && isASCIILetter(s[0]) && s[1] == ':' {
		return strings.ToUpper(s[:1]) + ":", nil
	}
	return "", fmt.Errorf("Windows 挂载目标请指定盘符（如 Z:），或留空自动选择空闲盘符；当前值: %q", raw)
}

func escapeWebDAVURLPath(rawPrefix string) string {
	parts := strings.Split(strings.Trim(rawPrefix, "/"), "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return "/" + strings.Join(parts, "/")
}

func windowsMountPoints2KeyNames(port int, prefix string) []string {
	seg := strings.ReplaceAll(strings.Trim(strings.TrimSpace(prefix), `/\`), "/", "#")
	return []string{
		fmt.Sprintf(`##127.0.0.1@%d#%s`, port, seg),
		fmt.Sprintf(`##127.0.0.1@%d#DavWWWRoot#%s`, port, seg),
	}
}

func formatWindowsDriveLabel(peerName string) string {
	name := strings.TrimSpace(peerName)
	if name == "" {
		return "LDQ远程磁盘"
	}
	return "LDQ远程磁盘-" + name
}

func setWindowsWebDAVDriveLabel(port int, prefix, label string) ([]string, error) {
	// Write _LabelFromReg to both Explorer MountPoints2 variants (with and without #DavWWWRoot#).
	names := windowsMountPoints2KeyNames(port, prefix)
	paths := make([]string, 0, len(names))
	var firstErr error
	for _, n := range names {
		full := `Software\Microsoft\Windows\CurrentVersion\Explorer\MountPoints2\` + n
		k, _, err := registry.CreateKey(registry.CURRENT_USER, full, registry.SET_VALUE)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if sErr := k.SetStringValue("_LabelFromReg", label); sErr != nil && firstErr == nil {
			firstErr = sErr
		}
		_ = k.Close()
		paths = append(paths, full)
	}
	return paths, firstErr
}

func removeWindowsWebDAVDriveLabels(fullPaths []string) {
	for _, fullPath := range fullPaths {
		if strings.TrimSpace(fullPath) != "" {
			_ = registry.DeleteKey(registry.CURRENT_USER, fullPath)
		}
	}
}

func checkWindowsWebDAVFileSizeLimit() (uint64, bool) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Services\WebClient\Parameters`, registry.QUERY_VALUE)
	if err != nil {
		return 0, false
	}
	defer k.Close()
	val, _, err := k.GetIntegerValue("FileSizeLimitInBytes")
	if err != nil {
		return 0, false
	}
	return val, true
}

func unmountWindowsDrive(drive string) error {
	d := strings.TrimRight(strings.TrimSpace(drive), `\/`)
	if d == "" {
		return errors.New("请指定要卸载的盘符（如 Z:）")
	}
	cmd := hideMountCmdWindow(exec.Command("net", "use", d, "/delete", "/y"))
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.Join(strings.Fields(string(out)), " ")
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("卸载盘符 %s 失败: %s", d, msg)
	}
	return nil
}

// RunForegroundRemoteMount mounts the remote peer filesystem on Windows as a drive letter.
// It prefers WinFsp (native FUSE via pure-Go cgofuse) when installed, and gracefully falls
// back to a zero-driver loopback-only WebDAV server when WinFsp is unavailable.
func RunForegroundRemoteMount(ctx context.Context, opts ForegroundMountOptions) error {
	drive, err := normalizeWindowsDriveLetter(opts.MountPoint)
	if err != nil {
		return err
	}
	reclaimStaleLDQDrive(drive)

	core, provider, diskCache, roots, err := initRemoteMountCore(ctx, opts)
	if err != nil {
		return err
	}
	defer provider.Close()
	defer diskCache.Close()

	if DetectWinFsp().Installed {
		wErr := mountWinFspCore(ctx, core, roots, drive, opts)
		if !errors.Is(wErr, errWinFspUnavailable) {
			return wErr
		}
		log.Printf("[mount] 提示: WinFsp DLL 加载失败（%v），已自动降级为零驱动 WebDAV 挂载。", wErr)
	}

	return mountWebDAVCore(ctx, core, roots, drive, opts)
}

func mountWebDAVCore(ctx context.Context, core *ldqMountCore, roots FileRootsResponse, drive string, opts ForegroundMountOptions) error {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("启动本地回环 WebDAV 服务失败: %w", err)
	}
	label := formatWindowsDriveLabel(core.peerName)
	prefix := generateWebDAVSharePrefix(label)
	srv := &http.Server{
		Handler:           newLocalWebDAVHandler(core, prefix),
		ReadHeaderTimeout: 10 * time.Second,
	}
	srvErrCh := make(chan error, 1)
	go func() {
		srvErrCh <- srv.Serve(ln)
	}()
	defer func() {
		sCtx, sCancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = srv.Shutdown(sCtx)
		sCancel()
		_ = ln.Close()
	}()

	tcpAddr := ln.Addr().(*net.TCPAddr)
	shareURL := fmt.Sprintf("http://127.0.0.1:%d%s", tcpAddr.Port, escapeWebDAVURLPath(prefix))

	// Pre-populate Explorer's per-user MountPoints2 labels before `net use` so the drive shows
	// "LDQ远程磁盘-<设备名称>" without the \\127.0.0.1@port suffix.
	labelKeyPaths, labelErr := setWindowsWebDAVDriveLabel(tcpAddr.Port, prefix, label)
	if labelErr != nil {
		log.Printf("[mount] 提示: 设置盘符显示名称失败: %v", labelErr)
	} else {
		defer removeWindowsWebDAVDriveLabels(labelKeyPaths)
	}

	mountCmd := hideMountCmdWindow(exec.CommandContext(ctx, "net", "use", drive, shareURL, "/persistent:no"))
	out, mErr := mountCmd.CombinedOutput()
	if mErr != nil {
		msg := strings.Join(strings.Fields(string(out)), " ")
		if msg == "" {
			msg = mErr.Error()
		}
		return fmt.Errorf("挂载盘符 %s 失败: %s（若提示系统错误 67/1231，请确认 Windows WebClient 服务未被禁用，或以管理员执行 `sc config webclient start= demand && net start webclient`）", drive, msg)
	}
	notifyExplorerDriveUpdated(drive)

	if limit, ok := checkWindowsWebDAVFileSizeLimit(); ok && limit > 0 && limit < 4*1024*1024*1024 {
		log.Printf("[mount] 提示: 当前 Windows WebClient 单文件缓存上限为 %.0f MB；安装 WinFsp 后将自动切换为原生挂载并解除此限制。", float64(limit)/1_000_000)
	}

	if opts.OnReady != nil {
		var drives []string
		for _, d := range core.mapper.DriveEntriesFromRoots(roots) {
			drives = append(drives, d.Name)
		}
		opts.OnReady(ForegroundMountReadyInfo{
			PeerName:   core.peerName,
			MountPoint: drive,
			RemoteOS:   roots.OS,
			RemoteRoot: core.mapper.DisplayRoot(),
			Backend:    "webdav",
			ReadOnly:   opts.ReadOnly,
			Drives:     drives,
		})
	}

	select {
	case <-ctx.Done():
		if opts.OnUnmounting != nil {
			opts.OnUnmounting()
		}
		if uErr := unmountWindowsDrive(drive); uErr != nil {
			log.Printf("[mount] ⚠️ %s", formatMountSingleLineError(uErr))
		}
		if opts.OnUnmounted != nil {
			opts.OnUnmounted(false)
		}
		return nil
	case sErr := <-srvErrCh:
		_ = unmountWindowsDrive(drive)
		if sErr != nil && !errors.Is(sErr, http.ErrServerClosed) {
			return sErr
		}
		return nil
	}
}
