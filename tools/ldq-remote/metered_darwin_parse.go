package main

import (
	"encoding/hex"
	"strings"
)

func parseDarwinDefaultRouteInterface(routeOutput string) string {
	for _, rawLine := range strings.Split(routeOutput, "\n") {
		line := strings.TrimSpace(rawLine)
		if !strings.HasPrefix(line, "interface:") {
			continue
		}
		iface := strings.TrimSpace(strings.TrimPrefix(line, "interface:"))
		if iface == "" {
			return ""
		}
		for _, r := range iface {
			isAlphaNum := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
			if !isAlphaNum && r != '_' && r != '-' {
				return ""
			}
		}
		return iface
	}
	return ""
}

func isDarwinDHCPVendorSpecificMetered(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	if strings.Contains(strings.ToUpper(trimmed), "ANDROID_METERED") {
		return true
	}
	hexSrc := trimmed
	if l := strings.IndexByte(hexSrc, '{'); l >= 0 {
		if r := strings.IndexByte(hexSrc[l+1:], '}'); r >= 0 {
			hexSrc = hexSrc[l+1 : l+1+r]
		}
	} else if eq := strings.IndexByte(hexSrc, ':'); eq >= 0 && strings.ContainsAny(hexSrc[:eq], " \t_") {
		hexSrc = hexSrc[eq+1:]
	}
	cleaned := strings.NewReplacer(
		"0x", "", "0X", "",
		":", "", "-", "", ",", "", " ", "", "\t", "", "\r", "", "\n", "",
		"{", "", "}", "", "<", "", ">", "",
	).Replace(hexSrc)
	if len(cleaned) < 30 || len(cleaned)%2 != 0 {
		return false
	}
	decoded, err := hex.DecodeString(cleaned)
	if err != nil {
		return false
	}
	return strings.Contains(strings.ToUpper(string(decoded)), "ANDROID_METERED")
}
