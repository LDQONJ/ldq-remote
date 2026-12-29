//go:build !windows

package tunnel

import (
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
)

func unixDiskUsage(p string) (total, free uint64) {
	if strings.TrimSpace(p) == "" {
		return 0, 0
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(p, &st); err != nil {
		return 0, 0
	}
	if st.Bsize <= 0 {
		return 0, 0
	}
	bsize := uint64(st.Bsize)
	total = uint64(st.Blocks) * bsize
	free = uint64(st.Bavail) * bsize
	if free > total {
		free = total
	}
	return total, free
}

func resolvePrimaryStorageRoot() string {
	if runtime.GOOS == "android" {
		if ext := strings.TrimSpace(os.Getenv("EXTERNAL_STORAGE")); ext != "" {
			return filepath.Clean(ext)
		}
		return "/storage/emulated/0"
	}
	if fallback := resolveDarwinFallbackUserHomeDir(); fallback != "" {
		return fallback
	}
	if fallback := resolveLinuxDesktopUserHomeDir(); fallback != "" {
		return fallback
	}
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		return filepath.Clean(home)
	}
	if u, err := user.Current(); err == nil && u != nil && strings.TrimSpace(u.HomeDir) != "" {
		return filepath.Clean(u.HomeDir)
	}
	return "/"
}

func enumerateAndroidExternalVolumes(primary string) []FileRoot {
	var out []FileRoot
	ents, err := os.ReadDir("/storage")
	if err != nil {
		return out
	}
	for _, de := range ents {
		if !de.IsDir() {
			continue
		}
		name := de.Name()
		if name == "emulated" || name == "self" || name == "enc_emulated" {
			continue
		}
		p := filepath.Join("/storage", name)
		if p == primary {
			continue
		}
		total, free := unixDiskUsage(p)
		out = append(out, FileRoot{
			Name:       "外置存储 (" + name + ")",
			Path:       p,
			Kind:       "drive",
			TotalBytes: total,
			FreeBytes:  free,
		})
	}
	return out
}

func probeDirPermission(path string) (denied bool, hint string) {
	if path == "" {
		return false, ""
	}
	_, err := os.ReadDir(path)
	if err != nil && isPermissionError(err) {
		if runtime.GOOS == "android" {
			return true, "请在安卓端授予「所有文件访问权限」以浏览全盘文件"
		}
		if h := darwinFilePermissionHint(path); h != "" {
			return true, h
		}
		return true, fmt.Sprintf("没有权限访问目录 %s", path)
	}
	return false, ""
}

func localFileSystemRoots() FileRootsResponse {
	osName := runtime.GOOS
	primary := resolvePrimaryStorageRoot()
	denied, hint := probeDirPermission(primary)

	roots := make([]FileRoot, 0, 8)
	var defaultDrop string

	if runtime.GOOS == "android" {
		downloadDir := filepath.Join(primary, "Download")
		if st, err := os.Stat(downloadDir); err == nil && st.IsDir() {
			defaultDrop = downloadDir
		} else {
			defaultDrop = primary
		}
		priTotal, priFree := unixDiskUsage(primary)
		roots = append(roots, FileRoot{
			Name:       "内部存储",
			Path:       primary,
			Kind:       "shortcut",
			TotalBytes: priTotal,
			FreeBytes:  priFree,
		})
		addAndroidSub := func(label, sub string) {
			p := filepath.Join(primary, sub)
			if st, err := os.Stat(p); err == nil && st.IsDir() {
				roots = append(roots, FileRoot{Name: label, Path: p, Kind: "shortcut"})
			}
		}
		addAndroidSub("下载", "Download")
		addAndroidSub("相册", "DCIM")
		addAndroidSub("文档", "Documents")
		addAndroidSub("图片", "Pictures")
		roots = append(roots, enumerateAndroidExternalVolumes(primary)...)
		var rootTotal, rootFree uint64
		if priTotal == 0 {
			rootTotal, rootFree = unixDiskUsage("/")
		}
		roots = append(roots, FileRoot{
			Name:       "根目录 /",
			Path:       "/",
			Kind:       "drive",
			TotalBytes: rootTotal,
			FreeBytes:  rootFree,
		})
	} else {
		dirs := resolveUnixDesktopDirs(primary)
		seenShortcuts := make(map[string]struct{}, 5)
		addShortcut := func(name, p string) {
			clean := strings.TrimSpace(p)
			if clean == "" {
				return
			}
			clean = filepath.Clean(clean)
			if _, dup := seenShortcuts[clean]; dup {
				return
			}
			seenShortcuts[clean] = struct{}{}
			roots = append(roots, FileRoot{Name: name, Path: clean, Kind: "shortcut"})
		}
		if dirs.desktop != "" {
			defaultDrop = dirs.desktop
			addShortcut("桌面", dirs.desktop)
		}
		if dirs.downloads != "" {
			if defaultDrop == "" {
				defaultDrop = dirs.downloads
			}
			addShortcut("下载", dirs.downloads)
		}
		addShortcut("文档", dirs.documents)
		addShortcut("图片", dirs.pictures)
		if defaultDrop == "" {
			defaultDrop = primary
		}
		addShortcut("用户目录", primary)
		statPath := "/"
		if runtime.GOOS == "darwin" && primary != "" {
			statPath = primary
		}
		rootTotal, rootFree := unixDiskUsage(statPath)
		if rootTotal == 0 && statPath != "/" {
			rootTotal, rootFree = unixDiskUsage("/")
		}
		roots = append(roots, FileRoot{
			Name:       "根目录 /",
			Path:       "/",
			Kind:       "drive",
			TotalBytes: rootTotal,
			FreeBytes:  rootFree,
		})
	}

	return FileRootsResponse{
		OS:               osName,
		PathSep:          "/",
		HomeDir:          primary,
		DefaultDropDir:   defaultDrop,
		PermissionDenied: denied,
		PermissionHint:   hint,
		Roots:            roots,
	}
}

