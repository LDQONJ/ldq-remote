//go:build windows

package main

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	qdcOnlyActivePaths            = 0x00000002
	displayConfigGetSourceName    = 1
	displayConfigGetTargetName    = 2
	displayConfigModeInfoSource   = 1
	displayConfigPathModeInvalid  = 0xFFFFFFFF
	monitorInfoPrimaryFlag        = 1
	cchDeviceName                 = 32
	dmSizeDevModeW                = 220
	enumCurrentSettings           = 0xFFFFFFFF
	mdtEffectiveDpi               = 0
	privacyPipeNamePrefix         = `\\.\pipe\ldq-vdd-keeper-s`
)

var (
	modUser32Privacy   = windows.NewLazySystemDLL("user32.dll")
	modShcorePrivacy   = windows.NewLazySystemDLL("shcore.dll")
	modKernel32Privacy = windows.NewLazySystemDLL("kernel32.dll")

	procEnumDisplayMonitorsPrivacy       = modUser32Privacy.NewProc("EnumDisplayMonitors")
	procGetMonitorInfoWPrivacy           = modUser32Privacy.NewProc("GetMonitorInfoW")
	procEnumDisplaySettingsWPrivacy      = modUser32Privacy.NewProc("EnumDisplaySettingsW")
	procGetDisplayConfigBufferSizesPriv  = modUser32Privacy.NewProc("GetDisplayConfigBufferSizes")
	procQueryDisplayConfigPriv           = modUser32Privacy.NewProc("QueryDisplayConfig")
	procDisplayConfigGetDeviceInfoPriv   = modUser32Privacy.NewProc("DisplayConfigGetDeviceInfo")
	procGetDpiForMonitorPriv             = modShcorePrivacy.NewProc("GetDpiForMonitor")
	procWaitNamedPipeWPriv               = modKernel32Privacy.NewProc("WaitNamedPipeW")
)

type privWinRect struct {
	Left, Top, Right, Bottom int32
}

type winMonitorInfoExW struct {
	CbSize    uint32
	RcMonitor privWinRect
	RcWork    privWinRect
	DwFlags   uint32
	SzDevice  [cchDeviceName]uint16
}

type winLUID struct {
	LowPart  uint32
	HighPart int32
}

type winDisplayConfigRational struct {
	Numerator   uint32
	Denominator uint32
}

type winDisplayConfigPathSourceInfo struct {
	AdapterID   winLUID
	ID          uint32
	ModeInfoIdx uint32
	StatusFlags uint32
}

type winDisplayConfigPathTargetInfo struct {
	AdapterID        winLUID
	ID               uint32
	ModeInfoIdx      uint32
	OutputTechnology uint32
	Rotation         uint32
	Scaling          uint32
	RefreshRate      winDisplayConfigRational
	ScanLineOrdering uint32
	TargetAvailable  int32
	StatusFlags      uint32
}

type winDisplayConfigPathInfo struct {
	SourceInfo winDisplayConfigPathSourceInfo
	TargetInfo winDisplayConfigPathTargetInfo
	Flags      uint32
}

type winDisplayConfigDeviceInfoHeader struct {
	Type      uint32
	Size      uint32
	AdapterID winLUID
	ID        uint32
}

type winDisplayConfigSourceDeviceName struct {
	Header            winDisplayConfigDeviceInfoHeader
	ViewGdiDeviceName [cchDeviceName]uint16
}

type winDisplayConfigTargetDeviceName struct {
	Header                    winDisplayConfigDeviceInfoHeader
	Flags                     uint32
	OutputTechnology          uint32
	EdidManufactureID         uint16
	EdidProductCodeID         uint16
	ConnectorInstance         uint32
	MonitorFriendlyDeviceName [64]uint16
	MonitorDevicePath         [128]uint16
}

type winDevModeW struct {
	DmDeviceName       [cchDeviceName]uint16
	DmSpecVersion      uint16
	DmDriverVersion    uint16
	DmSize             uint16
	DmDriverExtra      uint16
	DmFields           uint32
	DmPositionX        int32
	DmPositionY        int32
	DmDisplayOrientation uint32
	DmDisplayFixedOutput uint32
	DmColor            int16
	DmDuplex           int16
	DmYResolution      int16
	DmTTOption         int16
	DmCollate          int16
	DmFormName         [cchDeviceName]uint16
	DmLogPixels        uint16
	DmBitsPerPel       uint32
	DmPelsWidth        uint32
	DmPelsHeight       uint32
	DmDisplayFlags     uint32
	DmDisplayFrequency uint32
	DmICMMethod        uint32
	DmICMIntent        uint32
	DmMediaType        uint32
	DmDitherType       uint32
	DmReserved1        uint32
	DmReserved2        uint32
	DmPanningWidth     uint32
	DmPanningHeight    uint32
}

