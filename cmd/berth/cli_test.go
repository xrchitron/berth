package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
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

func TestParseRunArgsAcceptsHeavyRunCompatibleFlags(t *testing.T) {
	opts, code := parseRunArgs("exec", []string{
		"--label", "worker: unit tests",
		"--class", "unit",
		"--wait", "1800",
		"--priority", "interactive",
		"--source", "claude",
		"--max-memory", "2.5G",
		"--timeout", "5m",
		"--",
		"npx", "jest", "--maxWorkers=2",
	})
	if code != 0 {
		t.Fatalf("parseRunArgs failed with exit code %d", code)
	}
	if opts.Label != "worker: unit tests" || opts.Class != "unit" || opts.Wait != 1800*time.Second {
		t.Fatalf("unexpected opts: %+v", opts)
	}
	if opts.Priority != gate.PriorityInteractive || opts.Source != "claude" {
		t.Fatalf("unexpected priority/source: %+v", opts)
	}
	if opts.MaxMemoryMB != 2560 || opts.Timeout != 5*time.Minute {
		t.Fatalf("MaxMemoryMB=%d Timeout=%v, want 2560 and 5m", opts.MaxMemoryMB, opts.Timeout)
	}
	if len(opts.Argv) != 3 || opts.Argv[0] != "npx" {
		t.Fatalf("Argv = %v", opts.Argv)
	}
}

func TestParseRunArgsRejectsConflictingClassAndGB(t *testing.T) {
	_, code := parseRunArgs("run", []string{"--class", "unit", "--gb", "2.0", "--", "echo", "hi"})
	if code != runner.ExitUsage {
		t.Fatalf("expected exit 2 for --class + --gb, got %d", code)
	}
}

func TestParseRunArgsRejectsMissingCommand(t *testing.T) {
	_, code := parseRunArgs("run", []string{"--class", "small"})
	if code != runner.ExitUsage {
		t.Fatalf("expected exit 2 for missing command, got %d", code)
	}
}

func TestParseAcquireArgsRequiresLabelAndRejectsClassGBConflict(t *testing.T) {
	if _, code := parseAcquireArgs([]string{"--class", "stack"}); code != runner.ExitUsage {
		t.Fatalf("expected exit 2 when --label missing, got %d", code)
	}
	if _, code := parseAcquireArgs([]string{"--label", "stack", "--class", "stack", "--gb", "1.5"}); code != runner.ExitUsage {
		t.Fatalf("expected exit 2 for --class + --gb, got %d", code)
	}
	opts, code := parseAcquireArgs([]string{"--label", "dev-stack", "--class", "stack", "--ttl", "3600", "--wait", "10m"})
	if code != 0 || opts.TTL != time.Hour || opts.Wait != 10*time.Minute || opts.Detached {
		t.Fatalf("unexpected acquire opts: %+v code=%d", opts, code)
	}
	detOpts, code := parseAcquireArgs([]string{"--label", "bg-stack", "--class", "stack", "--detached"})
	if code != 0 || !detOpts.Detached {
		t.Fatalf("expected Detached=true with --detached, got %+v code=%d", detOpts, code)
	}
}

func TestParseMemoryMB(t *testing.T) {
	cases := []struct {
		in   string
		want int
	}{
		{"512", 512},
		{"512M", 512},
		{"512MB", 512},
		{"2G", 2048},
		{"2.5GB", 2560},
	}
	for _, tc := range cases {
		got, err := parseMemoryMB(tc.in)
		if err != nil || got != tc.want {
			t.Fatalf("parseMemoryMB(%q) = (%d, %v), want (%d, nil)", tc.in, got, err, tc.want)
		}
	}
}

