//go:build windows

package main

import (
	"errors"
	"io"
	"sync"
	"time"

	"com.ldq/ldq-tunnel/termhostproto"
	"golang.org/x/sys/windows"
)

// overlappedPipe wraps a FILE_FLAG_OVERLAPPED Windows Named Pipe handle so concurrent
// Read and Write calls never deadlock each other.
type overlappedPipe struct {
	h      windows.Handle
	rEvent windows.Handle
	wEvent windows.Handle
	rMu    sync.Mutex
	wMu    sync.Mutex
	cOnce  sync.Once
	closed bool
	cMu    sync.Mutex
}

func newOverlappedPipe(h windows.Handle) (*overlappedPipe, error) {
	re, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return nil, err
	}
	we, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		_ = windows.CloseHandle(re)
		return nil, err
	}
	return &overlappedPipe{h: h, rEvent: re, wEvent: we}, nil
}

func (p *overlappedPipe) Read(buf []byte) (int, error) {
	if len(buf) == 0 {
		return 0, nil
	}
	p.rMu.Lock()
	defer p.rMu.Unlock()
	if p.isClosed() {
		return 0, io.EOF
	}
	_ = windows.ResetEvent(p.rEvent)
	var ov windows.Overlapped
	ov.HEvent = p.rEvent
	var n uint32
	err := windows.ReadFile(p.h, buf, &n, &ov)
	if errors.Is(err, windows.ERROR_IO_PENDING) {
		err = windows.GetOverlappedResult(p.h, &ov, &n, true)
	}
	if n > 0 {
		return int(n), nil
	}
	if err != nil {
		if errors.Is(err, windows.ERROR_BROKEN_PIPE) || errors.Is(err, windows.ERROR_PIPE_NOT_CONNECTED) || errors.Is(err, windows.ERROR_OPERATION_ABORTED) {
			return 0, io.EOF
		}
		return 0, err
	}
	return 0, io.EOF
}

func (p *overlappedPipe) Write(buf []byte) (int, error) {
	if len(buf) == 0 {
		return 0, nil
	}
	p.wMu.Lock()
	defer p.wMu.Unlock()
	total := 0
	for total < len(buf) {
		if p.isClosed() {
			return total, io.ErrClosedPipe
		}
		_ = windows.ResetEvent(p.wEvent)
		var ov windows.Overlapped
		ov.HEvent = p.wEvent
		var n uint32
		err := windows.WriteFile(p.h, buf[total:], &n, &ov)
		if errors.Is(err, windows.ERROR_IO_PENDING) {
			err = windows.GetOverlappedResult(p.h, &ov, &n, true)
		}
		total += int(n)
		if err != nil {
			return total, err
		}
		if n == 0 {
			return total, io.ErrShortWrite
		}
	}
	return total, nil
}

func (p *overlappedPipe) isClosed() bool {
	p.cMu.Lock()
	defer p.cMu.Unlock()
	return p.closed
}

func (p *overlappedPipe) Close() error {
	p.cOnce.Do(func() {
		p.cMu.Lock()
		p.closed = true
		p.cMu.Unlock()
		_, _, _ = procCancelIoEx.Call(uintptr(p.h), 0)
		_ = windows.CloseHandle(p.h)
		_ = windows.CloseHandle(p.rEvent)
		_ = windows.CloseHandle(p.wEvent)
	})
	return nil
}

func dialSessionPipeOverlapped(sessionID string, timeout time.Duration) (*overlappedPipe, error) {
	pipePath := termhostproto.PipePathForSession(sessionID)
	namePtr, err := windows.UTF16PtrFromString(pipePath)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(timeout)
	for {
		h, err := windows.CreateFile(
			namePtr,
			windows.GENERIC_READ|windows.GENERIC_WRITE,
			0,
			nil,
			windows.OPEN_EXISTING,
			windows.FILE_FLAG_OVERLAPPED,
			0,
		)
		if err == nil {
			p, pErr := newOverlappedPipe(h)
			if pErr != nil {
				_ = windows.CloseHandle(h)
				return nil, pErr
			}
			return p, nil
		}
		if time.Now().After(deadline) {
			return nil, err
		}
		if errors.Is(err, windows.ERROR_PIPE_BUSY) {
			time.Sleep(25 * time.Millisecond)
		} else {
			time.Sleep(40 * time.Millisecond)
		}
	}
}
