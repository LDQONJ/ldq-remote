//go:build windows

package main

import (
	"bytes"
	"encoding/base64"
	"errors"
	"image"
	"image/png"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	shgfiIcon              = 0x000000100
	shgfiLargeIcon         = 0x000000000
	shgfiUseFileAttributes = 0x000000010

	shgsiIcon      = 0x000000100
	shgsiLargeIcon = 0x000000000
	siidDriveFixed = 8

	coinitApartmentThreaded = 0x2
	biRGB                   = 0
	dibRGBColors            = 0
	iconCacheTTL            = 5 * time.Minute
)

var (
	modOle32Icon   = windows.NewLazySystemDLL("ole32.dll")
	modShell32Icon = shell32DLL
	modUser32Icon  = user32IconDLL
	modGdi32Icon   = windows.NewLazySystemDLL("gdi32.dll")

	procCoInitializeEx    = modOle32Icon.NewProc("CoInitializeEx")
	procCoUninitialize    = modOle32Icon.NewProc("CoUninitialize")
	procSHGetFileInfoW    = modShell32Icon.NewProc("SHGetFileInfoW")
	procSHGetStockIcon    = modShell32Icon.NewProc("SHGetStockIconInfo")
	procGetIconInfo       = modUser32Icon.NewProc("GetIconInfo")
	procGetDC             = modUser32Icon.NewProc("GetDC")
	procReleaseDC         = modUser32Icon.NewProc("ReleaseDC")
	procGetObjectW        = modGdi32Icon.NewProc("GetObjectW")
	procGetDIBits         = modGdi32Icon.NewProc("GetDIBits")
	procDeleteObjectIcon  = modGdi32Icon.NewProc("DeleteObject")
)

type shFileInfoW struct {
	HIcon         uintptr
	IIcon         int32
	DwAttributes  uint32
	SzDisplayName [260]uint16
	SzTypeName    [80]uint16
}

type shStockIconInfo struct {
	CbSize         uint32
	HIcon          uintptr
	ISysImageIndex int32
	IIcon          int32
	SzPath         [260]uint16
}

type winIconInfo struct {
	FIcon    int32
	XHotspot uint32
	YHotspot uint32
	HbmMask  uintptr
	HbmColor uintptr
}

type winBitmap struct {
	BmType       int32
	BmWidth      int32
	BmHeight     int32
	BmWidthBytes int32
	BmPlanes     uint16
	BmBitsPixel  uint16
	BmBits       uintptr
}

type winBitmapInfoHeader struct {
	BiSize          uint32
	BiWidth         int32
	BiHeight        int32
	BiPlanes        uint16
	BiBitCount      uint16
	BiCompression   uint32
	BiSizeImage     uint32
	BiXPelsPerMeter int32
	BiYPelsPerMeter int32
	BiClrUsed       uint32
	BiClrImportant  uint32
}

type FileIconRequest struct {
	Key     string `json:"key"`
	Path    string `json:"path"`
	IsDir   bool   `json:"isDir"`
	IsDrive bool   `json:"isDrive"`
	IsLocal bool   `json:"isLocal"`
}

type cachedIconEntry struct {
	dataURL   string
	fetchedAt time.Time
}

type iconJob struct {
	fn   func() (string, error)
	done chan iconJobResult
}

type iconJobResult struct {
	dataURL string
	err     error
}

type winShellIconCache struct {
	mu      sync.RWMutex
	entries map[string]cachedIconEntry

	workerOnce sync.Once
	jobs       chan iconJob
	quit       chan struct{}
	closeOnce  sync.Once
}

func newWinShellIconCache() *winShellIconCache {
	return &winShellIconCache{
		entries: make(map[string]cachedIconEntry),
	}
}

func (c *winShellIconCache) ensureWorker() {
	c.workerOnce.Do(func() {
		c.jobs = make(chan iconJob, 128)
		c.quit = make(chan struct{})
		go func() {
			// SHGetFileInfoW relies on COM apartment threading for modern/UWP associations and custom overlays.
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			hr, _, _ := procCoInitializeEx.Call(0, coinitApartmentThreaded)
			if hr == 0 || hr == 1 {
				defer procCoUninitialize.Call()
			}
			for {
				select {
				case <-c.quit:
					return
				case job := <-c.jobs:
					url, err := job.fn()
					job.done <- iconJobResult{dataURL: url, err: err}
				}
			}
		}()
	})
}

