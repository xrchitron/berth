package daemon_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xrchitron/berth/internal/config"
	"github.com/xrchitron/berth/internal/daemon"
	"github.com/xrchitron/berth/internal/gate"
	"github.com/xrchitron/berth/internal/platform"
	"github.com/xrchitron/berth/internal/store"
)

func startTestServer(t *testing.T, home string, cfg config.Config, idle time.Duration, metricsFn func() (platform.MemoryMetrics, error)) (*daemon.Server, context.CancelFunc, <-chan error) {
	t.Helper()
	return startTestServerWithVersion(t, home, cfg, idle, "test-1.0", metricsFn)
}

func startTestServerWithVersion(t *testing.T, home string, cfg config.Config, idle time.Duration, ver string, metricsFn func() (platform.MemoryMetrics, error)) (*daemon.Server, context.CancelFunc, <-chan error) {
	t.Helper()
	cfg.HomeDir = home
	srv, err := daemon.NewServer(daemon.ServerOptions{
		Config:      cfg,
		IdleTimeout: idle,
		TickEvery:   50 * time.Millisecond,
		ReadMetrics: metricsFn,
		Version:     ver,
	})
	if err != nil {
		t.Fatalf("NewServer(%s): %v", ver, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	doneCh := make(chan error, 1)
	go func() {
		doneCh <- srv.Serve(ctx)
	}()
	return srv, cancel, doneCh
}

// Helper process that connects to berth.sock, holds an exec grant, prints READY, and sleeps until SIGKILLed.
func TestHelperHoldExecAndWaitForKill(t *testing.T) {
	home := os.Getenv("BERTH_TEST_HOLD_HOME")
	if home == "" {
		return
	}
	client, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("helper Dial: %v", err)
	}
	defer client.Close()

	resp, err := client.Send(daemon.ClientMsg{
		Type:       "admit",
		Mode:       gate.ModeExec,
		Label:      "doomed-holder",
		Key:        "dir:/tmp\ndoomed",
		ExplicitGB: 4.0,
		Priority:   gate.PriorityBackground,
		PID:        os.Getpid(),
	})
	if err != nil || resp.Type != "grant" {
		t.Fatalf("helper admit failed: resp=%+v err=%v", resp, err)
	}
	// Signal parent by creating ready file.
	if readyFile := os.Getenv("BERTH_TEST_READY_FILE"); readyFile != "" {
		_ = os.WriteFile(readyFile, []byte("ok"), 0o600)
	}
	time.Sleep(30 * time.Second)
}

// Scenario S12 (AC-3): Given a client holds an exec slot, when it is killed with SIGKILL,
// the daemon detects socket EOF and admits the next queued waiter within 1 second.
func TestS12SIGKILLClientReleasesHolderWithinOneSecond(t *testing.T) {
	home := t.TempDir()
	cfg := config.Config{
		BudgetGB:        4.3,
		MinFreePct:      25,
		SettleSec:       0,
		PollSec:         1,
		Policy:          config.PolicyLearned,
		MinSamples:      3,
		P90SafetyMargin: 1.10,
	}
	_, cancel, doneCh := startTestServer(t, home, cfg, 30*time.Second, func() (platform.MemoryMetrics, error) {
		return platform.MemoryMetrics{FreePct: 50, Pressure: platform.PressureNormal}, nil
	})
	defer func() {
		cancel()
		<-doneCh
	}()

	readyFile := home + "/ready"
	holderCmd := exec.Command(os.Args[0], "-test.run=^TestHelperHoldExecAndWaitForKill$")
	holderCmd.Env = append(os.Environ(),
		"BERTH_TEST_HOLD_HOME="+home,
		"BERTH_TEST_READY_FILE="+readyFile,
	)
	if err := holderCmd.Start(); err != nil {
		t.Fatalf("start holder helper: %v", err)
	}
	defer func() {
		_ = holderCmd.Process.Kill()
		_, _ = holderCmd.Process.Wait()
	}()

	// Wait for helper to acquire the 4.0 GB slot.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(readyFile); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := os.Stat(readyFile); err != nil {
		t.Fatalf("helper did not acquire slot in time")
	}

	// Queue a second 4.0 GB client that must wait behind doomed-holder.
	waiter, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("waiter Dial: %v", err)
	}
	defer waiter.Close()

	firstResp, err := waiter.Send(daemon.ClientMsg{
		Type:       "admit",
		Mode:       gate.ModeExec,
		Label:      "next-job",
		Key:        "dir:/tmp\nnext",
		ExplicitGB: 4.0,
		Priority:   gate.PriorityBackground,
		PID:        os.Getpid(),
	})
	if err != nil || firstResp.Type != "wait" {
		t.Fatalf("expected wait behind doomed-holder, got resp=%+v err=%v", firstResp, err)
	}

	// SIGKILL the holder process and measure how fast next-job receives grant.
	killAt := time.Now()
	if err := holderCmd.Process.Kill(); err != nil {
		t.Fatalf("SIGKILL holder: %v", err)
	}
	_, _ = holderCmd.Process.Wait()

	for {
		msg, err := waiter.ReadWithTimeout(1 * time.Second)
		if err != nil {
			t.Fatalf("did not receive grant within 1s after SIGKILL: %v", err)
		}
		if msg.Type == "grant" {
			if elapsed := time.Since(killAt); elapsed > time.Second {
				t.Fatalf("grant took %v after SIGKILL, want <= 1s", elapsed)
			}
			break
		}
	}
}