func TestParseObserveArgsValidatesFlags(t *testing.T) {
	req, code := parseObserveArgs([]string{
		"--label", "shadow: unit",
		"--class", "unit",
		"--source", "cli",
		"--heavy-run-wait", "2400",
		"--heavy-run-weight-gb", "2.5",
		"--",
		"echo", "hello",
	})
	if code != 0 {
		t.Fatalf("parseObserveArgs failed with code %d", code)
	}
	if req.opts.Label != "shadow: unit" || req.opts.Class != "unit" || req.opts.HeavyRunWaitMs != 2400 || req.opts.HeavyRunWeightGB != 2.5 {
		t.Fatalf("unexpected observe opts: %+v", req.opts)
	}

	if _, code := parseObserveArgs([]string{"--class", "unit", "--gb", "2.0", "--", "echo", "hi"}); code != runner.ExitUsage {
		t.Fatalf("expected exit 2 for --class + --gb conflict, got %d", code)
	}
	if _, code := parseObserveArgs([]string{"--shadow-acquire"}); code != runner.ExitUsage {
		t.Fatalf("expected exit 2 when --shadow-acquire omits --label, got %d", code)
	}
	sReq, code := parseObserveArgs([]string{"--shadow-acquire", "--label", "dev-stack", "--class", "stack", "--ttl", "1h"})
	if code != 0 || !sReq.shadowAcquire || sReq.ttl != time.Hour {
		t.Fatalf("unexpected shadow-acquire parse: %+v code=%d", sReq, code)
	}
}

func TestParseSetupArgsValidatesAgents(t *testing.T) {
	autoOpts, _, code := parseSetupArgs([]string{"--json"})
	if code != 0 || len(autoOpts.Agents) != 0 {
		t.Fatalf("expected empty Agents for auto-detect when --agents omitted, got %+v code=%d", autoOpts, code)
	}
	opts, asJSON, code := parseSetupArgs([]string{"--agents", "claude,agy", "--dry-run", "--no-skills", "--json"})
	if code != 0 || !asJSON || !opts.DryRun || !opts.NoSkills || len(opts.Agents) != 2 {
		t.Fatalf("unexpected setup parse: opts=%+v json=%v code=%d", opts, asJSON, code)
	}
	if _, _, code := parseSetupArgs([]string{"--agents", "invalid"}); code != runner.ExitUsage {
		t.Fatalf("expected exit 2 for invalid agent, got %d", code)
	}
}

func TestParseStatusArgsRejectsConflictingOutputModes(t *testing.T) {
	if opts, code := parseStatusArgs([]string{"--short"}); code != 0 || opts.mode != statusOutputShort {
		t.Fatalf("parseStatusArgs(--short) = (%+v, %d)", opts, code)
	}
	if opts, code := parseStatusArgs([]string{"--tmux", "--no-daemon"}); code != 0 || opts.mode != statusOutputTmux || !opts.noDaemon {
		t.Fatalf("parseStatusArgs(--tmux --no-daemon) = (%+v, %d)", opts, code)
	}
	if _, code := parseStatusArgs([]string{"--short", "--tmux"}); code != runner.ExitUsage {
		t.Fatalf("expected exit 2 for --short + --tmux, got %d", code)
	}
	if _, code := parseStatusArgs([]string{"--json", "--short"}); code != runner.ExitUsage {
		t.Fatalf("expected exit 2 for --json + --short, got %d", code)
	}
}

func intPtr(v int) *int { return &v }

