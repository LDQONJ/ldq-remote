//go:build windows

package tunnel

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	modUserenvWallpaper    = windows.NewLazySystemDLL("userenv.dll")
	procGetUserProfileDirW = modUserenvWallpaper.NewProc("GetUserProfileDirectoryW")
)

type wallpaperCandidateSource struct {
	path string
	size int64
	mod  int64
}

type windowsUserContext struct {
	sid        string
	profileDir string
}

type windowsUserWallpaperState struct {
	policyWallpaper     string
	wallPaper           string
	transcodedImagePath string
	history0            string
	themeWallpaper      string
	transcodedFile      string
	cachedImageFile     string
	irisSpotlightFile   string
	creativeFile        string
	bgType              uint32
	hasBgType           bool
	spotlightEnabled    bool
	prefersDark         bool
	solidColor          string
	solidRGB            [3]uint8
	hasSolidRGB         bool
}

func readActiveWallpaperSnapshot(prevSource wallpaperCandidateSource, prevSnap WallpaperSnapshot) (WallpaperSnapshot, wallpaperCandidateSource, error) {
	candidates, solidFallback, hasSolid, prefersDark := collectWindowsWallpaperCandidates()
	for _, path := range candidates {
		st, err := os.Stat(path)
		if err != nil || st.IsDir() || st.Size() <= 0 || st.Size() > wallpaperMaxSrcBytes {
			continue
		}
		curSrc := wallpaperCandidateSource{
			path: path,
			size: st.Size(),
			mod:  st.ModTime().UnixNano(),
		}
		if curSrc == prevSource && len(prevSnap.JPEG) > 0 && prevSnap.Hash != "" {
			return prevSnap, curSrc, nil
		}
		raw, rErr := os.ReadFile(path)
		if rErr != nil || len(raw) == 0 {
			continue
		}
		jpegBytes, hashHex, encErr := EncodeWallpaperThumbnailJPEG(raw)
		if encErr != nil || len(jpegBytes) == 0 {
			continue
		}
		return WallpaperSnapshot{JPEG: jpegBytes, Hash: hashHex}, curSrc, nil
	}

	if hasSolid {
		curSrc := wallpaperCandidateSource{
			path: fmt.Sprintf("solid:%d,%d,%d", solidFallback[0], solidFallback[1], solidFallback[2]),
		}
		if curSrc == prevSource && len(prevSnap.JPEG) > 0 && prevSnap.Hash != "" {
			return prevSnap, curSrc, nil
		}
		if jpegBytes, hashHex, err := EncodeSolidColorThumbnailJPEG(solidFallback[0], solidFallback[1], solidFallback[2]); err == nil && len(jpegBytes) > 0 {
			return WallpaperSnapshot{JPEG: jpegBytes, Hash: hashHex}, curSrc, nil
		}
	}

	for _, path := range collectWindowsDefaultWallpaperFallbacks(prefersDark) {
		st, err := os.Stat(path)
		if err != nil || st.IsDir() || st.Size() <= 0 || st.Size() > wallpaperMaxSrcBytes {
			continue
		}
		curSrc := wallpaperCandidateSource{
			path: path,
			size: st.Size(),
			mod:  st.ModTime().UnixNano(),
		}
		if curSrc == prevSource && len(prevSnap.JPEG) > 0 && prevSnap.Hash != "" {
			return prevSnap, curSrc, nil
		}
		raw, rErr := os.ReadFile(path)
		if rErr != nil || len(raw) == 0 {
			continue
		}
		jpegBytes, hashHex, encErr := EncodeWallpaperThumbnailJPEG(raw)
		if encErr != nil || len(jpegBytes) == 0 {
			continue
		}
		return WallpaperSnapshot{JPEG: jpegBytes, Hash: hashHex}, curSrc, nil
	}

	return WallpaperSnapshot{}, wallpaperCandidateSource{}, errors.New("no readable Windows wallpaper found")
}

