//go:build !windows && !darwin

package main

import "github.com/wailsapp/wails/v2/pkg/options"

func configurePlatformWailsOptions(_ *App, _ *options.App) {}
