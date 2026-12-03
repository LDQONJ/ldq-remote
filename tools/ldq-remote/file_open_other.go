//go:build !windows

package main

import (
	"errors"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

func openPathWithSystemShell(targetPath string) error {
	clean := filepath.Clean(strings.TrimSpace(targetPath))
	if clean == "" || clean == "." {
		return errors.New("文件路径为空")
	}
	if runtime.GOOS == "darwin" {
		return exec.Command("open", clean).Start()
	}
	return exec.Command("xdg-open", clean).Start()
}
