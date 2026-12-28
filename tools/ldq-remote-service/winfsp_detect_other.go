//go:build !windows

package tunnel

// WinFspStatus describes whether WinFsp is installed (Windows only).
type WinFspStatus struct {
	Supported  bool   `json:"supported"`
	Installed  bool   `json:"installed"`
	Version    string `json:"version,omitempty"`
	InstallDir string `json:"installDir,omitempty"`
	DLLPath    string `json:"dllPath,omitempty"`
}

func DetectWinFsp() WinFspStatus {
	return WinFspStatus{Supported: false}
}
