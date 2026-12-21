package daemon

import (
	"math"
	"sort"
	"time"

	"github.com/xrchitron/berth/internal/config"
	"github.com/xrchitron/berth/internal/jobkey"
	"github.com/xrchitron/berth/internal/store"
)

// BuildStatsResponse aggregates learned samples, telemetry, and shadow logs into StatsResponse.
func BuildStatsResponse(cfg config.Config, st *store.Store, window time.Duration, now time.Time) StatsResponse {
	return BuildStatsResponseWithLimit(cfg, st, window, 0, now)
}

// BuildStatsResponseWithLimit aggregates learned samples, telemetry, and shadow logs into StatsResponse.
// When limit > 0 and more than limit learned entries exist, Learned is truncated to the top limit entries
// while LearnedTotalCount always reports the full pre-truncation count.
func BuildStatsResponseWithLimit(cfg config.Config, st *store.Store, window time.Duration, limit int, now time.Time) StatsResponse {
	records := st.Records()
	learned := make([]LearnedKeyStat, 0, len(records))

	for k, rec := range records {
		est := st.Estimate(store.EstimateRequest{
			Key:          k,
			Label:        rec.Label,
			Policy:       config.PolicyLearned,
			MinSamples:   cfg.MinSamples,
			SafetyMargin: cfg.P90SafetyMargin,
		}, now)

		var lastPeak int
		var lastSeen time.Time
		if len(rec.Samples) > 0 {
			last := rec.Samples[len(rec.Samples)-1]
			lastPeak = last.PeakMB
			lastSeen = last.Timestamp
		}
		learned = append(learned, LearnedKeyStat{
			Key:            k,
			Display:        jobkey.ShortDisplay(k),
			Label:          rec.Label,
			SampleCount:    est.SampleCount,
			EstimateMB:     est.EstimateMB,
			EstimateSource: est.Source,
			LastPeakMB:     lastPeak,
			AvgDurationMs:  est.AvgDurationMs,
			LastSeen:       lastSeen,
		})
	}
	sort.Slice(learned, func(i, j int) bool {
		if learned[i].SampleCount != learned[j].SampleCount {
			return learned[i].SampleCount > learned[j].SampleCount
		}
		if learned[i].Display != learned[j].Display {
			return learned[i].Display < learned[j].Display
		}
		return learned[i].Key < learned[j].Key
	})

	learnedTotalCount := len(learned)
	if limit > 0 && len(learned) > limit {
		learned = learned[:limit]
	}

	var cutoff time.Time
	if window > 0 {
		cutoff = now.Add(-window)
	}

	telAll, _ := st.ReadTelemetry()
	telSummary := summarizeTelemetry(telAll, cutoff)

	shAll, _ := st.ReadShadow()
	shSummary := summarizeShadow(shAll, cutoff)

	return StatsResponse{
		Policy:            cfg.Policy,
		MinSamples:        cfg.MinSamples,
		P90SafetyMargin:   cfg.P90SafetyMargin,
		LearnedTotalCount: learnedTotalCount,
		Learned:           learned,
		Telemetry:         telSummary,
		Shadow:            shSummary,
	}
}

func summarizeTelemetry(entries []store.TelemetryEntry, cutoff time.Time) TelemetrySummary {
	var filtered []store.TelemetryEntry
	for _, e := range entries {
		if !cutoff.IsZero() && e.Timestamp.Before(cutoff) {
			continue
		}
		filtered = append(filtered, e)
	}
	summary := TelemetrySummary{
		TotalRuns: len(filtered),
		Recent:    []store.TelemetryEntry{},
	}
	if len(filtered) == 0 {
		return summary
	}

	var covered, measuredCount int
	var sumAbsErr int64
	for _, e := range filtered {
		if e.EstimateSource == "learned-p90" {
			summary.LearnedRuns++
		} else {
			summary.StaticRuns++
		}
		summary.TotalWaitMs += e.WaitMs
		if e.PressureAtEnd == "critical" {
			summary.CriticalExcursions++
		}
		if e.PeakMB > 0 && e.EstimateMB > 0 {
			measuredCount++
			if float64(e.PeakMB) <= float64(e.EstimateMB)*1.10 {
				covered++
			}
			diff := int64(e.EstimateMB - e.PeakMB)
			if diff < 0 {
				diff = -diff
			}
			sumAbsErr += diff
		}
	}
	if measuredCount > 0 {
		summary.CoveragePct = math.Round(float64(covered)*1000.0/float64(measuredCount)) / 10.0
		summary.AvgErrorMB = int(sumAbsErr / int64(measuredCount))
	}
	start := len(filtered) - 10
	if start < 0 {
		start = 0
	}
	summary.Recent = append([]store.TelemetryEntry(nil), filtered[start:]...)
	return summary
}

func summarizeShadow(entries []store.ShadowEntry, cutoff time.Time) ShadowSummary {
	var filtered []store.ShadowEntry
	for _, e := range entries {
		if !cutoff.IsZero() && e.Timestamp.Before(cutoff) {
			continue
		}
		filtered = append(filtered, e)
	}
	summary := ShadowSummary{
		TotalRuns: len(filtered),
		Recent:    []store.ShadowEntry{},
	}
	if len(filtered) == 0 {
		return summary
	}
	var covered, measured, peakCount, savedCount int
	var sumSavedWeightMB int64
	var sumWaitDeltaMs int64
	for _, e := range filtered {
		if !e.BerthWouldAdmit {
			summary.WouldWaitCount++
		} else {
			sumWaitDeltaMs += e.HeavyRunWaitMs
		}
		if e.PressureAtEnd == "critical" {
			summary.CriticalExcursions++
		}
		if e.PeakMB > 0 {
			peakCount++
			if e.BerthEstimateMB > 0 {
				measured++
				if float64(e.PeakMB) <= float64(e.BerthEstimateMB)*1.10 {
					covered++
				}
			}
		}
		if e.HeavyRunWeightMB > 0 && e.BerthEstimateMB > 0 {
			savedCount++
			sumSavedWeightMB += int64(e.HeavyRunWeightMB - e.BerthEstimateMB)
		}
	}
	if measured > 0 {
		summary.CoveragePct = math.Round(float64(covered)*1000.0/float64(measured)) / 10.0
	}
	if savedCount > 0 {
		summary.AvgSavedWeightMB = int(sumSavedWeightMB / int64(savedCount))
	}
	summary.AvgWaitDeltaMs = sumWaitDeltaMs / int64(len(filtered))
	summary.FootprintSuccessPct = math.Round(float64(peakCount)*1000.0/float64(len(filtered))) / 10.0

	start := len(filtered) - 10
	if start < 0 {
		start = 0
	}
	summary.Recent = append([]store.ShadowEntry(nil), filtered[start:]...)
	return summary
}
