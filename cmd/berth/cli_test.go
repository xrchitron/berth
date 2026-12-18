package main

import (
	"bytes"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/xrchitron/berth/internal/daemon"
	"github.com/xrchitron/berth/internal/gate"
	"github.com/xrchitron/berth/internal/platform"
	"github.com/xrchitron/berth/internal/runner"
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
			name: "active lease ignores shadow leases",
			status: daemon.StatusResponse{
				BudgetMB: 4403,
				HeldMB:   2048,
				Memory:   platform.MemoryMetrics{FreePct: 42, Pressure: platform.PressureNormal},
				Leases: []daemon.LeaseView{
					{Label: "dev-stack", WeightMB: 2048},
					{Label: "shadow-stack", WeightMB: 1024, Shadow: true},
				},
			},
			wantShort: "Berth 2.0/4.3G (1 lease)",
			wantTmux:  "#[fg=cyan]●#[default] Berth 2.0/4.3G · 1 lease",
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
	if code != runner.ExitOK || !strings.Contains(jsonOut, `"cpuPct": 24`) || !strings.Contains(jsonOut, `"maxCpuPct": 90`) {
		t.Fatalf("status --json missing cpu fields (code=%d):\n%s", code, jsonOut)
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