func collectWindowsWallpaperCandidates() ([]string, [3]uint8, bool, bool) {
	var candidates []string
	seen := make(map[string]struct{})
	add := func(p string) {
		clean := strings.TrimSpace(p)
		if clean == "" {
			return
		}
		norm := strings.ToLower(filepath.Clean(clean))
		if _, ok := seen[norm]; ok {
			return
		}
		seen[norm] = struct{}{}
		candidates = append(candidates, clean)
	}

	contexts := resolveWindowsUserContexts()
	var solidRGB [3]uint8
	hasSolid := false
	prefersDark := false

	for _, uc := range contexts {
		st := inspectUserWallpaperState(uc)
		if st.prefersDark {
			prefersDark = true
		}
		if !hasSolid && st.hasSolidRGB && st.wallPaper == "" {
			solidRGB = st.solidRGB
			hasSolid = true
		}

		// Collect user's active wallpaper files in mode-aware order.
		var fileCacheFirst []string
		if st.cachedImageFile != "" && st.transcodedFile != "" {
			stC, errC := os.Stat(st.cachedImageFile)
			stT, errT := os.Stat(st.transcodedFile)
			if errC == nil && (errT != nil || !stT.ModTime().After(stC.ModTime().Add(2*time.Second))) {
				fileCacheFirst = append(fileCacheFirst, st.cachedImageFile, st.transcodedFile)
			} else {
				fileCacheFirst = append(fileCacheFirst, st.transcodedFile, st.cachedImageFile)
			}
		} else {
			if st.cachedImageFile != "" {
				fileCacheFirst = append(fileCacheFirst, st.cachedImageFile)
			}
			if st.transcodedFile != "" {
				fileCacheFirst = append(fileCacheFirst, st.transcodedFile)
			}
		}

		if st.policyWallpaper != "" {
			add(st.policyWallpaper)
		}

		regClean := st.wallPaper
		if isSpotlightPlaceholderPath(regClean) {
			regClean = ""
		}

		if st.spotlightEnabled {
			if !isSpotlightPlaceholderPath(st.transcodedImagePath) {
				add(st.transcodedImagePath)
			}
			for _, f := range fileCacheFirst {
				add(f)
			}
			add(st.irisSpotlightFile)
			add(regClean)
			add(st.history0)
			add(st.creativeFile)
			if !isSpotlightPlaceholderPath(st.themeWallpaper) {
				add(st.themeWallpaper)
			}
			continue
		}

		isSlideshow := st.hasBgType && st.bgType == 2
		if !isSlideshow && regClean != "" && !pathsEqualFold(regClean, st.transcodedFile) {
			// Picture or built-in theme mode: check the configured WallPaper path first,
			// while retaining TranscodedImageCache and TranscodedWallpaper as immediate fallbacks
			// if the source path is unreachable under LocalSystem.
			add(regClean)
			if !isSpotlightPlaceholderPath(st.transcodedImagePath) {
				add(st.transcodedImagePath)
			}
			for _, f := range fileCacheFirst {
				add(f)
			}
		} else {
			for _, f := range fileCacheFirst {
				add(f)
			}
			add(st.transcodedImagePath)
			add(regClean)
		}

		add(st.history0)
		add(st.themeWallpaper)
		add(st.irisSpotlightFile)
	}

	return candidates, solidRGB, hasSolid, prefersDark
}

func collectWindowsDefaultWallpaperFallbacks(prefersDark bool) []string {
	winDir := strings.TrimSpace(os.Getenv("SystemRoot"))
	if winDir == "" {
		winDir = `C:\Windows`
	}
	img0 := filepath.Join(winDir, "Web", "Wallpaper", "Windows", "img0.jpg")
	img19 := filepath.Join(winDir, "Web", "Wallpaper", "Windows", "img19.jpg")
	theme1 := filepath.Join(winDir, "Web", "Wallpaper", "Theme1", "img1.jpg")
	screen := filepath.Join(winDir, "Web", "Screen", "img100.jpg")

	if prefersDark {
		return []string{img19, img0, theme1, screen}
	}
	return []string{img0, img19, theme1, screen}
}

