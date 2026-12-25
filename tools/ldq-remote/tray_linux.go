//go:build linux

package main

import (
	"fmt"
	"image"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/introspect"
	"github.com/godbus/dbus/v5/prop"
)

const (
	sniObjectPath      = dbus.ObjectPath("/StatusNotifierItem")
	sniMenuObjectPath  = dbus.ObjectPath("/MenuBar")
	sniInterfaceName   = "org.kde.StatusNotifierItem"
	sniWatcherName     = "org.kde.StatusNotifierWatcher"
	sniWatcherPath     = dbus.ObjectPath("/StatusNotifierWatcher")
	dbusMenuInterface  = "com.canonical.dbusmenu"
	notifyBusName      = "org.freedesktop.Notifications"
	notifyObjectPath   = dbus.ObjectPath("/org/freedesktop/Notifications")
	notifyInterface    = "org.freedesktop.Notifications"
	linuxNotifTimeout  = 5 * time.Second
)

const (
	linuxMenuIDStatus           int32 = 1
	linuxMenuIDSep1             int32 = 2
	linuxMenuIDToggleWindow     int32 = 3
	linuxMenuIDSep2             int32 = 4
	linuxMenuIDStartService     int32 = 5
	linuxMenuIDStopService      int32 = 6
	linuxMenuIDRestartHost      int32 = 7
	linuxMenuIDDesktopAutostart int32 = 8
	linuxMenuIDServiceAutostart int32 = 9
	linuxMenuIDSep3             int32 = 10
	linuxMenuIDOpenLogs         int32 = 11
	linuxMenuIDSep4             int32 = 12
	linuxMenuIDQuit             int32 = 13
	linuxMenuIDQuitAll          int32 = 14
)

const sniIntrospectXML = `
<node>
  <interface name="org.kde.StatusNotifierItem">
    <property name="Category" type="s" access="read"/>
    <property name="Id" type="s" access="read"/>
    <property name="Title" type="s" access="read"/>
    <property name="Status" type="s" access="read"/>
    <property name="WindowId" type="i" access="read"/>
    <property name="IconName" type="s" access="read"/>
    <property name="IconPixmap" type="a(iiay)" access="read"/>
    <property name="OverlayIconName" type="s" access="read"/>
    <property name="OverlayIconPixmap" type="a(iiay)" access="read"/>
    <property name="AttentionIconName" type="s" access="read"/>
    <property name="AttentionIconPixmap" type="a(iiay)" access="read"/>
    <property name="AttentionMovieName" type="s" access="read"/>
    <property name="ToolTip" type="(sa(iiay)ss)" access="read"/>
    <property name="ItemIsMenu" type="b" access="read"/>
    <property name="Menu" type="o" access="read"/>
    <method name="ContextMenu">
      <arg name="x" type="i" direction="in"/>
      <arg name="y" type="i" direction="in"/>
    </method>
    <method name="Activate">
      <arg name="x" type="i" direction="in"/>
      <arg name="y" type="i" direction="in"/>
    </method>
    <method name="SecondaryActivate">
      <arg name="x" type="i" direction="in"/>
      <arg name="y" type="i" direction="in"/>
    </method>
    <method name="Scroll">
      <arg name="delta" type="i" direction="in"/>
      <arg name="orientation" type="s" direction="in"/>
    </method>
    <signal name="NewTitle"/>
    <signal name="NewIcon"/>
    <signal name="NewAttentionIcon"/>
    <signal name="NewOverlayIcon"/>
    <signal name="NewToolTip"/>
    <signal name="NewStatus">
      <arg name="status" type="s"/>
    </signal>
  </interface>
` + introspect.IntrospectDataString + `</node>`

