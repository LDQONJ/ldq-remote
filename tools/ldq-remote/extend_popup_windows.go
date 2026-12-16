//go:build windows

package main

import (
	"fmt"
	"math"
	stdruntime "runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	tunnel "com.ldq/ldq-tunnel"
	"github.com/wailsapp/wails/v2/pkg/runtime"
	"golang.org/x/sys/windows"
)

const (
	wmMove           = 0x0003
	wmPaint          = 0x000F
	wmEraseBkgnd     = 0x0014
	wmMouseActivate  = 0x0021
	wmSetCursor      = 0x0020
	wmMouseMove      = 0x0200
	wmLButtonDown    = 0x0201
	wmMouseLeave     = 0x02A3
	wmAppSyncCascade  = 0x8000 + 61
	wmAppHideCascade  = 0x8000 + 62
	wmAppQuitCascade  = 0x8000 + 63
	wmAppRefreshTheme = 0x8000 + 64

	csVRedraw    = 0x0001
	csHRedraw    = 0x0002
	csDropShadow = 0x00020000

	wsPopup        = 0x80000000
	wsClipSiblings = 0x04000000

	wsExTopmost    = 0x00000008
	wsExToolWindow = 0x00000080
	wsExNoActivate = 0x08000000

	maNoActivate = 3

	swpNoActivate   = 0x0010
	swpShowWindow   = 0x0040
	swpNoZOrder     = 0x0004
	hwndTopmost     = ^uintptr(0) // (HWND)-1
	tmeLeave        = 0x00000002
	monitorNearest  = 2
	smXVirtual      = 76
	smYVirtual      = 77
	smCxVirtual     = 78
	smCyVirtual     = 79
	idcArrow        = 32512
	idcHand         = 32649
	htClient        = 1
	nullPen         = 8
	psSolid         = 0
	dtLeft          = 0x00000000
	dtRight         = 0x00000002
	dtVCenter       = 0x00000004
	dtSingleLine    = 0x00000020
	dtEndEllipsis   = 0x00008000
	dtNoPrefix      = 0x00000800
	transparentMode = 1
	fwNormal        = 400
	fwSemiBold      = 600
	clearTypeQual   = 5
	defaultCharset  = 1

	dwmAttrCornerPreference = 33
	dwmCornerRound          = 2
	dwmAttrBorderColor      = 34
)

var (
	gdi32CascadeDLL   = windows.NewLazySystemDLL("gdi32.dll")
	dwmCascadeDLL     = windows.NewLazySystemDLL("dwmapi.dll")
	procGetClientRect = user32WinDLL.NewProc("GetClientRect")
	procClientToScr   = user32WinDLL.NewProc("ClientToScreen")
	procGetDpiForWnd  = user32WinDLL.NewProc("GetDpiForWindow")
	procSetWindowPos  = user32WinDLL.NewProc("SetWindowPos")
	procBeginPaint    = user32WinDLL.NewProc("BeginPaint")
	procEndPaint      = user32WinDLL.NewProc("EndPaint")
	procInvalidate    = user32WinDLL.NewProc("InvalidateRect")
	procFillRect      = user32WinDLL.NewProc("FillRect")
	procFrameRect     = user32WinDLL.NewProc("FrameRect")
	procDrawTextW     = user32WinDLL.NewProc("DrawTextW")
	procLoadCursorW   = user32WinDLL.NewProc("LoadCursorW")
	procSetCursor     = user32WinDLL.NewProc("SetCursor")
	procTrackMouseEv  = user32WinDLL.NewProc("TrackMouseEvent")
	procMonitorFromPt = user32WinDLL.NewProc("MonitorFromPoint")
	procGetMonitorInf = user32WinDLL.NewProc("GetMonitorInfoW")
	procGetSysMetrics = user32WinDLL.NewProc("GetSystemMetrics")

	procCreateCompatDC     = gdi32CascadeDLL.NewProc("CreateCompatibleDC")
	procDeleteDC           = gdi32CascadeDLL.NewProc("DeleteDC")
	procCreateCompatBitmap = gdi32CascadeDLL.NewProc("CreateCompatibleBitmap")
	procSelectObject       = gdi32CascadeDLL.NewProc("SelectObject")
	procDeleteObject       = gdi32CascadeDLL.NewProc("DeleteObject")
	procBitBlt             = gdi32CascadeDLL.NewProc("BitBlt")
	procCreateSolidBrush   = gdi32CascadeDLL.NewProc("CreateSolidBrush")
	procCreatePen          = gdi32CascadeDLL.NewProc("CreatePen")
	procGetStockObject     = gdi32CascadeDLL.NewProc("GetStockObject")
	procRoundRect          = gdi32CascadeDLL.NewProc("RoundRect")
	procEllipse            = gdi32CascadeDLL.NewProc("Ellipse")
	procMoveToEx           = gdi32CascadeDLL.NewProc("MoveToEx")
	procLineTo             = gdi32CascadeDLL.NewProc("LineTo")
	procSetBkMode          = gdi32CascadeDLL.NewProc("SetBkMode")
	procSetTextColor       = gdi32CascadeDLL.NewProc("SetTextColor")
	procCreateFontW        = gdi32CascadeDLL.NewProc("CreateFontW")

	procDwmSetWindowAttr = dwmCascadeDLL.NewProc("DwmSetWindowAttribute")
)

type winRect struct {
	Left   int32
	Top    int32
	Right  int32
	Bottom int32
}

type paintStruct struct {
	HDC         windows.Handle
	FErase      int32
	RcPaint     winRect
	FRestore    int32
	FIncUpdate  int32
	RgbReserved [32]byte
}