func resolveWindowsUserContexts() []windowsUserContext {
	var out []windowsUserContext
	seen := make(map[string]struct{})
	addCtx := func(sid, profileDir string) {
		sid = strings.TrimSpace(sid)
		profileDir = strings.TrimSpace(profileDir)
		if sid == "" && profileDir == "" {
			return
		}
		if profileDir == "" && sid != "" {
			profileDir = readProfileImagePathBySID(sid)
		}
		if isSystemProfileSID(sid) {
			return
		}
		key := strings.ToUpper(sid) + "|" + strings.ToLower(filepath.Clean(profileDir))
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		out = append(out, windowsUserContext{sid: sid, profileDir: profileDir})
	}

	if currentProcessSessionID() != 0 {
		tok := windows.GetCurrentProcessToken()
		sid := tokenUserSIDString(tok)
		dir := queryUserProfileDirectory(tok)
		if dir == "" {
			dir = strings.TrimSpace(os.Getenv("USERPROFILE"))
		}
		addCtx(sid, dir)
		return out
	}

	addSessionToken := func(sessionID uint32) {
		if sessionID == 0 || sessionID == 0xFFFFFFFF {
			return
		}
		var tok windows.Token
		if err := windows.WTSQueryUserToken(sessionID, &tok); err != nil || tok == 0 {
			return
		}
		defer tok.Close()
		sid := tokenUserSIDString(tok)
		dir := queryUserProfileDirectory(tok)
		addCtx(sid, dir)
	}

	// 1. Active physical console session first.
	if sid := currentConsoleSessionID(); sid != 0 {
		addSessionToken(sid)
	}

	// 2. All other WTS sessions (captures RDP Active & Disconnected sessions on headless/server hosts).
	var sessPtr *windows.WTS_SESSION_INFO
	var count uint32
	if err := windows.WTSEnumerateSessions(0, 0, 1, &sessPtr, &count); err == nil && sessPtr != nil && count > 0 {
		sessions := unsafe.Slice(sessPtr, int(count))
		for _, desiredState := range []uint32{windows.WTSActive, windows.WTSConnected, windows.WTSDisconnected} {
			for _, s := range sessions {
				if s.SessionID != 0 && s.State == desiredState {
					addSessionToken(s.SessionID)
				}
			}
		}
		windows.WTSFreeMemory(uintptr(unsafe.Pointer(sessPtr)))
	}

	// 3. Last logged-on interactive user at Lock/Logon screen (when zero WTS sessions hold a token).
	if lastSID := readLastLoggedOnUserSID(); lastSID != "" {
		addCtx(lastSID, readProfileImagePathBySID(lastSID))
	}

	// 4. Other interactive user profiles in ProfileList ordered by newest TranscodedWallpaper.
	type profMod struct {
		sid string
		dir string
		mod int64
	}
	var extras []profMod
	for _, p := range listProfileListUsers() {
		dir := p.profileDir
		var bestMod int64
		if st, err := os.Stat(filepath.Join(dir, "AppData", "Roaming", "Microsoft", "Windows", "Themes", "TranscodedWallpaper")); err == nil && !st.IsDir() {
			bestMod = st.ModTime().UnixNano()
		}
		if latest := newestCachedThemeImage(filepath.Join(dir, "AppData", "Roaming", "Microsoft", "Windows", "Themes", "CachedFiles")); latest != "" {
			if st, err := os.Stat(latest); err == nil && st.ModTime().UnixNano() > bestMod {
				bestMod = st.ModTime().UnixNano()
			}
		}
		extras = append(extras, profMod{sid: p.sid, dir: dir, mod: bestMod})
	}
	sort.SliceStable(extras, func(i, j int) bool {
		return extras[i].mod > extras[j].mod
	})
	for _, e := range extras {
		addCtx(e.sid, e.dir)
	}

	return out
}

