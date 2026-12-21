//go:build windows

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const wtProfileGUID = "{7c4d3e92-8b1f-4e5a-9c2d-3f8a6b0e1234}"

func findWindowsTerminalSettingsFiles() []string {
	localAppData := strings.TrimSpace(os.Getenv("LOCALAPPDATA"))
	if localAppData == "" {
		return nil
	}
	candidates := []string{
		filepath.Join(localAppData, "Packages", "Microsoft.WindowsTerminal_8wekyb3d8bbwe", "LocalState", "settings.json"),
		filepath.Join(localAppData, "Packages", "Microsoft.WindowsTerminalPreview_8wekyb3d8bbwe", "LocalState", "settings.json"),
	}
	var out []string
	for _, p := range candidates {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			out = append(out, p)
		}
	}
	return out
}

func runInstallWTProfile() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	files := findWindowsTerminalSettingsFiles()
	if len(files) == 0 {
		return fmt.Errorf("未找到 Windows Terminal 配置文件 (settings.json)")
	}
	cmdLine := fmt.Sprintf(`"%s" new`, exe)
	updated := 0
	for _, path := range files {
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			return fmt.Errorf("解析 %s 失败（可能含注释）: %w", path, err)
		}
		profiles, _ := doc["profiles"].(map[string]any)
		if profiles == nil {
			profiles = map[string]any{}
			doc["profiles"] = profiles
		}
		list, _ := profiles["list"].([]any)
		found := false
		for i, item := range list {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			guid, _ := m["guid"].(string)
			if strings.EqualFold(guid, wtProfileGUID) {
				m["commandline"] = cmdLine
				m["name"] = "LDQ 远程托管终端"
				list[i] = m
				found = true
				break
			}
		}
		if !found {
			list = append(list, map[string]any{
				"guid":        wtProfileGUID,
				"name":        "LDQ 远程托管终端",
				"commandline": cmdLine,
				"hidden":      false,
			})
		}
		profiles["list"] = list
		out, err := json.MarshalIndent(doc, "", "    ")
		if err != nil {
			return err
		}
		tmp := path + ".ldq.tmp"
		if err := os.WriteFile(tmp, out, 0600); err != nil {
			return err
		}
		if err := os.Rename(tmp, path); err != nil {
			_ = os.Remove(tmp)
			return err
		}
		updated++
		fmt.Printf("已更新 Windows Terminal 配置: %s\n", path)
	}
	if updated == 0 {
		return fmt.Errorf("未更新任何 Windows Terminal 配置文件")
	}
	return nil
}
