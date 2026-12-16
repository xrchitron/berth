//go:build linux

package platform

import (
	"fmt"
	"os"
)

// FootprintDiagnostics reports Linux footprint measurement capability.
func FootprintDiagnostics() (string, error) {
	if _, err := os.Stat("/proc/self/smaps_rollup"); err == nil {
		return "smaps_rollup", nil
	}
	return "proc_stat_rss", nil
}

// ProcessTreeFootprint measures Pss+SwapPss (falling back to RSS) across rootPID and descendants.
func ProcessTreeFootprint(rootPID int) (FootprintSample, error) {
	if rootPID <= 0 {
		return FootprintSample{}, fmt.Errorf("invalid pid %d", rootPID)
	}
	return readLinuxProcessTreeFootprint("/proc", rootPID, uint64(os.Getpagesize()))
}
