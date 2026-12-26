//go:build windows

package main

import (
	"context"
	"time"

	"github.com/charmbracelet/x/term"
)

func watchTerminalResize(ctx context.Context, stdoutFd, stdinFd uintptr, onResize func(cols, rows uint16)) func() {
	stopCh := make(chan struct{})
	go func() {
		var lastW, lastH int
		if w, h, err := term.GetSize(stdoutFd); err == nil {
			lastW, lastH = w, h
		} else if w, h, err := term.GetSize(stdinFd); err == nil {
			lastW, lastH = w, h
		}
		ticker := time.NewTicker(400 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-stopCh:
				return
			case <-ticker.C:
				w, h, err := term.GetSize(stdoutFd)
				if err != nil {
					w, h, err = term.GetSize(stdinFd)
				}
				if err == nil && w > 0 && h > 0 && (w != lastW || h != lastH) {
					lastW, lastH = w, h
					onResize(uint16(w), uint16(h))
				}
			}
		}
	}()
	return func() {
		select {
		case <-stopCh:
		default:
			close(stopCh)
		}
	}
}
