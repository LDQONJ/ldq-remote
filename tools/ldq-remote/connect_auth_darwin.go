//go:build darwin && cgo

package main

/*
#cgo darwin LDFLAGS: -framework LocalAuthentication -framework Foundation
#include "connect_auth_darwin.h"
#include <stdlib.h>
*/
import "C"

import (
	"fmt"
	"strings"
	"unsafe"
)

func platformAuthenticateUser(title, subtitle string, preferForeground bool) error {
	reason := strings.TrimSpace(subtitle)
	if reason == "" {
		reason = strings.TrimSpace(title)
	}
	cReason := C.CString(reason)
	defer C.free(unsafe.Pointer(cReason))

	var errBuf [256]C.char
	rc := int(C.ldq_darwin_authenticate_owner(cReason, &errBuf[0], C.int(len(errBuf))))
	switch rc {
	case 0:
		return nil
	case 1:
		return errConnectAuthCanceled
	case 2:
		return errConnectAuthUnavailable
	default:
		msg := strings.TrimSpace(C.GoString(&errBuf[0]))
		if msg == "" {
			msg = "身份验证失败"
		}
		return fmt.Errorf("%s", msg)
	}
}