const menuIntrospectXML = `
<node>
  <interface name="com.canonical.dbusmenu">
    <property name="Version" type="u" access="read"/>
    <property name="TextDirection" type="s" access="read"/>
    <property name="Status" type="s" access="read"/>
    <property name="IconThemePath" type="as" access="read"/>
    <method name="GetLayout">
      <arg name="parentId" type="i" direction="in"/>
      <arg name="recursionDepth" type="i" direction="in"/>
      <arg name="propertyNames" type="as" direction="in"/>
      <arg name="revision" type="u" direction="out"/>
      <arg name="layout" type="(ia{sv}av)" direction="out"/>
    </method>
    <method name="GetGroupProperties">
      <arg name="ids" type="ai" direction="in"/>
      <arg name="propertyNames" type="as" direction="in"/>
      <arg name="properties" type="a(ia{sv})" direction="out"/>
    </method>
    <method name="GetProperty">
      <arg name="id" type="i" direction="in"/>
      <arg name="name" type="s" direction="in"/>
      <arg name="value" type="v" direction="out"/>
    </method>
    <method name="Event">
      <arg name="id" type="i" direction="in"/>
      <arg name="eventId" type="s" direction="in"/>
      <arg name="data" type="v" direction="in"/>
      <arg name="timestamp" type="u" direction="in"/>
    </method>
    <method name="EventGroup">
      <arg name="events" type="a(isvu)" direction="in"/>
      <arg name="idErrors" type="ai" direction="out"/>
    </method>
    <method name="AboutToShow">
      <arg name="id" type="i" direction="in"/>
      <arg name="needUpdate" type="b" direction="out"/>
    </method>
    <method name="AboutToShowGroup">
      <arg name="ids" type="ai" direction="in"/>
      <arg name="updatesNeeded" type="ai" direction="out"/>
      <arg name="idErrors" type="ai" direction="out"/>
    </method>
    <signal name="ItemsPropertiesUpdated">
      <arg name="updatedProps" type="a(ia{sv})" direction="out"/>
      <arg name="removedProps" type="a(ias)" direction="out"/>
    </signal>
    <signal name="LayoutUpdated">
      <arg name="revision" type="u" direction="out"/>
      <arg name="parent" type="i" direction="out"/>
    </signal>
    <signal name="ItemActivationRequested">
      <arg name="id" type="i" direction="out"/>
      <arg name="timestamp" type="u" direction="out"/>
    </signal>
  </interface>
` + introspect.IntrospectDataString + `</node>`

type sniPixmap struct {
	Width  int32
	Height int32
	Data   []byte
}

type sniToolTip struct {
	IconName    string
	IconPixmap  []sniPixmap
	Title       string
	Description string
}

type dbusMenuLayoutItem struct {
	ID         int32
	Properties map[string]dbus.Variant
	Children   []dbus.Variant
}

type dbusMenuGroupProp struct {
	ID         int32
	Properties map[string]dbus.Variant
}

type dbusMenuEvent struct {
	ID        int32
	EventID   string
	Data      dbus.Variant
	Timestamp uint32
}

var linuxTrayRegistered atomic.Bool

type TrayController struct {
	mu             sync.RWMutex
	conn           *dbus.Conn
	busName        string
	sniProps       *prop.Properties
	menuProps      *prop.Properties
	iconOnline     []sniPixmap
	iconStandby    []sniPixmap
	state          TrayState
	hasState       bool
	menuRevision   uint32
	closed         bool
	stopCh         chan struct{}
	sigCh          chan *dbus.Signal
	callbacks      TrayCallbacks
	notifMu        sync.Mutex
	lastNotifID    uint32
	lastNotifTimer *time.Timer
	hasActiveNotif atomic.Bool
}

func nrgbaToSNIPixmap(img *image.NRGBA) sniPixmap {
	if img == nil {
		return sniPixmap{}
	}
	b := img.Bounds()
	w := b.Dx()
	h := b.Dy()
	data := make([]byte, w*h*4)
	idx := 0
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := img.NRGBAAt(x, y)
			// SNI IconPixmap uses network byte order (big-endian) premultiplied ARGB32.
			a := uint16(c.A)
			data[idx] = c.A
			data[idx+1] = uint8((uint16(c.R) * a) / 255)
			data[idx+2] = uint8((uint16(c.G) * a) / 255)
			data[idx+3] = uint8((uint16(c.B) * a) / 255)
			idx += 4
		}
	}
	return sniPixmap{
		Width:  int32(w),
		Height: int32(h),
		Data:   data,
	}
}

