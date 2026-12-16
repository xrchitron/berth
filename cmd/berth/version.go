package main

import (
	"encoding/json"
	"fmt"
	"os"
	"runtime"

	"github.com/xrchitron/berth/internal/runner"
	"github.com/xrchitron/berth/internal/version"
)

func cmdVersion(args []string) int {
	asJSON := false
	for _, arg := range args {
		switch arg {
		case "-h", "--help":
			fmt.Fprintln(os.Stderr, "Usage: berth version [--json]")
			return runner.ExitUsage
		case "--json":
			asJSON = true
		default:
			fmt.Fprintf(os.Stderr, "berth version: unexpected argument %q\n", arg)
			return runner.ExitUsage
		}
	}

	info := version.Info{
		Version: version.Current(),
		GoOS:    runtime.GOOS,
		GoArch:  runtime.GOARCH,
	}
	if asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(info)
		return runner.ExitOK
	}
	fmt.Println(info.Version)
	return runner.ExitOK
}
