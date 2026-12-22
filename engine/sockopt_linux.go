//go:build linux

package engine

import (
	"syscall"

	"golang.org/x/sys/unix"
)

func socketControl(iface string, recvBuf int) func(network, address string, c syscall.RawConn) error {
	return func(network, address string, c syscall.RawConn) error {
		var ctrlErr error
		if err := c.Control(func(fd uintptr) {
			_ = unix.SetsockoptInt(int(fd), unix.IPPROTO_TCP, unix.TCP_NODELAY, 1)
			if recvBuf > 0 {
				_ = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_RCVBUF, recvBuf)
			}
			if iface != "" {
				ctrlErr = unix.BindToDevice(int(fd), iface)
			}
		}); err != nil {
			return err
		}
		return ctrlErr
	}
}
