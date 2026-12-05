//go:build darwin && cgo

package main

/*
#cgo darwin LDFLAGS: -framework Cocoa -framework UniformTypeIdentifiers
#include <stdlib.h>
#include "file_icons_darwin.h"
*/
import "C"

import (
	"encoding/base64"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unsafe"
)

const (
	macIconSizePx  = 32
	macIconTTL     = 5 * time.Minute
	macIconDataURL = "data:image/png;base64,"
)

type FileIconRequest struct {
	Key     string `json:"key"`
	Path    string `json:"path"`
	IsDir   bool   `json:"isDir"`
	IsDrive bool   `json:"isDrive"`
	IsLocal bool   `json:"isLocal"`
}

type cachedMacIconEntry struct {
	dataURL   string
	fetchedAt time.Time
}

type winShellIconCache struct {
	mu        sync.RWMutex
	extractMu sync.Mutex
	entries   map[string]cachedMacIconEntry
}

func newWinShellIconCache() *winShellIconCache {
	return &winShellIconCache{
		entries: make(map[string]cachedMacIconEntry),
	}
}

func (c *winShellIconCache) Clear() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.entries = make(map[string]cachedMacIconEntry)
	c.mu.Unlock()
}

func (c *winShellIconCache) Close() {}

func hasPerFileMacIconExt(ext string) bool {
	switch strings.ToLower(ext) {
	case ".app", ".pkg", ".dmg", ".icns", ".bundle", ".framework":
		return true
	default:
		return false
	}
}

func isMacSpecialDirIconPath(cleanPath string) bool {
	ext := strings.ToLower(filepath.Ext(cleanPath))
	if hasPerFileMacIconExt(ext) {
		return true
	}
	base := strings.ToLower(filepath.Base(cleanPath))
	switch base {
	case "applications", "desktop", "documents", "downloads", "movies", "music", "pictures", "public", "library":
		return true
	default:
		return false
	}
}

func resolveMacIconCacheKey(req FileIconRequest) string {
	switch {
	case req.IsDrive && req.IsLocal:
		return "drive:local:" + filepath.Clean(req.Path)
	case req.IsDrive && !req.IsLocal:
		return "drive:remote"
	case req.IsDir && req.IsLocal:
		clean := filepath.Clean(req.Path)
		if isMacSpecialDirIconPath(clean) {
			return "dir:local:" + clean
		}
		return "dir:generic"
	case req.IsDir && !req.IsLocal:
		return "dir:generic"
	default:
		ext := strings.ToLower(filepath.Ext(req.Path))
		if req.IsLocal && hasPerFileMacIconExt(ext) {
			return "path:local:" + filepath.Clean(req.Path)
		}
		return "ext:" + ext
	}
}

func (c *winShellIconCache) extractDataURL(req FileIconRequest) string {
	cleanPath := strings.TrimSpace(req.Path)
	ext := strings.ToLower(filepath.Ext(cleanPath))
	if ext == "" && strings.HasPrefix(strings.TrimSpace(req.Key), "ext:") {
		ext = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(req.Key), "ext:"))
	}

	cPath := C.CString(cleanPath)
	defer C.free(unsafe.Pointer(cPath))
	cExt := C.CString(ext)
	defer C.free(unsafe.Pointer(cExt))

	var isDirInt, isDriveInt, isLocalInt C.int
	if req.IsDir {
		isDirInt = 1
	}
	if req.IsDrive {
		isDriveInt = 1
	}
	if req.IsLocal {
		isLocalInt = 1
	}

	var outBuf *C.uint8_t
	var outLen C.int

	c.extractMu.Lock()
	ok := C.ldqExtractMacFileIconPNG(cPath, cExt, isDirInt, isDriveInt, isLocalInt, macIconSizePx, &outBuf, &outLen)
	c.extractMu.Unlock()

	if ok == 0 || outBuf == nil || outLen <= 0 {
		if outBuf != nil {
			C.free(unsafe.Pointer(outBuf))
		}
		return ""
	}
	defer C.free(unsafe.Pointer(outBuf))

	raw := C.GoBytes(unsafe.Pointer(outBuf), outLen)
	return macIconDataURL + base64.StdEncoding.EncodeToString(raw)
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

		cacheKey := resolveMacIconCacheKey(item)
		c.mu.RLock()
		cached, ok := c.entries[cacheKey]
		c.mu.RUnlock()
		if ok && now.Sub(cached.fetchedAt) < macIconTTL {
			if cached.dataURL != "" {
				out[key] = cached.dataURL
			}
			continue
		}

		dataURL := c.extractDataURL(item)
		if dataURL != "" {
			c.mu.Lock()
			c.entries[cacheKey] = cachedMacIconEntry{
				dataURL:   dataURL,
				fetchedAt: time.Now(),
			}
			c.mu.Unlock()
			out[key] = dataURL
		}
	}
	return out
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
