//go:build !android || !cgo

package tunnel

import "net"

func bindUDPConnToAndroidNetwork(conn *net.UDPConn, netHandle uint64) error {
	return nil
}