func (c *winShellIconCache) Close() {
	if c == nil {
		return
	}
	c.closeOnce.Do(func() {
		if c.quit != nil {
			close(c.quit)
		}
	})
}

func (c *winShellIconCache) Clear() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.entries = make(map[string]cachedIconEntry)
	c.mu.Unlock()
}

func (c *winShellIconCache) runOnSTA(fn func() (string, error)) (string, error) {
	c.ensureWorker()
	done := make(chan iconJobResult, 1)
	select {
	case <-c.quit:
		return "", errors.New("icon worker stopped")
	case c.jobs <- iconJob{fn: fn, done: done}:
	}
	select {
	case <-c.quit:
		return "", errors.New("icon worker stopped")
	case res := <-done:
		return res.dataURL, res.err
	}
}

func (c *winShellIconCache) GetBatch(items []FileIconRequest) map[string]string {
	out := make(map[string]string, len(items))
	if c == nil || len(items) == 0 {
		return out
	}
	now := time.Now()
	seenKeys := make(map[string]struct{}, len(items))
	for _, item := range items {
		key := strings.TrimSpace(item.Key)
		if key == "" {
			continue
		}
		if _, dup := seenKeys[key]; dup {
			continue
		}
		seenKeys[key] = struct{}{}

		cacheKey := resolveIconCacheKey(item)
		c.mu.RLock()
		cached, ok := c.entries[cacheKey]
		c.mu.RUnlock()
		if ok && now.Sub(cached.fetchedAt) < iconCacheTTL {
			if cached.dataURL != "" {
				out[key] = cached.dataURL
			}
			continue
		}

		dataURL, err := c.runOnSTA(func() (string, error) {
			return extractShellIconDataURL(item)
		})
		if err == nil && dataURL != "" {
			c.mu.Lock()
			c.entries[cacheKey] = cachedIconEntry{
				dataURL:   dataURL,
				fetchedAt: time.Now(),
			}
			c.mu.Unlock()
			out[key] = dataURL
		}
	}
	return out
}

func hasPerFileWindowsIconExt(ext string) bool {
	switch strings.ToLower(ext) {
	case ".exe", ".lnk", ".ico", ".url", ".msi", ".scr", ".cur", ".ani", ".appref-ms":
		return true
	default:
		return false
	}
}

func resolveIconCacheKey(req FileIconRequest) string {
	switch {
	case req.IsDrive && req.IsLocal:
		return "drive:local:" + strings.ToLower(filepath.Clean(req.Path))
	case req.IsDrive && !req.IsLocal:
		return "drive:remote"
	case req.IsDir && req.IsLocal:
		clean := filepath.Clean(req.Path)
		if hasCustomWindowsFolderAttrs(clean) {
			return "dir:local:" + strings.ToLower(clean)
		}
		return "dir:generic"
	case req.IsDir && !req.IsLocal:
		return "dir:generic"
	default:
		ext := strings.ToLower(filepath.Ext(req.Path))
		if req.IsLocal && hasPerFileWindowsIconExt(ext) {
			return "path:local:" + strings.ToLower(filepath.Clean(req.Path))
		}
		return "ext:" + ext
	}
}

func hasCustomWindowsFolderAttrs(cleanPath string) bool {
	if cleanPath == "" {
		return false
	}
	ptr, err := syscall.UTF16PtrFromString(cleanPath)
	if err != nil {
		return false
	}
	attrs, gErr := windows.GetFileAttributes(ptr)
	if gErr != nil || attrs == windows.INVALID_FILE_ATTRIBUTES {
		return false
	}
	return (attrs & (windows.FILE_ATTRIBUTE_READONLY | windows.FILE_ATTRIBUTE_SYSTEM)) != 0
}

