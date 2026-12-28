//go:build !windows

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"

	tunnel "com.ldq/ldq-tunnel"
)

const darwinDesktopAutostartLabel = "com.ldq.remote.desktop"

func IsProcessElevated() bool {
	return os.Geteuid() == 0
}

func findFirstBinaryCandidate(candidates []string) string {
	for _, p := range candidates {
		abs, err := filepath.Abs(p)
		if err != nil {
			continue
		}
		if st, err := os.Stat(abs); err == nil && !st.IsDir() {
			return abs
		}
	}
	return ""
}

func appendBinaryCandidates(dst []string, dirs []string, names []string) []string {
	for _, dir := range dirs {
		for _, name := range names {
			if name != "" {
				dst = append(dst, filepath.Join(dir, name))
			}
		}
	}
	return dst
}

func resolveDarwinBundleHelperPath(baseDir, binaryName string) string {
	cleanBase := filepath.Clean(strings.TrimSpace(baseDir))
	cleanName := strings.TrimSpace(binaryName)
	if cleanBase == "" || cleanBase == "." || cleanName == "" {
		return ""
	}
	var candidates []string
	if strings.EqualFold(filepath.Base(cleanBase), "MacOS") {
		candidates = append(candidates, filepath.Join(filepath.Dir(cleanBase), "Helpers", cleanName))
	}
	candidates = append(candidates, filepath.Join(cleanBase, cleanName))
	for _, cand := range candidates {
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			return cand
		}
	}
	return ""
}

func walkUpDarwinMainBundleMacOSDir(start string) string {
	cur := filepath.Clean(strings.TrimSpace(start))
	if cur == "" || cur == "." {
		return ""
	}
	for i := 0; i < 10; i++ {
		if strings.EqualFold(filepath.Base(cur), "MacOS") &&
			strings.EqualFold(filepath.Base(filepath.Dir(cur)), "Contents") &&
			strings.HasSuffix(strings.ToLower(filepath.Base(filepath.Dir(filepath.Dir(cur)))), ".app") {
			if st, err := os.Stat(filepath.Join(cur, "ldq-remote")); err == nil && !st.IsDir() {
				return cur
			}
		}
		if strings.HasSuffix(strings.ToLower(filepath.Base(cur)), ".app") {
			macDir := filepath.Join(cur, "Contents", "MacOS")
			if st, err := os.Stat(filepath.Join(macDir, "ldq-remote")); err == nil && !st.IsDir() {
				return macDir
			}
		}
		parent := filepath.Dir(cur)
		if parent == cur || parent == "" {
			break
		}
		cur = parent
	}
	return ""
}

func resolveDarwinMainBundleMacOSDir(path string) string {
	clean := filepath.Clean(strings.TrimSpace(path))
	if clean == "" || clean == "." {
		return ""
	}
	if hit := walkUpDarwinMainBundleMacOSDir(clean); hit != "" {
		return hit
	}
	if resolved, err := filepath.EvalSymlinks(clean); err == nil && strings.TrimSpace(resolved) != "" {
		return walkUpDarwinMainBundleMacOSDir(resolved)
	}
	return ""
}

func appendDistBinaryCandidates(dst []string, names []string) []string {
	platformDir := runtime.GOOS + "-" + runtime.GOARCH
	stageDir := filepath.Join("build", "stage", platformDir)
	archDir := filepath.Join("dist", platformDir)
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		dst = appendBinaryCandidates(dst, []string{
			filepath.Join(dir, "..", "Helpers", tunnel.DarwinServiceHelperAppName, "Contents", "MacOS"),
			filepath.Join(dir, "..", "Helpers"),
			dir,
			filepath.Join(dir, "..", "Resources"),
			filepath.Join(dir, stageDir),
			filepath.Join(dir, "..", "..", stageDir),
			filepath.Join(dir, archDir),
			filepath.Join(dir, "..", "..", archDir),
			filepath.Join(dir, "..", "ldq-remote-service"),
		}, names)
	}
	if wd, err := os.Getwd(); err == nil {
		dst = appendBinaryCandidates(dst, []string{
			wd,
			filepath.Join(wd, stageDir),
			filepath.Join(wd, "..", "..", stageDir),
			filepath.Join(wd, archDir),
			filepath.Join(wd, "..", "..", archDir),
			filepath.Join(wd, "dist"),
		}, names)
	}
	return dst
}

