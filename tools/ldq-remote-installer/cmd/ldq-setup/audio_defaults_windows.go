//go:build windows

package main

import (
	"fmt"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"github.com/go-ole/go-ole"
	"github.com/moutend/go-wca/pkg/wca"
	"golang.org/x/sys/windows"
)

type audioRole struct {
	flow uint32
	role uint32
}

type audioEndpoint struct {
	id    string
	cable bool
}

func defaultEndpoint(devices *wca.IMMDeviceEnumerator, key audioRole) audioEndpoint {
	var device *wca.IMMDevice
	if devices.GetDefaultAudioEndpoint(key.flow, key.role, &device) != nil {
		return audioEndpoint{}
	}
	defer device.Release()
	var result audioEndpoint
	if device.GetId(&result.id) != nil {
		return audioEndpoint{}
	}
	var props *wca.IPropertyStore
	if device.OpenPropertyStore(wca.STGM_READ, &props) == nil {
		defer props.Release()
		var name wca.PROPVARIANT
		if props.GetValue(&wca.PKEY_DeviceInterface_FriendlyName, &name) == nil &&
			name.VT == ole.VT_LPWSTR && name.Val != 0 {
			result.cable = strings.EqualFold(name.String(), "VB-Audio Virtual Cable")
		}
	}
	return result
}

// Windows may promote a newly attached endpoint. Restore only roles taken
// by the new cable, never override a user's concurrent switch to a headset.
func displacedDefault(before, after audioEndpoint) bool {
	return before.id != "" && !before.cable && after.cable && before.id != after.id
}

func preserveAudioDefaults(logf func(string, ...any)) func() {
	runtime.LockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_MULTITHREADED); err != nil && err != syscall.Errno(1) {
		logf("无法读取默认音频设备: %v", err)
		return runtime.UnlockOSThread
	}
	finish := func() {
		windows.CoUninitialize()
		runtime.UnlockOSThread()
	}
	var devices *wca.IMMDeviceEnumerator
	if err := wca.CoCreateInstance(wca.CLSID_MMDeviceEnumerator, 0, wca.CLSCTX_INPROC_SERVER,
		wca.IID_IMMDeviceEnumerator, &devices); err != nil {
		logf("无法枚举音频设备: %v", err)
		return finish
	}
	saved := make(map[audioRole]audioEndpoint)
	for _, flow := range []uint32{wca.ERender, wca.ECapture} {
		for _, role := range []uint32{wca.EConsole, wca.EMultimedia, wca.ECommunications} {
			key := audioRole{flow, role}
			saved[key] = defaultEndpoint(devices, key)
		}
	}
	return func() {
		defer finish()
		defer devices.Release()
		for key, old := range saved {
			if displacedDefault(old, defaultEndpoint(devices, key)) {
				if err := restoreEndpoint(old.id, key.role); err != nil {
					logf("恢复原默认音频设备失败 (flow=%d, role=%d): %v", key.flow, key.role, err)
				}
			}
		}
	}
}

// Core Audio exposes GetDefaultAudioEndpoint but has no public setter.
// Use only this IPolicyConfig IID (SetDefaultEndpoint is slot 13, not Vista's 12).
func restoreEndpoint(id string, role uint32) error {
	clsid := ole.NewGUID("{870AF99C-171D-4F9E-AF0D-E63DF40C2BC9}")
	iid := ole.NewGUID("{F8679F50-850A-41CF-9C72-430F290290C8}")
	var policy *ole.IUnknown
	if err := wca.CoCreateInstance(clsid, 0, wca.CLSCTX_INPROC_SERVER, iid, &policy); err != nil {
		return err
	}
	defer policy.Release()
	ptr, err := windows.UTF16PtrFromString(id)
	if err != nil {
		return err
	}
	vtbl := (*[14]uintptr)(unsafe.Pointer(policy.RawVTable))
	hr, _, _ := syscall.SyscallN(vtbl[13], uintptr(unsafe.Pointer(policy)), uintptr(unsafe.Pointer(ptr)), uintptr(role))
	if hr != 0 {
		return fmt.Errorf("SetDefaultEndpoint: 0x%08x", uint32(hr))
	}
	return nil
}
