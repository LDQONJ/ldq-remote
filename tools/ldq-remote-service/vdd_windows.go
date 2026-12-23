//go:build windows

package tunnel

import (
	"crypto/sha1"
	"crypto/x509"
	"encoding/xml"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	parsecVddHardwareID  = `Root\Parsec\VDA`
	mttVddHardwareID     = `Root\MttVDD`
	mttVddAltHardwareID  = `MttVDD`
	vddDisplayClassGUID  = "4D36E968-E325-11CE-BFC1-08002BE10318"
	mttVddInfFileName    = "MttVDD.inf"
	mttVddCatFileName    = "mttvdd.cat"
	mttVddDllFileName    = "MttVDD.dll"
	mttVddSettingsDir    = `C:\VirtualDisplayDriver`
	mttVddSettingsPath   = `C:\VirtualDisplayDriver\vdd_settings.xml`

	vddKindParsec = "ParsecVDA"
	vddKindMtt    = "MttVDD"

	certQueryObjectFile                = 1
	certQueryContentFlagPKCS7Signed    = 1 << 8
	certQueryContentFlagPKCS7SignedEmb = 1 << 10
	certQueryFormatFlagBinary          = 1 << 1
	certStoreProvSystemW               = 10
	certSystemStoreLocalMachine        = 0x00020000
	certStoreAddUseExisting            = 2
	installFlagForce                   = 0x00000001
)

var (
	cfgmgr32DLL                            = windows.NewLazySystemDLL("cfgmgr32.dll")
	procCMGetDevNodeStatus                 = cfgmgr32DLL.NewProc("CM_Get_DevNode_Status")
	crypt32DLL                             = windows.NewLazySystemDLL("crypt32.dll")
	procCryptQueryObject                   = crypt32DLL.NewProc("CryptQueryObject")
	newdevDLL                              = windows.NewLazySystemDLL("newdev.dll")
	procUpdateDriverForPlugAndPlayDevicesW = newdevDLL.NewProc("UpdateDriverForPlugAndPlayDevicesW")

	// embeddedArm64VddExtractor is registered by vdd_assets_arm64.go on windows/arm64 builds.
	embeddedArm64VddExtractor func() (dir string, cleanup func(), err error)
)

type CustomVddMode struct {
	Width  uint32
	Height uint32
	Hz     uint32
}

type vddDeviceInfo struct {
	Kind       string
	Friendly   string
	InstanceID string
	StatusText string
	HardwareID string
	HasDriver  bool
}

type catalogCertInfo struct {
	Subject    string
	Thumbprint string
	IsCA       bool
	Raw        []byte
}

// DefaultCustomVddModes pre-populates standard desktop resolutions and refresh rates
// into HKLM\SOFTWARE\Parsec\vdd (max 5 custom slots supported by ParsecVDA v0.45).
func DefaultCustomVddModes() []CustomVddMode {
	return []CustomVddMode{
		{Width: 3840, Height: 2160, Hz: 60},
		{Width: 2560, Height: 1440, Hz: 120},
		{Width: 1920, Height: 1200, Hz: 120},
		{Width: 1920, Height: 1080, Hz: 120},
		{Width: 1280, Height: 720, Hz: 120},
	}
}

// DefaultCustomMttVddModes lists standard resolutions injected into MttVDD's vdd_settings.xml.
func DefaultCustomMttVddModes() []CustomVddMode {
	return []CustomVddMode{
		{Width: 3840, Height: 2160, Hz: 60},
		{Width: 2560, Height: 1440, Hz: 60},
		{Width: 1920, Height: 1200, Hz: 60},
		{Width: 1920, Height: 1080, Hz: 60},
		{Width: 1280, Height: 720, Hz: 60},
	}
}

func resolveVddAssetDir() (string, error) {
	candidates := []string{}
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), "vdd"))
	}
	candidates = append(candidates,
		filepath.Join("vdd"),
		filepath.Join("assets", "vdd"),
		filepath.Join("build", "stage", "windows-"+runtime.GOARCH, "vdd"),
		filepath.Join("dist", "windows-"+runtime.GOARCH, "vdd"),
		filepath.Join("tools", "ldq-remote-service", "assets", "vdd"),
	)
	for _, dir := range candidates {
		inf := filepath.Join(dir, "driver", "mm.inf")
		nef := filepath.Join(dir, "nefconw.exe")
		if _, err1 := os.Stat(inf); err1 == nil {
			if _, err2 := os.Stat(nef); err2 == nil {
				return filepath.Abs(dir)
			}
		}
	}
	return "", fmt.Errorf("未找到虚拟屏驱动安装包 (缺少 vdd/nefconw.exe 与 vdd/driver/mm.inf)")
}

func resolveMttVddAssetDir() (string, func(), error) {
	candidates := []string{}
	if exe, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(exeDir, "vdd"),
			filepath.Join(exeDir, "vdd-arm64"),
		)
	}
	candidates = append(candidates,
		filepath.Join("vdd"),
		filepath.Join("vdd-arm64"),
		filepath.Join("assets", "vdd-arm64"),
		filepath.Join("build", "stage", "windows-arm64", "vdd"),
		filepath.Join("dist", "windows-arm64", "vdd"),
		filepath.Join("tools", "ldq-remote-service", "assets", "vdd-arm64"),
	)
	for _, dir := range candidates {
		inf := filepath.Join(dir, mttVddInfFileName)
		dll := filepath.Join(dir, mttVddDllFileName)
		cat := filepath.Join(dir, mttVddCatFileName)
		if _, err1 := os.Stat(inf); err1 == nil {
			if _, err2 := os.Stat(dll); err2 == nil {
				if _, err3 := os.Stat(cat); err3 == nil {
					absDir, absErr := filepath.Abs(dir)
					if absErr == nil {
						return absDir, func() {}, nil
					}
				}
			}
		}
	}
	if embeddedArm64VddExtractor != nil {
		return embeddedArm64VddExtractor()
	}
	return "", nil, fmt.Errorf("未找到 ARM64 虚拟屏驱动安装包 (缺少 %s / %s)", mttVddInfFileName, mttVddDllFileName)
}

