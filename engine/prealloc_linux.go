//go:build linux

package engine

import (
	"os"

	"golang.org/x/sys/unix"
)

// PreallocateFile allocates disk space according to aria2c's --file-allocation mode.
// Supported modes: "none", "trunc", "falloc", "prealloc".
func PreallocateFile(f *os.File, size int64, mode string) error {
	if size <= 0 {
		return nil
	}
	switch mode {
	case "none":
		return nil
	case "trunc":
		return f.Truncate(size)
	case "falloc", "":
		// Fallocate is O(1) on ext4/xfs/btrfs/tmpfs and avoids fragmentation without zero-fill I/O.
		if err := unix.Fallocate(int(f.Fd()), 0, 0, size); err != nil {
			// Fallback to truncate if filesystem does not support fallocate (e.g. some FUSE/NFS).
			return f.Truncate(size)
		}
		return nil
	case "prealloc":
		if err := unix.Fallocate(int(f.Fd()), 0, 0, size); err != nil {
			return f.Truncate(size)
		}
		return nil
	default:
		return f.Truncate(size)
	}
}
