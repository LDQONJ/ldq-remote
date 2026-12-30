package winupdate

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

const (
	AppID                     = "{6F5A2E4C-9E3B-4B4A-9A91-2B7F8D6A4C10}"
	UninstallRegSubkey        = `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\` + AppID + `_is1`
	LegacyInnoUninstallExe    = "unins000.exe"
	LegacyInnoUninstallDat    = "unins000.dat"
	UninstallerExeName        = "ldq-uninstall.exe"
	DesktopExeName            = "ldq-remote.exe"
	ServiceExeName            = "ldq-remote-service.exe"
	TermHostExeName           = "ldq-term-host.exe"
	TermViewerExeName         = "ldq-term-viewer.exe"
	StreamerExeName           = "ldq-remote-streamer.exe"
	ViewerExeName             = "ldq-remote-viewer.exe"
	ServiceName               = "LdqRemoteService"
	LegacyServiceName         = "LdqTunnelService"
	AutostartRegPath          = `SOFTWARE\Microsoft\Windows\CurrentVersion\Run`
	AutostartValueName        = "LdqRemoteDesktop"
	SystemEnvRegPath          = `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`
	SystemPathValueName       = "Path"
	AppDisplayName            = "LDQ远程"
	AppPublisher              = "LDQ"
	VddExitRebootRequired     = 3010
	InstallerLogFileName      = "installer.log"
	PortableUpdateTempPrefix  = "ldq-remote-update-"
	DefaultInstallFolderName  = "LDQ Remote"
	MaxStagingFileExtractSize = 512 << 20
)

// CLIOptions represents normalized installer / uninstaller command-line flags.
// It accepts both native flags (/silent, /uninstall, /dir=...) and legacy Inno Setup
// silent flags (/SP-, /VERYSILENT, /SUPPRESSMSGBOXES, /NORESTART) so older clients
// can launch the new installer seamlessly.
type CLIOptions struct {
	Silent           bool
	SuppressMsgBoxes bool
	NoRestart        bool
	Uninstall        bool
	RemoveUserData   bool
	RemoveVDD        bool
	DesktopIcon      bool
	DesktopIconSet   bool
	Autostart        bool
	AutostartSet     bool
	AddToPath        bool
	AddToPathSet     bool
	InstallVBCable   bool
	VBCableOnly      bool
	VBCableStatus    bool
	Minimized        bool
	InstallDir       string
}

func crossPlatformBase(p string) string {
	return path.Base(strings.ReplaceAll(p, `\`, "/"))
}

func ParseCLIOptions(args []string, exeName string) CLIOptions {
	var opts CLIOptions
	lowerExe := strings.ToLower(crossPlatformBase(strings.TrimSpace(exeName)))
	if lowerExe == UninstallerExeName || strings.HasPrefix(lowerExe, "ldq-uninstall") {
		opts.Uninstall = true
	}

	for i := 0; i < len(args); i++ {
		raw := strings.TrimSpace(args[i])
		if raw == "" {
			continue
		}
		norm := raw
		if strings.HasPrefix(norm, "--") {
			norm = "/" + norm[2:]
		} else if strings.HasPrefix(norm, "-") && !strings.EqualFold(norm, "-minimized") {
			norm = "/" + norm[1:]
		}
		lower := strings.ToLower(norm)
		switch {
		case lower == "/silent" || lower == "/verysilent" || lower == "/s" || lower == "/q":
			opts.Silent = true
		case lower == "/sp-":
			// Legacy Inno Setup compatibility flag.
		case lower == "/suppressmsgboxes":
			opts.SuppressMsgBoxes = true
		case lower == "/norestart":
			opts.NoRestart = true
		case lower == "/uninstall" || lower == "/remove":
			opts.Uninstall = true
		case lower == "/remove-data" || lower == "/purge-data":
			opts.RemoveUserData = true
		case lower == "/remove-vdd":
			opts.RemoveVDD = true
		case lower == "/desktop-icon" || lower == "/desktopicon=1" || lower == "/desktopicon=true":
			opts.DesktopIcon = true
			opts.DesktopIconSet = true
		case lower == "/no-desktop-icon" || lower == "/desktopicon=0" || lower == "/desktopicon=false":
			opts.DesktopIcon = false
			opts.DesktopIconSet = true
		case lower == "/autostart" || lower == "/autostart=1" || lower == "/autostart=true":
			opts.Autostart = true
			opts.AutostartSet = true
		case lower == "/no-autostart" || lower == "/autostart=0" || lower == "/autostart=false":
			opts.Autostart = false
			opts.AutostartSet = true
		case lower == "/add-to-path" || lower == "/addtopath=1" || lower == "/addtopath=true":
			opts.AddToPath = true
			opts.AddToPathSet = true
		case lower == "/no-add-to-path" || lower == "/addtopath=0" || lower == "/addtopath=false":
			opts.AddToPath = false
			opts.AddToPathSet = true
		case lower == "/install-vbcable" || lower == "/vbcable":
			opts.InstallVBCable = true
		case lower == "/vbcable-only":
			opts.VBCableOnly = true
		case lower == "/vbcable-status":
			opts.VBCableStatus = true
		case lower == "/minimized" || lower == "-minimized" || lower == "/ldq-minimized":
			opts.Minimized = true
		case strings.HasPrefix(lower, "/dir="):
			val := strings.TrimSpace(norm[len("/dir="):])
			opts.InstallDir = strings.Trim(val, `"`)
		case lower == "/dir" && i+1 < len(args):
			i++
			opts.InstallDir = strings.Trim(strings.TrimSpace(args[i]), `"`)
		}
	}
	return opts
}