func StartTray(cb TrayCallbacks) (*TrayController, error) {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return nil, err
	}

	onlineIcons := []sniPixmap{
		nrgbaToSNIPixmap(renderHollowTrayIconImage(24, true)),
		nrgbaToSNIPixmap(renderHollowTrayIconImage(32, true)),
	}
	standbyIcons := []sniPixmap{
		nrgbaToSNIPixmap(renderHollowTrayIconImage(24, false)),
		nrgbaToSNIPixmap(renderHollowTrayIconImage(32, false)),
	}

	initState := TrayState{
		WindowVisible: true,
		StatusLabel:   "状态：检测中...",
		Tooltip:       "LDQ远程",
	}

	tc := &TrayController{
		conn:         conn,
		busName:      fmt.Sprintf("org.kde.StatusNotifierItem-%d-1", os.Getpid()),
		iconOnline:   onlineIcons,
		iconStandby:  standbyIcons,
		state:        initState,
		menuRevision: 1,
		stopCh:       make(chan struct{}),
		sigCh:        make(chan *dbus.Signal, 16),
		callbacks:    cb,
	}

	sniObj := &sniDBusObject{ctrl: tc}
	menuObj := &dbusMenuObject{ctrl: tc}

	if err := conn.Export(sniObj, sniObjectPath, sniInterfaceName); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if err := conn.Export(introspect.Introspectable(sniIntrospectXML), sniObjectPath, "org.freedesktop.DBus.Introspectable"); err != nil {
		_ = conn.Close()
		return nil, err
	}
	sniPropsSpec := prop.Map{
		sniInterfaceName: {
			"Category":            {Value: "ApplicationStatus", Writable: false, Emit: prop.EmitTrue},
			"Id":                  {Value: "ldq-remote", Writable: false, Emit: prop.EmitTrue},
			"Title":               {Value: "LDQ远程", Writable: false, Emit: prop.EmitTrue},
			"Status":              {Value: "Active", Writable: false, Emit: prop.EmitTrue},
			"WindowId":            {Value: int32(0), Writable: false, Emit: prop.EmitTrue},
			"IconName":            {Value: "", Writable: false, Emit: prop.EmitTrue},
			"IconPixmap":          {Value: standbyIcons, Writable: false, Emit: prop.EmitTrue},
			"OverlayIconName":     {Value: "", Writable: false, Emit: prop.EmitTrue},
			"OverlayIconPixmap":   {Value: []sniPixmap{}, Writable: false, Emit: prop.EmitTrue},
			"AttentionIconName":   {Value: "", Writable: false, Emit: prop.EmitTrue},
			"AttentionIconPixmap": {Value: []sniPixmap{}, Writable: false, Emit: prop.EmitTrue},
			"AttentionMovieName":  {Value: "", Writable: false, Emit: prop.EmitTrue},
			"ToolTip": {
				Value:    sniToolTip{Title: "LDQ远程", Description: initState.Tooltip},
				Writable: false,
				Emit:     prop.EmitTrue,
			},
			"ItemIsMenu": {Value: false, Writable: false, Emit: prop.EmitTrue},
			"Menu":       {Value: sniMenuObjectPath, Writable: false, Emit: prop.EmitTrue},
		},
	}
	sniProps, err := prop.Export(conn, sniObjectPath, sniPropsSpec)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	tc.sniProps = sniProps

	if err := conn.Export(menuObj, sniMenuObjectPath, dbusMenuInterface); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if err := conn.Export(introspect.Introspectable(menuIntrospectXML), sniMenuObjectPath, "org.freedesktop.DBus.Introspectable"); err != nil {
		_ = conn.Close()
		return nil, err
	}
	menuPropsSpec := prop.Map{
		dbusMenuInterface: {
			"Version":       {Value: uint32(3), Writable: false, Emit: prop.EmitTrue},
			"TextDirection": {Value: "ltr", Writable: false, Emit: prop.EmitTrue},
			"Status":        {Value: "normal", Writable: false, Emit: prop.EmitTrue},
			"IconThemePath": {Value: []string{}, Writable: false, Emit: prop.EmitTrue},
		},
	}
	menuProps, err := prop.Export(conn, sniMenuObjectPath, menuPropsSpec)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	tc.menuProps = menuProps

	reply, err := conn.RequestName(tc.busName, dbus.NameFlagDoNotQueue)
	if err != nil || reply != dbus.RequestNameReplyPrimaryOwner {
		_ = conn.Close()
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("request dbus name %s failed: reply=%d", tc.busName, reply)
	}

	_ = conn.AddMatchSignal(
		dbus.WithMatchInterface("org.freedesktop.DBus"),
		dbus.WithMatchMember("NameOwnerChanged"),
		dbus.WithMatchArg(0, sniWatcherName),
	)
	conn.Signal(tc.sigCh)

	tc.registerWithWatcher()
	go tc.watchOwnerLoop()
	return tc, nil
}

