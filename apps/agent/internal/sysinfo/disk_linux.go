//go:build linux

package sysinfo

import "syscall"

// diskMB returns the total size of the root filesystem in MiB.
func diskMB() int64 {
	var stat syscall.Statfs_t
	if err := syscall.Statfs("/", &stat); err != nil {
		return 0
	}
	return int64(stat.Blocks) * int64(stat.Bsize) / (1024 * 1024)
}
