//go:build windows

package main

import (
	"fmt"
	stdruntime "runtime"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	roInitMultithreaded = 1
	hrOK                = 0

	winrtAsyncStatusStarted   = 0
	winrtAsyncStatusCompleted = 1
	winrtAsyncStatusCanceled  = 2

	ucvAvailAvailable          = 0
	ucvAvailDeviceNotPresent   = 1
	ucvAvailNotConfigured      = 2
	ucvAvailDisabledByPolicy   = 3
	ucvAvailDeviceBusy         = 4

	ucvResultVerified         = 0
	ucvResultDeviceNotPresent = 1
	ucvResultNotConfigured    = 2
	ucvResultDisabledByPolicy = 3
	ucvResultDeviceBusy       = 4
	ucvResultRetriesExhausted = 5
	ucvResultCanceled         = 6

	creduiWinEnumerateCurrentUser = 0x200
	creduiWinSecurePrompt         = 0x1000

	logon32LogonInteractive = 2
	logon32ProviderDefault  = 0

	errCancelled       = 1223
	errLogonFailure    = 1326
	errBlankPassword   = 1327
	errAccountDisabled = 1331
)

var (
	combaseDLL                     = windows.NewLazySystemDLL("combase.dll")
	procRoInitialize               = combaseDLL.NewProc("RoInitialize")
	procRoUninitialize             = combaseDLL.NewProc("RoUninitialize")
	procRoGetActivationFactory     = combaseDLL.NewProc("RoGetActivationFactory")
	procWindowsCreateString        = combaseDLL.NewProc("WindowsCreateString")
	procWindowsDeleteString        = combaseDLL.NewProc("WindowsDeleteString")

	creduiDLL                          = windows.NewLazySystemDLL("credui.dll")
	procCredUIPromptForWindowsCredsW   = creduiDLL.NewProc("CredUIPromptForWindowsCredentialsW")
	procCredUnPackAuthenticationBufferW = creduiDLL.NewProc("CredUnPackAuthenticationBufferW")

	advapi32AuthDLL = windows.NewLazySystemDLL("advapi32.dll")
	procLogonUserW  = advapi32AuthDLL.NewProc("LogonUserW")

	ole32AuthDLL       = windows.NewLazySystemDLL("ole32.dll")
	procCoTaskMemFree  = ole32AuthDLL.NewProc("CoTaskMemFree")

	iidUserConsentVerifierStatics = windows.GUID{
		Data1: 0xAF4F3F91, Data2: 0x564C, Data3: 0x4DDC,
		Data4: [8]byte{0xB8, 0xB5, 0x97, 0x34, 0x47, 0x62, 0x7C, 0x65},
	}
	iidUserConsentVerifierInterop = windows.GUID{
		Data1: 0x39E050C3, Data2: 0x4E74, Data3: 0x441A,
		Data4: [8]byte{0x8D, 0xC0, 0xB8, 0x11, 0x04, 0xDF, 0x94, 0x9C},
	}
	iidAsyncInfo = windows.GUID{
		Data1: 0x00000036, Data2: 0x0000, Data3: 0x0000,
		Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46},
	}
	iidAsyncOpConsentResult = windows.GUID{
		Data1: 0xFD596FFD, Data2: 0x2318, Data3: 0x558F,
		Data4: [8]byte{0x9D, 0xBE, 0xD2, 0x1D, 0xF4, 0x37, 0x64, 0xA5},
	}

	authEnumMu sync.Mutex
	authEnumOut []windows.Handle
	authEnumCB = syscall.NewCallback(enumAuthPromptWindowsProc)
)

func allowAnyProcessForeground() {
	_, _, _ = procAllowSetForegroundWindow.Call(uintptr(asfwAny))
}

