//go:build !linux

package engine

import "syscall"

func socketControl(iface string, recvBuf int, dscp int) func(network, address string, c syscall.RawConn) error {
	return nil
}
