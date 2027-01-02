//go:build windows

package main

import (
	"errors"
	"io"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"com.ldq/ldq-tunnel/termhostproto"
	"golang.org/x/sys/windows"
)

// overlappedPipe wraps a FILE_FLAG_OVERLAPPED Windows Named Pipe handle so concurrent
// Read and Write calls never deadlock each other. Overlapped structs, byte counters,
// and I/O scratch buffers live on the heap and are pinned across ERROR_IO_PENDING so
// Go goroutine stack copies/shrinks can never invalidate pointers held by the kernel.
type overlappedPipe struct {
	h      windows.Handle
	rEvent windows.Handle
	wEvent windows.Handle
	rOv    windows.Overlapped
	wOv    windows.Overlapped
	rN     uint32
	wN     uint32
	rBuf   []byte
	wBuf   []byte
	rMu    sync.Mutex
	wMu    sync.Mutex
	cOnce  sync.Once
	closed atomic.Bool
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
	return &overlappedPipe{
		h:      h,
		rEvent: re,
		wEvent: we,
		rBuf:   make([]byte, winPipeBufSize),
		wBuf:   make([]byte, winPipeBufSize),
	}, nil
}

func (p *overlappedPipe) Read(buf []byte) (int, error) {
	if len(buf) == 0 {
		return 0, nil
	}
	p.rMu.Lock()
	defer p.rMu.Unlock()
	if p.closed.Load() {
		return 0, io.EOF
	}
	nWant := len(buf)
	if nWant > len(p.rBuf) {
		nWant = len(p.rBuf)
	}
	_ = windows.ResetEvent(p.rEvent)
	p.rOv = windows.Overlapped{HEvent: p.rEvent}
	p.rN = 0

	var pinner runtime.Pinner
	pinner.Pin(&p.rOv)
	pinner.Pin(&p.rN)
	pinner.Pin(&p.rBuf[0])
	defer pinner.Unpin()

	err := windows.ReadFile(p.h, p.rBuf[:nWant], &p.rN, &p.rOv)
	if errors.Is(err, windows.ERROR_IO_PENDING) {
		err = windows.GetOverlappedResult(p.h, &p.rOv, &p.rN, true)
	} else if err == nil && p.rN == 0 && p.rOv.InternalHigh > 0 {
		p.rN = uint32(p.rOv.InternalHigh)
	}
	n := int(p.rN)
	if n > nWant {
		n = nWant
	}
	if n > 0 {
		copy(buf, p.rBuf[:n])
	}
	runtime.KeepAlive(p)
	if err != nil {
		if errors.Is(err, windows.ERROR_BROKEN_PIPE) || errors.Is(err, windows.ERROR_PIPE_NOT_CONNECTED) || errors.Is(err, windows.ERROR_OPERATION_ABORTED) {
			return n, io.EOF
		}
		return n, err
	}
	if n == 0 {
		return 0, io.EOF
	}
	return n, nil
}

func (p *overlappedPipe) Write(buf []byte) (int, error) {
	if len(buf) == 0 {
		return 0, nil
	}
	p.wMu.Lock()
	defer p.wMu.Unlock()

	var pinner runtime.Pinner
	pinner.Pin(&p.wOv)
	pinner.Pin(&p.wN)
	pinner.Pin(&p.wBuf[0])
	defer pinner.Unpin()

	total := 0
	for total < len(buf) {
		if p.closed.Load() {
			return total, io.ErrClosedPipe
		}
		chunk := len(buf) - total
		if chunk > len(p.wBuf) {
			chunk = len(p.wBuf)
		}
		copy(p.wBuf[:chunk], buf[total:total+chunk])
		_ = windows.ResetEvent(p.wEvent)
		p.wOv = windows.Overlapped{HEvent: p.wEvent}
		p.wN = 0
		err := windows.WriteFile(p.h, p.wBuf[:chunk], &p.wN, &p.wOv)
		if errors.Is(err, windows.ERROR_IO_PENDING) {
			err = windows.GetOverlappedResult(p.h, &p.wOv, &p.wN, true)
		} else if err == nil && p.wN == 0 && p.wOv.InternalHigh > 0 {
			p.wN = uint32(p.wOv.InternalHigh)
		}
		n := int(p.wN)
		runtime.KeepAlive(p)
		total += n
		if err != nil {
			return total, err
		}
		if n == 0 {
			return total, io.ErrShortWrite
		}
	}
	return total, nil
}

func (p *overlappedPipe) Close() error {
	p.cOnce.Do(func() {
		p.closed.Store(true)
		rLocked, wLocked := false, false
		deadline := time.Now().Add(400 * time.Millisecond)
		for (!rLocked || !wLocked) && time.Now().Before(deadline) {
			_, _, _ = procCancelIoEx.Call(uintptr(p.h), 0)
			if !rLocked {
				rLocked = p.rMu.TryLock()
			}
			if !wLocked {
				wLocked = p.wMu.TryLock()
			}
			if !rLocked || !wLocked {
				time.Sleep(5 * time.Millisecond)
			}
		}
		_ = windows.CloseHandle(p.h)
		if rLocked && wLocked {
			_ = windows.CloseHandle(p.rEvent)
			_ = windows.CloseHandle(p.wEvent)
			p.wMu.Unlock()
			p.rMu.Unlock()
		} else {
			if wLocked {
				p.wMu.Unlock()
			}
			if rLocked {
				p.rMu.Unlock()
			}
			go func() {
				p.rMu.Lock()
				p.wMu.Lock()
				_ = windows.CloseHandle(p.rEvent)
				_ = windows.CloseHandle(p.wEvent)
				p.wMu.Unlock()
				p.rMu.Unlock()
			}()
		}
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
