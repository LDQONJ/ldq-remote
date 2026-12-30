//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	installer "com.ldq/ldq-installer"
	"com.ldq/ldq-tunnel/winupdate"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	windowClassName = "LdqNativeInstallerWnd"
	wmAppProgress   = 0x8001 // WM_APP + 1

	wsOverlapped   = 0x00000000
	wsCaption      = 0x00C00000
	wsSysMenu      = 0x00080000
	wsMinimizeBox  = 0x00020000
	wsChild        = 0x40000000
	wsTabStop      = 0x00010000
	wsClipChildren = 0x02000000
	wsExAppWindow  = 0x00040000
	bsOwnerDraw    = 0x0000000B
	esAutoHScroll  = 0x00000080

	wmCreate            = 0x0001
	wmDestroy           = 0x0002
	wmSize              = 0x0005
	wmPaint             = 0x000F
	wmClose             = 0x0010
	wmEraseBkgnd        = 0x0014
	wmSetCursor         = 0x0020
	wmGetMinMaxInfo     = 0x0024
	wmSetFont           = 0x0030
	wmDrawItem          = 0x002B
	wmWindowPosChanging = 0x0046
	wmSetIcon           = 0x0080
	wmCommand           = 0x0111
	wmSysCommand        = 0x0112
	wmCtlColorEdit      = 0x0133
	wmMouseMove         = 0x0200
	wmMouseLeave        = 0x02A3
	wmDpiChanged        = 0x02E0

	swShowNormal  = 1
	swHide        = 0
	swpNoSize     = 0x0001
	swpNoZOrder   = 0x0004
	swpNoActivate = 0x0010
	scMaximize    = 0xF030
	dtLeft        = 0x0000
	dtCenter      = 0x0001
	dtRight       = 0x0002
	dtVCenter     = 0x0004
	dtWordBreak   = 0x0010
	dtSingleLine  = 0x0020
	dtEndEllipsis = 0x8000
	dtNoPrefix    = 0x0800
	transparentBk = 1
	idcArrow      = 32512
	idcHand       = 32649
	imageIcon     = 1
	iconBig       = 1
	iconSmall     = 0
	odsSelected   = 0x0001
	odsDisabled   = 0x0004
	smCxScreen    = 0
	smCyScreen    = 1
	bifReturnFS   = 0x00000001
	bifNewDialog  = 0x00000040

	idEditDir      = 101
	idBtnBrowse    = 102
	idChkDesktop   = 103
	idChkAutostart = 104
	idChkLaunch    = 105
	idChkPurgeData = 106
	idChkPurgeVDD  = 107
	idChkAddToPath = 108
	idChkVBCable   = 109
	idBtnPrimary   = 201
	idBtnCancel    = 202
	idBtnOpenLog   = 203
)

type uiPhase int

const (
	phaseConfig uiPhase = iota
	phaseWorking
	phaseDone
	phaseError
)

// Palette mirrors tools/ldq-remote/frontend/styles.css so the installer feels native to LDQ Remote.
type themePalette struct {
	isLight      bool
	bg           uint32
	surface      uint32
	elevated     uint32
	border       uint32
	borderStrong uint32
	text         uint32
	secondary    uint32
	muted        uint32
	primaryBg    uint32
	primaryHov   uint32
	primaryText  uint32
	danger       uint32
	dangerHov    uint32
	dangerTileBg uint32
	dangerTileBd uint32
	brandBlue    uint32
	brandTileBg  uint32
	brandTileBd  uint32
	success      uint32
	warning      uint32
	btnBg        uint32
	btnHov       uint32
	inputBg      uint32
	trackBg      uint32
}

func rgb(r, g, b byte) uint32 {
	return uint32(r) | uint32(g)<<8 | uint32(b)<<16
}