func inspectUserWallpaperState(uc windowsUserContext) windowsUserWallpaperState {
	winDir := strings.TrimSpace(os.Getenv("SystemRoot"))
	if winDir == "" {
		winDir = `C:\Windows`
	}
	sysDrive := strings.TrimSpace(os.Getenv("SystemDrive"))
	if sysDrive == "" {
		sysDrive = `C:`
	}
	envVars := map[string]string{
		"SYSTEMROOT":  winDir,
		"WINDIR":      winDir,
		"SYSTEMDRIVE": sysDrive,
		"RESOURCEDIR": filepath.Join(winDir, "Resources"),
	}
	if uc.profileDir != "" {
		envVars["USERPROFILE"] = uc.profileDir
		envVars["APPDATA"] = filepath.Join(uc.profileDir, "AppData", "Roaming")
		envVars["LOCALAPPDATA"] = filepath.Join(uc.profileDir, "AppData", "Local")
	}

	var st windowsUserWallpaperState
	if uc.profileDir != "" {
		st.transcodedFile = filepath.Join(uc.profileDir, "AppData", "Roaming", "Microsoft", "Windows", "Themes", "TranscodedWallpaper")
		st.cachedImageFile = newestCachedThemeImage(filepath.Join(uc.profileDir, "AppData", "Roaming", "Microsoft", "Windows", "Themes", "CachedFiles"))
		st.irisSpotlightFile = newestSpotlightIrisImage(filepath.Join(uc.profileDir, "AppData", "Local", "Packages"))
	}

	if gpoUser, ok := openUserRegistrySubkey(uc.sid, `SOFTWARE\Microsoft\Windows\CurrentVersion\Policies\System`); ok {
		if rawGPO, _, err := gpoUser.GetStringValue("Wallpaper"); err == nil {
			st.policyWallpaper = expandWindowsWallpaperVars(rawGPO, envVars, os.Getenv)
		}
		gpoUser.Close()
	}
	if st.policyWallpaper == "" {
		if gpoMach, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows\CurrentVersion\Policies\System`, registry.QUERY_VALUE); err == nil {
			if rawGPO, _, gErr := gpoMach.GetStringValue("Wallpaper"); gErr == nil {
				st.policyWallpaper = expandWindowsWallpaperVars(rawGPO, envVars, os.Getenv)
			}
			gpoMach.Close()
		}
	}

	if dk, ok := openUserRegistrySubkey(uc.sid, `Control Panel\Desktop`); ok {
		if rawWP, _, err := dk.GetStringValue("WallPaper"); err == nil {
			st.wallPaper = expandWindowsWallpaperVars(rawWP, envVars, os.Getenv)
		}
		if rawTIC, _, err := dk.GetBinaryValue("TranscodedImageCache"); err == nil {
			if decoded := parseTranscodedImageCachePath(rawTIC); decoded != "" {
				st.transcodedImagePath = expandWindowsWallpaperVars(decoded, envVars, os.Getenv)
			}
		}
		dk.Close()
	}

	if ek, ok := openUserRegistrySubkey(uc.sid, `SOFTWARE\Microsoft\Windows\CurrentVersion\Explorer\Wallpapers`); ok {
		if v, _, err := ek.GetIntegerValue("BackgroundType"); err == nil {
			st.bgType = uint32(v)
			st.hasBgType = true
		}
		if h0, _, err := ek.GetStringValue("BackgroundHistoryPath0"); err == nil {
			st.history0 = expandWindowsWallpaperVars(h0, envVars, os.Getenv)
		}
		ek.Close()
	}

	if tk, ok := openUserRegistrySubkey(uc.sid, `SOFTWARE\Microsoft\Windows\CurrentVersion\Themes`); ok {
		if themePath, _, err := tk.GetStringValue("CurrentTheme"); err == nil {
			expandedTheme := expandWindowsWallpaperVars(themePath, envVars, os.Getenv)
			if expandedTheme != "" {
				if rawTheme, rErr := os.ReadFile(expandedTheme); rErr == nil && len(rawTheme) > 0 {
					st.themeWallpaper = parseThemeWallpaperINI(string(rawTheme), envVars, os.Getenv)
				}
			}
		}
		tk.Close()
	}

	if pk, ok := openUserRegistrySubkey(uc.sid, `SOFTWARE\Microsoft\Windows\CurrentVersion\Themes\Personalize`); ok {
		if v, _, err := pk.GetIntegerValue("AppsUseLightTheme"); err == nil && v == 0 {
			st.prefersDark = true
		}
		if v, _, err := pk.GetIntegerValue("SystemUsesLightTheme"); err == nil && v == 0 {
			st.prefersDark = true
		}
		pk.Close()
	}

	if sk, ok := openUserRegistrySubkey(uc.sid, `SOFTWARE\Microsoft\Windows\CurrentVersion\DesktopSpotlight\Settings`); ok {
		if v, _, err := sk.GetIntegerValue("EnabledState"); err == nil && v == 1 {
			st.spotlightEnabled = true
		}
		sk.Close()
	}
	if ck, ok := openUserRegistrySubkey(uc.sid, `SOFTWARE\Microsoft\Windows\CurrentVersion\DesktopSpotlight\Creatives`); ok {
		if idx, _, err := ck.GetIntegerValue("ImageIndex"); err == nil {
			cand := filepath.Join(winDir, "SystemApps", "MicrosoftWindows.Client.CBS_cw5n1h2txyewy",
				"DesktopSpotlight", "Assets", "Images", fmt.Sprintf("image_%d.jpg", idx))
			if regularReadableFile(cand) {
				st.creativeFile = cand
			}
		}
		ck.Close()
	}

	if (st.hasBgType && st.bgType == 3) || isSpotlightPlaceholderPath(st.wallPaper) || isSpotlightPlaceholderPath(st.themeWallpaper) {
		st.spotlightEnabled = true
	}

	// Solid color desktop background: BackgroundType == 1 with empty WallPaper.
	if st.hasBgType && st.bgType == 1 && strings.TrimSpace(st.wallPaper) == "" {
		if clrk, ok := openUserRegistrySubkey(uc.sid, `Control Panel\Colors`); ok {
			if rawRGB, _, err := clrk.GetStringValue("Background"); err == nil {
				if r, g, b, valid := parseRGBColorString(rawRGB); valid {
					st.solidColor = rawRGB
					st.solidRGB = [3]uint8{r, g, b}
					st.hasSolidRGB = true
				}
			}
			clrk.Close()
		}
	}

	return st
}

func openUserRegistrySubkey(sid, subKey string) (registry.Key, bool) {
	cleanSID := strings.TrimSpace(sid)
	if cleanSID != "" {
		k, err := registry.OpenKey(registry.USERS, cleanSID+`\`+subKey, registry.QUERY_VALUE)
		if err == nil {
			return k, true
		}
	}
	if currentProcessSessionID() != 0 {
		k, err := registry.OpenKey(registry.CURRENT_USER, subKey, registry.QUERY_VALUE)
		if err == nil {
			return k, true
		}
	}
	return 0, false
}

func tokenUserSIDString(tok windows.Token) string {
	if tok == 0 {
		return ""
	}
	tu, err := tok.GetTokenUser()
	if err != nil || tu == nil || tu.User.Sid == nil {
		return ""
	}
	return strings.TrimSpace(tu.User.Sid.String())
}

func isSystemProfileSID(sid string) bool {
	u := strings.ToUpper(strings.TrimSpace(sid))
	return u == "S-1-5-18" || u == "S-1-5-19" || u == "S-1-5-20" || u == ".DEFAULT"
}

func readLastLoggedOnUserSID() string {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows\CurrentVersion\Authentication\LogonUI`, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	val, _, err := k.GetStringValue("LastLoggedOnUserSID")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(val)
}

func readProfileImagePathBySID(sid string) string {
	cleanSID := strings.TrimSpace(sid)
	if cleanSID == "" {
		return ""
	}
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows NT\CurrentVersion\ProfileList\`+cleanSID, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	raw, _, err := k.GetStringValue("ProfileImagePath")
	if err != nil {
		return ""
	}
	return expandWindowsWallpaperVars(raw, map[string]string{
		"SYSTEMDRIVE": firstNonEmptyStrWin(os.Getenv("SystemDrive"), "C:"),
		"SYSTEMROOT":  firstNonEmptyStrWin(os.Getenv("SystemRoot"), `C:\Windows`),
	}, os.Getenv)
}

func listProfileListUsers() []windowsUserContext {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows NT\CurrentVersion\ProfileList`, registry.ENUMERATE_SUB_KEYS)
	if err != nil {
		return nil
	}
	defer k.Close()
	names, err := k.ReadSubKeyNames(-1)
	if err != nil {
		return nil
	}
	var out []windowsUserContext
	for _, name := range names {
		if !strings.HasPrefix(strings.ToUpper(strings.TrimSpace(name)), "S-1-5-21-") {
			continue
		}
		dir := readProfileImagePathBySID(name)
		if dir == "" {
			continue
		}
		if fi, sErr := os.Stat(dir); sErr != nil || !fi.IsDir() {
			continue
		}
		out = append(out, windowsUserContext{sid: name, profileDir: dir})
	}
	return out
}