func (t *TrayController) watchOwnerLoop() {
	for {
		select {
		case <-t.stopCh:
			return
		case sig, ok := <-t.sigCh:
			if !ok {
				return
			}
			if sig == nil || sig.Name != "org.freedesktop.DBus.NameOwnerChanged" || len(sig.Body) < 3 {
				continue
			}
			name, _ := sig.Body[0].(string)
			newOwner, _ := sig.Body[2].(string)
			if name != sniWatcherName {
				continue
			}
			if strings.TrimSpace(newOwner) == "" {
				linuxTrayRegistered.Store(false)
			} else {
				t.registerWithWatcher()
			}
		}
	}
}

func (t *TrayController) registerWithWatcher() {
	t.mu.RLock()
	conn := t.conn
	busName := t.busName
	closed := t.closed
	t.mu.RUnlock()
	if closed || conn == nil {
		return
	}
	obj := conn.Object(sniWatcherName, sniWatcherPath)
	call := obj.Call(sniWatcherName+".RegisterStatusNotifierItem", 0, busName)
	if call.Err != nil {
		linuxTrayRegistered.Store(false)
		return
	}
	linuxTrayRegistered.Store(true)
}

func (t *TrayController) UpdateStatus(online bool, statusLabel, tooltip string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	st := t.state
	st.Online = online
	if statusLabel != "" {
		st.StatusLabel = statusLabel
	}
	if tooltip != "" {
		st.Tooltip = tooltip
	}
	t.mu.Unlock()
	t.UpdateState(st)
}

func (t *TrayController) UpdateState(st TrayState) {
	if t == nil {
		return
	}
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	if st.StatusLabel == "" {
		st.StatusLabel = t.state.StatusLabel
	}
	if st.Tooltip == "" {
		st.Tooltip = t.state.Tooltip
	}
	if t.hasState && t.state == st {
		t.mu.Unlock()
		return
	}
	prevOnline := t.state.Online
	prevTip := t.state.Tooltip
	t.state = st
	t.hasState = true
	t.menuRevision++
	rev := t.menuRevision
	conn := t.conn
	sniProps := t.sniProps
	icons := t.iconStandby
	if st.Online {
		icons = t.iconOnline
	}
	t.mu.Unlock()

	if conn == nil {
		return
	}
	if sniProps != nil {
		if prevOnline != st.Online {
			sniProps.SetMust(sniInterfaceName, "IconPixmap", icons)
			_ = conn.Emit(sniObjectPath, sniInterfaceName+".NewIcon")
		}
		if prevTip != st.Tooltip {
			sniProps.SetMust(sniInterfaceName, "ToolTip", sniToolTip{
				Title:       "LDQ远程",
				Description: st.Tooltip,
			})
			_ = conn.Emit(sniObjectPath, sniInterfaceName+".NewToolTip")
		}
	}
	_ = conn.Emit(sniMenuObjectPath, dbusMenuInterface+".LayoutUpdated", rev, int32(0))
}

func (t *TrayController) SetWindowVisible(visible bool) {
	if t == nil {
		return
	}
	t.mu.Lock()
	if t.closed || t.state.WindowVisible == visible {
		t.mu.Unlock()
		return
	}
	st := t.state
	st.WindowVisible = visible
	t.mu.Unlock()
	t.UpdateState(st)
}

