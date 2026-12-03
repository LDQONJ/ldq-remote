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

const LaunchdAgentLabel = "com.ldq.remote.service"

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

// RenderLaunchAgentPlist serializes a macOS launchd LaunchAgent property list.
func RenderLaunchAgentPlist(label, exePath string, args []string, logPath string) ([]byte, error) {
	cleanLabel := strings.TrimSpace(label)
	if cleanLabel == "" {
		cleanLabel = LaunchdAgentLabel
	}
	cleanExe := strings.TrimSpace(exePath)
	if cleanExe == "" {
		return nil, errors.New("LaunchAgent 可执行文件路径不能为空")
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
	for _, arg := range args {
		b.WriteString("    <string>" + escapePlistXML(arg) + "</string>\n")
	}
	b.WriteString("  </array>\n")
	b.WriteString("  <key>RunAtLoad</key>\n")
	b.WriteString("  <true/>\n")
	b.WriteString("  <key>KeepAlive</key>\n")
	b.WriteString("  <true/>\n")
	b.WriteString("  <key>ProcessType</key>\n")
	b.WriteString("  <string>Interactive</string>\n")
	if cleanLog := strings.TrimSpace(logPath); cleanLog != "" {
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
	dec := xml.NewDecoder(bytes.NewReader(raw))
	depth := 0
	var dictDepth int
	inTopDict := false
	curKey := ""
	expectKey := false
	inArray := false

	for {
		tok, tErr := dec.Token()
		if tErr == io.EOF {
			break
		}
		if tErr != nil {
			return "", nil, "", fmt.Errorf("解析 plist XML 失败: %w", tErr)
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
						return "", nil, "", err
					}
					depth--
					curKey = strings.TrimSpace(k)
					expectKey = true
				}
			case "array":
				if inTopDict && expectKey && curKey == "ProgramArguments" && depth == dictDepth+1 {
					inArray = true
				}
			case "string":
				var val string
				if err := dec.DecodeElement(&val, &el); err != nil {
					return "", nil, "", err
				}
				depth--
				if inArray {
					programArgs = append(programArgs, val)
				} else if inTopDict && expectKey && depth == dictDepth {
					switch curKey {
					case "Label":
						label = strings.TrimSpace(val)
					case "StandardOutPath":
						logPath = strings.TrimSpace(val)
					case "StandardErrorPath":
						if logPath == "" {
							logPath = strings.TrimSpace(val)
						}
					}
					expectKey = false
				}
			default:
				if inTopDict && expectKey && !inArray && depth == dictDepth+1 {
					if err := dec.Skip(); err != nil {
						return "", nil, "", err
					}
					depth--
					expectKey = false
				}
			}
		case xml.EndElement:
			if el.Name.Local == "array" && inArray && depth == dictDepth+1 {
				inArray = false
				expectKey = false
			} else if el.Name.Local == "dict" && inTopDict && depth == dictDepth {
				inTopDict = false
			}
			depth--
		}
	}

	if label == "" && len(programArgs) == 0 {
		return "", nil, "", errors.New("未解析到有效的 LaunchAgent 配置字段")
	}
	return label, programArgs, logPath, nil
}
