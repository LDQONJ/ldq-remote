//go:build darwin && cgo

package main

/*
#cgo darwin LDFLAGS: -framework Cocoa
#include <stdlib.h>
#include "drag_guard_darwin.h"
*/
import "C"

import "unsafe"

// platformInstallWebViewDragGuard guards WailsWebView performDragOperation against
// non-file NSURL items (such as dragged data: image thumbnails) whose
// fileSystemRepresentation is NULL and would otherwise crash Wails' Objective-C bridge.
func platformInstallWebViewDragGuard() {
	C.ldqDarwinInstallWebViewDragGuard()
}

func testPasteboardHasNonFileURL(rawURL string) bool {
	var cStr *C.char
	if rawURL != "" {
		cStr = C.CString(rawURL)
		defer C.free(unsafe.Pointer(cStr))
	}
	return bool(C.ldqDarwinPasteboardHasNonFileURLForTest(cStr))
}
