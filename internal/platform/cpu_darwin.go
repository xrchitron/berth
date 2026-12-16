//go:build darwin

package platform

import (
	"encoding/binary"
	"fmt"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"golang.org/x/sys/unix"
)

// Constants from macOS SDK <mach/host_info.h> and <mach/machine.h>.
const (
	hostCPULoadInfoFlavor = 3 // HOST_CPU_LOAD_INFO
	hostCPULoadInfoCount  = 4 // HOST_CPU_LOAD_INFO_COUNT (sizeof(host_cpu_load_info_data_t) / sizeof(integer_t))

	cpuStateUser   = 0 // CPU_STATE_USER
	cpuStateSystem = 1 // CPU_STATE_SYSTEM
	cpuStateIdle   = 2 // CPU_STATE_IDLE
	cpuStateNice   = 3 // CPU_STATE_NICE
)

// hostCPULoadInfo mirrors Darwin's <mach/host_info.h> struct host_cpu_load_info (16 bytes).
type hostCPULoadInfo struct {
	CPUTicks [4]uint32
}

var (
	darwinCPUInitOnce sync.Once
	machHostSelfFn    func() uint32
	hostStatisticsFn  func(host uint32, flavor int32, info unsafe.Pointer, count *uint32) int32
	darwinHostPort    uint32
	darwinCPUInitErr  error
)

func initDarwinCPU() {
	darwinCPUInitOnce.Do(func() {
		lib, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			darwinCPUInitErr = fmt.Errorf("dlopen libSystem.B.dylib: %w", err)
			return
		}
		purego.RegisterLibFunc(&machHostSelfFn, lib, "mach_host_self")
		purego.RegisterLibFunc(&hostStatisticsFn, lib, "host_statistics")
		darwinHostPort = machHostSelfFn()
	})
}

func readDarwinHostCPULoadInfo() (hostCPULoadInfo, error) {
	initDarwinCPU()
	if darwinCPUInitErr != nil {
		return hostCPULoadInfo{}, darwinCPUInitErr
	}
	var info hostCPULoadInfo
	count := uint32(hostCPULoadInfoCount)
	kr := hostStatisticsFn(darwinHostPort, hostCPULoadInfoFlavor, unsafe.Pointer(&info), &count)
	if kr != 0 {
		return hostCPULoadInfo{}, fmt.Errorf("host_statistics(HOST_CPU_LOAD_INFO) returned kern_return_t %d", kr)
	}
	if count < hostCPULoadInfoCount {
		return hostCPULoadInfo{}, fmt.Errorf("host_statistics returned short count %d", count)
	}
	return info, nil
}

// computeDarwinCPUBusyPct computes instantaneous CPU busy % from two Mach tick snapshots.
// Uses uint32 modular subtraction so 32-bit natural_t wraparound after long uptime stays accurate.
func computeDarwinCPUBusyPct(prev, curr hostCPULoadInfo) (int, bool) {
	dUser := uint64(curr.CPUTicks[cpuStateUser] - prev.CPUTicks[cpuStateUser])
	dSys := uint64(curr.CPUTicks[cpuStateSystem] - prev.CPUTicks[cpuStateSystem])
	dIdle := uint64(curr.CPUTicks[cpuStateIdle] - prev.CPUTicks[cpuStateIdle])
	dNice := uint64(curr.CPUTicks[cpuStateNice] - prev.CPUTicks[cpuStateNice])
	busy := dUser + dSys + dNice
	total := busy + dIdle
	if total == 0 {
		return 0, false
	}
	pct := int((busy*100 + total/2) / total)
	return clampCPUPct(pct), true
}

func readDarwinLoadAvgCPUPct(cpus int) (int, bool) {
	raw, err := unix.SysctlRaw("vm.loadavg")
	if err != nil || len(raw) < 24 {
		return 0, false
	}
	// struct loadavg on 64-bit Darwin: uint32 ldavg[3] (12 bytes) + 4 bytes pad + int64 fscale (8 bytes).
	ldavg0 := binary.LittleEndian.Uint32(raw[0:4])
	fscale := binary.LittleEndian.Uint64(raw[16:24])
	if fscale == 0 {
		return 0, false
	}
	load1 := float64(ldavg0) / float64(fscale)
	return loadAvgToCPUPct(load1, cpus), true
}

