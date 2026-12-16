package main

import (
	"fmt"
	"io"
	"os"

	"github.com/xrchitron/berth/internal/hook"
	"github.com/xrchitron/berth/internal/runner"
)

func cmdHook(args []string) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprintln(os.Stderr, "Usage: berth hook <claude|codex|agy|orca>")
		if len(args) == 0 {
			return runner.ExitUsage
		}
		return runner.ExitOK
	}

	target := args[0]
	stdin, err := io.ReadAll(os.Stdin)
	if err != nil {
		// Fail-open on stdin errors so hooks never block agent execution.
		if target == "orca" {
			_, _ = os.Stdout.WriteString(`{"rewritten":false}` + "\n")
		}
		return runner.ExitOK
	}

	opts := hook.AdapterOptions{
		Binary: hook.ResolveHookBinary(),
	}

	var out []byte
	switch target {
	case "claude":
		out, err = hook.HandleClaude(stdin, opts)
	case "codex":
		out, err = hook.HandleCodex(stdin, opts)
	case "agy":
		out, err = hook.HandleAgy(stdin, opts)
	case "orca":
		out, err = hook.HandleOrca(stdin, opts)
	default:
		fmt.Fprintf(os.Stderr, "berth hook: unknown target %q (valid: claude, codex, agy, orca)\n", target)
		return runner.ExitUsage
	}

	if err != nil {
		if target == "orca" {
			_, _ = os.Stdout.WriteString(`{"rewritten":false}` + "\n")
		}
		return runner.ExitOK
	}
	if len(out) > 0 {
		_, _ = os.Stdout.Write(out)
		_, _ = os.Stdout.WriteString("\n")
	}
	return runner.ExitOK
}
