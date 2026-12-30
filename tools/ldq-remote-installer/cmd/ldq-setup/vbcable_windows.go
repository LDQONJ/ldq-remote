//go:build windows

package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	installer "com.ldq/ldq-installer"
	"com.ldq/ldq-tunnel/winupdate"
	"golang.org/x/sys/windows/registry"
)

const vbCableArchiveSHA256 = "BC44E8974191A5A2427D6C979E2DAB08DBB09925F3F435DFA2F0BA3E45B6EB90"

type vbCableStatusOutput struct {
	Installed   bool   `json:"installed"`
	Active      bool   `json:"active"`
	Disabled    bool   `json:"disabled"`
	InputState  string `json:"inputState,omitempty"`
	OutputState string `json:"outputState,omitempty"`
	Error       string `json:"error,omitempty"`
}

func vbCableStatusJSON() string {
	installed, err := vbCableInstalled()
	out := vbCableStatusOutput{Installed: installed}
	if err != nil {
		out.Error = err.Error()
	} else {
		inState, outState, epErr := inspectVBCableEndpoints()
		out.InputState = inState
		out.OutputState = outState
		if epErr != nil {
			out.Error = epErr.Error()
		} else {
			if !out.Installed && (inState == "active" || outState == "active" || inState == "disabled" || outState == "disabled") {
				out.Installed = true
			}
			out.Active = inState == "active" && outState == "active"
			isDis := func(s string) bool { return s == "disabled" || s == "not_present" || s == "unplugged" }
			out.Disabled = out.Installed && !out.Active && (isDis(inState) || isDis(outState))
		}
	}
	b, _ := json.Marshal(out)
	return string(b)
}

func installVBCableFromInstalledDir(appDir string, installed func() (bool, error),
	run runDriverSetup, logf func(string, ...any)) (bool, error) {
	files := []installer.ManifestFile{{
		Path:   installer.VBCableArchive,
		SHA256: vbCableArchiveSHA256,
	}}
	return installVBCable(appDir, files, installed, run, logf)
}

// Use the driver's service, not a localized or user-renamed endpoint. An
// existing installation (including a disabled device) belongs to the user.
func vbCableInstalled() (bool, error) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, "SYSTEM\\CurrentControlSet\\Services\\VBAudioVACMME", registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	k.Close()
	return true, nil
}

type runDriverSetup func(string, []string, string, time.Duration) (int, string, error)

func installVBCable(appDir string, files []installer.ManifestFile, installed func() (bool, error),
	run runDriverSetup, logf func(string, ...any)) (bool, error) {
	present, err := installed()
	if err != nil || present {
		return false, err
	}

	// Recheck the exact bytes we are about to extract after the file swap.
	data, err := os.ReadFile(filepath.Join(appDir, installer.VBCableArchive))
	if err != nil {
		return false, err
	}
	sum := fmt.Sprintf("%x", sha256.Sum256(data))
	for _, f := range files {
		if f.Path == installer.VBCableArchive && strings.EqualFold(sum, f.SHA256) {
			return runVBCableSetup(data, run, installed, logf)
		}
	}
	return false, errors.New("VB-CABLE 驱动包校验失败")
}

func runVBCableSetup(data []byte, run runDriverSetup,
	installed func() (bool, error), logf func(string, ...any)) (bool, error) {
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return false, err
	}
	dir, err := os.MkdirTemp("", "ldq-vbcable-*")
	if err != nil {
		return false, err
	}
	defer winupdate.CleanupDirOrDefer(dir, logf)
	if err := os.CopyFS(dir, z); err != nil {
		return false, err
	}
	// Both x64 and ARM64 drivers are in the vendor's 64-bit package.
	setup := filepath.Join(dir, "VBCABLE_Setup_x64.exe")
	if !fileExists(setup) {
		return false, errors.New("缺少 VB-CABLE 64 位安装程序")
	}

	restore := preserveAudioDefaults(logf)
	defer restore()
	rc, _, runErr := run(setup, []string{"-i", "-h"}, dir, 2*time.Minute)
	logf("VB-CABLE 安装程序退出码 %d", rc)
	if rc == winupdate.VddExitRebootRequired {
		return true, nil
	}
	if runErr != nil || rc != 0 {
		return false, fmt.Errorf("VB-CABLE 安装未完成 (rc=%d, err=%v)", rc, runErr)
	}
	ok, err := installed()
	if err != nil {
		return false, err
	}
	if !ok {
		return false, errors.New("未检测到 VB-CABLE 驱动服务")
	}
	// The vendor requests a restart after installation, even for exit code 0.
	return true, nil
}
