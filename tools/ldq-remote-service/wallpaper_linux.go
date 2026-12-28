//go:build linux && !android

package tunnel

import (
	"context"
	"errors"
	"net/url"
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
	add := func(raw string) {
		p := normalizeLinuxWallpaperPath(raw)
		if p == "" {
			return
		}
		if _, ok := seen[p]; ok {
			return
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}

	// 1. GNOME (respect color-scheme preference, falling back to the alternate URI).
	scheme := strings.ToLower(strings.Trim(strings.TrimSpace(runShortCmd("gsettings", "get", "org.gnome.desktop.interface", "color-scheme")), "'\""))
	preferDark := strings.Contains(scheme, "dark")
	if !preferDark {
		portalScheme := strings.ToLower(strings.TrimSpace(runShortCmd(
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
		add(runShortCmd("gsettings", "get", "org.gnome.desktop.background", "picture-uri-dark"))
		add(runShortCmd("gsettings", "get", "org.gnome.desktop.background", "picture-uri"))
	} else {
		add(runShortCmd("gsettings", "get", "org.gnome.desktop.background", "picture-uri"))
		add(runShortCmd("gsettings", "get", "org.gnome.desktop.background", "picture-uri-dark"))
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
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		kdeCfg := filepath.Join(home, ".config", "plasma-org.kde.plasma.desktop-appletsrc")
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
	add(runShortCmd("xfconf-query", "-c", "xfce4-desktop", "-p", "/backdrop/screen0/monitor0/workspace0/last-image"))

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
