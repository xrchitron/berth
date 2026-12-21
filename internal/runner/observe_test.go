package runner

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xrchitron/berth/internal/config"
	"github.com/xrchitron/berth/internal/daemon"
	"github.com/xrchitron/berth/internal/platform"
	"github.com/xrchitron/berth/internal/store"
)

func TestObserveRecordsSamplesAndShadowWithoutGating(t *testing.T) {
	home := t.TempDir()
	cfg := config.Config{
		HomeDir:         home,
		BudgetGB:        4.3,
		MinFreePct:      25,
		SettleSec:       30,
		PollSec:         1,
		Policy:          config.PolicyLearned,
		MinSamples:      3,
		P90SafetyMargin: 1.10,
		SampleKeep:      20,
		SampleDecayDays: 90,
		DaemonIdleSec:   60,
	}

	// Start a daemon with low free memory (10%) to prove observe NEVER gates or blocks!
	srv, err := daemon.NewServer(daemon.ServerOptions{
		Config:      cfg,
		IdleTimeout: 30 * time.Second,
		TickEvery:   100 * time.Millisecond,
		ReadMetrics: func() (platform.MemoryMetrics, error) {
			return platform.MemoryMetrics{
				FreePct:    10,
				Pressure:   platform.PressureWarn,
				TotalBytes: 16 * 1024 * 1024 * 1024,
			}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	srvDone := make(chan error, 1)
	go func() { srvDone <- srv.Serve(ctx) }()
	t.Cleanup(func() {
		cancel()
		<-srvDone
	})

	var stdout, stderr bytes.Buffer
	code := Observe(cfg, ObserveOptions{
		Label:            "shadow-unit",
		Class:            "unit",
		Source:           "cli",
		HeavyRunWaitMs:   1500,
		HeavyRunWeightGB: 2.5,
		Argv:             []string{"sh", "-c", "echo observed-ok; exit 0"},
		Cwd:              home,
		Stdout:           &stdout,
		Stderr:           &stderr,
	})
	if code != 0 {
		t.Fatalf("Observe exit = %d, want 0 (stderr=%s)", code, stderr.String())
	}
	if strings.TrimSpace(stdout.String()) != "observed-ok" {
		t.Fatalf("stdout = %q, want observed-ok", stdout.String())
	}

	// Verify shadow.jsonl recorded counterfactual decision (wouldAdmit=false because free=10% < 25%).
	st, err := store.Open(home, 20, 90)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	shadows, err := st.ReadShadow()
	if err != nil || len(shadows) != 1 {
		t.Fatalf("ReadShadow = (%v, %v), want 1 entry", shadows, err)
	}
	entry := shadows[0]
	if entry.BerthWouldAdmit {
		t.Fatalf("expected BerthWouldAdmit=false under 10%% free, got true")
	}
	if entry.HeavyRunWaitMs != 1500 || entry.HeavyRunWeightMB != 2560 {
		t.Fatalf("heavy-run fields = (wait=%d, weight=%d), want (1500, 2560)", entry.HeavyRunWaitMs, entry.HeavyRunWeightMB)
	}
	if entry.Outcome != "ok" {
		t.Fatalf("outcome = %q, want ok", entry.Outcome)
	}

	// Verify stats summary aggregates shadow metrics cleanly.
	stats := daemon.BuildStatsResponse(cfg, st, 0, time.Now().UTC())
	if stats.Shadow.TotalRuns != 1 || stats.Shadow.WouldWaitCount != 1 {
		t.Fatalf("unexpected ShadowSummary: %+v", stats.Shadow)
	}
}

func TestObservePreservesNonZeroExitCodeAndFailsOpenWhenDaemonDown(t *testing.T) {
	// Point BERTH_HOME at an unwritable file path so daemon dial AND local store open both fail.
	tmp := t.TempDir()
	blocker := filepath.Join(tmp, "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg := config.Config{
		HomeDir:         filepath.Join(blocker, "berth-home"),
		BudgetGB:        4.3,
		MinFreePct:      25,
		SettleSec:       30,
		Policy:          config.PolicyLearned,
		MinSamples:      3,
		P90SafetyMargin: 1.10,
	}

	var stdout, stderr bytes.Buffer
	code := Observe(cfg, ObserveOptions{
		Label:  "fail-open-exit",
		Class:  "small",
		Argv:   []string{"sh", "-c", "echo still-runs; exit 42"},
		Cwd:    tmp,
		Stdout: &stdout,
		Stderr: &stderr,
	})
	if code != 42 {
		t.Fatalf("Observe exit = %d, want exact child exit code 42", code)
	}
	if strings.TrimSpace(stdout.String()) != "still-runs" {
		t.Fatalf("stdout = %q, want still-runs", stdout.String())
	}
}

func TestObserveMeasures64MBChildFootprintWithoutRunningDaemon(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("footprint sampling only supported on macOS and Linux")
	}
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required to allocate deterministic 64MB test buffer")
	}

	home := t.TempDir()
	cfg := config.Config{
		HomeDir:         home,
		BudgetGB:        4.3,
		MinFreePct:      25,
		SettleSec:       30,
		Policy:          config.PolicyLearned,
		MinSamples:      3,
		P90SafetyMargin: 1.10,
		SampleKeep:      20,
		SampleDecayDays: 90,
	}

	// Allocate and touch 64 MiB and hold for 700ms so the 500ms sampler catches it.
	script := "import time; b = bytearray(64 * 1024 * 1024)\nfor i in range(0, len(b), 4096): b[i] = 1\ntime.sleep(0.7)\nprint('alloc-ok')"
	var stdout, stderr bytes.Buffer
	code := Observe(cfg, ObserveOptions{
		Label:            "alloc-64mb",
		Class:            "small",
		HeavyRunWeightGB: 0.5,
		Argv:             []string{py, "-c", script},
		Cwd:              home,
		Stdout:           &stdout,
		Stderr:           &stderr,
	})
	if code != 0 {
		t.Fatalf("Observe exit = %d, stderr=%s", code, stderr.String())
	}
	if strings.TrimSpace(stdout.String()) != "alloc-ok" {
		t.Fatalf("stdout = %q, want alloc-ok", stdout.String())
	}

	st, err := store.Open(home, 20, 90)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	shadows, err := st.ReadShadow()
	if err != nil || len(shadows) != 1 {
		t.Fatalf("ReadShadow = (%v, %v), want 1 entry", shadows, err)
	}
	if shadows[0].PeakMB < 55 {
		t.Fatalf("observed PeakMB = %d, want >= 55 MB for 64 MiB touched buffer", shadows[0].PeakMB)
	}
	if len(st.Records()) != 1 {
		t.Fatalf("expected samples.json to be populated with 1 key, got %d", len(st.Records()))
	}
}

func TestShadowLeasesVisibleToObserveQueryWithoutBlockingLiveJobs(t *testing.T) {
	home := t.TempDir()
	cfg := config.Config{
		HomeDir:         home,
		BudgetGB:        2.0,
		MinFreePct:      25,
		SettleSec:       0,
		PollSec:         1,
		Policy:          config.PolicyStatic,
		MinSamples:      3,
		P90SafetyMargin: 1.10,
		SampleKeep:      20,
		SampleDecayDays: 90,
		DaemonIdleSec:   60,
	}

	srv, err := daemon.NewServer(daemon.ServerOptions{
		Config:      cfg,
		IdleTimeout: 30 * time.Second,
		TickEvery:   100 * time.Millisecond,
		ReadMetrics: func() (platform.MemoryMetrics, error) {
			return platform.MemoryMetrics{
				FreePct:    50,
				Pressure:   platform.PressureNormal,
				TotalBytes: 16 * 1024 * 1024 * 1024,
			}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	srvDone := make(chan error, 1)
	go func() { srvDone <- srv.Serve(ctx) }()
	t.Cleanup(func() {
		cancel()
		<-srvDone
	})

	// Register a non-blocking shadow stack lease in another session.
	cfgOtherSession := cfg
	cfgOtherSession.Session = "session-stack"
	ObserveShadowAcquire(cfgOtherSession, "local-stack", "stack", 0, time.Hour, "cli")

	// Shadow stack leases are non-blocking: neither counterfactual observe_query nor live exec is blocked by them.
	cfgRunSession := cfg
	cfgRunSession.Session = "session-worker"
	var out bytes.Buffer
	code := Observe(cfgRunSession, ObserveOptions{
		Label:  "browser-job",
		Class:  "browser",
		Argv:   []string{"sh", "-c", "echo ok"},
		Cwd:    home,
		Stdout: &out,
	})
	if code != 0 {
		t.Fatalf("Observe exit = %d", code)
	}

	st, _ := store.Open(home, 20, 90)
	shadows, _ := st.ReadShadow()
	if len(shadows) != 1 || !shadows[0].BerthWouldAdmit {
		t.Fatalf("expected counterfactual wouldAdmit=true alongside non-blocking shadow stack lease, got %+v", shadows)
	}

	// Real `berth release --label local-stack` must NOT remove a shadow lease.
	var relOut, relErr bytes.Buffer
	_ = Release(cfgOtherSession, "local-stack", false, &relOut, &relErr)
	if leases, err := st.LoadLiveLeases(time.Now().UTC()); err != nil || len(leases) != 1 || !leases[0].Shadow || leases[0].WeightMB != 0 {
		t.Fatalf("expected real release to leave non-blocking shadow lease intact, got leases=%+v err=%v", leases, err)
	}

	// Meanwhile, a REAL scheduled exec of 1.0 GB must NOT be blocked by the shadow lease!
	var execOut, execErr bytes.Buffer
	execCode := Exec(cfgRunSession, ExecOptions{
		Label:  "live-browser",
		Class:  "browser",
		Wait:   2 * time.Second,
		Argv:   []string{"sh", "-c", "echo live-ok"},
		Cwd:    home,
		Stdout: &execOut,
		Stderr: &execErr,
	})
	if execCode != 0 || strings.TrimSpace(execOut.String()) != "live-ok" {
		t.Fatalf("expected real exec to ignore shadow lease, got code=%d out=%q err=%q", execCode, execOut.String(), execErr.String())
	}

	// Releasing the shadow lease removes it cleanly from leases.json.
	ObserveShadowRelease(cfgOtherSession, "local-stack")
	if leases, err := st.LoadLiveLeases(time.Now().UTC()); err != nil || len(leases) != 0 {
		t.Fatalf("expected 0 leases after ObserveShadowRelease, got leases=%+v err=%v", leases, err)
	}

	// Also verify `--class stack` observe returns wouldAdmit=true even when a live blocking holder fills budget.
	holderClient, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial holderClient: %v", err)
	}
	defer holderClient.Close()
	if resp, err := holderClient.Send(daemon.ClientMsg{
		Type: "admit", Mode: "exec", Label: "busy-holder", ExplicitGB: 1.8, PID: os.Getpid(),
	}); err != nil || resp.Type != "grant" {
		t.Fatalf("admit busy-holder: resp=%+v err=%v", resp, err)
	}

	if code := Observe(cfgRunSession, ObserveOptions{
		Label:  "observe-blocked-unit",
		Class:  "unit",
		Argv:   []string{"sh", "-c", "echo unit"},
		Cwd:    home,
		Stdout: &out,
	}); code != 0 {
		t.Fatalf("Observe(unit) exit = %d", code)
	}
	if code := Observe(cfgRunSession, ObserveOptions{
		Label:  "observe-stack-run",
		Class:  "stack",
		Argv:   []string{"sh", "-c", "echo stack"},
		Cwd:    home,
		Stdout: &out,
	}); code != 0 {
		t.Fatalf("Observe(stack) exit = %d", code)
	}
	shadows, _ = st.ReadShadow()
	if len(shadows) != 3 || shadows[1].BerthWouldAdmit || !shadows[2].BerthWouldAdmit {
		t.Fatalf("expected unit wouldAdmit=false and stack wouldAdmit=true under full budget, got %+v", shadows)
	}
}

// Scenario S16: generic shadow-mode wrapper fails open cleanly when berth binary is missing
// or broken, still executing the wrapped command and returning its exact output & exit code.
func TestShadowWrapperFailsOpenWhenBerthMissingOrBroken(t *testing.T) {
	tmp := t.TempDir()
	// Generic open-source fail-open wrapper snippet (mirrors how shadow-mode callers invoke berth observe).
	wrapper := filepath.Join(tmp, "shadow-wrap.sh")
	script := `#!/bin/sh
BERTH_BIN="${BERTH_BIN:-}"
if [ -n "$BERTH_BIN" ] && [ -x "$BERTH_BIN" ]; then
  "$BERTH_BIN" observe --label "test" --class small -- "$@"
  rc=$?
  # Only fall back if berth itself failed to launch (126/127); preserve real command exit codes.
  if [ "$rc" -ne 126 ] && [ "$rc" -ne 127 ]; then
    exit "$rc"
  fi
fi
exec "$@"
`
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	// Case 1: berth binary does not exist -> falls back cleanly to direct execution.
	cmd := exec.Command(wrapper, "echo", "ok")
	cmd.Env = append(os.Environ(), "BERTH_BIN="+filepath.Join(tmp, "nonexistent-berth"))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("missing berth wrapper failed: %v (out=%s)", err, string(out))
	}
	if strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("output = %q, want ok", string(out))
	}

	// Case 2: berth binary is corrupted / non-executable -> falls back cleanly.
	broken := filepath.Join(tmp, "broken-berth")
	if err := os.WriteFile(broken, []byte("not-a-binary"), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd2 := exec.Command(wrapper, "echo", "ok")
	cmd2.Env = append(os.Environ(), "BERTH_BIN="+broken)
	out2, err := cmd2.CombinedOutput()
	if err != nil {
		t.Fatalf("broken berth wrapper failed: %v (out=%s)", err, string(out2))
	}
	if strings.TrimSpace(string(out2)) != "ok" {
		t.Fatalf("output = %q, want ok", string(out2))
	}
}

func TestStatusFallbackPreservesShadowLeaseFlag(t *testing.T) {
	home := t.TempDir()
	cfg := config.Config{
		HomeDir:         home,
		BudgetGB:        4.0,
		MinFreePct:      25,
		SettleSec:       30,
		Policy:          config.PolicyLearned,
		MinSamples:      3,
		P90SafetyMargin: 1.10,
		SampleKeep:      20,
		SampleDecayDays: 90,
		NoDaemon:        true,
	}

	st, err := store.Open(home, 20, 90)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	now := time.Now().UTC()
	if err := st.SaveLeases([]store.Lease{
		{
			ID:        1,
			Label:     "shadow-stack",
			WeightMB:  1536,
			Source:    "codex",
			Since:     now,
			ExpiresAt: now.Add(30 * time.Minute),
			Shadow:    true,
		},
	}); err != nil {
		t.Fatalf("SaveLeases: %v", err)
	}

	resp, err := StatusFallback(cfg)
	if err != nil {
		t.Fatalf("StatusFallback: %v", err)
	}
	if resp.HeldMB != 0 {
		t.Fatalf("HeldMB = %d, want 0 for shadow lease", resp.HeldMB)
	}
	if len(resp.Leases) != 1 || !resp.Leases[0].Shadow {
		t.Fatalf("Leases = %+v, want 1 lease with Shadow=true", resp.Leases)
	}
}

func TestConcurrentOfflineObservePreservesAllSamplesAndShadowLeases(t *testing.T) {
	home := t.TempDir()
	cfg := config.Config{
		HomeDir:         home,
		BudgetGB:        4.3,
		MinFreePct:      25,
		SettleSec:       30,
		Policy:          config.PolicyLearned,
		MinSamples:      3,
		P90SafetyMargin: 1.10,
		SampleKeep:      50,
		SampleDecayDays: 90,
	}

	const sampleWorkers = 12
	startBarrier := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < sampleWorkers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-startBarrier
			key := fmt.Sprintf("dir:%s\njob-%d", home, idx)
			label := fmt.Sprintf("job-%d", idx)
			recordObserveResult(
				cfg,
				key,
				label,
				childRunResult{exitCode: 0, peakMB: 300 + idx, outcome: "ok"},
				45,
				store.ShadowEntry{
					Timestamp:       time.Now().UTC(),
					Label:           label,
					Key:             key,
					Class:           "unit",
					BerthEstimateMB: 1536,
					BerthWouldAdmit: true,
					PeakMB:          300 + idx,
					DurationMs:      45,
					Outcome:         "ok",
				},
			)
		}(i)
	}
	close(startBarrier)
	wg.Wait()

	st, err := store.Open(home, 50, 90)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	if got := len(st.Records()); got != sampleWorkers {
		t.Fatalf("offline concurrent observe saved %d sample keys, want all %d (lost update race)", got, sampleWorkers)
	}
	shadows, err := st.ReadShadow()
	if err != nil || len(shadows) != sampleWorkers {
		t.Fatalf("ReadShadow count = %d (err=%v), want %d", len(shadows), err, sampleWorkers)
	}

	const leaseWorkers = 8
	leaseBarrier := make(chan struct{})
	var leaseWG sync.WaitGroup
	for i := 0; i < leaseWorkers; i++ {
		leaseWG.Add(1)
		go func(idx int) {
			defer leaseWG.Done()
			<-leaseBarrier
			c := cfg
			c.Session = fmt.Sprintf("session-%d", idx)
			ObserveShadowAcquire(c, fmt.Sprintf("stack-%d", idx), "stack", 0, time.Hour, "cli")
		}(i)
	}
	close(leaseBarrier)
	leaseWG.Wait()

	liveLeases, err := st.LoadLiveLeases(time.Now().UTC())
	if err != nil {
		t.Fatalf("LoadLiveLeases: %v", err)
	}
	if len(liveLeases) != leaseWorkers {
		t.Fatalf("offline concurrent ObserveShadowAcquire saved %d leases, want %d", len(liveLeases), leaseWorkers)
	}
}

