//go:build windows

package main

import (
	"bytes"
	"fmt"
	"runtime"
	"sync"
	"testing"
	"time"

	"com.ldq/ldq-tunnel/termhostproto"
	"golang.org/x/sys/windows"
)

func TestOverlappedPipeConcurrentReadWriteGCAndClose(t *testing.T) {
	pipeName := fmt.Sprintf(`\\.\pipe\ldq-pipe-stress-%d`, time.Now().UnixNano())
	hSrv, err := createLocalUIServerPipe(pipeName)
	if err != nil {
		t.Fatalf("createLocalUIServerPipe: %v", err)
	}

	srvCh := make(chan *overlappedPipe, 1)
	srvErr := make(chan error, 1)
	go func() {
		if err := waitSinglePipeClient(hSrv, 3*time.Second); err != nil {
			_ = windows.CloseHandle(hSrv)
			srvErr <- err
			return
		}
		p, err := newOverlappedPipe(hSrv)
		if err != nil {
			_ = windows.CloseHandle(hSrv)
			srvErr <- err
			return
		}
		srvCh <- p
	}()

	namePtr, _ := windows.UTF16PtrFromString(pipeName)
	hCli, err := windows.CreateFile(
		namePtr,
		windows.GENERIC_READ|windows.GENERIC_WRITE,
		0,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_OVERLAPPED,
		0,
	)
	if err != nil {
		t.Fatalf("CreateFile client pipe: %v", err)
	}
	cli, err := newOverlappedPipe(hCli)
	if err != nil {
		_ = windows.CloseHandle(hCli)
		t.Fatalf("newOverlappedPipe client: %v", err)
	}

	var srv *overlappedPipe
	select {
	case srv = <-srvCh:
	case e := <-srvErr:
		_ = cli.Close()
		t.Fatalf("waitSinglePipeClient: %v", e)
	case <-time.After(3 * time.Second):
		_ = cli.Close()
		t.Fatalf("timeout accepting pipe client")
	}

	// Bidirectional framing under forced GC & stack growth churn.
	const rounds = 200
	var wg sync.WaitGroup
	errCh := make(chan error, 4)

	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < rounds; i++ {
			mt, payload, err := termhostproto.ReadFrame(srv)
			if err != nil {
				errCh <- fmt.Errorf("srv read %d: %w", i, err)
				return
			}
			if mt != termhostproto.MsgData || len(payload) != 128 {
				errCh <- fmt.Errorf("srv frame %d mismatch: mt=%d len=%d", i, mt, len(payload))
				return
			}
			if err := termhostproto.WriteFrame(srv, termhostproto.MsgData, payload); err != nil {
				errCh <- fmt.Errorf("srv write %d: %w", i, err)
				return
			}
			if i%10 == 0 {
				runtime.GC()
			}
		}
	}()

	payload := bytes.Repeat([]byte{0x5A}, 128)
	for i := 0; i < rounds; i++ {
		if err := termhostproto.WriteFrame(cli, termhostproto.MsgData, payload); err != nil {
			t.Fatalf("cli write %d: %v", i, err)
		}
		mt, got, err := termhostproto.ReadFrame(cli)
		if err != nil {
			t.Fatalf("cli read %d: %v", i, err)
		}
		if mt != termhostproto.MsgData || !bytes.Equal(got, payload) {
			t.Fatalf("cli echo %d mismatch", i)
		}
		if i%7 == 0 {
			runtime.GC()
		}
	}

	wg.Wait()
	select {
	case e := <-errCh:
		t.Fatal(e)
	default:
	}

	// Verify Close() unblocks an in-flight blocked Read cleanly without handle race or panic.
	readDone := make(chan error, 1)
	go func() {
		var b [16]byte
		_, rErr := srv.Read(b[:])
		readDone <- rErr
	}()
	time.Sleep(20 * time.Millisecond)
	_ = srv.Close()
	_ = cli.Close()
	select {
	case <-readDone:
	case <-time.After(2 * time.Second):
		t.Fatalf("srv.Close() did not unblock pending Read")
	}
}
