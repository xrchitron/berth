package config_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/xrchitron/berth/internal/config"
)

func TestRAMScaledDefaultsAcrossHostCapacities(t *testing.T) {
	const gib = uint64(1024 * 1024 * 1024)

	cases := []struct {
		name           string
		ramBytes       uint64
		wantBudgetGB   float64
		wantBudgetMB   int
		wantMinFreePct int
	}{
		{name: "unknown zero RAM falls back to 16 GB equivalent", ramBytes: 0, wantBudgetGB: 8.0, wantBudgetMB: 8192, wantMinFreePct: 10},
		{name: "4 GB host caps budget at 65% (2.6 GB) and clamps minFreePct to 15%", ramBytes: 4 * gib, wantBudgetGB: 2.6, wantBudgetMB: 2662, wantMinFreePct: 15},
		{name: "8 GB host derives 4.0 GB fallback budget and 13% minFreePct", ramBytes: 8 * gib, wantBudgetGB: 4.0, wantBudgetMB: 4096, wantMinFreePct: 13},
		{name: "16 GB host derives 8.0 GB fallback budget and 10% minFreePct", ramBytes: 16 * gib, wantBudgetGB: 8.0, wantBudgetMB: 8192, wantMinFreePct: 10},
		{name: "24 GB host derives 12.0 GB fallback budget and 10% minFreePct", ramBytes: 24 * gib, wantBudgetGB: 12.0, wantBudgetMB: 12288, wantMinFreePct: 10},
		{name: "32 GB host derives 16.0 GB fallback budget and 10% minFreePct", ramBytes: 32 * gib, wantBudgetGB: 16.0, wantBudgetMB: 16384, wantMinFreePct: 10},
		{name: "64 GB host derives 32.0 GB fallback budget and 10% minFreePct", ramBytes: 64 * gib, wantBudgetGB: 32.0, wantBudgetMB: 32768, wantMinFreePct: 10},
		{name: "128 GB host derives 64.0 GB fallback budget and 10% minFreePct", ramBytes: 128 * gib, wantBudgetGB: 64.0, wantBudgetMB: 65536, wantMinFreePct: 10},
		{name: "256 GB host derives 128.0 GB fallback budget and 10% minFreePct", ramBytes: 256 * gib, wantBudgetGB: 128.0, wantBudgetMB: 131072, wantMinFreePct: 10},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("BERTH_HOME", home)
			t.Setenv("BERTH_BUDGET_GB", "")
			t.Setenv("BERTH_MIN_FREE", "")

			if got := config.DefaultBudgetGB(tc.ramBytes); got != tc.wantBudgetGB {
				t.Fatalf("DefaultBudgetGB(%d) = %.1f, want %.1f", tc.ramBytes, got, tc.wantBudgetGB)
			}
			if got := config.DefaultMinFreePct(tc.ramBytes); got != tc.wantMinFreePct {
				t.Fatalf("DefaultMinFreePct(%d) = %d, want %d", tc.ramBytes, got, tc.wantMinFreePct)
			}

			cfg, err := config.Load(tc.ramBytes)
			if err != nil {
				t.Fatalf("Load(%d) unexpected error: %v", tc.ramBytes, err)
			}
			if cfg.BudgetGB != tc.wantBudgetGB || cfg.BudgetMB() != tc.wantBudgetMB {
				t.Fatalf("Load(%d) budget = %.1f GB (%d MB), want %.1f GB (%d MB)",
					tc.ramBytes, cfg.BudgetGB, cfg.BudgetMB(), tc.wantBudgetGB, tc.wantBudgetMB)
			}
			if cfg.MinFreePct != tc.wantMinFreePct {
				t.Fatalf("Load(%d) MinFreePct = %d, want %d", tc.ramBytes, cfg.MinFreePct, tc.wantMinFreePct)
			}
			if !cfg.DynamicBudget || cfg.BudgetExplicit {
				t.Fatalf("Load(%d) DynamicBudget=%v BudgetExplicit=%v, want (true, false)", tc.ramBytes, cfg.DynamicBudget, cfg.BudgetExplicit)
			}
			if cfg.HeadroomElasticity != config.DefaultHeadroomElasticity() {
				t.Fatalf("Load(%d) HeadroomElasticity=%v, want %v", tc.ramBytes, cfg.HeadroomElasticity, config.DefaultHeadroomElasticity())
			}
		})
	}

	if got := config.DefaultHeadroomElasticityForOS("darwin"); got != 1.35 {
		t.Fatalf("DefaultHeadroomElasticityForOS(darwin) = %v, want 1.35", got)
	}
	if got := config.DefaultHeadroomElasticityForOS("linux"); got != 1.0 {
		t.Fatalf("DefaultHeadroomElasticityForOS(linux) = %v, want 1.0", got)
	}
}

