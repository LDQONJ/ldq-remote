//go:build !windows

package main

import "net"

func applyBypassSocketOptions(conn *net.UDPConn, localIP net.IP, ifaceIndex int) error {
	return nil
}