func (t *TrayController) ShowNotification(title, body string) {
	if t == nil {
		return
	}
	cleanTitle := strings.TrimSpace(title)
	cleanBody := strings.TrimSpace(body)
	if cleanTitle == "" && cleanBody == "" {
		return
	}
	if cleanTitle == "" {
		cleanTitle = "LDQ远程"
	}
	t.mu.RLock()
	conn := t.conn
	closed := t.closed
	t.mu.RUnlock()
	if closed || conn == nil {
		return
	}
	go func() {
		t.notifMu.Lock()
		defer t.notifMu.Unlock()

		t.mu.RLock()
		curConn := t.conn
		isClosed := t.closed
		t.mu.RUnlock()
		if isClosed || curConn == nil {
			return
		}

		obj := curConn.Object(notifyBusName, notifyObjectPath)
		var newID uint32
		err := obj.Call(
			notifyInterface+".Notify",
			0,
			"LDQ远程",
			t.lastNotifID, // Replace previous LDQ notification in-place instead of stacking duplicates
			"ldq-remote",
			cleanTitle,
			cleanBody,
			[]string{},
			map[string]dbus.Variant{
				"desktop-entry": dbus.MakeVariant("ldq-remote"),
				"transient":     dbus.MakeVariant(true), // Do not persist in GNOME notification tray history
				"category":      dbus.MakeVariant("network.connected"),
			},
			int32(linuxNotifTimeout/time.Millisecond),
		).Store(&newID)
		if err != nil {
			return
		}
		if newID != 0 {
			t.lastNotifID = newID
			t.hasActiveNotif.Store(true)
			if t.lastNotifTimer != nil {
				t.lastNotifTimer.Stop()
			}
			dismissID := newID
			t.lastNotifTimer = time.AfterFunc(linuxNotifTimeout, func() {
				t.closeNotificationByID(dismissID)
			})
		}
	}()
}

func (t *TrayController) closeNotificationByID(targetID uint32) {
	if t == nil || targetID == 0 {
		return
	}
	t.notifMu.Lock()
	if t.lastNotifID != targetID {
		t.notifMu.Unlock()
		return
	}
	t.lastNotifID = 0
	t.hasActiveNotif.Store(false)
	if t.lastNotifTimer != nil {
		t.lastNotifTimer.Stop()
		t.lastNotifTimer = nil
	}
	t.mu.RLock()
	conn := t.conn
	closed := t.closed
	t.mu.RUnlock()
	t.notifMu.Unlock()

	if closed || conn == nil {
		return
	}
	obj := conn.Object(notifyBusName, notifyObjectPath)
	_ = obj.Call(notifyInterface+".CloseNotification", 0, targetID).Err
}

func (t *TrayController) ClearNotification() {
	if t == nil || !t.hasActiveNotif.Load() {
		return
	}
	t.notifMu.Lock()
	id := t.lastNotifID
	t.lastNotifID = 0
	t.hasActiveNotif.Store(false)
	if t.lastNotifTimer != nil {
		t.lastNotifTimer.Stop()
		t.lastNotifTimer = nil
	}
	t.mu.RLock()
	conn := t.conn
	closed := t.closed
	t.mu.RUnlock()
	t.notifMu.Unlock()

	if id == 0 || closed || conn == nil {
		return
	}
	go func() {
		obj := conn.Object(notifyBusName, notifyObjectPath)
		_ = obj.Call(notifyInterface+".CloseNotification", 0, id).Err
	}()
}

func (t *TrayController) Close() {
	if t == nil {
		return
	}
	t.notifMu.Lock()
	notifID := t.lastNotifID
	t.lastNotifID = 0
	t.hasActiveNotif.Store(false)
	if t.lastNotifTimer != nil {
		t.lastNotifTimer.Stop()
		t.lastNotifTimer = nil
	}
	t.notifMu.Unlock()

	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	t.closed = true
	conn := t.conn
	t.conn = nil
	close(t.stopCh)
	t.mu.Unlock()

	linuxTrayRegistered.Store(false)
	if conn != nil {
		if notifID != 0 {
			_ = conn.Object(notifyBusName, notifyObjectPath).Call(notifyInterface+".CloseNotification", 0, notifID).Err
		}
		conn.RemoveSignal(t.sigCh)
		_ = conn.Close()
	}
}

