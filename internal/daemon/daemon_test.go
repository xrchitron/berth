package daemon_test

import (
	"context"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xrchitron/berth/internal/config"
	"github.com/xrchitron/berth/internal/daemon"
	"github.com/xrchitron/berth/internal/gate"
	"github.com/xrchitron/berth/internal/platform"
)

func startTestServer(t *testing.T, home string, cfg config.Config, idle time.Duration, metricsFn func() (platform.MemoryMetrics, error)) (*daemon.Server, context.CancelFunc, <-chan error) {
	t.Helper()
	cfg.HomeDir = home
	srv, err := daemon.NewServer(daemon.ServerOptions{
		Config:      cfg,
		IdleTimeout: idle,
		TickEvery:   50 * time.Millisecond,
		ReadMetrics: metricsFn,
		Version:     "test-1.0",
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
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
	if len(st.Leases) != 1 || st.Leases[0].Label != "dev-stack" {
		t.Fatalf("restored leases = %+v, want dev-stack", st.Leases)
	}
	if st.HeldMB != 1536 {
		t.Fatalf("HeldMB after restart = %d, want 1536", st.HeldMB)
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
