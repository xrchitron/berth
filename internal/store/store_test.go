package store_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/xrchitron/berth/internal/config"
	"github.com/xrchitron/berth/internal/store"
)

// Scenario S11 (AC-2): Given 3 recorded samples (1000, 1200, 1500 MB),
// P90 (1500) * 1.10 = 1650 rounded up to 100 MB -> 1700 MB replaces 2.5 GB static unit weight.
func TestStoreSwitchesToLearnedP90AfterMinSamples(t *testing.T) {
	home := t.TempDir()
	st, err := store.Open(home, 20, 90)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	key := "git:/repo/.git\n.\nnpx jest"

	// Before 3 samples: falls back to --class unit (2560 MB).
	st.RecordSample(key, "npx jest", store.Sample{Timestamp: now.Add(-3 * time.Hour), PeakMB: 1000, DurationMs: 10000, Outcome: "ok"})
	st.RecordSample(key, "npx jest", store.Sample{Timestamp: now.Add(-2 * time.Hour), PeakMB: 1200, DurationMs: 12000, Outcome: "ok"})
	est2 := st.Estimate(store.EstimateRequest{
		Key:          key,
		Label:        "npx jest",
		Class:        "unit",
		Policy:       config.PolicyLearned,
		MinSamples:   3,
		SafetyMargin: 1.10,
	}, now)
	if est2.Source != "class" || est2.EstimateMB != 2560 {
		t.Fatalf("with 2 samples: got (%d MB, %s), want (2560 MB, class)", est2.EstimateMB, est2.Source)
	}

	// 3rd sample flips to learned-p90: 1500 * 1.10 = 1650 -> 1700 MB.
	st.RecordSample(key, "npx jest", store.Sample{Timestamp: now.Add(-1 * time.Hour), PeakMB: 1500, DurationMs: 15000, Outcome: "ok"})
	if err := st.SaveSamples(); err != nil {
		t.Fatalf("SaveSamples: %v", err)
	}

	// Reload from disk to verify atomic persistence.
	st2, err := store.Open(home, 20, 90)
	if err != nil {
		t.Fatalf("re-Open: %v", err)
	}
	est3 := st2.Estimate(store.EstimateRequest{
		Key:          key,
		Label:        "npx jest",
		Class:        "unit",
		Policy:       config.PolicyLearned,
		MinSamples:   3,
		SafetyMargin: 1.10,
	}, now)
	if est3.Source != "learned-p90" || est3.EstimateMB != 1700 {
		t.Fatalf("with 3 samples: got (%d MB, %s), want (1700 MB, learned-p90)", est3.EstimateMB, est3.Source)
	}

	// Explicit --gb always overrides learned-p90.
	estExplicit := st2.Estimate(store.EstimateRequest{
		Key:          key,
		Label:        "npx jest",
		ExplicitGB:   3.0,
		Policy:       config.PolicyLearned,
		MinSamples:   3,
		SafetyMargin: 1.10,
	}, now)
	if estExplicit.Source != "explicit-gb" || estExplicit.EstimateMB != 3072 {
		t.Fatalf("explicit --gb: got (%d MB, %s), want (3072 MB, explicit-gb)", estExplicit.EstimateMB, estExplicit.Source)
	}

	// BERTH_POLICY=static bypasses learned-p90 while reporting learned counterfactual.
	estStatic := st2.Estimate(store.EstimateRequest{
		Key:          key,
		Label:        "npx jest",
		Class:        "unit",
		Policy:       config.PolicyStatic,
		MinSamples:   3,
		SafetyMargin: 1.10,
	}, now)
	if estStatic.Source != "class" || estStatic.EstimateMB != 2560 || estStatic.LearnedMB != 1700 {
		t.Fatalf("static policy: got %+v, want EstimateMB=2560 Source=class LearnedMB=1700", estStatic)
	}
}

func TestStoreIgnoresDecayedAndTimeoutSamplesAndEnforcesFloorAndKeep(t *testing.T) {
	home := t.TempDir()
	st, err := store.Open(home, 20, 90)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	key := "dir:/tmp\nfast-cmd"

	// Old (>90d) and timeout samples must not count toward P90.
	st.RecordSample(key, "fast-cmd", store.Sample{Timestamp: now.Add(-100 * 24 * time.Hour), PeakMB: 3000, Outcome: "ok"})
	st.RecordSample(key, "fast-cmd", store.Sample{Timestamp: now.Add(-1 * time.Hour), PeakMB: 5000, Outcome: "timeout"})
	// 3 tiny valid samples (80 MB) must clamp to 256 MB floor.
	for i := 0; i < 3; i++ {
		st.RecordSample(key, "fast-cmd", store.Sample{Timestamp: now.Add(-time.Duration(i+1) * time.Minute), PeakMB: 80, Outcome: "ok"})
	}
	est := st.Estimate(store.EstimateRequest{
		Key:          key,
		Label:        "fast-cmd",
		Policy:       config.PolicyLearned,
		MinSamples:   3,
		SafetyMargin: 1.10,
	}, now)
	if est.Source != "learned-p90" || est.EstimateMB != 256 {
		t.Fatalf("floor check: got (%d MB, %s), want (256 MB, learned-p90)", est.EstimateMB, est.Source)
	}

	// Keep cap (20) drops oldest samples.
	for i := 0; i < 25; i++ {
		st.RecordSample(key, "fast-cmd", store.Sample{Timestamp: now, PeakMB: 500, Outcome: "ok"})
	}
	recs := st.Records()
	if len(recs[key].Samples) != 20 {
		t.Fatalf("sample count = %d, want 20", len(recs[key].Samples))
	}
}