func loadThemePalette() themePalette {
	isLight := true
	if k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`, registry.QUERY_VALUE); err == nil {
		if v, _, vErr := k.GetIntegerValue("AppsUseLightTheme"); vErr == nil {
			isLight = v != 0
		}
		k.Close()
	}
	if isLight {
		return themePalette{
			isLight:      true,
			bg:           rgb(244, 245, 247), // #f4f5f7
			surface:      rgb(255, 255, 255), // #ffffff
			elevated:     rgb(243, 244, 246), // #f3f4f6
			border:       rgb(226, 228, 234), // #e2e4ea
			borderStrong: rgb(203, 208, 218), // #cbd0da
			text:         rgb(17, 24, 39),    // #111827
			secondary:    rgb(75, 85, 99),    // #4b5563
			muted:        rgb(107, 114, 128), // #6b7280
			primaryBg:    rgb(24, 24, 27),    // #18181b
			primaryHov:   rgb(39, 39, 42),    // #27272a
			primaryText:  rgb(255, 255, 255),
			danger:       rgb(220, 38, 38),
			dangerHov:    rgb(185, 28, 28),
			dangerTileBg: rgb(254, 242, 242),
			dangerTileBd: rgb(254, 202, 202),
			brandBlue:    rgb(0, 120, 255),
			brandTileBg:  rgb(239, 246, 255),
			brandTileBd:  rgb(219, 234, 254),
			success:      rgb(22, 163, 74),
			warning:      rgb(217, 119, 6),
			btnBg:        rgb(255, 255, 255),
			btnHov:       rgb(243, 244, 246),
			inputBg:      rgb(248, 249, 251), // #f8f9fb
			trackBg:      rgb(226, 228, 234),
		}
	}
	return themePalette{
		isLight:      false,
		bg:           rgb(10, 10, 12),    // #0a0a0c
		surface:      rgb(19, 19, 22),    // #131316
		elevated:     rgb(27, 27, 32),    // #1b1b20
		border:       rgb(39, 39, 46),    // #27272e
		borderStrong: rgb(63, 63, 70),    // #3f3f46
		text:         rgb(250, 250, 250), // #fafafa
		secondary:    rgb(161, 161, 170), // #a1a1aa
		muted:        rgb(113, 113, 122), // #71717a
		primaryBg:    rgb(250, 250, 250), // #fafafa
		primaryHov:   rgb(228, 228, 231), // #e4e4e7
		primaryText:  rgb(9, 9, 11),      // #09090b
		danger:       rgb(239, 68, 68),
		dangerHov:    rgb(220, 38, 38),
		dangerTileBg: rgb(39, 18, 20),
		dangerTileBd: rgb(69, 26, 30),
		brandBlue:    rgb(59, 130, 246),
		brandTileBg:  rgb(17, 26, 44),
		brandTileBd:  rgb(30, 48, 82),
		success:      rgb(52, 199, 89),
		warning:      rgb(245, 158, 11),
		btnBg:        rgb(27, 27, 32),
		btnHov:       rgb(39, 39, 46),
		inputBg:      rgb(14, 14, 17),
		trackBg:      rgb(39, 39, 46),
	}
}

type winRect struct {
	Left, Top, Right, Bottom int32
}

type winSize struct {
	Cx, Cy int32
}

type bitmapInfoHeader struct {
	BiSize          uint32
	BiWidth         int32
	BiHeight        int32
	BiPlanes        uint16
	BiBitCount      uint16
	BiCompression   uint32
	BiSizeImage     uint32
	BiXPelsPerMeter int32
	BiYPelsPerMeter int32
	BiClrUsed       uint32
	BiClrImportant  uint32
}

type paintStruct struct {
	HDC         windows.Handle
	FErase      int32
	RcPaint     winRect
	FRestore    int32
	FIncUpdate  int32
	RgbReserved [32]byte
}

type wndClassExW struct {
	CbSize        uint32
	Style         uint32
	LpfnWndProc   uintptr
	CbClsExtra    int32
	CbWndExtra    int32
	HInstance     windows.Handle
	HIcon         windows.Handle
	HCursor       windows.Handle
	HbrBackground windows.Handle
	LpszMenuName  *uint16
	LpszClassName *uint16
	HIconSm       windows.Handle
}

type winPoint struct {
	X, Y int32
}

type minMaxInfo struct {
	PtReserved     winPoint
	PtMaxSize      winPoint
	PtMaxPosition  winPoint
	PtMinTrackSize winPoint
	PtMaxTrackSize winPoint
}

type windowPos struct {
	Hwnd            windows.Handle
	HwndInsertAfter windows.Handle
	X, Y            int32
	Cx, Cy          int32
	Flags           uint32
}

type winMsg struct {
	HWnd    windows.Handle
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	PtX     int32
	PtY     int32
}

type drawItemStruct struct {
	CtlType    uint32
	CtlID      uint32
	ItemID     uint32
	ItemAction uint32
	ItemState  uint32
	HwndItem   windows.Handle
	HDC        windows.Handle
	RcItem     winRect
	ItemData   uintptr
}

type browseInfoW struct {
	HwndOwner      windows.Handle
	PidlRoot       uintptr
	PszDisplayName *uint16
	LpszTitle      *uint16
	UlFlags        uint32
	Lpfn           uintptr
	LParam         uintptr
	IImage         int32
}

type trackMouseEvent struct {
	CbSize      uint32
	DwFlags     uint32
	HwndTrack   windows.Handle
	DwHoverTime uint32
}

var (
	modUser32               = windows.NewLazySystemDLL("user32.dll")
	modGdi32                = windows.NewLazySystemDLL("gdi32.dll")
	modDwmapi               = windows.NewLazySystemDLL("dwmapi.dll")
	modShell32UI            = windows.NewLazySystemDLL("shell32.dll")
	modOle32UI              = windows.NewLazySystemDLL("ole32.dll")
	procRegisterClassExW    = modUser32.NewProc("RegisterClassExW")
	procCreateWindowExW     = modUser32.NewProc("CreateWindowExW")
	procDefWindowProcW      = modUser32.NewProc("DefWindowProcW")
	procDestroyWindow       = modUser32.NewProc("DestroyWindow")
	procGetMessageW         = modUser32.NewProc("GetMessageW")
	procTranslateMessage    = modUser32.NewProc("TranslateMessage")
	procDispatchMessageW    = modUser32.NewProc("DispatchMessageW")
	procPostQuitMessage     = modUser32.NewProc("PostQuitMessage")
	procPostMessageW        = modUser32.NewProc("PostMessageW")
	procSendMessageW        = modUser32.NewProc("SendMessageW")
	procShowWindow          = modUser32.NewProc("ShowWindow")
	procUpdateWindow        = modUser32.NewProc("UpdateWindow")
	procEnableWindow        = modUser32.NewProc("EnableWindow")
	procInvalidateRect      = modUser32.NewProc("InvalidateRect")
	procBeginPaint          = modUser32.NewProc("BeginPaint")
	procEndPaint            = modUser32.NewProc("EndPaint")
	procDrawTextW           = modUser32.NewProc("DrawTextW")
	procLoadCursorW         = modUser32.NewProc("LoadCursorW")
	procSetCursor           = modUser32.NewProc("SetCursor")
	procLoadImageW          = modUser32.NewProc("LoadImageW")
	procGetSystemMetrics         = modUser32.NewProc("GetSystemMetrics")
	procGetDpiForWindow          = modUser32.NewProc("GetDpiForWindow")
	procGetDpiForSystem          = modUser32.NewProc("GetDpiForSystem")
	procSetDpiAwarenessContext   = modUser32.NewProc("SetProcessDpiAwarenessContext")
	procAdjustWindowRectEx       = modUser32.NewProc("AdjustWindowRectEx")
	procAdjustWindowRectExForDpi = modUser32.NewProc("AdjustWindowRectExForDpi")
	procGetDC                    = modUser32.NewProc("GetDC")
	procReleaseDC                = modUser32.NewProc("ReleaseDC")
	procSetWindowPos             = modUser32.NewProc("SetWindowPos")
	procMoveWindow               = modUser32.NewProc("MoveWindow")
	procIsIconic                 = modUser32.NewProc("IsIconic")
	procGetWindowRect            = modUser32.NewProc("GetWindowRect")
	procGetWindowTextLength      = modUser32.NewProc("GetWindowTextLengthW")
	procGetWindowTextW      = modUser32.NewProc("GetWindowTextW")
	procSetWindowTextW      = modUser32.NewProc("SetWindowTextW")
	procGetClientRect       = modUser32.NewProc("GetClientRect")
	procMessageBoxW         = modUser32.NewProc("MessageBoxW")
	procSetForegroundWindow = modUser32.NewProc("SetForegroundWindow")
	procSetFocus            = modUser32.NewProc("SetFocus")
	procGetDlgCtrlID        = modUser32.NewProc("GetDlgCtrlID")
	procSetWindowLongPtrW   = modUser32.NewProc("SetWindowLongPtrW")
	procGetWindowLongPtrW   = modUser32.NewProc("GetWindowLongPtrW")
	procCallWindowProcW     = modUser32.NewProc("CallWindowProcW")
	procTrackMouseEvent     = modUser32.NewProc("TrackMouseEvent")
	procIsDialogMessageW    = modUser32.NewProc("IsDialogMessageW")

	procCreateFontW          = modGdi32.NewProc("CreateFontW")
	procCreateSolidBrush     = modGdi32.NewProc("CreateSolidBrush")
	procSelectObject         = modGdi32.NewProc("SelectObject")
	procDeleteObject         = modGdi32.NewProc("DeleteObject")
	procSetBkMode            = modGdi32.NewProc("SetBkMode")
	procSetBkColor           = modGdi32.NewProc("SetBkColor")
	procSetTextColor         = modGdi32.NewProc("SetTextColor")
	procCreateCompatibleDC   = modGdi32.NewProc("CreateCompatibleDC")
	procCreateDIBSection     = modGdi32.NewProc("CreateDIBSection")
	procDeleteDC             = modGdi32.NewProc("DeleteDC")
	procBitBlt               = modGdi32.NewProc("BitBlt")
	procGdiFlush             = modGdi32.NewProc("GdiFlush")
	procGetTextExtentPoint32 = modGdi32.NewProc("GetTextExtentPoint32W")
	procDwmSetWindowAttr     = modDwmapi.NewProc("DwmSetWindowAttribute")
	procSHBrowseForFolderW   = modShell32UI.NewProc("SHBrowseForFolderW")
	procSHGetPathFromIDListW = modShell32UI.NewProc("SHGetPathFromIDListW")
	procCoTaskMemFree        = modOle32UI.NewProc("CoTaskMemFree")

	activeUI    *installerUI
	origBtnProc uintptr
	hHandCursor windows.Handle
	wndProcCB   = syscall.NewCallback(mainWndProc)
	btnProcCB   = syscall.NewCallback(hoverBtnProc)
)

type installerUI struct {
	hwnd        windows.Handle
	hInst       windows.Handle
	hIcon       windows.Handle
	hIconSmall  windows.Handle
	dpi         int32
	clientW     int32
	clientH     int32
	targetWinW  int32
	targetWinH  int32
	winStyle    uint32
	winExStyle  uint32
	uiLogger    *winupdate.Logger
	pal         themePalette
	fontTitle   windows.Handle
	fontSub     windows.Handle
	fontBody    windows.Handle
	fontBold    windows.Handle
	fontBadge   windows.Handle
	inputBrush  windows.Handle
	pkg         *installer.OpenedPackage
	isUninstall bool
	targetDir   string
	opts        winupdate.CLIOptions
	phase       uiPhase
	isUpgrade   bool

	editDir      windows.Handle
	btnBrowse    windows.Handle
	chkDesktop   windows.Handle
	chkAutostart windows.Handle
	chkAddToPath windows.Handle
	chkVBCable   windows.Handle
	chkLaunch    windows.Handle
	chkPurgeData windows.Handle
	chkPurgeVDD  windows.Handle
	btnPrimary   windows.Handle
	btnCancel    windows.Handle
	btnOpenLog   windows.Handle

	hoverID       uint32
	optDesktop              bool
	optAutostart            bool
	optAddToPath            bool
	optVBCable              bool
	vbCableAlreadyInstalled bool
	optLaunch               bool
	optPurgeData  bool
	optPurgeVDD   bool
	cutoverActive bool
	cancelCh      chan struct{}
	canceledSent  bool

	mu       sync.Mutex
	progress winupdate.ProgressUpdate
	exitCode int
}

func (u *installerUI) px(v int32) int32 {
	if u.dpi <= 0 {
		return v
	}
	return int32(float64(v)*float64(u.dpi)/96.0 + 0.5)
}

func (u *installerUI) pxf(v float64) float64 {
	if u.dpi <= 0 {
		return v
	}
	return v * float64(u.dpi) / 96.0
}

func mustUTF16(s string) *uint16 {
	p, _ := windows.UTF16PtrFromString(s)
	return p
}

func setText(hwnd windows.Handle, s string) {
	if hwnd != 0 {
		procSetWindowTextW.Call(uintptr(hwnd), uintptr(unsafe.Pointer(mustUTF16(s))))
	}
}

func getText(hwnd windows.Handle) string {
	n, _, _ := procGetWindowTextLength.Call(uintptr(hwnd))
	if n == 0 {
		return ""
	}
	buf := make([]uint16, n+1)
	procGetWindowTextW.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return windows.UTF16ToString(buf)
}

func showCtrl(hwnd windows.Handle, visible bool) {
	if hwnd == 0 {
		return
	}
	cmd := uintptr(swHide)
	if visible {
		cmd = uintptr(swShowNormal)
	}
	procShowWindow.Call(uintptr(hwnd), cmd)
}

func enableCtrl(hwnd windows.Handle, enabled bool) {
	if hwnd == 0 {
		return
	}
	v := uintptr(0)
	if enabled {
		v = 1
	}
	procEnableWindow.Call(uintptr(hwnd), v)
}

func createSurface(hdc windows.Handle, w, h int32) (windows.Handle, windows.Handle, windows.Handle, bgraCanvas) {
	memDC, _, _ := procCreateCompatibleDC.Call(uintptr(hdc))
	bi := bitmapInfoHeader{
		BiSize:        uint32(unsafe.Sizeof(bitmapInfoHeader{})),
		BiWidth:       w,
		BiHeight:      -h, // negative for top-down BGRA layout
		BiPlanes:      1,
		BiBitCount:    32,
		BiCompression: 0,
	}
	var bits uintptr
	hbmp, _, _ := procCreateDIBSection.Call(memDC, uintptr(unsafe.Pointer(&bi)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if hbmp == 0 || bits == 0 {
		procDeleteDC.Call(memDC)
		return 0, 0, 0, bgraCanvas{}
	}
	oldBmp, _, _ := procSelectObject.Call(memDC, hbmp)
	pix := unsafe.Slice((*byte)(unsafe.Pointer(bits)), int(w)*int(h)*4)
	return windows.Handle(memDC), windows.Handle(hbmp), windows.Handle(oldBmp), bgraCanvas{pix: pix, w: int(w), h: int(h)}
}

func blitAndFreeSurface(dstDC, memDC, hbmp, oldBmp windows.Handle, x, y, w, h int32) {
	procBitBlt.Call(uintptr(dstDC), uintptr(x), uintptr(y), uintptr(w), uintptr(h), uintptr(memDC), 0, 0, 0x00CC0020)
	procSelectObject.Call(uintptr(memDC), uintptr(oldBmp))
	procDeleteObject.Call(uintptr(hbmp))
	procDeleteDC.Call(uintptr(memDC))
}

func drawTextRect(hdc windows.Handle, font windows.Handle, color uint32, text string, rc winRect, flags uint32) {
	oldF, _, _ := procSelectObject.Call(uintptr(hdc), uintptr(font))
	procSetBkMode.Call(uintptr(hdc), transparentBk)
	procSetTextColor.Call(uintptr(hdc), uintptr(color))
	procDrawTextW.Call(uintptr(hdc), uintptr(unsafe.Pointer(mustUTF16(text))), ^uintptr(0), uintptr(unsafe.Pointer(&rc)), uintptr(flags|dtNoPrefix))
	procSelectObject.Call(uintptr(hdc), oldF)
}

func measureTextWidth(hdc windows.Handle, font windows.Handle, text string) int32 {
	oldF, _, _ := procSelectObject.Call(uintptr(hdc), uintptr(font))
	u16, _ := windows.UTF16FromString(text)
	var sz winSize
	if len(u16) > 1 {
		procGetTextExtentPoint32.Call(uintptr(hdc), uintptr(unsafe.Pointer(&u16[0])), uintptr(len(u16)-1), uintptr(unsafe.Pointer(&sz)))
	}
	procSelectObject.Call(uintptr(hdc), oldF)
	return sz.Cx
}

func adjustWindowRectForDPI(rc *winRect, style, exStyle uint32, dpi int32) {
	if procAdjustWindowRectExForDpi.Find() == nil && dpi > 0 {
		if r, _, _ := procAdjustWindowRectExForDpi.Call(uintptr(unsafe.Pointer(rc)), uintptr(style), 0, uintptr(exStyle), uintptr(dpi)); r != 0 {
			return
		}
	}
	procAdjustWindowRectEx.Call(uintptr(unsafe.Pointer(rc)), uintptr(style), 0, uintptr(exStyle))
}

func initialSystemDPI() int32 {
	if procGetDpiForSystem.Find() == nil {
		if d, _, _ := procGetDpiForSystem.Call(); d >= 96 {
			return int32(d)
		}
	}
	return 96
}

func (u *installerUI) measureLaunchCtrlWidth() int32 {
	if u.hwnd == 0 || u.fontBody == 0 {
		return u.px(136)
	}
	hdc, _, _ := procGetDC.Call(uintptr(u.hwnd))
	if hdc == 0 {
		return u.px(136)
	}
	defer procReleaseDC.Call(uintptr(u.hwnd), hdc)
	tw := measureTextWidth(windows.Handle(hdc), u.fontBody, "打开 "+winupdate.AppDisplayName)
	return u.px(16) + u.px(10) + tw + u.px(8)
}

func (u *installerUI) currentLayout() uiLayout {
	u.mu.Lock()
	hasExtra := u.progress.Warning != "" || u.progress.NeedsRestart
	u.mu.Unlock()
	cw, ch := u.clientW, u.clientH
	if cw <= 0 || ch <= 0 {
		var cr winRect
		procGetClientRect.Call(uintptr(u.hwnd), uintptr(unsafe.Pointer(&cr)))
		cw, ch = cr.Right, cr.Bottom
	}
	return computeLayout(cw, ch, u.dpi, u.isUninstall, hasExtra, u.measureLaunchCtrlWidth())
}

func (u *installerUI) logUI(format string, args ...any) {
	if u != nil && u.uiLogger != nil {
		u.uiLogger.Logf("[ui] "+format, args...)
	}
}

func (u *installerUI) updateTargetOuterSize() {
	dw, dh := defaultClientSize(u.isUninstall)
	rc := winRect{Right: scalePx(dw, u.dpi), Bottom: scalePx(dh, u.dpi)}
	adjustWindowRectForDPI(&rc, u.winStyle, u.winExStyle, u.dpi)
	u.targetWinW = rc.Right - rc.Left
	u.targetWinH = rc.Bottom - rc.Top
}

func runInstallerGUI(pkg *installer.OpenedPackage, isUninstall bool, opts winupdate.CLIOptions) int {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	if procSetDpiAwarenessContext.Find() == nil {
		procSetDpiAwarenessContext.Call(^uintptr(3)) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2
	}

	var hInst windows.Handle
	_ = windows.GetModuleHandleEx(0, nil, &hInst)

	targetDir := strings.TrimSpace(opts.InstallDir)
	if isUninstall {
		if targetDir == "" {
			if selfExe, err := os.Executable(); err == nil {
				targetDir = filepath.Dir(selfExe)
			}
		}
		if !winupdate.HasExistingInstallInDir(targetDir) {
			targetDir = winupdate.DetectDefaultInstallDir()
		}
	} else if targetDir == "" {
		targetDir = winupdate.DetectDefaultInstallDir()
	}

	isUpgrade := !isUninstall && winupdate.HasExistingInstallInDir(targetDir)
	optAutostart := winupdate.GetAutostartEnabled()
	if opts.AutostartSet {
		optAutostart = opts.Autostart
	}
	optDesktop := !isUpgrade
	if opts.DesktopIconSet {
		optDesktop = opts.DesktopIcon
	}
	optAddToPath := true
	if opts.AddToPathSet {
		optAddToPath = opts.AddToPath
	}
	vbInstalled := false
	if !isUninstall {
		if ok, err := vbCableInstalled(); err == nil && ok {
			vbInstalled = true
		}
	}
	optVBCable := !vbInstalled && opts.InstallVBCable

	initDPI := initialSystemDPI()
	initW, initH := defaultClientSize(isUninstall)
	style := uint32(wsOverlapped | wsCaption | wsSysMenu | wsMinimizeBox | wsClipChildren)
	exStyle := uint32(wsExAppWindow)
	logger := winupdate.OpenLogger("")
	defer logger.Close()

	ui := &installerUI{
		hInst:        hInst,
		dpi:          initDPI,
		clientW:      scalePx(initW, initDPI),
		clientH:      scalePx(initH, initDPI),
		winStyle:     style,
		winExStyle:   exStyle,
		uiLogger:     logger,
		pal:          loadThemePalette(),
		pkg:          pkg,
		isUninstall:  isUninstall,
		targetDir:    targetDir,
		opts:         opts,
		phase:        phaseConfig,
		isUpgrade:    isUpgrade,
		optDesktop:              optDesktop,
		optAutostart:            optAutostart,
		optAddToPath:            optAddToPath,
		optVBCable:              optVBCable,
		vbCableAlreadyInstalled: vbInstalled,
		optLaunch:               true,
		exitCode:     0,
	}
	ui.updateTargetOuterSize()
	activeUI = ui

	cursor, _, _ := procLoadCursorW.Call(0, uintptr(idcArrow))
	handC, _, _ := procLoadCursorW.Call(0, uintptr(idcHand))
	hHandCursor = windows.Handle(handC)
	iconBigH, _, _ := procLoadImageW.Call(uintptr(hInst), 1, imageIcon, 48, 48, 0)
	iconSmallH, _, _ := procLoadImageW.Call(uintptr(hInst), 1, imageIcon, 16, 16, 0)
	ui.hIcon = windows.Handle(iconBigH)
	ui.hIconSmall = windows.Handle(iconSmallH)

	cls := wndClassExW{
		CbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		LpfnWndProc:   wndProcCB,
		HInstance:     hInst,
		HIcon:         ui.hIcon,
		HIconSm:       ui.hIconSmall,
		HCursor:       windows.Handle(cursor),
		LpszClassName: mustUTF16(windowClassName),
	}
	if r, _, err := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&cls))); r == 0 {
		msg := fmt.Sprintf("注册安装窗口类失败: %v", err)
		procMessageBoxW.Call(0, uintptr(unsafe.Pointer(mustUTF16(msg))), uintptr(unsafe.Pointer(mustUTF16(winupdate.AppDisplayName))), 0x10)
		return 1
	}

	title := winupdate.AppDisplayName
	if isUninstall {
		title = "卸载 " + winupdate.AppDisplayName
	}

	winW := ui.targetWinW
	winH := ui.targetWinH
	scrW, _, _ := procGetSystemMetrics.Call(smCxScreen)
	scrH, _, _ := procGetSystemMetrics.Call(smCyScreen)
	posX := (int32(scrW) - winW) / 2
	posY := (int32(scrH) - winH) / 2

	hwnd, _, err := procCreateWindowExW.Call(
		uintptr(exStyle),
		uintptr(unsafe.Pointer(mustUTF16(windowClassName))),
		uintptr(unsafe.Pointer(mustUTF16(title))),
		uintptr(style),
		uintptr(posX), uintptr(posY),
		uintptr(winW), uintptr(winH),
		0, 0, uintptr(hInst), 0,
	)
	if hwnd == 0 {
		msg := fmt.Sprintf("创建安装窗口失败: %v", err)
		procMessageBoxW.Call(0, uintptr(unsafe.Pointer(mustUTF16(msg))), uintptr(unsafe.Pointer(mustUTF16(winupdate.AppDisplayName))), 0x10)
		return 1
	}

	if ui.hIcon != 0 {
		procSendMessageW.Call(hwnd, wmSetIcon, iconBig, uintptr(ui.hIcon))
	}
	if ui.hIconSmall != 0 {
		procSendMessageW.Call(hwnd, wmSetIcon, iconSmall, uintptr(ui.hIconSmall))
	}
	applyDWMWindowStyle(windows.Handle(hwnd), ui.pal)

	// Re-sync client dimensions in case the monitor DPI differs from system DPI.
	actualDPI, _, _ := procGetDpiForWindow.Call(hwnd)
	if actualDPI >= 96 && int32(actualDPI) != ui.dpi {
		ui.dpi = int32(actualDPI)
		ui.updateTargetOuterSize()
		winW, winH = ui.targetWinW, ui.targetWinH
		posX = (int32(scrW) - winW) / 2
		posY = (int32(scrH) - winH) / 2
		procSetWindowPos.Call(hwnd, 0, uintptr(posX), uintptr(posY), uintptr(winW), uintptr(winH), swpNoZOrder|swpNoActivate)
		ui.createFonts()
	}
	var cr, wr winRect
	procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&cr)))
	procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&wr)))
	if cr.Right > 0 && cr.Bottom > 0 {
		ui.clientW, ui.clientH = cr.Right, cr.Bottom
	}
	ui.logUI("init initDPI=%d actualDPI=%d scr=%dx%d targetOuter=%dx%d client=%dx%d wr=%+v",
		initDPI, actualDPI, scrW, scrH, ui.targetWinW, ui.targetWinH, ui.clientW, ui.clientH, wr)
	ui.layoutControls()

	procShowWindow.Call(hwnd, swShowNormal)
	procUpdateWindow.Call(hwnd)
	procSetForegroundWindow.Call(hwnd)

	var m winMsg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		handled, _, _ := procIsDialogMessageW.Call(hwnd, uintptr(unsafe.Pointer(&m)))
		if handled == 0 {
			procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
			procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
		}
	}
	ui.destroyResources()
	return ui.exitCode
}

func applyDWMWindowStyle(hwnd windows.Handle, pal themePalette) {
	dark := uint32(1)
	if pal.isLight {
		dark = 0
	}
	// Match caption color seamlessly to pal.bg so there is no double-header divider line.
	procDwmSetWindowAttr.Call(uintptr(hwnd), 20, uintptr(unsafe.Pointer(&dark)), 4)
	procDwmSetWindowAttr.Call(uintptr(hwnd), 19, uintptr(unsafe.Pointer(&dark)), 4)
	procDwmSetWindowAttr.Call(uintptr(hwnd), 35, uintptr(unsafe.Pointer(&pal.bg)), 4)
	procDwmSetWindowAttr.Call(uintptr(hwnd), 36, uintptr(unsafe.Pointer(&pal.secondary)), 4)
	procDwmSetWindowAttr.Call(uintptr(hwnd), 34, uintptr(unsafe.Pointer(&pal.border)), 4)
	round := uint32(2) // DWMWCP_ROUND
	procDwmSetWindowAttr.Call(uintptr(hwnd), 33, uintptr(unsafe.Pointer(&round)), 4)
}

func (u *installerUI) makeFont(heightPx int32, weight int32) windows.Handle {
	h := -u.px(heightPx)
	f, _, _ := procCreateFontW.Call(
		uintptr(int32(h)), 0, 0, 0, uintptr(weight),
		0, 0, 0, 1, 0, 0, 5, 0,
		uintptr(unsafe.Pointer(mustUTF16("Microsoft YaHei UI"))),
	)
	return windows.Handle(f)
}

func (u *installerUI) createFonts() {
	for _, f := range []*windows.Handle{&u.fontTitle, &u.fontSub, &u.fontBody, &u.fontBold, &u.fontBadge} {
		if *f != 0 {
			procDeleteObject.Call(uintptr(*f))
			*f = 0
		}
	}
	u.fontTitle = u.makeFont(16, 600)
	u.fontSub = u.makeFont(12, 400)
	u.fontBody = u.makeFont(13, 400)
	u.fontBold = u.makeFont(13, 600)
	u.fontBadge = u.makeFont(11, 500)
	if u.editDir != 0 {
		procSendMessageW.Call(uintptr(u.editDir), wmSetFont, uintptr(u.fontBody), 1)
	}
}

func (u *installerUI) destroyResources() {
	for _, f := range []windows.Handle{u.fontTitle, u.fontSub, u.fontBody, u.fontBold, u.fontBadge, u.inputBrush} {
		if f != 0 {
			procDeleteObject.Call(uintptr(f))
		}
	}
	if u.hIcon != 0 {
		modUser32.NewProc("DestroyIcon").Call(uintptr(u.hIcon))
	}
	if u.hIconSmall != 0 {
		modUser32.NewProc("DestroyIcon").Call(uintptr(u.hIconSmall))
	}
}

func (u *installerUI) createCtrl(className, text string, style uint32, id int) windows.Handle {
	h, _, _ := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(mustUTF16(className))),
		uintptr(unsafe.Pointer(mustUTF16(text))),
		uintptr(wsChild|style),
		0, 0, 10, 10,
		uintptr(u.hwnd),
		uintptr(id),
		uintptr(u.hInst),
		0,
	)
	return windows.Handle(h)
}

func (u *installerUI) subclassHover(hwnd windows.Handle) {
	if hwnd == 0 {
		return
	}
	prev, _, _ := procGetWindowLongPtrW.Call(uintptr(hwnd), ^uintptr(3))
	if origBtnProc == 0 {
		origBtnProc = prev
	}
	procSetWindowLongPtrW.Call(uintptr(hwnd), ^uintptr(3), btnProcCB)
}

func hoverBtnProc(hwnd windows.Handle, msg uint32, wp, lp uintptr) uintptr {
	if activeUI != nil {
		idRet, _, _ := procGetDlgCtrlID.Call(uintptr(hwnd))
		id := uint32(idRet)
		switch msg {
		case wmSetCursor:
			if hHandCursor != 0 {
				procSetCursor.Call(uintptr(hHandCursor))
				return 1
			}
		case wmMouseMove:
			if activeUI.hoverID != id {
				activeUI.hoverID = id
				procInvalidateRect.Call(uintptr(hwnd), 0, 0)
				tme := trackMouseEvent{CbSize: uint32(unsafe.Sizeof(trackMouseEvent{})), DwFlags: 2, HwndTrack: hwnd}
				procTrackMouseEvent.Call(uintptr(unsafe.Pointer(&tme)))
			}
		case wmMouseLeave:
			if activeUI.hoverID == id {
				activeUI.hoverID = 0
				procInvalidateRect.Call(uintptr(hwnd), 0, 0)
			}
		}
	}
	ret, _, _ := procCallWindowProcW.Call(origBtnProc, uintptr(hwnd), uintptr(msg), wp, lp)
	return ret
}

func moveCtrlRect(hwnd windows.Handle, r uiRect) {
	if hwnd == 0 {
		return
	}
	procMoveWindow.Call(uintptr(hwnd), uintptr(r.X), uintptr(r.Y), uintptr(r.W), uintptr(r.H), 1)
}

func (u *installerUI) initControls() {
	b, _, _ := procCreateSolidBrush.Call(uintptr(u.pal.inputBg))
	u.inputBrush = windows.Handle(b)
	u.createFonts()

	if !u.isUninstall {
		u.editDir = u.createCtrl("EDIT", u.targetDir, esAutoHScroll|wsTabStop, idEditDir)
		procSendMessageW.Call(uintptr(u.editDir), wmSetFont, uintptr(u.fontBody), 1)
		u.btnBrowse = u.createCtrl("BUTTON", "浏览", bsOwnerDraw|wsTabStop, idBtnBrowse)
		u.chkDesktop = u.createCtrl("BUTTON", "创建桌面快捷方式", bsOwnerDraw|wsTabStop, idChkDesktop)
		u.chkAutostart = u.createCtrl("BUTTON", "开机自动启动", bsOwnerDraw|wsTabStop, idChkAutostart)
		u.chkAddToPath = u.createCtrl("BUTTON", "添加到系统环境变量 PATH（支持直接运行 ldq）", bsOwnerDraw|wsTabStop, idChkAddToPath)
		vbLabel := "安装 VB-CABLE 虚拟麦克风驱动（仅串流麦克风需要）"
		if u.vbCableAlreadyInstalled {
			vbLabel = "已安装 VB-CABLE 虚拟麦克风驱动（无需重复安装）"
		}
		u.chkVBCable = u.createCtrl("BUTTON", vbLabel, bsOwnerDraw|wsTabStop, idChkVBCable)
		u.chkLaunch = u.createCtrl("BUTTON", "打开 "+winupdate.AppDisplayName, bsOwnerDraw|wsTabStop, idChkLaunch)
		for _, h := range []windows.Handle{u.btnBrowse, u.chkDesktop, u.chkAutostart, u.chkAddToPath, u.chkVBCable, u.chkLaunch} {
			u.subclassHover(h)
		}
		if u.vbCableAlreadyInstalled {
			enableCtrl(u.chkVBCable, false)
		}
	} else {
		u.chkPurgeData = u.createCtrl("BUTTON", "清除配对数据与配置", bsOwnerDraw|wsTabStop, idChkPurgeData)
		u.chkPurgeVDD = u.createCtrl("BUTTON", "卸载虚拟显示器驱动", bsOwnerDraw|wsTabStop, idChkPurgeVDD)
		u.subclassHover(u.chkPurgeData)
		u.subclassHover(u.chkPurgeVDD)
	}

	u.btnPrimary = u.createCtrl("BUTTON", "", bsOwnerDraw|wsTabStop, idBtnPrimary)
	u.btnCancel = u.createCtrl("BUTTON", "取消", bsOwnerDraw|wsTabStop, idBtnCancel)
	u.btnOpenLog = u.createCtrl("BUTTON", "日志", bsOwnerDraw|wsTabStop, idBtnOpenLog)
	for _, h := range []windows.Handle{u.btnPrimary, u.btnCancel, u.btnOpenLog} {
		u.subclassHover(h)
	}
	u.layoutControls()
	u.syncPhaseVisibility()
}

func (u *installerUI) layoutControls() {
	l := u.currentLayout()
	if !u.isUninstall {
		moveCtrlRect(u.editDir, l.EditDir)
		moveCtrlRect(u.btnBrowse, l.BtnBrowse)
		moveCtrlRect(u.chkDesktop, l.ChkDesktop)
		moveCtrlRect(u.chkAutostart, l.ChkAutostart)
		moveCtrlRect(u.chkAddToPath, l.ChkAddToPath)
		moveCtrlRect(u.chkVBCable, l.ChkVBCable)
		moveCtrlRect(u.chkLaunch, l.ChkLaunch)
	} else {
		moveCtrlRect(u.chkPurgeData, l.ChkPurgeData)
		moveCtrlRect(u.chkPurgeVDD, l.ChkPurgeVDD)
	}
	moveCtrlRect(u.btnPrimary, l.BtnPrimary)
	moveCtrlRect(u.btnCancel, l.BtnCancel)
	moveCtrlRect(u.btnOpenLog, l.BtnOpenLog)
}

func (u *installerUI) syncPhaseVisibility() {
	isCfg := u.phase == phaseConfig
	isWork := u.phase == phaseWorking
	isDone := u.phase == phaseDone
	isErr := u.phase == phaseError

	u.mu.Lock()
	warnText := u.progress.Warning
	u.mu.Unlock()

	if !u.isUninstall {
		showCtrl(u.editDir, isCfg)
		showCtrl(u.btnBrowse, isCfg)
		showCtrl(u.chkDesktop, isCfg)
		showCtrl(u.chkAutostart, isCfg)
		showCtrl(u.chkAddToPath, isCfg)
		showCtrl(u.chkVBCable, isCfg)
		showCtrl(u.chkLaunch, isDone)
	} else {
		showCtrl(u.chkPurgeData, isCfg)
		showCtrl(u.chkPurgeVDD, isCfg)
	}
	u.layoutControls()

	showCtrl(u.btnCancel, isCfg || isWork)
	enableCtrl(u.btnCancel, isCfg || (isWork && !u.cutoverActive && !u.canceledSent))
	showCtrl(u.btnOpenLog, isErr || (isDone && warnText != ""))
	showCtrl(u.btnPrimary, true)
	enableCtrl(u.btnPrimary, !isWork)

	if u.isUninstall {
		switch u.phase {
		case phaseConfig:
			setText(u.btnPrimary, "卸载")
			setText(u.btnCancel, "取消")
		case phaseWorking:
			setText(u.btnPrimary, "卸载中")
		case phaseDone, phaseError:
			setText(u.btnPrimary, "关闭")
		}
	} else {
		switch u.phase {
		case phaseConfig:
			if u.isUpgrade {
				setText(u.btnPrimary, "立即更新")
			} else {
				setText(u.btnPrimary, "立即安装")
			}
			setText(u.btnCancel, "取消")
		case phaseWorking:
			if u.cutoverActive {
				setText(u.btnPrimary, "更新中")
			} else {
				setText(u.btnPrimary, "准备中")
			}
			setText(u.btnCancel, "取消")
		case phaseDone:
			setText(u.btnPrimary, "完成")
		case phaseError:
			setText(u.btnPrimary, "关闭")
		}
	}
	procInvalidateRect.Call(uintptr(u.hwnd), 0, 1)
}

func (u *installerUI) startOperation() {
	if u.isUninstall {
		u.phase = phaseWorking
		u.cutoverActive = true
		u.progress = winupdate.ProgressUpdate{Stage: "正在卸载", Detail: "停止后台服务", Percent: 8}
		u.syncPhaseVisibility()
		opts := winupdate.UninstallOptions{
			AppDir:         u.targetDir,
			RemoveUserData: u.optPurgeData,
			RemoveVDD:      u.optPurgeVDD,
		}
		go func() {
			err := winupdate.RunUninstall(opts, func(p winupdate.ProgressUpdate) {
				u.mu.Lock()
				u.progress = p
				u.mu.Unlock()
				procPostMessageW.Call(uintptr(u.hwnd), wmAppProgress, 0, 0)
			})
			if err != nil {
				u.mu.Lock()
				u.progress = winupdate.ProgressUpdate{Stage: "卸载失败", Detail: err.Error(), Percent: 100, Done: true, Err: err}
				u.mu.Unlock()
				procPostMessageW.Call(uintptr(u.hwnd), wmAppProgress, 0, 0)
			}
		}()
		return
	}

	dir := strings.TrimSpace(getText(u.editDir))
	if dir == "" {
		procMessageBoxW.Call(uintptr(u.hwnd), uintptr(unsafe.Pointer(mustUTF16("请选择安装目录。"))), uintptr(unsafe.Pointer(mustUTF16(winupdate.AppDisplayName))), 0x30)
		procSetFocus.Call(uintptr(u.editDir))
		return
	}
	u.targetDir = dir
	u.isUpgrade = winupdate.HasExistingInstallInDir(dir)
	u.cancelCh = make(chan struct{})
	u.canceledSent = false
	u.cutoverActive = false
	u.phase = phaseWorking
	u.progress = winupdate.ProgressUpdate{Stage: "准备中", Detail: "校验目标目录", Percent: 2}
	u.syncPhaseVisibility()

	cfg := SetupInstallConfig{
		Package:           u.pkg,
		InstallDir:        dir,
		CreateDesktopIcon: u.optDesktop,
		EnableAutostart:   u.optAutostart,
		AddToPath:         u.optAddToPath,
		InstallVBCable:    u.optVBCable && !u.vbCableAlreadyInstalled,
		Silent:            false,
		LaunchAfter:       u.optLaunch,
		LaunchMinimized:   false,
		NoRestart:         u.opts.NoRestart,
	}
	go func() {
		_, _, _ = RunSetupInstall(cfg, u.cancelCh, func(p winupdate.ProgressUpdate) {
			u.mu.Lock()
			u.progress = p
			u.mu.Unlock()
			procPostMessageW.Call(uintptr(u.hwnd), wmAppProgress, 0, 0)
		})
	}()
}

func (u *installerUI) onPrimaryClick() {
	switch u.phase {
	case phaseConfig:
		u.startOperation()
	case phaseDone:
		u.mu.Lock()
		needsRestart := u.progress.NeedsRestart
		u.mu.Unlock()
		if !u.isUninstall && u.optLaunch && !needsRestart {
			winupdate.LaunchDesktopViaService(u.targetDir, false, nil)
		}
		if !u.isUninstall && needsRestart && !u.opts.NoRestart {
			r, _, _ := procMessageBoxW.Call(
				uintptr(u.hwnd),
				uintptr(unsafe.Pointer(mustUTF16("驱动变更需要重启后生效，是否立即重启？"))),
				uintptr(unsafe.Pointer(mustUTF16(winupdate.AppDisplayName))),
				0x24,
			)
			if r == 6 {
				_ = exec.Command("shutdown.exe", "/r", "/t", "5").Start()
			}
		}
		u.exitCode = 0
		procDestroyWindow.Call(uintptr(u.hwnd))
	case phaseError:
		u.exitCode = 1
		procDestroyWindow.Call(uintptr(u.hwnd))
	}
}

func (u *installerUI) onCancelClick() {
	if u.phase == phaseConfig {
		u.exitCode = 0
		procDestroyWindow.Call(uintptr(u.hwnd))
		return
	}
	if u.phase == phaseWorking && !u.cutoverActive && u.cancelCh != nil && !u.canceledSent {
		u.canceledSent = true
		close(u.cancelCh)
		setText(u.btnCancel, "取消中")
		enableCtrl(u.btnCancel, false)
	}
}

func (u *installerUI) onBrowseDir() {
	title := mustUTF16("选择安装目录")
	bi := browseInfoW{
		HwndOwner: u.hwnd,
		LpszTitle: title,
		UlFlags:   bifReturnFS | bifNewDialog,
	}
	pidl, _, _ := procSHBrowseForFolderW.Call(uintptr(unsafe.Pointer(&bi)))
	if pidl == 0 {
		return
	}
	defer procCoTaskMemFree.Call(pidl)
	var buf [windows.MAX_PATH]uint16
	if ok, _, _ := procSHGetPathFromIDListW.Call(pidl, uintptr(unsafe.Pointer(&buf[0]))); ok == 0 {
		return
	}
	chosen := strings.TrimRight(windows.UTF16ToString(buf[:]), `\/`)
	if chosen != "" {
		u.targetDir = chosen
		u.isUpgrade = winupdate.HasExistingInstallInDir(chosen)
		setText(u.editDir, chosen)
		u.syncPhaseVisibility()
	}
}

func (u *installerUI) onOpenLog() {
	u.mu.Lock()
	p := strings.TrimSpace(u.progress.LogPath)
	u.mu.Unlock()
	if p == "" {
		return
	}
	_ = exec.Command("explorer.exe", "/select,"+p).Start()
}

func (u *installerUI) paintMain(hdc windows.Handle) {
	l := u.currentLayout()
	cw, ch := l.ClientW, l.ClientH
	if cw <= 0 || ch <= 0 {
		return
	}

	memDC, hbmp, oldBmp, canvas := createSurface(hdc, cw, ch)
	if memDC == 0 {
		return
	}
	canvas.clear(u.pal.bg)

	// Brand SVG tile (crisp vector logo matching LDQ Remote).
	if u.isUninstall {
		canvas.fillStrokeRoundRect(float64(l.Tile.X), float64(l.Tile.Y), float64(l.Tile.W), float64(l.Tile.H), u.pxf(9), u.pal.dangerTileBg, 1.0, u.pal.dangerTileBd, 1.0, u.pxf(1))
		inSz := u.pxf(19)
		off := (float64(l.Tile.W) - inSz) * 0.5
		canvas.drawSVG(iconTrash, float64(l.Tile.X)+off, float64(l.Tile.Y)+off, inSz, inSz, u.pal.danger, 1.0)
	} else {
		canvas.fillStrokeRoundRect(float64(l.Tile.X), float64(l.Tile.Y), float64(l.Tile.W), float64(l.Tile.H), u.pxf(9), u.pal.brandTileBg, 1.0, u.pal.brandTileBd, 1.0, u.pxf(1))
		inSz := u.pxf(23)
		off := (float64(l.Tile.W) - inSz) * 0.5
		canvas.drawSVG(iconLdqLogo, float64(l.Tile.X)+off, float64(l.Tile.Y)+off, inSz, inSz, u.pal.brandBlue, 1.0)
	}

	// Main surface card (anti-aliased SDF rounded corners & crisp 1px border).
	canvas.fillStrokeRoundRect(float64(l.Card.X), float64(l.Card.Y), float64(l.Card.W), float64(l.Card.H), u.pxf(10), u.pal.surface, 1.0, u.pal.border, 1.0, u.pxf(1))

	if !u.isUninstall && u.phase == phaseConfig {
		canvas.fillStrokeRoundRect(float64(l.InputBox.X), float64(l.InputBox.Y), float64(l.InputBox.W), float64(l.InputBox.H), u.pxf(7), u.pal.inputBg, 1.0, u.pal.border, 1.0, u.pxf(1))
	}

	u.mu.Lock()
	p := u.progress
	u.mu.Unlock()

	if u.phase == phaseWorking {
		barR := float64(l.WorkBar.H) * 0.5
		canvas.fillRoundRect(float64(l.WorkBar.X), float64(l.WorkBar.Y), float64(l.WorkBar.W), float64(l.WorkBar.H), barR, u.pal.trackBg, 1.0)
		pct := p.Percent
		if pct < 0 {
			pct = 0
		} else if pct > 100 {
			pct = 100
		}
		if pct > 0 {
			fw := float64(l.WorkBar.W) * float64(pct) / 100.0
			if fw < float64(l.WorkBar.H) {
				fw = float64(l.WorkBar.H)
			}
			canvas.fillRoundRect(float64(l.WorkBar.X), float64(l.WorkBar.Y), fw, float64(l.WorkBar.H), barR, u.pal.primaryBg, 1.0)
		}
	}

	if u.phase == phaseDone {
		ic := iconCheckCircle
		icCol := u.pal.success
		if p.NeedsRestart || p.Warning != "" {
			ic = iconAlertCircle
			icCol = u.pal.warning
		}
		canvas.drawSVG(ic, float64(l.DoneIcon.X), float64(l.DoneIcon.Y), float64(l.DoneIcon.W), float64(l.DoneIcon.H), icCol, 1.0)
	}

	if u.phase == phaseError {
		canvas.drawSVG(iconAlertCircle, float64(l.ErrIcon.X), float64(l.ErrIcon.Y), float64(l.ErrIcon.W), float64(l.ErrIcon.H), u.pal.danger, 1.0)
	}

	verText := ""
	var verRc winRect
	tx := l.Tile.right() + u.px(12)
	if !u.isUninstall && u.pkg != nil {
		verText = u.pkg.Manifest.VersionTag
		tw := measureTextWidth(memDC, u.fontBadge, verText)
		titleW := measureTextWidth(memDC, u.fontTitle, winupdate.AppDisplayName)
		bx := float64(tx + titleW + u.px(10))
		bw := float64(tw + u.px(14))
		bh := u.pxf(20)
		by := float64(l.Tile.Y) + (float64(l.Tile.H)-bh)*0.5
		canvas.fillStrokeRoundRect(bx, by, bw, bh, bh*0.5, u.pal.elevated, 1.0, u.pal.border, 1.0, u.pxf(1))
		verRc = winRect{int32(bx), int32(by), int32(bx + bw), int32(by + bh)}
	}

	procGdiFlush.Call()

	titleStr := winupdate.AppDisplayName
	if u.isUninstall {
		titleStr = "卸载 " + winupdate.AppDisplayName
	}
	drawTextRect(memDC, u.fontTitle, u.pal.text, titleStr, winRect{tx, l.Tile.Y, cw - l.Pad, l.Tile.bottom()}, dtLeft|dtSingleLine|dtVCenter)
	if verText != "" {
		drawTextRect(memDC, u.fontBadge, u.pal.secondary, verText, verRc, dtCenter|dtSingleLine|dtVCenter)
	}

	toWinRect := func(r uiRect) winRect { return winRect{r.X, r.Y, r.right(), r.bottom()} }

	switch u.phase {
	case phaseConfig:
		if !u.isUninstall {
			drawTextRect(memDC, u.fontSub, u.pal.muted, "安装位置", toWinRect(l.LabelDir), dtLeft|dtSingleLine|dtVCenter)
			drawTextRect(memDC, u.fontSub, u.pal.muted, "VB-CABLE 为 VB-Audio 捐赠软件，欢迎支持 · www.vb-cable.com", toWinRect(l.AudioNotice), dtLeft|dtSingleLine|dtVCenter)
		} else {
			drawTextRect(memDC, u.fontSub, u.pal.muted, u.targetDir, winRect{l.Card.X + u.px(18), l.Card.Y + u.px(18), l.Card.right() - u.px(18), l.Card.Y + u.px(38)}, dtLeft|dtSingleLine|dtVCenter|dtEndEllipsis)
		}
	case phaseWorking:
		drawTextRect(memDC, u.fontBold, u.pal.text, p.Stage, toWinRect(l.WorkStage), dtLeft|dtSingleLine|dtVCenter)
		drawTextRect(memDC, u.fontSub, u.pal.muted, fmt.Sprintf("%d%%", p.Percent), toWinRect(l.WorkPct), dtRight|dtSingleLine|dtVCenter)
		drawTextRect(memDC, u.fontSub, u.pal.muted, p.Detail, toWinRect(l.WorkDetail), dtLeft|dtSingleLine|dtVCenter|dtEndEllipsis)
	case phaseDone:
		stageText := p.Stage
		if !u.isUninstall && u.isUpgrade && stageText == "安装完成" {
			stageText = "更新完成"
		}
		col := u.pal.text
		if p.NeedsRestart || p.Warning != "" {
			col = u.pal.warning
		}
		drawTextRect(memDC, u.fontTitle, col, stageText, toWinRect(l.DoneTitle), dtLeft|dtSingleLine|dtVCenter)
		if p.Warning != "" {
			drawTextRect(memDC, u.fontSub, u.pal.secondary, p.Warning, toWinRect(l.DoneSub), dtLeft|dtWordBreak)
		} else if p.NeedsRestart {
			drawTextRect(memDC, u.fontSub, u.pal.secondary, "驱动变更需重启电脑生效", toWinRect(l.DoneSub), dtLeft|dtSingleLine|dtVCenter)
		} else if u.isUninstall {
			drawTextRect(memDC, u.fontSub, u.pal.secondary, "已移除程序与后台服务", toWinRect(l.DoneSub), dtLeft|dtSingleLine|dtVCenter)
		}
	case phaseError:
		drawTextRect(memDC, u.fontTitle, u.pal.danger, p.Stage, toWinRect(l.ErrTitle), dtLeft|dtSingleLine|dtVCenter)
		drawTextRect(memDC, u.fontSub, u.pal.secondary, p.Detail, toWinRect(l.ErrBody), dtLeft|dtWordBreak)
	}

	blitAndFreeSurface(hdc, memDC, hbmp, oldBmp, 0, 0, cw, ch)
}

func (u *installerUI) drawOwnerItem(dis *drawItemStruct) {
	rc := dis.RcItem
	w, h := rc.Right-rc.Left, rc.Bottom-rc.Top
	if w <= 0 || h <= 0 {
		return
	}
	memDC, hbmp, oldBmp, canvas := createSurface(dis.HDC, w, h)
	if memDC == 0 {
		return
	}

	id := dis.CtlID
	disabled := (dis.ItemState & odsDisabled) != 0
	hovered := u.hoverID == id && !disabled
	pressed := (dis.ItemState & odsSelected) != 0

	if id == idChkDesktop || id == idChkAutostart || id == idChkAddToPath || id == idChkVBCable || id == idChkLaunch || id == idChkPurgeData || id == idChkPurgeVDD {
		canvas.clear(u.pal.surface)
		checked := false
		switch id {
		case idChkDesktop:
			checked = u.optDesktop
		case idChkAutostart:
			checked = u.optAutostart
		case idChkAddToPath:
			checked = u.optAddToPath
		case idChkVBCable:
			checked = u.optVBCable || u.vbCableAlreadyInstalled
		case idChkLaunch:
			checked = u.optLaunch
		case idChkPurgeData:
			checked = u.optPurgeData
		case idChkPurgeVDD:
			checked = u.optPurgeVDD
		}
		boxSz := u.pxf(16)
		boxY := (float64(h) - boxSz) * 0.5
			if checked {
				fillCol := u.pal.primaryBg
				if disabled {
					fillCol = u.pal.borderStrong
				} else if hovered {
					fillCol = u.pal.primaryHov
				}
				canvas.fillRoundRect(0, boxY, boxSz, boxSz, u.pxf(4.5), fillCol, 1.0)
				icSz := u.pxf(11)
				off := (boxSz - icSz) * 0.5
				canvas.drawSVG(iconCheck, off, boxY+off, icSz, icSz, u.pal.primaryText, 1.0)
			} else {
				bdCol := u.pal.borderStrong
				if hovered {
					bdCol = u.pal.secondary
				}
				canvas.fillStrokeRoundRect(0, boxY, boxSz, boxSz, u.pxf(4.5), u.pal.inputBg, 1.0, bdCol, 1.0, u.pxf(1.2))
			}
			procGdiFlush.Call()
			txtCol := u.pal.secondary
			if disabled {
				txtCol = u.pal.muted
			} else if checked || hovered {
				txtCol = u.pal.text
			}
		drawTextRect(memDC, u.fontBody, txtCol, getText(dis.HwndItem), winRect{int32(boxSz) + u.px(10), 0, w, h}, dtLeft|dtSingleLine|dtVCenter|dtEndEllipsis)
		blitAndFreeSurface(dis.HDC, memDC, hbmp, oldBmp, rc.Left, rc.Top, w, h)
		return
	}

	parentBg := u.pal.bg
	if id == idBtnBrowse {
		parentBg = u.pal.surface
	}
	canvas.clear(parentBg)

	var fillCol, bdCol, txtCol uint32
	isPrimary := id == idBtnPrimary && (u.phase == phaseConfig || u.phase == phaseDone || u.phase == phaseError)
	if isPrimary {
		if u.isUninstall && u.phase == phaseConfig {
			fillCol = u.pal.danger
			if hovered || pressed {
				fillCol = u.pal.dangerHov
			}
			bdCol = fillCol
			txtCol = rgb(255, 255, 255)
		} else {
			fillCol = u.pal.primaryBg
			if hovered || pressed {
				fillCol = u.pal.primaryHov
			}
			bdCol = fillCol
			txtCol = u.pal.primaryText
		}
	} else {
		fillCol = u.pal.btnBg
		bdCol = u.pal.border
		if hovered || pressed {
			fillCol = u.pal.btnHov
			bdCol = u.pal.borderStrong
		}
		txtCol = u.pal.text
	}
	if disabled {
		fillCol = u.pal.elevated
		bdCol = u.pal.border
		txtCol = u.pal.muted
	}

	canvas.fillStrokeRoundRect(0, 0, float64(w), float64(h), u.pxf(7), fillCol, 1.0, bdCol, 1.0, u.pxf(1))

	label := getText(dis.HwndItem)
	if id == idBtnBrowse || id == idBtnOpenLog {
		ic := iconFolder
		if id == idBtnOpenLog {
			ic = iconFileText
		}
		icSz := u.pxf(14)
		tw := measureTextWidth(memDC, u.fontBody, label)
		totalW := icSz + u.pxf(6) + float64(tw)
		startX := (float64(w) - totalW) * 0.5
		canvas.drawSVG(ic, startX, (float64(h)-icSz)*0.5, icSz, icSz, txtCol, 0.9)
		procGdiFlush.Call()
		drawTextRect(memDC, u.fontBody, txtCol, label, winRect{int32(startX + icSz + u.pxf(6)), 0, w, h}, dtLeft|dtSingleLine|dtVCenter)
	} else {
		procGdiFlush.Call()
		f := u.fontBold
		if !isPrimary {
			f = u.fontBody
		}
		drawTextRect(memDC, f, txtCol, label, winRect{0, 0, w, h}, dtCenter|dtSingleLine|dtVCenter)
	}

	blitAndFreeSurface(dis.HDC, memDC, hbmp, oldBmp, rc.Left, rc.Top, w, h)
}

func mainWndProc(hwnd windows.Handle, msg uint32, wp, lp uintptr) uintptr {
	u := activeUI
	if u == nil {
		r, _, _ := procDefWindowProcW.Call(uintptr(hwnd), uintptr(msg), wp, lp)
		return r
	}
	switch msg {
	case wmCreate:
		u.hwnd = hwnd
		u.initControls()
		return 0
	case wmGetMinMaxInfo:
		if u.targetWinW > 0 && u.targetWinH > 0 {
			mmi := (*minMaxInfo)(unsafe.Pointer(lp))
			pt := winPoint{X: u.targetWinW, Y: u.targetWinH}
			mmi.PtMinTrackSize = pt
			mmi.PtMaxTrackSize = pt
			mmi.PtMaxSize = pt
			return 0
		}
	case wmWindowPosChanging:
		if u.targetWinW > 0 && u.targetWinH > 0 {
			iconic, _, _ := procIsIconic.Call(uintptr(hwnd))
			if iconic == 0 {
				wpos := (*windowPos)(unsafe.Pointer(lp))
				if wpos != nil && (wpos.Flags&swpNoSize) == 0 {
					if wpos.Cx != u.targetWinW || wpos.Cy != u.targetWinH {
						u.logUI("clamp windowPos %dx%d -> %dx%d (dpi=%d flags=0x%x)", wpos.Cx, wpos.Cy, u.targetWinW, u.targetWinH, u.dpi, wpos.Flags)
						wpos.Cx = u.targetWinW
						wpos.Cy = u.targetWinH
					}
				}
			}
		}
	case wmSysCommand:
		if (wp & 0xFFF0) == scMaximize {
			return 0
		}
	case wmSize:
		w := int32(lp & 0xFFFF)
		h := int32((lp >> 16) & 0xFFFF)
		if w > 0 && h > 0 {
			if w != u.clientW || h != u.clientH {
				u.logUI("WM_SIZE %dx%d -> %dx%d (dpi=%d)", u.clientW, u.clientH, w, h, u.dpi)
			}
			u.clientW, u.clientH = w, h
			u.layoutControls()
			procInvalidateRect.Call(uintptr(hwnd), 0, 0)
		}
		return 0
	case wmDpiChanged:
		newDPI := int32(wp & 0xFFFF)
		if newDPI >= 96 {
			u.dpi = newDPI
			u.updateTargetOuterSize()
			sug := (*winRect)(unsafe.Pointer(lp))
			if sug != nil {
				u.logUI("WM_DPICHANGED dpi=%d sug=%+v targetOuter=%dx%d", newDPI, *sug, u.targetWinW, u.targetWinH)
				procSetWindowPos.Call(uintptr(hwnd), 0, uintptr(sug.Left), uintptr(sug.Top), uintptr(u.targetWinW), uintptr(u.targetWinH), swpNoZOrder|swpNoActivate)
			}
			var cr winRect
			procGetClientRect.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&cr)))
			if cr.Right > 0 && cr.Bottom > 0 {
				u.clientW, u.clientH = cr.Right, cr.Bottom
			}
			u.createFonts()
			u.layoutControls()
			procInvalidateRect.Call(uintptr(hwnd), 0, 1)
		}
		return 0
	case wmEraseBkgnd:
		return 1
	case wmPaint:
		var ps paintStruct
		hdc, _, _ := procBeginPaint.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&ps)))
		u.paintMain(windows.Handle(hdc))
		procEndPaint.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&ps)))
		return 0
	case wmCtlColorEdit:
		procSetTextColor.Call(wp, uintptr(u.pal.text))
		procSetBkColor.Call(wp, uintptr(u.pal.inputBg))
		return uintptr(u.inputBrush)
	case wmDrawItem:
		dis := (*drawItemStruct)(unsafe.Pointer(lp))
		u.drawOwnerItem(dis)
		return 1
	case wmCommand:
		id := uint32(wp & 0xFFFF)
		code := uint32((wp >> 16) & 0xFFFF)
		if code == 0 {
			switch id {
			case idBtnPrimary:
				u.onPrimaryClick()
			case idBtnCancel:
				u.onCancelClick()
			case idBtnBrowse:
				u.onBrowseDir()
			case idBtnOpenLog:
				u.onOpenLog()
			case idChkDesktop:
				u.optDesktop = !u.optDesktop
				procInvalidateRect.Call(uintptr(u.chkDesktop), 0, 0)
			case idChkAutostart:
				u.optAutostart = !u.optAutostart
				procInvalidateRect.Call(uintptr(u.chkAutostart), 0, 0)
			case idChkAddToPath:
				u.optAddToPath = !u.optAddToPath
				procInvalidateRect.Call(uintptr(u.chkAddToPath), 0, 0)
			case idChkVBCable:
				if !u.vbCableAlreadyInstalled {
					u.optVBCable = !u.optVBCable
					procInvalidateRect.Call(uintptr(u.chkVBCable), 0, 0)
				}
			case idChkLaunch:
				u.optLaunch = !u.optLaunch
				procInvalidateRect.Call(uintptr(u.chkLaunch), 0, 0)
			case idChkPurgeData:
				u.optPurgeData = !u.optPurgeData
				procInvalidateRect.Call(uintptr(u.chkPurgeData), 0, 0)
			case idChkPurgeVDD:
				u.optPurgeVDD = !u.optPurgeVDD
				procInvalidateRect.Call(uintptr(u.chkPurgeVDD), 0, 0)
			}
			return 0
		}
	case wmAppProgress:
		u.mu.Lock()
		p := u.progress
		u.mu.Unlock()
		u.cutoverActive = p.CutoverActive
		if p.Done {
			if p.Err != nil {
				u.phase = phaseError
			} else {
				u.phase = phaseDone
			}
		}
		u.syncPhaseVisibility()
		return 0
	case wmClose:
		if u.phase == phaseWorking && u.cutoverActive {
			return 0
		}
		if u.phase == phaseWorking && !u.cutoverActive {
			u.onCancelClick()
			return 0
		}
		procDestroyWindow.Call(uintptr(hwnd))
		return 0
	case wmDestroy:
		procPostQuitMessage.Call(0)
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(uintptr(hwnd), uintptr(msg), wp, lp)
	return r
}