type darwinCPUSampler struct {
	mu          sync.Mutex
	hasPrev     bool
	prev        hostCPULoadInfo
	prevTime    time.Time
	hasLastPct  bool
	lastPct     int
	lastSource  string
	coldWait    time.Duration
	minInterval time.Duration
}

var defaultDarwinCPUSampler = darwinCPUSampler{
	coldWait:    defaultCPUColdStartWait,
	minInterval: defaultCPUMinSampleWindow,
}

func (s *darwinCPUSampler) read(cpus int) (int, string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.hasPrev {
		t1, err := readDarwinHostCPULoadInfo()
		if err != nil {
			if pct, ok := readDarwinLoadAvgCPUPct(cpus); ok {
				return pct, "sysctl_loadavg", true
			}
			return 0, "", false
		}
		if s.coldWait > 0 {
			time.Sleep(s.coldWait)
			if t2, err2 := readDarwinHostCPULoadInfo(); err2 == nil {
				s.prev = t2
				s.prevTime = time.Now()
				s.hasPrev = true
				if pct, ok := computeDarwinCPUBusyPct(t1, t2); ok {
					s.lastPct = pct
					s.lastSource = "host_statistics"
					s.hasLastPct = true
					return pct, "host_statistics", true
				}
			} else {
				s.prev = t1
				s.prevTime = time.Now()
				s.hasPrev = true
			}
		} else {
			s.prev = t1
			s.prevTime = time.Now()
			s.hasPrev = true
		}
		if pct, ok := readDarwinLoadAvgCPUPct(cpus); ok {
			s.lastPct = pct
			s.lastSource = "sysctl_loadavg"
			s.hasLastPct = true
			return pct, "sysctl_loadavg", true
		}
		return 0, "host_statistics", true
	}

	// Avoid quantization spikes (e.g. 0% or 100% from a 1-tick delta) when status/admit polls
	// arrive milliseconds after the daemon's periodic tick.
	if s.hasLastPct && s.minInterval > 0 && time.Since(s.prevTime) < s.minInterval {
		return s.lastPct, s.lastSource, true
	}

	curr, err := readDarwinHostCPULoadInfo()
	if err != nil {
		if pct, ok := readDarwinLoadAvgCPUPct(cpus); ok {
			s.lastPct = pct
			s.lastSource = "sysctl_loadavg"
			s.hasLastPct = true
			return pct, "sysctl_loadavg", true
		}
		if s.hasLastPct {
			return s.lastPct, s.lastSource, true
		}
		return 0, "", false
	}

	if pct, ok := computeDarwinCPUBusyPct(s.prev, curr); ok {
		s.prev = curr
		s.prevTime = time.Now()
		s.lastPct = pct
		s.lastSource = "host_statistics"
		s.hasLastPct = true
		return pct, "host_statistics", true
	}
	// Called within the same kernel tick window: return last computed reading without overwriting baseline.
	if s.hasLastPct {
		return s.lastPct, s.lastSource, true
	}
	if pct, ok := readDarwinLoadAvgCPUPct(cpus); ok {
		return pct, "sysctl_loadavg", true
	}
	return 0, "host_statistics", true
}

func populateDarwinCPU(m *MemoryMetrics) {
	cpus := runtime.NumCPU()
	m.CPUs = cpus
	if pct, ok := readFakeCPUPct(); ok {
		m.CPUPct = pct
		m.CPUSupported = true
		m.CPUSource = "fake"
		return
	}
	if pct, src, ok := defaultDarwinCPUSampler.read(cpus); ok {
		m.CPUPct = pct
		m.CPUSupported = true
		m.CPUSource = src
	}
}