func isAuthPromptWindowClassOrProcess(hwnd windows.Handle) bool {
	if !isWindowHandleValid(hwnd) || !isWindowVisible(hwnd) {
		return false
	}
	cls := getWindowClassName(hwnd)
	if strings.EqualFold(cls, "Credential Dialog Xaml Host") {
		return true
	}
	// Classic CredUI / non-XAML broker windows also live in CredentialUIBroker.exe.
	var pid uint32
	_, _, _ = procGetWindowThreadProcessId.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&pid)))
	if pid == 0 {
		return false
	}
	hProc, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(hProc)
	var buf [windows.MAX_PATH]uint16
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(hProc, 0, &buf[0], &size); err != nil || size == 0 {
		return false
	}
	exeName := filepath.Base(windows.UTF16ToString(buf[:size]))
	return strings.EqualFold(exeName, "CredentialUIBroker.exe")
}

func enumAuthPromptWindowsProc(hwnd, _ uintptr) uintptr {
	h := windows.Handle(hwnd)
	if isAuthPromptWindowClassOrProcess(h) {
		authEnumOut = append(authEnumOut, h)
	}
	return 1
}

func snapshotAuthPromptWindows() map[windows.Handle]struct{} {
	authEnumMu.Lock()
	defer authEnumMu.Unlock()
	authEnumOut = nil
	_, _, _ = procEnumWindows.Call(authEnumCB, 0)
	out := make(map[windows.Handle]struct{}, len(authEnumOut))
	for _, h := range authEnumOut {
		out[h] = struct{}{}
	}
	authEnumOut = nil
	return out
}

func focusAuthPromptWindow(hwnd windows.Handle) bool {
	if !isWindowHandleValid(hwnd) || !isWindowVisible(hwnd) {
		return false
	}
	if getForegroundWindow() == hwnd {
		return true
	}
	stdruntime.LockOSThread()
	defer stdruntime.UnlockOSThread()

	curTid := getCurrentThreadID()
	wndTid := getWindowThreadID(hwnd)
	fgTid := getWindowThreadID(getForegroundWindow())

	if attachThreadInput(curTid, fgTid, true) {
		defer attachThreadInput(curTid, fgTid, false)
	}
	if wndTid != curTid && attachThreadInput(wndTid, fgTid, true) {
		defer attachThreadInput(wndTid, fgTid, false)
	}
	if attachThreadInput(curTid, wndTid, true) {
		defer attachThreadInput(curTid, wndTid, false)
	}

	_, _, _ = procBringWindowToTop.Call(uintptr(hwnd))
	_, _, _ = procSetForegroundWindowWin.Call(uintptr(hwnd))
	return getForegroundWindow() == hwnd
}

func startAuthPromptForegroundWatcher(baseline map[windows.Handle]struct{}) (stop func(), seenPrompt func() windows.Handle) {
	stopCh := make(chan struct{})
	var once sync.Once
	var mu sync.Mutex
	var detected windows.Handle
	go func() {
		deadline := time.Now().Add(2500 * time.Millisecond)
		ticker := time.NewTicker(50 * time.Millisecond)
		defer ticker.Stop()
		bringAttempts := 0
		var target windows.Handle
		for {
			select {
			case <-stopCh:
				return
			case <-ticker.C:
				if time.Now().After(deadline) {
					return
				}
				if target == 0 || !isWindowHandleValid(target) || !isWindowVisible(target) {
					target = 0
					for h := range snapshotAuthPromptWindows() {
						if _, existed := baseline[h]; !existed {
							target = h
							mu.Lock()
							detected = h
							mu.Unlock()
							break
						}
					}
				}
				if target == 0 {
					continue
				}
				if getForegroundWindow() == target {
					return
				}
				if bringAttempts < 4 {
					bringAttempts++
					if focusAuthPromptWindow(target) {
						return
					}
				} else {
					return
				}
			}
		}
	}()
	stop = func() {
		once.Do(func() { close(stopCh) })
	}
	seenPrompt = func() windows.Handle {
		mu.Lock()
		defer mu.Unlock()
		return detected
	}
	return stop, seenPrompt
}

