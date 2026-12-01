//go:build windows

package main

import (
	"encoding/binary"
	"fmt"
	"net"
	"syscall"
)

// bindToInterfaceIP binds the UDP socket to localIP and applies IP_UNICAST_IF so outbound
// packets bypass split/TUN VPN virtual adapters (like Clash Meta Tunnel) directly out of the physical NIC.
func applyBypassSocketOptions(conn *net.UDPConn, localIP net.IP, ifaceIndex int) error {
	if ifaceIndex <= 0 {
		return nil
	}
	raw, err := conn.SyscallConn()
	if err != nil {
		return err
	}
	var be [4]byte
	binary.BigEndian.PutUint32(be[:], uint32(ifaceIndex))
	netOrderInt := int(binary.LittleEndian.Uint32(be[:]))

	var sockErr error
	if ctrlErr := raw.Control(func(fd uintptr) {
		const ipProtoIP = 0
		const ipUnicastIf = 31
		sockErr = syscall.SetsockoptInt(syscall.Handle(fd), ipProtoIP, ipUnicastIf, netOrderInt)
	}); ctrlErr != nil {
		return ctrlErr
	}
	if sockErr != nil {
		return fmt.Errorf("setsockopt IP_UNICAST_IF(idx=%d): %w", ifaceIndex, sockErr)
	}
	return nil
}