type trackMouseEventStruct struct {
	CbSize      uint32
	DwFlags     uint32
	HwndTrack   windows.Handle
	DwHoverTime uint32
}

type monitorInfo struct {
	CbSize    uint32
	RcMonitor winRect
	RcWork    winRect
	DwFlags   uint32
}

func colorRGB(r, g, b uint8) uint32 {
	return uint32(r) | (uint32(g) << 8) | (uint32(b) << 16)
}

type ExtendCascadeMenuRequest struct {
	Visible           bool                             `json:"visible"`
	ActiveCategory    string                           `json:"activeCategory"`
	ClearCategory     bool                             `json:"clearCategory,omitempty"`
	CardRightCss      float64                          `json:"cardRightCss"`
	AnchorTopCss      float64                         `json:"anchorTopCss"`
	ViewportWidthCss  float64                         `json:"viewportWidthCss"`
	ViewportHeightCss float64                         `json:"viewportHeightCss"`
	Status            *tunnel.ExtendDisplayStatusReply `json:"status,omitempty"`
}

type extendMenuItemSpec struct {
	Kind        string // "category" | "option" | "disconnect" | "divider"
	Label       string
	Checked     bool
	HasArrow    bool
	Danger      bool
	Category    string
	UpdatePatch *tunnel.ExtendDisplayOptions
}

type extendCascadeController struct {
	app *App

	mu             sync.Mutex
	subHwnd        windows.Handle
	detailHwnd     windows.Handle
	ownerHwnd      windows.Handle
	req            ExtendCascadeMenuRequest
	activeCategory string
	scale          float64
	subItems       []extendMenuItemSpec
	detailItems    []extendMenuItemSpec
	hoverSub       int
	hoverDetail    int
	pressedSub     int
	pressedDetail  int
	trackSub       bool
	trackDetail    bool
	subScreenRc    winRect
	detailScreenRc winRect

	doneCh chan struct{}
}

var (
	cascadeCtrlMapMu sync.RWMutex
	cascadeCtrlByWnd = map[windows.Handle]*extendCascadeController{}
	cascadeWndProcCB = syscall.NewCallback(extendCascadeWndProc)
)

func extendCascadeWndProc(hwnd, msg, wParam, lParam uintptr) uintptr {
	h := windows.Handle(hwnd)
	cascadeCtrlMapMu.RLock()
	ctrl := cascadeCtrlByWnd[h]
	cascadeCtrlMapMu.RUnlock()
	if ctrl != nil {
		return ctrl.handleMsg(h, uint32(msg), wParam, lParam)
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, msg, wParam, lParam)
	return ret
}

func startExtendCascadeController(app *App) (*extendCascadeController, error) {
	c := &extendCascadeController{
		app:           app,
		scale:         1.0,
		hoverSub:      -1,
		hoverDetail:   -1,
		pressedSub:    -1,
		pressedDetail: -1,
		doneCh:        make(chan struct{}),
	}
	readyCh := make(chan error, 1)
	go c.runLoop(readyCh)
	if err := <-readyCh; err != nil {
		return nil, err
	}
	return c, nil
}

func (c *extendCascadeController) Sync(req ExtendCascadeMenuRequest) {
	c.mu.Lock()
	c.req = req
	if req.ClearCategory || !req.Visible {
		c.activeCategory = ""
	} else if req.ActiveCategory != "" {
		c.activeCategory = req.ActiveCategory
	}
	hwnd := c.subHwnd
	c.mu.Unlock()
	if hwnd == 0 {
		return
	}
	if !req.Visible || req.Status == nil || req.Status.Active == nil || req.Status.Active.State != "connected" {
		_, _, _ = procPostMessageW.Call(uintptr(hwnd), wmAppHideCascade, 0, 0)
		return
	}
	_, _, _ = procPostMessageW.Call(uintptr(hwnd), wmAppSyncCascade, 0, 0)
}

func (c *extendCascadeController) Hide() {
	c.mu.Lock()
	c.req.Visible = false
	hwnd := c.subHwnd
	c.mu.Unlock()
	if hwnd != 0 {
		_, _, _ = procPostMessageW.Call(uintptr(hwnd), wmAppHideCascade, 0, 0)
	}
}

func (c *extendCascadeController) Close() {
	c.mu.Lock()
	hwnd := c.subHwnd
	c.mu.Unlock()
	if hwnd != 0 {
		_, _, _ = procPostMessageW.Call(uintptr(hwnd), wmAppQuitCascade, 0, 0)
		<-c.doneCh
	}
}

func (c *extendCascadeController) isLightTheme() bool {
	return c != nil && c.app != nil && c.app.IsLightTheme()
}

func (c *extendCascadeController) RefreshTheme() {
	if c == nil {
		return
	}
	c.mu.Lock()
	hwnd := c.subHwnd
	c.mu.Unlock()
	if hwnd != 0 {
		_, _, _ = procPostMessageW.Call(uintptr(hwnd), wmAppRefreshTheme, 0, 0)
	}
}

