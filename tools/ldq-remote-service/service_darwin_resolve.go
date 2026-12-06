package tunnel

import (
	"os"
	"path/filepath"
	"strings"
)

func darwinRegularFileExists(path string) bool {
	clean := strings.TrimSpace(path)
	if clean == "" {
		return false
	}
	st, err := os.Stat(clean)
	return err == nil && !st.IsDir()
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
// When InstallService / sync-installed is invoked from the ldq-remote-service inside a .app bundle,
// the active bundle path always takes precedence over stale saved paths from earlier installations.
func resolveDarwinInstallAppDir(explicitDir, selfExe, discoveredDir string) string {
	if cleanSelf := strings.TrimSpace(selfExe); cleanSelf != "" {
		selfDir := filepath.Dir(cleanSelf)
		if isDarwinAppBundleMacOSDir(selfDir) {
			return selfDir
		}
	}
	if cleanExplicit := strings.TrimSpace(explicitDir); cleanExplicit != "" && darwinAppExeDirHasBundleBinaries(cleanExplicit) {
		return cleanExplicit
	}
	if cleanDisc := strings.TrimSpace(discoveredDir); cleanDisc != "" {
		return cleanDisc
	}
	return strings.TrimSpace(explicitDir)
}
