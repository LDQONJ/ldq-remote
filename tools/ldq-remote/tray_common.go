package main

// TrayCallbacks wires tray/menu bar actions back to App without coupling UI toolkits.
type TrayCallbacks struct {
	OnOpen                   func()
	OnHide                   func()
	OnCloseToTray            func()
	OnStartService           func()
	OnStopService            func()
	OnRestartHost            func()
	OnRestoreDisp            func()
	OnToggleDesktopAutostart func(wantEnable bool)
	OnToggleServiceAutostart func(wantEnable bool)
	OnOpenLogFolder          func()
	OnOpenDevicesTab         func()
	OnFocusViewer            func()
	OnQuit                   func()
	OnQuitAll                func()
}

// TrayState describes full host, window, and autostart status reflected in system trays/menus.
type TrayState struct {
	Online           bool
	ServiceInstalled bool
	ServiceRunning   bool
	HostRunning      bool
	RemoteControlled bool
	ActiveViewer     bool
	WindowVisible    bool
	DesktopAutostart bool
	ServiceAutostart bool
	StatusLabel      string
	Tooltip          string
}