type ccdDisplayMeta struct {
	FriendlyName string
	IsVirtual    bool
	IsBuiltin    bool
}

func isVirtualMonitorName(friendly, devicePath string) bool {
	lowF := strings.ToLower(friendly)
	lowP := strings.ToLower(devicePath)
	return strings.Contains(lowF, "parsec") ||
		strings.Contains(lowF, "psccdd") ||
		strings.Contains(lowF, "virtual") && strings.Contains(lowF, "display") ||
		strings.Contains(lowP, "parsec") ||
		strings.Contains(lowP, "psccdd") ||
		strings.Contains(lowP, "mtt1337")
}

func queryCCDDisplayMetaByGDI() map[string]ccdDisplayMeta {
	out := make(map[string]ccdDisplayMeta)
	var numPaths, numModes uint32
	r1, _, _ := procGetDisplayConfigBufferSizesPriv.Call(
		uintptr(qdcOnlyActivePaths),
		uintptr(unsafe.Pointer(&numPaths)),
		uintptr(unsafe.Pointer(&numModes)),
	)
	if r1 != 0 || numPaths == 0 {
		return out
	}
	paths := make([]winDisplayConfigPathInfo, numPaths)
	// DISPLAYCONFIG_MODE_INFO is 64 bytes on Windows x64/arm64; we only pass buffer through.
	modeBuf := make([]byte, int(numModes)*64)
	var modePtr uintptr
	if len(modeBuf) > 0 {
		modePtr = uintptr(unsafe.Pointer(&modeBuf[0]))
	}
	r1, _, _ = procQueryDisplayConfigPriv.Call(
		uintptr(qdcOnlyActivePaths),
		uintptr(unsafe.Pointer(&numPaths)),
		uintptr(unsafe.Pointer(&paths[0])),
		uintptr(unsafe.Pointer(&numModes)),
		modePtr,
		0,
	)
	if r1 != 0 {
		return out
	}
	for i := uint32(0); i < numPaths; i++ {
		p := paths[i]
		var srcName winDisplayConfigSourceDeviceName
		srcName.Header.Type = displayConfigGetSourceName
		srcName.Header.Size = uint32(unsafe.Sizeof(srcName))
		srcName.Header.AdapterID = p.SourceInfo.AdapterID
		srcName.Header.ID = p.SourceInfo.ID
		if rc, _, _ := procDisplayConfigGetDeviceInfoPriv.Call(uintptr(unsafe.Pointer(&srcName.Header))); rc != 0 {
			continue
		}
		gdi := windows.UTF16ToString(srcName.ViewGdiDeviceName[:])
		if gdi == "" {
			continue
		}
		var tgtName winDisplayConfigTargetDeviceName
		tgtName.Header.Type = displayConfigGetTargetName
		tgtName.Header.Size = uint32(unsafe.Sizeof(tgtName))
		tgtName.Header.AdapterID = p.TargetInfo.AdapterID
		tgtName.Header.ID = p.TargetInfo.ID
		meta := ccdDisplayMeta{}
		if rc, _, _ := procDisplayConfigGetDeviceInfoPriv.Call(uintptr(unsafe.Pointer(&tgtName.Header))); rc == 0 {
			friendly := strings.TrimSpace(windows.UTF16ToString(tgtName.MonitorFriendlyDeviceName[:]))
			devPath := strings.TrimSpace(windows.UTF16ToString(tgtName.MonitorDevicePath[:]))
			meta.FriendlyName = friendly
			meta.IsVirtual = isVirtualMonitorName(friendly, devPath)
			// DISPLAYCONFIG_OUTPUT_TECHNOLOGY_INTERNAL = 0x80000000, DISPLAYCONFIG_OUTPUT_TECHNOLOGY_DISPLAYPORT_EMBEDDED = 11
			meta.IsBuiltin = (p.TargetInfo.OutputTechnology == 0x80000000 || p.TargetInfo.OutputTechnology == 11)
		}
		out[strings.ToUpper(gdi)] = meta
	}
	return out
}

