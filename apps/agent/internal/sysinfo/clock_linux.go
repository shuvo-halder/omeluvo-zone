//go:build linux

package sysinfo

import "syscall"

// staUnsync is STA_UNSYNC from <linux/timex.h>: set by the kernel when
// the clock is not synchronized to a reliable time source (NTP).
const staUnsync = 0x0040

// ClockSynchronized reports whether the kernel clock is NTP-synced
// (#70: a skewed clock breaks TLS verification and join-token expiry,
// so the agent warns loudly instead of failing mysteriously).
// known=false when the state cannot be determined.
func ClockSynchronized() (synced, known bool) {
	var tx syscall.Timex
	if _, err := syscall.Adjtimex(&tx); err != nil {
		return false, false
	}
	return tx.Status&staUnsync == 0, true
}
