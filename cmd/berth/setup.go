package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/xrchitron/berth/internal/runner"
	"github.com/xrchitron/berth/internal/setup"
)

func cmdSetup(args []string) int {
	opts, asJSON, code := parseSetupArgs(args)
	if code != 0 {
		return code
	}

	res, err := setup.Run(opts)
	if asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(res)
		if !res.OK {
			return runner.ExitError
		}
		return runner.ExitOK
	}

	printHumanSetup(res)
	if err != nil {
		fmt.Fprintf(os.Stderr, "berth setup: %v\n", err)
		return runner.ExitError
	}
	return runner.ExitOK
}

func parseSetupArgs(args []string) (setup.Options, bool, int) {
	var opts setup.Options
	var asJSON bool
	var agentsRaw string
	var agentsFlagSet bool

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
			fmt.Fprintln(os.Stderr, "Usage: berth setup [--agents claude,codex,agy] [--remove] [--dry-run] [--no-skills] [--json]")
			return opts, false, runner.ExitUsage
		case "--agents":
			v, ok := nextVal()
			if !ok {
				fmt.Fprintln(os.Stderr, "berth setup: --agents requires a value")
				return opts, false, runner.ExitUsage
			}
			agentsRaw = v
			agentsFlagSet = true
		case "--remove":
			opts.Remove = true
		case "--dry-run":
			opts.DryRun = true
		case "--no-skills":
			opts.NoSkills = true
		case "--json":
			asJSON = true
		default:
			fmt.Fprintf(os.Stderr, "berth setup: unknown flag %q\n", arg)
			return opts, false, runner.ExitUsage
		}
	}

	if agentsFlagSet {
		agents, err := setup.ParseAgents(agentsRaw)
		if err != nil {
			fmt.Fprintf(os.Stderr, "berth setup: %v\n", err)
			return opts, false, runner.ExitUsage
		}
		opts.Agents = agents
	}
	return opts, asJSON, 0
}

func printHumanSetup(res setup.Result) {
	prefix := ""
	if res.DryRun {
		prefix = "[dry-run] "
	}
	fmt.Printf("%sberth setup (%s) using %s\n", prefix, res.Action, res.BinaryPath)
	for _, a := range res.Agents {
		hookState := "removed"
		if a.Skipped {
			hookState = "skipped"
		} else if a.HookInstalled {
			hookState = "installed"
		}
		skillState := "removed"
		if a.Skipped {
			skillState = "skipped"
		} else if a.SkillInstalled {
			skillState = "installed"
		}
		line := fmt.Sprintf("  %-6s hook=%-9s skill=%-9s (%s)", a.Agent, hookState, skillState, a.ConfigPath)
		if a.Note != "" {
			line += " — " + a.Note
		}
		fmt.Println(line)
	}
	if res.Summary != "" {
		fmt.Println(res.Summary)
	}
}
