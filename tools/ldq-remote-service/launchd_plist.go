package tunnel

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

const (
	LaunchdAgentLabel            = "com.ldq.remote.service"
	LaunchdSessionAgentLabel     = "com.ldq.remote.agent"
	LaunchdLoginWindowAgentLabel = "com.ldq.remote.loginagent"
	DarwinDesktopBundleID        = "com.ldq.remote.desktop"
	DarwinSystemStateDir         = "/Library/Application Support/ldq-remote"
	DarwinSystemRunDir           = "/var/run/ldq-remote"
	DarwinSystemLogPath          = "/Library/Logs/ldq-remote/service.log"
	DarwinSystemAgentLogPath     = "/Library/Logs/ldq-remote/agent.log"
)

// LaunchAgentOptions controls launchd property-list rendering for macOS LaunchAgents/LaunchDaemons.
type LaunchAgentOptions struct {
	Label                       string
	ExePath                     string
	Args                        []string
	LogPath                     string
	RunAtLoad                   bool
	KeepAlive                   bool
	LimitLoadToSessionType      string
	LimitLoadToSessionTypes     []string
	AssociatedBundleIdentifiers []string
}

// LaunchAgentPlistMeta captures the parsed fields of a macOS launchd plist.
type LaunchAgentPlistMeta struct {
	Label                       string
	ProgramArgs                 []string
	LogPath                     string
	RunAtLoad                   bool
	HasRunAtLoad                bool
	KeepAlive                   bool
	HasKeepAlive                bool
	LimitLoadToSessionType      string
	LimitLoadToSessionTypes     []string
	AssociatedBundleIdentifiers []string
}

// FormatServiceCommandLine encodes argv tokens into a command string compatible with SplitWindowsCommandLine.
func FormatServiceCommandLine(tokens []string) string {
	if len(tokens) == 0 {
		return ""
	}
	parts := make([]string, 0, len(tokens))
	for _, tok := range tokens {
		if tok == "" || strings.ContainsAny(tok, " \t\r\n\"") {
			parts = append(parts, strconv.Quote(tok))
		} else {
			parts = append(parts, tok)
		}
	}
	return strings.Join(parts, " ")
}

func escapePlistXML(raw string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(raw))
	return b.String()
}

// RenderLaunchAgentPlist serializes a macOS launchd LaunchAgent property list
// with RunAtLoad=true and KeepAlive=true (for the headless background service).
func RenderLaunchAgentPlist(label, exePath string, args []string, logPath string) ([]byte, error) {
	return RenderLaunchAgentPlistWithOptions(LaunchAgentOptions{
		Label:     label,
		ExePath:   exePath,
		Args:      args,
		LogPath:   logPath,
		RunAtLoad: true,
		KeepAlive: true,
	})
}

