//go:build windows

package tunnel

import (
	"context"
	"errors"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestSelectReclaimConsoleCandidate(t *testing.T) {
	cases := []struct {
		name       string
		consoleSID uint32
		sessions   []wtsSessionSnapshot
		wantSID    uint32
		wantOK     bool
		wantReason string
	}{
		{
			name:       "single disconnected RDP session while console is empty Winlogon",
			consoleSID: 4,
			sessions: []wtsSessionSnapshot{
				{SessionID: 0, State: windows.WTSDisconnected, WinStation: "Services", HasUserTok: false},
				{SessionID: 1, State: windows.WTSDisconnected, WinStation: "", HasUserTok: true},
				{SessionID: 4, State: windows.WTSActive, WinStation: "Console", HasUserTok: false},
			},
			wantSID: 1,
			wantOK:  true,
		},
		{
			name:       "single active RDP session while console is empty Winlogon",
			consoleSID: 3,
			sessions: []wtsSessionSnapshot{
				{SessionID: 1, State: windows.WTSActive, WinStation: "RDP-Tcp#0", HasUserTok: true},
				{SessionID: 3, State: windows.WTSActive, WinStation: "Console", HasUserTok: false},
			},
			wantSID: 1,
			wantOK:  true,
		},
		{
			name:       "multiple interactive user sessions skips ambiguous reclaim",
			consoleSID: 5,
			sessions: []wtsSessionSnapshot{
				{SessionID: 1, State: windows.WTSDisconnected, WinStation: "", HasUserTok: true},
				{SessionID: 2, State: windows.WTSDisconnected, WinStation: "", HasUserTok: true},
				{SessionID: 5, State: windows.WTSActive, WinStation: "Console", HasUserTok: false},
			},
			wantSID:    0,
			wantOK:     false,
			wantReason: "multiple_user_sessions",
		},
		{
			name:       "fresh boot with no logged-in user",
			consoleSID: 2,
			sessions: []wtsSessionSnapshot{
				{SessionID: 0, State: windows.WTSDisconnected, HasUserTok: false},
				{SessionID: 2, State: windows.WTSActive, WinStation: "Console", HasUserTok: false},
			},
			wantSID:    0,
			wantOK:     false,
			wantReason: "no_user_session",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sid, reason, ok := selectReclaimConsoleCandidate(tc.sessions, tc.consoleSID)
			if ok != tc.wantOK || sid != tc.wantSID {
				t.Fatalf("got (sid=%d, reason=%q, ok=%v), want (sid=%d, reason=%q, ok=%v)",
					sid, reason, ok, tc.wantSID, tc.wantReason, tc.wantOK)
			}
			if !ok && tc.wantReason != "" && reason != tc.wantReason {
				t.Fatalf("got reason=%q, want %q", reason, tc.wantReason)
			}
		})
	}
}

func TestReclaimConsoleSessionForStreamerFlow(t *testing.T) {
	t.Run("skips when console already has user token", func(t *testing.T) {
		calledConnect := false
		ok := reclaimConsoleSessionForStreamerWithOps(consoleReclaimOps{
			isServiceSessionZero: func() bool { return true },
			consoleSessionID:     func() uint32 { return 1 },
			hasUserToken:         func(sid uint32) bool { return sid == 1 },
			listSessions: func() ([]wtsSessionSnapshot, error) {
				t.Fatal("should not enumerate sessions when console already has user token")
				return nil, nil
			},
			connectSession: func(_, _ uint32) error {
				calledConnect = true
				return nil
			},
			lockConsoleSession: func(uint32) error { return nil },
			sleep:              func(time.Duration) {},
		})
		if ok || calledConnect {
			t.Fatalf("expected noop when console session already owns user token")
		}
	})

	t.Run("connects disconnected RDP session and enforces lock", func(t *testing.T) {
		curConsole := uint32(4)
		var lockedSID uint32
		var connectedFrom, connectedTo uint32
		ok := reclaimConsoleSessionForStreamerWithOps(consoleReclaimOps{
			isServiceSessionZero: func() bool { return true },
			consoleSessionID:     func() uint32 { return curConsole },
			hasUserToken:         func(sid uint32) bool { return sid == 1 },
			listSessions: func() ([]wtsSessionSnapshot, error) {
				return []wtsSessionSnapshot{
					{SessionID: 1, State: windows.WTSDisconnected, HasUserTok: true},
					{SessionID: 4, State: windows.WTSActive, WinStation: "Console", HasUserTok: false},
				}, nil
			},
			connectSession: func(sourceSID, consoleSID uint32) error {
				connectedFrom, connectedTo = sourceSID, consoleSID
				curConsole = sourceSID
				return nil
			},
			lockConsoleSession: func(sid uint32) error {
				lockedSID = sid
				return nil
			},
			sleep: func(time.Duration) {},
		})
		if !ok {
			t.Fatalf("expected reclaim to succeed")
		}
		if connectedFrom != 1 || connectedTo != 4 {
			t.Fatalf("got connect (%d -> %d), want (1 -> 4)", connectedFrom, connectedTo)
		}
		if lockedSID != 1 {
			t.Fatalf("expected lockConsoleSession to be called for session 1, got %d", lockedSID)
		}
	})

	t.Run("returns false cleanly when connect fails", func(t *testing.T) {
		locked := false
		ok := reclaimConsoleSessionForStreamerWithOps(consoleReclaimOps{
			isServiceSessionZero: func() bool { return true },
			consoleSessionID:     func() uint32 { return 3 },
			hasUserToken:         func(sid uint32) bool { return sid == 1 },
			listSessions: func() ([]wtsSessionSnapshot, error) {
				return []wtsSessionSnapshot{
					{SessionID: 1, State: windows.WTSDisconnected, HasUserTok: true},
					{SessionID: 3, State: windows.WTSActive, HasUserTok: false},
				}, nil
			},
			connectSession: func(_, _ uint32) error {
				return errors.New("access denied")
			},
			lockConsoleSession: func(uint32) error {
				locked = true
				return nil
			},
			sleep: func(time.Duration) {},
		})
		if ok || locked {
			t.Fatalf("expected reclaim to abort cleanly when connectSession fails")
		}
	})
}

func TestKillStreamerProcessRetireSerialization(t *testing.T) {
	doneCh := make(chan struct{})
	h := &HostService{
		closeCh: make(chan struct{}),
		streamerProc: &managedStreamerProc{
			doneCh: doneCh,
		},
	}

	killDone := make(chan struct{})
	go func() {
		h.killStreamerProcess()
		close(killDone)
	}()

	// Wait until killStreamerProcess publishes streamerRetireCh and drops streamerMu.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		h.streamerMu.Lock()
		ch := h.streamerRetireCh
		h.streamerMu.Unlock()
		if ch != nil {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	retireReturned := make(chan struct{})
	go func() {
		h.waitStreamerRetire(context.Background())
		close(retireReturned)
	}()

	select {
	case <-retireReturned:
		t.Fatalf("waitStreamerRetire returned before in-flight kill finished shutting down streamer")
	case <-time.After(80 * time.Millisecond):
	}

	close(doneCh)

	select {
	case <-killDone:
	case <-time.After(time.Second):
		t.Fatalf("killStreamerProcess did not exit after doneCh closed")
	}

	select {
	case <-retireReturned:
	case <-time.After(time.Second):
		t.Fatalf("waitStreamerRetire did not unblock after killStreamerProcess completed")
	}
}

