//go:build darwin && cgo

package main

/*
#cgo darwin LDFLAGS: -framework AppKit -framework CoreGraphics -framework Foundation
#include <stdlib.h>
#include "privacy_displays_darwin.h"
*/
import "C"

import (
	"encoding/json"
	"log"
	"unsafe"
)

func platformListPhysicalDisplays() []PrivacyPhysicalDisplay {
	raw := C.ldqDarwinListPhysicalDisplaysJSON()
	if raw == nil {
		return []PrivacyPhysicalDisplay{}
	}
	defer C.free(unsafe.Pointer(raw))
	rawStr := C.GoString(raw)
	var out []PrivacyPhysicalDisplay
	if err := json.Unmarshal([]byte(rawStr), &out); err != nil {
		log.Printf("[privacy] parse macOS displays JSON failed: %v (raw=%s)", err, rawStr)
		return []PrivacyPhysicalDisplay{}
	}
	return out
}

func platformNotifyPrivacySettingsChanged() {
	// macOS PrivacyCurtainController watches privacy_settings.json mtime while active.
}
