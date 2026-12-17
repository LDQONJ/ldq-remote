//go:build !windows && !darwin

package tunnel

// EnableHostRealtimeScheduling is a no-op on non-Windows/non-Darwin hosts.
func EnableHostRealtimeScheduling() func() {
	return func() {}
}

func acquireHighResTimer() func() {
	return func() {}
}
