package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/xrchitron/berth/internal/config"
	"github.com/xrchitron/berth/internal/daemon"
	"github.com/xrchitron/berth/internal/gate"
	"github.com/xrchitron/berth/internal/platform"
	"github.com/xrchitron/berth/internal/runner"
)

func cmdStatus(args []string) int {
	var asJSON, noDaemon bool
	for _, arg := range args {
		switch arg {
		case "-h", "--help":
			fmt.Fprintln(os.Stderr, "Usage: berth status [--json] [--no-daemon]")
			return runner.ExitUsage
		case "--json":
			asJSON = true
		case "--no-daemon":
			noDaemon = true
		default:
			fmt.Fprintf(os.Stderr, "berth status: unexpected argument %q\n", arg)
			return runner.ExitUsage
		}
	}

	cfg, err := loadRuntimeConfig()
	if err != nil {
		fmt.Fprintf(os.Stderr, "berth: %v\n", err)
		return runner.ExitUsage
	}

	var status *daemon.StatusResponse
	if noDaemon || cfg.NoDaemon {
		status, err = runner.StatusFallback(cfg)
	} else {
		client, dialErr := daemon.DialOrStart(cfg.HomeDir)
		if dialErr != nil {
			fmt.Fprintf(os.Stderr, "berth: %v\n", dialErr)
			return runner.ExitError
		}
		defer client.Close()
		status, err = client.Status()
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "berth status: %v\n", err)
		return runner.ExitError
	}

	// Enrich with swap, running test processes, and docker compose projects (kept out of daemon tick loop).
	status.Swap = platform.ReadSwapSummary()
	status.TestProcesses = platform.ListRunningTestProcesses()
	if projects, cerr := platform.ListDockerComposeProjects(); cerr == nil {
		status.ComposeProjects = projects
	} else {
		status.ComposeError = cerr.Error()
	}

	if asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(status)
		return runner.ExitOK
	}

	printHumanStatus(status)
	return runner.ExitOK
}

func printHumanStatus(st *daemon.StatusResponse) {
	fmt.Printf("held:    %s of %s GB, %s GB left (policy: %s, mode: %s)\n",
		config.FormatGB(st.HeldMB), config.FormatGB(st.BudgetMB), config.FormatGB(st.RemainingMB), st.Policy, st.Mode)

	for _, l := range st.Leases {
		fmt.Printf("  %q (%s GB, acquire, held %s, expires in %s)\n",
			l.Label, config.FormatGB(l.WeightMB),
			gate.FormatDurationShort(time.Duration(l.HeldSec)*time.Second),
			gate.FormatDurationShort(time.Duration(l.ExpiresInSec)*time.Second))
	}
	for _, r := range st.Running {
		extra := ""
		if r.CurrentMB > 0 {
			extra = fmt.Sprintf(", live %s GB", config.FormatGB(r.CurrentMB))
		}
		if r.InheritedFrom != "" {
			extra += fmt.Sprintf(", inherited from %q", r.InheritedFrom)
		}
		fmt.Printf("  %q (%s GB %s%s, exec pid %d, running %s)\n",
			r.Label, config.FormatGB(r.EstimateMB), r.EstimateSource, extra,
			r.PID, gate.FormatDurationShort(time.Duration(r.ElapsedSec)*time.Second))
	}
	if len(st.Waiting) > 0 {
		fmt.Println("waiting:")
		for _, w := range st.Waiting {
			fmt.Printf("  #%d %q (%s GB, %s): %s\n", w.Position, w.Label, config.FormatGB(w.EstimateMB), w.Priority, w.Reason)
		}
	}

	fmt.Printf("memory:  %d%% free, pressure %s (a start needs %d%% free, and normal pressure next to another run)\n",
		st.Memory.FreePct, st.Memory.Pressure, st.MinFreePct)
	fmt.Printf("swap:    %s\n", st.Swap)

	fmt.Println("tests:")
	if len(st.TestProcesses) == 0 {
		fmt.Println("  none")
	} else {
		for _, p := range st.TestProcesses {
			fmt.Printf("  %d %s %s\n", p.PID, p.Elapsed, p.Command)
		}
	}

	fmt.Println("docker compose:")
	if st.ComposeError != "" {
		fmt.Printf("  unavailable: %s\n", strings.TrimSpace(st.ComposeError))
	} else if len(st.ComposeProjects) == 0 {
		fmt.Println("  none")
	} else {
		for _, p := range st.ComposeProjects {
			fmt.Printf("  %s: %d containers, oldest %s\n", p.Project, p.Containers, p.OldestStatus)
		}
	}
}
