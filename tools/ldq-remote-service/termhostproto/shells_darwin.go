//go:build darwin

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
	case "zsh":
		return "zsh", "Zsh"
	case "bash":
		return "bash", "Bash"
	case "fish":
		return "fish", "Fish"
	case "pwsh":
		return "pwsh", "PowerShell 7"
	case "sh":
		return "sh", "sh"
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

// DiscoverDarwinShells locates usable login shells on macOS, prioritizing userDefaultShell
// (then Homebrew/system zsh, bash, fish, pwsh, and sh) with deduplicated IDs.
func DiscoverDarwinShells(userDefaultShell string) []ShellOption {
	candidates := make([]string, 0, 16)
	if d := strings.TrimSpace(userDefaultShell); d != "" {
		candidates = append(candidates, d)
	}
	if envSh := strings.TrimSpace(os.Getenv("SHELL")); envSh != "" {
		candidates = append(candidates, envSh)
	}
	candidates = append(candidates,
		"/opt/homebrew/bin/zsh",
		"/bin/zsh",
		"/opt/homebrew/bin/bash",
		"/usr/local/bin/bash",
		"/bin/bash",
		"/opt/homebrew/bin/fish",
		"/usr/local/bin/fish",
		"/opt/homebrew/bin/pwsh",
		"/usr/local/bin/pwsh",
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
		// Keep dropdown compact: keep the first/preferred binary for each shell ID.
		if _, ok := seenID[id]; ok {
			continue
		}
		seenID[id] = struct{}{}
		out = append(out, ShellOption{ID: id, Label: label, Path: clean})
	}
	return out
}

func ShellArgsForDarwin(shellID string) []string {
	switch strings.ToLower(strings.TrimSpace(shellID)) {
	case "zsh", "bash", "fish", "ksh", "csh", "tcsh", "sh", "ash", "dash", "mksh", "oksh", "yash":
		return []string{"-l"}
	case "pwsh":
		return []string{"-NoLogo"}
	default:
		return nil
	}
}

func ResolveDarwinShell(requested, userDefaultShell string) (ShellOption, []string, error) {
	shells := DiscoverDarwinShells(userDefaultShell)
	if len(shells) == 0 {
		return ShellOption{}, nil, errors.New("未找到可用的 macOS 终端 Shell")
	}
	want := strings.ToLower(strings.TrimSpace(requested))
	if want == "" || want == "auto" {
		chosen := shells[0]
		return chosen, ShellArgsForDarwin(chosen.ID), nil
	}
	for _, s := range shells {
		if strings.EqualFold(s.ID, want) || strings.EqualFold(s.Path, requested) {
			return s, ShellArgsForDarwin(s.ID), nil
		}
	}
	if isExecutableFile(requested) {
		id, label := shellMetaForPath(requested)
		return ShellOption{ID: id, Label: label, Path: requested}, ShellArgsForDarwin(id), nil
	}
	return ShellOption{}, nil, fmt.Errorf("未找到指定的终端 Shell: %s", requested)
}
