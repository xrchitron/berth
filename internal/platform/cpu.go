package platform

import (
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultCPUColdStartWait   = 40 * time.Millisecond
	defaultCPUMinSampleWindow = 250 * time.Millisecond
)

type cpuTickTotals struct {
	busy  uint64
	total uint64
}

func clampCPUPct(v int) int {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

func computeCPUBusyPct(prev, curr cpuTickTotals) (int, bool) {
	if curr.total <= prev.total || curr.busy < prev.busy {
		return 0, false
	}
	busyDelta := curr.busy - prev.busy
	totalDelta := curr.total - prev.total
	if totalDelta == 0 {
		return 0, false
	}
	pct := int((busyDelta*100 + totalDelta/2) / totalDelta)
	return clampCPUPct(pct), true
}

func loadAvgToCPUPct(load1 float64, cpus int) int {
	if load1 <= 0 || cpus <= 0 {
		return 0
	}
	pct := int(math.Round((load1 / float64(cpus)) * 100.0))
	return clampCPUPct(pct)
}

// parseLinuxProcStatCPU parses the aggregate "cpu " line from /proc/stat.
// Busy ticks are user + nice + system + irq + softirq + steal; idle ticks are idle + iowait.
// guest and guest_nice are already included in user and nice by the Linux kernel.
func parseLinuxProcStatCPU(content string) (cpuTickTotals, bool) {
	for _, line := range strings.Split(content, "\n") {
		if !strings.HasPrefix(line, "cpu ") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 5 {
			return cpuTickTotals{}, false
		}
		vals := make([]uint64, 8)
		for i := 0; i < 8 && i+1 < len(fields); i++ {
			v, err := strconv.ParseUint(fields[i+1], 10, 64)
			if err != nil {
				return cpuTickTotals{}, false
			}
			vals[i] = v
		}
		// fields after "cpu": 0=user, 1=nice, 2=system, 3=idle, 4=iowait, 5=irq, 6=softirq, 7=steal
		busy := vals[0] + vals[1] + vals[2] + vals[5] + vals[6] + vals[7]
		idle := vals[3] + vals[4]
		return cpuTickTotals{
			busy:  busy,
			total: busy + idle,
		}, true
	}
	return cpuTickTotals{}, false
}

func parseLinuxLoadAvg1(content string) (float64, bool) {
	fields := strings.Fields(content)
	if len(fields) == 0 {
		return 0, false
	}
	v, err := strconv.ParseFloat(fields[0], 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0, false
	}
	return v, true
}

type linuxCPUSampler struct {
	mu          sync.Mutex
	hasPrev     bool
	prev        cpuTickTotals
	prevTime    time.Time
	hasLastPct  bool
	lastPct     int
	lastSource  string
	coldWait    time.Duration
	minInterval time.Duration
}

var defaultLinuxCPUSampler = linuxCPUSampler{
	coldWait:    defaultCPUColdStartWait,
	minInterval: defaultCPUMinSampleWindow,
}

func (s *linuxCPUSampler) read(procRoot string, cpus int) (int, string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	readStat := func() (cpuTickTotals, bool) {
		raw, err := os.ReadFile(filepath.Join(procRoot, "stat"))
		if err != nil {
			return cpuTickTotals{}, false
		}
		return parseLinuxProcStatCPU(string(raw))
	}

	readLoadFallback := func() (int, string, bool) {
		raw, err := os.ReadFile(filepath.Join(procRoot, "loadavg"))
		if err != nil {
			return 0, "", false
		}
		load1, ok := parseLinuxLoadAvg1(string(raw))
		if !ok {
			return 0, "", false
		}
		return loadAvgToCPUPct(load1, cpus), "proc_loadavg", true
	}

	if !s.hasPrev {
		t1, ok := readStat()
		if !ok {
			return readLoadFallback()
		}
		if s.coldWait > 0 {
			time.Sleep(s.coldWait)
			if t2, ok2 := readStat(); ok2 {
				s.prev = t2
				s.prevTime = time.Now()
				s.hasPrev = true
				if pct, okDelta := computeCPUBusyPct(t1, t2); okDelta {
					s.lastPct = pct
					s.lastSource = "proc_stat"
					s.hasLastPct = true
					return pct, "proc_stat", true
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
		if pct, src, okLoad := readLoadFallback(); okLoad {
			s.lastPct = pct
			s.lastSource = src
			s.hasLastPct = true
			return pct, src, true
		}
		return 0, "proc_stat", true
	}

	// Avoid quantization spikes from back-to-back calls within a few milliseconds.
	if s.hasLastPct && s.minInterval > 0 && time.Since(s.prevTime) < s.minInterval {
		return s.lastPct, s.lastSource, true
	}

	curr, ok := readStat()
	if !ok {
		if pct, src, okLoad := readLoadFallback(); okLoad {
			s.lastPct = pct
			s.lastSource = src
			s.hasLastPct = true
			return pct, src, true
		}
		if s.hasLastPct {
			return s.lastPct, s.lastSource, true
		}
		return 0, "", false
	}

	if pct, okDelta := computeCPUBusyPct(s.prev, curr); okDelta {
		s.prev = curr
		s.prevTime = time.Now()
		s.lastPct = pct
		s.lastSource = "proc_stat"
		s.hasLastPct = true
		return pct, "proc_stat", true
	}
	// Called within the same kernel tick: return last computed reading without discarding prev.
	if curr.total == s.prev.total {
		if s.hasLastPct {
			return s.lastPct, s.lastSource, true
		}
		return 0, "proc_stat", true
	}
	// Counter reset/wrap: re-anchor baseline.
	s.prev = curr
	s.prevTime = time.Now()
	if pct, src, okLoad := readLoadFallback(); okLoad {
		s.lastPct = pct
		s.lastSource = src
		s.hasLastPct = true
		return pct, src, true
	}
	if s.hasLastPct {
		return s.lastPct, s.lastSource, true
	}
	return 0, "proc_stat", true
}
