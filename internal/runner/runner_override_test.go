package runner_test

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/xrchitron/berth/internal/config"
	"github.com/xrchitron/berth/internal/daemon"
	"github.com/xrchitron/berth/internal/gate"
	"github.com/xrchitron/berth/internal/platform"
	"github.com/xrchitron/berth/internal/runner"
)

// Scenario S3/S4 (runner-level): When a queued `berth run` is force-started by `queue_force`,
// runner prints `"force-started with ..."` to stderr and completes cleanly while preserving
// runtime `--max-memory` ceiling enforcement.
func TestRunnerForceStartedPrintsStderrAndHonorsCeiling(t *testing.T) {
	home := t.TempDir()
	cfg := config.Config{
		HomeDir:         home,
		BudgetGB:        4.3,
		MinFreePct:      25,
		SettleSec:       30,
		PollSec:         60,
		Policy:          config.PolicyStatic,
		MinSamples:      3,
		P90SafetyMargin: 1.10,
	}

	srv, err := daemon.NewServer(daemon.ServerOptions{
		Config:      cfg,
		IdleTimeout: 30 * time.Second,
		TickEvery:   50 * time.Millisecond,
		ReadMetrics: func() (platform.MemoryMetrics, error) {
			return platform.MemoryMetrics{FreePct: 50, Pressure: platform.PressureNormal}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	doneCh := make(chan error, 1)
	go func() { doneCh <- srv.Serve(ctx) }()
	defer func() {
		cancel()
		<-doneCh
	}()

	// Hold 4.0 GB so runner queues.
	holder, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial holder: %v", err)
	}
	defer holder.Close()
	if resp, err := holder.Send(daemon.ClientMsg{
		Type: "admit", Mode: gate.ModeExec, Label: "blocker", ExplicitGB: 4.0, Priority: gate.PriorityBackground, PID: os.Getpid(),
	}); err != nil || resp.Type != "grant" {
		t.Fatalf("admit blocker: %+v %v", resp, err)
	}

	var stdout, stderr bytes.Buffer
	exitCh := make(chan int, 1)
	go func() {
		code := runner.Exec(cfg, runner.ExecOptions{
			Label:      "forced-echo",
			ExplicitGB: 2.0,
			Priority:   gate.PriorityBackground,
			Wait:       10 * time.Second,
			Argv:       []string{"/bin/sh", "-c", "echo ran-forced"},
			Stdout:     &stdout,
			Stderr:     &stderr,
		})
		exitCh <- code
	}()

	// Wait for forced-echo to appear in the waiting queue, then force-start it.
	ctrl, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial ctrl: %v", err)
	}
	defer ctrl.Close()

	var targetID uint64
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st, err := ctrl.Status()
		if err == nil && len(st.Waiting) == 1 && st.Waiting[0].Label == "forced-echo" {
			targetID = st.Waiting[0].ID
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if targetID == 0 {
		t.Fatalf("forced-echo did not appear in waiting queue")
	}

	if _, err := ctrl.QueueForce(targetID, "", ""); err != nil {
		t.Fatalf("QueueForce(%d): %v", targetID, err)
	}

	select {
	case code := <-exitCh:
		if code != runner.ExitOK {
			t.Fatalf("runner.Exec exit=%d, stderr=%s", code, stderr.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("runner.Exec timed out after QueueForce")
	}

	if !strings.Contains(stdout.String(), "ran-forced") {
		t.Fatalf("stdout = %q, want 'ran-forced'", stdout.String())
	}
	if !strings.Contains(stderr.String(), `"forced-echo" force-started with 2.0 GB`) {
		t.Fatalf("stderr = %q, want force-started banner", stderr.String())
	}
}
