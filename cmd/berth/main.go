package main

import (
	"fmt"
	"os"

	"github.com/xrchitron/berth/internal/config"
	"github.com/xrchitron/berth/internal/platform"
	"github.com/xrchitron/berth/internal/runner"
)

func main() {
	os.Exit(runCLI(os.Args[1:]))
}

func runCLI(args []string) int {
	if len(args) == 0 {
		printRootUsage()
		return runner.ExitUsage
	}

	sub := args[0]
	rest := args[1:]

	switch sub {
	case "-h", "--help", "help":
		printRootUsage()
		return runner.ExitOK
	case "version", "--version":
		return cmdVersion(rest)
	case "run", "exec":
		return cmdRun(sub, rest)
	case "acquire":
		return cmdAcquire(rest)
	case "release":
		return cmdRelease(rest)
	case "queue":
		return cmdQueue(rest)
	case "status":
		return cmdStatus(rest)
	case "top", "ui", "watch":
		return cmdTop(rest)
	case "stats":
		return cmdStats(rest)
	case "observe":
		return cmdObserve(rest)
	case "hook":
		return cmdHook(rest)
	case "setup":
		return cmdSetup(rest)
	case "doctor":
		return cmdDoctor(rest)
	case "daemon":
		return cmdDaemon(rest)
	default:
		fmt.Fprintf(os.Stderr, "berth: unknown command %q\n", sub)
		printRootUsage()
		return runner.ExitUsage
	}
}

func loadRuntimeConfig() (config.Config, error) {
	return config.Load(platform.TotalRAMBytes())
}

func printRootUsage() {
	fmt.Fprintln(os.Stderr, `berth — memory-aware command scheduler and stack lease manager

Usage:
  berth run     [flags] -- <command...>   Schedule and run a heavy command
  berth exec    [flags] -- <command...>   Compatibility alias for 'berth run'
  berth acquire --label <name> [flags]    Acquire or renew a stack lease
  berth release --label <name>            Release a stack lease
  berth queue   <bump|force> <id|label>   Manually bump or force-start a queued job
  berth status  [--json|--short|--tmux]   Show budget, holders, queue, and memory
  berth top     [--interval <dur>] [--once] Interactive terminal dashboard (ui, watch)
  berth stats   [--json] [--reset]        Show learned P90 weights and telemetry
  berth observe [flags] -- <command...>   Shadow-mode measurement without gating
  berth hook    <claude|codex|agy|orca>   Shell-AST PreToolUse hook adapter
  berth setup   [flags]                   Install or remove agent hooks and skills
  berth doctor  [--json]                  Diagnose metrics, daemon, hooks, and skills
  berth daemon  [--idle <dur>]            Run the background scheduler daemon
  berth version [--json]                  Print berth version`)
}
