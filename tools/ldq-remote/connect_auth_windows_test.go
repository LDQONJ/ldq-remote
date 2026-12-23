//go:build windows

package main

import "testing"

func TestCheckWindowsHelloAvailabilitySmoke(t *testing.T) {
	avail, err := checkWindowsHelloAvailability()
	if err != nil {
		t.Fatalf("checkWindowsHelloAvailability failed: %v", err)
	}
	if avail > 4 {
		t.Fatalf("unexpected availability enum value: %d", avail)
	}
	t.Logf("UserConsentVerifier availability=%d", avail)
}
