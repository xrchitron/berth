package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/xrchitron/berth/internal/runner"
	"github.com/xrchitron/berth/internal/setup"
)

func cmdDoctor(args []string) int {
	var asJSON bool
	for _, arg := range args {
		switch arg {
		case "-h", "--help":
			fmt.Fprintln(os.Stderr, "Usage: berth doctor [--json]")
			return runner.ExitUsage
		case "--json":
			asJSON = true
		default:
			fmt.Fprintf(os.Stderr, "berth doctor: unknown argument %q\n", arg)
			return runner.ExitUsage
		}
	}

	cfg, err := loadRuntimeConfig()
	if err != nil {
		fmt.Fprintf(os.Stderr, "berth doctor: %v\n", err)
		return runner.ExitError
	}

	report := setup.RunDoctor(cfg, setup.Options{})
	if asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(report)
		if !report.OK {
			return runner.ExitError
		}
		return runner.ExitOK
	}

	fmt.Printf("berth %s (%s/%s)\n", report.Version, report.OS, report.Arch)
	fmt.Printf("BERTH_HOME: %s\n", report.BerthHome)
	for _, c := range report.Checks {
		tag := strings.ToUpper(c.Status)
		fmt.Printf("  [%-5s] %-12s %s\n", tag, c.ID, c.Summary)
	}
	if !report.OK {
		return runner.ExitError
	}
	return runner.ExitOK
}
