//go:build darwin

package platform

import (
	"os"
	"os/exec"
	"strconv"
	"testing"
	"time"
	"unsafe"
)

// AC-2: Lock down macOS rusage_info_v4 struct size (296 bytes) and key field offsets
// matching macOS SDK <sys/resource.h>.
func TestRusageInfoV4StructLayoutMatchesDarwinABI(t *testing.T) {
	var info rusageInfoV4
	if got := unsafe.Sizeof(info); got != 296 {
		t.Fatalf("unsafe.Sizeof(rusageInfoV4) = %d, want 296", got)
	}
	if got := unsafe.Offsetof(info.ResidentSize); got != 64 {
		t.Fatalf("Offsetof(ResidentSize) = %d, want 64", got)
	}
	if got := unsafe.Offsetof(info.PhysFootprint); got != 72 {
		t.Fatalf("Offsetof(PhysFootprint) = %d, want 72", got)
	}
	if got := unsafe.Offsetof(info.LifetimeMaxPhysFootprint); got != 240 {
		t.Fatalf("Offsetof(LifetimeMaxPhysFootprint) = %d, want 240", got)
	}
}

func TestParseMemoryPressureOutput(t *testing.T) {
	sample := `The system has 17179869184 (1048576 pages with a page size of 16384).
Stats:
Pages free: 12000
System-wide memory free percentage: 42%
`
	pct, ok := parseMemoryPressureOutput(sample)
	if !ok || pct != 42 {
		t.Fatalf("parseMemoryPressureOutput() = (%d, %v), want (42, true)", pct, ok)
	}
	if _, ok := parseMemoryPressureOutput("no percentage here"); ok {
		t.Fatalf("expected ok=false for malformed output")
	}
}

// Helper subprocess entrypoint for Scenario S10 (allocates and dirties 64 MB of memory).
func TestHelperAllocateMemory(t *testing.T) {
	mbStr := os.Getenv("BERTH_TEST_ALLOC_MB")
	if mbStr == "" {
		return
	}
	mb, err := strconv.Atoi(mbStr)
	if err != nil || mb <= 0 {
		t.Fatalf("bad BERTH_TEST_ALLOC_MB=%q", mbStr)
	}
	buf := make([]byte, mb*1024*1024)
	// Touch every 4 KB page so the kernel actually maps physical pages into phys_footprint.
	for i := 0; i < len(buf); i += 4096 {
		buf[i] = byte(i%251 + 1)
	}
	time.Sleep(1500 * time.Millisecond)
	// Keep buf alive past sleep.
	if buf[0] == 0 {
		t.Fatal("unreachable")
	}
}

// Scenario S10 (AC-2): Given a macOS child process allocates and writes 64 MB,
// proc_pid_rusage(RUSAGE_INFO_V4) under CGO_ENABLED=0 must report peak >= 60 MB.
func TestProcessTreeFootprintMeasuresReal64MBChildOnDarwin(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperAllocateMemory$")
	cmd.Env = append(os.Environ(), "BERTH_TEST_ALLOC_MB=64")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start child: %v", err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	}()

	var maxBytes uint64
	var method string
	deadline := time.Now().Add(1200 * time.Millisecond)
	for time.Now().Before(deadline) {
		sample, err := ProcessTreeFootprint(cmd.Process.Pid)
		if err == nil {
			method = sample.Method
			if sample.CurrentBytes > maxBytes {
				maxBytes = sample.CurrentBytes
			}
			if sample.LifetimeMaxBytes > maxBytes {
				maxBytes = sample.LifetimeMaxBytes
			}
			if maxBytes >= 60*1024*1024 {
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
	}

	if method != "proc_pid_rusage" {
		t.Fatalf("footprint method = %q, want proc_pid_rusage", method)
	}
	peakMB := maxBytes / (1024 * 1024)
	if peakMB < 60 {
		t.Fatalf("measured peak footprint = %d MB, want >= 60 MB", peakMB)
	}
}

func TestDarwinHostCPULoadInfoABIAndLiveReading(t *testing.T) {
	// Lock down Mach <mach/host_info.h> / <mach/machine.h> ABI constants and layout.
	var info hostCPULoadInfo
	if got := unsafe.Sizeof(info); got != 16 {
		t.Fatalf("unsafe.Sizeof(hostCPULoadInfo) = %d, want 16", got)
	}
	if hostCPULoadInfoFlavor != 3 || hostCPULoadInfoCount != 4 {
		t.Fatalf("unexpected Mach flavor/count: (%d, %d)", hostCPULoadInfoFlavor, hostCPULoadInfoCount)
	}
	if cpuStateUser != 0 || cpuStateSystem != 1 || cpuStateIdle != 2 || cpuStateNice != 3 {
		t.Fatalf("unexpected CPU_STATE indices")
	}

	// Verify tick delta math including uint32 wraparound.
	prev := hostCPULoadInfo{CPUTicks: [4]uint32{0xFFFFFFF0, 100, 1000, 10}}
	curr := hostCPULoadInfo{CPUTicks: [4]uint32{0x00000018, 120, 1040, 10}} // dUser=40, dSys=20, dIdle=40 -> 60/100 = 60%
	pct, ok := computeDarwinCPUBusyPct(prev, curr)
	if !ok || pct != 60 {
		t.Fatalf("computeDarwinCPUBusyPct(wraparound) = (%d, %v), want (60, true)", pct, ok)
	}

	// Verify live purego host_statistics call returns real ticks and valid 0..100% reading.
	live, err := readDarwinHostCPULoadInfo()
	if err != nil {
		t.Fatalf("readDarwinHostCPULoadInfo() error: %v", err)
	}
	if live.CPUTicks[cpuStateUser]+live.CPUTicks[cpuStateSystem]+live.CPUTicks[cpuStateIdle] == 0 {
		t.Fatalf("expected non-zero cumulative Mach CPU ticks, got %+v", live.CPUTicks)
	}

	sampler := &darwinCPUSampler{coldWait: 40 * time.Millisecond, minInterval: defaultCPUMinSampleWindow}
	livePct, src, liveOK := sampler.read(8)
	if !liveOK || livePct < 0 || livePct > 100 || (src != "host_statistics" && src != "sysctl_loadavg") {
		t.Fatalf("darwinCPUSampler.read() = (%d, %q, %v), want (0..100, host_statistics|sysctl_loadavg, true)", livePct, src, liveOK)
	}
	// Back-to-back read within minInterval returns the stable cached sample without quantization jitter.
	livePct2, src2, liveOK2 := sampler.read(8)
	if !liveOK2 || livePct2 != livePct || src2 != src {
		t.Fatalf("immediate re-read = (%d, %q, %v), want cached (%d, %q, true)", livePct2, src2, liveOK2, livePct, src)
	}
}
