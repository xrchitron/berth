package runner_test

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/xrchitron/berth/internal/config"
	"github.com/xrchitron/berth/internal/daemon"
	"github.com/xrchitron/berth/internal/gate"
	"github.com/xrchitron/berth/internal/platform"
	"github.com/xrchitron/berth/internal/runner"
	"github.com/xrchitron/berth/internal/store"
)

func startRunnerTestDaemon(t *testing.T, home string, cfg config.Config, metrics platform.MemoryMetrics) context.CancelFunc {
	t.Helper()
	cfg.HomeDir = home
	srv, err := daemon.NewServer(daemon.ServerOptions{
		Config:      cfg,
		IdleTimeout: 30 * time.Second,
		TickEvery:   50 * time.Millisecond,
		ReadMetrics: func() (platform.MemoryMetrics, error) { return metrics, nil },
		Version:     "test-1.0",
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		_ = srv.Serve(ctx)
		close(done)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return cancel
}

func baseCfg(home string) config.Config {
	return config.Config{
		HomeDir:         home,
		BudgetGB:        4.3,
		MinFreePct:      25,
		SettleSec:       0,
		PollSec:         1,
		Policy:          config.PolicyLearned,
		MinSamples:      3,
		P90SafetyMargin: 1.10,
		SampleKeep:      20,
		SampleDecayDays: 90,
	}
}

// Scenario S2 (AC-1): Wait timeout exits 75 with explicit free % reason on stderr.
func TestRunnerReturnsExit75WhenFreeMemoryBelowMinFree(t *testing.T) {
	home := t.TempDir()
	cfg := baseCfg(home)
	startRunnerTestDaemon(t, home, cfg, platform.MemoryMetrics{FreePct: 20, Pressure: platform.PressureNormal})

	var stdout, stderr bytes.Buffer
	code := runner.Exec(cfg, runner.ExecOptions{
		Label:    "low-mem-test",
		Class:    "small",
		Priority: gate.PriorityBackground,
		Wait:     300 * time.Millisecond,
		Argv:     []string{"echo", "should-not-run"},
		Cwd:      home,
		Stdout:   &stdout,
		Stderr:   &stderr,
	})
	if code != runner.ExitWaitTimeout {
		t.Fatalf("exit code = %d, want 75; stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "20% free, need 25%") {
		t.Fatalf("stderr = %q, want '20%% free, need 25%%'", stderr.String())
	}
	if stdout.Len() != 0 {
		t.Fatalf("command should not have run, stdout=%q", stdout.String())
	}
}

func TestRunnerReturnsExit124OnCommandTimeoutAndExit127WhenNotFound(t *testing.T) {
	home := t.TempDir()
	cfg := baseCfg(home)
	startRunnerTestDaemon(t, home, cfg, platform.MemoryMetrics{FreePct: 50, Pressure: platform.PressureNormal})

	var stderr bytes.Buffer
	code := runner.Exec(cfg, runner.ExecOptions{
		Label:    "slow-cmd",
		Class:    "small",
		Priority: gate.PriorityBackground,
		Wait:     5 * time.Second,
		Timeout:  200 * time.Millisecond,
		Argv:     []string{"sleep", "5"},
		Cwd:      home,
		Stdout:   &bytes.Buffer{},
		Stderr:   &stderr,
	})
	if code != runner.ExitCommandTimeout {
		t.Fatalf("timeout exit code = %d, want 124; stderr=%s", code, stderr.String())
	}

	stderr.Reset()
	code = runner.Exec(cfg, runner.ExecOptions{
		Label:    "missing-cmd",
		Class:    "small",
		Priority: gate.PriorityBackground,
		Wait:     5 * time.Second,
		Argv:     []string{"definitely-no-such-binary-berth-test-xyz"},
		Cwd:      home,
		Stdout:   &bytes.Buffer{},
		Stderr:   &stderr,
	})
	if code != runner.ExitNotFound {
		t.Fatalf("not-found exit code = %d, want 127; stderr=%s", code, stderr.String())
	}
}

func TestRunnerPreservesChildExitCode(t *testing.T) {
	home := t.TempDir()
	cfg := baseCfg(home)
	startRunnerTestDaemon(t, home, cfg, platform.MemoryMetrics{FreePct: 50, Pressure: platform.PressureNormal})

	code := runner.Exec(cfg, runner.ExecOptions{
		Label:    "exit-42",
		Class:    "small",
		Priority: gate.PriorityBackground,
		Wait:     5 * time.Second,
		Argv:     []string{"sh", "-c", "exit 42"},
		Cwd:      home,
		Stdout:   &bytes.Buffer{},
		Stderr:   &bytes.Buffer{},
	})
	if code != 42 {
		t.Fatalf("exit code = %d, want 42", code)
	}
}

// S8: --no-daemon file-lock fallback parity for non-blocking stack acquire, --class stack exec, normal exec, and release.
func TestNoDaemonFallbackSupportsNonBlockingStackAcquireExecAndRelease(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BERTH_FAKE_FREE", "50")
	t.Setenv("BERTH_FAKE_PRESSURE", "warn")
	t.Setenv("BERTH_SESSION", "claude:555|fallback")

	cfg := baseCfg(home)
	cfg.NoDaemon = true
	cfg.SettleSec = 30
	cfg.Session = "claude:555|fallback"

	var stdout, stderr bytes.Buffer
	code := runner.Acquire(cfg, runner.AcquireOptions{
		Label:    "fallback-stack",
		Class:    "stack",
		TTL:      time.Hour,
		Wait:     5 * time.Second,
		NoDaemon: true,
		Stdout:   &stdout,
		Stderr:   &stderr,
	})
	if code != 0 {
		t.Fatalf("fallback acquire failed (code %d): %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "(non-blocking)") {
		t.Fatalf("fallback acquire stdout = %q, want '(non-blocking)'", stdout.String())
	}

	st, err := runner.StatusFallback(cfg)
	if err != nil {
		t.Fatalf("StatusFallback: %v", err)
	}
	if st.HeldMB != 0 || len(st.Leases) != 1 || !st.Leases[0].NonBlocking || st.Leases[0].WeightMB != 0 {
		t.Fatalf("unexpected fallback status with stack lease: held=%d leases=%+v", st.HeldMB, st.Leases)
	}

	// Non-blocking --class stack exec admits immediately and reports (non-blocking, est ...).
	stdout.Reset()
	stderr.Reset()
	code = runner.Exec(cfg, runner.ExecOptions{
		Label:    "stack-exec",
		Class:    "stack",
		Wait:     2 * time.Second,
		NoDaemon: true,
		Argv:     []string{"echo", "stack-ok"},
		Cwd:      home,
		Stdout:   &stdout,
		Stderr:   &stderr,
	})
	if code != 0 || strings.TrimSpace(stdout.String()) != "stack-ok" || !strings.Contains(stderr.String(), "started (non-blocking") {
		t.Fatalf("fallback stack exec = (code=%d, stdout=%q, stderr=%q)", code, stdout.String(), stderr.String())
	}

	// Regular build admits via lone-run (even inside 30s settle and under warn pressure!) because stack lease is non-blocking.
	stdout.Reset()
	stderr.Reset()
	code = runner.Exec(cfg, runner.ExecOptions{
		Label:    "child-in-stack",
		Class:    "build",
		Wait:     2 * time.Second,
		NoDaemon: true,
		Argv:     []string{"echo", "fallback-ok"},
		Cwd:      home,
		Stdout:   &stdout,
		Stderr:   &stderr,
	})
	if code != 0 {
		t.Fatalf("fallback build exec failed (code %d): %s", code, stderr.String())
	}
	if strings.TrimSpace(stdout.String()) != "fallback-ok" {
		t.Fatalf("stdout = %q, want fallback-ok", stdout.String())
	}
	if strings.Contains(stderr.String(), "runs under acquire") {
		t.Fatalf("unexpected inheritance banner in stderr: %q", stderr.String())
	}

	// Release succeeds and removes the lease.
	stdout.Reset()
	stderr.Reset()
	code = runner.Release(cfg, "fallback-stack", true, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("fallback release failed (code %d): %s", code, stderr.String())
	}

	// Verify no ~/.cache/heavy-run was touched (sanity: berth home contains leases.json).
	if _, err := os.Stat(home + "/leases.json"); err != nil {
		t.Fatalf("expected leases.json in isolated BERTH_HOME: %v", err)
	}
}

func TestHelperAllocCeiling(t *testing.T) {
	if os.Getenv("BERTH_TEST_CEILING_ALLOC") == "" {
		return
	}
	buf := make([]byte, 48*1024*1024)
	for i := 0; i < len(buf); i += 4096 {
		buf[i] = byte(i%251 + 1)
	}
	time.Sleep(5 * time.Second)
	if buf[0] == 0 {
		t.Fatal("unreachable")
	}
}

func TestRunnerReturnsExit77WhenMemoryCeilingExceeded(t *testing.T) {
	home := t.TempDir()
	cfg := baseCfg(home)
	startRunnerTestDaemon(t, home, cfg, platform.MemoryMetrics{FreePct: 50, Pressure: platform.PressureNormal})

	t.Setenv("BERTH_TEST_CEILING_ALLOC", "1")
	var stderr bytes.Buffer
	code := runner.Exec(cfg, runner.ExecOptions{
		Label:       "ceiling-test",
		Class:       "small",
		Priority:    gate.PriorityBackground,
		Wait:        5 * time.Second,
		MaxMemoryMB: 16,
		Argv:        []string{os.Args[0], "-test.run=^TestHelperAllocCeiling$"},
		Cwd:         home,
		Stdout:      &bytes.Buffer{},
		Stderr:      &stderr,
	})
	if code != runner.ExitMemoryStop {
		t.Fatalf("exit code = %d, want 77; stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "memory ceiling exceeded") {
		t.Fatalf("stderr = %q, want memory ceiling message", stderr.String())
	}
}

func TestRunnerNiceDeltaDefaultPreservesPriorityAndOptInRaisesNice(t *testing.T) {
	home := t.TempDir()
	cfg := baseCfg(home)
	startRunnerTestDaemon(t, home, cfg, platform.MemoryMetrics{FreePct: 50, Pressure: platform.PressureNormal})

	baseNice, err := platform.CurrentProcessNice()
	if err != nil {
		t.Fatalf("CurrentProcessNice: %v", err)
	}

	readChildNice := func(runCfg config.Config, prio gate.Priority) int {
		var stdout, stderr bytes.Buffer
		code := runner.Exec(runCfg, runner.ExecOptions{
			Label:    "nice-check",
			Class:    "small",
			Priority: prio,
			Wait:     5 * time.Second,
			Argv:     []string{"sh", "-c", "sleep 0.15; ps -o nice= -p $$"},
			Cwd:      home,
			Stdout:   &stdout,
			Stderr:   &stderr,
		})
		if code != 0 {
			t.Fatalf("child exited %d: stderr=%s", code, stderr.String())
		}
		got, err := strconv.Atoi(strings.TrimSpace(stdout.String()))
		if err != nil {
			t.Fatalf("parse child nice %q: %v", stdout.String(), err)
		}
		return got
	}

	// Default NiceDelta=0 must not alter OS scheduling priority for background jobs.
	if got := readChildNice(cfg, gate.PriorityBackground); got != baseNice {
		t.Fatalf("default NiceDelta=0 child nice = %d, want parent nice %d", got, baseNice)
	}

	// Opt-in NiceDelta=5 raises nice for background jobs.
	optInCfg := cfg
	optInCfg.NiceDelta = 5
	wantOptIn := baseNice + 5
	if maxNice := platform.MaxNiceValue(); wantOptIn > maxNice {
		wantOptIn = maxNice
	}
	if got := readChildNice(optInCfg, gate.PriorityBackground); got != wantOptIn {
		t.Fatalf("opt-in NiceDelta=5 background child nice = %d, want %d", got, wantOptIn)
	}

	// Interactive jobs never get niced even when NiceDelta > 0.
	if got := readChildNice(optInCfg, gate.PriorityInteractive); got != baseNice {
		t.Fatalf("interactive child nice = %d, want parent nice %d", got, baseNice)
	}
}

func TestNoDaemonFallbackPrunesDeadOwnerLeaseAndKeepsDetached(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BERTH_FAKE_FREE", "50")
	t.Setenv("BERTH_FAKE_PRESSURE", "normal")

	// Spawn a short-lived process and wait for it to exit so its PID is guaranteed dead.
	cmd := exec.Command("true")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start true: %v", err)
	}
	deadPID := cmd.Process.Pid
	_ = cmd.Wait()

	st, err := store.Open(home, 20, 90)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	now := time.Now().UTC()
	if err := st.SaveLeases([]store.Lease{
		{ID: 1, Label: "dead-stack", WeightMB: 1536, SessionID: "claude:dead|t0", OwnerPID: deadPID, OwnerPIDStart: "t0", Since: now, ExpiresAt: now.Add(time.Hour)},
		{ID: 2, Label: "detached-stack", WeightMB: 256, SessionID: "claude:det|t1", Detached: true, Since: now, ExpiresAt: now.Add(time.Hour)},
	}); err != nil {
		t.Fatalf("SaveLeases: %v", err)
	}

	cfg := baseCfg(home)
	cfg.NoDaemon = true

	// StatusFallback prunes dead-stack, keeps detached-stack, and updates leases.json.
	status, err := runner.StatusFallback(cfg)
	if err != nil {
		t.Fatalf("StatusFallback: %v", err)
	}
	if len(status.Leases) != 1 || status.Leases[0].Label != "detached-stack" || !status.Leases[0].Detached || !status.Leases[0].NonBlocking || status.Leases[0].WeightMB != 0 {
		t.Fatalf("StatusFallback leases = %+v, want only non-blocking detached-stack", status.Leases)
	}
	if status.HeldMB != 0 {
		t.Fatalf("HeldMB = %d, want 0 after pruning dead-stack", status.HeldMB)
	}

	// Re-seed dead-stack (1.5 GB) and verify a 4.0 GB build in fallback mode prunes it and succeeds immediately!
	if err := st.SaveLeases([]store.Lease{
		{ID: 1, Label: "dead-stack", WeightMB: 1536, SessionID: "claude:dead|t0", OwnerPID: deadPID, OwnerPIDStart: "t0", Since: now, ExpiresAt: now.Add(time.Hour)},
	}); err != nil {
		t.Fatalf("re-seed SaveLeases: %v", err)
	}

	var stdout, stderr bytes.Buffer
	code := runner.Exec(cfg, runner.ExecOptions{
		Label:    "build-after-dead-lease",
		Class:    "build",
		Wait:     2 * time.Second,
		NoDaemon: true,
		Argv:     []string{"echo", "admitted"},
		Cwd:      home,
		Stdout:   &stdout,
		Stderr:   &stderr,
	})
	if code != 0 || strings.TrimSpace(stdout.String()) != "admitted" {
		t.Fatalf("fallback Exec after dead lease = (code=%d, stdout=%q, stderr=%q)", code, stdout.String(), stderr.String())
	}
}

func TestRunnerAcquireDetachedFlagSetsDetachedAndNormalExecGating(t *testing.T) {
	home := t.TempDir()
	cfg := baseCfg(home)
	cfg.Session = "sess-detached-runner"
	startRunnerTestDaemon(t, home, cfg, platform.MemoryMetrics{FreePct: 50, Pressure: platform.PressureNormal})

	var stdout, stderr bytes.Buffer
	code := runner.Acquire(cfg, runner.AcquireOptions{
		Label:    "bg-stack",
		Class:    "stack",
		TTL:      time.Hour,
		Wait:     5 * time.Second,
		Detached: true,
		Stdout:   &stdout,
		Stderr:   &stderr,
	})
	if code != 0 {
		t.Fatalf("Acquire(--detached) exited %d: %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "stack lease (non-blocking)") || !strings.Contains(stdout.String(), "detached; TTL-only") {
		t.Fatalf("stdout = %q, want non-blocking + detached lifecycle note", stdout.String())
	}

	c, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer c.Close()

	st, err := c.Status()
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if len(st.Leases) != 1 || !st.Leases[0].Detached || st.Leases[0].OwnerPID != 0 || st.Leases[0].SessionID != "sess-detached-runner" || !st.Leases[0].NonBlocking || st.Leases[0].WeightMB != 0 {
		t.Fatalf("unexpected detached lease status: %+v", st.Leases)
	}
	if st.HeldMB != 0 {
		t.Fatalf("HeldMB = %d, want 0", st.HeldMB)
	}

	// Same-session exec runs via normal gates (no inheritance bypass banner).
	stdout.Reset()
	stderr.Reset()
	code = runner.Exec(cfg, runner.ExecOptions{
		Label:  "verify-under-detached",
		Class:  "build",
		Wait:   2 * time.Second,
		Argv:   []string{"echo", "normal-ok"},
		Cwd:    home,
		Stdout: &stdout,
		Stderr: &stderr,
	})
	if code != 0 || strings.TrimSpace(stdout.String()) != "normal-ok" || strings.Contains(stderr.String(), "runs under acquire") {
		t.Fatalf("Exec under detached lease = (code=%d, stdout=%q, stderr=%q)", code, stdout.String(), stderr.String())
	}

	// --class stack exec reports (non-blocking, est ...) and records telemetry.
	stdout.Reset()
	stderr.Reset()
	code = runner.Exec(cfg, runner.ExecOptions{
		Label:  "compose-up",
		Class:  "stack",
		Wait:   2 * time.Second,
		Argv:   []string{"echo", "stack-run-ok"},
		Cwd:    home,
		Stdout: &stdout,
		Stderr: &stderr,
	})
	if code != 0 || strings.TrimSpace(stdout.String()) != "stack-run-ok" || !strings.Contains(stderr.String(), "started (non-blocking, est 1.5 GB") {
		t.Fatalf("Exec --class stack = (code=%d, stdout=%q, stderr=%q)", code, stdout.String(), stderr.String())
	}
}
