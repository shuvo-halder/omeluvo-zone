// Package sysinfo collects best-effort host information for the agent.
// Unsupported values are reported as zero rather than failing.
package sysinfo

import (
	"os"
	"runtime"
	"strconv"
	"strings"
)

// Capacity mirrors the panel API's capacity object.
type Capacity struct {
	CPUCores int   `json:"cpu_cores"`
	MemoryMB int64 `json:"memory_mb"`
	DiskMB   int64 `json:"disk_mb"`
}

// Info is everything the agent reports about its host.
type Info struct {
	Hostname string
	OS       string
	Arch     string
	Capacity Capacity
}

// Collect gathers hostname, OS/arch, CPU cores, memory, and disk size.
func Collect() Info {
	hostname, _ := os.Hostname()
	return Info{
		Hostname: hostname,
		OS:       runtime.GOOS,
		Arch:     runtime.GOARCH,
		Capacity: Capacity{
			CPUCores: runtime.NumCPU(),
			MemoryMB: memoryMB(),
			DiskMB:   diskMB(),
		},
	}
}

// memoryMB reads total RAM from /proc/meminfo (Linux). Zero elsewhere.
func memoryMB() int64 {
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(data), "\n") {
		if !strings.HasPrefix(line, "MemTotal:") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			return 0
		}
		kb, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil {
			return 0
		}
		return kb / 1024
	}
	return 0
}
