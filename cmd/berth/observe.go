package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/xrchitron/berth/internal/config"
	"github.com/xrchitron/berth/internal/platform"
	"github.com/xrchitron/berth/internal/runner"
)

type observeCLIRequest struct {
	opts          runner.ObserveOptions
	shadowAcquire bool
	shadowRelease bool
	ttl           time.Duration
}

func cmdObserve(args []string) int {
	req, code := parseObserveArgs(args)
	if code != 0 {
		return code
	}

	cfg, err := loadRuntimeConfig()
	if err != nil {
		// Even config errors stay fail-open for shadow lease notifications; for command execution,
		// run with minimal defaults so observe never breaks the wrapped command.
		if req.shadowAcquire || req.shadowRelease {
			return runner.ExitOK
		}
		ramBytes := platform.TotalRAMBytes()
		cfg = config.Config{
			BudgetGB:           config.DefaultBudgetGB(ramBytes),
			MinFreePct:         config.DefaultMinFreePct(ramBytes),
			SettleSec:          config.DefaultSettleSec,
			Policy:             config.PolicyLearned,
			MinSamples:         config.DefaultMinSamples,
			P90SafetyMargin:    config.DefaultP90SafetyMargin,
			DynamicBudget:      true,
			HeadroomElasticity: config.DefaultHeadroomElasticity(),
		}
	}

	if req.shadowAcquire {
		runner.ObserveShadowAcquire(cfg, req.opts.Label, req.opts.Class, req.opts.ExplicitGB, req.ttl, req.opts.Source)
		return runner.ExitOK
	}
	if req.shadowRelease {
		runner.ObserveShadowRelease(cfg, req.opts.Label)
		return runner.ExitOK
	}

	req.opts.Stdin = os.Stdin
	req.opts.Stdout = os.Stdout
	req.opts.Stderr = os.Stderr
	return runner.Observe(cfg, req.opts)
}

func parseObserveArgs(args []string) (observeCLIRequest, int) {
	req := observeCLIRequest{
		ttl: time.Duration(config.DefaultTTLSec) * time.Second,
	}

	var hasClass, hasGB bool
	var cmdArgs []string

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			cmdArgs = args[i+1:]
			break
		}
		if !strings.HasPrefix(arg, "-") {
			cmdArgs = args[i:]
			break
		}

		name, val, hasEq := strings.Cut(arg, "=")
		nextVal := func() (string, bool) {
			if hasEq {
				return val, true
			}
			if i+1 >= len(args) {
				return "", false
			}
			i++
			return args[i], true
		}

		switch name {
		case "-h", "--help":
			printObserveUsage()
			return req, runner.ExitUsage
		case "--label":
			v, ok := nextVal()
			if !ok {
				return observeUsageErr("--label requires a value")
			}
			req.opts.Label = v
		case "--as":
			v, ok := nextVal()
			if !ok {
				return observeUsageErr("--as requires a value")
			}
			req.opts.AsLabel = v
		case "--class":
			v, ok := nextVal()
			if !ok {
				return observeUsageErr("--class requires a value")
			}
			if _, valid := config.ClassWeightMB(v); !valid {
				return observeUsageErr(fmt.Sprintf("unknown --class %q (valid: %s)", v, strings.Join(config.ValidClasses(), ", ")))
			}
			req.opts.Class = v
			hasClass = true
		case "--gb":
			v, ok := nextVal()
			if !ok {
				return observeUsageErr("--gb requires a value")
			}
			gb, err := strconv.ParseFloat(v, 64)
			if err != nil || gb <= 0 {
				return observeUsageErr(fmt.Sprintf("--gb must be a positive number, got %q", v))
			}
			req.opts.ExplicitGB = gb
			hasGB = true
		case "--source":
			v, ok := nextVal()
			if !ok {
				return observeUsageErr("--source requires a value")
			}
			req.opts.Source = v
		case "--heavy-run-wait":
			v, ok := nextVal()
			if !ok {
				return observeUsageErr("--heavy-run-wait requires a value in milliseconds")
			}
			ms, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
			if err != nil || ms < 0 {
				return observeUsageErr(fmt.Sprintf("--heavy-run-wait must be a non-negative integer (ms), got %q", v))
			}
			req.opts.HeavyRunWaitMs = ms
		case "--heavy-run-weight-gb":
			v, ok := nextVal()
			if !ok {
				return observeUsageErr("--heavy-run-weight-gb requires a value")
			}
			gb, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
			if err != nil || gb <= 0 {
				return observeUsageErr(fmt.Sprintf("--heavy-run-weight-gb must be a positive number, got %q", v))
			}
			req.opts.HeavyRunWeightGB = gb
		case "--ttl":
			v, ok := nextVal()
			if !ok {
				return observeUsageErr("--ttl requires a value")
			}
			d, err := config.ParseDurationOrSeconds(v)
			if err != nil {
				return observeUsageErr(fmt.Sprintf("invalid --ttl: %v", err))
			}
			req.ttl = d
		case "--shadow-acquire":
			req.shadowAcquire = true
		case "--shadow-release":
			req.shadowRelease = true
		default:
			return observeUsageErr(fmt.Sprintf("unknown flag %q", name))
		}
	}

	if hasClass && hasGB {
		return observeUsageErr("--class and --gb cannot be specified together")
	}
	if req.shadowAcquire && req.shadowRelease {
		return observeUsageErr("--shadow-acquire and --shadow-release cannot be specified together")
	}
	if req.shadowAcquire || req.shadowRelease {
		if strings.TrimSpace(req.opts.Label) == "" {
			return observeUsageErr("--label is required with --shadow-acquire / --shadow-release")
		}
		return req, 0
	}
	if len(cmdArgs) == 0 {
		return observeUsageErr("missing command after --")
	}
	req.opts.Argv = cmdArgs
	return req, 0
}

func observeUsageErr(msg string) (observeCLIRequest, int) {
	fmt.Fprintf(os.Stderr, "berth observe: %s\n", msg)
	printObserveUsage()
	return observeCLIRequest{}, runner.ExitUsage
}

func printObserveUsage() {
	fmt.Fprintln(os.Stderr, "Usage: berth observe [--label <text>] [--class <class> | --gb <GB>] [--as <key>] [--source <agent>] [--heavy-run-wait <ms>] [--heavy-run-weight-gb <GB>] -- <command...>")
	fmt.Fprintln(os.Stderr, "       berth observe --shadow-acquire --label <name> [--class <class> | --gb <GB>] [--ttl <dur>] [--source <agent>]")
	fmt.Fprintln(os.Stderr, "       berth observe --shadow-release --label <name>")
}
