//go:build linux && !android

package tunnel

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"math"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const linuxWallpaperXMLMaxBytes = 2 * 1024 * 1024

type linuxDesktopQueryContext struct {
	home string
	run  func(name string, args ...string) string
}

func resolveLinuxDesktopQueryContext() linuxDesktopQueryContext {
	if isLinuxSystemMode() {
		if sess, ok := detectActiveLinuxGraphicalSession(); ok && sess.sessClass != "greeter" && sess.uid > 0 {
			return linuxDesktopQueryContext{
				home: sess.home,
				run: func(name string, args ...string) string {
					return runShortCmdAsSession(sess, name, args...)
				},
			}
		}
	}
	home, _ := os.UserHomeDir()
	return linuxDesktopQueryContext{
		home: home,
		run:  runShortCmd,
	}
}

type wallpaperCandidateSource struct {
	path string
	size int64
	mod  int64
}

func readActiveWallpaperSnapshot(prevSource wallpaperCandidateSource, prevSnap WallpaperSnapshot) (WallpaperSnapshot, wallpaperCandidateSource, error) {
	cands := collectLinuxWallpaperCandidates()
	for _, p := range cands {
		if snap, src, ok := tryMaterializeLinuxImageFile(p, prevSource, prevSnap); ok {
			return snap, src, nil
		}
	}
	if len(prevSnap.JPEG) > 0 && prevSnap.Hash != "" {
		return prevSnap, prevSource, nil
	}
	return WallpaperSnapshot{}, wallpaperCandidateSource{}, errors.New("no readable Linux desktop wallpaper found")
}

