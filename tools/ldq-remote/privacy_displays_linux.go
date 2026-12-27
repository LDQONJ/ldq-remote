//go:build linux

package main

import (
	"context"
	"math"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

func isVirtualLinuxMonitor(connector, vendor, product string) bool {
	if strings.EqualFold(strings.TrimSpace(vendor), "MetaVendor") {
		return true
	}
	if strings.Contains(strings.ToLower(product), "virtual") {
		return true
	}
	connLower := strings.ToLower(strings.TrimSpace(connector))
	return strings.HasPrefix(connLower, "meta-") || strings.HasPrefix(connLower, "virtual")
}

func isBuiltinLinuxConnector(connector string) bool {
	c := strings.ToLower(strings.TrimSpace(connector))
	return strings.HasPrefix(c, "edp") || strings.HasPrefix(c, "lvds") || strings.HasPrefix(c, "dsi")
}

func mutterTransformSwapsAxes(transform uint32) bool {
	return (transform & 1) == 1
}

func listPhysicalDisplaysViaMutter() ([]PrivacyPhysicalDisplay, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	conn, err := dbus.SessionBus()
	if err != nil {
		return nil, false
	}

	obj := conn.Object("org.gnome.Mutter.DisplayConfig", "/org/gnome/Mutter/DisplayConfig")
	call := obj.CallWithContext(ctx, "org.gnome.Mutter.DisplayConfig.GetCurrentState", 0)
	if call.Err != nil {
		return nil, false
	}
	return parseMutterCurrentStateBody(call.Body)
}

func parseMutterCurrentStateBody(body []interface{}) ([]PrivacyPhysicalDisplay, bool) {
	if len(body) < 3 {
		return nil, false
	}

	// Tuple 1: a((ssss)a(siiddada{sv})a{sv})
	type dbusMode struct {
		ID         string
		Width      int32
		Height     int32
		Refresh    float64
		PrefScale  float64
		SuppScales []float64
		Props      map[string]dbus.Variant
	}
	type dbusMonID struct {
		Connector string
		Vendor    string
		Product   string
		Serial    string
	}
	type dbusMonitor struct {
		ID    dbusMonID
		Modes []dbusMode
		Props map[string]dbus.Variant
	}
	type dbusLogicalMonitor struct {
		X         int32
		Y         int32
		Scale     float64
		Transform uint32
		Primary   bool
		Monitors  []dbusMonID
		Props     map[string]dbus.Variant
	}

	var (
		mons     []dbusMonitor
		logicals []dbusLogicalMonitor
	)
	if err := dbus.Store(body[1:2], &mons); err != nil {
		return nil, false
	}
	if err := dbus.Store(body[2:3], &logicals); err != nil {
		return nil, false
	}

	lmByConn := make(map[string]dbusLogicalMonitor, len(logicals))
	for _, lm := range logicals {
		for _, mid := range lm.Monitors {
			lmByConn[mid.Connector] = lm
		}
	}

	out := make([]PrivacyPhysicalDisplay, 0, len(mons))
	for _, m := range mons {
		connector := strings.TrimSpace(m.ID.Connector)
		vendor := strings.TrimSpace(m.ID.Vendor)
		product := strings.TrimSpace(m.ID.Product)
		if connector == "" || isVirtualLinuxMonitor(connector, vendor, product) {
			continue
		}
		if len(m.Modes) == 0 {
			continue
		}

		curMode := m.Modes[0]
		prefMode := m.Modes[0]
		foundCur := false
		for _, md := range m.Modes {
			if v, ok := md.Props["is-current"]; ok {
				if b, bok := v.Value().(bool); bok && b {
					curMode = md
					foundCur = true
				}
			}
			if v, ok := md.Props["is-preferred"]; ok {
				if b, bok := v.Value().(bool); bok && b {
					prefMode = md
				}
			}
		}
		if !foundCur {
			curMode = prefMode
		}

		w := int(curMode.Width)
		h := int(curMode.Height)
		posX, posY := 0, 0
		scale := curMode.PrefScale
		if scale <= 0.1 {
			scale = 1.0
		}
		isPrimary := false
		if lm, ok := lmByConn[connector]; ok {
			posX = int(lm.X)
			posY = int(lm.Y)
			if lm.Scale > 0.1 {
				scale = lm.Scale
			}
			isPrimary = lm.Primary
			if mutterTransformSwapsAxes(lm.Transform) {
				w, h = h, w
			}
		}
		if w <= 0 || h <= 0 {
			continue
		}

		isBuiltin := isBuiltinLinuxConnector(connector)
		if v, ok := m.Props["is-builtin"]; ok {
			if b, bok := v.Value().(bool); bok {
				isBuiltin = b
			}
		}

		dispName := ""
		if v, ok := m.Props["display-name"]; ok {
			if s, sok := v.Value().(string); sok {
				dispName = strings.TrimSpace(s)
			}
		}
		if dispName == "" {
			if product != "" {
				dispName = product
			} else if isBuiltin {
				dispName = "内置显示器"
			} else {
				dispName = connector
			}
		}
		if !strings.Contains(dispName, connector) {
			dispName = dispName + " (" + connector + ")"
		}

		out = append(out, PrivacyPhysicalDisplay{
			ID:           connector,
			Name:         dispName,
			Width:        w,
			Height:       h,
			PosX:         posX,
			PosY:         posY,
			ScalePercent: int(math.Round(scale * 100.0)),
			IsPrimary:    isPrimary,
			IsBuiltin:    isBuiltin,
		})
	}
	return out, true
}

var xrandrConnectedRe = regexp.MustCompile(`^(\S+)\s+connected\s+(primary\s+)?(\d+)x(\d+)\+(-?\d+)\+(-?\d+)`)

func parseXrandrDisplays(output string) []PrivacyPhysicalDisplay {
	lines := strings.Split(output, "\n")
	out := make([]PrivacyPhysicalDisplay, 0, 4)
	for _, raw := range lines {
		m := xrandrConnectedRe.FindStringSubmatch(strings.TrimSpace(raw))
		if len(m) != 7 {
			continue
		}
		conn := m[1]
		if isVirtualLinuxMonitor(conn, "", "") {
			continue
		}
		w, _ := strconv.Atoi(m[3])
		h, _ := strconv.Atoi(m[4])
		x, _ := strconv.Atoi(m[5])
		y, _ := strconv.Atoi(m[6])
		if w <= 0 || h <= 0 {
			continue
		}
		isPrimary := strings.TrimSpace(m[2]) == "primary"
		isBuiltin := isBuiltinLinuxConnector(conn)
		name := conn
		if isBuiltin {
			name = "内置显示器 (" + conn + ")"
		}
		out = append(out, PrivacyPhysicalDisplay{
			ID:           conn,
			Name:         name,
			Width:        w,
			Height:       h,
			PosX:         x,
			PosY:         y,
			ScalePercent: 100,
			IsPrimary:    isPrimary,
			IsBuiltin:    isBuiltin,
		})
	}
	return out
}

func listPhysicalDisplaysViaXrandr() []PrivacyPhysicalDisplay {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "xrandr", "--current").Output()
	if err != nil {
		return nil
	}
	return parseXrandrDisplays(string(out))
}

func platformListPhysicalDisplays() []PrivacyPhysicalDisplay {
	if list, ok := listPhysicalDisplaysViaMutter(); ok && len(list) > 0 {
		return list
	}
	if list := listPhysicalDisplaysViaXrandr(); len(list) > 0 {
		return list
	}
	return []PrivacyPhysicalDisplay{}
}

func platformNotifyPrivacySettingsChanged() {
	// Linux streamer and ldq-privacy-curtain poll privacy_active.conf mtime/size every 500ms.
}