func TestStoreCrossRepoPriorUsedWhenClassUnspecified(t *testing.T) {
	home := t.TempDir()
	st, err := store.Open(home, 20, 90)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)

	st.RecordSample("git:/repoA/.git\n.\ngo test ./...", "go test ./...", store.Sample{Timestamp: now, PeakMB: 600, Outcome: "ok"})
	st.RecordSample("git:/repoA/.git\n.\ngo test ./...", "go test ./...", store.Sample{Timestamp: now, PeakMB: 800, Outcome: "ok"})
	st.RecordSample("git:/repoA/.git\n.\ngo test ./...", "go test ./...", store.Sample{Timestamp: now, PeakMB: 1000, Outcome: "ok"})

	est := st.Estimate(store.EstimateRequest{
		Key:          "git:/repoB/.git\n.\ngo test ./...",
		Label:        "go test ./...",
		Policy:       config.PolicyLearned,
		MinSamples:   3,
		SafetyMargin: 1.10,
	}, now)
	// Median of 600, 800, 1000 is 800 -> 800 * 1.10 = 880 -> rounded up to 900 MB.
	if est.Source != "prior" || est.EstimateMB != 900 {
		t.Fatalf("prior estimate = (%d MB, %s), want (900 MB, prior)", est.EstimateMB, est.Source)
	}
}

func TestStoreLeasesAndRollingTelemetry(t *testing.T) {
	home := t.TempDir()
	st, err := store.Open(home, 20, 90)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)

	leases := []store.Lease{
		{ID: 1, Label: "stack: live", WeightMB: 1536, SessionID: "claude:10|t0", Since: now, ExpiresAt: now.Add(time.Hour)},
		{ID: 2, Label: "stack: expired", WeightMB: 1536, Since: now.Add(-2 * time.Hour), ExpiresAt: now.Add(-time.Minute)},
	}
	if err := st.SaveLeases(leases); err != nil {
		t.Fatalf("SaveLeases: %v", err)
	}

	loaded, err := st.LoadLiveLeases(now)
	if err != nil {
		t.Fatalf("LoadLiveLeases: %v", err)
	}
	if len(loaded) != 1 || loaded[0].Label != "stack: live" {
		t.Fatalf("loaded leases = %+v, want only stack: live", loaded)
	}

	if err := st.AppendTelemetry(store.TelemetryEntry{Timestamp: now, Label: "test", EstimateMB: 512, PeakMB: 400, Outcome: "ok"}); err != nil {
		t.Fatalf("AppendTelemetry: %v", err)
	}
	entries, err := st.ReadTelemetry()
	if err != nil || len(entries) != 1 || entries[0].PeakMB != 400 {
		t.Fatalf("ReadTelemetry = (%+v, %v)", entries, err)
	}
	if _, err := os.Stat(filepath.Join(home, "telemetry.jsonl")); err != nil {
		t.Fatalf("telemetry.jsonl missing: %v", err)
	}
}

func TestStoreLeasesRoundTripOwnerFieldsAndLegacyJSON(t *testing.T) {
	home := t.TempDir()
	st, err := store.Open(home, 20, 90)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)

	// 1. Legacy v1 leases.json without ownerPid / ownerPidStart / detached loads cleanly.
	legacyJSON := `{
  "version": 1,
  "leases": [
    {
      "id": 7,
      "label": "legacy-stack",
      "weightMB": 1536,
      "sessionId": "claude:42|t0",
      "since": "` + now.Format(time.RFC3339) + `",
      "expiresAt": "` + now.Add(time.Hour).Format(time.RFC3339) + `"
    }
  ]
}
`
	if err := os.WriteFile(filepath.Join(home, "leases.json"), []byte(legacyJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	loadedLegacy, err := st.LoadLiveLeases(now)
	if err != nil {
		t.Fatalf("LoadLiveLeases(legacy): %v", err)
	}
	if len(loadedLegacy) != 1 || loadedLegacy[0].Label != "legacy-stack" || loadedLegacy[0].OwnerPID != 0 || loadedLegacy[0].Detached {
		t.Fatalf("unexpected legacy lease load: %+v", loadedLegacy)
	}

	// 2. New leases with OwnerPID / OwnerPIDStart and Detached round-trip accurately.
	leases := []store.Lease{
		{ID: 1, Label: "bound", WeightMB: 1536, SessionID: "agy:100|t1", OwnerPID: 100, OwnerPIDStart: "t1", Since: now, ExpiresAt: now.Add(time.Hour)},
		{ID: 2, Label: "detached", WeightMB: 1536, SessionID: "agy:100|t1", Detached: true, Since: now, ExpiresAt: now.Add(time.Hour)},
	}
	if err := st.SaveLeases(leases); err != nil {
		t.Fatalf("SaveLeases: %v", err)
	}
	loaded, err := st.LoadLiveLeases(now)
	if err != nil || len(loaded) != 2 {
		t.Fatalf("LoadLiveLeases = (%+v, %v)", loaded, err)
	}
	if loaded[0].OwnerPID != 100 || loaded[0].OwnerPIDStart != "t1" || loaded[0].Detached {
		t.Fatalf("bound lease mismatch: %+v", loaded[0])
	}
	if loaded[1].OwnerPID != 0 || loaded[1].OwnerPIDStart != "" || !loaded[1].Detached {
		t.Fatalf("detached lease mismatch: %+v", loaded[1])
	}
}
