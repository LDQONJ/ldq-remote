//go:build !windows

package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/charmbracelet/x/term"
)

func enableTerminalVT(_, _ uintptr) func() {
	return func() {}
}

func watchTerminalResize(ctx context.Context, stdoutFd, stdinFd uintptr, onResize func(cols, rows uint16)) func() {
	ch := make(chan os.Signal, 4)
	signal.Notify(ch, syscall.SIGWINCH)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-ctx.Done():
				return
			case <-ch:
				if w, h, err := term.GetSize(stdoutFd); err == nil && w > 0 && h > 0 {
					onResize(uint16(w), uint16(h))
				} else if w, h, err := term.GetSize(stdinFd); err == nil && w > 0 && h > 0 {
					onResize(uint16(w), uint16(h))
				}
			}
		}
	}()
	return func() {
		signal.Stop(ch)
	}
}