// Scenario S13 (AC-3): Given an unexpired acquire lease, when the daemon idles out and restarts,
// the restarted daemon restores the lease from leases.json and counts it against budget.
func TestS13AcquireLeasePersistsAcrossDaemonIdleRestart(t *testing.T) {
	home := t.TempDir()
	cfg := config.Config{
		BudgetGB:        4.3,
		MinFreePct:      25,
		SettleSec:       0,
		PollSec:         1,
		Policy:          config.PolicyLearned,
		MinSamples:      3,
		P90SafetyMargin: 1.10,
	}
	metricsFn := func() (platform.MemoryMetrics, error) {
		return platform.MemoryMetrics{FreePct: 50, Pressure: platform.PressureNormal}, nil
	}

	// Start daemon #1 with a very short idle timeout (200ms).
	_, cancel1, done1 := startTestServer(t, home, cfg, 200*time.Millisecond, metricsFn)
	defer cancel1()

	c1, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial #1: %v", err)
	}
	grant, err := c1.Send(daemon.ClientMsg{
		Type:      "admit",
		Mode:      gate.ModeAcquire,
		Label:     "dev-stack",
		Class:     "stack",
		SessionID: "claude:777|t0",
		TTLSec:    3600,
	})
	_ = c1.Close()
	if err != nil || grant.Type != "grant" {
		t.Fatalf("acquire failed: resp=%+v err=%v", grant, err)
	}

	// Wait for daemon #1 to auto-exit on idle (unexpired acquire lease must NOT block idle exit).
	select {
	case err := <-done1:
		if err != nil {
			t.Fatalf("daemon #1 exited with error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("daemon #1 did not exit on idle timeout")
	}

	// Start daemon #2 against the same BERTH_HOME.
	_, cancel2, done2 := startTestServer(t, home, cfg, 30*time.Second, metricsFn)
	defer func() {
		cancel2()
		<-done2
	}()

	c2, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial #2: %v", err)
	}
	defer c2.Close()

	st, err := c2.Status()
	if err != nil {
		t.Fatalf("Status #2: %v", err)
	}
	if len(st.Leases) != 1 || st.Leases[0].Label != "dev-stack" || !st.Leases[0].NonBlocking || st.Leases[0].WeightMB != 0 {
		t.Fatalf("restored leases = %+v, want non-blocking dev-stack", st.Leases)
	}
	if st.HeldMB != 0 {
		t.Fatalf("HeldMB after restart = %d, want 0", st.HeldMB)
	}
}

// High-concurrency test: 10 clients compete for a 4.3 GB budget with 2.0 GB jobs (max 2 concurrent).
func TestConcurrent10ClientsNeverExceedBudget(t *testing.T) {
	home := t.TempDir()
	cfg := config.Config{
		BudgetGB:        4.3,
		MinFreePct:      25,
		SettleSec:       0,
		PollSec:         1,
		Policy:          config.PolicyLearned,
		MinSamples:      3,
		P90SafetyMargin: 1.10,
	}
	_, cancel, doneCh := startTestServer(t, home, cfg, 30*time.Second, func() (platform.MemoryMetrics, error) {
		return platform.MemoryMetrics{FreePct: 50, Pressure: platform.PressureNormal}, nil
	})
	defer func() {
		cancel()
		<-doneCh
	}()

	var running atomic.Int32
	var maxConcurrent atomic.Int32
	var wg sync.WaitGroup

	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			c, err := daemon.Dial(home)
			if err != nil {
				t.Errorf("client %d dial: %v", idx, err)
				return
			}
			defer c.Close()

			msg, err := c.Send(daemon.ClientMsg{
				Type:       "admit",
				Mode:       gate.ModeExec,
				Label:      "job",
				Key:        "dir:/tmp\njob",
				ExplicitGB: 2.0,
				Priority:   gate.PriorityBackground,
				PID:        os.Getpid(),
			})
			if err != nil {
				t.Errorf("client %d admit: %v", idx, err)
				return
			}
			for msg.Type == "wait" {
				msg, err = c.ReadWithTimeout(10 * time.Second)
				if err != nil {
					t.Errorf("client %d wait read: %v", idx, err)
					return
				}
			}
			if msg.Type != "grant" {
				t.Errorf("client %d unexpected msg: %+v", idx, msg)
				return
			}

			cur := running.Add(1)
			for {
				prev := maxConcurrent.Load()
				if cur <= prev || maxConcurrent.CompareAndSwap(prev, cur) {
					break
				}
			}
			time.Sleep(30 * time.Millisecond)
			running.Add(-1)

			_, _ = c.Send(daemon.ClientMsg{
				Type:       "done",
				ID:         msg.ID,
				PeakMB:     500,
				DurationMs: 30,
				ExitCode:   0,
				Outcome:    "ok",
			})
		}(i)
	}
	wg.Wait()

	if max := maxConcurrent.Load(); max > 2 {
		t.Fatalf("budget violated: maxConcurrent = %d (each 2.0 GB > 4.3 GB budget)", max)
	}
	if max := maxConcurrent.Load(); max < 1 {
		t.Fatalf("no jobs ran")
	}
}

