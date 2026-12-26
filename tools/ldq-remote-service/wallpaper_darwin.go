//go:build darwin

package tunnel

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type wallpaperCandidateSource struct {
	path string
	size int64
	mod  int64
}

func readActiveWallpaperSnapshot(prevSource wallpaperCandidateSource, prevSnap WallpaperSnapshot) (WallpaperSnapshot, wallpaperCandidateSource, error) {
	homes := resolveMacUserHomeDirs()

	for _, home := range homes {
		indexPath := filepath.Join(home, "Library", "Application Support", "com.apple.wallpaper", "Store", "Index.plist")
		if indexXML, err := convertPlistFileToXML(indexPath); err == nil && len(indexXML) > 0 {
			cands, cErr := extractMacWallpaperIndexCandidates(indexXML, home, convertPlistBytesToXML)
			if cErr == nil {
				if snap, src, ok := tryMaterializeMacCandidates(cands, home, prevSource, prevSnap); ok {
					return snap, src, nil
				}
			}
		}

		legacyPath := filepath.Join(home, "Library", "Preferences", "com.apple.desktop.plist")
		if legacyXML, err := convertPlistFileToXML(legacyPath); err == nil && len(legacyXML) > 0 {
			paths := extractLegacyMacDesktopPaths(legacyXML, home)
			for _, p := range paths {
				if snap, src, ok := tryMaterializeMacImageFile(p, home, prevSource, prevSnap); ok {
					return snap, src, nil
				}
			}
		}
	}

	for _, fallback := range collectMacDefaultWallpaperFallbacks() {
		if snap, src, ok := tryMaterializeMacImageFile(fallback, "", prevSource, prevSnap); ok {
			return snap, src, nil
		}
	}

	return WallpaperSnapshot{}, wallpaperCandidateSource{}, errors.New("no readable macOS desktop wallpaper found")
}

func resolveMacUserHomeDirs() []string {
	var out []string
	seen := make(map[string]struct{})
	add := func(dir string) {
		clean := filepath.Clean(strings.TrimSpace(dir))
		if clean == "" || clean == "." {
			return
		}
		if _, ok := seen[clean]; ok {
			return
		}
		if st, err := os.Stat(clean); err != nil || !st.IsDir() {
			return
		}
		seen[clean] = struct{}{}
		out = append(out, clean)
	}

	if h, err := os.UserHomeDir(); err == nil {
		add(h)
	}
	if h := strings.TrimSpace(os.Getenv("HOME")); h != "" {
		add(h)
	}
	if entries, err := os.ReadDir("/Users"); err == nil {
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			name := e.Name()
			if name == "Shared" || strings.HasPrefix(name, ".") {
				continue
			}
			add(filepath.Join("/Users", name))
		}
	}
	return out
}

func convertPlistFileToXML(path string) ([]byte, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/plutil", "-convert", "xml1", "-o", "-", path)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	return stdout.Bytes(), nil
}

