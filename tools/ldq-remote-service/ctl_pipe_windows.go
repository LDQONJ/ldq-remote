//go:build windows

package tunnel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	pipeBufferBytes         = 64 * 1024
	pipeRejectRemoteClients = 0x00000008
	pipeDefaultTimeoutMs    = 3000
	pipeMaxMsgBytes         = 8 * 1024 * 1024
	systemAdminOnlyPipeSDDL = "D:(A;;GA;;;SY)(A;;GA;;;BA)"
	statusPipeSDDL          = "D:(A;;GRGW;;;SY)(A;;GRGW;;;BA)(A;;GRGW;;;IU)"
)

var procWaitNamedPipeW = windows.NewLazySystemDLL("kernel32.dll").NewProc("WaitNamedPipeW")

// StartControlPipeServer starts a local-only Named Pipe RPC listener restricted to SYSTEM+Admins
// when elevated, or current user+Admins when running unprivileged tests.
func StartControlPipeServer(ctx context.Context, pipeName string, handler ControlPipeHandler) (func(), error) {
	if IsCurrentProcessElevatedOrSystem() {
		return StartControlPipeServerWithSDDL(ctx, pipeName, systemAdminOnlyPipeSDDL, handler)
	}
	return StartControlPipeServerWithSDDL(ctx, pipeName, currentUserOnlyPipeSDDL(), handler)
}

// StartAdminControlPipeServer enforces SYSTEM+Administrators access strictly.
func StartAdminControlPipeServer(ctx context.Context, pipeName string, handler ControlPipeHandler) (func(), error) {
	return StartControlPipeServerWithSDDL(ctx, pipeName, systemAdminOnlyPipeSDDL, handler)
}

// StartStatusPipeServer opens a read-only redacted status pipe accessible to local interactive users.
func StartStatusPipeServer(ctx context.Context, pipeName string, handler ControlPipeHandler) (func(), error) {
	if pipeName == "" {
		pipeName = StatusPipeName
	}
	return StartControlPipeServerWithSDDL(ctx, pipeName, statusPipeSDDL, handler)
}

// StartControlPipeServerWithSDDL starts a Named Pipe RPC listener protected by a custom SDDL string.
func StartControlPipeServerWithSDDL(ctx context.Context, pipeName, sddl string, handler ControlPipeHandler) (func(), error) {
	if pipeName == "" {
		pipeName = ControlPipeName
	}
	if sddl == "" {
		sddl = systemAdminOnlyPipeSDDL
	}
	if handler == nil {
		return nil, errors.New("nil control pipe handler")
	}

	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return nil, fmt.Errorf("parse pipe SDDL: %w", err)
	}
	sa := &windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: sd,
		InheritHandle:      0,
	}

	pipePtr, err := windows.UTF16PtrFromString(pipeName)
	if err != nil {
		return nil, err
	}

	stopEvt, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return nil, fmt.Errorf("create pipe stop event: %w", err)
	}

	curSlot, err := startPipeAcceptSlot(pipePtr, sa)
	if err != nil {
		_ = windows.CloseHandle(stopEvt)
		return nil, err
	}
	// Pre-arm a standby ConnectNamedPipe instance in the kernel before returning so the
	// very first caller and rapid back-to-back callers always hit a listening pipe handle.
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
					var sErr error
					curSlot, sErr = startPipeAcceptSlot(pipePtr, sa)
					if sErr != nil {
						select {
						case <-srvCtx.Done():
							return
						default:
							log.Printf("[pipe] ⚠️ 创建控制管道失败: %v", sErr)
							time.Sleep(250 * time.Millisecond)
							continue
						}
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
				handleControlPipeConn(srvCtx, h, handler)
			}(acceptedPipe)
		}
	}()

	stop := func() {
		cancel()
		wg.Wait()
	}
	return stop, nil
}

