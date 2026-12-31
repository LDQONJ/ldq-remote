//go:build darwin && cgo

package main

/*
#cgo darwin LDFLAGS: -framework Cocoa
#include "clipboard_files_darwin.h"
*/
import "C"

import "unsafe"

func platformReadClipboardFilesOrImage() (ClipboardPasteResult, error) {
	res := C.ldqDarwinReadClipboardFilesOrImage()
	defer C.ldqDarwinFreeClipboardResult(&res)

	switch res.kind {
	case 1:
		if res.path_count <= 0 || res.paths == nil {
			return ClipboardPasteResult{}, nil
		}
		slice := unsafe.Slice(res.paths, int(res.path_count))
		paths := make([]string, 0, len(slice))
		for _, cp := range slice {
			if cp != nil {
				paths = append(paths, C.GoString(cp))
			}
		}
		existing := normalizeExistingClipboardPaths(paths)
		if len(existing) == 0 {
			return ClipboardPasteResult{}, nil
		}
		return ClipboardPasteResult{
			Kind:  "files",
			Paths: existing,
		}, nil
	case 2:
		if res.png_data == nil || res.png_len == 0 {
			return ClipboardPasteResult{}, nil
		}
		raw := C.GoBytes(unsafe.Pointer(res.png_data), C.int(res.png_len))
		saved, err := saveClipboardImagePNG(raw)
		if err != nil {
			return ClipboardPasteResult{}, err
		}
		return ClipboardPasteResult{
			Kind:  "image",
			Paths: []string{saved},
		}, nil
	default:
		return ClipboardPasteResult{}, nil
	}
}