func TestIdleOlderDaemonRetiresAndHandsOffPreservingLeases(t *testing.T) {
	home := t.TempDir()
	cfg := config.Config{
		HomeDir:         home,
		BudgetGB:        4.3,
		MinFreePct:      25,
		SettleSec:       0,
		PollSec:         1,
		Policy:          config.PolicyLearned,
		MinSamples:      3,
		P90SafetyMargin: 1.10,
	}
	metricsFn := func() (platform.MemoryMetrics, error) {
		return platform.MemoryMetrics{FreePct: 50, Pressure: platform.PressureNormal}, nil
	}

	_, cancelOld, doneOld := startTestServerWithVersion(t, home, cfg, 10*time.Minute, "0.1.0", metricsFn)
	defer cancelOld()

	// Create an unexpired acquire lease on the 0.1.0 daemon.
	c1, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial 0.1.0: %v", err)
	}
	grant, err := c1.Send(daemon.ClientMsg{
		Type:      "admit",
		Mode:      gate.ModeAcquire,
		Label:     "dev-stack",
		Class:     "stack",
		SessionID: "claude:100|t0",
		TTLSec:    3600,
	})
	_ = c1.Close()
	if err != nil || grant.Type != "grant" {
		t.Fatalf("acquire on 0.1.0 failed: resp=%+v err=%v", grant, err)
	}

	var cancelNew context.CancelFunc
	var doneNew chan error
	t.Cleanup(func() {
		if cancelNew != nil {
			cancelNew()
		}
		if doneNew != nil {
			<-doneNew
		}
	})

	var spawnCalls atomic.Int32
	client, err := daemon.DialOrStartWithOptions(home, daemon.DialOptions{
		CallerVersion: "0.2.0",
		StartDaemon: func(h string) error {
			spawnCalls.Add(1)
			srvNew, err := daemon.NewServer(daemon.ServerOptions{
				Config:      cfg,
				IdleTimeout: 10 * time.Minute,
				TickEvery:   50 * time.Millisecond,
				ReadMetrics: metricsFn,
				Version:     "0.2.0",
			})
			if err != nil {
				return err
			}
			ctxNew, cNew := context.WithCancel(context.Background())
			chNew := make(chan error, 1)
			cancelNew = cNew
			doneNew = chNew
			go func() { chNew <- srvNew.Serve(ctxNew) }()
			return nil
		},
	})
	if err != nil {
		t.Fatalf("DialOrStartWithOptions(0.2.0): %v", err)
	}
	defer client.Close()

	// Wait for the old 0.1.0 daemon to exit cleanly and confirm it did NOT delete 0.2.0's socket.
	select {
	case err := <-doneOld:
		if err != nil {
			t.Fatalf("0.1.0 Serve returned error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("idle 0.1.0 daemon did not retire promptly")
	}

	st, err := client.Status()
	if err != nil {
		t.Fatalf("returned client Status() failed (closed client?): %v", err)
	}
	if st.DaemonVersion != "0.2.0" {
		t.Fatalf("DaemonVersion = %q, want 0.2.0", st.DaemonVersion)
	}
	if len(st.Leases) != 1 || st.Leases[0].Label != "dev-stack" || !st.Leases[0].NonBlocking || st.HeldMB != 0 {
		t.Fatalf("leases not preserved across retire handoff: leases=%+v heldMB=%d", st.Leases, st.HeldMB)
	}

	// Verify berth.sock is still bound by 0.2.0 even after 0.1.0's Serve() defer ran.
	cVerify, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("fresh Dial after 0.1.0 exit failed (socket unlinked by old defer?): %v", err)
	}
	defer cVerify.Close()
	if st2, err := cVerify.Status(); err != nil || st2.DaemonVersion != "0.2.0" {
		t.Fatalf("fresh client Status = (%+v, %v), want 0.2.0", st2, err)
	}
}

func TestDialOrStartReturnsErrorInsteadOfClosedClientWhenSuccessorFails(t *testing.T) {
	home := t.TempDir()
	cfg := config.Config{
		HomeDir:         home,
		BudgetGB:        4.3,
		MinFreePct:      25,
		Policy:          config.PolicyLearned,
		MinSamples:      3,
		P90SafetyMargin: 1.10,
	}
	_, cancelOld, doneOld := startTestServerWithVersion(t, home, cfg, 10*time.Minute, "0.1.0", func() (platform.MemoryMetrics, error) {
		return platform.MemoryMetrics{FreePct: 50, Pressure: platform.PressureNormal}, nil
	})
	defer func() {
		cancelOld()
		<-doneOld
	}()

	c, err := daemon.DialOrStartWithOptions(home, daemon.DialOptions{
		CallerVersion: "0.2.0",
		StartDaemon: func(string) error {
			return os.ErrNotExist
		},
	})
	if err == nil {
		_ = c.Close()
		t.Fatalf("expected error when successor daemon fails to start, got nil error and client %+v", c)
	}
	if c != nil {
		t.Fatalf("expected nil client on failed upgrade, got non-nil client")
	}
}

