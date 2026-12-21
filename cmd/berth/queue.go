package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/xrchitron/berth/internal/daemon"
	"github.com/xrchitron/berth/internal/runner"
)

type queueAction string

const (
	queueActionBump  queueAction = "bump"
	queueActionForce queueAction = "force"
)

type queueOptions struct {
	action   queueAction
	id       uint64
	label    string
	target   string
	asJSON   bool
	noDaemon bool
}

type queueActionJSON struct {
	Action          string `json:"action"`
	OK              bool   `json:"ok"`
	ID              uint64 `json:"id,omitempty"`
	Label           string `json:"label,omitempty"`
	Position        int    `json:"position,omitempty"`
	Granted         bool   `json:"granted,omitempty"`
	Forced          bool   `json:"forced,omitempty"`
	AlreadyRunning  bool   `json:"alreadyRunning,omitempty"`
	AlreadyFinished bool   `json:"alreadyFinished,omitempty"`
	TerminalState   string `json:"terminalState,omitempty"`
	Outcome         string `json:"outcome,omitempty"`
	Message         string `json:"message"`
}

func printQueueUsage() {
	fmt.Fprintln(os.Stderr, `Usage:
  berth queue bump  <id|label> [--id <N> | --label <text>] [--json]   Move a queued job to #1 (alias: promote)
  berth queue force <id|label> [--id <N> | --label <text>] [--json]   Force-start a queued job immediately (alias: run)

Manual human override commands (agents must not call these to bypass queueing):
  bump  / promote   Promotes a waiting job to #1 (LIFO) while still respecting normal admission gates.
  force / run       Immediately admits a waiting job bypassing budget, settle, pressure, free %, and CPU gates;
                    runtime --max-memory and critical-pressure protections remain active.`)
}

func parseQueueArgs(args []string) (queueOptions, int) {
	var opts queueOptions
	if len(args) == 0 {
		printQueueUsage()
		return opts, runner.ExitUsage
	}

	sub := args[0]
	rest := args[1:]
	switch sub {
	case "-h", "--help", "help":
		printQueueUsage()
		return opts, runner.ExitUsage
	case "bump", "promote":
		opts.action = queueActionBump
	case "force", "run":
		opts.action = queueActionForce
	default:
		fmt.Fprintf(os.Stderr, "berth queue: unknown subcommand %q (expected bump or force)\n", sub)
		printQueueUsage()
		return opts, runner.ExitUsage
	}

	hasID := false
	hasLabel := false
	var positionals []string

	for i := 0; i < len(rest); i++ {
		arg := rest[i]
		if arg == "--" {
			positionals = append(positionals, rest[i+1:]...)
			break
		}
		name, val, hasEq := strings.Cut(arg, "=")
		nextVal := func(flag string) (string, bool) {
			if hasEq {
				return val, true
			}
			if i+1 >= len(rest) {
				fmt.Fprintf(os.Stderr, "berth queue %s: %s requires a value\n", opts.action, flag)
				return "", false
			}
			i++
			return rest[i], true
		}

		switch name {
		case "-h", "--help":
			printQueueUsage()
			return opts, runner.ExitUsage
		case "--id":
			raw, ok := nextVal("--id")
			if !ok {
				return opts, runner.ExitUsage
			}
			parsed, err := strconv.ParseUint(strings.TrimSpace(raw), 10, 64)
			if err != nil || parsed == 0 {
				fmt.Fprintf(os.Stderr, "berth queue %s: invalid --id %q (must be a positive integer)\n", opts.action, raw)
				return opts, runner.ExitUsage
			}
			opts.id = parsed
			hasID = true
		case "--label":
			raw, ok := nextVal("--label")
			if !ok {
				return opts, runner.ExitUsage
			}
			if strings.TrimSpace(raw) == "" {
				fmt.Fprintf(os.Stderr, "berth queue %s: --label must not be empty\n", opts.action)
				return opts, runner.ExitUsage
			}
			opts.label = raw
			hasLabel = true
		case "--json":
			opts.asJSON = true
		case "--no-daemon":
			opts.noDaemon = true
		default:
			if strings.HasPrefix(arg, "-") {
				fmt.Fprintf(os.Stderr, "berth queue %s: unexpected flag %q\n", opts.action, arg)
				return opts, runner.ExitUsage
			}
			positionals = append(positionals, arg)
		}
	}

	if len(positionals) > 1 {
		fmt.Fprintf(os.Stderr, "berth queue %s: expected at most one positional <id|label>, got %d\n", opts.action, len(positionals))
		return opts, runner.ExitUsage
	}
	if len(positionals) == 1 {
		opts.target = strings.TrimSpace(positionals[0])
		if opts.target == "" {
			fmt.Fprintf(os.Stderr, "berth queue %s: target must not be empty\n", opts.action)
			return opts, runner.ExitUsage
		}
	}

	selectorCount := 0
	if hasID {
		selectorCount++
	}
	if hasLabel {
		selectorCount++
	}
	if opts.target != "" {
		selectorCount++
	}
	if selectorCount == 0 {
		fmt.Fprintf(os.Stderr, "berth queue %s: target <id|label>, --id <N>, or --label <text> is required\n", opts.action)
		return opts, runner.ExitUsage
	}
	if selectorCount > 1 {
		fmt.Fprintf(os.Stderr, "berth queue %s: specify only one of <id|label>, --id, or --label\n", opts.action)
		return opts, runner.ExitUsage
	}

	return opts, 0
}