func (c *extendCascadeController) runLoop(readyCh chan<- error) {
	stdruntime.LockOSThread()
	defer stdruntime.UnlockOSThread()
	defer close(c.doneCh)

	className, _ := windows.UTF16PtrFromString("LdqExtendCascadePopup")
	emptyName, _ := windows.UTF16PtrFromString("")
	arrowCursor, _, _ := procLoadCursorW.Call(0, idcArrow)

	wc := wndClassExW{
		cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		style:         csHRedraw | csVRedraw | csDropShadow,
		lpfnWndProc:   cascadeWndProcCB,
		hCursor:       windows.Handle(arrowCursor),
		lpszClassName: className,
	}
	_, _, _ = procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	exStyle := uintptr(wsExToolWindow | wsExNoActivate | wsExTopmost)
	style := uintptr(wsPopup | wsClipSiblings)
	subRaw, _, subErr := procCreateWindowExW.Call(
		exStyle,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(emptyName)),
		style,
		0, 0, 100, 100,
		0, 0, 0, 0,
	)
	if subRaw == 0 {
		readyCh <- fmt.Errorf("create extend cascade sub popup failed: %v", subErr)
		return
	}
	detailRaw, _, detErr := procCreateWindowExW.Call(
		exStyle,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(emptyName)),
		style,
		0, 0, 100, 100,
		0, 0, 0, 0,
	)
	if detailRaw == 0 {
		_, _, _ = procDestroyWindow.Call(subRaw)
		readyCh <- fmt.Errorf("create extend cascade detail popup failed: %v", detErr)
		return
	}

	subH := windows.Handle(subRaw)
	detH := windows.Handle(detailRaw)
	isLight := c.isLightTheme()
	applyCascadeWindowChrome(subH, isLight)
	applyCascadeWindowChrome(detH, isLight)

	cascadeCtrlMapMu.Lock()
	cascadeCtrlByWnd[subH] = c
	cascadeCtrlByWnd[detH] = c
	cascadeCtrlMapMu.Unlock()

	c.mu.Lock()
	c.subHwnd = subH
	c.detailHwnd = detH
	c.mu.Unlock()

	readyCh <- nil

	var m winMsg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}

	cascadeCtrlMapMu.Lock()
	delete(cascadeCtrlByWnd, subH)
	delete(cascadeCtrlByWnd, detH)
	cascadeCtrlMapMu.Unlock()

	c.mu.Lock()
	c.subHwnd = 0
	c.detailHwnd = 0
	c.mu.Unlock()
}

func applyCascadeWindowChrome(hwnd windows.Handle, isLight bool) {
	if hwnd == 0 {
		return
	}
	corner := uint32(dwmCornerRound)
	borderCol := colorRGB(63, 63, 70)
	darkMode := uint32(1)
	if isLight {
		borderCol = colorRGB(212, 216, 224)
		darkMode = 0
	}
	_, _, _ = procDwmSetWindowAttr.Call(uintptr(hwnd), dwmAttrUseImmersiveDarkMode, uintptr(unsafe.Pointer(&darkMode)), 4)
	_, _, _ = procDwmSetWindowAttr.Call(uintptr(hwnd), dwmAttrCornerPreference, uintptr(unsafe.Pointer(&corner)), 4)
	_, _, _ = procDwmSetWindowAttr.Call(uintptr(hwnd), dwmAttrBorderColor, uintptr(unsafe.Pointer(&borderCol)), 4)
}

func (c *extendCascadeController) handleMsg(hwnd windows.Handle, msg uint32, wParam, lParam uintptr) uintptr {
	switch msg {
	case wmMouseActivate:
		return maNoActivate
	case wmEraseBkgnd:
		return 1
	case wmSetCursor:
		if (lParam & 0xFFFF) == htClient {
			hand, _, _ := procLoadCursorW.Call(0, idcHand)
			if hand != 0 {
				_, _, _ = procSetCursor.Call(hand)
				return 1
			}
		}
	case wmAppSyncCascade:
		c.syncOnUIThread()
		return 0
	case wmAppRefreshTheme:
		c.refreshThemeOnUIThread()
		return 0
	case wmAppHideCascade:
		c.hideOnUIThread()
		return 0
	case wmAppQuitCascade:
		c.hideOnUIThread()
		c.mu.Lock()
		subH := c.subHwnd
		detH := c.detailHwnd
		c.mu.Unlock()
		if detH != 0 {
			_, _, _ = procDestroyWindow.Call(uintptr(detH))
		}
		if subH != 0 {
			_, _, _ = procDestroyWindow.Call(uintptr(subH))
		}
		_, _, _ = procPostQuitMessage.Call(0)
		return 0
	case wmPaint:
		c.paintPane(hwnd)
		return 0
	case wmMouseMove:
		c.onMouseMove(hwnd, lParam)
		return 0
	case wmMouseLeave:
		c.onMouseLeave(hwnd)
		return 0
	case wmLButtonDown:
		c.onLButtonDown(hwnd, lParam)
		return 0
	case wmLButtonUp:
		c.onLButtonUp(hwnd, lParam)
		return 0
	}
	ret, _, _ := procDefWindowProcW.Call(uintptr(hwnd), uintptr(msg), wParam, lParam)
	return ret
}

func (c *extendCascadeController) hideOnUIThread() {
	c.mu.Lock()
	subH := c.subHwnd
	detH := c.detailHwnd
	c.hoverSub = -1
	c.hoverDetail = -1
	c.pressedSub = -1
	c.pressedDetail = -1
	c.trackSub = false
	c.trackDetail = false
	c.mu.Unlock()
	if detH != 0 {
		_, _, _ = procShowWindowWin.Call(uintptr(detH), swHide)
	}
	if subH != 0 {
		_, _, _ = procShowWindowWin.Call(uintptr(subH), swHide)
	}
}

func (c *extendCascadeController) refreshThemeOnUIThread() {
	c.mu.Lock()
	subH := c.subHwnd
	detH := c.detailHwnd
	c.mu.Unlock()
	isLight := c.isLightTheme()
	if subH != 0 {
		applyCascadeWindowChrome(subH, isLight)
		_, _, _ = procInvalidate.Call(uintptr(subH), 0, 0)
	}
	if detH != 0 {
		applyCascadeWindowChrome(detH, isLight)
		_, _, _ = procInvalidate.Call(uintptr(detH), 0, 0)
	}
}

