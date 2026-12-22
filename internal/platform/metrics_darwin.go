//go:build darwin

package platform

import (
	"context"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

var memPressurePctRe = regexp.MustCompile(`System-wide memory free percentage:\s*(\d+)%`)

// TotalRAMBytes returns total physical RAM via hw.memsize.
func TotalRAMBytes() uint64 {
	v, err := unix.SysctlUint64("hw.memsize")
	if err != nil {
		return 0
	}
	return v
}

// ReadMemoryMetrics reads Darwin kernel pressure via sysctl and free % via
// kern.memorystatus_level sysctl (matching Apple's memory_pressure compressor model
// without spawning a subprocess, with memory_pressure and vm_stat fallbacks).
func ReadMemoryMetrics() (MemoryMetrics, error) {
	totalBytes := TotalRAMBytes()
	m := MemoryMetrics{
		TotalBytes: totalBytes,
		TotalMB:    int(totalBytes / (1024 * 1024)),
	}

	if p, ok := readFakePressure(); ok {
		m.Pressure = p
		m.PressureSource = "fake"
	} else {
		level, err := unix.SysctlUint32("kern.memorystatus_vm_pressure_level")
		if err != nil {
			return MemoryMetrics{}, fmt.Errorf("sysctl kern.memorystatus_vm_pressure_level: %w", err)
		}
		m.Pressure = pressureFromDarwinCode(level)
		m.PressureSource = "sysctl"
	}

	if pct, ok := readFakeFreePct(); ok {
		m.FreePct = pct
		m.FreeSource = "fake"
		populateDarwinCPU(&m)
		return m, nil
	}

	if pct, err := readDarwinMemoryStatusFreePct(); err == nil {
		m.FreePct = pct
		m.FreeSource = "memorystatus_level"
		populateDarwinCPU(&m)
		return m, nil
	}

	if pct, err := readDarwinMemoryPressureFreePct(); err == nil {
		m.FreePct = pct
		m.FreeSource = "memory_pressure"
		populateDarwinCPU(&m)
		return m, nil
	}

	pct, err := readDarwinVMStatFreePct(m.TotalBytes)
	if err != nil {
		return MemoryMetrics{}, fmt.Errorf("read macOS free memory: %w", err)
	}
	m.FreePct = pct
	m.FreeSource = "vm_stat"
	populateDarwinCPU(&m)
	return m, nil
}

// ReadSwapSummary returns the formatted vm.swapusage string for status display.
func ReadSwapSummary() string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "sysctl", "-n", "vm.swapusage").Output()
	if err != nil {
		return "unavailable"
	}
	return strings.TrimSpace(string(out))
}

func readDarwinMemoryStatusFreePct() (int, error) {
	level, err := unix.SysctlUint32("kern.memorystatus_level")
	if err != nil {
		return 0, err
	}
	if level == 0 || level > 100 {
		return 0, fmt.Errorf("unexpected kern.memorystatus_level=%d", level)
	}
	return int(level), nil
}

func readDarwinMemoryPressureFreePct() (int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "memory_pressure").Output()
	if err != nil {
		return 0, err
	}
	pct, ok := parseMemoryPressureOutput(string(out))
	if !ok {
		return 0, fmt.Errorf("could not parse memory_pressure output")
	}
	return pct, nil
}

func parseMemoryPressureOutput(output string) (int, bool) {
	match := memPressurePctRe.FindStringSubmatch(output)
	if len(match) != 2 {
		return 0, false
	}
	v, err := strconv.Atoi(match[1])
	if err != nil || v < 0 || v > 100 {
		return 0, false
	}
	return v, true
}

func readDarwinVMStatFreePct(totalBytes uint64) (int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "vm_stat").Output()
	if err != nil {
		return 0, err
	}
	pageSize := uint64(unix.Getpagesize())
	var freePages, speculativePages, purgeablePages, inactivePages uint64
	for _, line := range strings.Split(string(out), "\n") {
		if strings.Contains(line, "page size of") {
			fields := strings.Fields(line)
			for i, f := range fields {
				if f == "of" && i+1 < len(fields) {
					if ps, err := strconv.ParseUint(fields[i+1], 10, 64); err == nil && ps > 0 {
						pageSize = ps
					}
				}
			}
			continue
		}
		parts := strings.SplitN(line, ":", 2)
		if len(parts) != 2 {
			continue
		}
		key := strings.TrimSpace(parts[0])
		valStr := strings.TrimRight(strings.TrimSpace(parts[1]), ".")
		val, err := strconv.ParseUint(valStr, 10, 64)
		if err != nil {
			continue
		}
		switch key {
		case "Pages free":
			freePages = val
		case "Pages speculative":
			speculativePages = val
		case "Pages purgeable":
			purgeablePages = val
		case "Pages inactive":
			inactivePages = val
		}
	}
	if totalBytes == 0 {
		return 0, fmt.Errorf("total RAM unavailable for vm_stat calculation")
	}
	avail := (freePages + speculativePages + purgeablePages + inactivePages) * pageSize
	pct := int((avail * 100) / totalBytes)
	if pct > 100 {
		pct = 100
	}
	return pct, nil
}