func platformHideToTray() {}

func platformShowMainWindow() {}

func platformInitWindowVisibility(_ bool) {}

func platformHasActiveTray() bool {
	return linuxTrayRegistered.Load()
}

type sniDBusObject struct {
	ctrl *TrayController
}

func (s *sniDBusObject) ContextMenu(_, _ int32) *dbus.Error {
	return nil
}

func (s *sniDBusObject) Activate(_, _ int32) *dbus.Error {
	if s.ctrl == nil {
		return nil
	}
	s.ctrl.mu.RLock()
	cb := s.ctrl.callbacks
	closed := s.ctrl.closed
	s.ctrl.mu.RUnlock()
	if !closed && cb.OnOpen != nil {
		go cb.OnOpen()
	}
	return nil
}

func (s *sniDBusObject) SecondaryActivate(x, y int32) *dbus.Error {
	return s.Activate(x, y)
}

func (s *sniDBusObject) Scroll(_ int32, _ string) *dbus.Error {
	return nil
}

type dbusMenuObject struct {
	ctrl *TrayController
}

func (t *TrayController) buildMenuItems() ([]dbusMenuLayoutItem, uint32) {
	t.mu.RLock()
	st := t.state
	rev := t.menuRevision
	t.mu.RUnlock()

	statusText := strings.TrimSpace(st.StatusLabel)
	if statusText == "" {
		statusText = "状态：检测中..."
	}
	toggleText := "打开 LDQ远程控制台"
	if st.WindowVisible {
		toggleText = "隐藏窗口"
	}

	items := []dbusMenuLayoutItem{
		{
			ID: linuxMenuIDStatus,
			Properties: map[string]dbus.Variant{
				"label":   dbus.MakeVariant(statusText),
				"enabled": dbus.MakeVariant(false),
				"visible": dbus.MakeVariant(true),
			},
		},
		{
			ID: linuxMenuIDSep1,
			Properties: map[string]dbus.Variant{
				"type":    dbus.MakeVariant("separator"),
				"visible": dbus.MakeVariant(true),
			},
		},
		{
			ID: linuxMenuIDToggleWindow,
			Properties: map[string]dbus.Variant{
				"label":   dbus.MakeVariant(toggleText),
				"enabled": dbus.MakeVariant(true),
				"visible": dbus.MakeVariant(true),
			},
		},
		{
			ID: linuxMenuIDSep2,
			Properties: map[string]dbus.Variant{
				"type":    dbus.MakeVariant("separator"),
				"visible": dbus.MakeVariant(true),
			},
		},
	}

	if st.ServiceInstalled && !st.ServiceRunning {
		items = append(items, dbusMenuLayoutItem{
			ID: linuxMenuIDStartService,
			Properties: map[string]dbus.Variant{
				"label":   dbus.MakeVariant("启动后台服务"),
				"enabled": dbus.MakeVariant(true),
				"visible": dbus.MakeVariant(true),
			},
		})
	}
	if st.ServiceInstalled && st.ServiceRunning {
		items = append(items, dbusMenuLayoutItem{
			ID: linuxMenuIDStopService,
			Properties: map[string]dbus.Variant{
				"label":   dbus.MakeVariant("停止后台服务"),
				"enabled": dbus.MakeVariant(true),
				"visible": dbus.MakeVariant(true),
			},
		})
	}
	if st.ServiceRunning || st.HostRunning {
		items = append(items, dbusMenuLayoutItem{
			ID: linuxMenuIDRestartHost,
			Properties: map[string]dbus.Variant{
				"label":   dbus.MakeVariant("重启隧道子进程"),
				"enabled": dbus.MakeVariant(true),
				"visible": dbus.MakeVariant(true),
			},
		})
	}

	desktopToggle := int32(0)
	if st.DesktopAutostart {
		desktopToggle = 1
	}
	items = append(items, dbusMenuLayoutItem{
		ID: linuxMenuIDDesktopAutostart,
		Properties: map[string]dbus.Variant{
			"label":        dbus.MakeVariant("开机自动启动界面"),
			"toggle-type":  dbus.MakeVariant("checkmark"),
			"toggle-state": dbus.MakeVariant(desktopToggle),
			"enabled":      dbus.MakeVariant(true),
			"visible":      dbus.MakeVariant(true),
		},
	})

	if st.ServiceInstalled {
		serviceToggle := int32(0)
		if st.ServiceAutostart {
			serviceToggle = 1
		}
		items = append(items, dbusMenuLayoutItem{
			ID: linuxMenuIDServiceAutostart,
			Properties: map[string]dbus.Variant{
				"label":        dbus.MakeVariant("后台服务开机自启"),
				"toggle-type":  dbus.MakeVariant("checkmark"),
				"toggle-state": dbus.MakeVariant(serviceToggle),
				"enabled":      dbus.MakeVariant(true),
				"visible":      dbus.MakeVariant(true),
			},
		})
	}

	items = append(items,
		dbusMenuLayoutItem{
			ID: linuxMenuIDSep3,
			Properties: map[string]dbus.Variant{
				"type":    dbus.MakeVariant("separator"),
				"visible": dbus.MakeVariant(true),
			},
		},
		dbusMenuLayoutItem{
			ID: linuxMenuIDOpenLogs,
			Properties: map[string]dbus.Variant{
				"label":   dbus.MakeVariant("打开日志目录"),
				"enabled": dbus.MakeVariant(true),
				"visible": dbus.MakeVariant(true),
			},
		},
		dbusMenuLayoutItem{
			ID: linuxMenuIDSep4,
			Properties: map[string]dbus.Variant{
				"type":    dbus.MakeVariant("separator"),
				"visible": dbus.MakeVariant(true),
			},
		},
		dbusMenuLayoutItem{
			ID: linuxMenuIDQuit,
			Properties: map[string]dbus.Variant{
				"label":   dbus.MakeVariant("退出界面（保留后台服务）"),
				"enabled": dbus.MakeVariant(true),
				"visible": dbus.MakeVariant(true),
			},
		},
	)

	if st.ServiceRunning {
		items = append(items, dbusMenuLayoutItem{
			ID: linuxMenuIDQuitAll,
			Properties: map[string]dbus.Variant{
				"label":   dbus.MakeVariant("退出并停止后台服务"),
				"enabled": dbus.MakeVariant(true),
				"visible": dbus.MakeVariant(true),
			},
		})
	}

	return items, rev
}