func (c *extendCascadeController) syncOnUIThread() {
	c.mu.Lock()
	req := c.req
	subH := c.subHwnd
	detH := c.detailHwnd
	if !req.Visible || req.Status == nil || req.Status.Active == nil || req.Status.Active.State != "connected" {
		c.mu.Unlock()
		c.hideOnUIThread()
		return
	}
	owner := findOwnMainWindow(mainWindowTitle)
	scale := resolveCascadeScale(owner, req.ViewportWidthCss)
	c.scale = scale
	c.ownerHwnd = owner

	originX, originY := int32(0), int32(0)
	if owner != 0 {
		var pt point
		ok, _, _ := procClientToScr.Call(uintptr(owner), uintptr(unsafe.Pointer(&pt)))
		if ok != 0 {
			originX = pt.x
			originY = pt.y
		}
	}

	c.subItems = buildExtendSubMenuItems()
	if req.ActiveCategory != "" {
		c.activeCategory = req.ActiveCategory
	}
	activeCat := c.activeCategory
	if activeCat != "" {
		c.detailItems = buildExtendDetailMenuItems(activeCat, req.Status.Active)
	} else {
		c.detailItems = nil
	}

	subW, subHpx := measureCascadePaneSize(c.subItems, 132, scale)
	detW, detHpx := int32(0), int32(0)
	if len(c.detailItems) > 0 {
		detW, detHpx = measureCascadePaneSize(c.detailItems, 206, scale)
	}

	subX, subY, detX, detY := computeCascadeRightwardRects(
		originX, originY,
		req.CardRightCss, req.AnchorTopCss, scale,
		subW, subHpx, detW, detHpx,
	)
	c.subScreenRc = winRect{Left: subX, Top: subY, Right: subX + subW, Bottom: subY + subHpx}
	if detW > 0 {
		c.detailScreenRc = winRect{Left: detX, Top: detY, Right: detX + detW, Bottom: detY + detHpx}
	}
	c.mu.Unlock()

	isLight := c.isLightTheme()
	if subH != 0 {
		applyCascadeWindowChrome(subH, isLight)
		_, _, _ = procSetWindowPos.Call(
			uintptr(subH),
			hwndTopmost,
			uintptr(subX), uintptr(subY), uintptr(subW), uintptr(subHpx),
			swpNoActivate|swpShowWindow,
		)
		_, _, _ = procInvalidate.Call(uintptr(subH), 0, 0)
	}
	if detH != 0 {
		if detW > 0 && detHpx > 0 {
			applyCascadeWindowChrome(detH, isLight)
			_, _, _ = procSetWindowPos.Call(
				uintptr(detH),
				hwndTopmost,
				uintptr(detX), uintptr(detY), uintptr(detW), uintptr(detHpx),
				swpNoActivate|swpShowWindow,
			)
			_, _, _ = procInvalidate.Call(uintptr(detH), 0, 0)
		} else {
			_, _, _ = procShowWindowWin.Call(uintptr(detH), swHide)
		}
	}
}

func resolveCascadeScale(owner windows.Handle, viewportWidthCss float64) float64 {
	scale := 1.0
	if owner != 0 {
		var rc winRect
		ok, _, _ := procGetClientRect.Call(uintptr(owner), uintptr(unsafe.Pointer(&rc)))
		if ok != 0 && viewportWidthCss > 100 && rc.Right > 100 {
			scale = float64(rc.Right-rc.Left) / viewportWidthCss
		} else {
			dpi, _, _ := procGetDpiForWnd.Call(uintptr(owner))
			if dpi >= 96 {
				scale = float64(dpi) / 96.0
			}
		}
	}
	if scale < 0.75 {
		scale = 0.75
	} else if scale > 4.0 {
		scale = 4.0
	}
	return scale
}

func computeCascadeRightwardRects(
	originX, originY int32,
	cardRightCss, anchorTopCss, scale float64,
	subW, subH, detW, detH int32,
) (subX, subY, detX, detY int32) {
	gap := int32(math.Round(6 * scale))
	subX = originX + int32(math.Round(cardRightCss*scale)) + gap
	subY = originY + int32(math.Round(anchorTopCss*scale))
	detX = subX + subW + gap
	detY = subY

	// Keep popups vertically inside the target monitor's work area while strictly expanding rightward.
	packedPt := uintptr(uint64(uint32(subX)) | (uint64(uint32(subY)) << 32))
	var mi monitorInfo
	mi.CbSize = uint32(unsafe.Sizeof(mi))
	mon, _, _ := procMonitorFromPt.Call(
		packedPt,
		monitorNearest,
	)
	if mon != 0 {
		ok, _, _ := procGetMonitorInf.Call(mon, uintptr(unsafe.Pointer(&mi)))
		if ok != 0 {
			if subY+subH > mi.RcWork.Bottom-8 {
				subY = mi.RcWork.Bottom - 8 - subH
			}
			if subY < mi.RcWork.Top+8 {
				subY = mi.RcWork.Top + 8
			}
			if detH > 0 {
				if detY+detH > mi.RcWork.Bottom-8 {
					detY = mi.RcWork.Bottom - 8 - detH
				}
				if detY < mi.RcWork.Top+8 {
					detY = mi.RcWork.Top + 8
				}
			}
		}
	}
	return subX, subY, detX, detY
}

