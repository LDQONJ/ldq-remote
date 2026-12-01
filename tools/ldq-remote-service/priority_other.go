//go:build !windows

package tunnel

// EnableHostRealtimeScheduling is a no-op on non-Windows hosts.
func EnableHostRealtimeScheduling() func() {
	return func() {}
}