func FindTunnelBinaryPath() string {
	platformDir := runtime.GOOS + "-" + runtime.GOARCH
	names := []string{
		"ldq-remote-service-" + platformDir,
		"ldq-remote-service",
		"ldq-tunnel-" + platformDir,
		"ldq-tunnel",
	}
	return findFirstBinaryCandidate(appendDistBinaryCandidates(make([]string, 0, 24), names))
}

func FindViewerBinaryPath() string {
	platformDir := runtime.GOOS + "-" + runtime.GOARCH
	names := []string{
		"ldq-remote-viewer-" + platformDir,
		"ldq-remote-viewer",
		"ldq-viewer-" + platformDir,
		"ldq-viewer",
	}
	return findFirstBinaryCandidate(appendDistBinaryCandidates(make([]string, 0, 24), names))
}

func shellQuotePOSIX(arg string) string {
	return "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
}

func appleScriptDoubleQuotedLiteral(raw string) string {
	var b strings.Builder
	b.Grow(len(raw) + 8)
	for i := 0; i < len(raw); i++ {
		switch raw[i] {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		default:
			b.WriteByte(raw[i])
		}
	}
	return `"` + b.String() + `"`
}

func currentHostUserShortName() string {
	if u, err := user.Current(); err == nil && u != nil && strings.TrimSpace(u.Username) != "" {
		return strings.TrimSpace(u.Username)
	}
	return strings.TrimSpace(os.Getenv("USER"))
}

func classifyLinuxPkexecError(exitCode int, rawOutput string, err error) error {
	trimmed := strings.TrimSpace(rawOutput)
	lower := strings.ToLower(trimmed)
	if exitCode == 126 || exitCode == 127 ||
		strings.Contains(lower, "dismissed") ||
		strings.Contains(lower, "not authorized") ||
		strings.Contains(lower, "cancelled") ||
		strings.Contains(lower, "canceled") {
		return errors.New("已取消管理员密码授权")
	}
	if trimmed != "" {
		return fmt.Errorf("%s: %w", trimmed, err)
	}
	return err
}

func RunElevatedCommand(exePath string, args []string) (int, error) {
	if strings.TrimSpace(exePath) == "" {
		return -1, fmt.Errorf("未找到 ldq-remote-service，请确保与控制台位于同目录")
	}
	if runtime.GOOS == "darwin" && os.Geteuid() != 0 {
		parts := make([]string, 0, len(args)+1)
		parts = append(parts, shellQuotePOSIX(exePath))
		for _, a := range args {
			parts = append(parts, shellQuotePOSIX(a))
		}
		shellCmd := strings.Join(parts, " ")
		script := fmt.Sprintf("do shell script %s with administrator privileges", appleScriptDoubleQuotedLiteral(shellCmd))
		cmd := exec.Command("/usr/bin/osascript", "-e", script)
		out, err := cmd.CombinedOutput()
		if err != nil {
			exitCode := -1
			if cmd.ProcessState != nil {
				exitCode = cmd.ProcessState.ExitCode()
			}
			trimmed := strings.TrimSpace(string(out))
			if strings.Contains(trimmed, "-128") || strings.Contains(strings.ToLower(trimmed), "user canceled") {
				return exitCode, errors.New("已取消管理员密码授权")
			}
			if trimmed != "" {
				return exitCode, fmt.Errorf("%s: %w", trimmed, err)
			}
			return exitCode, err
		}
		return 0, nil
	}
	if runtime.GOOS == "linux" && os.Geteuid() != 0 {
		pkexecPath, lkErr := exec.LookPath("pkexec")
		if lkErr != nil || strings.TrimSpace(pkexecPath) == "" {
			return -1, errors.New("未找到图形提权工具 pkexec，请使用 sudo ldq-remote-service service install 配置系统级服务")
		}
		pkArgs := make([]string, 0, len(args)+1)
		pkArgs = append(pkArgs, exePath)
		pkArgs = append(pkArgs, args...)
		cmd := exec.Command(pkexecPath, pkArgs...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			exitCode := -1
			if cmd.ProcessState != nil {
				exitCode = cmd.ProcessState.ExitCode()
			}
			return exitCode, classifyLinuxPkexecError(exitCode, string(out), err)
		}
		return 0, nil
	}

	cmd := exec.Command(exePath, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		exitCode := -1
		if cmd.ProcessState != nil {
			exitCode = cmd.ProcessState.ExitCode()
		}
		trimmed := strings.TrimSpace(string(out))
		if trimmed != "" {
			return exitCode, fmt.Errorf("%s: %w", trimmed, err)
		}
		return exitCode, err
	}
	return 0, nil
}

func desktopAutostartPlistPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return "", errors.New("无法定位用户主目录")
	}
	return filepath.Join(home, "Library", "LaunchAgents", darwinDesktopAutostartLabel+".plist"), nil
}

func resolveDesktopExecutablePath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if resolved, rErr := filepath.EvalSymlinks(exe); rErr == nil && strings.TrimSpace(resolved) != "" {
		exe = resolved
	}
	if abs, aErr := filepath.Abs(exe); aErr == nil && strings.TrimSpace(abs) != "" {
		exe = abs
	}
	return exe, nil
}

func renderDesktopAutostartPlistBytes(exePath string) ([]byte, error) {
	return tunnel.RenderLaunchAgentPlistWithOptions(tunnel.LaunchAgentOptions{
		Label:                       darwinDesktopAutostartLabel,
		ExePath:                     exePath,
		Args:                        []string{"-minimized"},
		RunAtLoad:                   true,
		KeepAlive:                   false,
		LimitLoadToSessionType:      "Aqua",
		AssociatedBundleIdentifiers: []string{tunnel.DarwinDesktopBundleID},
	})
}

func writeFileAtomic0644(path string, data []byte) error {
	if mkErr := os.MkdirAll(filepath.Dir(path), 0o755); mkErr != nil {
		return mkErr
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return os.WriteFile(path, data, 0o644)
	}
	return nil
}

func linuxAutostartDesktopPath() (string, error) {
	cfgDir, err := os.UserConfigDir()
	if err != nil || strings.TrimSpace(cfgDir) == "" {
		home, hErr := os.UserHomeDir()
		if hErr != nil || strings.TrimSpace(home) == "" {
			return "", errors.New("无法定位用户配置目录")
		}
		cfgDir = filepath.Join(home, ".config")
	}
	return filepath.Join(cfgDir, "autostart", "ldq-remote.desktop"), nil
}

func renderLinuxAutostartDesktop(exePath string) []byte {
	quoted := strings.ReplaceAll(exePath, `"`, `\"`)
	content := fmt.Sprintf(`[Desktop Entry]
Type=Application
Name=LDQ Remote
Comment=LDQ 跨平台远程桌面
Exec="%s" -minimized
Terminal=false
X-GNOME-Autostart-enabled=true
StartupWMClass=ldq-remote
`, quoted)
	return []byte(content)
}