func buildExtendSubMenuItems() []extendMenuItemSpec {
	return []extendMenuItemSpec{
		{Kind: "category", Label: "显示", HasArrow: true, Category: "display"},
		{Kind: "category", Label: "方向", HasArrow: true, Category: "orientation"},
		{Kind: "category", Label: "画质", HasArrow: true, Category: "quality"},
		{Kind: "divider"},
		{Kind: "disconnect", Label: "断开副屏", Danger: true},
	}
}

func buildExtendDetailMenuItems(category string, active *tunnel.ExtendActiveSessionInfo) []extendMenuItemSpec {
	if active == nil {
		return nil
	}
	opts := active.Options
	natW := active.NativeWidth
	if natW <= 0 {
		natW = 1920
	}
	natH := active.NativeHeight
	if natH <= 0 {
		natH = 1080
	}

	switch category {
	case "display":
		orientedNatW := max(natW, natH)
		orientedNatH := min(natW, natH)
		if opts.Orientation == "portrait" {
			orientedNatW, orientedNatH = min(natW, natH), max(natW, natH)
		}
		items := []extendMenuItemSpec{
			{
				Kind:    "option",
				Label:   fmt.Sprintf("跟随副屏显示屏 (%d × %d)", orientedNatW, orientedNatH),
				Checked: opts.NativeMode,
				UpdatePatch: &tunnel.ExtendDisplayOptions{
					Width:      orientedNatW,
					Height:     orientedNatH,
					NativeMode: true,
				},
			},
		}
		presets := [][2]int{{1920, 1080}, {2560, 1440}, {2560, 1600}, {3840, 2160}}
		for _, p := range presets {
			rw, rh := p[0], p[1]
			if opts.Orientation == "portrait" {
				rw, rh = p[1], p[0]
			}
			isCur := !opts.NativeMode && opts.Width == rw && opts.Height == rh
			items = append(items, extendMenuItemSpec{
				Kind:    "option",
				Label:   fmt.Sprintf("%d × %d", rw, rh),
				Checked: isCur,
				UpdatePatch: &tunnel.ExtendDisplayOptions{
					Width:      rw,
					Height:     rh,
					NativeMode: false,
				},
			})
		}
		items = append(items, extendMenuItemSpec{Kind: "divider"})
		scales := []struct {
			pct   int
			label string
		}{
			{100, "缩放 100%"},
			{125, "缩放 125% (推荐)"},
			{150, "缩放 150%"},
			{175, "缩放 175%"},
			{200, "缩放 200%"},
		}
		for _, sc := range scales {
			pct := sc.pct
			items = append(items, extendMenuItemSpec{
				Kind:        "option",
				Label:       sc.label,
				Checked:     opts.ScalePercent == pct,
				UpdatePatch: &tunnel.ExtendDisplayOptions{ScalePercent: pct},
			})
		}
		return items

	case "orientation":
		curOrient := "landscape"
		if opts.Orientation == "portrait" {
			curOrient = "portrait"
		}
		return []extendMenuItemSpec{
			{
				Kind:        "option",
				Label:       "横向",
				Checked:     curOrient == "landscape",
				UpdatePatch: &tunnel.ExtendDisplayOptions{Orientation: "landscape"},
			},
			{
				Kind:        "option",
				Label:       "纵向",
				Checked:     curOrient == "portrait",
				UpdatePatch: &tunnel.ExtendDisplayOptions{Orientation: "portrait"},
			},
		}

	case "quality":
		curFPS := opts.FPS
		if curFPS <= 0 {
			curFPS = 60
		}
		var items []extendMenuItemSpec
		for _, f := range []int{30, 60, 90, 120} {
			fpsVal := f
			items = append(items, extendMenuItemSpec{
				Kind:        "option",
				Label:       fmt.Sprintf("%d 帧", fpsVal),
				Checked:     curFPS == fpsVal,
				UpdatePatch: &tunnel.ExtendDisplayOptions{FPS: fpsVal},
			})
		}
		items = append(items, extendMenuItemSpec{Kind: "divider"})
		curMbps := opts.BitrateMbps
		if curMbps <= 0 {
			curMbps = 14
		}
		bitrates := []struct {
			mbps  int
			label string
		}{
			{10, "自动"},
			{8, "高清 8M"},
			{14, "超清 14M"},
			{30, "原画 30M"},
			{60, "60M"},
			{120, "120M"},
			{200, "200M"},
		}
		for _, b := range bitrates {
			mbps := b.mbps
			items = append(items, extendMenuItemSpec{
				Kind:        "option",
				Label:       b.label,
				Checked:     curMbps == mbps,
				UpdatePatch: &tunnel.ExtendDisplayOptions{BitrateMbps: mbps},
			})
		}
		return items
	}
	return nil
}

func measureCascadePaneSize(items []extendMenuItemSpec, widthCss float64, scale float64) (w, h int32) {
	padY := 6.0
	itemH := 30.0
	divH := 5.0
	gap := 2.0
	totalCss := padY * 2
	for i, it := range items {
		if it.Kind == "divider" {
			totalCss += divH
		} else {
			totalCss += itemH
		}
		if i+1 < len(items) {
			totalCss += gap
		}
	}
	return int32(math.Round(widthCss * scale)), int32(math.Round(totalCss * scale))
}

func cascadeItemRects(items []extendMenuItemSpec, widthPx int32, scale float64) []winRect {
	padX := int32(math.Round(6 * scale))
	padY := int32(math.Round(6 * scale))
	itemH := int32(math.Round(30 * scale))
	divH := int32(math.Round(5 * scale))
	gap := int32(math.Round(2 * scale))
	y := padY
	out := make([]winRect, len(items))
	for i, it := range items {
		if it.Kind == "divider" {
			out[i] = winRect{Left: padX + int32(math.Round(2*scale)), Top: y, Right: widthPx - padX - int32(math.Round(2*scale)), Bottom: y + divH}
			y += divH
		} else {
			out[i] = winRect{Left: padX, Top: y, Right: widthPx - padX, Bottom: y + itemH}
			y += itemH
		}
		if i+1 < len(items) {
			y += gap
		}
	}
	return out
}

