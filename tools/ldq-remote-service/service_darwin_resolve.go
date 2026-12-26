package tunnel

import (
	"os"
	"path/filepath"
	"strings"
)

const DarwinServiceHelperAppName = "LDQ远程后台服务.app"

func darwinRegularFileExists(path string) bool {
	clean := strings.TrimSpace(path)
	if clean == "" {
		return false
	}
	st, err := os.Stat(clean)
	return err == nil && !st.IsDir()
}

func darwinDirExists(path string) bool {
	clean := strings.TrimSpace(path)
	if clean == "" {
		return false
	}
	st, err := os.Stat(clean)
	return err == nil && st.IsDir()
}

func isDarwinAppBundleMacOSDir(dir string) bool {
	clean := filepath.Clean(strings.TrimSpace(dir))
	if clean == "" || clean == "." {
		return false
	}
	if !strings.EqualFold(filepath.Base(clean), "MacOS") {
		return false
	}
	contentsDir := filepath.Dir(clean)
	if !strings.EqualFold(filepath.Base(contentsDir), "Contents") {
		return false
	}
	appBundleDir := filepath.Dir(contentsDir)
	if !strings.HasSuffix(strings.ToLower(appBundleDir), ".app") {
		return false
	}
	return darwinRegularFileExists(filepath.Join(clean, "ldq-remote"))
}

func walkUpDarwinMainAppMacOSDir(start string) string {
	cur := filepath.Clean(strings.TrimSpace(start))
	if cur == "" || cur == "." {
		return ""
	}
	for i := 0; i < 10; i++ {
		if isDarwinAppBundleMacOSDir(cur) {
			return cur
		}
		if strings.HasSuffix(strings.ToLower(filepath.Base(cur)), ".app") {
			macDir := filepath.Join(cur, "Contents", "MacOS")
			if isDarwinAppBundleMacOSDir(macDir) {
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

// resolveDarwinMainAppMacOSDir walks upward from any executable or directory inside
// LDQ远程.app (including nested helper apps like Contents/Helpers/LDQ远程后台服务.app)
// to locate the enclosing main app's Contents/MacOS directory containing ldq-remote.
func resolveDarwinMainAppMacOSDir(exeOrDir string) string {
	clean := filepath.Clean(strings.TrimSpace(exeOrDir))
	if clean == "" || clean == "." {
		return ""
	}
	if hit := walkUpDarwinMainAppMacOSDir(clean); hit != "" {
		return hit
	}
	if resolved, err := filepath.EvalSymlinks(clean); err == nil && strings.TrimSpace(resolved) != "" {
		return walkUpDarwinMainAppMacOSDir(resolved)
	}
	return ""
}

func findDarwinServiceBundleAppPathDirect(start string) string {
	clean := filepath.Clean(strings.TrimSpace(start))
	if clean == "" || clean == "." {
		return ""
	}
	cur := clean
	for i := 0; i < 6; i++ {
		if strings.EqualFold(filepath.Base(cur), DarwinServiceHelperAppName) &&
			darwinRegularFileExists(filepath.Join(cur, "Contents", "MacOS", "ldq-remote-service")) &&
			darwinRegularFileExists(filepath.Join(cur, "Contents", "Info.plist")) {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur || parent == "" {
			break
		}
		cur = parent
	}
	if mainMacOS := walkUpDarwinMainAppMacOSDir(clean); mainMacOS != "" {
		cand := filepath.Join(filepath.Dir(mainMacOS), "Helpers", DarwinServiceHelperAppName)
		if darwinRegularFileExists(filepath.Join(cand, "Contents", "MacOS", "ldq-remote-service")) &&
			darwinRegularFileExists(filepath.Join(cand, "Contents", "Info.plist")) {
			return cand
		}
	}
	return ""
}

// resolveDarwinServiceBundleAppPath returns the signed LDQ远程后台服务.app bundle path
// enclosing exePath (or sibling under Contents/Helpers/ when exePath is inside the main .app).
func resolveDarwinServiceBundleAppPath(exePath string) string {
	clean := filepath.Clean(strings.TrimSpace(exePath))
	if clean == "" || clean == "." {
		return ""
	}
	if hit := findDarwinServiceBundleAppPathDirect(clean); hit != "" {
		return hit
	}
	if resolved, err := filepath.EvalSymlinks(clean); err == nil && strings.TrimSpace(resolved) != "" {
		return findDarwinServiceBundleAppPathDirect(resolved)
	}
	return ""
}

// isDarwinUnderApplications reports whether path resides inside /Applications/ (canonical system install).
func isDarwinUnderApplications(path string) bool {
	clean := filepath.Clean(strings.TrimSpace(path))
	if clean == "" {
		return false
	}
	return strings.HasPrefix(clean, "/Applications/")
}

func appendDarwinHelperBinaryCandidates(dst []string, dir, binaryName string) []string {
	cleanDir := filepath.Clean(strings.TrimSpace(dir))
	cleanName := strings.TrimSpace(binaryName)
	if cleanDir == "" || cleanDir == "." || cleanName == "" {
		return dst
	}
	if strings.EqualFold(filepath.Base(cleanDir), "MacOS") {
		dst = append(dst, filepath.Join(filepath.Dir(cleanDir), "Helpers", cleanName))
	}
	return append(dst, filepath.Join(cleanDir, cleanName))
}

func darwinAppExeDirHasBundleBinaries(dir string) bool {
	clean := filepath.Clean(strings.TrimSpace(dir))
	if clean == "" || clean == "." {
		return false
	}
	if darwinRegularFileExists(filepath.Join(clean, "ldq-remote")) {
		return true
	}
	for _, cand := range appendDarwinHelperBinaryCandidates(nil, clean, "ldq-remote-streamer") {
		if darwinRegularFileExists(cand) {
			return true
		}
	}
	return false
}

// resolveDarwinInstallAppDir picks the canonical .app/Contents/MacOS path for DarwinAppExeDir.
// When InstallService / sync-installed is invoked from the ldq-remote-service inside a .app bundle
// (including Contents/Helpers/LDQ远程后台服务.app), the active main bundle path always takes precedence
// over stale saved paths from earlier installations.
func resolveDarwinInstallAppDir(explicitDir, selfExe, discoveredDir string) string {
	if mainMacOS := resolveDarwinMainAppMacOSDir(selfExe); mainMacOS != "" {
		return mainMacOS
	}
	if mainMacOS := resolveDarwinMainAppMacOSDir(discoveredDir); mainMacOS != "" {
		return mainMacOS
	}
	if cleanExplicit := strings.TrimSpace(explicitDir); cleanExplicit != "" && darwinAppExeDirHasBundleBinaries(cleanExplicit) {
		return cleanExplicit
	}
	if cleanDisc := strings.TrimSpace(discoveredDir); cleanDisc != "" {
		return cleanDisc
	}
	return strings.TrimSpace(explicitDir)
}
