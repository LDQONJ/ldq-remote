//go:build linux && !android

package tunnel

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// QueryVideoEncoderCapabilities probes Linux host video encoders via ldq-remote-streamer --list-encoders.
func QueryVideoEncoderCapabilities(extraDirs ...string) VideoEncoderCapabilities {
	binPath := findLinuxStreamerBinaryWithExtraDirs(extraDirs...)
	if binPath == "" {
		return VideoEncoderCapabilities{
			Supported:    true,
			Detected:     false,
			CPUAvailable: true,
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, binPath, "--list-encoders")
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

func findLinuxStreamerBinaryWithExtraDirs(extraDirs ...string) string {
	exeNames := streamerBinaryCandidateNames("linux")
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
