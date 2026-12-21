package daemon

import (
	"fmt"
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
	if resp.LearnedTotalCount != 1 {
		t.Fatalf("LearnedTotalCount = %d, want 1", resp.LearnedTotalCount)
	}
}

func TestBuildStatsResponseWithLimitTruncatesLearnedAndPreservesTotalCount(t *testing.T) {
	home := t.TempDir()
	st, err := store.Open(home, 20, 90)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	now := time.Now().UTC()

	// Seed 5 keys with distinct sample counts (1..5) so sort order is deterministic.
	for i := 1; i <= 5; i++ {
		key := fmt.Sprintf("git:/repo/.git\n.\ncmd-%02d", i)
		for s := 0; s < i; s++ {
			st.RecordSample(key, fmt.Sprintf("cmd-%02d", i), store.Sample{
				Timestamp:  now.Add(-time.Minute),
				PeakMB:     500 + i*100,
				DurationMs: 1000,
				Outcome:    "ok",
			})
		}
	}
	cfg := config.Config{
		HomeDir:         home,
		Policy:          config.PolicyLearned,
		MinSamples:      3,
		P90SafetyMargin: 1.10,
	}

	// Unlimited (limit=0) returns all 5 and sets LearnedTotalCount=5.
	all := BuildStatsResponseWithLimit(cfg, st, 0, 0, now)
	if all.LearnedTotalCount != 5 || len(all.Learned) != 5 {
		t.Fatalf("unlimited: total=%d len=%d, want 5 and 5", all.LearnedTotalCount, len(all.Learned))
	}
	if all.Learned[0].SampleCount != 5 || all.Learned[4].SampleCount != 1 {
		t.Fatalf("unexpected sort order: first=%d last=%d", all.Learned[0].SampleCount, all.Learned[4].SampleCount)
	}

	// Truncated (limit=2) returns top 2 preserving sort order and sets LearnedTotalCount=5.
	top2 := BuildStatsResponseWithLimit(cfg, st, 0, 2, now)
	if top2.LearnedTotalCount != 5 || len(top2.Learned) != 2 {
		t.Fatalf("limit=2: total=%d len=%d, want 5 and 2", top2.LearnedTotalCount, len(top2.Learned))
	}
	if top2.Learned[0].Label != "cmd-05" || top2.Learned[1].Label != "cmd-04" {
		t.Fatalf("limit=2 wrong entries: %+v", top2.Learned)
	}

	// Limit larger than total or negative returns all 5.
	over := BuildStatsResponseWithLimit(cfg, st, 0, 20, now)
	if over.LearnedTotalCount != 5 || len(over.Learned) != 5 {
		t.Fatalf("limit=20: total=%d len=%d, want 5 and 5", over.LearnedTotalCount, len(over.Learned))
	}
	neg := BuildStatsResponseWithLimit(cfg, st, 0, -5, now)
	if neg.LearnedTotalCount != 5 || len(neg.Learned) != 5 {
		t.Fatalf("limit=-5: total=%d len=%d, want 5 and 5", neg.LearnedTotalCount, len(neg.Learned))
	}
}
