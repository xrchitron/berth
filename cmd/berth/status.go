package main

import (
	"encoding/json"
	"errors"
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

type statusOutputMode int

const (
	statusOutputHuman statusOutputMode = iota
	statusOutputJSON
	statusOutputShort
	statusOutputTmux
)

type statusOptions struct {
	mode     statusOutputMode
	noDaemon bool
}

func parseStatusArgs(args []string) (statusOptions, int) {
	opts := statusOptions{mode: statusOutputHuman}
	modeCount := 0
	for _, arg := range args {
		switch arg {
		case "-h", "--help":
			fmt.Fprintln(os.Stderr, "Usage: berth status [--json | --short | --tmux] [--no-daemon]")
			return opts, runner.ExitUsage
		case "--json":
			opts.mode = statusOutputJSON
			modeCount++
		case "--short":
			opts.mode = statusOutputShort
			modeCount++
		case "--tmux":
			opts.mode = statusOutputTmux
			modeCount++
		case "--no-daemon":
			opts.noDaemon = true
		default:
			fmt.Fprintf(os.Stderr, "berth status: unexpected argument %q\n", arg)
			return opts, runner.ExitUsage
		}
	}
	if modeCount > 1 {
		fmt.Fprintln(os.Stderr, "berth status: --json, --short, and --tmux are mutually exclusive")
		return opts, runner.ExitUsage
	}
	return opts, 0
}

func cmdStatus(args []string) int {
	opts, code := parseStatusArgs(args)
	if code != 0 {
		return code
	}

	cfg, err := loadRuntimeConfig()
	if err != nil {
		fmt.Fprintf(os.Stderr, "berth: %v\n", err)
		return runner.ExitUsage
	}

	fastPath := opts.mode == statusOutputShort || opts.mode == statusOutputTmux

	var status *daemon.StatusResponse
	if opts.noDaemon || cfg.NoDaemon {
		status, err = runner.StatusFallback(cfg)
	} else if fastPath {
		// Fast path for status bars: query an existing daemon without auto-spawning one on idle polls.
		if client, dialErr := daemon.DialTimeout(cfg.HomeDir, 100*time.Millisecond); dialErr == nil {
			status, err = client.Status()
			_ = client.Close()
		} else {
			status, err = runner.StatusFallback(cfg)
		}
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

	switch opts.mode {
	case statusOutputShort:
		fmt.Println(formatShortStatus(status))
		return runner.ExitOK
	case statusOutputTmux:
		fmt.Println(formatTmuxStatus(status))
		return runner.ExitOK
	}

	// Enrich full views with swap, running test processes, and docker/podman compose projects (kept out of daemon tick loop and fast status bars).
	status.Swap = platform.ReadSwapSummary()
	status.TestProcesses = platform.ListRunningTestProcesses()
	composeNotInstalled := false
	if projects, cerr := platform.ListDockerComposeProjects(); cerr == nil {
		status.ComposeProjects = projects
	} else if errors.Is(cerr, platform.ErrContainerRuntimeNotInstalled) {
		composeNotInstalled = true
	} else {
		status.ComposeError = cerr.Error()
	}

	if opts.mode == statusOutputJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(status)
		return runner.ExitOK
	}

	printHumanStatus(status, composeNotInstalled)
	return runner.ExitOK
}

func activeLeaseCount(leases []daemon.LeaseView) int {
	n := 0
	for _, l := range leases {
		if !l.Shadow {
			n++
		}
	}
	return n
}

func clampFreePct(v int) int {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

func statusCPU(st *daemon.StatusResponse) (pct int, cpus int, ok bool) {
	if st == nil {
		return 0, 0, false
	}
	cpus = st.CPUs
	if cpus <= 0 {
		cpus = st.Memory.CPUs
	}
	if st.CPUPct != nil {
		return clampFreePct(*st.CPUPct), cpus, true
	}
	if st.Memory.CPUSupported {
		return clampFreePct(st.Memory.CPUPct), cpus, true
	}
	return 0, cpus, false
}

func formatShortStatus(st *daemon.StatusResponse) string {
	freePct := clampFreePct(st.Memory.FreePct)
	cpuPct, _, hasCPU := statusCPU(st)
	cpuSeg := ""
	if hasCPU {
		cpuSeg = fmt.Sprintf(" · CPU %d%%", cpuPct)
	}
	if st.Memory.Pressure == platform.PressureCritical {
		return fmt.Sprintf("Berth CRIT %d%%%s", freePct, cpuSeg)
	}

	running := len(st.Running)
	waiting := len(st.Waiting)
	leases := activeLeaseCount(st.Leases)
	held := config.FormatGB(st.HeldMB)
	budget := config.FormatGB(st.BudgetMB)

	if waiting > 0 {
		if running > 0 {
			if hasCPU {
				return fmt.Sprintf("Berth %s/%sG%s · %d run, %d wait", held, budget, cpuSeg, running, waiting)
			}
			return fmt.Sprintf("Berth %s/%sG (%d run, %d wait)", held, budget, running, waiting)
		}
		if hasCPU {
			return fmt.Sprintf("Berth %s/%sG%s · %d wait", held, budget, cpuSeg, waiting)
		}
		return fmt.Sprintf("Berth %s/%sG (%d wait)", held, budget, waiting)
	}
	if running > 0 {
		if hasCPU {
			return fmt.Sprintf("Berth %s/%sG%s · %d run", held, budget, cpuSeg, running)
		}
		return fmt.Sprintf("Berth %s/%sG (%d run)", held, budget, running)
	}
	if leases > 0 {
		unit := "leases"
		if leases == 1 {
			unit = "lease"
		}
		if hasCPU {
			return fmt.Sprintf("Berth %d%% free%s · %d %s", freePct, cpuSeg, leases, unit)
		}
		return fmt.Sprintf("Berth %d%% free (%d %s)", freePct, leases, unit)
	}
	if hasCPU {
		return fmt.Sprintf("Berth %d%% free%s", freePct, cpuSeg)
	}
	return fmt.Sprintf("Berth %d%%", freePct)
}

func formatTmuxStatus(st *daemon.StatusResponse) string {
	freePct := clampFreePct(st.Memory.FreePct)
	cpuPct, _, hasCPU := statusCPU(st)
	cpuSeg := ""
	if hasCPU {
		cpuSeg = fmt.Sprintf(" · CPU %d%%", cpuPct)
	}
	if st.Memory.Pressure == platform.PressureCritical {
		return fmt.Sprintf("#[fg=red,bold]▲ Berth CRIT %d%%%s#[default]", freePct, cpuSeg)
	}

	running := len(st.Running)
	waiting := len(st.Waiting)
	leases := activeLeaseCount(st.Leases)
	held := config.FormatGB(st.HeldMB)
	budget := config.FormatGB(st.BudgetMB)

	if waiting > 0 {
		return fmt.Sprintf("#[fg=yellow,bold]⏳ Berth %s/%sG%s · +%d wait#[default]", held, budget, cpuSeg, waiting)
	}
	if running > 0 {
		return fmt.Sprintf("#[fg=cyan]●#[default] Berth %s/%sG%s · %d run", held, budget, cpuSeg, running)
	}
	if leases > 0 {
		unit := "leases"
		if leases == 1 {
			unit = "lease"
		}
		return fmt.Sprintf("#[fg=cyan]●#[default] Berth %d%% free%s · %d %s", freePct, cpuSeg, leases, unit)
	}
	idleBody := fmt.Sprintf("Berth %d%%", freePct)
	if hasCPU {
		idleBody = fmt.Sprintf("Berth %d%% free%s", freePct, cpuSeg)
	}
	if st.Memory.Pressure == platform.PressureWarn {
		return fmt.Sprintf("#[fg=yellow]●#[default] %s", idleBody)
	}
	return fmt.Sprintf("#[fg=green]●#[default] %s", idleBody)
}

func printHumanStatus(st *daemon.StatusResponse, composeNotInstalled bool) {
	fmt.Printf("held:    %s of %s GB, %s GB left (policy: %s, mode: %s)\n",
		config.FormatGB(st.HeldMB), config.FormatGB(st.BudgetMB), config.FormatGB(st.RemainingMB), st.Policy, st.Mode)

	for _, l := range st.Leases {
		lifecycle := ""
		if l.Detached {
			lifecycle = ", detached"
		} else if l.OwnerPID > 0 {
			lifecycle = fmt.Sprintf(", owner pid %d", l.OwnerPID)
		}
		if l.Forced {
			lifecycle += ", forced"
		}
		fmt.Printf("  %q (acquire, non-blocking%s, held %s, expires in %s)\n",
			l.Label, lifecycle,
			gate.FormatDurationShort(time.Duration(l.HeldSec)*time.Second),
			gate.FormatDurationShort(time.Duration(l.ExpiresInSec)*time.Second))
	}
	for _, r := range st.Running {
		extra := ""
		if r.NonBlocking {
			extra += ", non-blocking"
		}
		if r.CurrentMB > 0 {
			extra += fmt.Sprintf(", live %s GB", config.FormatGB(r.CurrentMB))
		}
		if r.InheritedFrom != "" {
			extra += fmt.Sprintf(", inherited from %q", r.InheritedFrom)
		}
		if r.Forced {
			extra += ", forced"
		}
		fmt.Printf("  %q (%s GB %s%s, exec pid %d, running %s)\n",
			r.Label, config.FormatGB(r.EstimateMB), r.EstimateSource, extra,
			r.PID, gate.FormatDurationShort(time.Duration(r.ElapsedSec)*time.Second))
	}
	if len(st.Waiting) > 0 {
		fmt.Println("waiting:")
		for _, w := range st.Waiting {
			tag := ""
			if w.ID > 0 {
				if w.Promoted {
					tag = fmt.Sprintf(" [id:%d, promoted]", w.ID)
				} else {
					tag = fmt.Sprintf(" [id:%d]", w.ID)
				}
			} else if w.Promoted {
				tag = " [promoted]"
			}
			fmt.Printf("  #%d%s %q (%s GB, %s): %s\n", w.Position, tag, w.Label, config.FormatGB(w.EstimateMB), w.Priority, w.Reason)
		}
	}

	fmt.Printf("memory:  %d%% free, pressure %s (a start needs %d%% free, and normal pressure next to another run)\n",
		st.Memory.FreePct, st.Memory.Pressure, st.MinFreePct)
	if cpuPct, cpus, ok := statusCPU(st); ok {
		gateNote := "CPU gate off"
		if st.MaxCPUPct > 0 {
			gateNote = fmt.Sprintf("concurrent background start needs <= %d%%", st.MaxCPUPct)
		}
		if cpus > 0 {
			fmt.Printf("cpu:     %d%% busy across %d cores (%s)\n", cpuPct, cpus, gateNote)
		} else {
			fmt.Printf("cpu:     %d%% busy (%s)\n", cpuPct, gateNote)
		}
	}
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
	if composeNotInstalled {
		fmt.Println("  none (docker not installed)")
	} else if st.ComposeError != "" {
		fmt.Printf("  unavailable: %s\n", strings.TrimSpace(st.ComposeError))
	} else if len(st.ComposeProjects) == 0 {
		fmt.Println("  none")
	} else {
		for _, p := range st.ComposeProjects {
			fmt.Printf("  %s: %d containers, oldest %s\n", p.Project, p.Containers, p.OldestStatus)
		}
	}
}