func restoreParentWindowAfterAuth(parentHwnd windows.Handle, brokerHwnd windows.Handle) {
	if brokerHwnd != 0 {
		deadline := time.Now().Add(250 * time.Millisecond)
		for time.Now().Before(deadline) {
			if !isWindowHandleValid(brokerHwnd) || !isWindowVisible(brokerHwnd) {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
	}
	allowAnyProcessForeground()
	if parentHwnd != 0 && isWindowHandleValid(parentHwnd) && !isWindowIconic(parentHwnd) {
		if getForegroundWindow() != parentHwnd {
			// Restore gently without HWND_TOPMOST pulsing so newly spawned viewer/terminal windows
			// are never pushed behind the console window.
			_ = focusAuthPromptWindow(parentHwnd)
		}
	}
}

type comObj struct {
	vtbl *[16]uintptr
}

func (o *comObj) queryInterface(iid *windows.GUID) (*comObj, int32) {
	if o == nil {
		return nil, -1
	}
	var out *comObj
	hr, _, _ := syscall.SyscallN(
		o.vtbl[0],
		uintptr(unsafe.Pointer(o)),
		uintptr(unsafe.Pointer(iid)),
		uintptr(unsafe.Pointer(&out)),
	)
	return out, int32(hr)
}

func (o *comObj) release() {
	if o == nil {
		return
	}
	_, _, _ = syscall.SyscallN(o.vtbl[2], uintptr(unsafe.Pointer(o)))
}

func createHString(s string) (uintptr, error) {
	u16, err := windows.UTF16FromString(s)
	if err != nil {
		return 0, err
	}
	var h uintptr
	length := uint32(len(u16) - 1)
	var ptr *uint16
	if length > 0 {
		ptr = &u16[0]
	}
	hr, _, _ := procWindowsCreateString.Call(uintptr(unsafe.Pointer(ptr)), uintptr(length), uintptr(unsafe.Pointer(&h)))
	stdruntime.KeepAlive(u16)
	if int32(hr) < 0 {
		return 0, fmt.Errorf("WindowsCreateString failed: 0x%08x", uint32(hr))
	}
	return h, nil
}

func deleteHString(h uintptr) {
	if h != 0 {
		_, _, _ = procWindowsDeleteString.Call(h)
	}
}

func waitWinRTAsyncOperation(op *comObj, timeout time.Duration) (uint32, bool, error) {
	info, hr := op.queryInterface(&iidAsyncInfo)
	if hr < 0 || info == nil {
		return 0, false, fmt.Errorf("QueryInterface(IAsyncInfo) failed: 0x%08x", uint32(hr))
	}
	defer info.release()

	deadline := time.Now().Add(timeout)
	for {
		var status uint32
		shr, _, _ := syscall.SyscallN(info.vtbl[7], uintptr(unsafe.Pointer(info)), uintptr(unsafe.Pointer(&status)))
		if int32(shr) < 0 {
			return 0, false, fmt.Errorf("IAsyncInfo.get_Status failed: 0x%08x", uint32(shr))
		}
		if status != winrtAsyncStatusStarted {
			if status == winrtAsyncStatusCanceled {
				return 0, true, nil
			}
			if status != winrtAsyncStatusCompleted {
				var errCode int32
				_, _, _ = syscall.SyscallN(info.vtbl[8], uintptr(unsafe.Pointer(info)), uintptr(unsafe.Pointer(&errCode)))
				return 0, false, fmt.Errorf("WinRT async error: 0x%08x", uint32(errCode))
			}
			var result uint32
			rhr, _, _ := syscall.SyscallN(op.vtbl[8], uintptr(unsafe.Pointer(op)), uintptr(unsafe.Pointer(&result)))
			if int32(rhr) < 0 {
				return 0, false, fmt.Errorf("IAsyncOperation.GetResults failed: 0x%08x", uint32(rhr))
			}
			return result, false, nil
		}
		if time.Now().After(deadline) {
			_, _, _ = syscall.SyscallN(info.vtbl[9], uintptr(unsafe.Pointer(info))) // Cancel
			return 0, true, nil
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func resolveAuthParentWindow(preferForeground bool) windows.Handle {
	if preferForeground {
		if fg := getForegroundWindow(); fg != 0 && isWindowHandleValid(fg) {
			return fg
		}
	}
	if hw := findOwnMainWindow(mainWindowTitle); hw != 0 && isWindowVisible(hw) && !isWindowIconic(hw) {
		return hw
	}
	if fg := getForegroundWindow(); fg != 0 && isWindowHandleValid(fg) {
		return fg
	}
	return 0
}

func checkWindowsHelloAvailability() (uint32, error) {
	stdruntime.LockOSThread()
	defer stdruntime.UnlockOSThread()

	hrInit, _, _ := procRoInitialize.Call(roInitMultithreaded)
	if int32(hrInit) == hrOK || int32(hrInit) == 1 /* S_FALSE */ {
		defer procRoUninitialize.Call()
	}

	className, err := createHString("Windows.Security.Credentials.UI.UserConsentVerifier")
	if err != nil {
		return 0, err
	}
	defer deleteHString(className)

	var statics *comObj
	hr, _, _ := procRoGetActivationFactory.Call(
		className,
		uintptr(unsafe.Pointer(&iidUserConsentVerifierStatics)),
		uintptr(unsafe.Pointer(&statics)),
	)
	if int32(hr) < 0 || statics == nil {
		return 0, fmt.Errorf("RoGetActivationFactory failed: 0x%08x", uint32(hr))
	}
	defer statics.release()

	var asyncOp *comObj
	chr, _, _ := syscall.SyscallN(statics.vtbl[6], uintptr(unsafe.Pointer(statics)), uintptr(unsafe.Pointer(&asyncOp)))
	if int32(chr) < 0 || asyncOp == nil {
		return 0, fmt.Errorf("CheckAvailabilityAsync failed: 0x%08x", uint32(chr))
	}
	defer asyncOp.release()

	avail, canceled, werr := waitWinRTAsyncOperation(asyncOp, 10*time.Second)
	if werr != nil {
		return 0, werr
	}
	if canceled {
		return 0, errConnectAuthCanceled
	}
	return avail, nil
}

// tryWindowsHelloVerify returns (handled, err). When handled is false, callers should fall back
// to classic CredUI + LogonUserW verification.
func tryWindowsHelloVerify(hwnd windows.Handle, message string) (bool, error) {
	stdruntime.LockOSThread()
	defer stdruntime.UnlockOSThread()

	hrInit, _, _ := procRoInitialize.Call(roInitMultithreaded)
	if int32(hrInit) == hrOK || int32(hrInit) == 1 /* S_FALSE */ {
		defer procRoUninitialize.Call()
	}

	className, err := createHString("Windows.Security.Credentials.UI.UserConsentVerifier")
	if err != nil {
		return false, err
	}
	defer deleteHString(className)

	var statics *comObj
	hr, _, _ := procRoGetActivationFactory.Call(
		className,
		uintptr(unsafe.Pointer(&iidUserConsentVerifierStatics)),
		uintptr(unsafe.Pointer(&statics)),
	)
	if int32(hr) < 0 || statics == nil {
		return false, fmt.Errorf("RoGetActivationFactory failed: 0x%08x", uint32(hr))
	}
	defer statics.release()

	var availOp *comObj
	ahr, _, _ := syscall.SyscallN(statics.vtbl[6], uintptr(unsafe.Pointer(statics)), uintptr(unsafe.Pointer(&availOp)))
	if int32(ahr) < 0 || availOp == nil {
		return false, fmt.Errorf("CheckAvailabilityAsync failed: 0x%08x", uint32(ahr))
	}
	avail, availCanceled, aerr := waitWinRTAsyncOperation(availOp, 10*time.Second)
	availOp.release()
	if aerr != nil || availCanceled {
		return false, aerr
	}
	switch avail {
	case ucvAvailAvailable:
		// Proceed with Windows Hello prompt.
	case ucvAvailDeviceNotPresent, ucvAvailNotConfigured, ucvAvailDisabledByPolicy:
		return false, nil
	case ucvAvailDeviceBusy:
		return true, errConnectAuthBusy
	default:
		return false, nil
	}

	interop, ihr := statics.queryInterface(&iidUserConsentVerifierInterop)
	if ihr < 0 || interop == nil {
		return false, fmt.Errorf("QueryInterface(IUserConsentVerifierInterop) failed: 0x%08x", uint32(ihr))
	}
	defer interop.release()

	msgH, merr := createHString(message)
	if merr != nil {
		return false, merr
	}
	defer deleteHString(msgH)

	var verifyOp *comObj
	allowAnyProcessForeground()
	baseline := snapshotAuthPromptWindows()
	stopWatch, seenPrompt := startAuthPromptForegroundWatcher(baseline)
	defer func() {
		stopWatch()
		restoreParentWindowAfterAuth(hwnd, seenPrompt())
	}()
	if hwnd != 0 {
		vhr, _, _ := syscall.SyscallN(
			interop.vtbl[6],
			uintptr(unsafe.Pointer(interop)),
			uintptr(hwnd),
			msgH,
			uintptr(unsafe.Pointer(&iidAsyncOpConsentResult)),
			uintptr(unsafe.Pointer(&verifyOp)),
		)
		if int32(vhr) < 0 || verifyOp == nil {
			return false, fmt.Errorf("RequestVerificationForWindowAsync failed: 0x%08x", uint32(vhr))
		}
	} else {
		vhr, _, _ := syscall.SyscallN(
			statics.vtbl[7],
			uintptr(unsafe.Pointer(statics)),
			msgH,
			uintptr(unsafe.Pointer(&verifyOp)),
		)
		if int32(vhr) < 0 || verifyOp == nil {
			return false, fmt.Errorf("RequestVerificationAsync failed: 0x%08x", uint32(vhr))
		}
	}
	defer verifyOp.release()

	res, canceled, werr := waitWinRTAsyncOperation(verifyOp, 3*time.Minute)
	if werr != nil {
		return false, werr
	}
	if canceled || res == ucvResultCanceled {
		return true, errConnectAuthCanceled
	}
	switch res {
	case ucvResultVerified:
		return true, nil
	case ucvResultDeviceNotPresent, ucvResultNotConfigured, ucvResultDisabledByPolicy:
		return false, nil
	case ucvResultDeviceBusy:
		return true, errConnectAuthBusy
	case ucvResultRetriesExhausted:
		return true, fmt.Errorf("验证尝试次数过多，请稍后重试")
	default:
		return true, fmt.Errorf("身份验证未通过")
	}
}

type credUIInfoW struct {
	cbSize         uint32
	hwndParent     windows.Handle
	pszMessageText *uint16
	pszCaptionText *uint16
	hbmBanner      windows.Handle
}

func promptClassicWindowsPassword(hwnd windows.Handle, title, subtitle string) error {
	const maxAttempts = 3
	baseMsg := subtitle
	for attempt := 0; attempt < maxAttempts; attempt++ {
		msg := baseMsg
		if attempt > 0 {
			msg = baseMsg + "\n密码不正确，请重试"
		}
		captionU16, _ := windows.UTF16PtrFromString(title)
		msgU16, _ := windows.UTF16PtrFromString(msg)
		info := credUIInfoW{
			cbSize:         uint32(unsafe.Sizeof(credUIInfoW{})),
			hwndParent:     hwnd,
			pszMessageText: msgU16,
			pszCaptionText: captionU16,
		}
		var authPkg uint32
		var outBuf uintptr
		var outBufSize uint32
		var save uint32
		flags := uint32(creduiWinEnumerateCurrentUser | creduiWinSecurePrompt)
		allowAnyProcessForeground()
		baseline := snapshotAuthPromptWindows()
		stopWatch, seenPrompt := startAuthPromptForegroundWatcher(baseline)
		ret, _, _ := procCredUIPromptForWindowsCredsW.Call(
			uintptr(unsafe.Pointer(&info)),
			0,
			uintptr(unsafe.Pointer(&authPkg)),
			0,
			0,
			uintptr(unsafe.Pointer(&outBuf)),
			uintptr(unsafe.Pointer(&outBufSize)),
			uintptr(unsafe.Pointer(&save)),
			uintptr(flags),
		)
		stopWatch()
		restoreParentWindowAfterAuth(hwnd, seenPrompt())
		stdruntime.KeepAlive(captionU16)
		stdruntime.KeepAlive(msgU16)

		if ret == errCancelled {
			return errConnectAuthCanceled
		}
		if ret != 0 {
			return fmt.Errorf("%w (错误码 %d)", errConnectAuthUnavailable, ret)
		}
		if outBuf == 0 || outBufSize == 0 {
			return errConnectAuthCanceled
		}

		userBuf := make([]uint16, 256)
		domainBuf := make([]uint16, 256)
		passBuf := make([]uint16, 256)
		userLen := uint32(len(userBuf))
		domainLen := uint32(len(domainBuf))
		passLen := uint32(len(passBuf))

		okUnpack, _, _ := procCredUnPackAuthenticationBufferW.Call(
			0,
			outBuf,
			uintptr(outBufSize),
			uintptr(unsafe.Pointer(&userBuf[0])),
			uintptr(unsafe.Pointer(&userLen)),
			uintptr(unsafe.Pointer(&domainBuf[0])),
			uintptr(unsafe.Pointer(&domainLen)),
			uintptr(unsafe.Pointer(&passBuf[0])),
			uintptr(unsafe.Pointer(&passLen)),
		)
		outSlice := unsafe.Slice((*byte)(unsafe.Pointer(outBuf)), outBufSize)
		clear(outSlice)
		_, _, _ = procCoTaskMemFree.Call(outBuf)

		if okUnpack == 0 {
			clear(passBuf)
			return fmt.Errorf("无法解析账户凭据，请使用传统账户密码或开启 Windows Hello")
		}

		user := windows.UTF16ToString(userBuf)
		domain := windows.UTF16ToString(domainBuf)
		if domain == "" {
			if idx := strings.IndexByte(user, '\\'); idx > 0 {
				domain = user[:idx]
				user = user[idx+1:]
			} else {
				domain = "."
			}
		}

		var token windows.Handle
		userPtr, _ := windows.UTF16PtrFromString(user)
		domainPtr, _ := windows.UTF16PtrFromString(domain)
		okLogon, _, logonErr := procLogonUserW.Call(
			uintptr(unsafe.Pointer(userPtr)),
			uintptr(unsafe.Pointer(domainPtr)),
			uintptr(unsafe.Pointer(&passBuf[0])),
			logon32LogonInteractive,
			logon32ProviderDefault,
			uintptr(unsafe.Pointer(&token)),
		)
		stdruntime.KeepAlive(userPtr)
		stdruntime.KeepAlive(domainPtr)
		clear(passBuf)

		if okLogon != 0 {
			if token != 0 {
				_ = windows.CloseHandle(token)
			}
			return nil
		}
		var errno syscall.Errno
		if e, ok := logonErr.(syscall.Errno); ok {
			errno = e
		}
		if errno == errBlankPassword {
			return errConnectAuthUnavailable
		}
		if errno == errAccountDisabled {
			return fmt.Errorf("当前账户已被禁用")
		}
		if errno == errLogonFailure {
			continue
		}
		return fmt.Errorf("账户密码验证失败（错误码 %d）", errno)
	}
	return fmt.Errorf("密码验证失败次数过多")
}

func platformAuthenticateUser(title, subtitle string, preferForeground bool) error {
	allowAnyProcessForeground()
	hwnd := resolveAuthParentWindow(preferForeground)
	msg := subtitle
	if strings.TrimSpace(msg) == "" {
		msg = title
	}
	if handled, err := tryWindowsHelloVerify(hwnd, msg); handled {
		return err
	}
	return promptClassicWindowsPassword(hwnd, title, msg)
}