func WriteCustomParsecVddModes(modes []CustomVddMode) error {
	base, _, err := registry.CreateKey(registry.LOCAL_MACHINE, `SOFTWARE\Parsec\vdd`, registry.ALL_ACCESS)
	if err != nil {
		return wrapAdminPrivilegeError("写入 Parsec VDD 自定义分辨率注册表失败", err)
	}
	defer base.Close()

	for i := 0; i < 5; i++ {
		subName := fmt.Sprintf("%d", i)
		if i >= len(modes) {
			_ = registry.DeleteKey(base, subName)
			continue
		}
		k, _, kErr := registry.CreateKey(base, subName, registry.SET_VALUE)
		if kErr != nil {
			return kErr
		}
		_ = k.SetDWordValue("width", modes[i].Width)
		_ = k.SetDWordValue("height", modes[i].Height)
		_ = k.SetDWordValue("hz", modes[i].Hz)
		_ = k.Close()
	}
	return nil
}

func configureParsecPreferredGPU() bool {
	// Prefer NVIDIA GPU (0x10DE) on hybrid/multi-GPU hosts so NVENC DXGI duplication works zero-copy.
	hasNvidia := false
	clsKey, clsErr := registry.OpenKey(
		registry.LOCAL_MACHINE,
		`SYSTEM\CurrentControlSet\Control\Class\{4d36e968-e325-11ce-bfc1-08002be10318}`,
		registry.ENUMERATE_SUB_KEYS,
	)
	if clsErr == nil {
		if names, err := clsKey.ReadSubKeyNames(-1); err == nil {
			for _, name := range names {
				sub, sErr := registry.OpenKey(clsKey, name, registry.QUERY_VALUE)
				if sErr != nil {
					continue
				}
				prov, _, _ := sub.GetStringValue("ProviderName")
				desc, _, _ := sub.GetStringValue("DriverDesc")
				_ = sub.Close()
				if strings.Contains(strings.ToUpper(prov), "NVIDIA") || strings.Contains(strings.ToUpper(desc), "NVIDIA") {
					hasNvidia = true
					break
				}
			}
		}
		_ = clsKey.Close()
	}
	if !hasNvidia {
		return false
	}

	k, _, err := registry.CreateKey(
		registry.LOCAL_MACHINE,
		`SOFTWARE\Microsoft\Windows NT\CurrentVersion\WUDF\Services\ParsecVDA\Parameters`,
		registry.SET_VALUE|registry.QUERY_VALUE,
	)
	if err != nil {
		return false
	}
	defer k.Close()

	_ = k.SetDWordValue("DisablePreferredRenderAdapterChange", 0)
	_ = k.SetDWordValue("PreferredRenderAdapterVendorId", 0x10DE)
	return true
}

func InstallVDD() error {
	if runtime.GOARCH == "arm64" {
		return InstallMttVDD()
	}
	return installParsecVDD()
}

func UninstallVDD() error {
	installed, _ := QueryVDDStatus()
	devices, err := enumerateVddDevices(false)
	hasMtt := false
	hasParsec := false
	if err == nil {
		for _, d := range devices {
			switch d.Kind {
			case vddKindMtt:
				hasMtt = true
			case vddKindParsec:
				hasParsec = true
			}
		}
	}
	if hasMtt && !hasParsec {
		return UninstallMttVDD()
	}
	if hasParsec {
		return uninstallParsecVDD()
	}
	if runtime.GOARCH == "arm64" || (!installed && runtime.GOARCH != "amd64") {
		return UninstallMttVDD()
	}
	return uninstallParsecVDD()
}

func formatVddDeviceSummary(prefix string, dev vddDeviceInfo) string {
	if dev.Friendly != "" || dev.InstanceID != "" {
		return fmt.Sprintf("%s (%s | %s)", prefix, dev.Friendly, dev.InstanceID)
	}
	return prefix
}

func QueryVDDStatus() (installed bool, detail string) {
	devices, err := enumerateVddDevices(true)
	if err != nil {
		return false, fmt.Sprintf("查询失败: %v", err)
	}
	var bound []vddDeviceInfo
	for _, dev := range devices {
		if dev.HasDriver {
			if dev.StatusText == "OK" {
				return true, formatVddDeviceSummary(dev.StatusText, dev)
			}
			bound = append(bound, dev)
		}
	}

	// Detect pending reboot states (CM_PROB_NEED_RESTART) on both present and offline display nodes.
	allDevices, allErr := enumerateVddDevices(false)
	if allErr == nil {
		for _, dev := range allDevices {
			if dev.StatusText == "NeedRestart" {
				return false, formatVddDeviceSummary("需要重启生效", dev)
			}
		}
	}

	if len(bound) == 0 {
		return false, "未安装"
	}
	chosen := bound[0]
	return true, formatVddDeviceSummary(chosen.StatusText, chosen)
}

func InstallParsecVDD() error {
	return InstallVDD()
}

func UninstallParsecVDD() error {
	return UninstallVDD()
}

func QueryParsecVDDStatus() (installed bool, detail string) {
	return QueryVDDStatus()
}

func cmdExitCode(err error) int {
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	return -1
}

func formatParsecVddCmdError(prefix, out string, err error) error {
	if isVddRebootRequiredSignal(cmdExitCode(err), out, err) {
		trimmed := strings.TrimSpace(out)
		if strings.Contains(strings.ToLower(trimmed), "no reboot pending") {
			return fmt.Errorf("%w: 系统当前存在未完成的驱动/设备更改等待重启，请先重启电脑以释放旧状态", ErrVddRebootRequired)
		}
		return fmt.Errorf("%w: 驱动已写入，需要重启电脑完成设备初始化", ErrVddRebootRequired)
	}
	if strings.TrimSpace(out) != "" {
		return wrapAdminPrivilegeError(prefix+": "+strings.TrimSpace(out), err)
	}
	return wrapAdminPrivilegeError(prefix, err)
}

