//go:build windows

package main

import (
	stdruntime "runtime"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	cfDIB   = 8
	cfHDrop = 15
	cfDIBV5 = 17
)

var (
	cfUser32DLL                  = windows.NewLazySystemDLL("user32.dll")
	cfKernel32DLL                = windows.NewLazySystemDLL("kernel32.dll")
	cfShell32DLL                 = windows.NewLazySystemDLL("shell32.dll")
	procCFOpenClipboard          = cfUser32DLL.NewProc("OpenClipboard")
	procCFCloseClipboard         = cfUser32DLL.NewProc("CloseClipboard")
	procCFIsFormatAvailable      = cfUser32DLL.NewProc("IsClipboardFormatAvailable")
	procCFGetClipboardData       = cfUser32DLL.NewProc("GetClipboardData")
	procCFRegisterFormatW        = cfUser32DLL.NewProc("RegisterClipboardFormatW")
	procCFGlobalLock             = cfKernel32DLL.NewProc("GlobalLock")
	procCFGlobalUnlock           = cfKernel32DLL.NewProc("GlobalUnlock")
	procCFGlobalSize             = cfKernel32DLL.NewProc("GlobalSize")
	procCFDragQueryFileW         = cfShell32DLL.NewProc("DragQueryFileW")
)

func cfFormatAvailable(format uint32) bool {
	r, _, _ := procCFIsFormatAvailable.Call(uintptr(format))
	return r != 0
}

func cfReadGlobalBytes(format uint32) ([]byte, bool) {
	hMem, _, _ := procCFGetClipboardData.Call(uintptr(format))
	if hMem == 0 {
		return nil, false
	}
	size, _, _ := procCFGlobalSize.Call(hMem)
	if size == 0 || size > clipboardMaxImageBytes {
		return nil, false
	}
	ptr, _, _ := procCFGlobalLock.Call(hMem)
	if ptr == 0 {
		return nil, false
	}
	defer procCFGlobalUnlock.Call(hMem)
	out := make([]byte, int(size))
	copy(out, unsafe.Slice((*byte)(unsafe.Pointer(ptr)), int(size)))
	return out, true
}

func cfReadDropFiles() []string {
	hDrop, _, _ := procCFGetClipboardData.Call(uintptr(cfHDrop))
	if hDrop == 0 {
		return nil
	}
	count, _, _ := procCFDragQueryFileW.Call(hDrop, 0xFFFFFFFF, 0, 0)
	if count == 0 || count > 4096 {
		return nil
	}
	paths := make([]string, 0, int(count))
	for i := uintptr(0); i < count; i++ {
		need, _, _ := procCFDragQueryFileW.Call(hDrop, i, 0, 0)
		if need == 0 || need > 32768 {
			continue
		}
		buf := make([]uint16, int(need)+1)
		n, _, _ := procCFDragQueryFileW.Call(hDrop, i, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		if n == 0 {
			continue
		}
		paths = append(paths, windows.UTF16ToString(buf[:int(n)]))
	}
	return paths
}

func platformReadClipboardFilesOrImage() (ClipboardPasteResult, error) {
	stdruntime.LockOSThread()
	defer stdruntime.UnlockOSThread()

	pngName, _ := windows.UTF16PtrFromString("PNG")
	pngFmt, _, _ := procCFRegisterFormatW.Call(uintptr(unsafe.Pointer(pngName)))

	opened := false
	for i := 0; i < 4; i++ {
		r, _, _ := procCFOpenClipboard.Call(0)
		if r != 0 {
			opened = true
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !opened {
		return ClipboardPasteResult{}, nil
	}

	var dropPaths []string
	var pngBytes []byte
	var dibBytes []byte

	if cfFormatAvailable(cfHDrop) {
		dropPaths = cfReadDropFiles()
	}
	if len(dropPaths) == 0 && pngFmt != 0 && cfFormatAvailable(uint32(pngFmt)) {
		if raw, ok := cfReadGlobalBytes(uint32(pngFmt)); ok && isValidPNGBytes(raw) {
			pngBytes = raw
		}
	}
	if len(dropPaths) == 0 && len(pngBytes) == 0 {
		if cfFormatAvailable(cfDIBV5) {
			if raw, ok := cfReadGlobalBytes(cfDIBV5); ok {
				dibBytes = raw
			}
		} else if cfFormatAvailable(cfDIB) {
			if raw, ok := cfReadGlobalBytes(cfDIB); ok {
				dibBytes = raw
			}
		}
	}
	procCFCloseClipboard.Call()

	if existing := normalizeExistingClipboardPaths(dropPaths); len(existing) > 0 {
		return ClipboardPasteResult{
			Kind:  "files",
			Paths: existing,
		}, nil
	}

	if len(pngBytes) > 0 {
		saved, err := saveClipboardImagePNG(pngBytes)
		if err != nil {
			return ClipboardPasteResult{}, err
		}
		return ClipboardPasteResult{
			Kind:  "image",
			Paths: []string{saved},
		}, nil
	}

	if len(dibBytes) > 0 {
		converted, err := decodeDIBToPNG(dibBytes)
		if err != nil {
			return ClipboardPasteResult{}, err
		}
		saved, err := saveClipboardImagePNG(converted)
		if err != nil {
			return ClipboardPasteResult{}, err
		}
		return ClipboardPasteResult{
			Kind:  "image",
			Paths: []string{saved},
		}, nil
	}

	return ClipboardPasteResult{}, nil
}