func extractShellIconDataURL(req FileIconRequest) (string, error) {
	var hIcon uintptr
	var err error
	switch {
	case req.IsDrive && !req.IsLocal:
		hIcon, err = extractStockIcon(siidDriveFixed)
		if err != nil || hIcon == 0 {
			hIcon, err = shGetFileInfoIcon(`C:\`, 0, shgfiIcon|shgfiLargeIcon)
		}
	case req.IsDrive && req.IsLocal:
		clean := filepath.Clean(req.Path)
		hIcon, err = shGetFileInfoIcon(clean, 0, shgfiIcon|shgfiLargeIcon)
		if err != nil || hIcon == 0 {
			hIcon, err = shGetFileInfoIcon(`C:\`, 0, shgfiIcon|shgfiLargeIcon)
		}
	case req.IsDir && req.IsLocal:
		clean := filepath.Clean(req.Path)
		if hasCustomWindowsFolderAttrs(clean) {
			hIcon, err = shGetFileInfoIcon(clean, 0, shgfiIcon|shgfiLargeIcon)
		}
		if hIcon == 0 {
			hIcon, err = shGetFileInfoIcon("folder", windows.FILE_ATTRIBUTE_DIRECTORY, shgfiIcon|shgfiLargeIcon|shgfiUseFileAttributes)
		}
	case req.IsDir && !req.IsLocal:
		hIcon, err = shGetFileInfoIcon("folder", windows.FILE_ATTRIBUTE_DIRECTORY, shgfiIcon|shgfiLargeIcon|shgfiUseFileAttributes)
	default:
		ext := strings.ToLower(filepath.Ext(req.Path))
		if req.IsLocal && hasPerFileWindowsIconExt(ext) {
			hIcon, err = shGetFileInfoIcon(filepath.Clean(req.Path), 0, shgfiIcon|shgfiLargeIcon)
		}
		if hIcon == 0 {
			dummyName := "file"
			if ext != "" {
				dummyName = "file" + ext
			}
			hIcon, err = shGetFileInfoIcon(dummyName, windows.FILE_ATTRIBUTE_NORMAL, shgfiIcon|shgfiLargeIcon|shgfiUseFileAttributes)
		}
	}
	if err != nil || hIcon == 0 {
		if err != nil {
			return "", err
		}
		return "", errors.New("SHGetFileInfoW returned zero icon")
	}
	defer procDestroyIcon.Call(hIcon)
	return hiconToPNGDataURL(hIcon)
}

func shGetFileInfoIcon(path string, fileAttrs uint32, flags uint32) (uintptr, error) {
	pUTF16, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	var info shFileInfoW
	r1, _, callErr := procSHGetFileInfoW.Call(
		uintptr(unsafe.Pointer(pUTF16)),
		uintptr(fileAttrs),
		uintptr(unsafe.Pointer(&info)),
		unsafe.Sizeof(info),
		uintptr(flags),
	)
	if r1 == 0 || info.HIcon == 0 {
		if callErr != nil && callErr != syscall.Errno(0) {
			return 0, callErr
		}
		return 0, errors.New("SHGetFileInfoW failed")
	}
	return info.HIcon, nil
}

func extractStockIcon(siid uint32) (uintptr, error) {
	var si shStockIconInfo
	si.CbSize = uint32(unsafe.Sizeof(si))
	r1, _, callErr := procSHGetStockIcon.Call(
		uintptr(siid),
		uintptr(shgsiIcon|shgsiLargeIcon),
		uintptr(unsafe.Pointer(&si)),
	)
	if r1 != 0 || si.HIcon == 0 {
		if callErr != nil && callErr != syscall.Errno(0) {
			return 0, callErr
		}
		return 0, errors.New("SHGetStockIconInfo failed")
	}
	return si.HIcon, nil
}

func hiconToPNGDataURL(hIcon uintptr) (string, error) {
	if hIcon == 0 {
		return "", errors.New("empty HICON")
	}
	var ii winIconInfo
	r1, _, callErr := procGetIconInfo.Call(hIcon, uintptr(unsafe.Pointer(&ii)))
	if r1 == 0 {
		return "", callErr
	}
	if ii.HbmMask != 0 {
		defer procDeleteObjectIcon.Call(ii.HbmMask)
	}
	if ii.HbmColor != 0 {
		defer procDeleteObjectIcon.Call(ii.HbmColor)
	}

	hdc, _, _ := procGetDC.Call(0)
	if hdc == 0 {
		return "", errors.New("GetDC failed")
	}
	defer procReleaseDC.Call(0, hdc)

	if ii.HbmColor == 0 {
		if ii.HbmMask == 0 {
			return "", errors.New("icon missing both color and mask bitmaps")
		}
		return decodeMonochromeIconToPNGDataURL(hdc, ii.HbmMask)
	}

	var bm winBitmap
	rObj, _, objErr := procGetObjectW.Call(ii.HbmColor, unsafe.Sizeof(bm), uintptr(unsafe.Pointer(&bm)))
	if rObj == 0 || bm.BmWidth <= 0 || bm.BmHeight <= 0 {
		return "", objErr
	}
	w, h := int(bm.BmWidth), int(bm.BmHeight)
	colorBuf, ok := readBitmapBGRA(hdc, ii.HbmColor, w, h)
	if !ok {
		return "", errors.New("GetDIBits color failed")
	}

	hasAlpha := false
	for i := 3; i < len(colorBuf); i += 4 {
		if colorBuf[i] != 0 {
			hasAlpha = true
			break
		}
	}

	var maskBuf []byte
	if !hasAlpha && ii.HbmMask != 0 {
		maskBuf, _ = readBitmapBGRA(hdc, ii.HbmMask, w, h)
	}

	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < w*h; i++ {
		off := i * 4
		b := colorBuf[off]
		g := colorBuf[off+1]
		r := colorBuf[off+2]
		a := colorBuf[off+3]
		if !hasAlpha {
			if len(maskBuf) >= off+4 && maskBuf[off] != 0 {
				img.Pix[off] = 0
				img.Pix[off+1] = 0
				img.Pix[off+2] = 0
				img.Pix[off+3] = 0
				continue
			}
			a = 255
		}
		img.Pix[off] = r
		img.Pix[off+1] = g
		img.Pix[off+2] = b
		img.Pix[off+3] = a
	}

	return encodeNRGBAToPNGDataURL(img)
}

func decodeMonochromeIconToPNGDataURL(hdc, hbmMask uintptr) (string, error) {
	var bm winBitmap
	rObj, _, objErr := procGetObjectW.Call(hbmMask, unsafe.Sizeof(bm), uintptr(unsafe.Pointer(&bm)))
	if rObj == 0 || bm.BmWidth <= 0 || bm.BmHeight <= 1 {
		return "", objErr
	}
	w := int(bm.BmWidth)
	fullH := int(bm.BmHeight)
	h := fullH / 2
	if h <= 0 {
		h = fullH
	}
	buf, ok := readBitmapBGRA(hdc, hbmMask, w, fullH)
	if !ok {
		return "", errors.New("GetDIBits mono mask failed")
	}

	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	xorStart := h * w * 4
	for i := 0; i < w*h; i++ {
		off := i * 4
		andBit := buf[off] != 0
		xorBit := false
		if xorStart+off < len(buf) {
			xorBit = buf[xorStart+off] != 0
		}
		switch {
		case andBit && !xorBit:
			// Transparent
		case !andBit && !xorBit:
			img.Pix[off] = 0
			img.Pix[off+1] = 0
			img.Pix[off+2] = 0
			img.Pix[off+3] = 255
		case !andBit && xorBit:
			img.Pix[off] = 255
			img.Pix[off+1] = 255
			img.Pix[off+2] = 255
			img.Pix[off+3] = 255
		default:
			img.Pix[off] = 210
			img.Pix[off+1] = 210
			img.Pix[off+2] = 210
			img.Pix[off+3] = 255
		}
	}
	return encodeNRGBAToPNGDataURL(img)
}

func readBitmapBGRA(hdc, hBitmap uintptr, width, height int) ([]byte, bool) {
	if hdc == 0 || hBitmap == 0 || width <= 0 || height <= 0 {
		return nil, false
	}
	var bih winBitmapInfoHeader
	bih.BiSize = uint32(unsafe.Sizeof(bih))
	bih.BiWidth = int32(width)
	bih.BiHeight = -int32(height) // top-down DIB
	bih.BiPlanes = 1
	bih.BiBitCount = 32
	bih.BiCompression = biRGB

	buf := make([]byte, width*height*4)
	r1, _, _ := procGetDIBits.Call(
		hdc,
		hBitmap,
		0,
		uintptr(height),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&bih)),
		dibRGBColors,
	)
	return buf, r1 != 0
}

func encodeNRGBAToPNGDataURL(img *image.NRGBA) (string, error) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return "", err
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes()), nil
}

func (a *App) ensureIconCache() *winShellIconCache {
	if a == nil {
		return nil
	}
	a.fileHelperMu.Lock()
	defer a.fileHelperMu.Unlock()
	if a.iconExtractor == nil {
		a.iconExtractor = newWinShellIconCache()
	}
	return a.iconExtractor
}

func (a *App) GetFileIcons(items []FileIconRequest) map[string]string {
	cache := a.ensureIconCache()
	if cache == nil {
		return map[string]string{}
	}
	return cache.GetBatch(items)
}

func (a *App) ClearFileIconCache() {
	if a == nil {
		return
	}
	a.fileHelperMu.Lock()
	extractor := a.iconExtractor
	a.fileHelperMu.Unlock()
	if extractor != nil {
		extractor.Clear()
	}
}
