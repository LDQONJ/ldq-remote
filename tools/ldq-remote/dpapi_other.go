//go:build !windows

package main

import tunnel "com.ldq/ldq-tunnel"

func protectProfileSecret(plain string) (string, error) {
	return tunnel.ProtectProfileSecret(plain)
}

func unprotectProfileSecret(stored string) (plain string, wasPlaintext bool, err error) {
	return tunnel.UnprotectProfileSecret(stored)
}

func isDesktopRemoteSession() bool {
	return false
}