func GetAutostartEnabled() (bool, error) {
	if runtime.GOOS == "linux" {
		p, err := linuxAutostartDesktopPath()
		if err != nil {
			return false, nil
		}
		raw, rErr := os.ReadFile(p)
		if rErr != nil {
			return false, nil
		}
		for _, line := range strings.Split(string(raw), "\n") {
			t := strings.TrimSpace(strings.ToLower(line))
			if t == "hidden=true" || t == "x-gnome-autostart-enabled=false" {
				return false, nil
			}
		}
		return true, nil
	}
	if runtime.GOOS != "darwin" {
		return false, nil
	}
	plistPath, err := desktopAutostartPlistPath()
	if err != nil {
		return false, nil
	}
	if _, statErr := os.Stat(plistPath); statErr != nil {
		return false, nil
	}
	if tunnel.IsLaunchdJobDisabled(darwinDesktopAutostartLabel) {
		return false, nil
	}
	return true, nil
}

func SetAutostartEnabled(enabled bool) error {
	if runtime.GOOS == "linux" {
		p, err := linuxAutostartDesktopPath()
		if err != nil {
			return err
		}
		if !enabled {
			if rmErr := os.Remove(p); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
				return rmErr
			}
			return nil
		}
		exe, err := resolveDesktopExecutablePath()
		if err != nil {
			return err
		}
		return writeFileAtomic0644(p, renderLinuxAutostartDesktop(exe))
	}
	if runtime.GOOS != "darwin" {
		return errors.New("当前系统暂不支持开机自启配置")
	}
	plistPath, err := desktopAutostartPlistPath()
	if err != nil {
		return err
	}
	if !enabled {
		_ = tunnel.BootoutLaunchdAgentIfNotSelf(darwinDesktopAutostartLabel, os.Getpid())
		if rmErr := os.Remove(plistPath); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			return rmErr
		}
		return nil
	}
	exe, err := resolveDesktopExecutablePath()
	if err != nil {
		return err
	}
	data, err := renderDesktopAutostartPlistBytes(exe)
	if err != nil {
		return err
	}
	if wErr := writeFileAtomic0644(plistPath, data); wErr != nil {
		return wErr
	}
	_ = tunnel.EnableLaunchdAgent(darwinDesktopAutostartLabel)
	_ = tunnel.BootoutLaunchdAgentIfNotSelf(darwinDesktopAutostartLabel, os.Getpid())
	return nil
}

// EnsureDesktopAutostartPlistSynced repairs legacy KeepAlive=true or moved-bundle desktop plists cleanly.
func EnsureDesktopAutostartPlistSynced() {
	if runtime.GOOS != "darwin" {
		return
	}
	plistPath, err := desktopAutostartPlistPath()
	if err != nil {
		return
	}
	raw, err := os.ReadFile(plistPath)
	if err != nil {
		return
	}
	if tunnel.IsLaunchdJobDisabled(darwinDesktopAutostartLabel) {
		return
	}
	exe, err := resolveDesktopExecutablePath()
	if err != nil || strings.TrimSpace(exe) == "" {
		return
	}
	meta, pErr := tunnel.ParseLaunchAgentPlistFull(raw)
	needsUpdate := pErr != nil ||
		!meta.HasKeepAlive || meta.KeepAlive ||
		!meta.HasRunAtLoad || !meta.RunAtLoad ||
		meta.LimitLoadToSessionType != "Aqua" ||
		len(meta.ProgramArgs) == 0 ||
		meta.ProgramArgs[0] != exe ||
		!hasMinimizedArg(meta.ProgramArgs[1:])
	if !needsUpdate {
		return
	}
	if data, rErr := renderDesktopAutostartPlistBytes(exe); rErr == nil {
		_ = writeFileAtomic0644(plistPath, data)
	}
}

