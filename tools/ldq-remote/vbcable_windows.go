//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"com.ldq/ldq-tunnel/winupdate"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	vbCableArchiveRelPath = `drivers\VBCABLE_Driver_Pack46.zip`
	vbCableOfficialURL    = "https://www.vb-cable.com/"

	vbCableStateReady        = "ready"
	vbCableStateDisabled     = "disabled"
	vbCableStateNeedsRestart = "needs_restart"
	vbCableStateNotInstalled = "not_installed"

	vbEndpointActive     = "active"
	vbEndpointDisabled   = "disabled"
	vbEndpointUnplugged  = "unplugged"
	vbEndpointNotPresent = "not_present"
	vbEndpointMissing    = "missing"

	coreAudioFlowRender  = 0 // eRender
	coreAudioFlowCapture = 1 // eCapture

	coreAudioStateActive     = 0x00000001
	coreAudioStateDisabled   = 0x00000002
	coreAudioStateNotPresent = 0x00000004
	coreAudioStateUnplugged  = 0x00000008
	coreAudioStateMaskAll    = 0x0000000F

	coreAudioStgmRead      = 0x00000000
	coreAudioClsCtxInproc  = 0x1
	coreAudioVtLPWSTR      = 31
	rpcEChangedModeHRESULT = 0x80010106
)

var (
	modOle32VBCable      = windows.NewLazySystemDLL("ole32.dll")
	procCoCreateInstVB   = modOle32VBCable.NewProc("CoCreateInstance")
	procPropVariantClrVB = modOle32VBCable.NewProc("PropVariantClear")

	clsidMMDeviceEnumerator = windows.GUID{
		Data1: 0xBCDE0395, Data2: 0xE52F, Data3: 0x467C,
		Data4: [8]byte{0x8E, 0x3D, 0xC4, 0x57, 0x92, 0x91, 0x69, 0x2E},
	}
	iidIMMDeviceEnumerator = windows.GUID{
		Data1: 0xA95664D2, Data2: 0x9614, Data3: 0x4F35,
		Data4: [8]byte{0xA7, 0x46, 0xDE, 0x8D, 0xB6, 0x36, 0x17, 0xE6},
	}
	pkeyDeviceInterfaceFriendlyName = coreAudioPropertyKey{
		fmtid: windows.GUID{
			Data1: 0x026E516E, Data2: 0xB814, Data3: 0x414B,
			Data4: [8]byte{0x83, 0xCD, 0x85, 0x6D, 0x6F, 0xEF, 0x48, 0x22},
		},
		pid: 2,
	}
	pkeyDeviceDesc = coreAudioPropertyKey{
		fmtid: windows.GUID{
			Data1: 0xA45C254E, Data2: 0xDF1C, Data3: 0x4EFD,
			Data4: [8]byte{0x80, 0x20, 0x67, 0xD1, 0x46, 0xA8, 0x50, 0xE0},
		},
		pid: 2,
	}
)

type coreAudioPropertyKey struct {
	fmtid windows.GUID
	pid   uint32
}

type coreAudioPropVariant struct {
	vt   uint16
	r1   uint16
	r2   uint16
	r3   uint16
	val  uintptr
	val2 uintptr
}

// VBCableStatus reports local Windows VB-CABLE driver and audio endpoint readiness.
type VBCableStatus struct {
	State            string `json:"state"`
	Installed        bool   `json:"installed"`
	Active           bool   `json:"active"`
	Disabled         bool   `json:"disabled"`
	InputState       string `json:"inputState"`
	OutputState      string `json:"outputState"`
	ActiveChecked    bool   `json:"activeChecked"`
	ArchiveAvailable bool   `json:"archiveAvailable"`
	OfficialURL      string `json:"officialUrl"`
	Detail           string `json:"detail"`
}

// VBCableInstallResult reports the result of installing VB-CABLE from the bundled package.
type VBCableInstallResult struct {
	NeedsRestart bool          `json:"needsRestart"`
	Message      string        `json:"message"`
	Status       VBCableStatus `json:"status"`
}

type vbCableEndpointInspection struct {
	InputState  string
	OutputState string
}

func vbCableFileExists(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && !fi.IsDir()
}

