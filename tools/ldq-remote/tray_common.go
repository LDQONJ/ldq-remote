package main

import (
	"path/filepath"
	"strings"
)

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
	OnOpenFiles              func(paths []string)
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

func normalizeDockOpenPaths(paths []string) []string {
	if len(paths) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(paths))
	out := make([]string, 0, len(paths))
	for _, raw := range paths {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		p := filepath.Clean(raw)
		if _, ok := seen[p]; ok {
			continue
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	return out
}

func parseDockOpenFilePayload(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	return normalizeDockOpenPaths(strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n"))
}
