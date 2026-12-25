//go:build !windows && !darwin && !(linux && cgo)

package main

type FileIconRequest struct {
	Key     string `json:"key"`
	Path    string `json:"path"`
	IsDir   bool   `json:"isDir"`
	IsDrive bool   `json:"isDrive"`
	IsLocal bool   `json:"isLocal"`
}

type winShellIconCache struct{}

func (c *winShellIconCache) Clear() {}

func (c *winShellIconCache) Close() {}

func (a *App) GetFileIcons(_ []FileIconRequest) map[string]string {
	return map[string]string{}
}

func (a *App) ClearFileIconCache() {}