func firstNonEmptyStrWin(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func isSpotlightPlaceholderPath(p string) bool {
	if p == "" {
		return false
	}
	norm := strings.ToLower(filepath.Clean(p))
	return strings.HasSuffix(norm, `\spotlight\img50.jpg`)
}

func pathsEqualFold(a, b string) bool {
	if strings.TrimSpace(a) == "" || strings.TrimSpace(b) == "" {
		return false
	}
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

func regularReadableFile(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	st, err := os.Stat(path)
	return err == nil && !st.IsDir() && st.Size() > 0 && st.Size() <= wallpaperMaxSrcBytes
}

func newestCachedThemeImage(dir string) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	var bestPath string
	var bestMod int64
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasPrefix(strings.ToLower(name), "cachedimage_") {
			continue
		}
		info, infoErr := entry.Info()
		if infoErr != nil || info.Size() <= 0 || info.Size() > wallpaperMaxSrcBytes {
			continue
		}
		mod := info.ModTime().UnixNano()
		if mod > bestMod {
			bestMod = mod
			bestPath = filepath.Join(dir, name)
		}
	}
	return bestPath
}

func newestSpotlightIrisImage(packagesDir string) string {
	matches, err := filepath.Glob(filepath.Join(packagesDir, "MicrosoftWindows.Client.CBS_*", "LocalCache", "Microsoft", "IrisService"))
	if err != nil || len(matches) == 0 {
		return ""
	}
	var bestPath string
	var bestMod int64
	for _, root := range matches {
		_ = filepath.WalkDir(root, func(p string, d os.DirEntry, walkErr error) error {
			if walkErr != nil || d == nil || d.IsDir() {
				return nil
			}
			ext := strings.ToLower(filepath.Ext(d.Name()))
			if ext != ".jpg" && ext != ".jpeg" && ext != ".png" {
				return nil
			}
			info, infoErr := d.Info()
			if infoErr != nil || info.Size() < 32*1024 || info.Size() > wallpaperMaxSrcBytes {
				return nil
			}
			mod := info.ModTime().UnixNano()
			if mod > bestMod {
				bestMod = mod
				bestPath = p
			}
			return nil
		})
	}
	return bestPath
}

func queryUserProfileDirectory(tok windows.Token) string {
	var buf [windows.MAX_PATH + 1]uint16
	sz := uint32(len(buf))
	r1, _, _ := procGetUserProfileDirW.Call(
		uintptr(tok),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&sz)),
	)
	if r1 == 0 {
		return ""
	}
	return windows.UTF16ToString(buf[:])
}