func filterMenuProps(props map[string]dbus.Variant, propertyNames []string) map[string]dbus.Variant {
	if len(propertyNames) == 0 {
		return props
	}
	out := make(map[string]dbus.Variant, len(propertyNames))
	for _, k := range propertyNames {
		if v, ok := props[k]; ok {
			out[k] = v
		}
	}
	return out
}

func (m *dbusMenuObject) GetLayout(parentID int32, recursionDepth int32, propertyNames []string) (uint32, dbusMenuLayoutItem, *dbus.Error) {
	items, rev := m.ctrl.buildMenuItems()
	if parentID != 0 {
		for _, it := range items {
			if it.ID == parentID {
				it.Properties = filterMenuProps(it.Properties, propertyNames)
				it.Children = []dbus.Variant{}
				return rev, it, nil
			}
		}
		return rev, dbusMenuLayoutItem{ID: parentID, Properties: map[string]dbus.Variant{}, Children: []dbus.Variant{}}, nil
	}

	root := dbusMenuLayoutItem{
		ID: 0,
		Properties: map[string]dbus.Variant{
			"children-display": dbus.MakeVariant("submenu"),
		},
		Children: []dbus.Variant{},
	}
	if recursionDepth != 0 {
		children := make([]dbus.Variant, 0, len(items))
		for _, it := range items {
			it.Properties = filterMenuProps(it.Properties, propertyNames)
			it.Children = []dbus.Variant{}
			children = append(children, dbus.MakeVariant(it))
		}
		root.Children = children
	}
	return rev, root, nil
}

