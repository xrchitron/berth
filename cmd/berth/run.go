package main

import (
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/xrchitron/berth/internal/config"
	"github.com/xrchitron/berth/internal/gate"
	"github.com/xrchitron/berth/internal/runner"
)

func cmdRun(sub string, args []string) int {
	opts, code := parseRunArgs(sub, args)
	if code != 0 {
		return code
	}
	cfg, err := loadRuntimeConfig()
	if err != nil {
		fmt.Fprintf(os.Stderr, "berth: %v\n", err)
		return runner.ExitUsage
	}
	opts.Stdin = os.Stdin
	opts.Stdout = os.Stdout
	opts.Stderr = os.Stderr
	return runner.Exec(cfg, opts)
}

func parseRunArgs(sub string, args []string) (runner.ExecOptions, int) {
	opts := runner.ExecOptions{
		Priority: gate.PriorityBackground,
		Wait:     time.Duration(config.DefaultWaitSec) * time.Second,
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

		// Support both --flag=value and --flag value.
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
			printRunUsage(sub)
			return opts, runner.ExitUsage
		case "--label":
			v, ok := nextVal()
			if !ok {
				return runUsageErr(sub, "--label requires a value")
			}
			opts.Label = v
		case "--as":
			v, ok := nextVal()
			if !ok {
				return runUsageErr(sub, "--as requires a value")
			}
			opts.AsLabel = v
		case "--class":
			v, ok := nextVal()
			if !ok {
				return runUsageErr(sub, "--class requires a value")
			}
			if _, valid := config.ClassWeightMB(v); !valid {
				return runUsageErr(sub, fmt.Sprintf("unknown --class %q (valid: %s)", v, strings.Join(config.ValidClasses(), ", ")))
			}
			opts.Class = v
			hasClass = true
		case "--gb":
			v, ok := nextVal()
			if !ok {
				return runUsageErr(sub, "--gb requires a value")
			}
			gb, err := strconv.ParseFloat(v, 64)
			if err != nil || gb <= 0 {
				return runUsageErr(sub, fmt.Sprintf("--gb must be a positive number, got %q", v))
			}
			opts.ExplicitGB = gb
			hasGB = true
		case "--priority":
			v, ok := nextVal()
			if !ok {
				return runUsageErr(sub, "--priority requires a value")
			}
			if v != string(gate.PriorityInteractive) && v != string(gate.PriorityBackground) {
				return runUsageErr(sub, fmt.Sprintf("--priority must be interactive or background, got %q", v))
			}
			opts.Priority = gate.Priority(v)
		case "--source":
			v, ok := nextVal()
			if !ok {
				return runUsageErr(sub, "--source requires a value")
			}
			opts.Source = v
		case "--wait", "--max-wait":
			v, ok := nextVal()
			if !ok {
				return runUsageErr(sub, name+" requires a value")
			}
			d, err := config.ParseDurationOrSeconds(v)
			if err != nil {
				return runUsageErr(sub, fmt.Sprintf("invalid %s: %v", name, err))
			}
			opts.Wait = d
		case "--timeout":
			v, ok := nextVal()
			if !ok {
				return runUsageErr(sub, "--timeout requires a value")
			}
			d, err := config.ParseDurationOrSeconds(v)
			if err != nil {
				return runUsageErr(sub, fmt.Sprintf("invalid --timeout: %v", err))
			}
			opts.Timeout = d
		case "--max-memory":
			v, ok := nextVal()
			if !ok {
				return runUsageErr(sub, "--max-memory requires a value")
			}
			mb, err := parseMemoryMB(v)
			if err != nil {
				return runUsageErr(sub, fmt.Sprintf("invalid --max-memory %q: %v", v, err))
			}
			opts.MaxMemoryMB = mb
		case "--keep-children":
			opts.KeepChildren = true
		case "--no-daemon":
			opts.NoDaemon = true
		default:
			return runUsageErr(sub, fmt.Sprintf("unknown flag %q", name))
		}
	}

	if hasClass && hasGB {
		return runUsageErr(sub, "--class and --gb cannot be specified together")
	}
	if len(cmdArgs) == 0 {
		return runUsageErr(sub, "missing command after --")
	}
	opts.Argv = cmdArgs
	return opts, 0
}

func runUsageErr(sub, msg string) (runner.ExecOptions, int) {
	fmt.Fprintf(os.Stderr, "berth %s: %s\n", sub, msg)
	printRunUsage(sub)
	return runner.ExecOptions{}, runner.ExitUsage
}

func printRunUsage(sub string) {
	fmt.Fprintf(os.Stderr, "Usage: berth %s [--label <text>] [--class <class> | --gb <GB>] [--as <key>] [--priority interactive|background] [--source <agent>] [--wait <dur>] [--timeout <dur>] [--max-memory <MB|GB>] [--keep-children] [--no-daemon] -- <command...>\n", sub)
}

// parseMemoryMB accepts sizes like "2048", "2048M", "2048MB", "2G", "2.5GB".
func parseMemoryMB(raw string) (int, error) {
	s := strings.ToUpper(strings.TrimSpace(raw))
	if s == "" {
		return 0, fmt.Errorf("empty value")
	}
	mult := 1.0
	switch {
	case strings.HasSuffix(s, "GB"):
		mult = 1024.0
		s = strings.TrimSuffix(s, "GB")
	case strings.HasSuffix(s, "G"):
		mult = 1024.0
		s = strings.TrimSuffix(s, "G")
	case strings.HasSuffix(s, "MB"):
		s = strings.TrimSuffix(s, "MB")
	case strings.HasSuffix(s, "M"):
		s = strings.TrimSuffix(s, "M")
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || v <= 0 {
		return 0, fmt.Errorf("must be a positive memory size")
	}
	return int(math.Round(v * mult)), nil
}
