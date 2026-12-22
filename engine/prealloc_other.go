//go:build !linux

package engine

import "os"

// PreallocateFile allocates disk space on non-Linux platforms.
func PreallocateFile(f *os.File, size int64, mode string) error {
	if size <= 0 || mode == "none" {
		return nil
	}
	return f.Truncate(size)
}
