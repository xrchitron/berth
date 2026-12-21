package daemon

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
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

func TestBuildStatsResponseWithLimitDeterministicKeyTieBreaker(t *testing.T) {
	home := t.TempDir()
	st, err := store.Open(home, 20, 90)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	now := time.Now().UTC()

	// Seed 12 keys across distinct parent paths that share identical repo basename ("service"),
	// command ("go test ./..."), and sampleCount (4), so Display == "service · go test ./..." for all 12.
	for i := 11; i >= 0; i-- {
		key := fmt.Sprintf("git:/org-%02d/service/.git\n.\ngo test ./...", i)
		for s := 0; s < 4; s++ {
			st.RecordSample(key, "go test ./...", store.Sample{
				Timestamp:  now.Add(-time.Minute),
				PeakMB:     800,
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

	for iter := 0; iter < 25; iter++ {
		res := BuildStatsResponseWithLimit(cfg, st, 0, 3, now)
		if res.LearnedTotalCount != 12 || len(res.Learned) != 3 {
			t.Fatalf("iter %d: total=%d len=%d, want 12 and 3", iter, res.LearnedTotalCount, len(res.Learned))
		}
		for idx := 0; idx < 3; idx++ {
			wantKey := fmt.Sprintf("git:/org-%02d/service/.git\n.\ngo test ./...", idx)
			if res.Learned[idx].Key != wantKey {
				t.Fatalf("iter %d idx %d: got key %q, want %q", iter, idx, res.Learned[idx].Key, wantKey)
			}
		}
	}
}

func TestClientStatsWithLimitNormalizesLegacyDrainingDaemonResponse(t *testing.T) {
	legacyEntries := make([]LearnedKeyStat, 5)
	for i := 0; i < 5; i++ {
		legacyEntries[i] = LearnedKeyStat{
			Key:            fmt.Sprintf("git:/repo/.git\n.\ncmd-%d", i),
			Display:        fmt.Sprintf("repo · cmd-%d", i),
			Label:          fmt.Sprintf("cmd-%d", i),
			SampleCount:    10 - i,
			EstimateMB:     1024,
			EstimateSource: "learned-p90",
			LastPeakMB:     900,
		}
	}

	clientConn, serverConn := net.Pipe()
	defer clientConn.Close()
	defer serverConn.Close()

	errCh := make(chan error, 1)
	go func() {
		sc := bufio.NewScanner(serverConn)
		// Serve two requests from a simulated v0.1.4 draining daemon (ignores Limit, omits LearnedTotalCount).
		for reqIdx := 0; reqIdx < 2; reqIdx++ {
			if !sc.Scan() {
				errCh <- fmt.Errorf("request %d: scan failed: %v", reqIdx, sc.Err())
				return
			}
			var req ClientMsg
			if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
				errCh <- err
				return
			}
			if req.Type != "stats" {
				errCh <- fmt.Errorf("unexpected msg type %q", req.Type)
				return
			}
			copied := append([]LearnedKeyStat(nil), legacyEntries...)
			resp := ServerMsg{
				Type: "stats",
				Stats: &StatsResponse{
					Policy:            "learned",
					MinSamples:        3,
					P90SafetyMargin:   1.10,
					LearnedTotalCount: 0, // v0.1.4 daemon omitted learnedTotalCount
					Learned:           copied,
				},
			}
			raw, err := json.Marshal(resp)
			if err != nil {
				errCh <- err
				return
			}
			if _, err := serverConn.Write(append(raw, '\n')); err != nil {
				errCh <- err
				return
			}
		}
		errCh <- nil
	}()

	c := &Client{conn: clientConn, sc: bufio.NewScanner(clientConn)}

	// 1. With limit=2, client backfills LearnedTotalCount=5 and slices Learned to top 2.
	limited, err := c.StatsWithLimit(false, 0, 2)
	if err != nil {
		t.Fatalf("StatsWithLimit(limit=2): %v", err)
	}
	if limited.LearnedTotalCount != 5 {
		t.Fatalf("LearnedTotalCount = %d, want 5", limited.LearnedTotalCount)
	}
	if len(limited.Learned) != 2 {
		t.Fatalf("len(Learned) = %d, want 2", len(limited.Learned))
	}
	if limited.Learned[0].Label != "cmd-0" || limited.Learned[1].Label != "cmd-1" {
		t.Fatalf("unexpected sliced entries: %+v", limited.Learned)
	}

	// 2. With limit=0 (unlimited), client backfills LearnedTotalCount=5 and preserves all 5 entries.
	unlimited, err := c.StatsWithLimit(false, 0, 0)
	if err != nil {
		t.Fatalf("StatsWithLimit(limit=0): %v", err)
	}
	if unlimited.LearnedTotalCount != 5 || len(unlimited.Learned) != 5 {
		t.Fatalf("unlimited: total=%d len=%d, want 5 and 5", unlimited.LearnedTotalCount, len(unlimited.Learned))
	}

	if srvErr := <-errCh; srvErr != nil {
		t.Fatalf("mock daemon error: %v", srvErr)
	}
}
