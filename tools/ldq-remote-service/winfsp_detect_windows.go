//go:build windows

package tunnel

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"golang.org/x/sys/windows/registry"
)

// WinFspStatus describes whether WinFsp is installed on Windows.
type WinFspStatus struct {
	Supported  bool   `json:"supported"`
	Installed  bool   `json:"installed"`
	Version    string `json:"version,omitempty"`
	InstallDir string `json:"installDir,omitempty"`
	DLLPath    string `json:"dllPath,omitempty"`
}

func winFspDLLNameForArch(goarch string) string {
	switch strings.ToLower(strings.TrimSpace(goarch)) {
	case "arm64":
		return "winfsp-a64.dll"
	case "386":
		return "winfsp-x86.dll"
	default:
		return "winfsp-x64.dll"
	}
}

func findWinFspDLL(installDir, goarch string) string {
	dir := strings.TrimSpace(installDir)
	if dir == "" {
		return ""
	}
	candidates := []string{
		filepath.Join(dir, "bin", winFspDLLNameForArch(goarch)),
	}
	for _, fallback := range []string{"winfsp-x64.dll", "winfsp-a64.dll", "winfsp-x86.dll"} {
		p := filepath.Join(dir, "bin", fallback)
		if p != candidates[0] {
			candidates = append(candidates, p)
		}
	}
	for _, p := range candidates {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

func queryWinFspRegistryInstallDir() string {
	for _, keyPath := range []string{
		`SOFTWARE\WOW6432Node\WinFsp`,
		`SOFTWARE\WinFsp`,
	} {
		k, err := registry.OpenKey(registry.LOCAL_MACHINE, keyPath, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		dir, _, rErr := k.GetStringValue("InstallDir")
		_ = k.Close()
		if rErr == nil && strings.TrimSpace(dir) != "" {
			return strings.TrimSpace(dir)
		}
	}
	return ""
}

func queryWinFspRegistryVersion() string {
	for _, rootPath := range []string{
		`SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall`,
		`SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`,
	} {
		root, err := registry.OpenKey(registry.LOCAL_MACHINE, rootPath, registry.ENUMERATE_SUB_KEYS)
		if err != nil {
			continue
		}
		names, rErr := root.ReadSubKeyNames(-1)
		_ = root.Close()
		if rErr != nil {
			continue
		}
		for _, sub := range names {
			k, oErr := registry.OpenKey(registry.LOCAL_MACHINE, rootPath+`\`+sub, registry.QUERY_VALUE)
			if oErr != nil {
				continue
			}
			disp, _, _ := k.GetStringValue("DisplayName")
			ver, _, _ := k.GetStringValue("DisplayVersion")
			_ = k.Close()
			if strings.Contains(strings.ToLower(disp), "winfsp") && strings.TrimSpace(ver) != "" {
				return strings.TrimSpace(ver)
			}
		}
	}
	return ""
}

// DetectWinFsp probes registry entries and default install directories to detect WinFsp on Windows.
func DetectWinFsp() WinFspStatus {
	st := WinFspStatus{Supported: true}
	var dirs []string
	if regDir := queryWinFspRegistryInstallDir(); regDir != "" {
		dirs = append(dirs, regDir)
	}
	for _, env := range []string{"ProgramFiles(x86)", "ProgramFiles"} {
		if base := strings.TrimSpace(os.Getenv(env)); base != "" {
			dirs = append(dirs, filepath.Join(base, "WinFsp"))
		}
	}
	seen := make(map[string]bool, len(dirs))
	for _, d := range dirs {
		clean := filepath.Clean(d)
		low := strings.ToLower(clean)
		if seen[low] {
			continue
		}
		seen[low] = true
		if dll := findWinFspDLL(clean, runtime.GOARCH); dll != "" {
			st.Installed = true
			st.InstallDir = clean
			st.DLLPath = dll
			st.Version = queryWinFspRegistryVersion()
			return st
		}
	}
	return st
}
