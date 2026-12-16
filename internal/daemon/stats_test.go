package daemon

import (
	"testing"
	"time"

	"github.com/xrchitron/berth/internal/config"
	"github.com/xrchitron/berth/internal/store"
)

func TestBuildStatsResponseAggregatesShadowAndTelemetryMetrics(t *testing.T) {
	home := t.TempDir()
	st, err := store.Open(home, 20, 90)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	now := time.Now().UTC()

	// Seed 3 learned samples for a key so it switches to learned-p90.
	key := "git:/repo/.git\n.\nnpx jest"
	for _, peak := range []int{1000, 1200, 1500} {
		st.RecordSample(key, "npx jest", store.Sample{
			Timestamp:  now.Add(-time.Minute),
			PeakMB:     peak,
			DurationMs: 5000,
			Outcome:    "ok",
		})
	}
	if err := st.SaveSamples(); err != nil {
		t.Fatalf("SaveSamples: %v", err)
	}

	// Seed shadow entries: 2 covered (peak <= estimate * 1.1), 1 under-estimated + critical pressure.
	entries := []store.ShadowEntry{
		{
			Timestamp:           now.Add(-3 * time.Minute),
			Label:               "run-1",
			Key:                 key,
			Class:               "unit",
			HeavyRunWeightMB:    2560,
			HeavyRunWaitMs:      3000,
			BerthEstimateMB:     1700,
			BerthEstimateSource: "learned-p90",
			BerthWouldAdmit:     true,
			PeakMB:              1400,
			DurationMs:          4000,
			Outcome:             "ok",
			PressureAtEnd:       "normal",
		},
		{
			Timestamp:           now.Add(-2 * time.Minute),
			Label:               "run-2",
			Key:                 key,
			Class:               "unit",
			HeavyRunWeightMB:    2560,
			HeavyRunWaitMs:      0,
			BerthEstimateMB:     1700,
			BerthEstimateSource: "learned-p90",
			BerthWouldAdmit:     false,
			BerthWaitReason:     "settle",
			PeakMB:              1800, // <= 1700 * 1.10 = 1870 -> covered
			DurationMs:          4200,
			Outcome:             "ok",
			PressureAtEnd:       "warn",
		},
		{
			Timestamp:           now.Add(-1 * time.Minute),
			Label:               "run-3",
			Key:                 key,
			Class:               "unit",
			HeavyRunWeightMB:    2560,
			HeavyRunWaitMs:      6000,
			BerthEstimateMB:     1700,
			BerthEstimateSource: "learned-p90",
			BerthWouldAdmit:     true,
			PeakMB:              2200, // > 1870 -> not covered
			DurationMs:          5000,
			Outcome:             "ok",
			PressureAtEnd:       "critical",
		},
	}
	for _, e := range entries {
		if err := st.AppendShadow(e); err != nil {
			t.Fatalf("AppendShadow: %v", err)
		}
	}

	cfg := config.Config{
		HomeDir:         home,
		Policy:          config.PolicyLearned,
		MinSamples:      3,
		P90SafetyMargin: 1.10,
	}

	resp := BuildStatsResponse(cfg, st, 0, now)
	if len(resp.Learned) != 1 || resp.Learned[0].EstimateSource != "learned-p90" || resp.Learned[0].EstimateMB != 1700 {
		t.Fatalf("unexpected learned stats: %+v", resp.Learned)
	}
	sh := resp.Shadow
	if sh.TotalRuns != 3 || sh.WouldWaitCount != 1 || sh.CriticalExcursions != 1 {
		t.Fatalf("unexpected shadow counts: %+v", sh)
	}
	// 2 of 3 covered = 66.7%
	if sh.CoveragePct != 66.7 {
		t.Fatalf("CoveragePct = %.1f, want 66.7", sh.CoveragePct)
	}
	// Saved weight = 2560 - 1700 = 860 MB on all 3 runs
	if sh.AvgSavedWeightMB != 860 {
		t.Fatalf("AvgSavedWeightMB = %d, want 860", sh.AvgSavedWeightMB)
	}
	// Wait delta = (3000 + 0 + 6000) / 3 = 3000 ms
	if sh.AvgWaitDeltaMs != 3000 {
		t.Fatalf("AvgWaitDeltaMs = %d, want 3000", sh.AvgWaitDeltaMs)
	}
	if sh.FootprintSuccessPct != 100.0 {
		t.Fatalf("FootprintSuccessPct = %.1f, want 100.0", sh.FootprintSuccessPct)
	}
	if len(sh.Recent) != 3 {
		t.Fatalf("Recent len = %d, want 3", len(sh.Recent))
	}
}