func installParsecVDD() error {
	vddDir, err := resolveVddAssetDir()
	if err != nil {
		return err
	}
	if err := WriteCustomParsecVddModes(DefaultCustomVddModes()); err != nil {
		return err
	}

	if allNodes, enumErr := enumerateVddDevices(false); enumErr == nil {
		for _, node := range allNodes {
			if node.Kind == vddKindParsec && node.StatusText == "NeedRestart" {
				return fmt.Errorf("%w: %s", ErrVddRebootRequired, formatVddDeviceSummary("Parsec 虚拟显示器设备等待重启", node))
			}
		}
	}

	nefconw := filepath.Join(vddDir, "nefconw.exe")
	infPath := filepath.Join(vddDir, "driver", "mm.inf")

	existingRootNodes, _ := enumerateRootVddDevices(vddKindParsec)
	if len(existingRootNodes) > 0 {
		_ = runHiddenCmd(vddDir, nefconw, "--remove-device-node", "--hardware-id", parsecVddHardwareID, "--class-guid", vddDisplayClassGUID)
	}
	if out, cErr := runHiddenCmdOut(vddDir, nefconw, "--create-device-node", "--class-name", "Display", "--class-guid", vddDisplayClassGUID, "--hardware-id", parsecVddHardwareID); cErr != nil {
		return formatParsecVddCmdError("创建虚拟显示设备节点失败", out, cErr)
	}
	if out, iErr := runHiddenCmdOut(vddDir, nefconw, "--install-driver", "--inf-path", infPath); iErr != nil {
		if isVddRebootRequiredSignal(cmdExitCode(iErr), out, iErr) {
			_ = configureParsecPreferredGPU()
		}
		return formatParsecVddCmdError("安装 Parsec 虚拟显示驱动失败", out, iErr)
	} else if isVddRebootRequiredSignal(0, out, nil) {
		_ = configureParsecPreferredGPU()
		return fmt.Errorf("%w: Parsec 虚拟显示驱动已写入，需重启电脑以完成设备初始化", ErrVddRebootRequired)
	}

	if configureParsecPreferredGPU() {
		// Apply DisablePreferredRenderAdapterChange=0 via gentle DICS_PROPCHANGE without tearing down or re-running mm.inf.
		_ = restartMatchingDisplayNodes(vddKindParsec)
	}

	installed, detail := QueryVDDStatus()
	if !installed {
		if isVddRebootRequiredSignal(-1, detail, nil) || strings.Contains(detail, "需要重启") {
			return fmt.Errorf("%w: %s", ErrVddRebootRequired, detail)
		}
		return fmt.Errorf("Parsec 虚拟显示驱动已安装，但系统尚未就绪 (%s)", detail)
	}
	log.Printf("[vdd] ✅ Parsec 虚拟显示驱动安装完成 (状态: %s)", detail)
	return nil
}

func uninstallParsecVDD() error {
	vddDir, err := resolveVddAssetDir()
	if err != nil {
		return err
	}
	nefconw := filepath.Join(vddDir, "nefconw.exe")
	infPath := filepath.Join(vddDir, "driver", "mm.inf")
	_ = RestorePhysicalDisplaysViaStreamer()
	out1, err1 := runHiddenCmdOut(vddDir, nefconw, "--remove-device-node", "--hardware-id", parsecVddHardwareID, "--class-guid", vddDisplayClassGUID)
	out2, err2 := runHiddenCmdOut(vddDir, nefconw, "--uninstall-driver", "--inf-path", infPath)
	if isVddRebootRequiredSignal(cmdExitCode(err1), out1, err1) || isVddRebootRequiredSignal(cmdExitCode(err2), out2, err2) {
		log.Printf("[vdd] Parsec 虚拟显示驱动已标记卸载，部分变更将在重启后生效")
		return nil
	}
	if err1 != nil && err2 != nil {
		return fmt.Errorf("卸载虚拟显示驱动失败: %s / %s", strings.TrimSpace(out1), strings.TrimSpace(out2))
	}
	return nil
}

func InstallMttVDD() error {
	vddDir, cleanup, err := resolveMttVddAssetDir()
	if err != nil {
		return err
	}
	if cleanup != nil {
		defer cleanup()
	}

	templateXML := filepath.Join(vddDir, "vdd_settings.xml")
	if err := ensureMttVddSettingsFile(templateXML, mttVddSettingsPath, DefaultCustomMttVddModes()); err != nil {
		return wrapAdminPrivilegeError("初始化 C:\\VirtualDisplayDriver\\vdd_settings.xml 失败", err)
	}

	catPath := filepath.Join(vddDir, mttVddCatFileName)
	if err := trustCatalogPublisher(catPath); err != nil {
		return wrapAdminPrivilegeError("导入 MttVDD 驱动签名证书失败", err)
	}

	infPath := filepath.Join(vddDir, mttVddInfFileName)
	preStagedOems := findInstalledMttVddOemInfPaths()
	existedBefore, err := ensureSingleRootMttVddNode()
	if err != nil {
		return wrapAdminPrivilegeError("创建 MttVDD 虚拟显示设备节点失败", err)
	}
	cleanupOrphanNodes := func() {
		_ = removeUnboundMttVddNodes()
	}

	bound := false
	needsReboot := false
	for _, oemInfPath := range preStagedOems {
		reqReboot, uErr := updateDriverForPlugAndPlayDevices(mttVddHardwareID, oemInfPath)
		if uErr == nil {
			bound = true
			if reqReboot {
				needsReboot = true
			}
			break
		}
	}

	if !bound {
		out1, pnpErr := runHiddenCmdOut(vddDir, pnputilExePath(), "/add-driver", infPath)
		if pnpErr != nil && !strings.Contains(strings.ToLower(out1), "already exists") {
			log.Printf("[vdd] pnputil /add-driver pre-stage output: %s (%v)", strings.TrimSpace(out1), pnpErr)
		}
		reqReboot, err := updateDriverForPlugAndPlayDevices(mttVddHardwareID, infPath)
		if err == nil {
			if reqReboot {
				needsReboot = true
			}
		} else {
			out2, err2 := runHiddenCmdOut(vddDir, pnputilExePath(), "/add-driver", infPath, "/install")
			if err2 != nil {
				if isVddRebootRequiredSignal(cmdExitCode(err2), out2, err2) {
					needsReboot = true
				} else {
					cleanupOrphanNodes()
					combinedOut := strings.TrimSpace(out2)
					if combinedOut == "" {
						combinedOut = strings.TrimSpace(out1)
					}
					return formatMttVddInstallError(combinedOut, err2, err)
				}
			} else if isVddRebootRequiredSignal(0, out2, nil) {
				needsReboot = true
			}
		}
	}

	_ = deduplicateMttVddNodes()
	if existedBefore && !needsReboot {
		_ = restartMatchingDisplayNodes(vddKindMtt)
	}

	installed, detail := QueryVDDStatus()
	if !installed {
		if needsReboot || strings.Contains(detail, "需要重启") || strings.Contains(detail, "NeedRestart") {
			return fmt.Errorf("%w: %s", ErrVddRebootRequired, detail)
		}
		cleanupOrphanNodes()
		return fmt.Errorf("MttVDD 驱动已写入，但系统尚未枚举到虚拟显示设备 (%s)", detail)
	}
	if needsReboot {
		return fmt.Errorf("%w: %s", ErrVddRebootRequired, detail)
	}
	log.Printf("[vdd] ✅ ARM64 MttVDD 虚拟显示驱动安装/更新完成: %s", detail)
	return nil
}