func TestOfflineObserveRemainsFailOpenWhenFallbackLockHeld(t *testing.T) {
	home := t.TempDir()
	cfg := config.Config{
		HomeDir:         home,
		BudgetGB:        4.3,
		MinFreePct:      25,
		SettleSec:       30,
		Policy:          config.PolicyLearned,
		MinSamples:      3,
		P90SafetyMargin: 1.10,
		SampleKeep:      20,
		SampleDecayDays: 90,
	}

	fl, err := platform.OpenFileLock(fallbackLockPath(home))
	if err != nil {
		t.Fatalf("OpenFileLock: %v", err)
	}
	defer fl.Close()
	locked, err := fl.TryLock()
	if err != nil || !locked {
		t.Fatalf("TryLock: locked=%v err=%v", locked, err)
	}

	start := time.Now()
	var stdout, stderr bytes.Buffer
	code := Observe(cfg, ObserveOptions{
		Label:  "locked-fallback",
		Class:  "small",
		Argv:   []string{"sh", "-c", "echo lock-ok; exit 23"},
		Cwd:    home,
		Stdout: &stdout,
		Stderr: &stderr,
	})
	elapsed := time.Since(start)
	if code != 23 {
		t.Fatalf("Observe exit = %d, want exact child exit code 23", code)
	}
	if strings.TrimSpace(stdout.String()) != "lock-ok" {
		t.Fatalf("stdout = %q, want lock-ok", stdout.String())
	}
	if elapsed > 2*time.Second {
		t.Fatalf("Observe took %v while fallback.lock held, want bounded fail-open < 2s", elapsed)
	}
}

func TestFallbackLockTimeoutCompletesAllCallersWhenHoldersMakeProgress(t *testing.T) {
	home := t.TempDir()
	const callers = 8
	const idleTimeout = 150 * time.Millisecond
	const perHolderWork = 50 * time.Millisecond // 8 * 50ms = 400ms > 150ms idleTimeout

	barrier := make(chan struct{})
	var wg sync.WaitGroup
	var mu sync.Mutex
	completed := 0
	var errs []error

	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-barrier
			err := withFallbackLockTimeout(home, idleTimeout, func() error {
				time.Sleep(perHolderWork)
				mu.Lock()
				completed++
				mu.Unlock()
				return nil
			})
			if err != nil {
				mu.Lock()
				errs = append(errs, err)
				mu.Unlock()
			}
		}()
	}
	close(barrier)
	wg.Wait()

	if len(errs) > 0 || completed != callers {
		t.Fatalf("completed = %d/%d, errs = %v; want all %d callers to succeed while lock makes progress", completed, callers, errs, callers)
	}
}
