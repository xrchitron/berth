package platform

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// ErrUnsupportedOS is returned on operating systems other than macOS and Linux.
var ErrUnsupportedOS = errors.New("berth is only supported on macOS and Linux")

// ErrContainerRuntimeNotInstalled is returned when neither docker nor podman is installed on the host.
var ErrContainerRuntimeNotInstalled = errors.New("docker not installed")

// PressureLevel represents host kernel memory pressure.
type PressureLevel string

const (
	PressureNormal   PressureLevel = "normal"
	PressureWarn     PressureLevel = "warn"
	PressureCritical PressureLevel = "critical"
)

// MemoryMetrics holds a snapshot of host memory availability, kernel pressure, and CPU busy %.
type MemoryMetrics struct {
	FreePct        int           `json:"freePct"`
	Pressure       PressureLevel `json:"pressure"`
	TotalBytes     uint64        `json:"totalBytes"`
	TotalMB        int           `json:"totalMB,omitempty"`
	FreeSource     string        `json:"freeSource"`
	PressureSource string        `json:"pressureSource"`
	CPUPct         int           `json:"cpuPct"`
	CPUs           int           `json:"cpus,omitempty"`
	CPUSupported   bool          `json:"cpuSupported,omitempty"`
	CPUSource      string        `json:"cpuSource,omitempty"`
}

// EffectiveTotalMB returns TotalMB when set, otherwise derives it from TotalBytes.
func (m MemoryMetrics) EffectiveTotalMB() int {
	if m.TotalMB > 0 {
		return m.TotalMB
	}
	if m.TotalBytes > 0 {
		return int(m.TotalBytes / (1024 * 1024))
	}
	return 0
}

// EffectiveTotalBytes returns TotalBytes when set, otherwise derives it from TotalMB.
func (m MemoryMetrics) EffectiveTotalBytes() uint64 {
	if m.TotalBytes > 0 {
		return m.TotalBytes
	}
	if m.TotalMB > 0 {
		return uint64(m.TotalMB) * 1024 * 1024
	}
	return 0
}

// FootprintSample holds physical memory usage across a process tree.
type FootprintSample struct {
	CurrentBytes     uint64 `json:"currentBytes"`
	LifetimeMaxBytes uint64 `json:"lifetimeMaxBytes"`
	ProcessCount     int    `json:"processCount"`
	Method           string `json:"method"`
}

// RunningProcess summarizes an observed test runner process for status output.
type RunningProcess struct {
	PID     int    `json:"pid"`
	Elapsed string `json:"elapsed"`
	Command string `json:"command"`
}

// ComposeProject summarizes a running docker compose project for status output.
type ComposeProject struct {
	Project      string `json:"project"`
	Containers   int    `json:"containers"`
	OldestStatus string `json:"oldestStatus"`
}

// ParsePressureLevel parses either named levels or Darwin numeric codes (1/2/4).
func ParsePressureLevel(raw string) (PressureLevel, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "normal":
		return PressureNormal, true
	case "2", "warn", "warning":
		return PressureWarn, true
	case "4", "critical":
		return PressureCritical, true
	default:
		return "", false
	}
}

// pressureFromDarwinCode maps kern.memorystatus_vm_pressure_level (1/2/4) to PressureLevel.
func pressureFromDarwinCode(level uint32) PressureLevel {
	switch {
	case level <= 1:
		return PressureNormal
	case level == 2:
		return PressureWarn
	default:
		return PressureCritical
	}
}

// darwinMemoryStatusFreePct validates a kern.memorystatus_level sysctl reading (0..100).
// Level 0 is a valid reading under severe OOM pressure and must not trigger subprocess fallback.
func darwinMemoryStatusFreePct(level uint32, err error) (int, error) {
	if err != nil {
		return 0, err
	}
	if level > 100 {
		return 0, fmt.Errorf("unexpected kern.memorystatus_level=%d", level)
	}
	return int(level), nil
}

func readFakeFreePct() (int, bool) {
	raw := strings.TrimSpace(os.Getenv("BERTH_FAKE_FREE"))
	if raw == "" {
		return 0, false
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v < 0 || v > 100 {
		return 0, false
	}
	return v, true
}

func readFakePressure() (PressureLevel, bool) {
	raw := strings.TrimSpace(os.Getenv("BERTH_FAKE_PRESSURE"))
	if raw == "" {
		return "", false
	}
	return ParsePressureLevel(raw)
}

func readFakeCPUPct() (int, bool) {
	raw := strings.TrimSpace(os.Getenv("BERTH_FAKE_CPU"))
	if raw == "" {
		return 0, false
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v < 0 || v > 100 {
		return 0, false
	}
	return v, true
}

func itoa(n int) string {
	return strconv.Itoa(n)
}