func normalizeUnixBrowsePath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	return filepath.Clean(trimmed)
}

func unixParentPath(cleanPath string) string {
	if cleanPath == "" || cleanPath == "/" {
		return ""
	}
	if runtime.GOOS == "android" && cleanPath == resolvePrimaryStorageRoot() {
		// /storage/emulated is blocked by Android FUSE; step up to virtual storage overview.
		return ""
	}
	parent := filepath.Dir(cleanPath)
	if parent == cleanPath || parent == "." {
		return ""
	}
	return parent
}

func virtualRootEntries() []FileEntry {
	roots := localFileSystemRoots()
	out := make([]FileEntry, 0, len(roots.Roots))
	seen := make(map[string]bool)
	for _, r := range roots.Roots {
		if r.Path == "" || seen[r.Path] {
			continue
		}
		if r.Kind != "drive" && r.Path != roots.HomeDir {
			continue
		}
		seen[r.Path] = true
		out = append(out, FileEntry{
			Name:       r.Name,
			Path:       r.Path,
			IsDir:      true,
			IsDrive:    true,
			TotalBytes: r.TotalBytes,
			FreeBytes:  r.FreeBytes,
		})
	}
	return out
}

func localListDir(rawPath string, showHidden bool) (FileListResponse, error) {
	clean := normalizeUnixBrowsePath(rawPath)
	if clean == "" {
		return FileListResponse{
			CurrentPath: "",
			ParentPath:  "",
			PathSep:     "/",
			Entries:     virtualRootEntries(),
		}, nil
	}

	dirEntries, err := os.ReadDir(clean)
	if err != nil {
		if isPermissionError(err) {
			hint := fmt.Sprintf("没有权限访问目录 %s", clean)
			if runtime.GOOS == "android" {
				hint = "请在安卓端授予「所有文件访问权限」以浏览此目录"
			} else if h := darwinFilePermissionHint(clean); h != "" {
				hint = h
			}
			return FileListResponse{
				CurrentPath:      clean,
				ParentPath:       unixParentPath(clean),
				PathSep:          "/",
				PermissionDenied: true,
				PermissionHint:   hint,
			}, nil
		}
		return FileListResponse{}, fmt.Errorf("读取目录失败: %w", err)
	}

	entries := make([]FileEntry, 0, len(dirEntries))
	for _, de := range dirEntries {
		name := de.Name()
		hidden := strings.HasPrefix(name, ".")
		if !showHidden && hidden {
			continue
		}
		fullPath := filepath.Join(clean, name)
		info, infoErr := de.Info()
		if infoErr != nil {
			continue
		}
		isDir := de.IsDir()
		if !isDir && (info.Mode()&os.ModeSymlink != 0) {
			if targetSt, sErr := os.Stat(fullPath); sErr == nil && targetSt.IsDir() {
				isDir = true
			}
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
			Hidden:    hidden,
			ReadOnly:  info.Mode().Perm()&0200 == 0,
		})
	}

	sortFileEntries(entries)
	return FileListResponse{
		CurrentPath: clean,
		ParentPath:  unixParentPath(clean),
		PathSep:     "/",
		Entries:     entries,
	}, nil
}