func (c *extendCascadeController) paneState(hwnd windows.Handle) (isSub bool, items []extendMenuItemSpec, hover int, activeCat string, scale float64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if hwnd == c.subHwnd {
		return true, append([]extendMenuItemSpec(nil), c.subItems...), c.hoverSub, c.activeCategory, c.scale
	}
	return false, append([]extendMenuItemSpec(nil), c.detailItems...), c.hoverDetail, c.activeCategory, c.scale
}

func (c *extendCascadeController) paintPane(hwnd windows.Handle) {
	var ps paintStruct
	hdcRaw, _, _ := procBeginPaint.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&ps)))
	if hdcRaw == 0 {
		return
	}
	hdc := windows.Handle(hdcRaw)
	defer procEndPaint.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&ps)))

	var rc winRect
	_, _, _ = procGetClientRect.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&rc)))
	w := rc.Right - rc.Left
	h := rc.Bottom - rc.Top
	if w <= 0 || h <= 0 {
		return
	}

	memDCRaw, _, _ := procCreateCompatDC.Call(uintptr(hdc))
	bmpRaw, _, _ := procCreateCompatBitmap.Call(uintptr(hdc), uintptr(w), uintptr(h))
	oldBmp, _, _ := procSelectObject.Call(memDCRaw, bmpRaw)

	isLight := c.isLightTheme()
	bgRGB := colorRGB(23, 23, 28)
	hoverRGB := colorRGB(39, 39, 46)
	dangerHoverRGB := colorRGB(58, 25, 31)
	divRGB := colorRGB(39, 39, 42)
	dotRGB := colorRGB(96, 165, 250)
	baseTextRGB := colorRGB(250, 250, 250)
	dangerTextRGB := colorRGB(252, 165, 165)
	arrowTextRGB := colorRGB(161, 161, 170)
	borderRGB := colorRGB(63, 63, 70)
	if isLight {
		bgRGB = colorRGB(255, 255, 255)
		hoverRGB = colorRGB(238, 240, 245)
		dangerHoverRGB = colorRGB(254, 226, 226)
		divRGB = colorRGB(226, 228, 234)
		dotRGB = colorRGB(37, 99, 235)
		baseTextRGB = colorRGB(17, 24, 39)
		dangerTextRGB = colorRGB(220, 38, 38)
		arrowTextRGB = colorRGB(100, 116, 139)
		borderRGB = colorRGB(212, 216, 224)
	}

	bgBrush, _, _ := procCreateSolidBrush.Call(uintptr(bgRGB))
	_, _, _ = procFillRect.Call(memDCRaw, uintptr(unsafe.Pointer(&rc)), bgBrush)
	_, _, _ = procDeleteObject.Call(bgBrush)

	isSub, items, hoverIdx, activeCat, scale := c.paneState(hwnd)
	rects := cascadeItemRects(items, w, scale)

	face := "Microsoft YaHei UI"
	if c != nil && c.app != nil {
		if custom := c.app.GetUIFont(); custom != "" {
			face = custom
		}
	}
	facePtr, err := windows.UTF16PtrFromString(face)
	if err != nil {
		facePtr, _ = windows.UTF16PtrFromString("Microsoft YaHei UI")
	}
	fontPx := int32(math.Round(15 * scale))
	if fontPx < 12 {
		fontPx = 12
	}
	fontRaw, _, _ := procCreateFontW.Call(
		uintptr(^uintptr(uint32(fontPx)-1)), // -fontPx
		0, 0, 0,
		fwNormal,
		0, 0, 0,
		defaultCharset,
		0, 0,
		clearTypeQual,
		0,
		uintptr(unsafe.Pointer(facePtr)),
	)
	oldFont, _, _ := procSelectObject.Call(memDCRaw, fontRaw)
	_, _, _ = procSetBkMode.Call(memDCRaw, transparentMode)

	hoverBrush, _, _ := procCreateSolidBrush.Call(uintptr(hoverRGB))
	dangerHoverBrush, _, _ := procCreateSolidBrush.Call(uintptr(dangerHoverRGB))
	divBrush, _, _ := procCreateSolidBrush.Call(uintptr(divRGB))
	dotBrush, _, _ := procCreateSolidBrush.Call(uintptr(dotRGB))
	nullPenObj, _, _ := procGetStockObject.Call(nullPen)
	oldPen, _, _ := procSelectObject.Call(memDCRaw, nullPenObj)
	roundR := int32(math.Round(12 * scale))

	for i, it := range items {
		r := rects[i]
		if it.Kind == "divider" {
			midY := (r.Top + r.Bottom) / 2
			lineRc := winRect{Left: r.Left, Top: midY, Right: r.Right, Bottom: midY + 1}
			_, _, _ = procFillRect.Call(memDCRaw, uintptr(unsafe.Pointer(&lineRc)), divBrush)
			continue
		}

		isActiveCat := isSub && it.Kind == "category" && it.Category == activeCat
		isHovered := i == hoverIdx
		if isHovered || isActiveCat {
			br := hoverBrush
			if it.Danger && isHovered {
				br = dangerHoverBrush
			}
			oldBr, _, _ := procSelectObject.Call(memDCRaw, br)
			_, _, _ = procRoundRect.Call(memDCRaw, uintptr(r.Left), uintptr(r.Top), uintptr(r.Right), uintptr(r.Bottom), uintptr(roundR), uintptr(roundR))
			_, _, _ = procSelectObject.Call(memDCRaw, oldBr)
		}

		if it.Checked {
			dotSize := int32(math.Round(5 * scale))
			if dotSize < 4 {
				dotSize = 4
			}
			dx := r.Left + int32(math.Round(10*scale))
			dy := (r.Top + r.Bottom - dotSize) / 2
			oldBr, _, _ := procSelectObject.Call(memDCRaw, dotBrush)
			_, _, _ = procEllipse.Call(memDCRaw, uintptr(dx), uintptr(dy), uintptr(dx+dotSize), uintptr(dy+dotSize))
			_, _, _ = procSelectObject.Call(memDCRaw, oldBr)
		}

		textColor := baseTextRGB
		if it.Danger && isHovered {
			textColor = dangerTextRGB
		}
		_, _, _ = procSetTextColor.Call(memDCRaw, uintptr(textColor))
		labelLeft := r.Left + int32(math.Round(10*scale))
		if !isSub {
			labelLeft = r.Left + int32(math.Round(22*scale))
		}
		labelRight := r.Right - int32(math.Round(10*scale))
		if it.HasArrow {
			labelRight -= int32(math.Round(12*scale))
		}
		textRc := winRect{Left: labelLeft, Top: r.Top, Right: labelRight, Bottom: r.Bottom}
		txtPtr, _ := windows.UTF16PtrFromString(it.Label)
		_, _, _ = procDrawTextW.Call(
			memDCRaw,
			uintptr(unsafe.Pointer(txtPtr)),
			^uintptr(0),
			uintptr(unsafe.Pointer(&textRc)),
			dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis|dtNoPrefix,
		)

		if it.HasArrow {
			_, _, _ = procSetTextColor.Call(memDCRaw, uintptr(arrowTextRGB))
			arrRc := winRect{Left: r.Right - int32(math.Round(18*scale)), Top: r.Top, Right: r.Right - int32(math.Round(8*scale)), Bottom: r.Bottom}
			arrPtr, _ := windows.UTF16PtrFromString("›")
			_, _, _ = procDrawTextW.Call(
				memDCRaw,
				uintptr(unsafe.Pointer(arrPtr)),
				^uintptr(0),
				uintptr(unsafe.Pointer(&arrRc)),
				dtRight|dtVCenter|dtSingleLine,
			)
		}
	}

	_, _, _ = procSelectObject.Call(memDCRaw, oldPen)
	_, _, _ = procDeleteObject.Call(hoverBrush)
	_, _, _ = procDeleteObject.Call(dangerHoverBrush)
	_, _, _ = procDeleteObject.Call(divBrush)
	_, _, _ = procDeleteObject.Call(dotBrush)
	_, _, _ = procSelectObject.Call(memDCRaw, oldFont)
	_, _, _ = procDeleteObject.Call(fontRaw)

	// Draw subtle 1px border around full popup rect (fallback for Win10 / crisp outline).
	borderBr, _, _ := procCreateSolidBrush.Call(uintptr(borderRGB))
	_, _, _ = procFrameRect.Call(memDCRaw, uintptr(unsafe.Pointer(&rc)), borderBr)
	_, _, _ = procDeleteObject.Call(borderBr)

	_, _, _ = procBitBlt.Call(uintptr(hdc), 0, 0, uintptr(w), uintptr(h), memDCRaw, 0, 0, 0x00CC0020) // SRCCOPY
	_, _, _ = procSelectObject.Call(memDCRaw, oldBmp)
	_, _, _ = procDeleteObject.Call(bmpRaw)
	_, _, _ = procDeleteDC.Call(memDCRaw)
}

