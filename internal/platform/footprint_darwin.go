//go:build darwin

package platform

import (
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
)

const rusageInfoV4Flavor = 4

// rusageInfoV4 mirrors Darwin's <sys/resource.h> struct rusage_info_v4 (296 bytes, macOS 10.13+ ABI).
// Field offsets are locked down in footprint_darwin_test.go.
type rusageInfoV4 struct {
	UUID                       [16]uint8
	UserTime                   uint64
	SystemTime                 uint64
	PkgIdleWkups               uint64
	InterruptWkups             uint64
	Pageins                    uint64
	WiredSize                  uint64
	ResidentSize               uint64
	PhysFootprint              uint64
	ProcStartAbstime           uint64
	ProcExitAbstime            uint64
	ChildUserTime              uint64
	ChildSystemTime            uint64
	ChildPkgIdleWkups          uint64
	ChildInterruptWkups        uint64
	ChildPageins               uint64
	ChildElapsedAbstime        uint64
	DiskIOBytesRead            uint64
	DiskIOBytesWritten         uint64
	CPUTimeQoSDefault          uint64
	CPUTimeQoSMaintenance      uint64
	CPUTimeQoSBackground       uint64
	CPUTimeQoSUtility          uint64
	CPUTimeQoSLegacy           uint64
	CPUTimeQoSUserInitiated    uint64
	CPUTimeQoSUserInteractive  uint64
	BilledSystemTime           uint64
	ServicedSystemTime         uint64
	LogicalWrites              uint64
	LifetimeMaxPhysFootprint   uint64
	Instructions               uint64
	Cycles                     uint64
	BilledEnergy               uint64
	ServicedEnergy             uint64
	IntervalMaxPhysFootprint   uint64
	RunnableTime               uint64
}

var (
	rusageInitOnce sync.Once
	procPidRusage  func(pid int32, flavor int32, buf unsafe.Pointer) int32
	rusageInitErr  error
)

func initProcPidRusage() {
	rusageInitOnce.Do(func() {
		lib, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			rusageInitErr = fmt.Errorf("dlopen libSystem.B.dylib: %w", err)
			return
		}
		purego.RegisterLibFunc(&procPidRusage, lib, "proc_pid_rusage")
	})
}

// FootprintDiagnostics reports whether purego proc_pid_rusage loaded cleanly.
func FootprintDiagnostics() (string, error) {
	initProcPidRusage()
	if rusageInitErr != nil {
		return "ps_rss_fallback", rusageInitErr
	}
	return "proc_pid_rusage", nil
}

// ProcessTreeFootprint measures the physical memory footprint of rootPID and all descendants.
// Uses purego proc_pid_rusage(RUSAGE_INFO_V4) to capture compressed pages (ri_phys_footprint)
// and kernel-tracked lifetime peaks; falls back to ps RSS only if libSystem binding fails.
func ProcessTreeFootprint(rootPID int) (FootprintSample, error) {
	if rootPID <= 0 {
		return FootprintSample{}, fmt.Errorf("invalid pid %d", rootPID)
	}
	pids := ListProcessTree(rootPID)
	if len(pids) == 0 {
		return FootprintSample{}, nil
	}

	initProcPidRusage()
	if rusageInitErr != nil {
		return fallbackPSRSSFootprint(pids)
	}

	var currentSum, lifetimeMaxSum uint64
	counted := 0
	for _, pid := range pids {
		var info rusageInfoV4
		rc := procPidRusage(int32(pid), rusageInfoV4Flavor, unsafe.Pointer(&info))
		if rc != 0 {
			// Process may have exited between tree enumeration and rusage query.
			continue
		}
		counted++
		currentSum += info.PhysFootprint
		if info.LifetimeMaxPhysFootprint > info.PhysFootprint {
			lifetimeMaxSum += info.LifetimeMaxPhysFootprint
		} else {
			lifetimeMaxSum += info.PhysFootprint
		}
	}

	return FootprintSample{
		CurrentBytes:     currentSum,
		LifetimeMaxBytes: lifetimeMaxSum,
		ProcessCount:     counted,
		Method:           "proc_pid_rusage",
	}, nil
}

func fallbackPSRSSFootprint(pids []int) (FootprintSample, error) {
	pidArgs := make([]string, len(pids))
	for i, p := range pids {
		pidArgs[i] = strconv.Itoa(p)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-o", "rss=", "-p", strings.Join(pidArgs, ",")).Output()
	if err != nil {
		return FootprintSample{Method: "ps_rss_fallback"}, err
	}
	var totalBytes uint64
	counted := 0
	for _, line := range strings.Split(string(out), "\n") {
		s := strings.TrimSpace(line)
		if s == "" {
			continue
		}
		kb, err := strconv.ParseUint(s, 10, 64)
		if err != nil {
			continue
		}
		totalBytes += kb * 1024
		counted++
	}
	return FootprintSample{
		CurrentBytes:     totalBytes,
		LifetimeMaxBytes: totalBytes,
		ProcessCount:     counted,
		Method:           "ps_rss_fallback",
	}, nil
}
