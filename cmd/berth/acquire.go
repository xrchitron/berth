package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/xrchitron/berth/internal/config"
	"github.com/xrchitron/berth/internal/runner"
)

func cmdAcquire(args []string) int {
	opts, code := parseAcquireArgs(args)
	if code != 0 {
		return code
	}
	cfg, err := loadRuntimeConfig()
	if err != nil {
		fmt.Fprintf(os.Stderr, "berth: %v\n", err)
		return runner.ExitUsage
	}
	opts.Stdout = os.Stdout
	opts.Stderr = os.Stderr
	return runner.Acquire(cfg, opts)
}

func parseAcquireArgs(args []string) (runner.AcquireOptions, int) {
	opts := runner.AcquireOptions{
		TTL:  time.Duration(config.DefaultTTLSec) * time.Second,
		Wait: time.Duration(config.DefaultWaitSec) * time.Second,
	}
	var hasClass, hasGB bool

	for i := 0; i < len(args); i++ {
		arg := args[i]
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
			printAcquireUsage()
			return opts, runner.ExitUsage
		case "--label":
			v, ok := nextVal()
			if !ok {
				return acquireUsageErr("--label requires a value")
			}
			opts.Label = v
		case "--class":
			v, ok := nextVal()
			if !ok {
				return acquireUsageErr("--class requires a value")
			}
			if _, valid := config.ClassWeightMB(v); !valid {
				return acquireUsageErr(fmt.Sprintf("unknown --class %q", v))
			}
			opts.Class = v
			hasClass = true
		case "--gb":
			v, ok := nextVal()
			if !ok {
				return acquireUsageErr("--gb requires a value")
			}
			gb, err := strconv.ParseFloat(v, 64)
			if err != nil || gb <= 0 {
				return acquireUsageErr(fmt.Sprintf("--gb must be positive, got %q", v))
			}
			opts.ExplicitGB = gb
			hasGB = true
		case "--ttl":
			v, ok := nextVal()
			if !ok {
				return acquireUsageErr("--ttl requires a value")
			}
			d, err := config.ParseDurationOrSeconds(v)
			if err != nil || d <= 0 {
				return acquireUsageErr(fmt.Sprintf("invalid --ttl %q", v))
			}
			opts.TTL = d
		case "--wait", "--max-wait":
			v, ok := nextVal()
			if !ok {
				return acquireUsageErr(name + " requires a value")
			}
			d, err := config.ParseDurationOrSeconds(v)
			if err != nil {
				return acquireUsageErr(fmt.Sprintf("invalid %s: %v", name, err))
			}
			opts.Wait = d
		case "--source":
			v, ok := nextVal()
			if !ok {
				return acquireUsageErr("--source requires a value")
			}
			opts.Source = v
		case "--detached":
			opts.Detached = true
		case "--no-daemon":
			opts.NoDaemon = true
		default:
			return acquireUsageErr(fmt.Sprintf("unexpected argument %q", arg))
		}
	}

	if hasClass && hasGB {
		return acquireUsageErr("--class and --gb cannot be specified together")
	}
	if strings.TrimSpace(opts.Label) == "" {
		return acquireUsageErr("--label is required")
	}
	return opts, 0
}

func acquireUsageErr(msg string) (runner.AcquireOptions, int) {
	fmt.Fprintf(os.Stderr, "berth acquire: %s\n", msg)
	printAcquireUsage()
	return runner.AcquireOptions{}, runner.ExitUsage
}

func printAcquireUsage() {
	fmt.Fprintln(os.Stderr, "Usage: berth acquire --label <name> [--class <class> | --gb <GB>] [--ttl <dur>] [--wait <dur>] [--source <agent>] [--detached] [--no-daemon]")
	fmt.Fprintln(os.Stderr, "  Stack leases are non-blocking lifecycle registrations (--class and --gb are accepted for compatibility).")
	fmt.Fprintln(os.Stderr, "  By default, the lease auto-releases if the owning agent or interactive shell exits.")
	fmt.Fprintln(os.Stderr, "  Pass --detached for long-lived stacks meant to outlive the current session (TTL-only).")
}
