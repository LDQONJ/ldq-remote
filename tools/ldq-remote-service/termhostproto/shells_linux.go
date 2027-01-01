//go:build linux

package termhostproto

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type ShellOption struct {
	ID    string
	Label string
	Path  string
}

func shellMetaForPath(path string) (id, label string) {
	base := strings.ToLower(filepath.Base(path))
	switch base {
	case "bash":
		return "bash", "Bash"
	case "zsh":
		return "zsh", "Zsh"
	case "fish":
		return "fish", "Fish"
	case "pwsh":
		return "pwsh", "PowerShell 7"
	case "sh":
		return "sh", "sh"
	case "dash":
		return "dash", "dash"
	case "tcsh":
		return "tcsh", "tcsh"
	case "csh":
		return "csh", "csh"
	case "ksh":
		return "ksh", "ksh"
	default:
		return base, filepath.Base(path)
	}
}

func isExecutableFile(path string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	st, err := os.Stat(path)
	if err != nil || st.IsDir() {
		return false
	}
	return st.Mode()&0o111 != 0
}

func readEtcShells() []string {
	f, err := os.Open("/etc/shells")
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		out = append(out, line)
	}
	return out
}

// DiscoverLinuxShells locates usable login shells on Linux, prioritizing userDefaultShell
// (then bash, zsh, fish, pwsh, /etc/shells, and /bin/sh) with deduplicated IDs.
func DiscoverLinuxShells(userDefaultShell string) []ShellOption {
	candidates := make([]string, 0, 16)
	if d := strings.TrimSpace(userDefaultShell); d != "" {
		candidates = append(candidates, d)
	}
	if envSh := strings.TrimSpace(os.Getenv("SHELL")); envSh != "" {
		candidates = append(candidates, envSh)
	}
	candidates = append(candidates,
		"/bin/bash",
		"/usr/bin/bash",
		"/usr/bin/zsh",
		"/bin/zsh",
		"/usr/bin/fish",
		"/usr/bin/pwsh",
	)
	candidates = append(candidates, readEtcShells()...)
	candidates = append(candidates, "/bin/sh")

	seenPath := make(map[string]struct{}, len(candidates))
	seenID := make(map[string]struct{}, len(candidates))
	var out []ShellOption
	for _, raw := range candidates {
		clean := filepath.Clean(strings.TrimSpace(raw))
		if clean == "" || !isExecutableFile(clean) {
			continue
		}
		if _, ok := seenPath[clean]; ok {
			continue
		}
		seenPath[clean] = struct{}{}
		id, label := shellMetaForPath(clean)
		// Skip non-interactive helper shells from /etc/shells such as rbash/nologin/false.
		if id == "rbash" || id == "nologin" || id == "false" || id == "screen" || id == "tmux" {
			continue
		}
		if _, ok := seenID[id]; ok {
			continue
		}
		seenID[id] = struct{}{}
		out = append(out, ShellOption{ID: id, Label: label, Path: clean})
	}
	return out
}

func ShellArgsForLinux(shellID string) []string {
	switch strings.ToLower(strings.TrimSpace(shellID)) {
	case "bash", "zsh", "fish", "ksh", "csh", "tcsh", "sh", "ash", "dash", "mksh", "oksh", "yash":
		return []string{"-l"}
	case "pwsh":
		return []string{"-NoLogo"}
	default:
		return nil
	}
}

func ResolveLinuxShell(requested, userDefaultShell string) (ShellOption, []string, error) {
	shells := DiscoverLinuxShells(userDefaultShell)
	if len(shells) == 0 {
		return ShellOption{}, nil, errors.New("未找到可用的 Linux 终端 Shell")
	}
	want := strings.ToLower(strings.TrimSpace(requested))
	if want == "" || want == "auto" {
		chosen := shells[0]
		return chosen, ShellArgsForLinux(chosen.ID), nil
	}
	for _, s := range shells {
		if strings.EqualFold(s.ID, want) || strings.EqualFold(s.Path, requested) {
			return s, ShellArgsForLinux(s.ID), nil
		}
	}
	if isExecutableFile(requested) {
		id, label := shellMetaForPath(requested)
		return ShellOption{ID: id, Label: label, Path: requested}, ShellArgsForLinux(id), nil
	}
	return ShellOption{}, nil, fmt.Errorf("未找到指定的终端 Shell: %s", requested)
}
