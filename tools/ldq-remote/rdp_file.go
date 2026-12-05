package main

import (
	"fmt"
	"strings"
	"unicode/utf16"
)

// BuildRDPFileContent generates standard Microsoft RDP (.rdp) settings matching the profile.
func BuildRDPFileContent(profile RemoteHostProfile, targetHost string, targetPort int) string {
	host := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(targetHost, "["), "]"))
	if targetPort <= 0 || targetPort > 65535 {
		targetPort = 3389
	}

	addrSpec := host
	if strings.Contains(host, ":") {
		addrSpec = fmt.Sprintf("[%s]:%d", host, targetPort)
	} else {
		addrSpec = fmt.Sprintf("%s:%d", host, targetPort)
	}

	screenMode := 1
	if profile.Fullscreen {
		screenMode = 2
	}
	audioMode := 2
	if profile.RedirectAudio {
		audioMode = 0
	}
	clipMode := 0
	if profile.RedirectClipboard {
		clipMode = 1
	}
	dynRes := 0
	if profile.DynamicResolution {
		dynRes = 1
	}
	smartSizing := 0
	if (profile.Width > 0 && profile.Height > 0) || !profile.DynamicResolution {
		smartSizing = 1
	}
	keyboardHook := 0
	if profile.InterceptSystemKeys {
		keyboardHook = 1
	}
	promptCreds := 1
	if strings.TrimSpace(profile.Username) != "" && profile.Password != "" {
		promptCreds = 0
	}

	lines := []string{
		fmt.Sprintf("full address:s:%s", addrSpec),
		fmt.Sprintf("server port:i:%d", targetPort),
		fmt.Sprintf("screen mode id:i:%d", screenMode),
		"use multimon:i:0",
		"authentication level:i:2",
		"negotiate security layer:i:1",
		fmt.Sprintf("prompt for credentials:i:%d", promptCreds),
		fmt.Sprintf("audiomode:i:%d", audioMode),
		fmt.Sprintf("redirectclipboard:i:%d", clipMode),
		fmt.Sprintf("dynamic resolution:i:%d", dynRes),
		fmt.Sprintf("keyboardhook:i:%d", keyboardHook),
		fmt.Sprintf("smart sizing:i:%d", smartSizing),
		"autoreconnection enabled:i:1",
		"networkautodetect:i:1",
		"bandwidthautodetect:i:1",
		"compression:i:1",
		"session bpp:i:32",
	}

	if profile.Width > 0 && profile.Height > 0 {
		lines = append(lines,
			fmt.Sprintf("desktopwidth:i:%d", profile.Width),
			fmt.Sprintf("desktopheight:i:%d", profile.Height),
		)
	}
	if profile.ScalePercent >= 100 {
		lines = append(lines, fmt.Sprintf("desktopscalefactor:i:%d", profile.ScalePercent))
	}
	if u := strings.TrimSpace(profile.Username); u != "" {
		lines = append(lines, fmt.Sprintf("username:s:%s", u))
	}
	if d := strings.TrimSpace(profile.Domain); d != "" {
		lines = append(lines, fmt.Sprintf("domain:s:%s", d))
	}

	return strings.Join(lines, "\r\n") + "\r\n"
}

func encodeUTF16LEWithBOM(s string) []byte {
	runes := []rune(s)
	u16 := utf16.Encode(runes)
	out := make([]byte, 2+len(u16)*2)
	out[0] = 0xFF
	out[1] = 0xFE
	for i, v := range u16 {
		out[2+i*2] = byte(v)
		out[2+i*2+1] = byte(v >> 8)
	}
	return out
}