func TestBusyOlderDaemonServesNewerClientsAndRetiresImmediatelyOnDrain(t *testing.T) {
	home := t.TempDir()
	cfg := config.Config{
		HomeDir:         home,
		BudgetGB:        4.3,
		MinFreePct:      25,
		SettleSec:       0,
		PollSec:         1,
		Policy:          config.PolicyLearned,
		MinSamples:      3,
		P90SafetyMargin: 1.10,
	}
	metricsFn := func() (platform.MemoryMetrics, error) {
		return platform.MemoryMetrics{FreePct: 50, Pressure: platform.PressureNormal}, nil
	}

	// Use a 10-minute idle timeout to prove busy retire exits immediately after draining!
	_, cancelOld, doneOld := startTestServerWithVersion(t, home, cfg, 10*time.Minute, "0.1.0", metricsFn)
	defer cancelOld()

	// Start active exec job #1 (2.0 GB) on 0.1.0.
	cExec1, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial exec1: %v", err)
	}
	defer cExec1.Close()

	grant1, err := cExec1.Send(daemon.ClientMsg{
		Type:       "admit",
		Mode:       gate.ModeExec,
		Label:      "long-job-1",
		Key:        "dir:/tmp\nlong-job-1",
		ExplicitGB: 2.0,
		Priority:   gate.PriorityBackground,
		PID:        os.Getpid(),
	})
	if err != nil || grant1.Type != "grant" {
		t.Fatalf("exec1 admit failed: resp=%+v err=%v", grant1, err)
	}

	var spawnCalls atomic.Int32
	dialOpts := daemon.DialOptions{
		CallerVersion: "0.2.0",
		StartDaemon: func(string) error {
			spawnCalls.Add(1)
			return os.ErrInvalid
		},
	}

	// Newer 0.2.0 client queries status while 0.1.0 is busy: must NOT fail with closed conn!
	cStatus, err := daemon.DialOrStartWithOptions(home, dialOpts)
	if err != nil {
		t.Fatalf("0.2.0 DialOrStart for status while busy: %v", err)
	}
	st, err := cStatus.Status()
	_ = cStatus.Close()
	if err != nil {
		t.Fatalf("0.2.0 Status() while busy failed: %v", err)
	}
	if st.DaemonVersion != "0.1.0" || len(st.Running) != 1 {
		t.Fatalf("unexpected status during busy retire: version=%q running=%+v", st.DaemonVersion, st.Running)
	}
	if spawnCalls.Load() != 0 {
		t.Fatalf("expected 0 daemon spawns while 0.1.0 is busy, got %d", spawnCalls.Load())
	}

	// Newer 0.2.0 client requests admit (2.0 GB) while 0.1.0 is still busy: must succeed on 0.1.0!
	cExec2, err := daemon.DialOrStartWithOptions(home, dialOpts)
	if err != nil {
		t.Fatalf("0.2.0 DialOrStart for admit while busy: %v", err)
	}
	grant2, err := cExec2.Send(daemon.ClientMsg{
		Type:       "admit",
		Mode:       gate.ModeExec,
		Label:      "job-2",
		Key:        "dir:/tmp\njob-2",
		ExplicitGB: 2.0,
		Priority:   gate.PriorityBackground,
		PID:        os.Getpid(),
	})
	if err != nil || grant2.Type != "grant" {
		_ = cExec2.Close()
		t.Fatalf("0.2.0 admit while busy failed: resp=%+v err=%v", grant2, err)
	}

	// Complete both active exec jobs and close their connections.
	if _, err := cExec2.Send(daemon.ClientMsg{Type: "done", ID: grant2.ID, PeakMB: 400, DurationMs: 50, Outcome: "ok"}); err != nil {
		t.Fatalf("exec2 done: %v", err)
	}
	_ = cExec2.Close()

	// Daemon must NOT have retired yet while exec1 is still running.
	select {
	case err := <-doneOld:
		t.Fatalf("0.1.0 retired prematurely while exec1 still active (err=%v)", err)
	case <-time.After(80 * time.Millisecond):
	}

	drainAt := time.Now()
	if _, err := cExec1.Send(daemon.ClientMsg{Type: "done", ID: grant1.ID, PeakMB: 600, DurationMs: 120, Outcome: "ok"}); err != nil {
		t.Fatalf("exec1 done: %v", err)
	}
	_ = cExec1.Close()

	// As soon as the last active job drains, 0.1.0 must retire immediately without waiting 10 minutes!
	select {
	case err := <-doneOld:
		if err != nil {
			t.Fatalf("0.1.0 exited with error after drain: %v", err)
		}
		if elapsed := time.Since(drainAt); elapsed > time.Second {
			t.Fatalf("0.1.0 took %v to retire after draining, want <= 1s", elapsed)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("0.1.0 did not retire after active exec jobs drained")
	}
}

func TestDevAndOlderClientsNeverRetireRunningDaemon(t *testing.T) {
	cases := []struct {
		name      string
		daemonVer string
		callerVer string
	}{
		{"dev-sha client against 0.1.0 release daemon", "0.1.0", "dev-abc1234"},
		{"bare dev client against 0.1.0 release daemon", "0.1.0", "dev"},
		{"release client against dev-sha daemon", "dev-abc1234", "0.2.0"},
		{"older 0.1.0 client against newer 0.2.0 daemon", "0.2.0", "0.1.0"},
		{"equal 0.2.0 client against 0.2.0 daemon", "0.2.0", "0.2.0"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			cfg := config.Config{
				HomeDir:         home,
				BudgetGB:        4.3,
				MinFreePct:      25,
				Policy:          config.PolicyLearned,
				MinSamples:      3,
				P90SafetyMargin: 1.10,
			}
			_, cancel, done := startTestServerWithVersion(t, home, cfg, 10*time.Minute, tc.daemonVer, func() (platform.MemoryMetrics, error) {
				return platform.MemoryMetrics{FreePct: 50, Pressure: platform.PressureNormal}, nil
			})
			defer func() {
				cancel()
				<-done
			}()

			var spawnCalls atomic.Int32
			c, err := daemon.DialOrStartWithOptions(home, daemon.DialOptions{
				CallerVersion: tc.callerVer,
				StartDaemon: func(string) error {
					spawnCalls.Add(1)
					return os.ErrInvalid
				},
			})
			if err != nil {
				t.Fatalf("DialOrStartWithOptions(%q -> %q): %v", tc.callerVer, tc.daemonVer, err)
			}
			defer c.Close()

			st, err := c.Status()
			if err != nil {
				t.Fatalf("Status() failed: %v", err)
			}
			if st.DaemonVersion != tc.daemonVer {
				t.Fatalf("DaemonVersion = %q, want %q", st.DaemonVersion, tc.daemonVer)
			}
			if spawnCalls.Load() != 0 {
				t.Fatalf("expected 0 retire/spawn attempts, got %d", spawnCalls.Load())
			}
		})
	}
}

func TestServerResolvesRAMScaledDefaultsWhenConfigFieldsAreUnset(t *testing.T) {
	const gib = uint64(1024 * 1024 * 1024)

	home := t.TempDir()
	cfg := config.Config{
		HomeDir:         home,
		Policy:          config.PolicyLearned,
		MinSamples:      3,
		P90SafetyMargin: 1.10,
	}
	_, cancel, done := startTestServer(t, home, cfg, 10*time.Minute, func() (platform.MemoryMetrics, error) {
		return platform.MemoryMetrics{
			FreePct:    50,
			Pressure:   platform.PressureNormal,
			TotalBytes: 64 * gib,
		}, nil
	})
	defer func() {
		cancel()
		<-done
	}()

	c, err := daemon.DialTimeout(home, time.Second)
	if err != nil {
		t.Fatalf("DialTimeout: %v", err)
	}
	defer c.Close()

	st, err := c.Status()
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	// 64 GiB at 50% free with default 10% floor -> dynamic budget = 32768 - 6553 = 26215 MB.
	if st.BudgetMB != 26215 {
		t.Fatalf("BudgetMB = %d, want 26215 (dynamic headroom at 50%% free on 64 GiB)", st.BudgetMB)
	}
	if st.MinFreePct != 10 {
		t.Fatalf("MinFreePct = %d, want 10", st.MinFreePct)
	}
}

