//go:build windows

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"com.ldq/ldq-tunnel/winupdate"
	"golang.org/x/sys/windows/registry"
)

const (
	vbCableArchiveRelPath = `drivers\VBCABLE_Driver_Pack46.zip`
	vbCableOfficialURL    = "https://www.vb-cable.com/"
)

// VBCableStatus reports local Windows VB-CABLE driver and audio endpoint readiness.
type VBCableStatus struct {
	Installed        bool   `json:"installed"`
	Active           bool   `json:"active"`
	ActiveChecked    bool   `json:"activeChecked"`
	ArchiveAvailable bool   `json:"archiveAvailable"`
	OfficialURL      string `json:"officialUrl"`
	Detail           string `json:"detail"`
}

// VBCableInstallResult reports the result of installing VB-CABLE from the bundled package.
type VBCableInstallResult struct {
	NeedsRestart bool          `json:"needsRestart"`
	Message      string        `json:"message"`
	Status       VBCableStatus `json:"status"`
}

func vbCableFileExists(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && !fi.IsDir()
}

func vbCableRegistryInstalled() bool {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Services\VBAudioVACMME`, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	_ = k.Close()
	return true
}

func vbCableAppDir() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return filepath.Dir(exe)
}

func queryVBCableStatusInDir(appDir string) VBCableStatus {
	st := VBCableStatus{
		OfficialURL: vbCableOfficialURL,
	}
	uninstExe := ""
	if appDir != "" {
		candidateUninst := filepath.Join(appDir, winupdate.UninstallerExeName)
		candidateZip := filepath.Join(appDir, vbCableArchiveRelPath)
		if vbCableFileExists(candidateUninst) {
			uninstExe = candidateUninst
		}
		st.ArchiveAvailable = uninstExe != "" && vbCableFileExists(candidateZip)
	}

	if uninstExe != "" {
		rc, out, err := winupdate.RunHiddenExe(uninstExe, []string{"/vbcable-status"}, appDir, 6*time.Second)
		if err == nil && rc == 0 {
			var parsed struct {
				Installed bool   `json:"installed"`
				Active    bool   `json:"active"`
				Error     string `json:"error"`
			}
			if jErr := json.Unmarshal([]byte(strings.TrimSpace(out)), &parsed); jErr == nil {
				st.Installed = parsed.Installed
				st.Active = parsed.Active
				st.ActiveChecked = parsed.Installed && parsed.Error == ""
			}
		}
	}
	if !st.ActiveChecked && !st.Installed {
		st.Installed = vbCableRegistryInstalled()
	}

	switch {
	case st.Installed && st.Active:
		st.Detail = "已就绪（远端会议软件请选择 CABLE Output 作为麦克风） · VB-Audio 捐赠软件"
	case st.Installed && st.ActiveChecked:
		st.Detail = "已安装但未检测到活跃设备，请重启电脑或在 Windows 声音设置中启用 CABLE Input / CABLE Output"
	case st.Installed:
		st.Detail = "已检测到驱动（若远端无声，请重启或在声音设置中启用 CABLE Input / Output）"
	case st.ArchiveAvailable:
		st.Detail = "未安装（仅串流麦克风需要；VB-Audio 捐赠软件，www.vb-cable.com）"
	default:
		st.Detail = "未安装（便携版不含驱动包，仅串流麦克风需要；www.vb-cable.com）"
	}
	return st
}

// GetVBCableStatus checks whether VB-CABLE is installed and whether its active audio endpoints are ready.
func (a *App) GetVBCableStatus() VBCableStatus {
	return queryVBCableStatusInDir(vbCableAppDir())
}

// InstallVBCable installs the bundled official VB-CABLE package using ldq-uninstall.exe as an elevated helper.
func (a *App) InstallVBCable() (VBCableInstallResult, error) {
	appDir := vbCableAppDir()
	st := queryVBCableStatusInDir(appDir)
	if st.Installed {
		return VBCableInstallResult{
			NeedsRestart: st.ActiveChecked && !st.Active,
			Message:      "已检测到 VB-CABLE 驱动，无需重复安装",
			Status:       st,
		}, nil
	}
	if !st.ArchiveAvailable {
		return VBCableInstallResult{}, errors.New("当前目录未包含 VB-CABLE 驱动包，请前往 https://www.vb-cable.com/ 下载安装")
	}

	uninstExe := filepath.Join(appDir, winupdate.UninstallerExeName)
	args := []string{"/vbcable-only", "/dir=" + appDir}
	var (
		rc  int
		err error
	)
	if IsProcessElevated() {
		rc, _, err = winupdate.RunHiddenExe(uninstExe, args, appDir, 3*time.Minute)
	} else {
		rc, err = RunElevatedCommand(uninstExe, args)
	}

	nextStatus := queryVBCableStatusInDir(appDir)
	if rc == winupdate.VddExitRebootRequired {
		return VBCableInstallResult{
			NeedsRestart: true,
			Message:      "VB-CABLE 已安装，请重启电脑后在远控中使用串流麦克风",
			Status:       nextStatus,
		}, nil
	}
	if err != nil {
		return VBCableInstallResult{}, fmt.Errorf("安装 VB-CABLE 未完成: %w", err)
	}
	if rc != 0 {
		return VBCableInstallResult{}, fmt.Errorf("安装 VB-CABLE 未完成（退出码 %d）", rc)
	}
	return VBCableInstallResult{
		NeedsRestart: !nextStatus.Active,
		Message:      "VB-CABLE 安装完成",
		Status:       nextStatus,
	}, nil
}
