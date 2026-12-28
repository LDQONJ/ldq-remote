//go:build windows

package main

import (
	"context"
	"time"

	"github.com/charmbracelet/x/term"
	"golang.org/x/sys/windows"
)

func enableTerminalVT(stdinFd, stdoutFd uintptr) func() {
	inHandle := windows.Handle(stdinFd)
	outHandle := windows.Handle(stdoutFd)

	var origInMode uint32
	inValid := windows.GetConsoleMode(inHandle, &origInMode) == nil
	if inValid {
		desired := origInMode | windows.ENABLE_VIRTUAL_TERMINAL_INPUT
		// Keep mouse/alt-screen sequences intact instead of letting conhost intercept Ctrl+C/echo.
		desired &^= windows.ENABLE_LINE_INPUT | windows.ENABLE_ECHO_INPUT | windows.ENABLE_PROCESSED_INPUT
		_ = windows.SetConsoleMode(inHandle, desired)
	}

	var origOutMode uint32
	outValid := windows.GetConsoleMode(outHandle, &origOutMode) == nil
	if outValid {
		desired := origOutMode | windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING | windows.ENABLE_PROCESSED_OUTPUT | windows.DISABLE_NEWLINE_AUTO_RETURN
		_ = windows.SetConsoleMode(outHandle, desired)
	}

	return func() {
		if outValid {
			_ = windows.SetConsoleMode(outHandle, origOutMode)
		}
		if inValid {
			_ = windows.SetConsoleMode(inHandle, origInMode)
		}
	}
}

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