func TestExplicitZeroMinFreeOverrideIsNotOverwrittenByRAMScaling(t *testing.T) {
	const gib = uint64(1024 * 1024 * 1024)

	t.Run("BERTH_MIN_FREE=0 preserves explicit zero on 64 GB host", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("BERTH_HOME", home)
		t.Setenv("BERTH_BUDGET_GB", "")
		t.Setenv("BERTH_MIN_FREE", "0")

		cfg, err := config.Load(64 * gib)
		if err != nil {
			t.Fatalf("Load() unexpected error: %v", err)
		}
		resolved := cfg.WithResolvedDefaults(64 * gib)
		if resolved.MinFreePct != 0 {
			t.Fatalf("MinFreePct = %d, want explicit 0", resolved.MinFreePct)
		}
		if resolved.BudgetGB != 32.0 {
			t.Fatalf("BudgetGB = %.1f, want 32.0", resolved.BudgetGB)
		}
		if !resolved.DynamicBudget || resolved.BudgetExplicit {
			t.Fatalf("DynamicBudget=%v BudgetExplicit=%v, want (true, false)", resolved.DynamicBudget, resolved.BudgetExplicit)
		}
	})

	t.Run("config.json minFreePct=0 preserves explicit zero on 64 GB host", func(t *testing.T) {
		home := t.TempDir()
		if err := os.WriteFile(filepath.Join(home, "config.json"), []byte(`{"minFreePct": 0}`), 0o600); err != nil {
			t.Fatalf("write config.json: %v", err)
		}
		t.Setenv("BERTH_HOME", home)
		t.Setenv("BERTH_BUDGET_GB", "")
		t.Setenv("BERTH_MIN_FREE", "")

		cfg, err := config.Load(64 * gib)
		if err != nil {
			t.Fatalf("Load() unexpected error: %v", err)
		}
		resolved := cfg.WithResolvedDefaults(64 * gib)
		if resolved.MinFreePct != 0 {
			t.Fatalf("MinFreePct = %d, want explicit 0", resolved.MinFreePct)
		}
	})

	t.Run("zero-value Config struct resolves defaults from host RAM", func(t *testing.T) {
		var unset config.Config
		resolved64 := unset.WithResolvedDefaults(64 * gib)
		if resolved64.BudgetGB != 32.0 || resolved64.MinFreePct != 10 || !resolved64.DynamicBudget {
			t.Fatalf("WithResolvedDefaults(64 GiB) = (%.1f GB, %d%%, dynamic=%v), want (32.0 GB, 10%%, true)",
				resolved64.BudgetGB, resolved64.MinFreePct, resolved64.DynamicBudget)
		}

		resolvedZero := unset.WithResolvedDefaults(0)
		if resolvedZero.BudgetGB != 8.0 || resolvedZero.MinFreePct != 10 || !resolvedZero.DynamicBudget {
			t.Fatalf("WithResolvedDefaults(0) = (%.1f GB, %d%%, dynamic=%v), want (8.0 GB, 10%%, true)",
				resolvedZero.BudgetGB, resolvedZero.MinFreePct, resolvedZero.DynamicBudget)
		}
	})

	t.Run("explicit budgetGB in file or env disables dynamic budget", func(t *testing.T) {
		home := t.TempDir()
		if err := os.WriteFile(filepath.Join(home, "config.json"), []byte(`{"budgetGB": 6.5}`), 0o600); err != nil {
			t.Fatalf("write config.json: %v", err)
		}
		t.Setenv("BERTH_HOME", home)
		t.Setenv("BERTH_BUDGET_GB", "")
		t.Setenv("BERTH_MIN_FREE", "")

		cfgFile, err := config.Load(16 * gib)
		if err != nil {
			t.Fatalf("Load(file) unexpected error: %v", err)
		}
		if cfgFile.DynamicBudget || !cfgFile.BudgetExplicit || cfgFile.BudgetGB != 6.5 {
			t.Fatalf("file budgetGB: dynamic=%v explicit=%v budgetGB=%.1f, want (false, true, 6.5)",
				cfgFile.DynamicBudget, cfgFile.BudgetExplicit, cfgFile.BudgetGB)
		}

		homeEnv := t.TempDir()
		t.Setenv("BERTH_HOME", homeEnv)
		t.Setenv("BERTH_BUDGET_GB", "5.0")
		cfgEnv, err := config.Load(16 * gib)
		if err != nil {
			t.Fatalf("Load(env) unexpected error: %v", err)
		}
		if cfgEnv.DynamicBudget || !cfgEnv.BudgetExplicit || cfgEnv.BudgetGB != 5.0 {
			t.Fatalf("env BERTH_BUDGET_GB: dynamic=%v explicit=%v budgetGB=%.1f, want (false, true, 5.0)",
				cfgEnv.DynamicBudget, cfgEnv.BudgetExplicit, cfgEnv.BudgetGB)
		}
	})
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
	t.Setenv("BERTH_FAKE_CPU", "")
	t.Setenv("BERTH_MAX_CPU", "")
	t.Setenv("BERTH_NICE", "")

	cfg, err := config.Load(16 * 1024 * 1024 * 1024)
	if err != nil {
		t.Fatalf("Load() unexpected error: %v", err)
	}
	if cfg.HomeDir != home {
		t.Fatalf("HomeDir = %q, want %q", cfg.HomeDir, home)
	}
	if cfg.BudgetMB() != 8192 {
		t.Fatalf("BudgetMB() = %d, want 8192", cfg.BudgetMB())
	}
	if !cfg.DynamicBudget || cfg.BudgetExplicit {
		t.Fatalf("DynamicBudget=%v BudgetExplicit=%v, want (true, false)", cfg.DynamicBudget, cfg.BudgetExplicit)
	}
	if cfg.MinFreePct != 10 {
		t.Fatalf("MinFreePct = %d, want 10", cfg.MinFreePct)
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
	if cfg.NiceDelta != 0 {
		t.Fatalf("NiceDelta = %d, want 0 (P-core safe default)", cfg.NiceDelta)
	}
	if cfg.MaxCPUPct != 90 {
		t.Fatalf("MaxCPUPct = %d, want 90", cfg.MaxCPUPct)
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
	t.Setenv("BERTH_NICE", "")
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

func TestNiceDeltaDefaultsToZeroAndSupportsFileAndEnvOptIn(t *testing.T) {
	const gib = uint64(1024 * 1024 * 1024)

	t.Run("config.json niceDelta opt-in", func(t *testing.T) {
		home := t.TempDir()
		if err := os.WriteFile(filepath.Join(home, "config.json"), []byte(`{"niceDelta": 5}`), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("BERTH_HOME", home)
		t.Setenv("BERTH_NICE", "")

		cfg, err := config.Load(16 * gib)
		if err != nil {
			t.Fatalf("Load() error: %v", err)
		}
		if cfg.NiceDelta != 5 {
			t.Fatalf("NiceDelta = %d, want 5", cfg.NiceDelta)
		}
	})

	t.Run("BERTH_NICE env overrides config.json", func(t *testing.T) {
		home := t.TempDir()
		if err := os.WriteFile(filepath.Join(home, "config.json"), []byte(`{"niceDelta": 5}`), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("BERTH_HOME", home)
		t.Setenv("BERTH_NICE", "10")

		cfg, err := config.Load(16 * gib)
		if err != nil {
			t.Fatalf("Load() error: %v", err)
		}
		if cfg.NiceDelta != 10 {
			t.Fatalf("NiceDelta = %d, want 10", cfg.NiceDelta)
		}
	})

	for _, bad := range []string{"-1", "21", "abc"} {
		t.Run("rejects invalid BERTH_NICE="+bad, func(t *testing.T) {
			t.Setenv("BERTH_HOME", t.TempDir())
			t.Setenv("BERTH_NICE", bad)
			if _, err := config.Load(16 * gib); err == nil {
				t.Fatalf("expected error for BERTH_NICE=%q", bad)
			}
		})
	}
}

func TestMaxCPUPctDefaultsFileEnvAndValidation(t *testing.T) {
	const gib = uint64(1024 * 1024 * 1024)

	t.Run("config.json maxCpuPct=0 disables CPU gate", func(t *testing.T) {
		home := t.TempDir()
		if err := os.WriteFile(filepath.Join(home, "config.json"), []byte(`{"maxCpuPct": 0}`), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("BERTH_HOME", home)
		t.Setenv("BERTH_MAX_CPU", "")

		cfg, err := config.Load(16 * gib)
		if err != nil {
			t.Fatalf("Load() error: %v", err)
		}
		if cfg.MaxCPUPct != 0 {
			t.Fatalf("MaxCPUPct = %d, want 0", cfg.MaxCPUPct)
		}
	})

	t.Run("BERTH_MAX_CPU overrides config.json", func(t *testing.T) {
		home := t.TempDir()
		if err := os.WriteFile(filepath.Join(home, "config.json"), []byte(`{"maxCpuPct": 85}`), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("BERTH_HOME", home)
		t.Setenv("BERTH_MAX_CPU", "75")

		cfg, err := config.Load(16 * gib)
		if err != nil {
			t.Fatalf("Load() error: %v", err)
		}
		if cfg.MaxCPUPct != 75 {
			t.Fatalf("MaxCPUPct = %d, want 75", cfg.MaxCPUPct)
		}
	})

	for _, bad := range []string{"-1", "5", "9", "101", "abc"} {
		t.Run("rejects invalid BERTH_MAX_CPU="+bad, func(t *testing.T) {
			t.Setenv("BERTH_HOME", t.TempDir())
			t.Setenv("BERTH_MAX_CPU", bad)
			if _, err := config.Load(16 * gib); err == nil {
				t.Fatalf("expected error for BERTH_MAX_CPU=%q", bad)
			}
		})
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
