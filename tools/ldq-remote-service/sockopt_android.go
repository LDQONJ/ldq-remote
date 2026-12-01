//go:build android && cgo

package tunnel

/*
#cgo android LDFLAGS: -landroid
#include <stdint.h>
#include <errno.h>
#include <android/multinetwork.h>

static int ldq_bind_fd_to_network(uint64_t net_handle, int fd) {
	if (net_handle == 0 || fd < 0) {
		return 0;
	}
	if (android_setsocknetwork((net_handle_t)net_handle, fd) != 0) {
		return errno != 0 ? errno : -1;
	}
	return 0;
}
*/
import "C"

import (
	"fmt"
	"net"
	"syscall"
)

// bindUDPConnToAndroidNetwork pins a UDP socket fd to an Android physical network handle
// via NDK android_setsocknetwork so LAN discovery and direct traffic bypass active VPN TUN routes.
func bindUDPConnToAndroidNetwork(conn *net.UDPConn, netHandle uint64) error {
	if conn == nil || netHandle == 0 {
		return nil
	}
	rawConn, err := conn.SyscallConn()
	if err != nil {
		return err
	}
	var bindErrno int
	if ctrlErr := rawConn.Control(func(fd uintptr) {
		bindErrno = int(C.ldq_bind_fd_to_network(C.uint64_t(netHandle), C.int(fd)))
	}); ctrlErr != nil {
		return ctrlErr
	}
	if bindErrno != 0 {
		if bindErrno < 0 {
			return fmt.Errorf("android_setsocknetwork(handle=%d) failed", netHandle)
		}
		return fmt.Errorf("android_setsocknetwork(handle=%d): %w", netHandle, syscall.Errno(bindErrno))
	}
	return nil
}
