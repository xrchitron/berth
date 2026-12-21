package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/xrchitron/berth/internal/config"
	"github.com/xrchitron/berth/internal/daemon"
	"github.com/xrchitron/berth/internal/runner"
	"github.com/xrchitron/berth/internal/store"
)

func cmdStats(args []string) int {
	var asJSON, reset, noDaemon bool
	var window time.Duration
	var limit int

	for i := 0; i < len(args); i++ {
		arg := args[i]
		name, val, hasEq := strings.Cut(arg, "=")
		switch name {
		case "-h", "--help":
			fmt.Fprintln(os.Stderr, "Usage: berth stats [--json] [--reset] [--window <dur>] [--limit <N>] [--no-daemon]")
			return runner.ExitUsage
		case "--json":
			asJSON = true
		case "--reset":
			reset = true
		case "--no-daemon":
			noDaemon = true
		case "--limit":
			raw := val
			if !hasEq {
				if i+1 >= len(args) {
					fmt.Fprintln(os.Stderr, "berth stats: --limit requires a value")
					return runner.ExitUsage
				}
				i++
				raw = args[i]
			}
			n, err := strconv.Atoi(strings.TrimSpace(raw))
			if err != nil || n < 0 {
				fmt.Fprintf(os.Stderr, "berth stats: invalid --limit %q (must be a non-negative integer)\n", raw)
				return runner.ExitUsage
			}
			limit = n
		case "--window":
			raw := val
			if !hasEq {
				if i+1 >= len(args) {
					fmt.Fprintln(os.Stderr, "berth stats: --window requires a value")
					return runner.ExitUsage
				}
				i++
				raw = args[i]
			}
			d, err := config.ParseDurationOrSeconds(raw)
			if err != nil {
				fmt.Fprintf(os.Stderr, "berth stats: invalid --window: %v\n", err)
				return runner.ExitUsage
			}
			window = d
		default:
			fmt.Fprintf(os.Stderr, "berth stats: unexpected argument %q\n", arg)
			return runner.ExitUsage
		}
	}

	cfg, err := loadRuntimeConfig()
	if err != nil {
		fmt.Fprintf(os.Stderr, "berth: %v\n", err)
		return runner.ExitUsage
	}

	var stats *daemon.StatsResponse
	if noDaemon || cfg.NoDaemon {
		st, err := store.Open(cfg.HomeDir, cfg.SampleKeep, cfg.SampleDecayDays)
		if err != nil {
			fmt.Fprintf(os.Stderr, "berth stats: %v\n", err)
			return runner.ExitError
		}
		if reset {
			if err := st.ResetSamples(); err != nil {
				fmt.Fprintf(os.Stderr, "berth stats: reset: %v\n", err)
				return runner.ExitError
			}
		}
		res := daemon.BuildStatsResponseWithLimit(cfg, st, window, limit, time.Now().UTC())
		stats = &res
	} else {
		client, err := daemon.DialOrStart(cfg.HomeDir)
		if err != nil {
			fmt.Fprintf(os.Stderr, "berth stats: %v\n", err)
			return runner.ExitError
		}
		defer client.Close()
		stats, err = client.StatsWithLimit(reset, window, limit)
		if err != nil {
			fmt.Fprintf(os.Stderr, "berth stats: %v\n", err)
			return runner.ExitError
		}
	}

	if asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(stats)
		return runner.ExitOK
	}

	printHumanStats(stats, reset)
	return runner.ExitOK
}

func printHumanStats(stats *daemon.StatsResponse, reset bool) {
	if reset {
		fmt.Println("berth: learned samples reset.")
	}
	fmt.Printf("policy: %s (minSamples=%d, p90Margin=%.2f)\n", stats.Policy, stats.MinSamples, stats.P90SafetyMargin)

	if len(stats.Learned) == 0 {
		fmt.Println("learned weights: none")
	} else {
		if stats.LearnedTotalCount > len(stats.Learned) {
			fmt.Printf("learned weights (showing top %d of %d):\n", len(stats.Learned), stats.LearnedTotalCount)
		} else {
			fmt.Println("learned weights:")
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "  COMMAND\tSAMPLES\tESTIMATE\tLAST PEAK\tSOURCE")
		for _, item := range stats.Learned {
			fmt.Fprintf(tw, "  %s\t%d\t%s GB\t%s GB\t%s\n",
				item.Display, item.SampleCount,
				config.FormatGB(item.EstimateMB),
				config.FormatGB(item.LastPeakMB),
				item.EstimateSource)
		}
		_ = tw.Flush()
	}

	if stats.Telemetry.TotalRuns > 0 {
		fmt.Printf("telemetry: %d runs (%d learned, %d static), coverage %.1f%%, avg abs error %d MB, total wait %ds, critical excursions %d\n",
			stats.Telemetry.TotalRuns, stats.Telemetry.LearnedRuns, stats.Telemetry.StaticRuns,
			stats.Telemetry.CoveragePct, stats.Telemetry.AvgErrorMB,
			stats.Telemetry.TotalWaitMs/1000, stats.Telemetry.CriticalExcursions)
	}
	if stats.Shadow.TotalRuns > 0 {
		fmt.Printf("shadow:    %d runs, coverage %.1f%%, footprint %.1f%%, avg saved weight %d MB, avg wait delta %dms, would-wait %d, critical excursions %d\n",
			stats.Shadow.TotalRuns, stats.Shadow.CoveragePct, stats.Shadow.FootprintSuccessPct,
			stats.Shadow.AvgSavedWeightMB, stats.Shadow.AvgWaitDeltaMs,
			stats.Shadow.WouldWaitCount, stats.Shadow.CriticalExcursions)
	}
}