func CallControlPipe(ctx context.Context, pipeName string, req PipeRequest) (PipeResponse, error) {
	if pipeName == "" {
		pipeName = ControlPipeName
	}
	pipePtr, err := windows.UTF16PtrFromString(pipeName)
	if err != nil {
		return PipeResponse{}, err
	}

	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
	}

	var h windows.Handle
	for {
		var cErr error
		h, cErr = windows.CreateFile(
			pipePtr,
			windows.GENERIC_READ|windows.GENERIC_WRITE,
			0,
			nil,
			windows.OPEN_EXISTING,
			windows.FILE_FLAG_OVERLAPPED,
			0,
		)
		if cErr == nil {
			break
		}
		if errors.Is(cErr, windows.ERROR_PIPE_BUSY) {
			if ctx.Err() != nil {
				return PipeResponse{}, ctx.Err()
			}
			_, _, _ = procWaitNamedPipeW.Call(uintptr(unsafe.Pointer(pipePtr)), 300)
			continue
		}
		return PipeResponse{}, fmt.Errorf("pipe CreateFile: %w", cErr)
	}
	defer windows.CloseHandle(h)

	payload, err := encodePipeMessage(req)
	if err != nil {
		return PipeResponse{}, err
	}
	if err := writePipeAll(ctx, h, payload); err != nil {
		return PipeResponse{}, fmt.Errorf("pipe write: %w", err)
	}
	line, err := readPipeLine(ctx, h)
	if err != nil {
		return PipeResponse{}, fmt.Errorf("pipe read: %w", err)
	}
	var resp PipeResponse
	if err := json.Unmarshal(line, &resp); err != nil {
		return PipeResponse{}, fmt.Errorf("解析控制管道响应失败: %w", err)
	}
	return resp, nil
}

func createControlPipeInstance(pipePtr *uint16, sa *windows.SecurityAttributes) (windows.Handle, error) {
	h, err := windows.CreateNamedPipe(
		pipePtr,
		windows.PIPE_ACCESS_DUPLEX|windows.FILE_FLAG_OVERLAPPED,
		windows.PIPE_TYPE_BYTE|windows.PIPE_READMODE_BYTE|windows.PIPE_WAIT|pipeRejectRemoteClients,
		windows.PIPE_UNLIMITED_INSTANCES,
		pipeBufferBytes,
		pipeBufferBytes,
		pipeDefaultTimeoutMs,
		sa,
	)
	if err != nil {
		return 0, fmt.Errorf("CreateNamedPipe: %w", err)
	}
	return h, nil
}

type pipeAcceptSlot struct {
	h          windows.Handle
	connectEvt windows.Handle
	ov         windows.Overlapped
	immediate  bool
	pending    bool
}

func startPipeAcceptSlot(pipePtr *uint16, sa *windows.SecurityAttributes) (*pipeAcceptSlot, error) {
	h, err := createControlPipeInstance(pipePtr, sa)
	if err != nil {
		return nil, err
	}
	connectEvt, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		_ = windows.CloseHandle(h)
		return nil, err
	}
	slot := &pipeAcceptSlot{
		h:          h,
		connectEvt: connectEvt,
		ov:         windows.Overlapped{HEvent: connectEvt},
	}
	cErr := windows.ConnectNamedPipe(h, &slot.ov)
	switch {
	case cErr == nil || errors.Is(cErr, windows.ERROR_PIPE_CONNECTED):
		slot.immediate = true
	case errors.Is(cErr, windows.ERROR_IO_PENDING):
		slot.pending = true
	default:
		_ = windows.CloseHandle(connectEvt)
		_ = windows.CloseHandle(h)
		return nil, cErr
	}
	return slot, nil
}

func awaitPipeAcceptSlot(slot *pipeAcceptSlot, stopEvt windows.Handle) (windows.Handle, bool) {
	if slot == nil || slot.h == 0 {
		return 0, false
	}
	h := slot.h
	evt := slot.connectEvt
	slot.h = 0
	slot.connectEvt = 0

	if slot.immediate {
		if evt != 0 {
			_ = windows.CloseHandle(evt)
		}
		return h, true
	}
	if !slot.pending {
		if evt != 0 {
			_ = windows.CloseHandle(evt)
		}
		_ = windows.CloseHandle(h)
		return 0, false
	}

	waitHandles := []windows.Handle{evt, stopEvt}
	idx, wErr := windows.WaitForMultipleObjects(waitHandles, false, windows.INFINITE)
	if wErr != nil || idx != windows.WAIT_OBJECT_0 {
		_ = windows.CancelIoEx(h, &slot.ov)
		var ignored uint32
		_ = windows.GetOverlappedResult(h, &slot.ov, &ignored, true)
		_ = windows.CloseHandle(evt)
		_ = windows.CloseHandle(h)
		return 0, false
	}
	var transferred uint32
	rErr := windows.GetOverlappedResult(h, &slot.ov, &transferred, false)
	_ = windows.CloseHandle(evt)
	if rErr != nil {
		_ = windows.CloseHandle(h)
		return 0, false
	}
	return h, true
}

