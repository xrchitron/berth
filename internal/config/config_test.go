package config_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/xrchitron/berth/internal/config"
)

func TestDefaultBudgetGBForCommonRAMCapacities(t *testing.T) {
	const gib = uint64(1024 * 1024 * 1024)

	cases := []struct {
		name     string
		ramBytes uint64
		wantGB   float64
	}{
		{name: "16 GB machine uses calibrated 4.3 GB default", ramBytes: 16 * gib, wantGB: 4.3},
		{name: "8 GB machine clamps to at least 2.0 GB", ramBytes: 8 * gib, wantGB: 2.2},
		{name: "4 GB machine clamps to 2.0 GB floor", ramBytes: 4 * gib, wantGB: 2.0},
		{name: "32 GB machine scales at 27 percent", ramBytes: 32 * gib, wantGB: 8.6},
		{name: "64 GB machine scales at 27 percent", ramBytes: 64 * gib, wantGB: 17.3},
		{name: "unknown zero RAM falls back to 4.3 GB", ramBytes: 0, wantGB: 4.3},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := config.DefaultBudgetGB(tc.ramBytes)
			if got != tc.wantGB {
				t.Fatalf("DefaultBudgetGB(%d) = %.1f, want %.1f", tc.ramBytes, got, tc.wantGB)
			}
		})
	}
}

func TestLoadUsesDefaultsWhenConfigFileIsAbsent(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BERTH_HOME", home)
	t.Setenv("BERTH_BUDGET_GB", "")
	t.Setenv("BERTH_MIN_FREE", "")
	t.Setenv("BERTH_SETTLE", "")
	t.Setenv("BERTH_POLICY", "")
	t.Setenv("BERTH_NO_DAEMON", "")
	t.Setenv("BERTH_SESSION", "")
	t.Setenv("BERTH_FAKE_FREE", "")
	t.Setenv("BERTH_FAKE_PRESSURE", "")

	cfg, err := config.Load(16 * 1024 * 1024 * 1024)
	if err != nil {
		t.Fatalf("Load() unexpected error: %v", err)
	}
	if cfg.HomeDir != home {
		t.Fatalf("HomeDir = %q, want %q", cfg.HomeDir, home)
	}
	if cfg.BudgetMB() != 4403 {
		t.Fatalf("BudgetMB() = %d, want 4403", cfg.BudgetMB())
	}
	if cfg.MinFreePct != 25 {
		t.Fatalf("MinFreePct = %d, want 25", cfg.MinFreePct)
	}
	if cfg.SettleSec != 30 {
		t.Fatalf("SettleSec = %d, want 30", cfg.SettleSec)
	}
	if cfg.Policy != config.PolicyLearned {
		t.Fatalf("Policy = %q, want %q", cfg.Policy, config.PolicyLearned)
	}
	if cfg.MinSamples != 3 {
		t.Fatalf("MinSamples = %d, want 3", cfg.MinSamples)
	}
	if cfg.P90SafetyMargin != 1.10 {
		t.Fatalf("P90SafetyMargin = %v, want 1.10", cfg.P90SafetyMargin)
	}
}

