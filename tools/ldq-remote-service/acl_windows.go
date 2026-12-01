//go:build windows

package tunnel

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"golang.org/x/sys/windows"
)

func IsCurrentProcessElevatedOrSystem() bool {
	tok := windows.GetCurrentProcessToken()
	if tok.IsElevated() {
		return true
	}
	tu, err := tok.GetTokenUser()
	if err != nil || tu == nil || tu.User.Sid == nil {
		return false
	}
	sysSID, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		return false
	}
	return windows.EqualSid(tu.User.Sid, sysSID)
}

func IsAccessDeniedError(err error) bool {
	return err != nil && (errors.Is(err, os.ErrPermission) || errors.Is(err, windows.ERROR_ACCESS_DENIED))
}

func currentProcessUserSIDString() (string, error) {
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil || tu == nil || tu.User.Sid == nil {
		return "", fmt.Errorf("query process user SID: %w", err)
	}
	return tu.User.Sid.String(), nil
}

func currentUserOnlyPipeSDDL() string {
	sid, err := currentProcessUserSIDString()
	if err != nil || sid == "" {
		return systemAdminOnlyPipeSDDL
	}
	return fmt.Sprintf("D:(A;;GA;;;SY)(A;;GA;;;BA)(A;;GA;;;%s)", sid)
}

func applyProtectedFileSDDL(path, sddl string) error {
	if strings.TrimSpace(path) == "" || strings.TrimSpace(sddl) == "" {
		return nil
	}
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return fmt.Errorf("parse file SDDL: %w", err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return fmt.Errorf("extract DACL: %w", err)
	}
	return windows.SetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil,
		nil,
		dacl,
		nil,
	)
}

// RestrictFileToServiceAdmins strips inherited NTFS ACLs so only SYSTEM and Administrators
// (plus current non-elevated owner during unprivileged dev/test runs) can access host secrets.
func RestrictFileToServiceAdmins(path string) error {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	if IsCurrentProcessElevatedOrSystem() {
		return applyProtectedFileSDDL(path, "D:P(A;;FA;;;SY)(A;;FA;;;BA)")
	}
	return RestrictFileToCurrentUserAndAdmins(path)
}

// RestrictFileToCurrentUserAndAdmins strips inherited NTFS ACLs while preserving access
// for the current desktop user alongside SYSTEM and Administrators.
func RestrictFileToCurrentUserAndAdmins(path string) error {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	sid, err := currentProcessUserSIDString()
	if err != nil || sid == "" {
		return applyProtectedFileSDDL(path, "D:P(A;;FA;;;SY)(A;;FA;;;BA)")
	}
	return applyProtectedFileSDDL(path, fmt.Sprintf("D:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;FA;;;%s)", sid))
}
