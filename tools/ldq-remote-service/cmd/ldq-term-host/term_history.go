//go:build windows || darwin || linux

package main

import (
	"bufio"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

const (
	maxTermHistoryEntries = 4096
	maxTermHistoryLineLen = 2048
	historyTailReadBytes  = 512 * 1024
)

var sensitiveHistoryRe = regexp.MustCompile(`(?i)(password|passwd|asplaintext|token|apikey|api_key|secret|bearer\s+[a-z0-9._-]+)`)

type termHistoryStore struct {
	mu           sync.Mutex
	entries      []string
	savePath     string
	lastFileSize int64
	ownerUID     int
	ownerGID     int
}

func resolveLdqHistoryPath(homeDir string) string {
	if runtime.GOOS == "windows" {
		base := strings.TrimSpace(os.Getenv("APPDATA"))
		if base == "" && homeDir != "" {
			base = filepath.Join(homeDir, "AppData", "Roaming")
		}
		if base == "" {
			return ""
		}
		return filepath.Join(base, "ldq-remote", "term_history.txt")
	}
	if homeDir == "" {
		return ""
	}
	return filepath.Join(homeDir, ".local", "share", "ldq-remote", "term_history.txt")
}

func newTermHistoryStore(shellID, homeDir string, uid, gid int) *termHistoryStore {
	s := &termHistoryStore{
		entries:  make([]string, 0, 256),
		savePath: resolveLdqHistoryPath(homeDir),
		ownerUID: uid,
		ownerGID: gid,
	}
	s.preload(shellID, homeDir)
	return s
}

// newMemoryTermHistoryStore creates an in-memory-only history store (used for elevated/nested
// subshells like `sudo -i` so root commands are never persisted to a non-root user's disk).
func newMemoryTermHistoryStore() *termHistoryStore {
	return &termHistoryStore{
		entries: make([]string, 0, 256),
	}
}

func (s *termHistoryStore) SeedRawHistory(shellID, raw string, truncated bool) {
	if s == nil || raw == "" {
		return
	}
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	if truncated && len(lines) > 1 {
		// Drop first line if byte-tail truncation could have sliced it mid-line.
		lines = lines[1:]
	}
	var parsed []string
	switch strings.ToLower(strings.TrimSpace(shellID)) {
	case "zsh":
		parsed = parseZshHistoryLines(lines)
	default:
		parsed = parseBashHistoryLines(lines)
	}
	if len(parsed) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, cmd := range parsed {
		s.appendMemLocked(cmd)
	}
}

func shouldSaveHistoryCmd(cmd string) bool {
	if cmd == "" || len(cmd) > maxTermHistoryLineLen {
		return false
	}
	// Respect ignorespace convention (leading space/tab means private/ephemeral command).
	if cmd[0] == ' ' || cmd[0] == '\t' {
		return false
	}
	if strings.ContainsAny(cmd, "\r\n") {
		return false
	}
	trimmed := strings.TrimSpace(cmd)
	if trimmed == "" {
		return false
	}
	if !utf8.ValidString(cmd) {
		return false
	}
	if sensitiveHistoryRe.MatchString(cmd) {
		return false
	}
	return true
}

func (s *termHistoryStore) appendMemLocked(cmd string) {
	cmd = strings.TrimRight(cmd, " \t")
	if !shouldSaveHistoryCmd(cmd) {
		return
	}
	if n := len(s.entries); n > 0 && s.entries[n-1] == cmd {
		return
	}
	if len(s.entries) >= maxTermHistoryEntries {
		// Drop oldest 256 entries in one shift to keep amortized O(1).
		copy(s.entries, s.entries[256:])
		s.entries = s.entries[:len(s.entries)-256]
	}
	s.entries = append(s.entries, cmd)
}

func readFileTailLines(path string, maxBytes int64) ([]string, int64) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil || st.IsDir() {
		return nil, 0
	}
	size := st.Size()
	if size == 0 {
		return nil, 0
	}
	seeked := false
	if maxBytes > 0 && size > maxBytes {
		if _, err := f.Seek(-maxBytes, io.SeekEnd); err == nil {
			seeked = true
		}
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 512*1024)
	if seeked {
		// Discard potentially partial first line after seeking into middle of file.
		sc.Scan()
	}
	var lines []string
	for sc.Scan() {
		lines = append(lines, sc.Text())
	}
	return lines, size
}