func vbCableRegistryInstalled() bool {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Services\VBAudioVACMME`, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	_ = k.Close()
	return true
}

func vbCableAppDir() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return filepath.Dir(exe)
}

func vbCableComVtblSlot(obj uintptr, slot int) uintptr {
	vtblPtr := *(*uintptr)(unsafe.Pointer(obj))
	return *(*uintptr)(unsafe.Add(unsafe.Pointer(vtblPtr), uintptr(slot)*unsafe.Sizeof(uintptr(0))))
}

func vbCableComRelease(obj uintptr) {
	if obj == 0 {
		return
	}
	_, _, _ = syscall.SyscallN(vbCableComVtblSlot(obj, 2), obj)
}

func coreAudioEndpointStateFromMask(raw uint32) string {
	switch raw {
	case coreAudioStateActive:
		return vbEndpointActive
	case coreAudioStateDisabled:
		return vbEndpointDisabled
	case coreAudioStateUnplugged:
		return vbEndpointUnplugged
	case coreAudioStateNotPresent:
		return vbEndpointNotPresent
	default:
		return vbEndpointMissing
	}
}

func endpointStateRank(state string) int {
	switch state {
	case vbEndpointActive:
		return 4
	case vbEndpointDisabled:
		return 3
	case vbEndpointUnplugged:
		return 2
	case vbEndpointNotPresent:
		return 1
	default:
		return 0
	}
}

func mergeEndpointState(current, candidate string) string {
	if endpointStateRank(candidate) > endpointStateRank(current) {
		return candidate
	}
	return current
}

func coreAudioReadPropString(propStore uintptr, key *coreAudioPropertyKey) string {
	if propStore == 0 || key == nil {
		return ""
	}
	var pv coreAudioPropVariant
	hr, _, _ := syscall.SyscallN(vbCableComVtblSlot(propStore, 5), propStore, uintptr(unsafe.Pointer(key)), uintptr(unsafe.Pointer(&pv)))
	defer procPropVariantClrVB.Call(uintptr(unsafe.Pointer(&pv)))
	if int32(hr) < 0 || pv.vt != coreAudioVtLPWSTR || pv.val == 0 {
		return ""
	}
	return windows.UTF16PtrToString((*uint16)(unsafe.Pointer(pv.val)))
}

func inspectVBCableFlowState(enumerator uintptr, flow uint32, wantDesc string) string {
	if enumerator == 0 {
		return vbEndpointMissing
	}
	var collection uintptr
	hr, _, _ := syscall.SyscallN(
		vbCableComVtblSlot(enumerator, 3),
		enumerator,
		uintptr(flow),
		uintptr(coreAudioStateMaskAll),
		uintptr(unsafe.Pointer(&collection)),
	)
	if int32(hr) < 0 || collection == 0 {
		return vbEndpointMissing
	}
	defer vbCableComRelease(collection)

	var count uint32
	hr, _, _ = syscall.SyscallN(vbCableComVtblSlot(collection, 3), collection, uintptr(unsafe.Pointer(&count)))
	if int32(hr) < 0 {
		return vbEndpointMissing
	}

	best := vbEndpointMissing
	for i := uint32(0); i < count; i++ {
		var dev uintptr
		hr, _, _ = syscall.SyscallN(vbCableComVtblSlot(collection, 4), collection, uintptr(i), uintptr(unsafe.Pointer(&dev)))
		if int32(hr) < 0 || dev == 0 {
			continue
		}

		var props uintptr
		hr, _, _ = syscall.SyscallN(vbCableComVtblSlot(dev, 4), dev, uintptr(coreAudioStgmRead), uintptr(unsafe.Pointer(&props)))
		matched := false
		if int32(hr) >= 0 && props != 0 {
			friendly := coreAudioReadPropString(props, &pkeyDeviceInterfaceFriendlyName)
			desc := coreAudioReadPropString(props, &pkeyDeviceDesc)
			matched = strings.EqualFold(friendly, "VB-Audio Virtual Cable") && strings.EqualFold(desc, wantDesc)
			vbCableComRelease(props)
		}
		if matched {
			var rawState uint32
			hr, _, _ = syscall.SyscallN(vbCableComVtblSlot(dev, 6), dev, uintptr(unsafe.Pointer(&rawState)))
			if int32(hr) >= 0 {
				best = mergeEndpointState(best, coreAudioEndpointStateFromMask(rawState))
			}
		}
		vbCableComRelease(dev)
	}
	return best
}

// inspectVBCableEndpointsDirect queries Windows Core Audio directly on a dedicated MTA thread
// so status detection works in installed, portable, and dev builds without spawning helper processes.
func inspectVBCableEndpointsDirect() (vbCableEndpointInspection, error) {
	type result struct {
		insp vbCableEndpointInspection
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		needUninit := false
		if err := windows.CoInitializeEx(0, windows.COINIT_MULTITHREADED); err == nil {
			needUninit = true
		} else {
			var errno syscall.Errno
			if errors.As(err, &errno) && (uint32(errno) == 1 || uint32(errno) == rpcEChangedModeHRESULT) {
				needUninit = uint32(errno) == 1
			} else {
				ch <- result{err: err}
				return
			}
		}
		if needUninit {
			defer windows.CoUninitialize()
		}

		var enumerator uintptr
		hr, _, _ := procCoCreateInstVB.Call(
			uintptr(unsafe.Pointer(&clsidMMDeviceEnumerator)),
			0,
			uintptr(coreAudioClsCtxInproc),
			uintptr(unsafe.Pointer(&iidIMMDeviceEnumerator)),
			uintptr(unsafe.Pointer(&enumerator)),
		)
		if int32(hr) < 0 || enumerator == 0 {
			ch <- result{err: fmt.Errorf("CoCreateInstance(MMDeviceEnumerator): 0x%08x", uint32(hr))}
			return
		}
		defer vbCableComRelease(enumerator)

		ch <- result{
			insp: vbCableEndpointInspection{
				InputState:  inspectVBCableFlowState(enumerator, coreAudioFlowRender, "CABLE Input"),
				OutputState: inspectVBCableFlowState(enumerator, coreAudioFlowCapture, "CABLE Output"),
			},
		}
	}()
	res := <-ch
	return res.insp, res.err
}

func isEndpointDisabledState(s string) bool {
	return s == vbEndpointDisabled || s == vbEndpointNotPresent || s == vbEndpointUnplugged
}

func classifyVBCableStatus(regInstalled bool, insp vbCableEndpointInspection, activeChecked bool, archiveAvailable bool) VBCableStatus {
	inState := insp.InputState
	if inState == "" {
		inState = vbEndpointMissing
	}
	outState := insp.OutputState
	if outState == "" {
		outState = vbEndpointMissing
	}

	st := VBCableStatus{
		InputState:       inState,
		OutputState:      outState,
		ActiveChecked:    activeChecked,
		ArchiveAvailable: archiveAvailable,
		OfficialURL:      vbCableOfficialURL,
	}

	hasLiveOrExplicitlyDisabled := activeChecked && (inState == vbEndpointActive || outState == vbEndpointActive ||
		inState == vbEndpointDisabled || outState == vbEndpointDisabled)
	st.Installed = regInstalled || hasLiveOrExplicitlyDisabled

	if !st.Installed {
		st.State = vbCableStateNotInstalled
		if archiveAvailable {
			st.Detail = "未安装（仅串流麦克风需要；VB-Audio 捐赠软件，www.vb-cable.com）"
		} else {
			st.Detail = "未安装（便携版不含驱动包，仅串流麦克风需要；www.vb-cable.com）"
		}
		return st
	}

	if activeChecked && inState == vbEndpointActive && outState == vbEndpointActive {
		st.State = vbCableStateReady
		st.Active = true
		st.Detail = "已就绪（远端会议软件请选择 CABLE Output 作为麦克风） · VB-Audio 捐赠软件"
		return st
	}

	if activeChecked && (isEndpointDisabledState(inState) || isEndpointDisabledState(outState)) {
		st.State = vbCableStateDisabled
		st.Disabled = true
		inDis := inState == vbEndpointDisabled
		outDis := outState == vbEndpointDisabled
		switch {
		case inDis && outDis:
			st.Detail = "已安装但播放与录音设备均已禁用（CABLE Input / CABLE Output），请在 Windows 声音设置中启用"
		case inDis:
			st.Detail = "已安装但播放设备 CABLE Input 已禁用，请在 Windows 声音设置「播放」中启用"
		case outDis:
			st.Detail = "已安装但录音设备 CABLE Output 已禁用，请在 Windows 声音设置「录制」中启用"
		default:
			st.Detail = "已安装但 VB-CABLE 虚拟音频设备已被停用，请在设备管理器或 Windows 声音设置中启用"
		}
		return st
	}

	if activeChecked {
		st.State = vbCableStateNeedsRestart
		st.Detail = "已安装驱动但尚未加载音频设备，请重启电脑后重新检测"
		return st
	}

	st.State = vbCableStateNeedsRestart
	st.Detail = "已检测到驱动（若远端无声，请重启或在 Windows 声音设置中启用 CABLE Input / CABLE Output）"
	return st
}

func queryVBCableStatusInDir(appDir string) VBCableStatus {
	archiveAvailable := false
	if appDir != "" {
		candidateUninst := filepath.Join(appDir, winupdate.UninstallerExeName)
		candidateZip := filepath.Join(appDir, vbCableArchiveRelPath)
		archiveAvailable = vbCableFileExists(candidateUninst) && vbCableFileExists(candidateZip)
	}
	regInstalled := vbCableRegistryInstalled()
	insp, err := inspectVBCableEndpointsDirect()
	return classifyVBCableStatus(regInstalled, insp, err == nil, archiveAvailable)
}

// GetVBCableStatus checks whether VB-CABLE is installed and whether its active audio endpoints are ready or disabled.
func (a *App) GetVBCableStatus() VBCableStatus {
	return queryVBCableStatusInDir(vbCableAppDir())
}

// OpenWindowsSoundSettings opens the classic Windows Sound control panel (mmsys.cpl)
// or Device Manager ("devmgmt") so users can re-enable disabled VB-CABLE devices directly.
func (a *App) OpenWindowsSoundSettings(target string) error {
	switch strings.ToLower(strings.TrimSpace(target)) {
	case "recording":
		return exec.Command("control.exe", "mmsys.cpl,,1").Start()
	case "devmgmt":
		return exec.Command("mmc.exe", "devmgmt.msc").Start()
	default:
		return exec.Command("control.exe", "mmsys.cpl,,0").Start()
	}
}

// InstallVBCable installs the bundled official VB-CABLE package using ldq-uninstall.exe as an elevated helper.
func (a *App) InstallVBCable() (VBCableInstallResult, error) {
	appDir := vbCableAppDir()
	st := queryVBCableStatusInDir(appDir)
	if st.Installed {
		msg := "已检测到 VB-CABLE 驱动，无需重复安装"
		if st.Disabled {
			msg = "VB-CABLE 已安装但被禁用，请打开声音设置启用设备"
		}
		return VBCableInstallResult{
			NeedsRestart: st.State == vbCableStateNeedsRestart,
			Message:      msg,
			Status:       st,
		}, nil
	}
	if !st.ArchiveAvailable {
		return VBCableInstallResult{}, errors.New("当前目录未包含 VB-CABLE 驱动包，请前往 https://www.vb-cable.com/ 下载安装")
	}

	uninstExe := filepath.Join(appDir, winupdate.UninstallerExeName)
	args := []string{"/vbcable-only", "/dir=" + appDir}
	var (
		rc  int
		err error
	)
	if IsProcessElevated() {
		rc, _, err = winupdate.RunHiddenExe(uninstExe, args, appDir, 3*time.Minute)
	} else {
		rc, err = RunElevatedCommand(uninstExe, args)
	}

	nextStatus := queryVBCableStatusInDir(appDir)
	if rc == winupdate.VddExitRebootRequired {
		return VBCableInstallResult{
			NeedsRestart: true,
			Message:      "VB-CABLE 已安装，请重启电脑后在远控中使用串流麦克风",
			Status:       nextStatus,
		}, nil
	}
	if err != nil {
		return VBCableInstallResult{}, fmt.Errorf("安装 VB-CABLE 未完成: %w", err)
	}
	if rc != 0 {
		return VBCableInstallResult{}, fmt.Errorf("安装 VB-CABLE 未完成（退出码 %d）", rc)
	}
	return VBCableInstallResult{
		NeedsRestart: !nextStatus.Active,
		Message:      "VB-CABLE 安装完成",
		Status:       nextStatus,
	}, nil
}
