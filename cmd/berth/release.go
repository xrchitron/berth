package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/xrchitron/berth/internal/runner"
)

func cmdRelease(args []string) int {
	var label string
	var noDaemon bool

	for i := 0; i < len(args); i++ {
		arg := args[i]
		name, val, hasEq := strings.Cut(arg, "=")
		switch name {
		case "-h", "--help":
			fmt.Fprintln(os.Stderr, "Usage: berth release --label <name> [--no-daemon]")
			return runner.ExitUsage
		case "--label":
			if hasEq {
				label = val
			} else if i+1 < len(args) {
				i++
				label = args[i]
			} else {
				fmt.Fprintln(os.Stderr, "berth release: --label requires a value")
				return runner.ExitUsage
			}
		case "--no-daemon":
			noDaemon = true
		default:
			fmt.Fprintf(os.Stderr, "berth release: unexpected argument %q\n", arg)
			return runner.ExitUsage
		}
	}

	if strings.TrimSpace(label) == "" {
		fmt.Fprintln(os.Stderr, "berth release: --label is required")
		return runner.ExitUsage
	}

	cfg, err := loadRuntimeConfig()
	if err != nil {
		fmt.Fprintf(os.Stderr, "berth: %v\n", err)
		return runner.ExitUsage
	}
	return runner.Release(cfg, label, noDaemon, os.Stdout, os.Stderr)
}