func unpackMouseXY(lParam uintptr) (x, y int32) {
	return int32(int16(lParam & 0xFFFF)), int32(int16((lParam >> 16) & 0xFFFF))
}

func hitTestCascadeItem(hwnd windows.Handle, items []extendMenuItemSpec, scale float64, mx, my int32) int {
	var rc winRect
	_, _, _ = procGetClientRect.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&rc)))
	rects := cascadeItemRects(items, rc.Right-rc.Left, scale)
	for i, it := range items {
		if it.Kind == "divider" {
			continue
		}
		r := rects[i]
		if mx >= r.Left && mx <= r.Right && my >= r.Top && my <= r.Bottom {
			return i
		}
	}
	return -1
}

func (c *extendCascadeController) onMouseMove(hwnd windows.Handle, lParam uintptr) {
	mx, my := unpackMouseXY(lParam)
	c.mu.Lock()
	isSub := hwnd == c.subHwnd
	var items []extendMenuItemSpec
	if isSub {
		items = c.subItems
		if !c.trackSub {
			c.trackSub = true
			tme := trackMouseEventStruct{CbSize: uint32(unsafe.Sizeof(trackMouseEventStruct{})), DwFlags: tmeLeave, HwndTrack: hwnd}
			_, _, _ = procTrackMouseEv.Call(uintptr(unsafe.Pointer(&tme)))
		}
	} else {
		items = c.detailItems
		if !c.trackDetail {
			c.trackDetail = true
			tme := trackMouseEventStruct{CbSize: uint32(unsafe.Sizeof(trackMouseEventStruct{})), DwFlags: tmeLeave, HwndTrack: hwnd}
			_, _, _ = procTrackMouseEv.Call(uintptr(unsafe.Pointer(&tme)))
		}
	}
	scale := c.scale
	c.mu.Unlock()

	idx := hitTestCascadeItem(hwnd, items, scale, mx, my)
	needSync := false
	needRepaint := false
	var nextCategory string

	c.mu.Lock()
	if isSub {
		if c.hoverSub != idx {
			c.hoverSub = idx
			needRepaint = true
		}
		if idx >= 0 && idx < len(c.subItems) && c.subItems[idx].Kind == "category" {
			cat := c.subItems[idx].Category
			if cat != "" && cat != c.activeCategory {
				c.activeCategory = cat
				c.req.ActiveCategory = cat
				nextCategory = cat
				needSync = true
			}
		}
	} else {
		if c.hoverDetail != idx {
			c.hoverDetail = idx
			needRepaint = true
		}
	}
	c.mu.Unlock()

	if needSync {
		if c.app != nil && c.app.ctx != nil && nextCategory != "" {
			runtime.EventsEmit(c.app.ctx, "ldq:extend-category", nextCategory)
		}
		c.syncOnUIThread()
	} else if needRepaint {
		_, _, _ = procInvalidate.Call(uintptr(hwnd), 0, 0)
	}
}