func localStatPath(rawPath string) (FileEntry, error) {
	clean := normalizeUnixBrowsePath(rawPath)
	if clean == "" {
		return FileEntry{Name: "存储概览", Path: "", IsDir: true, IsDrive: true}, nil
	}
	info, err := os.Stat(clean)
	if err != nil {
		return FileEntry{}, err
	}
	size := info.Size()
	if info.IsDir() {
		size = 0
	}
	name := filepath.Base(clean)
	return FileEntry{
		Name:      name,
		Path:      clean,
		IsDir:     info.IsDir(),
		IsDrive:   clean == "/",
		Size:      size,
		ModTimeMs: info.ModTime().UnixMilli(),
		Hidden:    strings.HasPrefix(name, "."),
		ReadOnly:  info.Mode().Perm()&0200 == 0,
	}, nil
}

func localMkdir(parentOrFullPath string, name string) (FileEntry, error) {
	var target string
	if strings.TrimSpace(name) != "" {
		cleanName, err := validateSingleEntryName(name, false)
		if err != nil {
			return FileEntry{}, err
		}
		parent := normalizeUnixBrowsePath(parentOrFullPath)
		if parent == "" {
			parent = resolvePrimaryStorageRoot()
		}
		target = filepath.Join(parent, cleanName)
	} else {
		target = normalizeUnixBrowsePath(parentOrFullPath)
		if target == "" || target == "/" {
			return FileEntry{}, errors.New("无效的文件夹路径")
		}
	}

	if _, err := os.Stat(target); err == nil {
		return FileEntry{}, errors.New("同名文件或文件夹已存在")
	}
	if err := mkdirAllForLocalWrite(target, 0755); err != nil {
		return FileEntry{}, fmt.Errorf("创建文件夹失败: %w", err)
	}
	return localStatPath(target)
}

func localRename(oldPath, newName string) (FileEntry, error) {
	cleanOld := normalizeUnixBrowsePath(oldPath)
	if cleanOld == "" || cleanOld == "/" || cleanOld == resolvePrimaryStorageRoot() {
		return FileEntry{}, errors.New("不支持重命名根目录")
	}
	cleanName, err := validateSingleEntryName(newName, false)
	if err != nil {
		return FileEntry{}, err
	}
	parent := filepath.Dir(cleanOld)
	target := filepath.Join(parent, cleanName)
	if cleanOld == target {
		return localStatPath(cleanOld)
	}
	if _, sErr := os.Stat(target); sErr == nil {
		return FileEntry{}, errors.New("目标名称已存在")
	}
	if err := os.Rename(cleanOld, target); err != nil {
		return FileEntry{}, fmt.Errorf("重命名失败: %w", err)
	}
	return localStatPath(target)
}

func localMovePath(srcPath, dstPath string, overwrite bool) (FileEntry, error) {
	cleanSrc := normalizeUnixBrowsePath(srcPath)
	cleanDst := normalizeUnixBrowsePath(dstPath)
	primary := resolvePrimaryStorageRoot()
	if cleanSrc == "" || cleanSrc == "/" || cleanSrc == primary || cleanSrc == "/storage" {
		return FileEntry{}, errors.New("不支持移动根目录")
	}
	if cleanDst == "" || cleanDst == "/" || cleanDst == primary || cleanDst == "/storage" {
		return FileEntry{}, errors.New("目标路径无效")
	}
	if cleanSrc == cleanDst {
		return localStatPath(cleanSrc)
	}
	if !overwrite {
		if _, err := os.Lstat(cleanDst); err == nil {
			return FileEntry{}, errors.New("目标路径已存在")
		}
	}
	if err := mkdirAllForLocalWrite(filepath.Dir(cleanDst), 0o755); err != nil {
		return FileEntry{}, fmt.Errorf("创建目标父目录失败: %w", err)
	}
	if err := os.Rename(cleanSrc, cleanDst); err != nil {
		return FileEntry{}, fmt.Errorf("移动失败: %w", err)
	}
	return localStatPath(cleanDst)
}

func localTruncatePath(rawPath string, size int64) error {
	clean := normalizeUnixBrowsePath(rawPath)
	if clean == "" || clean == "/" {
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
	primary := resolvePrimaryStorageRoot()
	deleted := 0
	var firstErr error
	for _, raw := range paths {
		clean := normalizeUnixBrowsePath(raw)
		if clean == "" || clean == "/" || clean == primary || clean == "/storage" {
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
		clean := normalizeUnixBrowsePath(raw)
		if clean == "" {
			return fileWalkResult{}, errors.New("请具体选择要传输的文件或文件夹")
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
	}
	return os.Rename(tmpPath, finalPath)
}
