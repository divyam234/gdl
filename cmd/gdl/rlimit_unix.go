//go:build unix

package main

import "syscall"

func setRLimitNoFile(limit int) error {
	if limit <= 0 {
		return nil
	}
	var rl syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &rl); err != nil {
		return err
	}
	want := uint64(limit)
	if rl.Max > 0 && want > rl.Max {
		want = rl.Max
	}
	rl.Cur = want
	return syscall.Setrlimit(syscall.RLIMIT_NOFILE, &rl)
}

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}
