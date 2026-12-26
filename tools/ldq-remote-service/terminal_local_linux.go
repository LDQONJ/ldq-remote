//go:build linux

package tunnel

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

func parseLinuxProcPPID(statData string) (int, bool) {
	// Format: "<pid> (<comm>) <state> <ppid> ..."
	// comm itself may contain spaces or parentheses, so locate the LAST ')'.
	idx := strings.LastIndexByte(statData, ')')
	if idx < 0 || idx+2 >= len(statData) {
		return 0, false
	}
	fields := strings.Fields(statData[idx+1:])
	if len(fields) < 2 {
		return 0, false
	}
	ppid, err := strconv.Atoi(fields[1])
	if err != nil || ppid < 0 {
		return 0, false
	}
	return ppid, true
}

func parseTermHostSessionFromCmdline(cmdline []byte) string {
	if len(cmdline) == 0 {
		return ""
	}
	parts := strings.Split(string(cmdline), "\x00")
	hasTermHost := false
	for _, p := range parts {
		if strings.Contains(p, "ldq-term-host") {
			hasTermHost = true
			break
		}
	}
	if !hasTermHost {
		return ""
	}
	for i := 0; i < len(parts); i++ {
		arg := strings.TrimSpace(parts[i])
		if (arg == "-session" || arg == "--session") && i+1 < len(parts) {
			return strings.TrimSpace(parts[i+1])
		}
		if strings.HasPrefix(arg, "-session=") {
			return strings.TrimSpace(strings.TrimPrefix(arg, "-session="))
		}
		if strings.HasPrefix(arg, "--session=") {
			return strings.TrimSpace(strings.TrimPrefix(arg, "--session="))
		}
	}
	return ""
}

func detectAncestorLocalTermSessionID(sessions []TerminalSessionInfo) string {
	pidToSession := make(map[int]string, len(sessions))
	for _, s := range sessions {
		if s.PID > 0 && strings.TrimSpace(s.SessionID) != "" {
			pidToSession[int(s.PID)] = strings.TrimSpace(s.SessionID)
		}
	}

	pid := os.Getpid()
	visited := make(map[int]struct{}, 16)
	for hop := 0; hop < 64 && pid > 1; hop++ {
		if _, seen := visited[pid]; seen {
			break
		}
		visited[pid] = struct{}{}

		if sid, ok := pidToSession[pid]; ok && sid != "" {
			return sid
		}
		if cmdline, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid)); err == nil {
			if sid := parseTermHostSessionFromCmdline(cmdline); sid != "" {
				return sid
			}
		}
		statBytes, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
		if err != nil {
			break
		}
		ppid, ok := parseLinuxProcPPID(string(statBytes))
		if !ok || ppid <= 1 || ppid == pid {
			break
		}
		pid = ppid
	}
	return ""
}