func cmdQueue(args []string) int {
	opts, code := parseQueueArgs(args)
	if code != 0 {
		return code
	}

	cfg, err := loadRuntimeConfig()
	if err != nil {
		fmt.Fprintf(os.Stderr, "berth: %v\n", err)
		return runner.ExitUsage
	}

	if opts.noDaemon || cfg.NoDaemon {
		msg := "queue overrides require the berth daemon (unavailable under --no-daemon / BERTH_NO_DAEMON=1)"
		emitQueueError(opts, msg, nil)
		return runner.ExitError
	}

	// Never auto-start a daemon for queue overrides: if none is running, there are no queued jobs.
	client, err := daemon.Dial(cfg.HomeDir)
	if err != nil {
		msg := fmt.Sprintf("no running berth daemon found (no queued jobs to %s)", opts.action)
		emitQueueError(opts, msg, nil)
		return runner.ExitError
	}
	defer client.Close()

	var resp daemon.ServerMsg
	if opts.action == queueActionBump {
		resp, err = client.QueueBump(opts.id, opts.label, opts.target)
	} else {
		resp, err = client.QueueForce(opts.id, opts.label, opts.target)
	}
	if err != nil {
		var qErr *daemon.QueueOverrideError
		_ = errors.As(err, &qErr)
		emitQueueError(opts, err.Error(), qErr)
		return runner.ExitError
	}

	msg := strings.TrimSpace(resp.Message)
	if msg == "" {
		if resp.AlreadyRunning {
			msg = fmt.Sprintf("job %q is already running", resp.Label)
		} else if opts.action == queueActionBump {
			if resp.Granted {
				msg = fmt.Sprintf("bumped %q and admitted immediately", resp.Label)
			} else {
				msg = fmt.Sprintf("bumped %q to #%d", resp.Label, resp.Position)
			}
		} else {
			msg = fmt.Sprintf("force-started %q", resp.Label)
		}
	}

	if opts.asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(queueActionJSON{
			Action:         string(opts.action),
			OK:             true,
			ID:             resp.ID,
			Label:          resp.Label,
			Position:       resp.Position,
			Granted:        resp.Granted,
			Forced:         resp.Forced,
			AlreadyRunning: resp.AlreadyRunning,
			Message:        msg,
		})
		return runner.ExitOK
	}

	fmt.Printf("berth: %s\n", msg)
	return runner.ExitOK
}

func emitQueueError(opts queueOptions, msg string, qErr *daemon.QueueOverrideError) {
	fmt.Fprintf(os.Stderr, "berth queue %s: %s\n", opts.action, msg)
	if !opts.asJSON {
		return
	}
	payload := queueActionJSON{
		Action:  string(opts.action),
		OK:      false,
		Message: msg,
	}
	if qErr != nil {
		payload.ID = qErr.ID
		payload.Label = qErr.Label
		payload.AlreadyFinished = qErr.AlreadyFinished
		payload.TerminalState = qErr.TerminalState
		payload.Outcome = qErr.Outcome
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(payload)
}
