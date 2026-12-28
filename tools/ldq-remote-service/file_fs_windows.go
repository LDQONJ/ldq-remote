//go:build windows

package tunnel

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

func resolveConsoleUserContext() windowsUserContext {
	var firstCtx windowsUserContext
	for _, uc := range resolveWindowsUserContexts() {
		dir := strings.TrimSpace(uc.profileDir)
		if firstCtx.sid == "" && firstCtx.profileDir == "" {
			firstCtx = windowsUserContext{sid: strings.TrimSpace(uc.sid), profileDir: dir}
		}
		if dir == "" {
			continue
		}
		if st, err := os.Stat(dir); err == nil && st.IsDir() {
			return windowsUserContext{
				sid:        strings.TrimSpace(uc.sid),
				profileDir: filepath.Clean(dir),
			}
		}
	}
	if firstCtx.sid != "" {
		return windowsUserContext{
			sid:        firstCtx.sid,
			profileDir: resolveConsoleUserHomeDir(),
		}
	}
	return windowsUserContext{
		sid:        tokenUserSIDString(windows.GetCurrentProcessToken()),
		profileDir: resolveConsoleUserHomeDir(),
	}
}

func resolveConsoleUserHomeDir() string {
	for _, uc := range resolveWindowsUserContexts() {
		dir := strings.TrimSpace(uc.profileDir)
		if dir == "" {
			continue
		}
		if st, err := os.Stat(dir); err == nil && st.IsDir() {
			return filepath.Clean(dir)
		}
	}
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		return filepath.Clean(home)
	}
	if envHome := strings.TrimSpace(os.Getenv("USERPROFILE")); envHome != "" {
		return filepath.Clean(envHome)
	}
	return `C:\`
}

func buildWindowsUserEnvVars(profileDir string) map[string]string {
	winDir := strings.TrimSpace(os.Getenv("SystemRoot"))
	if winDir == "" {
		winDir = `C:\Windows`
	}
	sysDrive := strings.TrimSpace(os.Getenv("SystemDrive"))
	if sysDrive == "" {
		sysDrive = `C:`
	}
	vars := map[string]string{
		"SYSTEMROOT":  winDir,
		"WINDIR":      winDir,
		"SYSTEMDRIVE": sysDrive,
	}
	cleanProfile := strings.TrimSpace(profileDir)
	if cleanProfile != "" {
		cleanProfile = filepath.Clean(cleanProfile)
		vars["USERPROFILE"] = cleanProfile
		vars["APPDATA"] = filepath.Join(cleanProfile, "AppData", "Roaming")
		vars["LOCALAPPDATA"] = filepath.Join(cleanProfile, "AppData", "Local")
		if strings.TrimSpace(os.Getenv("OneDrive")) == "" {
			vars["ONEDRIVE"] = filepath.Join(cleanProfile, "OneDrive")
		}
		if strings.TrimSpace(os.Getenv("OneDriveConsumer")) == "" {
			vars["ONEDRIVECONSUMER"] = filepath.Join(cleanProfile, "OneDrive")
		}
	}
	return vars
}

func expandAndSelectKnownFolderCandidate(
	candidates []string,
	envVars map[string]string,
	isDir func(string) bool,
) string {
	if isDir == nil {
		isDir = func(p string) bool {
			st, err := os.Stat(p)
			return err == nil && st.IsDir()
		}
	}
	for _, raw := range candidates {
		expanded := strings.TrimSpace(expandWindowsWallpaperVars(raw, envVars, os.Getenv))
		if expanded == "" {
			continue
		}
		clean := normalizeWindowsBrowsePath(expanded)
		if clean == "" {
			continue
		}
		if isDir(clean) {
			return clean
		}
	}
	return ""
}

func readRegistryKnownFolderValues(sid string, subKey string, valueNames []string) []string {
	if len(valueNames) == 0 {
		return nil
	}
	k, ok := openUserRegistrySubkey(sid, subKey)
	if !ok {
		return nil
	}
	defer k.Close()
	out := make([]string, 0, len(valueNames))
	for _, name := range valueNames {
		if strings.TrimSpace(name) == "" {
			continue
		}
		if v, _, err := k.GetStringValue(name); err == nil {
			if trimmed := strings.TrimSpace(v); trimmed != "" {
				out = append(out, trimmed)
			}
		}
	}
	return out
}

func resolveWindowsKnownFolder(
	uc windowsUserContext,
	userShellKeys []string,
	legacyShellKey string,
	fallbackSubdir string,
) string {
	candidates := make([]string, 0, len(userShellKeys)+1)
	candidates = append(candidates, readRegistryKnownFolderValues(
		uc.sid,
		`Software\Microsoft\Windows\CurrentVersion\Explorer\User Shell Folders`,
		userShellKeys,
	)...)
	if legacyShellKey != "" {
		candidates = append(candidates, readRegistryKnownFolderValues(
			uc.sid,
			`Software\Microsoft\Windows\CurrentVersion\Explorer\Shell Folders`,
			[]string{legacyShellKey},
		)...)
	}
	envVars := buildWindowsUserEnvVars(uc.profileDir)
	if resolved := expandAndSelectKnownFolderCandidate(candidates, envVars, nil); resolved != "" {
		return resolved
	}
	return resolveWindowsShortcutDir(uc.profileDir, fallbackSubdir)
}

func resolveWindowsShortcutDir(home string, folder string) string {
	if home == "" {
		return ""
	}
	primary := filepath.Join(home, folder)
	if st, err := os.Stat(primary); err == nil && st.IsDir() {
		return primary
	}
	oneDrive := filepath.Join(home, "OneDrive", folder)
	if st, err := os.Stat(oneDrive); err == nil && st.IsDir() {
		return oneDrive
	}
	return ""
}

func isVirtualOrNetworkWindowsDrive(driveType uint32, fsName string) bool {
	if driveType == windows.DRIVE_REMOTE || driveType == windows.DRIVE_CDROM {
		return true
	}
	fs := strings.ToLower(strings.TrimSpace(fsName))
	if fs == "" {
		return false
	}
	for _, marker := range []string{"fuse", "rclone", "winfsp", "dokan", "webdav", "sshfs", "ldqremote", "cifs", "nfs"} {
		if strings.Contains(fs, marker) {
			return true
		}
	}
	return fs == "dav"
}

func enumerateWindowsDrives() []FileEntry {
	mask, err := windows.GetLogicalDrives()
	if err != nil || mask == 0 {
		return nil
	}
	out := make([]FileEntry, 0, 8)
	for i := 0; i < 26; i++ {
		if mask&(1<<uint(i)) == 0 {
			continue
		}
		letter := fmt.Sprintf("%c:", 'A'+i)
		rootPath := letter + `\`
		rootPtr, pErr := windows.UTF16PtrFromString(rootPath)
		if pErr != nil {
			continue
		}
		driveType := windows.GetDriveType(rootPtr)
		if driveType == windows.DRIVE_UNKNOWN || driveType == windows.DRIVE_NO_ROOT_DIR {
			continue
		}

		volBuf := make([]uint16, 260)
		fsBuf := make([]uint16, 64)
		var volLabel, fsName string
		if windows.GetVolumeInformation(rootPtr, &volBuf[0], uint32(len(volBuf)), nil, nil, nil, &fsBuf[0], uint32(len(fsBuf))) == nil {
			volLabel = strings.TrimSpace(windows.UTF16ToString(volBuf))
			fsName = strings.TrimSpace(windows.UTF16ToString(fsBuf))
		}

		var freeAvail, totalBytes, totalFree uint64
		if windows.GetDiskFreeSpaceEx(rootPtr, &freeAvail, &totalBytes, &totalFree) != nil {
			if driveType == windows.DRIVE_CDROM || driveType == windows.DRIVE_REMOVABLE {
				// Empty optical/removable slot; skip unless formatted.
				continue
			}
		}

		displayLabel := driveTypeDisplayName(driveType)
		if volLabel != "" {
			displayLabel = volLabel
		}
		name := fmt.Sprintf("%s (%s)", displayLabel, letter)
		out = append(out, FileEntry{
			Name:       name,
			Path:       rootPath,
			IsDir:      true,
			IsDrive:    true,
			IsVirtual:  isVirtualOrNetworkWindowsDrive(driveType, fsName),
			TotalBytes: totalBytes,
			FreeBytes:  freeAvail,
		})
	}
	return out
}

func driveTypeDisplayName(driveType uint32) string {
	switch driveType {
	case windows.DRIVE_REMOVABLE:
		return "可移动磁盘"
	case windows.DRIVE_FIXED:
		return "本地磁盘"
	case windows.DRIVE_REMOTE:
		return "网络驱动器"
	case windows.DRIVE_CDROM:
		return "光盘驱动器"
	case windows.DRIVE_RAMDISK:
		return "内存磁盘"
	default:
		return "磁盘"
	}
}

func localFileSystemRoots() FileRootsResponse {
	uc := resolveConsoleUserContext()
	home := strings.TrimSpace(uc.profileDir)
	if home == "" {
		home = resolveConsoleUserHomeDir()
	}
	desktop := resolveWindowsKnownFolder(
		uc,
		[]string{"{754AC886-DF64-4CBA-86B5-F7FBF4FBCEF5}", "Desktop"},
		"Desktop",
		"Desktop",
	)
	downloads := resolveWindowsKnownFolder(
		uc,
		[]string{"{7D83EE9B-2244-4E70-B1F5-5393042AF1E4}", "{374DE290-123F-4565-9164-39C4925E467B}"},
		"{374DE290-123F-4565-9164-39C4925E467B}",
		"Downloads",
	)
	documents := resolveWindowsKnownFolder(
		uc,
		[]string{"{F42EE2D3-909F-4907-8871-4C22FC0BF756}", "Personal"},
		"Personal",
		"Documents",
	)
	pictures := resolveWindowsKnownFolder(
		uc,
		[]string{"{0DDD015D-B06C-45D5-8C4C-F59713854639}", "My Pictures"},
		"My Pictures",
		"Pictures",
	)

	defaultDrop := desktop
	if defaultDrop == "" {
		defaultDrop = downloads
	}
	if defaultDrop == "" {
		defaultDrop = home
	}

	roots := make([]FileRoot, 0, 12)
	seenShortcuts := make(map[string]struct{}, 6)
	addShortcut := func(name, p string) {
		clean := normalizeWindowsBrowsePath(p)
		if clean == "" {
			return
		}
		key := strings.ToLower(clean)
		if _, dup := seenShortcuts[key]; dup {
			return
		}
		seenShortcuts[key] = struct{}{}
		roots = append(roots, FileRoot{
			Name: name,
			Path: clean,
			Kind: "shortcut",
		})
	}
	addShortcut("桌面", desktop)
	addShortcut("下载", downloads)
	addShortcut("文档", documents)
	addShortcut("图片", pictures)
	addShortcut("用户目录", home)

	for _, d := range enumerateWindowsDrives() {
		roots = append(roots, FileRoot{
			Name:       d.Name,
			Path:       d.Path,
			Kind:       "drive",
			TotalBytes: d.TotalBytes,
			FreeBytes:  d.FreeBytes,
			IsVirtual:  d.IsVirtual,
		})
	}

	return FileRootsResponse{
		OS:             "windows",
		PathSep:        `\`,
		HomeDir:        home,
		DefaultDropDir: defaultDrop,
		Roots:          roots,
	}
}

func normalizeWindowsBrowsePath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "/" || trimmed == `\` {
		return ""
	}
	trimmed = strings.ReplaceAll(trimmed, "/", `\`)
	if len(trimmed) == 2 && trimmed[1] == ':' && ((trimmed[0] >= 'a' && trimmed[0] <= 'z') || (trimmed[0] >= 'A' && trimmed[0] <= 'Z')) {
		return strings.ToUpper(trimmed[:1]) + `:\`
	}
	cleaned := filepath.Clean(trimmed)
	if len(cleaned) >= 2 && cleaned[1] == ':' && cleaned[0] >= 'a' && cleaned[0] <= 'z' {
		cleaned = strings.ToUpper(cleaned[:1]) + cleaned[1:]
	}
	if len(cleaned) == 2 && cleaned[1] == ':' {
		cleaned += `\`
	}
	return cleaned
}

func isWindowsDriveRoot(cleanPath string) bool {
	return len(cleanPath) == 3 && cleanPath[1] == ':' && cleanPath[2] == '\\'
}

func windowsParentPath(cleanPath string) string {
	if cleanPath == "" || isWindowsDriveRoot(cleanPath) {
		return ""
	}
	parent := filepath.Dir(cleanPath)
	if parent == cleanPath || parent == "." {
		return ""
	}
	return parent
}

func readWinFileAttrs(info fs.FileInfo, name string) (hidden bool, system bool, readOnly bool) {
	if strings.HasPrefix(name, ".") {
		hidden = true
	}
	if info == nil {
		return hidden, false, false
	}
	if attrData, ok := info.Sys().(*syscall.Win32FileAttributeData); ok && attrData != nil {
		attrs := attrData.FileAttributes
		if attrs&syscall.FILE_ATTRIBUTE_HIDDEN != 0 {
			hidden = true
		}
		if attrs&syscall.FILE_ATTRIBUTE_SYSTEM != 0 {
			system = true
		}
		if attrs&syscall.FILE_ATTRIBUTE_READONLY != 0 {
			readOnly = true
		}
	}
	return hidden, system, readOnly
}

func localListDir(rawPath string, showHidden bool) (FileListResponse, error) {
	clean := normalizeWindowsBrowsePath(rawPath)
	if clean == "" {
		return FileListResponse{
			CurrentPath: "",
			ParentPath:  "",
			PathSep:     `\`,
			Entries:     enumerateWindowsDrives(),
		}, nil
	}

	dirEntries, err := os.ReadDir(clean)
	if err != nil {
		if isPermissionError(err) {
			return FileListResponse{
				CurrentPath:      clean,
				ParentPath:       windowsParentPath(clean),
				PathSep:          `\`,
				PermissionDenied: true,
				PermissionHint:   fmt.Sprintf("没有权限访问目录 %s", clean),
			}, nil
		}
		return FileListResponse{}, fmt.Errorf("读取目录失败: %w", err)
	}

	entries := make([]FileEntry, 0, len(dirEntries))
	for _, de := range dirEntries {
		name := de.Name()
		fullPath := filepath.Join(clean, name)
		info, infoErr := de.Info()
		if infoErr != nil {
			// Skip vanished or inaccessible junction entries cleanly.
			continue
		}
		isDir := de.IsDir()
		if !isDir && (info.Mode()&os.ModeSymlink != 0) {
			if targetSt, sErr := os.Stat(fullPath); sErr == nil && targetSt.IsDir() {
				isDir = true
			}
		}
		hidden, sysAttr, readOnly := readWinFileAttrs(info, name)
		if !showHidden && (hidden || sysAttr) {
			continue
		}
		size := info.Size()
		if isDir {
			size = 0
		}
		entries = append(entries, FileEntry{
			Name:      name,
			Path:      fullPath,
			IsDir:     isDir,
			Size:      size,
			ModTimeMs: info.ModTime().UnixMilli(),
			Hidden:    hidden || sysAttr,
			ReadOnly:  readOnly,
		})
	}

	sortFileEntries(entries)
	return FileListResponse{
		CurrentPath: clean,
		ParentPath:  windowsParentPath(clean),
		PathSep:     `\`,
		Entries:     entries,
	}, nil
}

func localStatPath(rawPath string) (FileEntry, error) {
	clean := normalizeWindowsBrowsePath(rawPath)
	if clean == "" {
		return FileEntry{Name: "此电脑", Path: "", IsDir: true, IsDrive: true}, nil
	}
	info, err := os.Stat(clean)
	if err != nil {
		return FileEntry{}, err
	}
	hidden, sysAttr, readOnly := readWinFileAttrs(info, filepath.Base(clean))
	size := info.Size()
	if info.IsDir() {
		size = 0
	}
	return FileEntry{
		Name:      filepath.Base(clean),
		Path:      clean,
		IsDir:     info.IsDir(),
		IsDrive:   isWindowsDriveRoot(clean),
		Size:      size,
		ModTimeMs: info.ModTime().UnixMilli(),
		Hidden:    hidden || sysAttr,
		ReadOnly:  readOnly,
	}, nil
}

func localMkdir(parentOrFullPath string, name string) (FileEntry, error) {
	var target string
	if strings.TrimSpace(name) != "" {
		cleanName, err := validateSingleEntryName(name, true)
		if err != nil {
			return FileEntry{}, err
		}
		parent := normalizeWindowsBrowsePath(parentOrFullPath)
		if parent == "" {
			return FileEntry{}, errors.New("无法在「此电脑」根目录创建文件夹，请先进入具体磁盘")
		}
		target = filepath.Join(parent, cleanName)
	} else {
		target = normalizeWindowsBrowsePath(parentOrFullPath)
		if target == "" || isWindowsDriveRoot(target) {
			return FileEntry{}, errors.New("无效的文件夹路径")
		}
	}

	if _, err := os.Stat(target); err == nil {
		return FileEntry{}, errors.New("同名文件或文件夹已存在")
	}
	if err := os.MkdirAll(target, 0755); err != nil {
		return FileEntry{}, fmt.Errorf("创建文件夹失败: %w", err)
	}
	return localStatPath(target)
}

func localRename(oldPath, newName string) (FileEntry, error) {
	cleanOld := normalizeWindowsBrowsePath(oldPath)
	if cleanOld == "" || isWindowsDriveRoot(cleanOld) {
		return FileEntry{}, errors.New("不支持重命名磁盘驱动器")
	}
	cleanName, err := validateSingleEntryName(newName, true)
	if err != nil {
		return FileEntry{}, err
	}
	parent := filepath.Dir(cleanOld)
	target := filepath.Join(parent, cleanName)
	if strings.EqualFold(cleanOld, target) && cleanOld == target {
		return localStatPath(cleanOld)
	}
	if !strings.EqualFold(cleanOld, target) {
		if _, sErr := os.Stat(target); sErr == nil {
			return FileEntry{}, errors.New("目标名称已存在")
		}
	}
	if err := os.Rename(cleanOld, target); err != nil {
		return FileEntry{}, fmt.Errorf("重命名失败: %w", err)
	}
	return localStatPath(target)
}

func localMovePath(srcPath, dstPath string, overwrite bool) (FileEntry, error) {
	cleanSrc := normalizeWindowsBrowsePath(srcPath)
	cleanDst := normalizeWindowsBrowsePath(dstPath)
	if cleanSrc == "" || isWindowsDriveRoot(cleanSrc) {
		return FileEntry{}, errors.New("不支持移动磁盘驱动器")
	}
	if cleanDst == "" || isWindowsDriveRoot(cleanDst) {
		return FileEntry{}, errors.New("目标路径无效")
	}
	if strings.EqualFold(cleanSrc, cleanDst) && cleanSrc == cleanDst {
		return localStatPath(cleanSrc)
	}
	if !overwrite && !strings.EqualFold(cleanSrc, cleanDst) {
		if _, err := os.Lstat(cleanDst); err == nil {
			return FileEntry{}, errors.New("目标路径已存在")
		}
	}
	if err := os.MkdirAll(filepath.Dir(cleanDst), 0o755); err != nil {
		return FileEntry{}, fmt.Errorf("创建目标父目录失败: %w", err)
	}
	if overwrite && !strings.EqualFold(cleanSrc, cleanDst) {
		if err := replaceFileAtomic(cleanSrc, cleanDst, true); err != nil {
			if rErr := os.Rename(cleanSrc, cleanDst); rErr != nil {
				return FileEntry{}, fmt.Errorf("移动失败: %w", err)
			}
		}
	} else {
		if err := os.Rename(cleanSrc, cleanDst); err != nil {
			return FileEntry{}, fmt.Errorf("移动失败: %w", err)
		}
	}
	return localStatPath(cleanDst)
}

func localTruncatePath(rawPath string, size int64) error {
	clean := normalizeWindowsBrowsePath(rawPath)
	if clean == "" || isWindowsDriveRoot(clean) {
		return errors.New("无效文件路径")
	}
	if size < 0 {
		return errors.New("文件大小不能为负数")
	}
	return os.Truncate(clean, size)
}

func localDeletePaths(paths []string) (int, error) {
	if len(paths) == 0 {
		return 0, nil
	}
	deleted := 0
	var firstErr error
	for _, raw := range paths {
		clean := normalizeWindowsBrowsePath(raw)
		if clean == "" || isWindowsDriveRoot(clean) {
			if firstErr == nil {
				firstErr = fmt.Errorf("拒绝删除根目录 %q", raw)
			}
			continue
		}
		if err := os.RemoveAll(clean); err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("删除 %s 失败: %w", filepath.Base(clean), err)
			}
			continue
		}
		deleted++
	}
	return deleted, firstErr
}

func localWalkPaths(paths []string) (fileWalkResult, error) {
	res := fileWalkResult{}
	seenCount := 0
	for _, raw := range paths {
		clean := normalizeWindowsBrowsePath(raw)
		if clean == "" {
			return fileWalkResult{}, errors.New("不支持直接传输整个「此电脑」虚拟视图")
		}
		if err := walkSingleSourcePath(clean, &res, &seenCount); err != nil {
			return res, err
		}
	}
	return res, nil
}

func replaceFileAtomic(tmpPath, finalPath string, overwrite bool) error {
	if !overwrite {
		if _, err := os.Lstat(finalPath); err == nil {
			return os.ErrExist
		}
		return os.Rename(tmpPath, finalPath)
	}
	srcPtr, err := windows.UTF16PtrFromString(tmpPath)
	if err != nil {
		return err
	}
	dstPtr, err := windows.UTF16PtrFromString(finalPath)
	if err != nil {
		return err
	}
	flags := uint32(windows.MOVEFILE_REPLACE_EXISTING | windows.MOVEFILE_WRITE_THROUGH)
	if err := windows.MoveFileEx(srcPtr, dstPtr, flags); err != nil {
		return err
	}
	return nil
}

// Unused blank import guard if unsafe is only needed on some builds.
var _ = unsafe.Sizeof(0)