func platformListPhysicalDisplays() []PrivacyPhysicalDisplay {
	ccd := queryCCDDisplayMetaByGDI()
	displays := make([]PrivacyPhysicalDisplay, 0, 4)

	cb := syscall.NewCallback(func(hMonitor uintptr, hdc uintptr, rectPtr uintptr, lParam uintptr) uintptr {
		var mi winMonitorInfoExW
		mi.CbSize = uint32(unsafe.Sizeof(mi))
		if r, _, _ := procGetMonitorInfoWPrivacy.Call(hMonitor, uintptr(unsafe.Pointer(&mi))); r == 0 {
			return 1
		}
		gdi := windows.UTF16ToString(mi.SzDevice[:])
		meta := ccd[strings.ToUpper(gdi)]
		if meta.IsVirtual {
			return 1
		}
		var dm winDevModeW
		dm.DmSize = uint16(unsafe.Sizeof(dm))
		w := int(mi.RcMonitor.Right - mi.RcMonitor.Left)
		h := int(mi.RcMonitor.Bottom - mi.RcMonitor.Top)
		if r, _, _ := procEnumDisplaySettingsWPrivacy.Call(
			uintptr(unsafe.Pointer(&mi.SzDevice[0])),
			uintptr(enumCurrentSettings),
			uintptr(unsafe.Pointer(&dm)),
		); r != 0 && dm.DmPelsWidth > 0 && dm.DmPelsHeight > 0 {
			w = int(dm.DmPelsWidth)
			h = int(dm.DmPelsHeight)
		}
		if w <= 0 || h <= 0 {
			return 1
		}
		scalePct := 100
		if procGetDpiForMonitorPriv.Find() == nil {
			var dx, dy uint32
			if hr, _, _ := procGetDpiForMonitorPriv.Call(hMonitor, uintptr(mdtEffectiveDpi), uintptr(unsafe.Pointer(&dx)), uintptr(unsafe.Pointer(&dy))); hr == 0 && dx > 0 {
				scalePct = int((dx*100 + 48) / 96)
			}
		}
		idx := len(displays) + 1
		name := meta.FriendlyName
		if name == "" {
			if meta.IsBuiltin {
				name = "内置显示器"
			} else {
				name = fmt.Sprintf("显示器 %d", idx)
			}
		}
		displays = append(displays, PrivacyPhysicalDisplay{
			ID:           gdi,
			Name:         name,
			Width:        w,
			Height:       h,
			PosX:         int(mi.RcMonitor.Left),
			PosY:         int(mi.RcMonitor.Top),
			ScalePercent: scalePct,
			IsPrimary:    (mi.DwFlags & monitorInfoPrimaryFlag) != 0,
			IsBuiltin:    meta.IsBuiltin,
		})
		return 1
	})
	_, _, _ = procEnumDisplayMonitorsPrivacy.Call(0, 0, cb, 0)
	if len(displays) == 0 {
		// When privacy display-off mode temporarily blanks physical monitors, fall back to the saved
		// display_backup.bin topology so the screensaver preview dialog still shows real monitors.
		if backupDisplays := listPhysicalDisplaysFromBackup(); len(backupDisplays) > 0 {
			return backupDisplays
		}
	}
	return displays
}