func TestFormatShortAndTmuxStatusAcrossStates(t *testing.T) {
	cases := []struct {
		name      string
		status    daemon.StatusResponse
		wantShort string
		wantTmux  string
	}{
		{
			name: "idle normal pressure with CPU",
			status: daemon.StatusResponse{
				BudgetMB: 4403,
				CPUPct:   intPtr(24),
				CPUs:     10,
				Memory:   platform.MemoryMetrics{FreePct: 60, Pressure: platform.PressureNormal, CPUPct: 24, CPUs: 10, CPUSupported: true},
			},
			wantShort: "Berth 60% free · CPU 24%",
			wantTmux:  "#[fg=green]●#[default] Berth 60% free · CPU 24%",
		},
		{
			name: "idle normal pressure without CPU",
			status: daemon.StatusResponse{
				BudgetMB: 4403,
				Memory:   platform.MemoryMetrics{FreePct: 46, Pressure: platform.PressureNormal},
			},
			wantShort: "Berth 46%",
			wantTmux:  "#[fg=green]●#[default] Berth 46%",
		},
		{
			name: "idle warn pressure",
			status: daemon.StatusResponse{
				BudgetMB: 4403,
				Memory:   platform.MemoryMetrics{FreePct: 24, Pressure: platform.PressureWarn},
			},
			wantShort: "Berth 24%",
			wantTmux:  "#[fg=yellow]●#[default] Berth 24%",
		},
		{
			name: "active lease ignores shadow leases and shows free% without CPU",
			status: daemon.StatusResponse{
				BudgetMB: 4403,
				HeldMB:   0,
				Memory:   platform.MemoryMetrics{FreePct: 42, Pressure: platform.PressureNormal},
				Leases: []daemon.LeaseView{
					{Label: "dev-stack", WeightMB: 0, NonBlocking: true},
					{Label: "shadow-stack", WeightMB: 0, Shadow: true, NonBlocking: true},
				},
			},
			wantShort: "Berth 42% free (1 lease)",
			wantTmux:  "#[fg=cyan]●#[default] Berth 42% free · 1 lease",
		},
		{
			name: "active lease with CPU shows free% + CPU + lease count",
			status: daemon.StatusResponse{
				BudgetMB: 4403,
				HeldMB:   0,
				CPUPct:   intPtr(20),
				CPUs:     10,
				Memory:   platform.MemoryMetrics{FreePct: 50, Pressure: platform.PressureNormal, CPUPct: 20, CPUs: 10, CPUSupported: true},
				Leases: []daemon.LeaseView{
					{Label: "dev-stack", WeightMB: 0, NonBlocking: true},
				},
			},
			wantShort: "Berth 50% free · CPU 20% · 1 lease",
			wantTmux:  "#[fg=cyan]●#[default] Berth 50% free · CPU 20% · 1 lease",
		},
		{
			name: "running jobs with CPU",
			status: daemon.StatusResponse{
				BudgetMB: 4403,
				HeldMB:   2150,
				CPUPct:   intPtr(68),
				CPUs:     10,
				Memory:   platform.MemoryMetrics{FreePct: 38, Pressure: platform.PressureNormal, CPUPct: 68, CPUs: 10, CPUSupported: true},
				Running:  []daemon.HolderView{{Label: "go test"}},
			},
			wantShort: "Berth 2.1/4.3G · CPU 68% · 1 run",
			wantTmux:  "#[fg=cyan]●#[default] Berth 2.1/4.3G · CPU 68% · 1 run",
		},
		{
			name: "waiting queue with running job",
			status: daemon.StatusResponse{
				BudgetMB: 4403,
				HeldMB:   3686,
				Memory:   platform.MemoryMetrics{FreePct: 28, Pressure: platform.PressureWarn},
				Running:  []daemon.HolderView{{Label: "go test"}},
				Waiting:  []gate.WaiterSnapshot{{Label: "build"}, {Label: "lint"}},
			},
			wantShort: "Berth 3.6/4.3G (1 run, 2 wait)",
			wantTmux:  "#[fg=yellow,bold]⏳ Berth 3.6/4.3G · +2 wait#[default]",
		},
		{
			name: "critical pressure overrides active jobs",
			status: daemon.StatusResponse{
				BudgetMB: 4403,
				HeldMB:   3686,
				Memory:   platform.MemoryMetrics{FreePct: 9, Pressure: platform.PressureCritical},
				Running:  []daemon.HolderView{{Label: "go test"}},
				Waiting:  []gate.WaiterSnapshot{{Label: "build"}},
			},
			wantShort: "Berth CRIT 9%",
			wantTmux:  "#[fg=red,bold]▲ Berth CRIT 9%#[default]",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := formatShortStatus(&tc.status); got != tc.wantShort {
				t.Errorf("formatShortStatus() = %q, want %q", got, tc.wantShort)
			}
			if got := formatTmuxStatus(&tc.status); got != tc.wantTmux {
				t.Errorf("formatTmuxStatus() = %q, want %q", got, tc.wantTmux)
			}
		})
	}
}

