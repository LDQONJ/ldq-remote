//go:build darwin && cgo

package main

/*
#cgo darwin LDFLAGS: -framework Cocoa
#include "ui_font_darwin.h"
*/
import "C"

import "unsafe"

func listInstalledSystemFonts() []SystemFontOption {
	var itemsPtr *C.LdqDarwinFontItem
	var count C.int
	if C.ldqListMacSystemFonts(&itemsPtr, &count) == 0 || itemsPtr == nil || count <= 0 {
		return nil
	}
	defer C.ldqFreeMacSystemFonts(itemsPtr, count)

	slice := unsafe.Slice(itemsPtr, int(count))
	out := make([]SystemFontOption, 0, len(slice))
	for _, it := range slice {
		fam := C.GoString(it.family)
		disp := C.GoString(it.displayName)
		out = append(out, SystemFontOption{
			Family:      fam,
			DisplayName: disp,
		})
	}
	return normalizeAndSortSystemFontOptions(out)
}