func listPhysicalDisplaysFromBackup() []PrivacyPhysicalDisplay {
	pd := strings.TrimSpace(os.Getenv("ProgramData"))
	if pd == "" {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(pd, "ldq-remote", "display_backup.bin"))
	if err != nil || len(data) < 16 {
		return nil
	}
	magic := binary.LittleEndian.Uint32(data[0:4])
	ver := binary.LittleEndian.Uint32(data[4:8])
	numPaths := binary.LittleEndian.Uint32(data[8:12])
	numModes := binary.LittleEndian.Uint32(data[12:16])
	if magic != 0x4451444C || ver != 1 || numPaths == 0 || numPaths > 64 || numModes > 256 {
		return nil
	}
	pathSize := int(unsafe.Sizeof(winDisplayConfigPathInfo{}))
	modeSize := 64
	need := 16 + int(numPaths)*pathSize + int(numModes)*modeSize
	if pathSize != 72 || len(data) < need {
		return nil
	}
	pathsOff := 16
	modesOff := pathsOff + int(numPaths)*pathSize
	out := make([]PrivacyPhysicalDisplay, 0, numPaths)
	for i := uint32(0); i < numPaths; i++ {
		pStart := pathsOff + int(i)*pathSize
		p := *(*winDisplayConfigPathInfo)(unsafe.Pointer(&data[pStart]))
		var tgtName winDisplayConfigTargetDeviceName
		tgtName.Header.Type = displayConfigGetTargetName
		tgtName.Header.Size = uint32(unsafe.Sizeof(tgtName))
		tgtName.Header.AdapterID = p.TargetInfo.AdapterID
		tgtName.Header.ID = p.TargetInfo.ID
		friendly := ""
		devPath := ""
		if rc, _, _ := procDisplayConfigGetDeviceInfoPriv.Call(uintptr(unsafe.Pointer(&tgtName.Header))); rc == 0 {
			friendly = strings.TrimSpace(windows.UTF16ToString(tgtName.MonitorFriendlyDeviceName[:]))
			devPath = strings.TrimSpace(windows.UTF16ToString(tgtName.MonitorDevicePath[:]))
		}
		if isVirtualMonitorName(friendly, devPath) {
			continue
		}
		var srcName winDisplayConfigSourceDeviceName
		srcName.Header.Type = displayConfigGetSourceName
		srcName.Header.Size = uint32(unsafe.Sizeof(srcName))
		srcName.Header.AdapterID = p.SourceInfo.AdapterID
		srcName.Header.ID = p.SourceInfo.ID
		gdi := fmt.Sprintf("backup-%d", i+1)
		if rc, _, _ := procDisplayConfigGetDeviceInfoPriv.Call(uintptr(unsafe.Pointer(&srcName.Header))); rc == 0 {
			if nm := strings.TrimSpace(windows.UTF16ToString(srcName.ViewGdiDeviceName[:])); nm != "" {
				gdi = nm
			}
		}
		w, h, px, py := 0, 0, 0, 0
		mIdx := p.SourceInfo.ModeInfoIdx
		if mIdx != displayConfigPathModeInvalid && mIdx < numModes {
			mStart := modesOff + int(mIdx)*modeSize
			infoType := binary.LittleEndian.Uint32(data[mStart : mStart+4])
			if infoType == displayConfigModeInfoSource {
				w = int(binary.LittleEndian.Uint32(data[mStart+16 : mStart+20]))
				h = int(binary.LittleEndian.Uint32(data[mStart+20 : mStart+24]))
				px = int(int32(binary.LittleEndian.Uint32(data[mStart+28 : mStart+32])))
				py = int(int32(binary.LittleEndian.Uint32(data[mStart+32 : mStart+36])))
			}
		}
		if w <= 0 || h <= 0 {
			continue
		}
		// Account for 90/270-degree display rotation (ROTATE90 = 2, ROTATE270 = 4) stored unrotated in CCD sourceMode.
		if p.TargetInfo.Rotation == 2 || p.TargetInfo.Rotation == 4 {
			w, h = h, w
		}
		isBuiltin := (p.TargetInfo.OutputTechnology == 0x80000000 || p.TargetInfo.OutputTechnology == 11)
		name := friendly
		if name == "" {
			if isBuiltin {
				name = "内置显示器"
			} else {
				name = fmt.Sprintf("显示器 %d", len(out)+1)
			}
		}
		out = append(out, PrivacyPhysicalDisplay{
			ID:           gdi,
			Name:         name,
			Width:        w,
			Height:       h,
			PosX:         px,
			PosY:         py,
			ScalePercent: 100,
			IsPrimary:    (px == 0 && py == 0),
			IsBuiltin:    isBuiltin,
		})
	}
	return out
}

func platformNotifyPrivacySettingsChanged() {
	var sid uint32
	if err := windows.ProcessIdToSessionId(uint32(windows.GetCurrentProcessId()), &sid); err != nil {
		return
	}
	pipePath, err := windows.UTF16PtrFromString(fmt.Sprintf("%s%d", privacyPipeNamePrefix, sid))
	if err != nil {
		return
	}
	if r, _, _ := procWaitNamedPipeWPriv.Call(uintptr(unsafe.Pointer(pipePath)), 200); r == 0 {
		return
	}
	h, err := windows.CreateFile(pipePath, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return
	}
	defer windows.CloseHandle(h)
	cmd := []byte("RELOAD_PRIVACY\n")
	var written uint32
	_ = windows.WriteFile(h, cmd, &written, nil)
	buf := make([]byte, 64)
	var read uint32
	_ = windows.ReadFile(h, buf, &read, nil)
}