func convertPlistBytesToXML(raw []byte) ([]byte, error) {
	if len(raw) == 0 {
		return nil, errors.New("empty plist")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/plutil", "-convert", "xml1", "-o", "-", "-")
	cmd.Stdin = bytes.NewReader(raw)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	return stdout.Bytes(), nil
}

func tryMaterializeMacCandidates(
	cands []macWallpaperCandidate,
	homeDir string,
	prevSource wallpaperCandidateSource,
	prevSnap WallpaperSnapshot,
) (WallpaperSnapshot, wallpaperCandidateSource, bool) {
	for _, c := range cands {
		switch c.Kind {
		case macWallpaperKindFile:
			if snap, src, ok := tryMaterializeMacImageFile(c.Path, homeDir, prevSource, prevSnap); ok {
				return snap, src, true
			}
		case macWallpaperKindAerial:
			if snap, src, ok := tryMaterializeMacAerial(c.AssetID, homeDir, prevSource, prevSnap); ok {
				return snap, src, true
			}
		case macWallpaperKindSolid:
			curSrc := wallpaperCandidateSource{
				path: fmt.Sprintf("solid:%d,%d,%d", c.SolidRGB[0], c.SolidRGB[1], c.SolidRGB[2]),
			}
			if curSrc == prevSource && len(prevSnap.JPEG) > 0 && prevSnap.Hash != "" {
				return prevSnap, curSrc, true
			}
			if jpg, hHex, err := EncodeSolidColorThumbnailJPEG(c.SolidRGB[0], c.SolidRGB[1], c.SolidRGB[2]); err == nil && len(jpg) > 0 {
				return WallpaperSnapshot{JPEG: jpg, Hash: hHex}, curSrc, true
			}
		}
	}
	return WallpaperSnapshot{}, wallpaperCandidateSource{}, false
}

func tryMaterializeMacAerial(
	assetID, homeDir string,
	prevSource wallpaperCandidateSource,
	prevSnap WallpaperSnapshot,
) (WallpaperSnapshot, wallpaperCandidateSource, bool) {
	cleanID := strings.TrimSpace(assetID)
	if cleanID == "" {
		return WallpaperSnapshot{}, wallpaperCandidateSource{}, false
	}

	aerialDirs := []string{
		filepath.Join(homeDir, "Library", "Application Support", "com.apple.wallpaper", "aerials"),
		"/Library/Application Support/com.apple.idleassetsd/Customer",
	}

	var videoPaths []string
	var thumbPaths []string
	for _, base := range aerialDirs {
		videoPaths = append(videoPaths,
			filepath.Join(base, "videos", cleanID+".mov"),
			filepath.Join(base, "4KSDR240FPS", cleanID+".mov"),
			filepath.Join(base, cleanID+".mov"),
		)
		thumbPaths = append(thumbPaths,
			filepath.Join(base, "thumbnails", cleanID+".png"),
			filepath.Join(base, "thumbnails", cleanID+".jpg"),
			filepath.Join(base, "thumbnails", cleanID+".heic"),
		)
	}

	for _, vp := range videoPaths {
		st, err := os.Stat(vp)
		if err != nil || st.IsDir() || st.Size() <= 0 {
			continue
		}
		curSrc := wallpaperCandidateSource{
			path: vp,
			size: st.Size(),
			mod:  st.ModTime().UnixNano(),
		}
		if curSrc == prevSource && len(prevSnap.JPEG) > 0 && prevSnap.Hash != "" {
			return prevSnap, curSrc, true
		}
		if rawThumb, rErr := renderQuickLookThumbnail(vp); rErr == nil && len(rawThumb) > 0 {
			if jpg, hHex, encErr := EncodeWallpaperThumbnailJPEG(rawThumb); encErr == nil && len(jpg) > 0 {
				return WallpaperSnapshot{JPEG: jpg, Hash: hHex}, curSrc, true
			}
		}
	}

	for _, tp := range thumbPaths {
		if snap, src, ok := tryMaterializeMacImageFile(tp, homeDir, prevSource, prevSnap); ok {
			return snap, src, true
		}
	}

	return WallpaperSnapshot{}, wallpaperCandidateSource{}, false
}

func tryMaterializeMacImageFile(
	path, homeDir string,
	prevSource wallpaperCandidateSource,
	prevSnap WallpaperSnapshot,
) (WallpaperSnapshot, wallpaperCandidateSource, bool) {
	clean := strings.TrimSpace(path)
	if clean == "" {
		return WallpaperSnapshot{}, wallpaperCandidateSource{}, false
	}

	ext := strings.ToLower(filepath.Ext(clean))
	if ext == ".madesktop" {
		if xmlBytes, err := convertPlistFileToXML(clean); err == nil && len(xmlBytes) > 0 {
			for _, nested := range extractMacDesktopFilePaths(xmlBytes, homeDir) {
				if snap, src, ok := tryMaterializeMacImageFile(nested, homeDir, prevSource, prevSnap); ok {
					return snap, src, true
				}
			}
		}
		base := strings.TrimSuffix(filepath.Base(clean), filepath.Ext(clean))
		thumbHeic := filepath.Join("/System/Library/Desktop Pictures/.thumbnails", base+".heic")
		if snap, src, ok := tryMaterializeMacImageFile(thumbHeic, homeDir, prevSource, prevSnap); ok {
			return snap, src, true
		}
		return WallpaperSnapshot{}, wallpaperCandidateSource{}, false
	}

	st, err := os.Stat(clean)
	if err != nil || st.IsDir() || st.Size() <= 0 {
		return WallpaperSnapshot{}, wallpaperCandidateSource{}, false
	}

	curSrc := wallpaperCandidateSource{
		path: clean,
		size: st.Size(),
		mod:  st.ModTime().UnixNano(),
	}
	if curSrc == prevSource && len(prevSnap.JPEG) > 0 && prevSnap.Hash != "" {
		return prevSnap, curSrc, true
	}

	if st.Size() <= wallpaperMaxSrcBytes && (ext == ".jpg" || ext == ".jpeg" || ext == ".png" || ext == ".gif" || ext == ".bmp") {
		if raw, rErr := os.ReadFile(clean); rErr == nil && len(raw) > 0 {
			if jpg, hHex, encErr := EncodeWallpaperThumbnailJPEG(raw); encErr == nil && len(jpg) > 0 {
				return WallpaperSnapshot{JPEG: jpg, Hash: hHex}, curSrc, true
			}
		}
	}

	if converted, cErr := convertImageViaSips(clean); cErr == nil && len(converted) > 0 {
		if jpg, hHex, encErr := EncodeWallpaperThumbnailJPEG(converted); encErr == nil && len(jpg) > 0 {
			return WallpaperSnapshot{JPEG: jpg, Hash: hHex}, curSrc, true
		}
	}

	return WallpaperSnapshot{}, wallpaperCandidateSource{}, false
}

func renderQuickLookThumbnail(srcPath string) ([]byte, error) {
	tmpDir, err := os.MkdirTemp("", "ldq-wp-ql-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/qlmanage", "-t", "-s", "1280", "-o", tmpDir, srcPath)
	_ = cmd.Run()

	entries, err := os.ReadDir(tmpDir)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		ext := strings.ToLower(filepath.Ext(entry.Name()))
		if ext == ".png" || ext == ".jpg" || ext == ".jpeg" {
			return os.ReadFile(filepath.Join(tmpDir, entry.Name()))
		}
	}
	return nil, errors.New("qlmanage did not emit thumbnail")
}

