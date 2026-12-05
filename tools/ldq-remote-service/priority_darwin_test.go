//go:build darwin

package tunnel

import "testing"

func TestEnableHostRealtimeSchedulingDarwin(t *testing.T) {
	cleanup := EnableHostRealtimeScheduling()
	if cleanup == nil {
		t.Fatal("expected non-nil cleanup from EnableHostRealtimeScheduling")
	}
	defer cleanup()
}