func TestParseTopArgsValidatesFlags(t *testing.T) {
	opts, code := parseTopArgs([]string{"--interval", "1s", "--once", "--no-color", "--no-daemon"})
	if code != 0 || opts.interval != time.Second || !opts.once || !opts.noColor || !opts.noDaemon {
		t.Fatalf("unexpected parseTopArgs result: opts=%+v code=%d", opts, code)
	}
	if _, code := parseTopArgs([]string{"--interval=0s"}); code != runner.ExitUsage {
		t.Fatalf("expected exit 2 for zero interval, got %d", code)
	}
	if _, code := parseTopArgs([]string{"--unknown"}); code != runner.ExitUsage {
		t.Fatalf("expected exit 2 for unknown flag, got %d", code)
	}
}

func captureStdout(t *testing.T, fn func() int) (int, string) {
	t.Helper()
	orig := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	os.Stdout = w
	code := fn()
	_ = w.Close()
	os.Stdout = orig
	var buf bytes.Buffer
	_, _ = io.Copy(&buf, r)
	_ = r.Close()
	return code, buf.String()
}

func TestCLIStatusShortTmuxAndTopOnceInIsolatedHome(t *testing.T) {
	t.Setenv("BERTH_HOME", t.TempDir())
	t.Setenv("BERTH_FAKE_FREE", "48")
	t.Setenv("BERTH_FAKE_PRESSURE", "normal")
	t.Setenv("BERTH_FAKE_CPU", "24")

	code, shortOut := captureStdout(t, func() int {
		return runCLI([]string{"status", "--short", "--no-daemon"})
	})
	if code != runner.ExitOK || strings.TrimSpace(shortOut) != "Berth 48% free · CPU 24%" {
		t.Fatalf("status --short = (code=%d, %q), want (0, %q)", code, shortOut, "Berth 48% free · CPU 24%")
	}

	code, tmuxOut := captureStdout(t, func() int {
		return runCLI([]string{"status", "--tmux", "--no-daemon"})
	})
	if code != runner.ExitOK || strings.TrimSpace(tmuxOut) != "#[fg=green]●#[default] Berth 48% free · CPU 24%" {
		t.Fatalf("status --tmux = (code=%d, %q)", code, tmuxOut)
	}

	code, jsonOut := captureStdout(t, func() int {
		return runCLI([]string{"status", "--json", "--no-daemon"})
	})
	if code != runner.ExitOK || !strings.Contains(jsonOut, `"cpuPct": 24`) || !strings.Contains(jsonOut, `"maxCpuPct": 0`) {
		t.Fatalf("status --json missing cpu fields (code=%d):\n%s", code, jsonOut)
	}

	code, humanOut := captureStdout(t, func() int {
		return runCLI([]string{"status", "--no-daemon"})
	})
	if code != runner.ExitOK || !strings.Contains(humanOut, "(informational only)") || strings.Contains(humanOut, "concurrent background start needs") {
		t.Fatalf("status human output unexpected (code=%d):\n%s", code, humanOut)
	}

	for _, alias := range []string{"top", "ui", "watch"} {
		code, topOut := captureStdout(t, func() int {
			return runCLI([]string{alias, "--once", "--no-color", "--no-daemon"})
		})
		if code != runner.ExitOK {
			t.Fatalf("%s --once exited %d", alias, code)
		}
		if !strings.Contains(topOut, "BERTH ") || !strings.Contains(topOut, "RAM 48% free") || !strings.Contains(topOut, "CPU 24%") || strings.Contains(topOut, "\x1b[") {
			t.Fatalf("unexpected %s --once output:\n%s", alias, topOut)
		}
	}
}

