//go:build linux

package platform

import "runtime"

// TotalRAMBytes returns host or cgroup-capped RAM bytes.
func TotalRAMBytes() uint64 {
	m, err := readLinuxMemoryMetrics("/proc", "/sys/fs/cgroup")
	if err != nil {
		return 0
	}
	return m.TotalBytes
}

// ReadMemoryMetrics reads Linux /proc/meminfo (+ cgroup v2) and /proc/pressure/memory PSI.
func ReadMemoryMetrics() (MemoryMetrics, error) {
	m, err := readLinuxMemoryMetrics("/proc", "/sys/fs/cgroup")
	if err != nil {
		m = MemoryMetrics{}
	}
	if p, ok := readFakePressure(); ok {
		m.Pressure = p
		m.PressureSource = "fake"
		err = nil
	}
	if pct, ok := readFakeFreePct(); ok {
		m.FreePct = pct
		m.FreeSource = "fake"
		err = nil
	}
	m.CPUs = runtime.NumCPU()
	if pct, ok := readFakeCPUPct(); ok {
		m.CPUPct = pct
		m.CPUSupported = true
		m.CPUSource = "fake"
	} else if pct, src, ok := defaultLinuxCPUSampler.read("/proc", m.CPUs); ok {
		m.CPUPct = pct
		m.CPUSupported = true
		m.CPUSource = src
	}
	return m, err
}

// ReadSwapSummary returns a formatted swap summary from /proc/meminfo.
func ReadSwapSummary() string {
	return readLinuxSwapSummary("/proc")
}
