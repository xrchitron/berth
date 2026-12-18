package platform

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func readLinuxMemoryMetrics(procRoot, cgroupRoot string) (MemoryMetrics, error) {
	meminfoRaw, err := os.ReadFile(filepath.Join(procRoot, "meminfo"))
	if err != nil {
		return MemoryMetrics{}, fmt.Errorf("read %s/meminfo: %w", procRoot, err)
	}
	memTotalKB, memAvailKB, memFreeKB := parseLinuxMeminfo(string(meminfoRaw))
	if memTotalKB == 0 {
		return MemoryMetrics{}, fmt.Errorf("MemTotal missing in %s/meminfo", procRoot)
	}
	if memAvailKB == 0 {
		memAvailKB = memFreeKB
	}

	totalBytes := memTotalKB * 1024
	availBytes := memAvailKB * 1024
	freeSource := "proc_meminfo"

	// Apply cgroup v2 memory cap when running inside a constrained container.
	if cgMax, cgCur, ok := readCgroupV2Memory(cgroupRoot); ok && cgMax > 0 && cgMax < totalBytes {
		totalBytes = cgMax
		var cgAvail uint64
		if cgMax > cgCur {
			cgAvail = cgMax - cgCur
		}
		if cgAvail < availBytes {
			availBytes = cgAvail
		}
		freeSource = "cgroup_v2"
	}

	freePct := int((availBytes * 100) / totalBytes)
	if freePct > 100 {
		freePct = 100
	}

	pressure, pressureSource := readLinuxPSI(procRoot, freePct)
	return MemoryMetrics{
		FreePct:        freePct,
		Pressure:       pressure,
		TotalBytes:     totalBytes,
		TotalMB:        int(totalBytes / (1024 * 1024)),
		FreeSource:     freeSource,
		PressureSource: pressureSource,
	}, nil
}

func readLinuxSwapSummary(procRoot string) string {
	raw, err := os.ReadFile(filepath.Join(procRoot, "meminfo"))
	if err != nil {
		return "unavailable"
	}
	var swapTotalKB, swapFreeKB uint64
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		val, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			continue
		}
		switch fields[0] {
		case "SwapTotal:":
			swapTotalKB = val
		case "SwapFree:":
			swapFreeKB = val
		}
	}
	var usedKB uint64
	if swapTotalKB > swapFreeKB {
		usedKB = swapTotalKB - swapFreeKB
	}
	return fmt.Sprintf("total = %.2fM  used = %.2fM  free = %.2fM",
		float64(swapTotalKB)/1024.0, float64(usedKB)/1024.0, float64(swapFreeKB)/1024.0)
}

func parseLinuxMeminfo(content string) (totalKB, availKB, freeKB uint64) {
	for _, line := range strings.Split(content, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		val, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			continue
		}
		switch fields[0] {
		case "MemTotal:":
			totalKB = val
		case "MemAvailable:":
			availKB = val
		case "MemFree:":
			freeKB = val
		}
	}
	return totalKB, availKB, freeKB
}

func readCgroupV2Memory(cgroupRoot string) (maxBytes, currentBytes uint64, ok bool) {
	maxRaw, err := os.ReadFile(filepath.Join(cgroupRoot, "memory.max"))
	if err != nil {
		return 0, 0, false
	}
	maxStr := strings.TrimSpace(string(maxRaw))
	if maxStr == "" || maxStr == "max" {
		return 0, 0, false
	}
	maxVal, err := strconv.ParseUint(maxStr, 10, 64)
	if err != nil {
		return 0, 0, false
	}
	curRaw, err := os.ReadFile(filepath.Join(cgroupRoot, "memory.current"))
	if err != nil {
		return 0, 0, false
	}
	curVal, err := strconv.ParseUint(strings.TrimSpace(string(curRaw)), 10, 64)
	if err != nil {
		return 0, 0, false
	}
	return maxVal, curVal, true
}

func readLinuxPSI(procRoot string, freePct int) (PressureLevel, string) {
	raw, err := os.ReadFile(filepath.Join(procRoot, "pressure", "memory"))
	if err == nil {
		for _, line := range strings.Split(string(raw), "\n") {
			if !strings.HasPrefix(line, "some ") {
				continue
			}
			for _, field := range strings.Fields(line) {
				if strings.HasPrefix(field, "avg10=") {
					avg, err := strconv.ParseFloat(strings.TrimPrefix(field, "avg10="), 64)
					if err == nil {
						switch {
						case avg >= 30.0:
							return PressureCritical, "psi"
						case avg >= 10.0:
							return PressureWarn, "psi"
						default:
							return PressureNormal, "psi"
						}
					}
				}
			}
		}
	}
	// Fallback when PSI is disabled in the kernel.
	switch {
	case freePct < 10:
		return PressureCritical, "free_pct_fallback"
	case freePct < 25:
		return PressureWarn, "free_pct_fallback"
	default:
		return PressureNormal, "free_pct_fallback"
	}
}

