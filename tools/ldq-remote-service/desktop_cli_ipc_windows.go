//go:build windows

package tunnel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func DesktopCLIBridgeAddr() string {
	sid, err := currentProcessUserSIDString()
	if err != nil || sid == "" {
		return `\\.\pipe\ldq-desktop-cli`
	}
	sum := sha256.Sum256([]byte(sid))
	return `\\.\pipe\ldq-desktop-cli-` + hex.EncodeToString(sum[:8])
}

func HeadlessCLIBridgeAddr() string {
	return ""
}

type desktopCLIPipeConn struct {
	h      windows.Handle
	ctx    context.Context
	cancel context.CancelFunc
	once   sync.Once
}

func newDesktopCLIPipeConn(parent context.Context, h windows.Handle) *desktopCLIPipeConn {
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	return &desktopCLIPipeConn{h: h, ctx: ctx, cancel: cancel}
}

func (c *desktopCLIPipeConn) Read(p []byte) (int, error) {
	n, err := pipeOverlappedOp(c.ctx, c.h, p, false)
	if err != nil {
		if errors.Is(err, windows.ERROR_BROKEN_PIPE) || errors.Is(err, windows.ERROR_HANDLE_EOF) || errors.Is(err, windows.ERROR_PIPE_NOT_CONNECTED) {
			return n, io.EOF
		}
		return n, err
	}
	return n, nil
}

func (c *desktopCLIPipeConn) Write(p []byte) (int, error) {
	if err := writePipeAll(c.ctx, c.h, p); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (c *desktopCLIPipeConn) Close() error {
	var err error
	c.once.Do(func() {
		c.cancel()
		err = windows.CloseHandle(c.h)
	})
	return err
}

func StartDesktopCLIBridgeServer(ctx context.Context, handler func(DesktopCLIBridgeRequest, io.ReadWriteCloser)) (func(), error) {
	return StartDesktopCLIBridgeServerAt(ctx, DesktopCLIBridgeAddr(), handler)
}

func StartDesktopCLIBridgeServerAt(ctx context.Context, pipeName string, handler func(DesktopCLIBridgeRequest, io.ReadWriteCloser)) (func(), error) {
	if handler == nil {
		return nil, errors.New("nil cli bridge handler")
	}
	if pipeName == "" {
		return nil, errors.New("empty cli bridge pipe name")
	}
	pipePtr, err := windows.UTF16PtrFromString(pipeName)
	if err != nil {
		return nil, err
	}
	sddl := currentUserOnlyPipeSDDL()
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return nil, fmt.Errorf("parse cli bridge SDDL: %w", err)
	}
	sa := &windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: sd,
		InheritHandle:      0,
	}
	stopEvt, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return nil, fmt.Errorf("create cli bridge stop event: %w", err)
	}

	curSlot, err := startPipeAcceptSlot(pipePtr, sa)
	if err != nil {
		_ = windows.CloseHandle(stopEvt)
		return nil, err
	}
	standbySlot, _ := startPipeAcceptSlot(pipePtr, sa)

	srvCtx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-srvCtx.Done()
		_ = windows.SetEvent(stopEvt)
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		defer windows.CloseHandle(stopEvt)
		defer func() {
			discardPipeAcceptSlot(curSlot)
			discardPipeAcceptSlot(standbySlot)
		}()
		for {
			if curSlot == nil {
				if standbySlot != nil {
					curSlot = standbySlot
					standbySlot = nil
				} else {
					curSlot, err = startPipeAcceptSlot(pipePtr, sa)
					if err != nil {
						if srvCtx.Err() != nil {
							return
						}
						time.Sleep(250 * time.Millisecond)
						continue
					}
				}
			}
			if standbySlot == nil {
				standbySlot, _ = startPipeAcceptSlot(pipePtr, sa)
			}
			acceptedPipe, ok := awaitPipeAcceptSlot(curSlot, stopEvt)
			curSlot = standbySlot
			standbySlot = nil
			if !ok {
				if srvCtx.Err() != nil {
					return
				}
				continue
			}
			if standbySlot == nil {
				standbySlot, _ = startPipeAcceptSlot(pipePtr, sa)
			}
			wg.Add(1)
			go func(h windows.Handle) {
				defer wg.Done()
				conn := newDesktopCLIPipeConn(srvCtx, h)
				defer conn.Close()
				var req DesktopCLIBridgeRequest
				if err := ReadDesktopCLIJSON(conn, &req); err != nil {
					return
				}
				handler(req, conn)
			}(acceptedPipe)
		}
	}()

	return func() {
		cancel()
		wg.Wait()
	}, nil
}

func DialDesktopCLIBridge(ctx context.Context) (io.ReadWriteCloser, error) {
	return DialDesktopCLIBridgeAt(ctx, DesktopCLIBridgeAddr())
}

func DialDesktopCLIBridgeAt(ctx context.Context, pipeName string) (io.ReadWriteCloser, error) {
	if pipeName == "" {
		return nil, errors.New("empty cli bridge pipe name")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
	}
	pipePtr, err := windows.UTF16PtrFromString(pipeName)
	if err != nil {
		return nil, err
	}
	for {
		h, cErr := windows.CreateFile(
			pipePtr,
			windows.GENERIC_READ|windows.GENERIC_WRITE,
			0,
			nil,
			windows.OPEN_EXISTING,
			windows.FILE_FLAG_OVERLAPPED,
			0,
		)
		if cErr == nil {
			return newDesktopCLIPipeConn(context.Background(), h), nil
		}
		if errors.Is(cErr, windows.ERROR_PIPE_BUSY) {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			_, _, _ = procWaitNamedPipeW.Call(uintptr(unsafe.Pointer(pipePtr)), 200)
			continue
		}
		return nil, cErr
	}
}
