//go:build !linux

package sysinfo

// diskMB is only implemented on Linux (the agent's target platform).
func diskMB() int64 { return 0 }

func diskPercent() float64 { return 0 }
