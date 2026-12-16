package main

import (
	"testing"
	"time"

	"github.com/xrchitron/berth/internal/gate"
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
	if code != 0 || opts.TTL != time.Hour || opts.Wait != 10*time.Minute {
		t.Fatalf("unexpected acquire opts: %+v code=%d", opts, code)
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

func TestParseSetupArgsValidatesAgents(t *testing.T) {
	opts, asJSON, code := parseSetupArgs([]string{"--agents", "claude,agy", "--dry-run", "--no-skills", "--json"})
	if code != 0 || !asJSON || !opts.DryRun || !opts.NoSkills || len(opts.Agents) != 2 {
		t.Fatalf("unexpected setup parse: opts=%+v json=%v code=%d", opts, asJSON, code)
	}
	if _, _, code := parseSetupArgs([]string{"--agents", "invalid"}); code != runner.ExitUsage {
		t.Fatalf("expected exit 2 for invalid agent, got %d", code)
	}
}