func parseBashHistoryLines(lines []string) []string {
	out := make([]string, 0, len(lines))
	for _, raw := range lines {
		// Skip bash HISTTIMEFORMAT timestamp comments like "#1700000000"
		if len(raw) >= 2 && raw[0] == '#' {
			allDigits := true
			for i := 1; i < len(raw); i++ {
				if raw[i] < '0' || raw[i] > '9' {
					allDigits = false
					break
				}
			}
			if allDigits {
				continue
			}
		}
		if shouldSaveHistoryCmd(raw) {
			out = append(out, strings.TrimRight(raw, " \t"))
		}
	}
	return out
}

func parseZshHistoryLines(lines []string) []string {
	out := make([]string, 0, len(lines))
	skippingContinuation := false
	for _, raw := range lines {
		if skippingContinuation {
			if !strings.HasSuffix(raw, `\`) {
				skippingContinuation = false
			}
			continue
		}
		if strings.HasSuffix(raw, `\`) {
			// Skip multi-line zsh commands (inline suggestion only suggests single-line commands).
			skippingContinuation = true
			continue
		}
		cmd := raw
		// Extended zsh history format: ": 1700000000:0;command"
		if strings.HasPrefix(cmd, ": ") {
			if semi := strings.IndexByte(cmd, ';'); semi > 2 {
				cmd = cmd[semi+1:]
			}
		}
		if shouldSaveHistoryCmd(cmd) {
			out = append(out, strings.TrimRight(cmd, " \t"))
		}
	}
	return out
}

func parsePSReadLineHistoryLines(lines []string) []string {
	out := make([]string, 0, len(lines))
	skippingContinuation := false
	for i, raw := range lines {
		if i == 0 {
			raw = strings.TrimPrefix(raw, "\uFEFF")
		}
		if skippingContinuation {
			if !strings.HasSuffix(raw, "`") {
				skippingContinuation = false
			}
			continue
		}
		if strings.HasSuffix(raw, "`") {
			// PSReadLine persists multi-line entries with trailing backticks; skip multi-line records.
			skippingContinuation = true
			continue
		}
		if shouldSaveHistoryCmd(raw) {
			out = append(out, strings.TrimRight(raw, " \t"))
		}
	}
	return out
}

func (s *termHistoryStore) preload(shellID, homeDir string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	sid := strings.ToLower(strings.TrimSpace(shellID))
	if runtime.GOOS == "windows" {
		if sid == "powershell" || sid == "pwsh" {
			appData := strings.TrimSpace(os.Getenv("APPDATA"))
			if appData == "" && homeDir != "" {
				appData = filepath.Join(homeDir, "AppData", "Roaming")
			}
			if appData != "" {
				psHist := filepath.Join(appData, "Microsoft", "Windows", "PowerShell", "PSReadLine", "ConsoleHost_history.txt")
				if lines, _ := readFileTailLines(psHist, historyTailReadBytes); len(lines) > 0 {
					for _, cmd := range parsePSReadLineHistoryLines(lines) {
						s.appendMemLocked(cmd)
					}
				}
			}
		}
	} else if homeDir != "" {
		// Load the active shell's native history first so newer ldq entries take precedence.
		switch sid {
		case "zsh":
			if lines, _ := readFileTailLines(filepath.Join(homeDir, ".zsh_history"), historyTailReadBytes); len(lines) > 0 {
				for _, cmd := range parseZshHistoryLines(lines) {
					s.appendMemLocked(cmd)
				}
			}
		case "bash":
			if lines, _ := readFileTailLines(filepath.Join(homeDir, ".bash_history"), historyTailReadBytes); len(lines) > 0 {
				for _, cmd := range parseBashHistoryLines(lines) {
					s.appendMemLocked(cmd)
				}
			}
		default:
			if lines, _ := readFileTailLines(filepath.Join(homeDir, ".bash_history"), historyTailReadBytes); len(lines) > 0 {
				for _, cmd := range parseBashHistoryLines(lines) {
					s.appendMemLocked(cmd)
				}
			}
			if lines, _ := readFileTailLines(filepath.Join(homeDir, ".zsh_history"), historyTailReadBytes); len(lines) > 0 {
				for _, cmd := range parseZshHistoryLines(lines) {
					s.appendMemLocked(cmd)
				}
			}
		}
	}

	// Load ldq-remote's own cross-session persistent history last (most recent).
	if s.savePath != "" {
		lines, size := readFileTailLines(s.savePath, historyTailReadBytes)
		s.lastFileSize = size
		for _, raw := range lines {
			s.appendMemLocked(raw)
		}
	}
}

