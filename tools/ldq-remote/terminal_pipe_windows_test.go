//go:build windows

package main

import (
	"bytes"
	"runtime"
	"sync"
	"testing"
	"time"

	tunnel "com.ldq/ldq-tunnel"
	"golang.org/x/sys/windows"
)

func growStackDeep(n int) int {
	var pad [2048]byte
	pad[0] = byte(n)
	if n <= 0 {
		return int(pad[0])
	}
	return growStackDeep(n-1) + int(pad[0])
}

func TestTermUIOverlappedPipeStressAndSafeClose(t *testing.T) {
	pipeName, serverH, err := createTermUIPipeListener()
	if err != nil {
		t.Fatalf("createTermUIPipeListener: %v", err)
	}

	acceptedCh := make(chan error, 1)
	go func() {
		acceptedCh <- waitNamedPipeClient(serverH, 5*time.Second)
	}()

	namePtr, err := windows.UTF16PtrFromString(pipeName)
	if err != nil {
		_ = windows.CloseHandle(serverH)
		t.Fatalf("UTF16PtrFromString: %v", err)
	}
	clientH, err := windows.CreateFile(
		namePtr,
		windows.GENERIC_READ|windows.GENERIC_WRITE,
		0,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_OVERLAPPED,
		0,
	)
	if err != nil {
		_ = windows.CloseHandle(serverH)
		t.Fatalf("CreateFile: %v", err)
	}
	if err := <-acceptedCh; err != nil {
		_ = windows.CloseHandle(serverH)
		_ = windows.CloseHandle(clientH)
		t.Fatalf("waitNamedPipeClient: %v", err)
	}

	srvPipe, err := newTermUIOverlappedPipe(serverH)
	if err != nil {
		_ = windows.CloseHandle(serverH)
		_ = windows.CloseHandle(clientH)
		t.Fatalf("newTermUIOverlappedPipe server: %v", err)
	}
	cliPipe, err := newTermUIOverlappedPipe(clientH)
	if err != nil {
		_ = srvPipe.Close()
		_ = windows.CloseHandle(clientH)
		t.Fatalf("newTermUIOverlappedPipe client: %v", err)
	}

	// Send mixed small and multi-chunk (>128 KiB) payloads concurrently with GC and stack growth.
	bigPayload := bytes.Repeat([]byte("LDQ-TERM-PIPE-"), 12000) // ~168 KiB
	smallPayload := []byte(`{"connected":true,"routeLabel":"vLAN v4","rttMs":59}`)
	const rounds = 40

	var wg sync.WaitGroup
	errCh := make(chan error, 4)

	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < rounds; i++ {
			msgType := termUIMsgTabData
			pl := bigPayload
			if i%2 == 0 {
				msgType = termUIMsgRouteStatus
				pl = smallPayload
			}
			if err := srvPipe.writeFrame(msgType, pl); err != nil {
				errCh <- err
				return
			}
			if i%5 == 0 {
				_ = growStackDeep(8)
				runtime.GC()
			}
		}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < rounds; i++ {
			mt, pl, err := cliPipe.readFrame()
			if err != nil {
				errCh <- err
				return
			}
			if i%2 == 0 {
				if mt != termUIMsgRouteStatus || !bytes.Equal(pl, smallPayload) {
					t.Errorf("round %d mismatch small frame: type=%d len=%d", i, mt, len(pl))
					return
				}
			} else {
				if mt != termUIMsgTabData || !bytes.Equal(pl, bigPayload) {
					t.Errorf("round %d mismatch big frame: type=%d len=%d", i, mt, len(pl))
					return
				}
			}
		}
	}()

	wg.Wait()
	close(errCh)
	for e := range errCh {
		t.Fatalf("pipe stress error: %v", e)
	}

	// Verify Close() safely unblocks a pending overlapped Read without deadlock or handle panic.
	readDone := make(chan error, 1)
	go func() {
		_, _, err := srvPipe.readFrame()
		readDone <- err
	}()
	time.Sleep(40 * time.Millisecond)
	_ = srvPipe.Close()
	select {
	case <-readDone:
	case <-time.After(2 * time.Second):
		t.Fatalf("blocked Read did not unblock after Close()")
	}
	_ = cliPipe.Close()
}

func TestNativeTermUITabOpenGenerationGuard(t *testing.T) {
	n := &nativeTermUIProc{
		tabs:   make(map[uint32]*tunnel.RemoteTerminalClient),
		tabGen: make(map[uint32]uint64),
	}
	g1 := n.beginTabOpen(1)
	g2 := n.beginTabOpen(1)
	if n.isCurrentTabGen(1, g1) {
		t.Fatalf("expected earlier generation %d to be superseded by %d", g1, g2)
	}
	if !n.isCurrentTabGen(1, g2) {
		t.Fatalf("expected latest generation %d to be current", g2)
	}
	// Different local tab IDs have independent generation counters.
	gOther := n.beginTabOpen(2)
	if !n.isCurrentTabGen(1, g2) || !n.isCurrentTabGen(2, gOther) {
		t.Fatalf("expected independent generations per tab")
	}
	n.closeAllTabs()
	if n.isCurrentTabGen(1, g2) || n.isCurrentTabGen(2, gOther) {
		t.Fatalf("expected no generation to remain current after closeAllTabs")
	}
}
