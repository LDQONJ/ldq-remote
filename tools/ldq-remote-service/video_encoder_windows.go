//go:build windows

package tunnel

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

// QueryVideoEncoderCapabilities probes Windows host video encoders via ldq-remote-streamer.exe --list-encoders.
func QueryVideoEncoderCapabilities(extraDirs ...string) VideoEncoderCapabilities {
	binPath := findStreamerBinaryWithExtraDirs(extraDirs...)
	if binPath == "" {
		return VideoEncoderCapabilities{
			Supported:    true,
			Detected:     false,
			CPUAvailable: true,
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, binPath, "--list-encoders")
	cmd.SysProcAttr = &windows.SysProcAttr{HideWindow: true}
	out, err := cmd.Output()
	if err != nil {
		return VideoEncoderCapabilities{
			Supported:    true,
			Detected:     false,
			CPUAvailable: true,
		}
	}
	caps, pErr := parseVideoEncoderProbeJSON(out)
	if pErr != nil {
		return VideoEncoderCapabilities{
			Supported:    true,
			Detected:     false,
			CPUAvailable: true,
		}
	}
	return caps
}

func findStreamerBinaryWithExtraDirs(extraDirs ...string) string {
	exeNames := streamerBinaryCandidateNames("windows")
	for _, dir := range extraDirs {
		cleanDir := strings.TrimSpace(dir)
		if cleanDir == "" {
			continue
		}
		for _, exeName := range exeNames {
			cand := filepath.Join(cleanDir, exeName)
			if st, err := os.Stat(cand); err == nil && !st.IsDir() {
				if abs, aErr := filepath.Abs(cand); aErr == nil {
					return abs
				}
				return cand
			}
		}
	}
	binPath, err := findStreamerBinary()
	if err != nil {
		return ""
	}
	return binPath
}
