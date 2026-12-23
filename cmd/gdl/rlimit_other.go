//go:build !unix

package main

func setRLimitNoFile(limit int) error {
	return nil
}

func processAlive(pid int) bool {
	return true
}
