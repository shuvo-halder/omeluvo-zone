package sysinfo

import (
	"os"
	"strconv"
	"strings"
	"sync"
)

// Metrics is a point-in-time host usage sample (percentages 0-100).
type Metrics struct {
	CPUPercent    float64 `json:"cpu_percent"`
	MemoryPercent float64 `json:"memory_percent"`
	MemoryUsedMB  float64 `json:"memory_used_mb"`
	DiskPercent   float64 `json:"disk_percent"`
}

var (
	cpuMu       sync.Mutex
	lastIdle    uint64
	lastTotal   uint64
	haveCPULast bool
)

// SampleMetrics reads /proc/stat, /proc/meminfo and statfs("/"). CPU% is
// computed against the previous sample (first sample reports 0).
func SampleMetrics() Metrics {
	var m Metrics
	if idle, total, ok := readCPU(); ok {
		cpuMu.Lock()
		if haveCPULast && total > lastTotal {
			dTotal := float64(total - lastTotal)
			dIdle := float64(idle - lastIdle)
			m.CPUPercent = (1 - dIdle/dTotal) * 100
			if m.CPUPercent < 0 {
				m.CPUPercent = 0
			}
			if m.CPUPercent > 100 {
				m.CPUPercent = 100
			}
		}
		lastIdle, lastTotal, haveCPULast = idle, total, true
		cpuMu.Unlock()
	}
	if totalKB, availKB, ok := readMem(); ok && totalKB > 0 {
		usedKB := totalKB - availKB
		m.MemoryPercent = float64(usedKB) / float64(totalKB) * 100
		m.MemoryUsedMB = float64(usedKB) / 1024
	}
	m.DiskPercent = diskPercent()
	return m
}

func readCPU() (idle, total uint64, ok bool) {
	data, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0, 0, false
	}
	for _, line := range strings.Split(string(data), "\n") {
		if !strings.HasPrefix(line, "cpu ") {
			continue
		}
		fields := strings.Fields(line)[1:]
		for i, f := range fields {
			v, err := strconv.ParseUint(f, 10, 64)
			if err != nil {
				return 0, 0, false
			}
			total += v
			if i == 3 || i == 4 { // idle + iowait
				idle += v
			}
		}
		return idle, total, total > 0
	}
	return 0, 0, false
}

func readMem() (totalKB, availKB uint64, ok bool) {
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, 0, false
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		v, _ := strconv.ParseUint(fields[1], 10, 64)
		switch fields[0] {
		case "MemTotal:":
			totalKB = v
		case "MemAvailable:":
			availKB = v
		}
	}
	return totalKB, availKB, totalKB > 0
}
