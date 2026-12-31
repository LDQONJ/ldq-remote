//go:build darwin && cgo

package main

/*
#cgo darwin LDFLAGS: -framework Cocoa
#include "tray_bridge_darwin.h"
*/
import "C"

func applyOwnMainWindowGeometry(_ string, saved windowGeometry, hasSaved bool, applyMaximize bool) bool {
	var cGeom C.LdqDarwinWindowGeom
	if hasSaved {
		cGeom = C.LdqDarwinWindowGeom{
			valid:     C.bool(true),
			width:     C.int(saved.Width),
			height:    C.int(saved.Height),
			maximized: C.bool(saved.Maximized),
			hasPos:    C.bool(saved.HasPos),
			x:         C.int(saved.X),
			y:         C.int(saved.Y),
		}
	}
	C.ldqDarwinRestoreWindowGeometry(cGeom, C.bool(hasSaved), C.bool(applyMaximize))
	return true
}

func captureOwnMainWindowGeometry(_ string) (windowGeometry, bool) {
	var cGeom C.LdqDarwinWindowGeom
	if !C.ldqDarwinGetWindowGeometry(&cGeom) || !cGeom.valid {
		return windowGeometry{}, false
	}
	return normalizeWindowGeometry(windowGeometry{
		Width:     int(cGeom.width),
		Height:    int(cGeom.height),
		Maximized: bool(cGeom.maximized),
		HasPos:    bool(cGeom.hasPos),
		X:         int(cGeom.x),
		Y:         int(cGeom.y),
	})
}