func findInstalledMttVddOemInfPaths() []string {
	out, err := runHiddenCmdOut("", pnputilExePath(), "/enum-drivers", "/class", "Display")
	if err != nil {
		return nil
	}
	sysRoot := os.Getenv("SystemRoot")
	if sysRoot == "" {
		sysRoot = `C:\Windows`
	}
	infDir := filepath.Join(sysRoot, "INF")
	var paths []string
	for _, oemInf := range parsePnputilOemInfForOriginalNames(out, mttVddInfFileName) {
		p := filepath.Join(infDir, oemInf)
		if _, statErr := os.Stat(p); statErr == nil {
			paths = append(paths, p)
		}
	}
	return paths
}

func isDriverSignatureEnforcementError(text string) bool {
	lower := strings.ToLower(text)
	for _, marker := range []string{
		"3758096963",
		"0xe0000243",
		"e0000243",
		"0xe0000242",
		"e0000242",
		"0x800b0109",
		"800b0109",
		"authenticode",
		"not established as trusted",
		"code integrity",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func formatMttVddInstallError(cmdOut string, cmdErr, apiErr error) error {
	combined := cmdOut
	if cmdErr != nil {
		combined += " " + cmdErr.Error()
	}
	if apiErr != nil {
		combined += " " + apiErr.Error()
	}
	if isVddRebootRequiredSignal(cmdExitCode(cmdErr), combined, cmdErr) || isVddRebootRequiredSignal(-1, combined, apiErr) {
		return fmt.Errorf("%w: 系统存在待完成的驱动更改，请先重启电脑后再重试", ErrVddRebootRequired)
	}
	if isDriverSignatureEnforcementError(combined) {
		return fmt.Errorf(
			"Windows 11 ARM64 系统默认开启驱动强制签名，拦截了开源 MttVDD (SignPath 非微软 WHQL 签名，0xE0000243)。" +
				"请先按住 Shift 点击系统「重启」→「疑难解答」→「高级选项」→「启动设置」→「重启」后按 F7 选择「禁用驱动程序强制签名」" +
				"（若未开启安全启动，也可在管理员终端运行 `bcdedit /set testsigning on` 后重启，装完后再改回 `off`），" +
				"进入系统后再点一次「安装 / 修复驱动」即可成功写入 DriverStore；之后恢复正常启动仍可长期使用",
		)
	}
	primaryErr := cmdErr
	if primaryErr == nil {
		primaryErr = apiErr
	}
	msg := "安装 ARM64 MttVDD 虚拟显示驱动失败"
	if strings.TrimSpace(cmdOut) != "" {
		msg += ": " + strings.TrimSpace(cmdOut)
	}
	return wrapAdminPrivilegeError(msg, primaryErr)
}

func UninstallMttVDD() error {
	_ = RestorePhysicalDisplaysViaStreamer()
	removeErr := removeMatchingDisplayNodes(vddKindMtt)

	out, enumErr := runHiddenCmdOut("", pnputilExePath(), "/enum-drivers", "/class", "Display")
	var delErr error
	if enumErr == nil {
		for _, oemInf := range parsePnputilOemInfForOriginalNames(out, mttVddInfFileName) {
			delOut, dErr := runHiddenCmdOut("", pnputilExePath(), "/delete-driver", oemInf, "/uninstall", "/force")
			if dErr != nil && delErr == nil {
				delErr = fmt.Errorf("%s: %w", strings.TrimSpace(delOut), dErr)
			}
		}
	}
	if removeErr != nil && delErr != nil {
		return wrapAdminPrivilegeError("卸载 ARM64 MttVDD 虚拟显示驱动失败", removeErr)
	}
	if removeErr != nil {
		return wrapAdminPrivilegeError("移除 MttVDD 设备节点失败", removeErr)
	}
	if delErr != nil {
		return wrapAdminPrivilegeError("清理 MttVDD 驱动包失败", delErr)
	}
	return nil
}

func pnputilExePath() string {
	sysRoot := os.Getenv("SystemRoot")
	if sysRoot == "" {
		sysRoot = `C:\Windows`
	}
	candidate := filepath.Join(sysRoot, "System32", "pnputil.exe")
	if _, err := os.Stat(candidate); err == nil {
		return candidate
	}
	return "pnputil.exe"
}

func ensureMttVddSettingsFile(templatePath, targetPath string, modes []CustomVddMode) error {
	targetDir := filepath.Dir(targetPath)
	if err := os.MkdirAll(targetDir, 0755); err != nil {
		return err
	}

	var raw []byte
	existing, err := os.ReadFile(targetPath)
	if err == nil && len(strings.TrimSpace(string(existing))) > 0 {
		raw = existing
	} else {
		tpl, tplErr := os.ReadFile(templatePath)
		if tplErr != nil {
			raw = []byte(defaultMinimalMttVddSettingsXML)
		} else {
			raw = tpl
		}
	}

	merged, modified := mergeMttVddSettingsXML(string(raw), modes)
	if !modified && err == nil {
		return nil
	}
	return os.WriteFile(targetPath, []byte(merged), 0644)
}

const defaultMinimalMttVddSettingsXML = `<?xml version='1.0' encoding='utf-8'?>
<vdd_settings>
    <monitors>
        <count>1</count>
    </monitors>
    <gpu>
        <friendlyname>default</friendlyname>
    </gpu>
    <global>
        <g_refresh_rate>60</g_refresh_rate>
        <g_refresh_rate>90</g_refresh_rate>
        <g_refresh_rate>120</g_refresh_rate>
    </global>
    <resolutions>
        <resolution>
            <width>1920</width>
            <height>1080</height>
            <refresh_rate>60</refresh_rate>
        </resolution>
        <resolution>
            <width>2560</width>
            <height>1440</height>
            <refresh_rate>60</refresh_rate>
        </resolution>
    </resolutions>
</vdd_settings>
`

type mttXmlResolutionNode struct {
	Width       uint32 `xml:"width"`
	Height      uint32 `xml:"height"`
	RefreshRate uint32 `xml:"refresh_rate"`
}

func mergeMttVddSettingsXML(xmlContent string, modes []CustomVddMode) (string, bool) {
	if strings.TrimSpace(xmlContent) == "" {
		xmlContent = defaultMinimalMttVddSettingsXML
	}
	existing := make(map[[2]uint32]bool)
	dec := xml.NewDecoder(strings.NewReader(xmlContent))
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		if se, ok := tok.(xml.StartElement); ok && strings.EqualFold(se.Name.Local, "resolution") {
			var item mttXmlResolutionNode
			if dec.DecodeElement(&item, &se) == nil && item.Width > 0 && item.Height > 0 {
				existing[[2]uint32{item.Width, item.Height}] = true
			}
		}
	}

	var missing []CustomVddMode
	for _, m := range modes {
		if m.Width < 320 || m.Height < 240 {
			continue
		}
		key := [2]uint32{m.Width, m.Height}
		if existing[key] {
			continue
		}
		existing[key] = true
		missing = append(missing, m)
	}
	if len(missing) == 0 {
		return xmlContent, false
	}

	eol := "\n"
	if strings.Contains(xmlContent, "\r\n") {
		eol = "\r\n"
	}

	var ins strings.Builder
	for _, m := range missing {
		hz := m.Hz
		if hz == 0 {
			hz = 60
		}
		fmt.Fprintf(&ins, "        <resolution>%s            <width>%d</width>%s            <height>%d</height>%s            <refresh_rate>%d</refresh_rate>%s        </resolution>%s",
			eol, m.Width, eol, m.Height, eol, hz, eol, eol)
	}

	lower := strings.ToLower(xmlContent)
	if idx := strings.Index(lower, "</resolutions>"); idx >= 0 {
		prefix := xmlContent[:idx]
		if len(prefix) > 0 && prefix[len(prefix)-1] != '\n' {
			prefix += eol
		}
		return prefix + ins.String() + xmlContent[idx:], true
	}
	if idx := strings.Index(lower, "</vdd_settings>"); idx >= 0 {
		block := "    <resolutions>" + eol + ins.String() + "    </resolutions>" + eol
		return xmlContent[:idx] + block + xmlContent[idx:], true
	}
	return xmlContent, false
}

func readCatalogCertificates(catPath string) ([]catalogCertInfo, error) {
	absPath, err := filepath.Abs(catPath)
	if err != nil {
		return nil, err
	}
	pathPtr, err := windows.UTF16PtrFromString(absPath)
	if err != nil {
		return nil, err
	}

	var certStore windows.Handle
	r, _, callErr := procCryptQueryObject.Call(
		certQueryObjectFile,
		uintptr(unsafe.Pointer(pathPtr)),
		certQueryContentFlagPKCS7Signed|certQueryContentFlagPKCS7SignedEmb,
		certQueryFormatFlagBinary,
		0,
		0,
		0,
		0,
		uintptr(unsafe.Pointer(&certStore)),
		0,
		0,
	)
	if r == 0 || certStore == 0 {
		if callErr != nil && callErr != windows.ERROR_SUCCESS {
			return nil, callErr
		}
		return nil, fmt.Errorf("CryptQueryObject failed for %s", absPath)
	}
	defer func() { _ = windows.CertCloseStore(certStore, 0) }()

	var out []catalogCertInfo
	var prev *windows.CertContext
	for {
		ctx, enumErr := windows.CertEnumCertificatesInStore(certStore, prev)
		if enumErr != nil || ctx == nil {
			break
		}
		prev = ctx
		if ctx.EncodedCert == nil || ctx.Length == 0 {
			continue
		}
		raw := append([]byte(nil), unsafe.Slice(ctx.EncodedCert, int(ctx.Length))...)
		parsed, parseErr := x509.ParseCertificate(raw)
		if parseErr != nil {
			continue
		}
		sum := sha1.Sum(raw)
		subj := parsed.Subject.CommonName
		if subj == "" {
			subj = parsed.Subject.String()
		}
		out = append(out, catalogCertInfo{
			Subject:    subj,
			Thumbprint: fmt.Sprintf("%X", sum[:]),
			IsCA:       parsed.IsCA,
			Raw:        raw,
		})
	}
	return out, nil
}

func trustCatalogPublisher(catPath string) error {
	certs, err := readCatalogCertificates(catPath)
	if err != nil {
		return err
	}
	var targets []catalogCertInfo
	for _, c := range certs {
		if !c.IsCA {
			targets = append(targets, c)
		}
	}
	if len(targets) == 0 {
		return fmt.Errorf("未在驱动签名 %s 中找到发布者叶证书", catPath)
	}

	storeName, err := windows.UTF16PtrFromString("TrustedPublisher")
	if err != nil {
		return err
	}
	store, err := windows.CertOpenStore(
		certStoreProvSystemW,
		0,
		0,
		certSystemStoreLocalMachine,
		uintptr(unsafe.Pointer(storeName)),
	)
	if err != nil {
		return err
	}
	defer func() { _ = windows.CertCloseStore(store, 0) }()

	for _, c := range targets {
		ctx, err := windows.CertCreateCertificateContext(
			windows.X509_ASN_ENCODING|windows.PKCS_7_ASN_ENCODING,
			&c.Raw[0],
			uint32(len(c.Raw)),
		)
		if err != nil {
			return err
		}
		addErr := windows.CertAddCertificateContextToStore(store, ctx, certStoreAddUseExisting, nil)
		_ = windows.CertFreeCertificateContext(ctx)
		if addErr != nil {
			return addErr
		}
		log.Printf("[vdd] 已确认驱动签名受信任发布者: %s (Thumbprint=%s)", c.Subject, c.Thumbprint)
	}
	return nil
}

func utf16MultiSzBytes(items ...string) ([]byte, error) {
	var u16 []uint16
	for _, item := range items {
		s := strings.TrimSpace(item)
		if s == "" {
			continue
		}
		part, err := windows.UTF16FromString(s)
		if err != nil {
			return nil, err
		}
		u16 = append(u16, part...)
	}
	if len(u16) == 0 {
		u16 = []uint16{0, 0}
	} else {
		u16 = append(u16, 0)
	}
	buf := make([]byte, len(u16)*2)
	for i, v := range u16 {
		buf[i*2] = byte(v)
		buf[i*2+1] = byte(v >> 8)
	}
	return buf, nil
}

func planMttVddNodes(nodes []vddDeviceInfo) (keepID string, removeIDs []string) {
	seen := make(map[string]bool, len(nodes))
	var bound []vddDeviceInfo
	for _, n := range nodes {
		inst := strings.TrimSpace(n.InstanceID)
		if inst == "" {
			continue
		}
		key := strings.ToUpper(inst)
		if seen[key] {
			continue
		}
		seen[key] = true
		n.InstanceID = inst
		if n.HasDriver {
			bound = append(bound, n)
		} else {
			removeIDs = append(removeIDs, inst)
		}
	}

	if len(bound) > 0 {
		sort.SliceStable(bound, func(i, j int) bool {
			return mttNodePreferenceBetter(bound[i], bound[j])
		})
		keepID = bound[0].InstanceID
		for _, extra := range bound[1:] {
			removeIDs = append(removeIDs, extra.InstanceID)
		}
	}

	sort.Slice(removeIDs, func(i, j int) bool {
		return strings.ToUpper(removeIDs[i]) < strings.ToUpper(removeIDs[j])
	})
	return keepID, removeIDs
}

func mttNodePreferenceBetter(a, b vddDeviceInfo) bool {
	score := func(d vddDeviceInfo) int {
		if !d.HasDriver {
			return 0
		}
		if d.StatusText == "OK" {
			return 3
		}
		if !strings.HasPrefix(d.StatusText, "Error(") {
			return 2
		}
		return 1
	}
	sa, sb := score(a), score(b)
	if sa != sb {
		return sa > sb
	}
	return strings.ToUpper(a.InstanceID) < strings.ToUpper(b.InstanceID)
}

func ensureSingleRootMttVddNode() (existed bool, err error) {
	// Enumerate under Enum\ROOT with DIGCF_ALLCLASSES so failed/NULL-driver nodes
	// (whose ClassGUID Windows cleared after 0xE0000243) are still detected and cleaned up
	// instead of leaving a hidden orphan behind while creating a second ROOT\DISPLAY node.
	nodes, err := enumerateRootVddDevices(vddKindMtt)
	if err != nil {
		return false, err
	}
	keepID, removeIDs := planMttVddNodes(nodes)
	if len(removeIDs) > 0 {
		if rmErr := removeRootVddNodesByID(removeIDs); rmErr != nil {
			return false, fmt.Errorf("清理多余 MttVDD 虚拟显示节点失败 (%s): %w", strings.Join(removeIDs, ", "), rmErr)
		}
	}
	if keepID != "" {
		return true, nil
	}

	classGUID, err := windows.GUIDFromString("{" + vddDisplayClassGUID + "}")
	if err != nil {
		return false, err
	}
	createInfo, err := windows.SetupDiCreateDeviceInfoListEx(&classGUID, 0, "")
	if err != nil {
		return false, err
	}
	defer func() { _ = createInfo.Close() }()

	devData, err := windows.SetupDiCreateDeviceInfo(createInfo, "Display", &classGUID, "", 0, windows.DICD_GENERATE_ID)
	if err != nil {
		return false, err
	}
	hwBuf, err := utf16MultiSzBytes(mttVddHardwareID, mttVddAltHardwareID)
	if err != nil {
		return false, err
	}
	if err := windows.SetupDiSetDeviceRegistryProperty(createInfo, devData, windows.SPDRP_HARDWAREID, hwBuf); err != nil {
		return false, err
	}
	if err := windows.SetupDiCallClassInstaller(windows.DIF_REGISTERDEVICE, createInfo, devData); err != nil {
		return false, err
	}
	return false, nil
}

func deduplicateMttVddNodes() error {
	nodes, err := enumerateRootVddDevices(vddKindMtt)
	if err != nil {
		return err
	}
	_, removeIDs := planMttVddNodes(nodes)
	if len(removeIDs) == 0 {
		return nil
	}
	for _, id := range removeIDs {
		log.Printf("[vdd] 发现多余 MttVDD 设备节点，准备移除: %s", id)
	}
	return removeRootVddNodesByID(removeIDs)
}

func updateDriverForPlugAndPlayDevices(hardwareID, infPath string) (bool, error) {
	absInf, err := filepath.Abs(infPath)
	if err != nil {
		return false, err
	}
	hwPtr, err := windows.UTF16PtrFromString(hardwareID)
	if err != nil {
		return false, err
	}
	infPtr, err := windows.UTF16PtrFromString(absInf)
	if err != nil {
		return false, err
	}
	var rebootRequired int32
	r, _, callErr := procUpdateDriverForPlugAndPlayDevicesW.Call(
		0,
		uintptr(unsafe.Pointer(hwPtr)),
		uintptr(unsafe.Pointer(infPtr)),
		installFlagForce,
		uintptr(unsafe.Pointer(&rebootRequired)),
	)
	if r == 0 {
		if callErr != nil && callErr != windows.ERROR_SUCCESS {
			return rebootRequired != 0, callErr
		}
		return rebootRequired != 0, fmt.Errorf("UpdateDriverForPlugAndPlayDevicesW failed")
	}
	return rebootRequired != 0, nil
}

func setDevNodeStateChange(devInfo windows.DevInfo, data *windows.DevInfoData, stateChange windows.DICS_STATE) error {
	pcp := windows.PropChangeParams{
		ClassInstallHeader: *windows.MakeClassInstallHeader(windows.DIF_PROPERTYCHANGE),
		StateChange:        stateChange,
		Scope:              windows.DICS_FLAG_GLOBAL,
		HwProfile:          0,
	}
	if err := windows.SetupDiSetClassInstallParams(devInfo, data, &pcp.ClassInstallHeader, uint32(unsafe.Sizeof(pcp))); err != nil {
		return err
	}
	return windows.SetupDiCallClassInstaller(windows.DIF_PROPERTYCHANGE, devInfo, data)
}

func restartMatchingDisplayNodes(targetKind string) error {
	return forEachMatchingDisplayNode(false, targetKind, func(devInfo windows.DevInfo, data *windows.DevInfoData) error {
		return setDevNodeStateChange(devInfo, data, windows.DICS_PROPCHANGE)
	})
}

func removeMatchingDisplayNodes(targetKind string) error {
	nodes, err := enumerateRootVddDevices(targetKind)
	if err != nil {
		return err
	}
	var ids []string
	for _, n := range nodes {
		if n.InstanceID != "" {
			ids = append(ids, n.InstanceID)
		}
	}
	return removeRootVddNodesByID(ids)
}

func removeUnboundMttVddNodes() error {
	nodes, err := enumerateRootVddDevices(vddKindMtt)
	if err != nil {
		return err
	}
	var ids []string
	for _, n := range nodes {
		if !n.HasDriver && n.InstanceID != "" {
			ids = append(ids, n.InstanceID)
		}
	}
	return removeRootVddNodesByID(ids)
}

func removeSingleRootDevNode(devInfo windows.DevInfo, data *windows.DevInfoData, instID string) error {
	if err := windows.SetupDiCallClassInstaller(windows.DIF_REMOVE, devInfo, data); err == nil {
		return nil
	} else {
		_ = setDevNodeStateChange(devInfo, data, windows.DICS_DISABLE)
		if err2 := windows.SetupDiCallClassInstaller(windows.DIF_REMOVE, devInfo, data); err2 == nil {
			return nil
		}
		if instID != "" {
			if out, pErr := runHiddenCmdOut("", pnputilExePath(), "/remove-device", instID, "/subtree"); pErr == nil {
				return nil
			} else if strings.TrimSpace(out) != "" {
				return fmt.Errorf("%s: %w", strings.TrimSpace(out), err)
			}
		}
		return err
	}
}

func removeRootVddNodesByID(targetIDs []string) error {
	if len(targetIDs) == 0 {
		return nil
	}
	want := make(map[string]bool, len(targetIDs))
	for _, id := range targetIDs {
		if norm := strings.ToUpper(strings.TrimSpace(id)); norm != "" {
			want[norm] = true
		}
	}
	if len(want) == 0 {
		return nil
	}

	devInfo, err := windows.SetupDiGetClassDevsEx(nil, "ROOT", 0, windows.DIGCF_ALLCLASSES, 0, "")
	if err != nil {
		return err
	}
	defer devInfo.Close()

	var firstErr error
	for i := 0; ; i++ {
		data, enumErr := devInfo.EnumDeviceInfo(i)
		if enumErr != nil {
			break
		}
		instID, _ := devInfo.DeviceInstanceID(data)
		norm := strings.ToUpper(strings.TrimSpace(instID))
		if !want[norm] {
			continue
		}
		delete(want, norm)
		if rmErr := removeSingleRootDevNode(devInfo, data, instID); rmErr != nil && firstErr == nil {
			firstErr = rmErr
		}
	}
	return firstErr
}

func forEachMatchingDisplayNode(presentOnly bool, targetKind string, fn func(windows.DevInfo, *windows.DevInfoData) error) error {
	classGUID, err := windows.GUIDFromString("{" + vddDisplayClassGUID + "}")
	if err != nil {
		return err
	}
	var flags windows.DIGCF
	if presentOnly {
		flags = windows.DIGCF_PRESENT
	}
	devInfo, err := windows.SetupDiGetClassDevsEx(&classGUID, "", 0, flags, 0, "")
	if err != nil {
		return err
	}
	defer devInfo.Close()

	var firstErr error
	for i := 0; ; i++ {
		data, enumErr := devInfo.EnumDeviceInfo(i)
		if enumErr != nil {
			break
		}
		if _, kind := matchDevInfoNode(devInfo, data); kind != targetKind {
			continue
		}
		if err := fn(devInfo, data); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func enumerateVddDevices(presentOnly bool) ([]vddDeviceInfo, error) {
	classGUID, err := windows.GUIDFromString("{" + vddDisplayClassGUID + "}")
	if err != nil {
		return nil, err
	}
	var flags windows.DIGCF
	if presentOnly {
		flags = windows.DIGCF_PRESENT
	}
	devInfo, err := windows.SetupDiGetClassDevsEx(&classGUID, "", 0, flags, 0, "")
	if err != nil {
		return nil, err
	}
	defer devInfo.Close()

	return collectVddDevicesFromDevInfo(devInfo, ""), nil
}

func enumerateRootVddDevices(targetKind string) ([]vddDeviceInfo, error) {
	devInfo, err := windows.SetupDiGetClassDevsEx(nil, "ROOT", 0, windows.DIGCF_ALLCLASSES, 0, "")
	if err != nil {
		return nil, err
	}
	defer devInfo.Close()

	return collectVddDevicesFromDevInfo(devInfo, targetKind), nil
}

func collectVddDevicesFromDevInfo(devInfo windows.DevInfo, targetKind string) []vddDeviceInfo {
	var out []vddDeviceInfo
	for i := 0; ; i++ {
		data, enumErr := devInfo.EnumDeviceInfo(i)
		if enumErr != nil {
			break
		}
		friendly, kind := matchDevInfoNode(devInfo, data)
		if kind == "" || (targetKind != "" && kind != targetKind) {
			continue
		}
		hwSlice := deviceRegistryStrings(devInfo, data, windows.SPDRP_HARDWAREID)
		instID, _ := devInfo.DeviceInstanceID(data)
		hasDriver := deviceRegistryString(devInfo, data, windows.SPDRP_SERVICE) != ""
		out = append(out, vddDeviceInfo{
			Kind:       kind,
			Friendly:   friendly,
			InstanceID: instID,
			StatusText: queryDevNodeStatusLabel(data.DevInst),
			HardwareID: strings.Join(hwSlice, ","),
			HasDriver:  hasDriver,
		})
	}
	return out
}

func matchDevInfoNode(devInfo windows.DevInfo, data *windows.DevInfoData) (label string, kind string) {
	hwSlice := deviceRegistryStrings(devInfo, data, windows.SPDRP_HARDWAREID)
	friendly := cleanPnpDisplayName(deviceRegistryString(devInfo, data, windows.SPDRP_FRIENDLYNAME))
	desc := cleanPnpDisplayName(deviceRegistryString(devInfo, data, windows.SPDRP_DEVICEDESC))
	mfg := cleanPnpDisplayName(deviceRegistryString(devInfo, data, windows.SPDRP_MFG))
	label = friendly
	if label == "" {
		label = desc
	}
	matchedKind, ok := matchInstalledVddKind(hwSlice, friendly, desc, mfg)
	if !ok {
		return label, ""
	}
	return label, matchedKind
}

func deviceRegistryStrings(devInfo windows.DevInfo, data *windows.DevInfoData, prop windows.SPDRP) []string {
	val, err := devInfo.DeviceRegistryProperty(data, prop)
	if err != nil || val == nil {
		return nil
	}
	switch v := val.(type) {
	case string:
		if s := strings.TrimSpace(v); s != "" {
			return []string{s}
		}
	case []string:
		var out []string
		for _, item := range v {
			if s := strings.TrimSpace(item); s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

func deviceRegistryString(devInfo windows.DevInfo, data *windows.DevInfoData, prop windows.SPDRP) string {
	vals := deviceRegistryStrings(devInfo, data, prop)
	if len(vals) > 0 {
		return vals[0]
	}
	return ""
}

func cleanPnpDisplayName(raw string) string {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "@") {
		if idx := strings.LastIndex(s, ";"); idx >= 0 && idx+1 < len(s) {
			return strings.TrimSpace(s[idx+1:])
		}
	}
	return s
}

func matchInstalledVddKind(hwIDs []string, friendly, desc, mfg string) (string, bool) {
	combinedText := strings.ToLower(strings.TrimSpace(friendly + " " + desc + " " + mfg))
	if strings.Contains(combinedText, "microsoft remote display") {
		return "", false
	}

	for _, id := range hwIDs {
		trimmed := strings.TrimSpace(id)
		if strings.EqualFold(trimmed, parsecVddHardwareID) {
			return vddKindParsec, true
		}
	}
	if strings.Contains(combinedText, "parsec virtual display") {
		return vddKindParsec, true
	}

	for _, id := range hwIDs {
		trimmed := strings.TrimSpace(id)
		if strings.EqualFold(trimmed, mttVddHardwareID) || strings.EqualFold(trimmed, mttVddAltHardwareID) {
			return vddKindMtt, true
		}
	}
	if strings.Contains(strings.ToLower(mfg), "mikethetech") ||
		strings.Contains(combinedText, "virtual display driver") ||
		strings.Contains(combinedText, "vdd by mtt") ||
		strings.Contains(combinedText, "mttvdd") {
		return vddKindMtt, true
	}
	return "", false
}

var (
	pnputilOemInfRegex  = regexp.MustCompile(`(?i)\boem\d+\.inf\b`)
	pnputilFileInfRegex = regexp.MustCompile(`(?i)\b[^\s\\/:]+\.inf\b`)
)

func parsePnputilOemInfForOriginalNames(output string, targetOrigInf string) []string {
	targetLower := strings.ToLower(strings.TrimSpace(targetOrigInf))
	if targetLower == "" {
		return nil
	}
	normalized := strings.ReplaceAll(output, "\r\n", "\n")
	blocks := strings.Split(normalized, "\n\n")
	var out []string
	seen := make(map[string]bool)
	for _, block := range blocks {
		if !strings.Contains(strings.ToLower(block), targetLower) {
			continue
		}
		var oemInf string
		var matchedOrig bool
		for _, line := range strings.Split(block, "\n") {
			if oemInf == "" {
				if m := pnputilOemInfRegex.FindString(line); m != "" {
					oemInf = strings.ToLower(m)
					continue
				}
			}
			for _, m := range pnputilFileInfRegex.FindAllString(line, -1) {
				if strings.EqualFold(m, targetLower) {
					matchedOrig = true
				}
			}
		}
		if oemInf != "" && matchedOrig && !seen[oemInf] {
			seen[oemInf] = true
			out = append(out, oemInf)
		}
	}
	return out
}

func queryDevNodeStatusLabel(devInst windows.DEVINST) string {
	const (
		dnStarted    = 0x00000008
		dnHasProblem = 0x00000400
	)
	var status, prob uint32
	cr, _, _ := procCMGetDevNodeStatus.Call(
		uintptr(unsafe.Pointer(&status)),
		uintptr(unsafe.Pointer(&prob)),
		uintptr(devInst),
		0,
	)
	if cr != 0 {
		return "Unknown"
	}
	return formatVddDevNodeProblem(prob, (status&dnHasProblem) != 0, (status&dnStarted) != 0)
}

// HasPendingStreamerRestoreBackup reports whether a display topology, physical override,
// or audio mute crash backup exists on disk so normal restarts skip spawning the streamer.
func HasPendingStreamerRestoreBackup() bool {
	var candidates []string
	if pd := strings.TrimSpace(os.Getenv("ProgramData")); pd != "" {
		base := filepath.Join(pd, "ldq-remote")
		candidates = append(candidates,
			filepath.Join(base, "display_backup.bin"),
			filepath.Join(base, "physical_override_backup.txt"),
			filepath.Join(base, "audio_mute_backup.txt"),
		)
	}
	if tmp := strings.TrimSpace(os.TempDir()); tmp != "" {
		candidates = append(candidates,
			filepath.Join(tmp, "ldq-display-backup.bin"),
			filepath.Join(tmp, "ldq-physical-override-backup.txt"),
			filepath.Join(tmp, "ldq-audio-mute-backup.txt"),
		)
	}
	for _, p := range candidates {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return true
		}
	}
	return false
}

func RestorePhysicalDisplaysViaStreamer() error {
	binPath, err := findStreamerBinary()
	if err != nil {
		return err
	}
	if runErr := runOneShotInConsoleSessionIfService(binPath, "--restore-displays"); runErr != nil {
		return fmt.Errorf("恢复显示器失败: %w", runErr)
	}
	return nil
}

func runHiddenCmd(dir, exe string, args ...string) error {
	_, err := runHiddenCmdOut(dir, exe, args...)
	return err
}

func runHiddenCmdOut(dir, exe string, args ...string) (string, error) {
	cmd := exec.Command(exe, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.SysProcAttr = &windows.SysProcAttr{HideWindow: true}
	raw, err := cmd.CombinedOutput()
	return string(raw), err
}