func TestDaemonStatusTracksDynamicBudgetLiveHeadroomAndPinnedOverride(t *testing.T) {
	const gib = uint64(1024 * 1024 * 1024)

	t.Run("dynamic budget tracks freePct, holder live usage, and clamps RemainingMB >= 0", func(t *testing.T) {
		home := t.TempDir()
		var mu sync.Mutex
		cur := platform.MemoryMetrics{
			FreePct:    50,
			Pressure:   platform.PressureWarn,
			TotalBytes: 16 * gib,
		}
		cfg := config.Config{
			HomeDir:         home,
			SettleSec:       0,
			PollSec:         1,
			Policy:          config.PolicyStatic,
			MinSamples:      3,
			P90SafetyMargin: 1.10,
		}
		_, cancel, done := startTestServer(t, home, cfg, 30*time.Second, func() (platform.MemoryMetrics, error) {
			mu.Lock()
			defer mu.Unlock()
			return cur, nil
		})
		defer func() {
			cancel()
			<-done
		}()

		ctrl, err := daemon.Dial(home)
		if err != nil {
			t.Fatalf("Dial ctrl: %v", err)
		}
		defer ctrl.Close()

		// Idle 16 GiB at 50% free (10% floor = 1638 MB) -> 8192 - 1638 = 6554 MB.
		st0, err := ctrl.Status()
		if err != nil {
			t.Fatalf("Status idle: %v", err)
		}
		if st0.BudgetMB != 6554 || st0.RemainingMB != 6554 || st0.MinFreePct != 10 {
			t.Fatalf("idle status = (budget=%d, rem=%d, minFree=%d), want (6554, 6554, 10)", st0.BudgetMB, st0.RemainingMB, st0.MinFreePct)
		}

		// Admit a 4.0 GB build job, then report 2048 MB live usage while freePct drops 50% -> 38%.
		job1, err := daemon.Dial(home)
		if err != nil {
			t.Fatalf("Dial job1: %v", err)
		}
		defer job1.Close()
		g1, err := job1.Send(daemon.ClientMsg{
			Type: "admit", Mode: gate.ModeExec, Label: "build-1", ExplicitGB: 4.0, Priority: gate.PriorityBackground, PID: os.Getpid(),
		})
		if err != nil || g1.Type != "grant" {
			t.Fatalf("admit build-1 = (%+v, %v)", g1, err)
		}
		if err := job1.Write(daemon.ClientMsg{Type: "usage", ID: g1.ID, CurrentMB: 2048}); err != nil {
			t.Fatalf("write usage: %v", err)
		}
		mu.Lock()
		cur.FreePct = 38
		mu.Unlock()

		// Wait briefly for usage frame to be applied, then verify dynamic budget stays ~6635 MB.
		var st1 *daemon.StatusResponse
		for i := 0; i < 20; i++ {
			st1, err = ctrl.Status()
			if err != nil {
				t.Fatalf("Status ramped: %v", err)
			}
			if st1.BudgetMB == 6635 {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if st1.BudgetMB != 6635 || st1.HeldMB != 4096 || st1.RemainingMB != 2539 {
			t.Fatalf("ramped status = (budget=%d, held=%d, rem=%d), want (6635, 4096, 2539)", st1.BudgetMB, st1.HeldMB, st1.RemainingMB)
		}

		// Admit a second 2.0 GB job under warn pressure (4096 + 2048 = 6144 <= 6635).
		job2, err := daemon.Dial(home)
		if err != nil {
			t.Fatalf("Dial job2: %v", err)
		}
		defer job2.Close()
		g2, err := job2.Send(daemon.ClientMsg{
			Type: "admit", Mode: gate.ModeExec, Label: "test-2", ExplicitGB: 2.0, Priority: gate.PriorityBackground, PID: os.Getpid(),
		})
		if err != nil || g2.Type != "grant" {
			t.Fatalf("expected test-2 granted under warn pressure + dynamic budget, got (%+v, %v)", g2, err)
		}

		// External RAM drop to 15% free contracts budget to 2048 + 819 = 2867 MB (above 12.5% floor 2048 MB) while HeldMB=6144 -> RemainingMB must clamp to 0.
		mu.Lock()
		cur.FreePct = 15
		mu.Unlock()
		st2, err := ctrl.Status()
		if err != nil {
			t.Fatalf("Status contracted: %v", err)
		}
		if st2.BudgetMB != 2867 || st2.HeldMB != 6144 || st2.RemainingMB != 0 {
			t.Fatalf("contracted status = (budget=%d, held=%d, rem=%d), want (2867, 6144, 0)", st2.BudgetMB, st2.HeldMB, st2.RemainingMB)
		}
	})

	t.Run("explicit budgetGB pins Status().BudgetMB regardless of freePct", func(t *testing.T) {
		home := t.TempDir()
		cfg := config.Config{
			HomeDir:         home,
			BudgetGB:        5.5,
			BudgetExplicit:  true,
			DynamicBudget:   false,
			MinFreePct:      10,
			Policy:          config.PolicyStatic,
			MinSamples:      3,
			P90SafetyMargin: 1.10,
		}
		_, cancel, done := startTestServer(t, home, cfg, 30*time.Second, func() (platform.MemoryMetrics, error) {
			return platform.MemoryMetrics{FreePct: 85, Pressure: platform.PressureNormal, TotalBytes: 16 * gib}, nil
		})
		defer func() {
			cancel()
			<-done
		}()

		ctrl, err := daemon.Dial(home)
		if err != nil {
			t.Fatalf("Dial ctrl: %v", err)
		}
		defer ctrl.Close()
		st, err := ctrl.Status()
		if err != nil {
			t.Fatalf("Status: %v", err)
		}
		if st.BudgetMB != 5632 {
			t.Fatalf("pinned BudgetMB = %d, want 5632 (5.5 GB)", st.BudgetMB)
		}
	})

	t.Run("hot-reload restores dynamic budget when config.json is created then deleted", func(t *testing.T) {
		t.Setenv("BERTH_BUDGET_GB", "")
		t.Setenv("BERTH_MIN_FREE", "")

		home := t.TempDir()
		cfgPath := filepath.Join(home, "config.json")
		cfg, err := config.LoadFromHome(home, 16*gib)
		if err != nil {
			t.Fatalf("LoadFromHome: %v", err)
		}

		// Use TotalMB without TotalBytes to also exercise EffectiveTotalBytes() propagation.
		_, cancel, done := startTestServer(t, home, cfg, 30*time.Second, func() (platform.MemoryMetrics, error) {
			return platform.MemoryMetrics{
				FreePct:  90,
				Pressure: platform.PressureNormal,
				TotalMB:  16384,
			}, nil
		})
		defer func() {
			cancel()
			<-done
		}()

		ctrl, err := daemon.Dial(home)
		if err != nil {
			t.Fatalf("Dial ctrl: %v", err)
		}
		defer ctrl.Close()

		// Initially dynamic at 90% free -> clamps to 65% max (10650 MB on both Darwin and Linux).
		st0, err := ctrl.Status()
		if err != nil || st0.BudgetMB != 10650 {
			t.Fatalf("initial dynamic BudgetMB = (%+v, %v), want 10650", st0, err)
		}

		// 1. Create config.json pinning static budgetGB = 5.0 (5120 MB).
		if err := os.WriteFile(cfgPath, []byte(`{"budgetGB": 5.0}`), 0o600); err != nil {
			t.Fatalf("write config.json: %v", err)
		}
		future := time.Now().Add(2 * time.Second)
		_ = os.Chtimes(cfgPath, future, future)

		deadline := time.Now().Add(2 * time.Second)
		var stPinned *daemon.StatusResponse
		for time.Now().Before(deadline) {
			stPinned, err = ctrl.Status()
			if err != nil {
				t.Fatalf("Status pinned: %v", err)
			}
			if stPinned.BudgetMB == 5120 {
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		if stPinned.BudgetMB != 5120 {
			t.Fatalf("after creating config.json, BudgetMB = %d, want 5120", stPinned.BudgetMB)
		}

		// 2. Delete config.json -> daemon must reset cfgModTime and restore dynamic budget (10650 MB).
		if err := os.Remove(cfgPath); err != nil {
			t.Fatalf("remove config.json: %v", err)
		}
		deadline = time.Now().Add(2 * time.Second)
		var stRestored *daemon.StatusResponse
		for time.Now().Before(deadline) {
			stRestored, err = ctrl.Status()
			if err != nil {
				t.Fatalf("Status restored: %v", err)
			}
			if stRestored.BudgetMB == 10650 {
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		if stRestored.BudgetMB != 10650 {
			t.Fatalf("after deleting config.json, BudgetMB = %d, want dynamic 10650", stRestored.BudgetMB)
		}
	})
}

func startSleepingOwner(t *testing.T) (*exec.Cmd, int, string) {
	t.Helper()
	cmd := exec.Command("sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start sleeping owner: %v", err)
	}
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	})
	pid := cmd.Process.Pid
	start, err := platform.PidStartTime(pid)
	if err != nil {
		t.Fatalf("PidStartTime(%d): %v", pid, err)
	}
	return cmd, pid, start
}

func TestSessionBoundLeaseAutoReleasesWithinOneSecondAndUnblocksQueue(t *testing.T) {
	home := t.TempDir()
	cfg := config.Config{
		BudgetGB:        4.3,
		MinFreePct:      25,
		SettleSec:       0,
		PollSec:         1,
		Policy:          config.PolicyLearned,
		MinSamples:      3,
		P90SafetyMargin: 1.10,
	}
	_, cancel, doneCh := startTestServer(t, home, cfg, 30*time.Second, func() (platform.MemoryMetrics, error) {
		return platform.MemoryMetrics{FreePct: 50, Pressure: platform.PressureNormal}, nil
	})
	defer func() {
		cancel()
		<-doneCh
	}()

	ownerCmd, ownerPID, ownerStart := startSleepingOwner(t)

	// Acquire a 1.5 GB stack lease bound to ownerPID (1.5 + 4.0 = 5.5 > 4.3 GB budget).
	cAcq, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial acquire: %v", err)
	}
	grant, err := cAcq.Send(daemon.ClientMsg{
		Type:      "admit",
		Mode:      gate.ModeAcquire,
		Label:     "dev-stack",
		Class:     "stack",
		SessionID: "agy:session-a",
		PID:       ownerPID,
		PIDStart:  ownerStart,
		TTLSec:    7200,
	})
	_ = cAcq.Close()
	if err != nil || grant.Type != "grant" {
		t.Fatalf("acquire failed: resp=%+v err=%v", grant, err)
	}

	// A 4.0 GB build job from another session must admit immediately alongside the non-blocking stack lease!
	buildClient, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial buildClient: %v", err)
	}
	defer buildClient.Close()
	buildResp, err := buildClient.Send(daemon.ClientMsg{
		Type:      "admit",
		Mode:      gate.ModeExec,
		Label:     "web-build",
		Key:       "dir:/tmp\nbuild",
		Class:     "build",
		Priority:  gate.PriorityBackground,
		SessionID: "claude:session-b",
		PID:       os.Getpid(),
	})
	if err != nil || buildResp.Type != "grant" {
		t.Fatalf("expected build to admit immediately alongside stack lease, got resp=%+v err=%v", buildResp, err)
	}

	// Kill the session owner process and verify daemon prunes the lease within 1s from Status() and leases.json.
	killAt := time.Now()
	if err := ownerCmd.Process.Kill(); err != nil {
		t.Fatalf("kill owner: %v", err)
	}
	_ = ownerCmd.Wait()

	ctrl, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial ctrl: %v", err)
	}
	defer ctrl.Close()

	pruned := false
	for time.Since(killAt) <= time.Second {
		status, err := ctrl.Status()
		if err != nil {
			t.Fatalf("Status: %v", err)
		}
		if len(status.Leases) == 0 {
			pruned = true
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !pruned {
		t.Fatalf("session-bound lease was not auto-released within 1s after owner exit")
	}

	// Verify leases.json was updated on disk to drop the dead lease.
	st, err := store.Open(home, 20, 90)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	live, err := st.LoadLiveLeases(time.Now().UTC())
	if err != nil {
		t.Fatalf("LoadLiveLeases: %v", err)
	}
	if len(live) != 0 {
		t.Fatalf("expected leases.json to have 0 live leases after auto-release, got %+v", live)
	}
}

func TestDetachedAndLegacyLeasesSurviveOwnerExitAndRestartWhileDeadBoundLeaseIsPruned(t *testing.T) {
	home := t.TempDir()
	cfg := config.Config{
		BudgetGB:        4.3,
		MinFreePct:      25,
		SettleSec:       0,
		PollSec:         1,
		Policy:          config.PolicyLearned,
		MinSamples:      3,
		P90SafetyMargin: 1.10,
	}
	metricsFn := func() (platform.MemoryMetrics, error) {
		return platform.MemoryMetrics{FreePct: 50, Pressure: platform.PressureNormal}, nil
	}

	// Pre-write a legacy leases.json (no ownerPid field) to verify backward compatibility.
	now := time.Now().UTC()
	legacyJSON := `{
  "version": 1,
  "leases": [
    {
      "id": 1,
      "label": "legacy-stack",
      "weightMB": 512,
      "sessionId": "claude:999999|old",
      "since": "` + now.Format(time.RFC3339) + `",
      "expiresAt": "` + now.Add(time.Hour).Format(time.RFC3339) + `"
    }
  ]
}
`
	if err := os.WriteFile(filepath.Join(home, "leases.json"), []byte(legacyJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	_, cancel1, done1 := startTestServer(t, home, cfg, 30*time.Second, metricsFn)

	// Acquire a detached lease and a session-bound lease on daemon #1.
	ownerCmd, ownerPID, ownerStart := startSleepingOwner(t)

	c1, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial #1: %v", err)
	}
	if resp, err := c1.Send(daemon.ClientMsg{
		Type:      "admit",
		Mode:      gate.ModeAcquire,
		Label:     "detached-stack",
		Class:     "small",
		SessionID: "sess-detached",
		Detached:  true,
		TTLSec:    3600,
	}); err != nil || resp.Type != "grant" {
		t.Fatalf("detached acquire failed: resp=%+v err=%v", resp, err)
	}
	if resp, err := c1.Send(daemon.ClientMsg{
		Type:      "admit",
		Mode:      gate.ModeAcquire,
		Label:     "bound-stack",
		Class:     "small",
		SessionID: "sess-bound",
		PID:       ownerPID,
		PIDStart:  ownerStart,
		TTLSec:    3600,
	}); err != nil || resp.Type != "grant" {
		t.Fatalf("bound acquire failed: resp=%+v err=%v", resp, err)
	}

	// Same-session exec admits via normal gates (not inherited) when no blocking job holds budget.
	runResp, err := c1.Send(daemon.ClientMsg{
		Type:      "admit",
		Mode:      gate.ModeExec,
		Label:     "verify-under-detached",
		Key:       "dir:/tmp\nverify",
		Class:     "integration",
		SessionID: "sess-detached",
		PID:       os.Getpid(),
	})
	if err != nil || runResp.Type != "grant" || runResp.Inherited || runResp.InheritedFrom != "" {
		t.Fatalf("expected normal non-inherited grant alongside detached lease, got resp=%+v err=%v", runResp, err)
	}
	_, _ = c1.Send(daemon.ClientMsg{Type: "done", ID: runResp.ID, Outcome: "ok"})
	_ = c1.Close()

	// Stop daemon #1, then kill ownerCmd while no daemon is running.
	cancel1()
	<-done1

	if err := ownerCmd.Process.Kill(); err != nil {
		t.Fatalf("kill owner while daemon down: %v", err)
	}
	_ = ownerCmd.Wait()

	// Restart daemon #2: bound-stack must be pruned on startup, while legacy-stack and detached-stack remain.
	_, cancel2, done2 := startTestServer(t, home, cfg, 30*time.Second, metricsFn)
	defer func() {
		cancel2()
		<-done2
	}()

	c2, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial #2: %v", err)
	}
	defer c2.Close()

	st, err := c2.Status()
	if err != nil {
		t.Fatalf("Status #2: %v", err)
	}
	byLabel := make(map[string]daemon.LeaseView)
	for _, l := range st.Leases {
		byLabel[l.Label] = l
	}
	if _, ok := byLabel["bound-stack"]; ok {
		t.Fatalf("expected bound-stack to be pruned on daemon restart, got %+v", st.Leases)
	}
	if st.HeldMB != 0 {
		t.Fatalf("expected HeldMB == 0 after restart, got %d", st.HeldMB)
	}
	if leg, ok := byLabel["legacy-stack"]; !ok || !leg.NonBlocking || leg.WeightMB != 0 {
		t.Fatalf("expected legacy-stack to survive restart as non-blocking (WeightMB=0), got %+v", st.Leases)
	}
	if det, ok := byLabel["detached-stack"]; !ok || !det.Detached || det.OwnerPID != 0 || !det.NonBlocking {
		t.Fatalf("expected detached-stack to survive restart with Detached=true OwnerPID=0 NonBlocking=true, got %+v", st.Leases)
	}

	// Verify leases.json on disk also dropped bound-stack.
	diskStore, err := store.Open(home, 20, 90)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	diskLeases, err := diskStore.LoadLiveLeases(time.Now().UTC())
	if err != nil || len(diskLeases) != 2 {
		t.Fatalf("expected 2 persisted leases on disk after startup prune, got (%+v, %v)", diskLeases, err)
	}
}

func TestDaemonNonBlockingStackExecAndNoSameSessionBypass(t *testing.T) {
	home := t.TempDir()
	cfg := config.Config{
		BudgetGB:        4.3,
		MinFreePct:      25,
		SettleSec:       30,
		MaxCPUPct:       90,
		PollSec:         1,
		Policy:          config.PolicyLearned,
		MinSamples:      3,
		P90SafetyMargin: 1.10,
	}
	metricsFn := func() (platform.MemoryMetrics, error) {
		return platform.MemoryMetrics{FreePct: 40, Pressure: platform.PressureWarn, CPUPct: 95, CPUs: 8, CPUSupported: true}, nil
	}
	_, cancel, doneCh := startTestServer(t, home, cfg, 30*time.Second, metricsFn)
	defer func() {
		cancel()
		<-doneCh
	}()

	// Session A acquires a stack lease and starts a --class stack exec.
	cAcq, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial acquire: %v", err)
	}
	acqResp, err := cAcq.Send(daemon.ClientMsg{
		Type: "admit", Mode: gate.ModeAcquire, Label: "dev-stack", Class: "stack", SessionID: "sess-a", Detached: true, TTLSec: 3600,
	})
	_ = cAcq.Close()
	if err != nil || acqResp.Type != "grant" || !acqResp.NonBlocking || acqResp.EstimateMB != 0 {
		t.Fatalf("acquire resp = (%+v, %v)", acqResp, err)
	}

	cStack, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial stack exec: %v", err)
	}
	defer cStack.Close()
	stackGrant, err := cStack.Send(daemon.ClientMsg{
		Type: "admit", Mode: gate.ModeExec, Label: "compose up", Key: "dir:/repo\ncompose", NormalizedCmd: "docker compose up",
		Class: "stack", SessionID: "sess-a", PID: os.Getpid(),
	})
	if err != nil || stackGrant.Type != "grant" || !stackGrant.NonBlocking || stackGrant.EstimateMB != 1536 {
		t.Fatalf("stack exec grant = (%+v, %v)", stackGrant, err)
	}
	if err := cStack.Write(daemon.ClientMsg{Type: "usage", ID: stackGrant.ID, CurrentMB: 2048}); err != nil {
		t.Fatalf("write usage: %v", err)
	}

	// Session B starts a 4.0 GB build immediately (lone-run preserved despite stack lease + 2 GB live stack exec).
	cBuild, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial build: %v", err)
	}
	defer cBuild.Close()
	buildGrant, err := cBuild.Send(daemon.ClientMsg{
		Type: "admit", Mode: gate.ModeExec, Label: "sess-b-build", Key: "dir:/repo\nbuild",
		Class: "build", SessionID: "sess-b", PID: os.Getpid(),
	})
	if err != nil || buildGrant.Type != "grant" || buildGrant.NonBlocking {
		t.Fatalf("expected Session B 4.0 GB build granted alongside stack lease & stack exec, got (%+v, %v)", buildGrant, err)
	}

	// Session A tries to start a 2.0 GB integration job (same session as dev-stack):
	// Must NOT bypass Session B's 4.0 GB build!
	cSameSess, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial same-session exec: %v", err)
	}
	defer cSameSess.Close()
	sameWait, err := cSameSess.Send(daemon.ClientMsg{
		Type: "admit", Mode: gate.ModeExec, Label: "sess-a-int", Key: "dir:/repo\nint",
		Class: "integration", SessionID: "sess-a", PID: os.Getpid(),
	})
	if err != nil || sameWait.Type != "wait" {
		t.Fatalf("expected Session A integration to wait behind Session B build (no inheritance bypass), got (%+v, %v)", sameWait, err)
	}
	if strings.Contains(sameWait.Reason, "dev-stack") || strings.Contains(sameWait.Reason, "compose up") {
		t.Fatalf("wait reason should not cite non-blocking stack holders, got %q", sameWait.Reason)
	}

	// Status reports HeldMB == 4096 (only Session B's build), stack exec with NonBlocking=true & CurrentMB=2048, and lease NonBlocking=true & WeightMB=0.
	ctrl, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial ctrl: %v", err)
	}
	defer ctrl.Close()
	st, err := ctrl.Status()
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if st.HeldMB != 4096 {
		t.Fatalf("HeldMB = %d, want 4096", st.HeldMB)
	}
	if len(st.Leases) != 1 || !st.Leases[0].NonBlocking || st.Leases[0].WeightMB != 0 {
		t.Fatalf("unexpected Leases: %+v", st.Leases)
	}
	foundStackRun := false
	for _, r := range st.Running {
		if r.Label == "compose up" {
			foundStackRun = r.NonBlocking && r.CurrentMB == 2048 && r.EstimateMB == 1536
		}
	}
	if !foundStackRun {
		t.Fatalf("expected non-blocking stack run with CurrentMB=2048 in Running, got %+v", st.Running)
	}

	// Completing the --class stack exec records its sample and telemetry cleanly.
	if ack, err := cStack.Send(daemon.ClientMsg{
		Type: "done", ID: stackGrant.ID, PeakMB: 2100, WaitMs: 0, DurationMs: 500, ExitCode: 0, Outcome: "ok",
	}); err != nil || ack.Type != "ok" {
		t.Fatalf("done stack exec = (%+v, %v)", ack, err)
	}
	stStore, err := store.Open(home, 20, 90)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	if rec, ok := stStore.Records()["dir:/repo\ncompose"]; !ok || len(rec.Samples) != 1 || rec.Samples[0].PeakMB != 2100 {
		t.Fatalf("expected learned sample for --class stack exec, got %+v", stStore.Records())
	}
	if tel, err := stStore.ReadTelemetry(); err != nil || len(tel) != 1 || tel[0].Class != "stack" || tel[0].PeakMB != 2100 {
		t.Fatalf("expected telemetry entry for --class stack exec, got (%+v, %v)", tel, err)
	}
}
