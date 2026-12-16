package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/xrchitron/berth/internal/platform"
)

const (
	PolicyLearned = "learned"
	PolicyStatic  = "static"

	DefaultClass = "build"

	DefaultMinFreePct      = 25
	DefaultSettleSec       = 30
	DefaultPollSec         = 60
	DefaultMinSamples      = 3
	DefaultP90SafetyMargin = 1.10
	DefaultSampleKeep      = 20
	DefaultSampleDecayDays = 90
	DefaultDaemonIdleSec   = 600
	DefaultWaitSec         = 1800
	DefaultTTLSec          = 7200
)

var classWeightsMB = map[string]int{
	"small":       512,
	"browser":     1024,
	"stack":       1536,
	"integration": 2048,
	"unit":        2560,
	"build":       4096,
}

// Config holds effective runtime settings merged from defaults, config.json, and environment variables.
type Config struct {
	BudgetGB            float64 `json:"budgetGB"`
	MinFreePct          int     `json:"minFreePct"`
	SettleSec           int     `json:"settleSec"`
	PollSec             int     `json:"pollSec"`
	Policy              string  `json:"policy"`
	MinSamples          int     `json:"minSamples"`
	P90SafetyMargin     float64 `json:"p90SafetyMargin"`
	SampleKeep          int     `json:"sampleKeep"`
	SampleDecayDays     int     `json:"sampleDecayDays"`
	JobCeilingFraction  float64 `json:"jobCeilingFraction"`
	CriticalStopEnabled bool    `json:"criticalStopEnabled"`
	DaemonIdleSec       int     `json:"daemonIdleSec"`

	HomeDir      string `json:"-"`
	NoDaemon     bool   `json:"-"`
	Session      string `json:"-"`
	FakeFree     *int   `json:"-"`
	FakePressure string `json:"-"`
}

type fileConfig struct {
	BudgetGB            *float64 `json:"budgetGB"`
	MinFreePct          *int     `json:"minFreePct"`
	SettleSec           *int     `json:"settleSec"`
	PollSec             *int     `json:"pollSec"`
	Policy              *string  `json:"policy"`
	MinSamples          *int     `json:"minSamples"`
	P90SafetyMargin     *float64 `json:"p90SafetyMargin"`
	SampleKeep          *int     `json:"sampleKeep"`
	SampleDecayDays     *int     `json:"sampleDecayDays"`
	JobCeilingFraction  *float64 `json:"jobCeilingFraction"`
	CriticalStopEnabled *bool    `json:"criticalStopEnabled"`
	DaemonIdleSec       *int     `json:"daemonIdleSec"`
}

// DefaultBudgetGB derives a safe shared budget from host RAM.
// A 16 GB host defaults to 4.3 GB (calibrated against 52% idle free minus 25% reserve);
// other RAM sizes scale at 27%, clamped between 2.0 GB and 50% of total RAM.
func DefaultBudgetGB(totalRAMBytes uint64) float64 {
	if totalRAMBytes == 0 {
		return 4.3
	}
	totalGB := float64(totalRAMBytes) / (1024 * 1024 * 1024)
	if math.Abs(totalGB-16.0) < 0.5 {
		return 4.3
	}
	budget := totalGB * 0.27
	if budget < 2.0 {
		budget = 2.0
	}
	if maxBudget := totalGB * 0.5; budget > maxBudget {
		budget = maxBudget
	}
	return math.Round(budget*10) / 10
}

// BudgetMB returns BudgetGB converted to integer MB (1 GB = 1024 MB).
func (c Config) BudgetMB() int {
	return GBToMB(c.BudgetGB)
}

// GBToMB converts gigabytes to integer megabytes (1 GB = 1024 MB).
func GBToMB(gb float64) int {
	return int(math.Round(gb * 1024.0))
}

// FormatGB formats megabytes as gigabytes with one decimal place.
func FormatGB(mb int) string {
	return fmt.Sprintf("%.1f", float64(mb)/1024.0)
}

// ClassWeightMB returns the static fallback weight in MB for a known job class.
func ClassWeightMB(class string) (int, bool) {
	w, ok := classWeightsMB[class]
	return w, ok
}

// ValidClasses returns the list of valid static class names.
func ValidClasses() []string {
	return []string{"small", "browser", "stack", "integration", "unit", "build"}
}

// Load loads defaults, overlays $BERTH_HOME/config.json if present, and applies environment overrides.
func Load(totalRAMBytes uint64) (Config, error) {
	home, err := platform.DefaultHomeDir()
	if err != nil {
		return Config{}, fmt.Errorf("resolve berth home: %w", err)
	}
	return LoadFromHome(home, totalRAMBytes)
}

