//go:build !windows && !android

package tunnel

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type stubUnixPipeHandler struct {
	mu      sync.Mutex
	handled int
}

func (s *stubUnixPipeHandler) HandleControlPipeRequest(req PipeRequest) PipeResponse {
	s.mu.Lock()
	s.handled++
	s.mu.Unlock()
	if req.Action == PipeActionPing {
		return PipeResponse{OK: true}
	}
	if req.Action == PipeActionGetStatus {
		return PipeResponse{
			OK: true,
			Status: &PipeStatusReply{
				PipeReachable: true,
				HostName:      "UnixTestHost",
				Config: ServiceConfig{
					Token:       "secret-room-tok",
					ServerToken: "secret-srv-tok",
				},
			},
		}
	}
	return PipeResponse{OK: false, Error: "unsupported"}
}

func TestUnixControlPipeRoundTripRedactionAndStaleCleanup(t *testing.T) {
	tmpDir := t.TempDir()
	if len(tmpDir) > 75 {
		shortDir, err := os.MkdirTemp("/tmp", "ldqsock-")
		if err != nil {
			t.Fatalf("MkdirTemp: %v", err)
		}
		defer os.RemoveAll(shortDir)
		tmpDir = shortDir
	}
	sockPath := filepath.Join(tmpDir, "ctl.sock")

	// Simulate leftover stale socket file on disk prior to server startup.
	if err := os.WriteFile(sockPath, []byte("stale"), 0o600); err != nil {
		t.Fatalf("write stale file: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	h := &stubUnixPipeHandler{}
	stopAdmin, err := StartControlPipeServer(ctx, sockPath, h)
	if err != nil {
		t.Fatalf("StartControlPipeServer: %v", err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, cErr := CallControlPipe(ctx, sockPath, PipeRequest{Action: PipeActionPing})
			if cErr != nil || !resp.OK {
				t.Errorf("CallControlPipe ping failed: resp=%+v err=%v", resp, cErr)
			}
		}()
	}
	wg.Wait()

	statusSock := filepath.Join(tmpDir, "st.sock")
	stopStatus, err := StartStatusPipeServer(ctx, statusSock, NewRedactedStatusPipeHandler(h))
	if err != nil {
		stopAdmin()
		t.Fatalf("StartStatusPipeServer: %v", err)
	}
	defer stopStatus()

	stResp, err := CallControlPipe(ctx, statusSock, PipeRequest{Action: PipeActionGetStatus})
	if err != nil || !stResp.OK || stResp.Status == nil {
		stopAdmin()
		t.Fatalf("status pipe failed: resp=%+v err=%v", stResp, err)
	}
	if stResp.Status.Config.Token != "" || !stResp.Status.SecretsRedacted {
		stopAdmin()
		t.Fatalf("expected secrets redacted on status pipe, got %+v", stResp.Status)
	}
	blocked, err := CallControlPipe(ctx, statusSock, PipeRequest{Action: PipeActionApplyConfig})
	if err != nil || blocked.OK {
		stopAdmin()
		t.Fatalf("expected apply_config blocked on read-only status pipe, got %+v err=%v", blocked, err)
	}

	stopAdmin()
	if _, statErr := os.Stat(sockPath); !os.IsNotExist(statErr) {
		t.Fatalf("expected socket file %q removed after stop, err=%v", sockPath, statErr)
	}

	// Long Windows-style pipe names used in desktop tests must shorten within macOS sun_path limits.
	longPipe := `\\.\pipe\ldq-desktop-lightweight-very-long-test-pipe-name-1234567890-9876543210`
	resolvedLong := resolveUnixControlSocketPath(longPipe)
	if len(resolvedLong) > unixSocketMaxPathLen {
		t.Fatalf("expected resolved socket path <= %d bytes, got %d (%q)", unixSocketMaxPathLen, len(resolvedLong), resolvedLong)
	}
}