func normalizeWinPathEntry(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.Trim(s, `"`)
	s = strings.ReplaceAll(s, "/", `\`)
	s = strings.TrimRight(s, `\`)
	return strings.ToLower(s)
}

// AddDirToPathValue appends dir to a semicolon-separated PATH string if not already present,
// preserving existing entries (including unexpanded %VAR% tokens) verbatim.
func AddDirToPathValue(current, dir string) (string, bool) {
	cleanDir := strings.TrimRight(strings.TrimSpace(dir), `\/`)
	targetNorm := normalizeWinPathEntry(cleanDir)
	if targetNorm == "" {
		return current, false
	}
	parts := strings.Split(current, ";")
	kept := make([]string, 0, len(parts)+1)
	for _, p := range parts {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" {
			continue
		}
		if normalizeWinPathEntry(trimmed) == targetNorm {
			return current, false
		}
		kept = append(kept, trimmed)
	}
	kept = append(kept, cleanDir)
	return strings.Join(kept, ";"), true
}

// RemoveDirFromPathValue removes all entries matching dir (case-insensitive, ignoring trailing
// slashes) from a semicolon-separated PATH string while keeping other entries verbatim.
func RemoveDirFromPathValue(current, dir string) (string, bool) {
	targetNorm := normalizeWinPathEntry(dir)
	if targetNorm == "" || strings.TrimSpace(current) == "" {
		return current, false
	}
	parts := strings.Split(current, ";")
	kept := make([]string, 0, len(parts))
	changed := false
	for _, p := range parts {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" {
			continue
		}
		if normalizeWinPathEntry(trimmed) == targetNorm {
			changed = true
			continue
		}
		kept = append(kept, trimmed)
	}
	if !changed {
		return current, false
	}
	return strings.Join(kept, ";"), true
}

// CleanRelInstallPath validates and normalizes a relative archive/install path.
// It rejects empty paths, absolute paths, drive-letter prefixes, and traversal segments.
func CleanRelInstallPath(raw string) (string, error) {
	s := strings.TrimSpace(strings.ReplaceAll(raw, `\`, "/"))
	if s == "" || s == "." {
		return "", errors.New("空的相对路径")
	}
	if strings.HasPrefix(s, "/") || strings.Contains(s, ":") || strings.ContainsRune(s, 0) {
		return "", fmt.Errorf("非法安装路径: %q", raw)
	}
	parts := strings.Split(s, "/")
	cleaned := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "" || p == "." {
			continue
		}
		if p == ".." {
			return "", fmt.Errorf("安装路径包含越界片段: %q", raw)
		}
		cleaned = append(cleaned, p)
	}
	if len(cleaned) == 0 {
		return "", fmt.Errorf("无效安装路径: %q", raw)
	}
	return filepath.FromSlash(strings.Join(cleaned, "/")), nil
}

// ExtractExePathFromCommandLine extracts the executable path from a Windows service ImagePath
// or Run registry command line.
func ExtractExePathFromCommandLine(rawCmd string) string {
	s := strings.TrimSpace(rawCmd)
	if s == "" {
		return ""
	}
	if s[0] == '"' {
		rest := s[1:]
		if idx := strings.IndexByte(rest, '"'); idx > 0 {
			return strings.TrimSpace(rest[:idx])
		}
		return strings.TrimSpace(rest)
	}
	lower := strings.ToLower(s)
	searchFrom := 0
	for searchFrom < len(lower) {
		relIdx := strings.Index(lower[searchFrom:], ".exe")
		if relIdx < 0 {
			break
		}
		idx := searchFrom + relIdx
		end := idx + 4
		if end == len(s) {
			return s
		}
		ch := s[end]
		if ch == ' ' || ch == '\t' {
			return strings.TrimSpace(s[:end])
		}
		searchFrom = end
	}
	return s
}

// ExtractStateDirFromServiceImagePath parses -state-dir=... from a service command line.
func ExtractStateDirFromServiceImagePath(rawCmd string) string {
	lower := strings.ToLower(rawCmd)
	flagIdx := strings.Index(lower, "-state-dir=")
	if flagIdx < 0 {
		return ""
	}
	rest := strings.TrimSpace(rawCmd[flagIdx+len("-state-dir="):])
	if rest == "" {
		return ""
	}
	if rest[0] == '"' {
		rest = rest[1:]
		if quoteIdx := strings.IndexByte(rest, '"'); quoteIdx > 0 {
			return strings.TrimSpace(rest[:quoteIdx])
		}
		return strings.TrimSpace(rest)
	}
	if sp := strings.IndexAny(rest, " \t"); sp > 0 {
		return strings.TrimSpace(rest[:sp])
	}
	return rest
}

// IsSafeLdqDataDir guards recursive deletion during uninstall user-data purge.
func IsSafeLdqDataDir(dirPath string) bool {
	clean := strings.TrimRight(strings.TrimSpace(dirPath), `\/`)
	if len(clean) < 8 {
		return false
	}
	lowerName := strings.ToLower(crossPlatformBase(clean))
	return lowerName == "ldq-remote" ||
		lowerName == "ldq-tunnel" ||
		lowerName == "ldq-remote.exe" ||
		lowerName == "ldq-tunnel.exe"
}

// FileSHA256Hex computes the lowercase hex SHA-256 digest and byte size of a file.
func FileSHA256Hex(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// SwapOps provides injectable filesystem primitives for unit-testing atomic swap & rollback.
type SwapOps struct {
	Stat     func(path string) (os.FileInfo, error)
	MkdirAll func(path string, perm os.FileMode) error
	Rename   func(oldPath, newPath string) error
	Remove   func(path string) error
	ClearRO  func(path string)
	Sleep    func(d time.Duration)
	Log      func(msg string)
}

func defaultSwapOps() SwapOps {
	return SwapOps{
		Stat:     os.Stat,
		MkdirAll: os.MkdirAll,
		Rename:   os.Rename,
		Remove:   os.Remove,
		ClearRO:  clearReadOnlyBestEffort,
		Sleep:    time.Sleep,
		Log:      func(string) {},
	}
}

// SwapResult records which files were replaced so callers can roll back later if post-install fails.
type SwapResult struct {
	BackedUp []string
	Placed   []string
}

// SwapFilesWithRollback atomically moves existing target files into backupDir and moves staged
// files from stagingDir into appDir. If any step fails, all completed moves are rolled back in
// reverse order. extraBackupOnly contains optional legacy files (such as unins000.exe) to move
// out of appDir transactionally without replacing them.
//
// Because Windows typically allows renaming an existing executable/DLL on the same volume even
// when a system service such as PcaSvc holds a read-only handle, this avoids Restart Manager
// prompts completely.
func SwapFilesWithRollback(
	appDir, stagingDir, backupDir string,
	relPaths []string,
	extraBackupOnly []string,
	maxRetries int,
	retryDelay time.Duration,
	ops SwapOps,
) (SwapResult, error) {
	def := defaultSwapOps()
	if ops.Stat == nil {
		ops.Stat = def.Stat
	}
	if ops.MkdirAll == nil {
		ops.MkdirAll = def.MkdirAll
	}
	if ops.Rename == nil {
		ops.Rename = def.Rename
	}
	if ops.Remove == nil {
		ops.Remove = def.Remove
	}
	if ops.ClearRO == nil {
		ops.ClearRO = def.ClearRO
	}
	if ops.Sleep == nil {
		ops.Sleep = def.Sleep
	}
	if ops.Log == nil {
		ops.Log = def.Log
	}
	if maxRetries <= 0 {
		maxRetries = 1
	}

	var res SwapResult
	tryRename := func(src, dst string) error {
		var lastErr error
		for attempt := 0; attempt < maxRetries; attempt++ {
			if attempt > 0 {
				ops.ClearRO(src)
				ops.Sleep(retryDelay)
			}
			lastErr = ops.Rename(src, dst)
			if lastErr == nil {
				return nil
			}
		}
		return lastErr
	}

	rollbackNow := func() {
		RollbackSwappedFiles(appDir, stagingDir, backupDir, res, ops)
	}

	// Validate all relative paths up front before touching appDir.
	cleanRels := make([]string, 0, len(relPaths))
	for _, raw := range relPaths {
		rel, err := CleanRelInstallPath(raw)
		if err != nil {
			return res, err
		}
		cleanRels = append(cleanRels, rel)
	}
	cleanExtras := make([]string, 0, len(extraBackupOnly))
	for _, raw := range extraBackupOnly {
		rel, err := CleanRelInstallPath(raw)
		if err != nil {
			return res, err
		}
		cleanExtras = append(cleanExtras, rel)
	}

	if err := ops.MkdirAll(appDir, 0o755); err != nil {
		return res, fmt.Errorf("创建安装目录失败: %w", err)
	}
	if err := ops.MkdirAll(backupDir, 0o755); err != nil {
		return res, fmt.Errorf("创建回滚备份目录失败: %w", err)
	}

	// Phase 1: move existing target files (and legacy extras) into backupDir.
	backupSet := make([]string, 0, len(cleanRels)+len(cleanExtras))
	backupSet = append(backupSet, cleanRels...)
	backupSet = append(backupSet, cleanExtras...)
	for _, rel := range backupSet {
		dst := filepath.Join(appDir, rel)
		if _, err := ops.Stat(dst); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			rollbackNow()
			return res, fmt.Errorf("检查现有文件失败 (%s): %w", rel, err)
		}
		ops.ClearRO(dst)
		bak := filepath.Join(backupDir, rel)
		if err := ops.MkdirAll(filepath.Dir(bak), 0o755); err != nil {
			rollbackNow()
			return res, fmt.Errorf("创建备份子目录失败 (%s): %w", rel, err)
		}
		if err := tryRename(dst, bak); err != nil {
			rollbackNow()
			return res, fmt.Errorf("无法移走被占用文件 %s: %w", rel, err)
		}
		res.BackedUp = append(res.BackedUp, rel)
	}

	// Phase 2: move staged new files into appDir.
	for _, rel := range cleanRels {
		src := filepath.Join(stagingDir, rel)
		dst := filepath.Join(appDir, rel)
		if err := ops.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			rollbackNow()
			return res, fmt.Errorf("创建目标子目录失败 (%s): %w", rel, err)
		}
		if err := tryRename(src, dst); err != nil {
			rollbackNow()
			return res, fmt.Errorf("写入新文件失败 (%s): %w", rel, err)
		}
		res.Placed = append(res.Placed, rel)
	}

	return res, nil
}

// RollbackSwappedFiles restores every backed-up file and removes or moves back placed files.
func RollbackSwappedFiles(appDir, stagingDir, backupDir string, res SwapResult, ops SwapOps) {
	def := defaultSwapOps()
	if ops.MkdirAll == nil {
		ops.MkdirAll = def.MkdirAll
	}
	if ops.Rename == nil {
		ops.Rename = def.Rename
	}
	if ops.Remove == nil {
		ops.Remove = def.Remove
	}
	if ops.ClearRO == nil {
		ops.ClearRO = def.ClearRO
	}
	if ops.Sleep == nil {
		ops.Sleep = def.Sleep
	}
	if ops.Log == nil {
		ops.Log = def.Log
	}

	for i := len(res.Placed) - 1; i >= 0; i-- {
		rel := res.Placed[i]
		dst := filepath.Join(appDir, rel)
		stg := filepath.Join(stagingDir, rel)
		ops.ClearRO(dst)
		_ = ops.MkdirAll(filepath.Dir(stg), 0o755)
		if err := ops.Rename(dst, stg); err != nil {
			if rmErr := ops.Remove(dst); rmErr != nil {
				ops.Log(fmt.Sprintf("回滚清理新文件失败 %s: %v", rel, rmErr))
			}
		}
	}
	for i := len(res.BackedUp) - 1; i >= 0; i-- {
		rel := res.BackedUp[i]
		bak := filepath.Join(backupDir, rel)
		dst := filepath.Join(appDir, rel)
		_ = ops.MkdirAll(filepath.Dir(dst), 0o755)
		var lastErr error
		for attempt := 0; attempt < 10; attempt++ {
			if attempt > 0 {
				ops.ClearRO(bak)
				ops.Sleep(150 * time.Millisecond)
			}
			lastErr = ops.Rename(bak, dst)
			if lastErr == nil {
				break
			}
		}
		if lastErr != nil {
			ops.Log(fmt.Sprintf("回滚恢复旧文件失败 %s: %v", rel, lastErr))
		}
	}
}

// ProgressUpdate reports background installer/uninstaller state to the UI thread or log.
type ProgressUpdate struct {
	Stage         string
	Detail        string
	Percent       int
	CutoverActive bool
	Done          bool
	NeedsRestart  bool
	Warning       string
	Err           error
	LogPath       string
}

// PortableUpdateConfig configures the replacement engine for portable .zip updates.
type PortableUpdateConfig struct {
	StagingDir string
	AppDir     string
	WaitPID    int
	Minimized  bool
	LogPath    string
}

// CollectRegularFiles returns sorted relative paths of all regular files under rootDir.
func CollectRegularFiles(rootDir string) ([]string, error) {
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return nil, err
	}
	var out []string
	err = filepath.WalkDir(absRoot, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(absRoot, path)
		if err != nil {
			return err
		}
		cleanRel, err := CleanRelInstallPath(rel)
		if err != nil {
			return err
		}
		out = append(out, cleanRel)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