func TestParseQueueArgsValidatesSubcommandsAliasesAndSelectors(t *testing.T) {
	if opts, code := parseQueueArgs([]string{"bump", "42", "--json"}); code != 0 || opts.action != queueActionBump || opts.target != "42" || !opts.asJSON {
		t.Fatalf("parseQueueArgs(bump 42 --json) = (%+v, %d)", opts, code)
	}
	if opts, code := parseQueueArgs([]string{"promote", "--id", "7"}); code != 0 || opts.action != queueActionBump || opts.id != 7 {
		t.Fatalf("parseQueueArgs(promote --id 7) = (%+v, %d)", opts, code)
	}
	if opts, code := parseQueueArgs([]string{"force", "--label=api: unit"}); code != 0 || opts.action != queueActionForce || opts.label != "api: unit" {
		t.Fatalf("parseQueueArgs(force --label=...) = (%+v, %d)", opts, code)
	}
	if opts, code := parseQueueArgs([]string{"run", "api: build", "--no-daemon"}); code != 0 || opts.action != queueActionForce || opts.target != "api: build" || !opts.noDaemon {
		t.Fatalf("parseQueueArgs(run ...) = (%+v, %d)", opts, code)
	}

	invalid := [][]string{
		{},
		{"cancel", "1"},
		{"bump"},
		{"bump", "--id", "0"},
		{"bump", "--id", "abc"},
		{"bump", "--id", "1", "--label", "foo"},
		{"force", "--id", "1", "foo"},
		{"force", "a", "b"},
		{"force", "--unknown", "1"},
	}
	for _, args := range invalid {
		if _, code := parseQueueArgs(args); code != runner.ExitUsage {
			t.Errorf("parseQueueArgs(%v) code=%d, want %d", args, code, runner.ExitUsage)
		}
	}
}

// Scenario S6 (AC-5): --no-daemon / BERTH_NO_DAEMON=1 or absent daemon fails fast with exit 1
// and never auto-starts a daemon.
func TestS6QueueCommandsFailFastWithoutDaemonAndUnderNoDaemon(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BERTH_HOME", home)

	// No running daemon -> exit 1 and socket must NOT be created.
	if code := runCLI([]string{"queue", "bump", "1"}); code != runner.ExitError {
		t.Fatalf("queue bump with no daemon exited %d, want %d", code, runner.ExitError)
	}
	if code := runCLI([]string{"queue", "force", "1"}); code != runner.ExitError {
		t.Fatalf("queue force with no daemon exited %d, want %d", code, runner.ExitError)
	}
	if _, err := os.Stat(daemon.SocketPath(home)); !os.IsNotExist(err) {
		t.Fatalf("expected no daemon socket to be auto-started, stat err=%v", err)
	}

	// Explicit --no-daemon flag -> exit 1.
	if code := runCLI([]string{"queue", "bump", "1", "--no-daemon"}); code != runner.ExitError {
		t.Fatalf("queue bump --no-daemon exited %d, want %d", code, runner.ExitError)
	}

	// BERTH_NO_DAEMON=1 -> exit 1.
	t.Setenv("BERTH_NO_DAEMON", "1")
	if code := runCLI([]string{"queue", "force", "1"}); code != runner.ExitError {
		t.Fatalf("queue force with BERTH_NO_DAEMON=1 exited %d, want %d", code, runner.ExitError)
	}
}