func collectLinuxWallpaperCandidates() []string {
	var out []string
	seen := make(map[string]struct{})
	now := time.Now()
	qctx := resolveLinuxDesktopQueryContext()
	addFile := func(p string) {
		if p == "" {
			return
		}
		if _, ok := seen[p]; ok {
			return
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	add := func(raw string) {
		p := normalizeLinuxWallpaperPath(raw)
		if p == "" {
			return
		}
		if strings.HasSuffix(strings.ToLower(p), ".xml") {
			for _, img := range resolveGnomeBackgroundXML(p, now) {
				addFile(img)
			}
			return
		}
		addFile(p)
	}

	// 1. GNOME (respect color-scheme preference, falling back to the alternate URI).
	scheme := strings.ToLower(strings.Trim(strings.TrimSpace(qctx.run("gsettings", "get", "org.gnome.desktop.interface", "color-scheme")), "'\""))
	preferDark := strings.Contains(scheme, "dark")
	if !preferDark {
		portalScheme := strings.ToLower(strings.TrimSpace(qctx.run(
			"gdbus", "call", "--session",
			"--dest", "org.freedesktop.portal.Desktop",
			"--object-path", "/org/freedesktop/portal/desktop",
			"--method", "org.freedesktop.portal.Settings.Read",
			"org.freedesktop.appearance", "color-scheme",
		)))
		if strings.Contains(portalScheme, "uint32 1") {
			preferDark = true
		}
	}
	if preferDark {
		add(qctx.run("gsettings", "get", "org.gnome.desktop.background", "picture-uri-dark"))
		add(qctx.run("gsettings", "get", "org.gnome.desktop.background", "picture-uri"))
	} else {
		add(qctx.run("gsettings", "get", "org.gnome.desktop.background", "picture-uri"))
		add(qctx.run("gsettings", "get", "org.gnome.desktop.background", "picture-uri-dark"))
	}

	addKDEPackage := func(pkgDir string) {
		p := normalizeLinuxWallpaperPath(pkgDir)
		if p == "" {
			return
		}
		st, err := os.Stat(p)
		if err != nil {
			return
		}
		if !st.IsDir() {
			add(p)
			return
		}
		subDirs := []string{"contents/images", "contents/images_dark"}
		if preferDark {
			subDirs = []string{"contents/images_dark", "contents/images"}
		}
		for _, sub := range subDirs {
			imgDir := filepath.Join(p, sub)
			entries, err := os.ReadDir(imgDir)
			if err != nil {
				continue
			}
			var files []string
			for _, e := range entries {
				if e.IsDir() {
					continue
				}
				lower := strings.ToLower(e.Name())
				if strings.HasSuffix(lower, ".jpg") || strings.HasSuffix(lower, ".jpeg") || strings.HasSuffix(lower, ".png") {
					files = append(files, filepath.Join(imgDir, e.Name()))
				}
			}
			// Prefer standard 16:9 landscape resolutions (e.g. 1920x1080, 2560x1440, 3840x2160, 5120x2880).
			sort.Slice(files, func(i, j int) bool {
				score := func(fp string) int {
					base := strings.ToLower(filepath.Base(fp))
					switch {
					case strings.HasPrefix(base, "1920x1080"):
						return 0
					case strings.HasPrefix(base, "2560x1440"):
						return 1
					case strings.HasPrefix(base, "1920x1200"):
						return 2
					case strings.HasPrefix(base, "3840x2160"):
						return 3
					case strings.HasPrefix(base, "5120x2880"):
						return 4
					case strings.HasPrefix(base, "1600x900"), strings.HasPrefix(base, "1280x720"):
						return 5
					default:
						return 10
					}
				}
				si, sj := score(files[i]), score(files[j])
				if si != sj {
					return si < sj
				}
				return files[i] < files[j]
			})
			for _, f := range files {
				add(f)
			}
		}
	}

	// 2. KDE Plasma (supports both direct image paths and KDE wallpaper package directories).
	if qctx.home != "" {
		kdeCfg := filepath.Join(qctx.home, ".config", "plasma-org.kde.plasma.desktop-appletsrc")
		if data, err := os.ReadFile(kdeCfg); err == nil {
			for _, line := range strings.Split(string(data), "\n") {
				line = strings.TrimSpace(line)
				if strings.HasPrefix(line, "Image=") {
					addKDEPackage(strings.TrimPrefix(line, "Image="))
				}
			}
		}
	}

	// 3. XFCE.
	add(qctx.run("xfconf-query", "-c", "xfce4-desktop", "-p", "/backdrop/screen0/monitor0/workspace0/last-image"))

	// 4. Common distro & KDE/GNOME default wallpaper fallbacks.
	for _, kdePkg := range []string{"/usr/share/wallpapers/Fedora", "/usr/share/wallpapers/Next"} {
		addKDEPackage(kdePkg)
	}
	if wpEntries, err := os.ReadDir("/usr/share/wallpapers"); err == nil {
		var dirs []string
		for _, e := range wpEntries {
			if e.IsDir() || (e.Type()&os.ModeSymlink != 0) {
				dirs = append(dirs, filepath.Join("/usr/share/wallpapers", e.Name()))
			}
		}
		sort.Strings(dirs)
		for _, d := range dirs {
			addKDEPackage(d)
		}
	}
	fallbacks := []string{
		"/usr/share/backgrounds/gnome/adwaita-l.jpg",
		"/usr/share/backgrounds/gnome/adwaita-d.jpg",
		"/usr/share/backgrounds/warty-final-ubuntu.png",
		"/usr/share/backgrounds/ubuntu-default-greyscale-wallpaper.png",
	}
	for _, fb := range fallbacks {
		add(fb)
	}
	for _, dir := range []string{"/usr/share/backgrounds", "/usr/share/backgrounds/gnome"} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		var names []string
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			lower := strings.ToLower(e.Name())
			if strings.HasSuffix(lower, ".jpg") || strings.HasSuffix(lower, ".jpeg") || strings.HasSuffix(lower, ".png") {
				names = append(names, filepath.Join(dir, e.Name()))
			}
		}
		sort.Strings(names)
		for _, p := range names {
			add(p)
		}
	}
	return out
}

func runShortCmd(name string, args ...string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).Output()
	if err != nil {
		return ""
	}
	return string(out)
}

func runShortCmdAsSession(sess linuxGraphicalEnv, name string, args ...string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	env := []string{
		"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
	}
	if sess.home != "" {
		env = append(env, "HOME="+sess.home)
	}
	if sess.username != "" {
		env = append(env, "USER="+sess.username, "LOGNAME="+sess.username)
	}
	if sess.runtimeDir != "" {
		env = append(env, "XDG_RUNTIME_DIR="+sess.runtimeDir)
	}
	if sess.dbusAddr != "" {
		env = append(env, "DBUS_SESSION_BUS_ADDRESS="+sess.dbusAddr)
	}
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Credential: &syscall.Credential{
			Uid:    sess.uid,
			Gid:    sess.gid,
			Groups: append([]uint32(nil), sess.groups...),
		},
	}
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return string(out)
}

type gnomeBGSlideSize struct {
	path   string
	width  int
	height int
}

type gnomeBGSegment struct {
	isTransition bool
	duration     float64
	primary      string
	secondary    string
	fallbacks    []string
}

