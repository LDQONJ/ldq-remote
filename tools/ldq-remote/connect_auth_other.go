//go:build !windows && !(darwin && cgo)

package main

func platformAuthenticateUser(title, subtitle string, preferForeground bool) error {
	return errConnectAuthUnavailable
}