func resolveDarwinAquaAgentExecutable() string {
	if desktopExe, err := resolveDesktopExecutablePath(); err == nil && strings.TrimSpace(desktopExe) != "" {
		cleanDesktop := filepath.Clean(desktopExe)
		if filepath.Base(cleanDesktop) == "ldq-remote" && strings.EqualFold(filepath.Base(filepath.Dir(cleanDesktop)), "MacOS") {
			if st, stErr := os.Stat(cleanDesktop); stErr == nil && !st.IsDir() {
				return cleanDesktop
			}
		}
	}
	const canonicalAppDesktop = "/Applications/LDQ远程.app/Contents/MacOS/ldq-remote"
	if st, err := os.Stat(canonicalAppDesktop); err == nil && !st.IsDir() {
		return canonicalAppDesktop
	}
	return FindTunnelBinaryPath()
}

// EnsureDarwinAquaAgentPlistSynced keeps ~/Library/LaunchAgents/com.ldq.remote.agent.plist
// pointing to the active LDQ远程.app bundle executable once system daemon mode is enabled.
func EnsureDarwinAquaAgentPlistSynced() {
	if runtime.GOOS != "darwin" {
		return
	}
	EnsureDarwinInstalledServiceSyncedOnStartup()
	if _, err := os.Stat("/Library/LaunchDaemons/" + tunnel.LaunchdAgentLabel + ".plist"); err != nil {
		return
	}
	// If legacy root-owned system agent plist is still present, let explicit admin repair migrate both cleanly.
	if _, err := os.Stat(tunnel.DarwinSystemSessionAgentPlistPath); err == nil {
		return
	}
	plistPath, err := tunnel.DarwinUserSessionAgentPlistPath()
	if err != nil || strings.TrimSpace(plistPath) == "" {
		return
	}
	agentExe := resolveDarwinAquaAgentExecutable()
	if strings.TrimSpace(agentExe) == "" {
		return
	}
	raw, rErr := os.ReadFile(plistPath)
	needsUpdate := rErr != nil
	if !needsUpdate {
		meta, pErr := tunnel.ParseLaunchAgentPlistFull(raw)
		needsUpdate = pErr != nil ||
			meta.LogPath != "" ||
			meta.LimitLoadToSessionType != "Aqua" ||
			!meta.HasRunAtLoad || !meta.RunAtLoad ||
			!meta.HasKeepAlive || !meta.KeepAlive ||
			len(meta.ProgramArgs) == 0 ||
			meta.ProgramArgs[0] != agentExe
	}
	if !needsUpdate {
		return
	}
	data, rndErr := tunnel.RenderDarwinAquaSessionAgentPlist(agentExe)
	if rndErr != nil {
		return
	}
	if wErr := writeFileAtomic0644(plistPath, data); wErr != nil {
		return
	}
	_ = tunnel.EnableLaunchdAgent(tunnel.LaunchdSessionAgentLabel)
	uidDomain := fmt.Sprintf("gui/%d", os.Getuid())
	target := uidDomain + "/" + tunnel.LaunchdSessionAgentLabel
	_, _ = tunnel.RebootstrapLaunchdJob(uidDomain, tunnel.LaunchdSessionAgentLabel, plistPath)
	_ = exec.Command("/bin/launchctl", "kickstart", "-k", target).Run()
}

func openDirectoryInFileManager(dir string) error {
	clean := filepath.Clean(strings.TrimSpace(dir))
	if clean == "" || clean == "." {
		return errors.New("目录路径为空")
	}
	if runtime.GOOS == "darwin" {
		return exec.Command("open", clean).Start()
	}
	return exec.Command("xdg-open", clean).Start()
}

func openSystemDisplaySettings() error {
	if runtime.GOOS == "darwin" {
		return exec.Command("open", "x-apple.systempreferences:com.apple.Displays-Settings.extension").Start()
	}
	if runtime.GOOS == "linux" {
		if bin, err := exec.LookPath("gnome-control-center"); err == nil {
			return exec.Command(bin, "display").Start()
		}
		if bin, err := exec.LookPath("systemsettings"); err == nil {
			return exec.Command(bin, "kcm_kscreen").Start()
		}
	}
	return errors.New("当前系统不支持快速打开显示设置")
}
