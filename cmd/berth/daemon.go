package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/xrchitron/berth/internal/config"
	"github.com/xrchitron/berth/internal/daemon"
	"github.com/xrchitron/berth/internal/runner"
)

func cmdDaemon(args []string) int {
	var idle time.Duration
	for i := 0; i < len(args); i++ {
		arg := args[i]
		name, val, hasEq := strings.Cut(arg, "=")
		switch name {
		case "-h", "--help":
			fmt.Fprintln(os.Stderr, "Usage: berth daemon [--idle <dur>]")
			return runner.ExitUsage
		case "--idle":
			raw := val
			if !hasEq {
				if i+1 >= len(args) {
					fmt.Fprintln(os.Stderr, "berth daemon: --idle requires a value")
					return runner.ExitUsage
				}
				i++
				raw = args[i]
			}
			d, err := config.ParseDurationOrSeconds(raw)
			if err != nil || d <= 0 {
				fmt.Fprintf(os.Stderr, "berth daemon: invalid --idle %q\n", raw)
				return runner.ExitUsage
			}
			idle = d
		default:
			fmt.Fprintf(os.Stderr, "berth daemon: unexpected argument %q\n", arg)
			return runner.ExitUsage
		}
	}

	cfg, err := loadRuntimeConfig()
	if err != nil {
		fmt.Fprintf(os.Stderr, "berth daemon: %v\n", err)
		return runner.ExitError
	}

	srv, err := daemon.NewServer(daemon.ServerOptions{
		Config:      cfg,
		IdleTimeout: idle,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "berth daemon: %v\n", err)
		return runner.ExitError
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := srv.Serve(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "berth daemon: %v\n", err)
		return runner.ExitError
	}
	return runner.ExitOK
}