func discardPipeAcceptSlot(slot *pipeAcceptSlot) {
	if slot == nil {
		return
	}
	if slot.h != 0 {
		if slot.pending {
			_ = windows.CancelIoEx(slot.h, &slot.ov)
			var ignored uint32
			_ = windows.GetOverlappedResult(slot.h, &slot.ov, &ignored, true)
		}
		_ = windows.CloseHandle(slot.h)
		slot.h = 0
	}
	if slot.connectEvt != 0 {
		_ = windows.CloseHandle(slot.connectEvt)
		slot.connectEvt = 0
	}
}

func handleControlPipeConn(ctx context.Context, h windows.Handle, handler ControlPipeHandler) {
	defer func() {
		_ = windows.FlushFileBuffers(h)
		_ = windows.DisconnectNamedPipe(h)
		_ = windows.CloseHandle(h)
	}()

	reqCtx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()

	line, err := readPipeLine(reqCtx, h)
	if err != nil {
		return
	}
	var req PipeRequest
	var resp PipeResponse
	if uErr := json.Unmarshal(line, &req); uErr != nil {
		resp = PipeResponse{OK: false, Error: "非法请求格式: " + uErr.Error()}
	} else {
		resp = handler.HandleControlPipeRequest(req)
	}

	rawResp, err := encodePipeMessage(resp)
	if err != nil {
		rawResp, _ = encodePipeMessage(PipeResponse{OK: false, Error: err.Error()})
	}
	_ = writePipeAll(reqCtx, h, rawResp)
}

func readPipeLine(ctx context.Context, h windows.Handle) ([]byte, error) {
	var acc bytes.Buffer
	buf := make([]byte, 4096)
	for {
		n, err := pipeOverlappedOp(ctx, h, buf, false)
		if n > 0 {
			acc.Write(buf[:n])
			if acc.Len() > pipeMaxMsgBytes {
				return nil, errors.New("pipe message too large")
			}
			if idx := bytes.IndexByte(acc.Bytes(), '\n'); idx >= 0 {
				return acc.Bytes()[:idx], nil
			}
		}
		if err != nil {
			if acc.Len() > 0 && (errors.Is(err, windows.ERROR_BROKEN_PIPE) || errors.Is(err, windows.ERROR_HANDLE_EOF)) {
				return bytes.TrimSpace(acc.Bytes()), nil
			}
			return nil, err
		}
	}
}

func writePipeAll(ctx context.Context, h windows.Handle, data []byte) error {
	for len(data) > 0 {
		n, err := pipeOverlappedOp(ctx, h, data, true)
		if err != nil {
			return err
		}
		data = data[n:]
	}
	return nil
}

func pipeOverlappedOp(ctx context.Context, h windows.Handle, buf []byte, write bool) (int, error) {
	if len(buf) == 0 {
		return 0, nil
	}
	ev, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(ev)

	ov := &windows.Overlapped{HEvent: ev}
	done := new(uint32)

	// Pin the I/O buffer, OVERLAPPED struct, and transferred-byte pointer on the heap
	// so goroutine stack growth or GC cannot relocate/reclaim them while a pending
	// Windows overlapped IRP (ERROR_IO_PENDING) holds raw pointers to them.
	var pinner runtime.Pinner
	pinner.Pin(&buf[0])
	pinner.Pin(ov)
	pinner.Pin(done)
	defer pinner.Unpin()

	if write {
		err = windows.WriteFile(h, buf, done, ov)
	} else {
		err = windows.ReadFile(h, buf, done, ov)
	}
	if err == nil {
		if *done == 0 && ov.InternalHigh > 0 {
			*done = uint32(ov.InternalHigh)
		}
		return int(*done), nil
	}
	if !errors.Is(err, windows.ERROR_IO_PENDING) {
		return int(*done), err
	}

	doneCh := make(chan struct{})
	cancelDone := make(chan struct{})
	go func() {
		defer close(cancelDone)
		select {
		case <-ctx.Done():
			_ = windows.CancelIoEx(h, ov)
		case <-doneCh:
		}
	}()

	_, wErr := windows.WaitForSingleObject(ev, windows.INFINITE)
	close(doneCh)
	if wErr != nil {
		_ = windows.CancelIoEx(h, ov)
		_ = windows.GetOverlappedResult(h, ov, done, true)
		<-cancelDone
		return 0, wErr
	}
	rErr := windows.GetOverlappedResult(h, ov, done, true)
	<-cancelDone
	if rErr != nil {
		if ctx.Err() != nil {
			return int(*done), ctx.Err()
		}
		return int(*done), rErr
	}
	return int(*done), nil
}
