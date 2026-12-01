//go:build !windows

package tunnel

import (
	"errors"
	"os"
)

func IsCurrentProcessElevatedOrSystem() bool {
	return os.Geteuid() == 0
}

func IsAccessDeniedError(err error) bool {
	return err != nil && errors.Is(err, os.ErrPermission)
}

func RestrictFileToServiceAdmins(string) error {
	return nil
}

func RestrictFileToCurrentUserAndAdmins(string) error {
	return nil
}
