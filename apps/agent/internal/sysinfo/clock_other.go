//go:build !linux

package sysinfo

// ClockSynchronized is only implemented on Linux (the agent's target).
func ClockSynchronized() (synced, known bool) { return false, false }