func (c *extendCascadeController) onMouseLeave(hwnd windows.Handle) {
	c.mu.Lock()
	changed := false
	if hwnd == c.subHwnd {
		c.trackSub = false
		if c.hoverSub != -1 {
			c.hoverSub = -1
			changed = true
		}
	} else {
		c.trackDetail = false
		if c.hoverDetail != -1 {
			c.hoverDetail = -1
			changed = true
		}
	}
	c.mu.Unlock()
	if changed {
		_, _, _ = procInvalidate.Call(uintptr(hwnd), 0, 0)
	}
}

func (c *extendCascadeController) onLButtonDown(hwnd windows.Handle, lParam uintptr) {
	mx, my := unpackMouseXY(lParam)
	isSub, items, _, _, scale := c.paneState(hwnd)
	idx := hitTestCascadeItem(hwnd, items, scale, mx, my)
	c.mu.Lock()
	if isSub {
		c.pressedSub = idx
	} else {
		c.pressedDetail = idx
	}
	c.mu.Unlock()
}

func (c *extendCascadeController) onLButtonUp(hwnd windows.Handle, lParam uintptr) {
	mx, my := unpackMouseXY(lParam)
	isSub, items, _, _, scale := c.paneState(hwnd)
	idx := hitTestCascadeItem(hwnd, items, scale, mx, my)

	c.mu.Lock()
	pressed := c.pressedDetail
	c.pressedDetail = -1
	if isSub {
		pressed = c.pressedSub
		c.pressedSub = -1
	}
	c.mu.Unlock()

	if idx < 0 || idx != pressed || idx >= len(items) {
		return
	}
	item := items[idx]
	switch item.Kind {
	case "category":
		if item.Category != "" {
			c.mu.Lock()
			c.activeCategory = item.Category
			c.req.ActiveCategory = item.Category
			c.mu.Unlock()
			if c.app != nil && c.app.ctx != nil {
				runtime.EventsEmit(c.app.ctx, "ldq:extend-category", item.Category)
			}
			c.syncOnUIThread()
		}
	case "disconnect":
		c.hideOnUIThread()
		if c.app != nil {
			app := c.app
			go func() {
				ext, err := app.DisconnectExtendDisplay()
				if app.ctx != nil {
					if err != nil {
						runtime.EventsEmit(app.ctx, "ldq:extend-error", "断开无线副屏失败："+err.Error())
						return
					}
					runtime.EventsEmit(app.ctx, "ldq:extend-state", ext)
					runtime.EventsEmit(app.ctx, "ldq:extend-toast", "已断开无线副屏")
				}
			}()
		}
	case "option":
		if item.UpdatePatch != nil && c.app != nil {
			patch := *item.UpdatePatch
			// Optimistic update on local popup so dot indicator responds immediately.
			c.applyOptimisticPatch(patch)
			c.syncOnUIThread()
			app := c.app
			go func() {
				ext, err := app.UpdateExtendDisplay(patch)
				if app.ctx != nil {
					if err != nil {
						runtime.EventsEmit(app.ctx, "ldq:extend-error", "更新无线副屏设置失败："+err.Error())
						return
					}
					c.mu.Lock()
					if c.req.Visible {
						c.req.Status = &ext
					}
					c.mu.Unlock()
					c.Sync(c.snapshotReq())
					runtime.EventsEmit(app.ctx, "ldq:extend-state", ext)
				}
			}()
		}
	}
}

func (c *extendCascadeController) snapshotReq() ExtendCascadeMenuRequest {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.req
}

func (c *extendCascadeController) applyOptimisticPatch(patch tunnel.ExtendDisplayOptions) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.req.Status == nil || c.req.Status.Active == nil {
		return
	}
	opts := &c.req.Status.Active.Options
	if patch.FPS > 0 {
		opts.FPS = patch.FPS
	}
	if patch.BitrateMbps > 0 {
		opts.BitrateMbps = patch.BitrateMbps
	}
	if patch.ScalePercent > 0 {
		opts.ScalePercent = patch.ScalePercent
	}
	if patch.Orientation != "" {
		orient := strings.ToLower(strings.TrimSpace(patch.Orientation))
		if orient == "portrait" || orient == "landscape" {
			opts.Orientation = orient
			if orient == "portrait" && opts.Width > opts.Height {
				opts.Width, opts.Height = opts.Height, opts.Width
			} else if orient == "landscape" && opts.Height > opts.Width {
				opts.Width, opts.Height = opts.Height, opts.Width
			}
		}
	}
	if patch.Width >= 480 && patch.Height >= 480 {
		opts.Width = patch.Width
		opts.Height = patch.Height
		opts.NativeMode = patch.NativeMode
	}
}