// RenderLaunchAgentPlistWithOptions serializes a macOS launchd LaunchAgent property list
// with explicit RunAtLoad / KeepAlive / LimitLoadToSessionType settings.
func RenderLaunchAgentPlistWithOptions(opts LaunchAgentOptions) ([]byte, error) {
	cleanLabel := strings.TrimSpace(opts.Label)
	if cleanLabel == "" {
		cleanLabel = LaunchdAgentLabel
	}
	cleanExe := strings.TrimSpace(opts.ExePath)
	if cleanExe == "" {
		return nil, errors.New("LaunchAgent 可执行文件路径不能为空")
	}

	boolTag := func(v bool) string {
		if v {
			return "  <true/>"
		}
		return "  <false/>"
	}

	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	b.WriteString(`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">` + "\n")
	b.WriteString(`<plist version="1.0">` + "\n")
	b.WriteString("<dict>\n")
	b.WriteString("  <key>Label</key>\n")
	b.WriteString("  <string>" + escapePlistXML(cleanLabel) + "</string>\n")
	b.WriteString("  <key>ProgramArguments</key>\n")
	b.WriteString("  <array>\n")
	b.WriteString("    <string>" + escapePlistXML(cleanExe) + "</string>\n")
	for _, arg := range opts.Args {
		b.WriteString("    <string>" + escapePlistXML(arg) + "</string>\n")
	}
	b.WriteString("  </array>\n")
	b.WriteString("  <key>RunAtLoad</key>\n")
	b.WriteString(boolTag(opts.RunAtLoad) + "\n")
	b.WriteString("  <key>KeepAlive</key>\n")
	b.WriteString(boolTag(opts.KeepAlive) + "\n")
	b.WriteString("  <key>ProcessType</key>\n")
	b.WriteString("  <string>Interactive</string>\n")
	var sessionTypes []string
	for _, st := range opts.LimitLoadToSessionTypes {
		if trimmed := strings.TrimSpace(st); trimmed != "" {
			sessionTypes = append(sessionTypes, trimmed)
		}
	}
	if len(sessionTypes) == 0 {
		if cleanSess := strings.TrimSpace(opts.LimitLoadToSessionType); cleanSess != "" {
			sessionTypes = []string{cleanSess}
		}
	}
	if len(sessionTypes) == 1 {
		b.WriteString("  <key>LimitLoadToSessionType</key>\n")
		b.WriteString("  <string>" + escapePlistXML(sessionTypes[0]) + "</string>\n")
	} else if len(sessionTypes) > 1 {
		b.WriteString("  <key>LimitLoadToSessionType</key>\n")
		b.WriteString("  <array>\n")
		for _, st := range sessionTypes {
			b.WriteString("    <string>" + escapePlistXML(st) + "</string>\n")
		}
		b.WriteString("  </array>\n")
	}
	var assocIDs []string
	for _, bid := range opts.AssociatedBundleIdentifiers {
		if trimmed := strings.TrimSpace(bid); trimmed != "" {
			assocIDs = append(assocIDs, trimmed)
		}
	}
	if len(assocIDs) > 0 {
		b.WriteString("  <key>AssociatedBundleIdentifiers</key>\n")
		b.WriteString("  <array>\n")
		for _, bid := range assocIDs {
			b.WriteString("    <string>" + escapePlistXML(bid) + "</string>\n")
		}
		b.WriteString("  </array>\n")
	}
	if cleanLog := strings.TrimSpace(opts.LogPath); cleanLog != "" {
		b.WriteString("  <key>StandardOutPath</key>\n")
		b.WriteString("  <string>" + escapePlistXML(cleanLog) + "</string>\n")
		b.WriteString("  <key>StandardErrorPath</key>\n")
		b.WriteString("  <string>" + escapePlistXML(cleanLog) + "</string>\n")
	}
	b.WriteString("</dict>\n")
	b.WriteString("</plist>\n")
	return []byte(b.String()), nil
}

// ParseLaunchAgentPlist parses Label, ProgramArguments, and StandardOutPath from a launchd plist XML payload.
func ParseLaunchAgentPlist(raw []byte) (label string, programArgs []string, logPath string, err error) {
	meta, err := ParseLaunchAgentPlistFull(raw)
	if err != nil {
		return "", nil, "", err
	}
	return meta.Label, meta.ProgramArgs, meta.LogPath, nil
}