// LoadFromHome loads config using an explicit BERTH_HOME path.
func LoadFromHome(home string, totalRAMBytes uint64) (Config, error) {
	cfg := Config{
		BudgetGB:            DefaultBudgetGB(totalRAMBytes),
		MinFreePct:          DefaultMinFreePct,
		SettleSec:           DefaultSettleSec,
		PollSec:             DefaultPollSec,
		Policy:              PolicyLearned,
		MinSamples:          DefaultMinSamples,
		P90SafetyMargin:     DefaultP90SafetyMargin,
		SampleKeep:          DefaultSampleKeep,
		SampleDecayDays:     DefaultSampleDecayDays,
		JobCeilingFraction:  0,
		CriticalStopEnabled: false,
		DaemonIdleSec:       DefaultDaemonIdleSec,
		HomeDir:             home,
	}

	cfgPath := filepath.Join(home, "config.json")
	if data, err := os.ReadFile(cfgPath); err == nil {
		var fc fileConfig
		if err := json.Unmarshal(data, &fc); err != nil {
			return Config{}, fmt.Errorf("parse %s: %w", cfgPath, err)
		}
		applyFileConfig(&cfg, fc)
	} else if !errors.Is(err, os.ErrNotExist) {
		return Config{}, fmt.Errorf("read %s: %w", cfgPath, err)
	}

	if err := applyEnvOverrides(&cfg); err != nil {
		return Config{}, err
	}
	if err := validate(cfg); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func applyFileConfig(cfg *Config, fc fileConfig) {
	if fc.BudgetGB != nil {
		cfg.BudgetGB = *fc.BudgetGB
	}
	if fc.MinFreePct != nil {
		cfg.MinFreePct = *fc.MinFreePct
	}
	if fc.SettleSec != nil {
		cfg.SettleSec = *fc.SettleSec
	}
	if fc.PollSec != nil {
		cfg.PollSec = *fc.PollSec
	}
	if fc.Policy != nil {
		cfg.Policy = *fc.Policy
	}
	if fc.MinSamples != nil {
		cfg.MinSamples = *fc.MinSamples
	}
	if fc.P90SafetyMargin != nil {
		cfg.P90SafetyMargin = *fc.P90SafetyMargin
	}
	if fc.SampleKeep != nil {
		cfg.SampleKeep = *fc.SampleKeep
	}
	if fc.SampleDecayDays != nil {
		cfg.SampleDecayDays = *fc.SampleDecayDays
	}
	if fc.JobCeilingFraction != nil {
		cfg.JobCeilingFraction = *fc.JobCeilingFraction
	}
	if fc.CriticalStopEnabled != nil {
		cfg.CriticalStopEnabled = *fc.CriticalStopEnabled
	}
	if fc.DaemonIdleSec != nil {
		cfg.DaemonIdleSec = *fc.DaemonIdleSec
	}
}

func applyEnvOverrides(cfg *Config) error {
	if v := strings.TrimSpace(os.Getenv("BERTH_BUDGET_GB")); v != "" {
		f, err := strconv.ParseFloat(v, 64)
		if err != nil || f <= 0 {
			return fmt.Errorf("BERTH_BUDGET_GB must be a positive number, got %q", v)
		}
		cfg.BudgetGB = f
	}
	if v := strings.TrimSpace(os.Getenv("BERTH_MIN_FREE")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > 100 {
			return fmt.Errorf("BERTH_MIN_FREE must be an integer 0..100, got %q", v)
		}
		cfg.MinFreePct = n
	}
	if v := strings.TrimSpace(os.Getenv("BERTH_SETTLE")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return fmt.Errorf("BERTH_SETTLE must be a non-negative integer, got %q", v)
		}
		cfg.SettleSec = n
	}
	if v := strings.TrimSpace(os.Getenv("BERTH_POLICY")); v != "" {
		cfg.Policy = v
	}
	if v := strings.TrimSpace(os.Getenv("BERTH_NO_DAEMON")); v == "1" || strings.EqualFold(v, "true") {
		cfg.NoDaemon = true
	}
	if v := os.Getenv("BERTH_SESSION"); v != "" {
		cfg.Session = v
	}
	if v := strings.TrimSpace(os.Getenv("BERTH_FAKE_FREE")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > 100 {
			return fmt.Errorf("BERTH_FAKE_FREE must be an integer 0..100, got %q", v)
		}
		cfg.FakeFree = &n
	}
	if v := strings.TrimSpace(os.Getenv("BERTH_FAKE_PRESSURE")); v != "" {
		cfg.FakePressure = v
	}
	return nil
}

func validate(cfg Config) error {
	if cfg.BudgetGB <= 0 {
		return fmt.Errorf("budgetGB must be positive, got %v", cfg.BudgetGB)
	}
	if cfg.MinFreePct < 0 || cfg.MinFreePct > 100 {
		return fmt.Errorf("minFreePct must be 0..100, got %d", cfg.MinFreePct)
	}
	if cfg.SettleSec < 0 {
		return fmt.Errorf("settleSec must be non-negative, got %d", cfg.SettleSec)
	}
	if cfg.Policy != PolicyLearned && cfg.Policy != PolicyStatic {
		return fmt.Errorf("policy must be %q or %q, got %q", PolicyLearned, PolicyStatic, cfg.Policy)
	}
	if cfg.MinSamples < 1 {
		return fmt.Errorf("minSamples must be >= 1, got %d", cfg.MinSamples)
	}
	if cfg.P90SafetyMargin < 1.0 {
		return fmt.Errorf("p90SafetyMargin must be >= 1.0, got %v", cfg.P90SafetyMargin)
	}
	if cfg.JobCeilingFraction < 0 || cfg.JobCeilingFraction > 1 {
		return fmt.Errorf("jobCeilingFraction must be 0..1, got %v", cfg.JobCeilingFraction)
	}
	return nil
}

// ParseDurationOrSeconds accepts either plain numeric seconds (for heavy-run compatibility)
// or standard Go duration strings like "10m" or "30s".
func ParseDurationOrSeconds(raw string) (time.Duration, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, fmt.Errorf("duration cannot be empty")
	}
	if secs, err := strconv.ParseInt(s, 10, 64); err == nil {
		if secs < 0 {
			return 0, fmt.Errorf("duration cannot be negative: %q", raw)
		}
		return time.Duration(secs) * time.Second, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("invalid duration %q: %w", raw, err)
	}
	if d < 0 {
		return 0, fmt.Errorf("duration cannot be negative: %q", raw)
	}
	return d, nil
}