func (m *dbusMenuObject) GetGroupProperties(ids []int32, propertyNames []string) ([]dbusMenuGroupProp, *dbus.Error) {
	items, _ := m.ctrl.buildMenuItems()
	byID := make(map[int32]map[string]dbus.Variant, len(items))
	for _, it := range items {
		byID[it.ID] = it.Properties
	}
	out := make([]dbusMenuGroupProp, 0, len(ids))
	for _, id := range ids {
		if props, ok := byID[id]; ok {
			out = append(out, dbusMenuGroupProp{
				ID:         id,
				Properties: filterMenuProps(props, propertyNames),
			})
		} else if id == 0 {
			out = append(out, dbusMenuGroupProp{
				ID: 0,
				Properties: filterMenuProps(map[string]dbus.Variant{
					"children-display": dbus.MakeVariant("submenu"),
				}, propertyNames),
			})
		}
	}
	return out, nil
}

func (m *dbusMenuObject) GetProperty(id int32, name string) (dbus.Variant, *dbus.Error) {
	items, _ := m.ctrl.buildMenuItems()
	for _, it := range items {
		if it.ID == id {
			if v, ok := it.Properties[name]; ok {
				return v, nil
			}
			return dbus.MakeVariant(""), nil
		}
	}
	return dbus.MakeVariant(""), nil
}

func (m *dbusMenuObject) Event(id int32, eventID string, _ dbus.Variant, _ uint32) *dbus.Error {
	if eventID != "clicked" || m.ctrl == nil {
		return nil
	}
	m.ctrl.mu.RLock()
	cb := m.ctrl.callbacks
	st := m.ctrl.state
	closed := m.ctrl.closed
	m.ctrl.mu.RUnlock()
	if closed {
		return nil
	}

	switch id {
	case linuxMenuIDToggleWindow:
		if st.WindowVisible {
			if cb.OnHide != nil {
				go cb.OnHide()
			}
		} else {
			if cb.OnOpen != nil {
				go cb.OnOpen()
			}
		}
	case linuxMenuIDStartService:
		if cb.OnStartService != nil {
			go cb.OnStartService()
		}
	case linuxMenuIDStopService:
		if cb.OnStopService != nil {
			go cb.OnStopService()
		}
	case linuxMenuIDRestartHost:
		if cb.OnRestartHost != nil {
			go cb.OnRestartHost()
		}
	case linuxMenuIDDesktopAutostart:
		if cb.OnToggleDesktopAutostart != nil {
			go cb.OnToggleDesktopAutostart(!st.DesktopAutostart)
		}
	case linuxMenuIDServiceAutostart:
		if cb.OnToggleServiceAutostart != nil {
			go cb.OnToggleServiceAutostart(!st.ServiceAutostart)
		}
	case linuxMenuIDOpenLogs:
		if cb.OnOpenLogFolder != nil {
			go cb.OnOpenLogFolder()
		}
	case linuxMenuIDQuit:
		if cb.OnQuit != nil {
			go cb.OnQuit()
		}
	case linuxMenuIDQuitAll:
		if cb.OnQuitAll != nil {
			go cb.OnQuitAll()
		} else if cb.OnQuit != nil {
			go cb.OnQuit()
		}
	}
	return nil
}

func (m *dbusMenuObject) EventGroup(events []dbusMenuEvent) ([]int32, *dbus.Error) {
	for _, ev := range events {
		_ = m.Event(ev.ID, ev.EventID, ev.Data, ev.Timestamp)
	}
	return []int32{}, nil
}

func (m *dbusMenuObject) AboutToShow(_ int32) (bool, *dbus.Error) {
	return false, nil
}

func (m *dbusMenuObject) AboutToShowGroup(_ []int32) ([]int32, []int32, *dbus.Error) {
	return []int32{}, []int32{}, nil
}