func TestLoadMergesConfigFileAndEnvOverrides(t *testing.T) {
	home := t.TempDir()
	raw := `{
  "budgetGB": 6.0,
  "minFreePct": 20,
  "settleSec": 15,
  "policy": "static",
  "jobCeilingFraction": 0.65,
  "criticalStopEnabled": true
}`
	if err := os.WriteFile(filepath.Join(home, "config.json"), []byte(raw), 0o600); err != nil {
		t.Fatalf("write config.json: %v", err)
	}

	t.Setenv("BERTH_HOME", home)
	t.Setenv("BERTH_BUDGET_GB", "5.5")
	t.Setenv("BERTH_MIN_FREE", "30")
	t.Setenv("BERTH_SETTLE", "0")
	t.Setenv("BERTH_POLICY", "learned")
	t.Setenv("BERTH_NO_DAEMON", "1")
	t.Setenv("BERTH_SESSION", "claude:1001|fake")
	t.Setenv("BERTH_FAKE_FREE", "42")
	t.Setenv("BERTH_FAKE_PRESSURE", "warn")

	cfg, err := config.Load(16 * 1024 * 1024 * 1024)
	if err != nil {
		t.Fatalf("Load() unexpected error: %v", err)
	}
	if cfg.BudgetGB != 5.5 || cfg.BudgetMB() != 5632 {
		t.Fatalf("Budget = %.1f GB (%d MB), want 5.5 GB (5632 MB)", cfg.BudgetGB, cfg.BudgetMB())
	}
	if cfg.MinFreePct != 30 {
		t.Fatalf("MinFreePct = %d, want 30", cfg.MinFreePct)
	}
	if cfg.SettleSec != 0 {
		t.Fatalf("SettleSec = %d, want 0", cfg.SettleSec)
	}
	if cfg.Policy != config.PolicyLearned {
		t.Fatalf("Policy = %q, want %q", cfg.Policy, config.PolicyLearned)
	}
	if !cfg.NoDaemon {
		t.Fatalf("NoDaemon = false, want true")
	}
	if cfg.Session != "claude:1001|fake" {
		t.Fatalf("Session = %q, want claude:1001|fake", cfg.Session)
	}
	if cfg.FakeFree == nil || *cfg.FakeFree != 42 {
		t.Fatalf("FakeFree = %v, want 42", cfg.FakeFree)
	}
	if cfg.FakePressure != "warn" {
		t.Fatalf("FakePressure = %q, want warn", cfg.FakePressure)
	}
	if cfg.JobCeilingFraction != 0.65 || !cfg.CriticalStopEnabled {
		t.Fatalf("file fields lost: ceiling=%v criticalStop=%v", cfg.JobCeilingFraction, cfg.CriticalStopEnabled)
	}
}

func TestLoadRejectsInvalidPolicyEnv(t *testing.T) {
	t.Setenv("BERTH_HOME", t.TempDir())
	t.Setenv("BERTH_POLICY", "unknown-mode")

	if _, err := config.Load(16 * 1024 * 1024 * 1024); err == nil {
		t.Fatalf("expected error for invalid BERTH_POLICY, got nil")
	}
}

func TestClassWeightsMatchSpec(t *testing.T) {
	expected := map[string]int{
		"small":       512,
		"browser":     1024,
		"stack":       1536,
		"integration": 2048,
		"unit":        2560,
		"build":       4096,
	}
	for class, want := range expected {
		got, ok := config.ClassWeightMB(class)
		if !ok || got != want {
			t.Fatalf("ClassWeightMB(%q) = (%d, %v), want (%d, true)", class, got, ok, want)
		}
	}
	if _, ok := config.ClassWeightMB("huge"); ok {
		t.Fatalf("expected unknown class to return ok=false")
	}
}

func TestParseDurationOrSecondsSupportsNumericAndGoDurations(t *testing.T) {
	cases := []struct {
		input string
		want  time.Duration
	}{
		{"1800", 1800 * time.Second},
		{"0", 0},
		{"30s", 30 * time.Second},
		{"10m", 10 * time.Minute},
		{"2h", 2 * time.Hour},
	}
	for _, tc := range cases {
		got, err := config.ParseDurationOrSeconds(tc.input)
		if err != nil {
			t.Fatalf("ParseDurationOrSeconds(%q) error: %v", tc.input, err)
		}
		if got != tc.want {
			t.Fatalf("ParseDurationOrSeconds(%q) = %v, want %v", tc.input, got, tc.want)
		}
	}

	for _, bad := range []string{"", "-5", "-10s", "abc"} {
		if _, err := config.ParseDurationOrSeconds(bad); err == nil {
			t.Fatalf("ParseDurationOrSeconds(%q) expected error, got nil", bad)
		}
	}
}
