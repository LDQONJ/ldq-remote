//go:build linux

package main

import (
	"os/exec"
	"sort"
	"strings"
)

func collectFontFamilies(args ...string) []string {
	out, err := exec.Command("fc-list", args...).Output()
	if err != nil {
		return nil
	}
	var names []string
	for _, rawLine := range strings.Split(string(out), "\n") {
		for _, part := range strings.Split(rawLine, ",") {
			if name := strings.TrimSpace(part); name != "" {
				names = append(names, name)
			}
		}
	}
	return names
}

func listInstalledSystemFonts() []SystemFontOption {
	all := collectFontFamilies(":", "family")
	if len(all) == 0 {
		return nil
	}
	cjkSet := make(map[string]struct{}, 64)
	for _, name := range collectFontFamilies(":lang=zh", "family") {
		cjkSet[strings.ToLower(name)] = struct{}{}
	}
	seen := make(map[string]struct{}, len(all))
	list := make([]SystemFontOption, 0, len(all))
	for _, name := range all {
		key := strings.ToLower(name)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		_, isCJK := cjkSet[key]
		list = append(list, SystemFontOption{
			Family:      name,
			DisplayName: name,
			CJK:         isCJK,
		})
	}
	sort.Slice(list, func(i, j int) bool {
		return strings.ToLower(list[i].Family) < strings.ToLower(list[j].Family)
	})
	return list
}
