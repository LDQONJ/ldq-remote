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

func propString(props *wca.IPropertyStore, key *wca.PROPERTYKEY) string {
	var v wca.PROPVARIANT
	if props.GetValue(key, &v) != nil || v.VT != ole.VT_LPWSTR || v.Val == 0 {
		return ""
	}
	return v.String()
}

func vbCableEndpointState(devices *wca.IMMDeviceEnumerator, flow uint32, wantDesc string) string {
	var list *wca.IMMDeviceCollection
	if devices.EnumAudioEndpoints(flow, wca.DEVICE_STATEMASK_ALL, &list) != nil || list == nil {
		return "missing"
	}
	defer list.Release()
	var count uint32
	if list.GetCount(&count) != nil {
		return "missing"
	}
	rank := func(s string) int {
		switch s {
		case "active":
			return 4
		case "disabled":
			return 3
		case "unplugged":
			return 2
		case "not_present":
			return 1
		default:
			return 0
		}
	}
	best := "missing"
	for i := uint32(0); i < count; i++ {
		var dev *wca.IMMDevice
		if list.Item(i, &dev) != nil || dev == nil {
			continue
		}
		var props *wca.IPropertyStore
		matched := false
		if dev.OpenPropertyStore(wca.STGM_READ, &props) == nil && props != nil {
			friendly := propString(props, &wca.PKEY_DeviceInterface_FriendlyName)
			desc := propString(props, &wca.PKEY_Device_DeviceDesc)
			matched = strings.EqualFold(friendly, "VB-Audio Virtual Cable") && strings.EqualFold(desc, wantDesc)
			props.Release()
		}
		if matched {
			var state uint32
			if dev.GetState(&state) == nil {
				cand := "missing"
				switch state {
				case wca.DEVICE_STATE_ACTIVE:
					cand = "active"
				case wca.DEVICE_STATE_DISABLED:
					cand = "disabled"
				case wca.DEVICE_STATE_UNPLUGGED:
					cand = "unplugged"
				case wca.DEVICE_STATE_NOTPRESENT:
					cand = "not_present"
				}
				if rank(cand) > rank(best) {
					best = cand
				}
			}
		}
		dev.Release()
	}
	return best
}

// inspectVBCableEndpoints reports the Core Audio endpoint states of CABLE Input (render)
// and CABLE Output (capture), distinguishing active, disabled, unplugged, not_present, and missing.
func inspectVBCableEndpoints() (inputState, outputState string, err error) {
	runtime.LockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_MULTITHREADED); err != nil && err != syscall.Errno(1) {
		runtime.UnlockOSThread()
		return "missing", "missing", err
	}
	defer func() {
		windows.CoUninitialize()
		runtime.UnlockOSThread()
	}()
	var devices *wca.IMMDeviceEnumerator
	if err := wca.CoCreateInstance(wca.CLSID_MMDeviceEnumerator, 0, wca.CLSCTX_INPROC_SERVER,
		wca.IID_IMMDeviceEnumerator, &devices); err != nil {
		return "missing", "missing", err
	}
	defer devices.Release()
	return vbCableEndpointState(devices, wca.ERender, "CABLE Input"),
		vbCableEndpointState(devices, wca.ECapture, "CABLE Output"),
		nil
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