func parseGnomeBackgroundXMLCandidates(data []byte, now time.Time) []string {
	dec := xml.NewDecoder(bytes.NewReader(data))
	year, month, day := 2000, 1, 1
	hour, minute, second := 0, 0, 0
	hasStart := false

	var segments []gnomeBGSegment
	var curSeg gnomeBGSegment
	section := ""
	curTag := ""
	inFile := false
	inSize := false
	sizeW, sizeH := 0, 0
	var textBuf strings.Builder
	var fileDirect string
	var fileSizes []gnomeBGSlideSize

	pickBestSizes := func(sizes []gnomeBGSlideSize) (string, []string) {
		sorted := append([]gnomeBGSlideSize(nil), sizes...)
		sort.SliceStable(sorted, func(i, j int) bool {
			li := sorted[i].width >= sorted[i].height && sorted[i].height > 0
			lj := sorted[j].width >= sorted[j].height && sorted[j].height > 0
			if li != lj {
				return li
			}
			return sorted[i].width*sorted[i].height > sorted[j].width*sorted[j].height
		})
		if len(sorted) == 0 {
			return "", nil
		}
		var fb []string
		for _, s := range sorted[1:] {
			fb = append(fb, s.path)
		}
		return sorted[0].path, fb
	}

	for {
		tok, err := dec.Token()
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil
		}
		switch t := tok.(type) {
		case xml.StartElement:
			name := strings.ToLower(t.Name.Local)
			switch name {
			case "starttime", "static", "transition":
				section = name
				curTag = ""
				curSeg = gnomeBGSegment{isTransition: name == "transition"}
				if name == "starttime" {
					hasStart = true
				}
			case "file":
				if section == "static" {
					inFile = true
					fileDirect = ""
					fileSizes = nil
					textBuf.Reset()
				}
			case "size":
				if inFile {
					inSize = true
					sizeW, sizeH = 0, 0
					for _, a := range t.Attr {
						switch strings.ToLower(a.Name.Local) {
						case "width":
							sizeW, _ = strconv.Atoi(strings.TrimSpace(a.Value))
						case "height":
							sizeH, _ = strconv.Atoi(strings.TrimSpace(a.Value))
						}
					}
					textBuf.Reset()
				}
			case "year", "month", "day", "hour", "minute", "second", "duration", "from", "to":
				curTag = name
				textBuf.Reset()
			}
		case xml.CharData:
			if inSize || inFile || curTag != "" {
				textBuf.Write(t)
			}
		case xml.EndElement:
			name := strings.ToLower(t.Name.Local)
			val := strings.TrimSpace(textBuf.String())
			switch name {
			case "size":
				if inSize {
					if p := normalizeLinuxWallpaperPath(val); p != "" {
						fileSizes = append(fileSizes, gnomeBGSlideSize{path: p, width: sizeW, height: sizeH})
					}
					inSize = false
					textBuf.Reset()
				}
			case "file":
				if inFile {
					if len(fileSizes) > 0 {
						primary, fb := pickBestSizes(fileSizes)
						curSeg.primary = primary
						curSeg.fallbacks = fb
					} else {
						curSeg.primary = normalizeLinuxWallpaperPath(fileDirect + val)
					}
					inFile = false
					fileDirect = ""
					fileSizes = nil
					textBuf.Reset()
				}
			case "year":
				if section == "starttime" {
					if v, e := strconv.Atoi(val); e == nil {
						year = v
					}
				}
				curTag = ""
			case "month":
				if section == "starttime" {
					if v, e := strconv.Atoi(val); e == nil && v >= 1 && v <= 12 {
						month = v
					}
				}
				curTag = ""
			case "day":
				if section == "starttime" {
					if v, e := strconv.Atoi(val); e == nil && v >= 1 && v <= 31 {
						day = v
					}
				}
				curTag = ""
			case "hour":
				if section == "starttime" {
					if v, e := strconv.Atoi(val); e == nil && v >= 0 && v <= 23 {
						hour = v
					}
				}
				curTag = ""
			case "minute":
				if section == "starttime" {
					if v, e := strconv.Atoi(val); e == nil && v >= 0 && v <= 59 {
						minute = v
					}
				}
				curTag = ""
			case "second":
				if section == "starttime" {
					if v, e := strconv.Atoi(val); e == nil && v >= 0 && v <= 59 {
						second = v
					}
				}
				curTag = ""
			case "duration":
				if section == "static" || section == "transition" {
					if d, e := strconv.ParseFloat(val, 64); e == nil && d > 0 && !math.IsNaN(d) && !math.IsInf(d, 0) {
						curSeg.duration = d
					}
				}
				curTag = ""
			case "from":
				if section == "transition" {
					curSeg.secondary = normalizeLinuxWallpaperPath(val)
				}
				curTag = ""
			case "to":
				if section == "transition" {
					curSeg.primary = normalizeLinuxWallpaperPath(val)
				}
				curTag = ""
			case "static", "transition":
				if section == name && (curSeg.primary != "" || curSeg.secondary != "") {
					segments = append(segments, curSeg)
				}
				section = ""
				curTag = ""
				curSeg = gnomeBGSegment{}
			case "starttime":
				section = ""
				curTag = ""
			}
		}
		if inFile && !inSize {
			if cd, ok := tok.(xml.CharData); ok {
				fileDirect += string(cd)
				textBuf.Reset()
			}
		}
	}

	if len(segments) == 0 {
		return nil
	}

	var total float64
	for _, s := range segments {
		if s.duration > 0 {
			total += s.duration
		}
	}

	activeIdx := 0
	if hasStart && total > 0 {
		start := time.Date(year, time.Month(month), day, hour, minute, second, 0, time.Local)
		pos := math.Mod(now.Sub(start).Seconds(), total)
		if pos < 0 {
			pos += total
		}
		acc := 0.0
		for i, s := range segments {
			if s.duration <= 0 {
				continue
			}
			acc += s.duration
			if pos < acc {
				activeIdx = i
				break
			}
		}
	}

	var out []string
	seen := make(map[string]struct{})
	appendUnique := func(p string) {
		if p == "" {
			return
		}
		if _, ok := seen[p]; ok {
			return
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	appendSeg := func(s gnomeBGSegment) {
		appendUnique(s.primary)
		for _, fb := range s.fallbacks {
			appendUnique(fb)
		}
		appendUnique(s.secondary)
	}

	for offset := 0; offset < len(segments); offset++ {
		appendSeg(segments[(activeIdx+offset)%len(segments)])
	}
	return out
}

func resolveGnomeBackgroundXML(path string, now time.Time) []string {
	st, err := os.Stat(path)
	if err != nil || st.IsDir() || st.Size() <= 0 || st.Size() > linuxWallpaperXMLMaxBytes {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil || len(data) == 0 {
		return nil
	}
	return parseGnomeBackgroundXMLCandidates(data, now)
}

func normalizeLinuxWallpaperPath(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.Trim(s, "'\"")
	s = strings.TrimSpace(s)
	if s == "" || s == "none" {
		return ""
	}
	if strings.HasPrefix(s, "file://") {
		if u, err := url.Parse(s); err == nil {
			decoded, uErr := url.PathUnescape(u.Path)
			if uErr == nil && decoded != "" {
				s = decoded
			} else if u.Path != "" {
				s = u.Path
			}
		} else {
			s = strings.TrimPrefix(s, "file://")
		}
	}
	if !filepath.IsAbs(s) {
		return ""
	}
	return filepath.Clean(s)
}

func tryMaterializeLinuxImageFile(path string, prevSource wallpaperCandidateSource, prevSnap WallpaperSnapshot) (WallpaperSnapshot, wallpaperCandidateSource, bool) {
	st, err := os.Stat(path)
	if err != nil || st.IsDir() || st.Size() <= 0 || st.Size() > wallpaperMaxSrcBytes {
		return WallpaperSnapshot{}, wallpaperCandidateSource{}, false
	}
	modNano := st.ModTime().UnixNano()
	if prevSource.path == path && prevSource.size == st.Size() && prevSource.mod == modNano &&
		len(prevSnap.JPEG) > 0 && prevSnap.Hash != "" {
		return prevSnap, prevSource, true
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 || len(raw) > wallpaperMaxSrcBytes {
		return WallpaperSnapshot{}, wallpaperCandidateSource{}, false
	}
	jpegBytes, hash, err := EncodeWallpaperThumbnailJPEG(raw)
	if err != nil || len(jpegBytes) == 0 || hash == "" {
		return WallpaperSnapshot{}, wallpaperCandidateSource{}, false
	}
	return WallpaperSnapshot{JPEG: jpegBytes, Hash: hash}, wallpaperCandidateSource{
		path: path,
		size: st.Size(),
		mod:  modNano,
	}, true
}
