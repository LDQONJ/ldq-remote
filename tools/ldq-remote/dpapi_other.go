//go:build !windows

package main

func protectProfileSecret(plain string) (string, error) {
	return plain, nil
}

func unprotectProfileSecret(stored string) (string, bool, error) {
	return stored, false, nil
}

func isDesktopRemoteSession() bool {
	return false
}