func (s *termHistoryStore) SyncIncremental() {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.savePath == "" {
		return
	}
	st, err := os.Stat(s.savePath)
	if err != nil || st.IsDir() {
		return
	}
	size := st.Size()
	if size <= s.lastFileSize {
		if size < s.lastFileSize {
			s.lastFileSize = size
		}
		return
	}
	f, err := os.Open(s.savePath)
	if err != nil {
		return
	}
	defer f.Close()
	if s.lastFileSize > 0 {
		if _, err := f.Seek(s.lastFileSize, io.SeekStart); err != nil {
			return
		}
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 16*1024), 256*1024)
	for sc.Scan() {
		s.appendMemLocked(sc.Text())
	}
	s.lastFileSize = size
}

func (s *termHistoryStore) Add(cmd string) {
	cmd = strings.TrimRight(cmd, " \t")
	if !shouldSaveHistoryCmd(cmd) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if n := len(s.entries); n > 0 && s.entries[n-1] == cmd {
		return
	}
	s.appendMemLocked(cmd)

	if s.savePath == "" {
		return
	}
	dir := filepath.Dir(s.savePath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	chownPathIfRoot(dir, s.ownerUID, s.ownerGID)

	f, err := os.OpenFile(s.savePath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	_, wErr := f.WriteString(cmd + "\n")
	if st, sErr := f.Stat(); sErr == nil && wErr == nil {
		s.lastFileSize = st.Size()
	}
	_ = f.Close()
	chownPathIfRoot(s.savePath, s.ownerUID, s.ownerGID)
}

// matchPrefixFold matches prefix against candidate case-insensitively (rune by rune)
// and returns the exact unmodified suffix from candidate if candidate is strictly longer.
func matchPrefixFold(candidate, prefix string) (string, bool) {
	if prefix == "" || len(candidate) <= len(prefix) {
		return "", false
	}
	ci := 0
	pi := 0
	for pi < len(prefix) {
		if ci >= len(candidate) {
			return "", false
		}
		// Fast path for ASCII bytes.
		cb := candidate[ci]
		pb := prefix[pi]
		if cb < utf8.RuneSelf && pb < utf8.RuneSelf {
			if cb != pb {
				// Fold A-Z to a-z.
				if cb >= 'A' && cb <= 'Z' {
					cb += 'a' - 'A'
				}
				if pb >= 'A' && pb <= 'Z' {
					pb += 'a' - 'A'
				}
				if cb != pb {
					return "", false
				}
			}
			ci++
			pi++
			continue
		}
		cr, cSize := utf8.DecodeRuneInString(candidate[ci:])
		pr, pSize := utf8.DecodeRuneInString(prefix[pi:])
		if cr == utf8.RuneError || pr == utf8.RuneError {
			return "", false
		}
		if cr != pr && unicode.ToLower(cr) != unicode.ToLower(pr) {
			return "", false
		}
		ci += cSize
		pi += pSize
	}
	if ci >= len(candidate) {
		return "", false
	}
	return candidate[ci:], true
}

// MatchPrefix scans history from newest to oldest and returns the suffix of the
// most recent single-line command prefixed by input.
func (s *termHistoryStore) MatchPrefix(input string) (string, bool) {
	if input == "" || strings.TrimSpace(input) == "" || strings.ContainsAny(input, "\r\n") {
		return "", false
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	for i := len(s.entries) - 1; i >= 0; i-- {
		if suffix, ok := matchPrefixFold(s.entries[i], input); ok {
			return suffix, true
		}
	}
	return "", false
}