func convertImageViaSips(srcPath string) ([]byte, error) {
	tmpDir, err := os.MkdirTemp("", "ldq-wp-sips-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)

	outPath := filepath.Join(tmpDir, "wallpaper.jpg")
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/sips", "-s", "format", "jpeg", "-s", "formatOptions", "88", "-Z", "1920", srcPath, "--out", outPath)
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	return os.ReadFile(outPath)
}

func collectMacDefaultWallpaperFallbacks() []string {
	preferred := []string{
		"/System/Library/Wallpapers/.default/DefaultAerial.jpg",
		"/System/Library/Wallpapers/.default/DefaultAerial.heic",
		"/System/Library/CoreServices/DefaultDesktop.heic",
		"/System/Library/Desktop Pictures/.thumbnails/macOS Sequoia.heic",
		"/System/Library/Desktop Pictures/.thumbnails/Sonoma.heic",
		"/System/Library/Desktop Pictures/.thumbnails/Ventura Graphic.heic",
		"/System/Library/Desktop Pictures/.thumbnails/Monterey Graphic.heic",
		"/System/Library/Desktop Pictures/.thumbnails/Big Sur Aerial.heic",
		"/System/Library/Desktop Pictures/Sequoia.heic",
		"/System/Library/Desktop Pictures/Sonoma.heic",
	}

	var out []string
	seen := make(map[string]struct{})
	add := func(p string) {
		if _, ok := seen[p]; ok {
			return
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	for _, p := range preferred {
		add(p)
	}

	entries, err := os.ReadDir("/System/Library/Desktop Pictures")
	if err == nil {
		var extras []string
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			ext := strings.ToLower(filepath.Ext(e.Name()))
			if ext == ".jpg" || ext == ".jpeg" || ext == ".png" || ext == ".heic" {
				extras = append(extras, filepath.Join("/System/Library/Desktop Pictures", e.Name()))
			}
		}
		sort.Strings(extras)
		for _, p := range extras {
			add(p)
		}
	}
	return out
}