func TestPrintHumanStatusDisplaysIDPromotedAndForcedMarkers(t *testing.T) {
	st := &daemon.StatusResponse{
		Mode:        "daemon",
		Policy:      "learned",
		BudgetMB:    4403,
		HeldMB:      6656,
		RemainingMB: 0,
		MinFreePct:  25,
		Memory:      platform.MemoryMetrics{FreePct: 30, Pressure: platform.PressureWarn},
		Swap:        "none",
		Leases: []daemon.LeaseView{
			{ID: 2, Label: "dev-stack", WeightMB: 0, NonBlocking: true, Detached: true, Forced: true, HeldSec: 12, ExpiresInSec: 3600},
		},
		Running: []daemon.HolderView{
			{ID: 3, Label: "api: int", EstimateMB: 2560, EstimateSource: "class", PID: 1234, ElapsedSec: 5, Forced: true},
			{ID: 4, Label: "compose up", EstimateMB: 1536, CurrentMB: 1024, EstimateSource: "class", PID: 5678, ElapsedSec: 20, NonBlocking: true},
		},
		Waiting: []gate.WaiterSnapshot{
			{ID: 9, Position: 1, Label: "acme-api: integration", Priority: gate.PriorityBackground, Promoted: true, EstimateMB: 2048, Reason: "budget: full"},
			{ID: 7, Position: 2, Label: "acme-web: build", Priority: gate.PriorityBackground, Promoted: false, EstimateMB: 4096, Reason: "queued behind #1"},
		},
	}

	_, out := captureStdout(t, func() int {
		printHumanStatus(st, true)
		return 0
	})
	for _, want := range []string{
		`(a start needs 25% free and non-critical pressure)`,
		`held:    6.5 of 4.3 GB, 0.0 GB left (policy: learned, mode: daemon)`,
		`"dev-stack" (acquire, non-blocking, detached, forced, held 12s, expires in 1h0m)`,
		`class, forced, exec pid 1234`,
		`"compose up" (1.5 GB class, non-blocking, live 1.0 GB, exec pid 5678, running 20s)`,
		`#1 [id:9, promoted] "acme-api: integration"`,
		`#2 [id:7] "acme-web: build"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("human status missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "0.0 GB, acquire") {
		t.Errorf("human status should never display 0.0 GB for acquire lease:\n%s", out)
	}
}

func TestCLIQueueForceAndBumpAlreadyRunningAndTerminalErrors(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BERTH_HOME", home)

	srv, err := daemon.NewServer(daemon.ServerOptions{
		Config: config.Config{
			HomeDir:         home,
			BudgetGB:        4.3,
			MinFreePct:      25,
			SettleSec:       0,
			PollSec:         60,
			Policy:          config.PolicyStatic,
			MinSamples:      3,
			P90SafetyMargin: 1.10,
		},
		IdleTimeout: 30 * time.Second,
		TickEvery:   25 * time.Millisecond,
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

	// Admit a running job (Token=1).
	runClient, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial runClient: %v", err)
	}
	defer runClient.Close()
	grantResp, err := runClient.Send(daemon.ClientMsg{
		Type: "admit", Mode: gate.ModeExec, Label: "web: build", ExplicitGB: 4.0, Priority: gate.PriorityBackground, PID: os.Getpid(),
	})
	if err != nil || grantResp.Type != "grant" {
		t.Fatalf("admit running job: resp=%+v err=%v", grantResp, err)
	}

	// Queue force --json on already-running job -> exit 0, alreadyRunning: true, granted: true, forced: false.
	code, out := captureStdout(t, func() int {
		return runCLI([]string{"queue", "force", "--id", "1", "--json"})
	})
	if code != runner.ExitOK {
		t.Fatalf("queue force --id 1 --json exited %d, want 0 (out=%q)", code, out)
	}
	var payload queueActionJSON
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		t.Fatalf("unmarshal queueActionJSON: %v (raw=%q)", err, out)
	}
	if !payload.OK || !payload.AlreadyRunning || !payload.Granted || payload.Forced || payload.ID != 1 || payload.Label != "web: build" {
		t.Fatalf("unexpected alreadyRunning JSON payload: %+v", payload)
	}
	if !strings.Contains(payload.Message, "already running") || strings.Contains(strings.ToLower(payload.Message), "force-started") {
		t.Fatalf("unexpected alreadyRunning message: %q", payload.Message)
	}

	// Human output for bump on already-running job -> exit 0, prints "already running", not "bumped".
	code, out = captureStdout(t, func() int {
		return runCLI([]string{"queue", "bump", "1"})
	})
	if code != runner.ExitOK || !strings.Contains(out, "already running") || strings.Contains(strings.ToLower(out), "bumped") {
		t.Fatalf("queue bump 1 = (code=%d, out=%q), want exit 0 with 'already running'", code, out)
	}

	// Admit an active ModeAcquire stack lease sharing the "web:" prefix (Token=2).
	leaseClient, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial leaseClient: %v", err)
	}
	defer leaseClient.Close()
	if leaseResp, err := leaseClient.Send(daemon.ClientMsg{
		Type: "admit", Mode: gate.ModeAcquire, Class: config.ClassStack, Label: "web: stack", TTLSec: 600, Detached: true,
	}); err != nil || leaseResp.Type != "grant" {
		t.Fatalf("admit stack lease: resp=%+v err=%v", leaseResp, err)
	}

	// Shared prefix "web" resolves cleanly to running ModeExec job (exit 0, alreadyRunning: true), ignoring ModeAcquire lease.
	code, out = captureStdout(t, func() int {
		return runCLI([]string{"queue", "force", "web", "--json"})
	})
	if code != runner.ExitOK {
		t.Fatalf("queue force web --json exited %d, want 0 (out=%q)", code, out)
	}
	var prefixPayload queueActionJSON
	if err := json.Unmarshal([]byte(out), &prefixPayload); err != nil {
		t.Fatalf("unmarshal prefixPayload: %v (raw=%q)", err, out)
	}
	if !prefixPayload.AlreadyRunning || prefixPayload.ID != 1 || prefixPayload.Label != "web: build" {
		t.Fatalf("unexpected prefix alreadyRunning payload: %+v", prefixPayload)
	}

	// Targeting ModeAcquire lease token (2) or label ("web: stack") directly exits 1.
	if code := runCLI([]string{"queue", "force", "--id", "2"}); code != runner.ExitError {
		t.Fatalf("queue force on acquire lease token exited %d, want %d", code, runner.ExitError)
	}
	if code := runCLI([]string{"queue", "bump", "web: stack"}); code != runner.ExitError {
		t.Fatalf("queue bump on acquire lease label exited %d, want %d", code, runner.ExitError)
	}

	// Complete job -> queue force by ID or shared prefix exits 1 even while ModeAcquire lease "web: stack" remains open.
	if ack, err := runClient.Send(daemon.ClientMsg{
		Type: "done", ID: grantResp.ID, PeakMB: 1200, WaitMs: 0, DurationMs: 500, ExitCode: 0, Outcome: "ok",
	}); err != nil || ack.Type != "ok" {
		t.Fatalf("done: resp=%+v err=%v", ack, err)
	}
	if code := runCLI([]string{"queue", "force", "--id", "1"}); code != runner.ExitError {
		t.Fatalf("queue force on finished job exited %d, want %d", code, runner.ExitError)
	}
	if code := runCLI([]string{"queue", "force", "web"}); code != runner.ExitError {
		t.Fatalf("queue force by shared prefix on finished job exited %d, want %d", code, runner.ExitError)
	}

	// Structured JSON output on terminal ok job still exits 1 and populates alreadyFinished/terminalState/outcome.
	code, out = captureStdout(t, func() int {
		return runCLI([]string{"queue", "force", "--id", "1", "--json"})
	})
	if code != runner.ExitError {
		t.Fatalf("queue force --id 1 --json on finished ok job exited %d, want %d", code, runner.ExitError)
	}
	var finishedOK queueActionJSON
	if err := json.Unmarshal([]byte(out), &finishedOK); err != nil {
		t.Fatalf("unmarshal finishedOK JSON: %v (raw=%q)", err, out)
	}
	if finishedOK.OK || !finishedOK.AlreadyFinished || finishedOK.TerminalState != "completed" || finishedOK.Outcome != "ok" || finishedOK.ID != 1 || finishedOK.Label != "web: build" {
		t.Fatalf("unexpected finishedOK JSON payload: %+v", finishedOK)
	}

	// Complete a failed job (Token=3) -> queue bump --json exits 1 with outcome="failed".
	failClient, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial failClient: %v", err)
	}
	defer failClient.Close()
	failGrant, err := failClient.Send(daemon.ClientMsg{
		Type: "admit", Mode: gate.ModeExec, Label: "web: broken", ExplicitGB: 1.0, Priority: gate.PriorityBackground, PID: os.Getpid(),
	})
	if err != nil || failGrant.Type != "grant" {
		t.Fatalf("admit failClient: resp=%+v err=%v", failGrant, err)
	}
	if ack, err := failClient.Send(daemon.ClientMsg{
		Type: "done", ID: failGrant.ID, PeakMB: 500, WaitMs: 0, DurationMs: 100, ExitCode: 1, Outcome: "failed",
	}); err != nil || ack.Type != "ok" {
		t.Fatalf("done failClient: resp=%+v err=%v", ack, err)
	}
	code, out = captureStdout(t, func() int {
		return runCLI([]string{"queue", "bump", "--id", "3", "--json"})
	})
	if code != runner.ExitError {
		t.Fatalf("queue bump --id 3 --json on failed job exited %d, want %d", code, runner.ExitError)
	}
	var finishedFail queueActionJSON
	if err := json.Unmarshal([]byte(out), &finishedFail); err != nil {
		t.Fatalf("unmarshal finishedFail JSON: %v (raw=%q)", err, out)
	}
	if finishedFail.OK || !finishedFail.AlreadyFinished || finishedFail.TerminalState != "completed" || finishedFail.Outcome != "failed" {
		t.Fatalf("unexpected finishedFail JSON payload: %+v", finishedFail)
	}
}

func TestCLIStatsLimitFlagDaemonAndNoDaemon(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BERTH_HOME", home)

	st, err := store.Open(home, 20, 90)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	now := time.Now().UTC()
	for i := 1; i <= 5; i++ {
		key := fmt.Sprintf("dir:/repo\ncmd-%02d", i)
		for s := 0; s < i; s++ {
			st.RecordSample(key, fmt.Sprintf("cmd-%02d", i), store.Sample{
				Timestamp:  now.Add(-time.Minute),
				PeakMB:     300 + i*50,
				DurationMs: 1000,
				Outcome:    "ok",
			})
		}
	}
	if err := st.SaveSamples(); err != nil {
		t.Fatalf("SaveSamples: %v", err)
	}

	// Invalid --limit rejected with ExitUsage.
	if code := runCLI([]string{"stats", "--limit", "-1", "--no-daemon"}); code != runner.ExitUsage {
		t.Fatalf("stats --limit -1 exited %d, want %d", code, runner.ExitUsage)
	}
	if code := runCLI([]string{"stats", "--limit=abc", "--no-daemon"}); code != runner.ExitUsage {
		t.Fatalf("stats --limit=abc exited %d, want %d", code, runner.ExitUsage)
	}

	// --no-daemon --json --limit 2 truncates learned and reports learnedTotalCount=5.
	code, out := captureStdout(t, func() int {
		return runCLI([]string{"stats", "--json", "--limit", "2", "--no-daemon"})
	})
	if code != runner.ExitOK {
		t.Fatalf("stats --json --limit 2 --no-daemon exited %d", code)
	}
	var resp daemon.StatsResponse
	if err := json.Unmarshal([]byte(out), &resp); err != nil {
		t.Fatalf("unmarshal stats JSON: %v (raw=%q)", err, out)
	}
	if resp.LearnedTotalCount != 5 || len(resp.Learned) != 2 {
		t.Fatalf("no-daemon limit=2: total=%d len=%d, want 5 and 2", resp.LearnedTotalCount, len(resp.Learned))
	}

	// Omitted --limit returns all 5.
	code, out = captureStdout(t, func() int {
		return runCLI([]string{"stats", "--json", "--no-daemon"})
	})
	if code != runner.ExitOK {
		t.Fatalf("stats --json --no-daemon exited %d", code)
	}
	var full daemon.StatsResponse
	if err := json.Unmarshal([]byte(out), &full); err != nil {
		t.Fatalf("unmarshal full stats JSON: %v", err)
	}
	if full.LearnedTotalCount != 5 || len(full.Learned) != 5 {
		t.Fatalf("no-daemon unlimited: total=%d len=%d, want 5 and 5", full.LearnedTotalCount, len(full.Learned))
	}
}