func readLinuxProcessTreeFootprint(procRoot string, rootPID int, pageSize uint64) (FootprintSample, error) {
	entries, err := os.ReadDir(procRoot)
	if err != nil {
		return FootprintSample{}, fmt.Errorf("read %s: %w", procRoot, err)
	}
	if pageSize == 0 {
		pageSize = 4096
	}

	children := make(map[int][]int)
	rssPages := make(map[int]uint64)
	exists := make(map[int]bool)

	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 0 {
			continue
		}
		statRaw, err := os.ReadFile(filepath.Join(procRoot, e.Name(), "stat"))
		if err != nil {
			continue
		}
		ppid, rss, ok := parseLinuxProcStat(string(statRaw))
		if !ok {
			continue
		}
		exists[pid] = true
		rssPages[pid] = rss
		children[ppid] = append(children[ppid], pid)
	}

	if !exists[rootPID] {
		return FootprintSample{Method: "smaps_rollup"}, nil
	}

	// BFS over descendants rooted at rootPID.
	queue := []int{rootPID}
	seen := map[int]bool{rootPID: true}
	var tree []int
	for len(queue) > 0 {
		p := queue[0]
		queue = queue[1:]
		tree = append(tree, p)
		for _, ch := range children[p] {
			if !seen[ch] {
				seen[ch] = true
				queue = append(queue, ch)
			}
		}
	}

	var totalBytes uint64
	usedSmaps := false
	for _, pid := range tree {
		if pssBytes, ok := readLinuxSmapsRollupBytes(filepath.Join(procRoot, strconv.Itoa(pid), "smaps_rollup")); ok {
			totalBytes += pssBytes
			usedSmaps = true
		} else {
			totalBytes += rssPages[pid] * pageSize
		}
	}

	method := "proc_stat_rss"
	if usedSmaps {
		method = "smaps_rollup"
	}
	return FootprintSample{
		CurrentBytes:     totalBytes,
		LifetimeMaxBytes: totalBytes,
		ProcessCount:     len(tree),
		Method:           method,
	}, nil
}

// parseLinuxProcStat extracts ppid (field 4) and rss in pages (field 24) from /proc/<pid>/stat.
// Handles process names containing spaces or parentheses by locating the last ')'.
func parseLinuxProcStat(content string) (ppid int, rss uint64, ok bool) {
	rparen := strings.LastIndexByte(content, ')')
	if rparen < 0 || rparen+2 >= len(content) {
		return 0, 0, false
	}
	fields := strings.Fields(content[rparen+1:])
	// fields[0] is field 3 (state), fields[1] is field 4 (ppid), fields[21] is field 24 (rss).
	if len(fields) < 22 {
		return 0, 0, false
	}
	p, err := strconv.Atoi(fields[1])
	if err != nil {
		return 0, 0, false
	}
	r, err := strconv.ParseUint(fields[21], 10, 64)
	if err != nil {
		return 0, 0, false
	}
	return p, r, true
}

// parseLinuxProcStatStartTime extracts the immutable starttime (field 22, in clock ticks)
// from /proc/<pid>/stat, returning ok=false for malformed input or zombie ('Z') processes.
// Handles process names containing spaces, newlines, or parentheses by locating the last ')'.
func parseLinuxProcStatStartTime(content string) (startTicks uint64, ok bool) {
	rparen := strings.LastIndexByte(content, ')')
	if rparen < 0 || rparen+1 >= len(content) {
		return 0, false
	}
	fields := strings.Fields(content[rparen+1:])
	// fields[0] is field 3 (state); fields[19] is field 22 (starttime).
	if len(fields) < 20 {
		return 0, false
	}
	if strings.HasPrefix(fields[0], "Z") {
		return 0, false
	}
	ticks, err := strconv.ParseUint(fields[19], 10, 64)
	if err != nil {
		return 0, false
	}
	return ticks, true
}

func readLinuxPidStartTime(procRoot string, pid int) (string, error) {
	if pid <= 0 {
		return "", fmt.Errorf("invalid pid %d", pid)
	}
	raw, err := os.ReadFile(filepath.Join(procRoot, strconv.Itoa(pid), "stat"))
	if err != nil {
		return "", err
	}
	ticks, ok := parseLinuxProcStatStartTime(string(raw))
	if !ok {
		return "", fmt.Errorf("process %d unavailable or zombie", pid)
	}
	if bootID := readLinuxBootID(procRoot); bootID != "" {
		return fmt.Sprintf("%s:%d", bootID, ticks), nil
	}
	return strconv.FormatUint(ticks, 10), nil
}

func readLinuxBootID(procRoot string) string {
	raw, err := os.ReadFile(filepath.Join(procRoot, "sys", "kernel", "random", "boot_id"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

func readLinuxSmapsRollupBytes(path string) (uint64, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	var pssKB, swapPssKB uint64
	found := false
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		val, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			continue
		}
		switch fields[0] {
		case "Pss:":
			pssKB = val
			found = true
		case "SwapPss:":
			swapPssKB = val
			found = true
		}
	}
	if !found {
		return 0, false
	}
	return (pssKB + swapPssKB) * 1024, true
}