// ParseLaunchAgentPlistFull parses Label, ProgramArguments, StandardOutPath, and boolean launchd flags.
func ParseLaunchAgentPlistFull(raw []byte) (LaunchAgentPlistMeta, error) {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	var meta LaunchAgentPlistMeta
	depth := 0
	var dictDepth int
	inTopDict := false
	curKey := ""
	expectKey := false
	arrayKey := ""
	inArray := false

	for {
		tok, tErr := dec.Token()
		if tErr == io.EOF {
			break
		}
		if tErr != nil {
			return LaunchAgentPlistMeta{}, fmt.Errorf("解析 plist XML 失败: %w", tErr)
		}
		switch el := tok.(type) {
		case xml.StartElement:
			depth++
			switch el.Name.Local {
			case "dict":
				if !inTopDict {
					inTopDict = true
					dictDepth = depth
				}
			case "key":
				if inTopDict && depth == dictDepth+1 {
					var k string
					if err := dec.DecodeElement(&k, &el); err != nil {
						return LaunchAgentPlistMeta{}, err
					}
					depth--
					curKey = strings.TrimSpace(k)
					expectKey = true
				}
			case "array":
				if inTopDict && expectKey && (curKey == "ProgramArguments" || curKey == "LimitLoadToSessionType" || curKey == "AssociatedBundleIdentifiers") && depth == dictDepth+1 {
					inArray = true
					arrayKey = curKey
				}
			case "true", "false":
				if inTopDict && expectKey && !inArray && depth == dictDepth+1 {
					val := el.Name.Local == "true"
					switch curKey {
					case "RunAtLoad":
						meta.RunAtLoad = val
						meta.HasRunAtLoad = true
					case "KeepAlive":
						meta.KeepAlive = val
						meta.HasKeepAlive = true
					}
					if skipErr := dec.Skip(); skipErr != nil {
						return LaunchAgentPlistMeta{}, skipErr
					}
					depth--
					expectKey = false
				}
			case "string":
				var val string
				if err := dec.DecodeElement(&val, &el); err != nil {
					return LaunchAgentPlistMeta{}, err
				}
				depth--
				if inArray {
					switch arrayKey {
					case "ProgramArguments":
						meta.ProgramArgs = append(meta.ProgramArgs, val)
					case "LimitLoadToSessionType":
						if trimmed := strings.TrimSpace(val); trimmed != "" {
							meta.LimitLoadToSessionTypes = append(meta.LimitLoadToSessionTypes, trimmed)
							if meta.LimitLoadToSessionType == "" {
								meta.LimitLoadToSessionType = trimmed
							} else {
								meta.LimitLoadToSessionType += "," + trimmed
							}
						}
					case "AssociatedBundleIdentifiers":
						if trimmed := strings.TrimSpace(val); trimmed != "" {
							meta.AssociatedBundleIdentifiers = append(meta.AssociatedBundleIdentifiers, trimmed)
						}
					}
				} else if inTopDict && expectKey && depth == dictDepth {
					switch curKey {
					case "Label":
						meta.Label = strings.TrimSpace(val)
					case "LimitLoadToSessionType":
						trimmed := strings.TrimSpace(val)
						meta.LimitLoadToSessionType = trimmed
						if trimmed != "" {
							meta.LimitLoadToSessionTypes = []string{trimmed}
						}
					case "StandardOutPath":
						meta.LogPath = strings.TrimSpace(val)
					case "StandardErrorPath":
						if meta.LogPath == "" {
							meta.LogPath = strings.TrimSpace(val)
						}
					}
					expectKey = false
				}
			default:
				if inTopDict && expectKey && !inArray && depth == dictDepth+1 {
					if err := dec.Skip(); err != nil {
						return LaunchAgentPlistMeta{}, err
					}
					depth--
					expectKey = false
				}
			}
		case xml.EndElement:
			if el.Name.Local == "array" && inArray && depth == dictDepth+1 {
				inArray = false
				arrayKey = ""
				expectKey = false
			} else if el.Name.Local == "dict" && inTopDict && depth == dictDepth {
				inTopDict = false
			}
			depth--
		}
	}

	if meta.Label == "" && len(meta.ProgramArgs) == 0 {
		return LaunchAgentPlistMeta{}, errors.New("未解析到有效的 LaunchAgent 配置字段")
	}
	return meta, nil
}

// ParseLaunchdPrintDisabled parses `launchctl print-disabled gui/<uid>` output for label.
func ParseLaunchdPrintDisabled(out, label string) (found bool, disabled bool) {
	clean := strings.TrimSpace(label)
	if clean == "" {
		return false, false
	}
	needle := `"` + clean + `"`
	for _, line := range strings.Split(out, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, needle) {
			continue
		}
		if strings.Contains(trimmed, "=> disabled") {
			return true, true
		}
		if strings.Contains(trimmed, "=> enabled") {
			return true, false
		}
	}
	return false, false
}

// ParseLaunchdJobPID extracts the top-level PID from `launchctl print gui/<uid>/<label>`.
func ParseLaunchdJobPID(out string) int {
	for _, line := range strings.Split(out, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "pid =") {
			continue
		}
		valStr := strings.TrimSpace(strings.TrimPrefix(trimmed, "pid ="))
		if pid, err := strconv.Atoi(valStr); err == nil && pid > 0 {
			return pid
		}
	}
	return 0
}
