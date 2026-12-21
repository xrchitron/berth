package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/xrchitron/berth/internal/config"
	"github.com/xrchitron/berth/internal/daemon"
	"github.com/xrchitron/berth/internal/platform"
	"github.com/xrchitron/berth/internal/runner"
	"github.com/xrchitron/berth/internal/setup"
	"github.com/xrchitron/berth/internal/store"
	"github.com/xrchitron/berth/internal/tui"
	"github.com/xrchitron/berth/internal/version"
)

type topOptions struct {
	interval time.Duration
	once     bool
	noColor  bool
	noDaemon bool
}

func cmdTop(args []string) int {
	opts, code := parseTopArgs(args)
	if code != 0 {
		return code
	}

	cfg, err := loadRuntimeConfig()
	if err != nil {
		fmt.Fprintf(os.Stderr, "berth top: %v\n", err)
		return runner.ExitUsage
	}

	backend := &cliTUIBackend{
		cfg:      cfg,
		noDaemon: opts.noDaemon || cfg.NoDaemon,
	}

	if err := tui.Run(context.Background(), backend, tui.Options{
		Interval: opts.interval,
		Once:     opts.once,
		NoColor:  opts.noColor,
		Stdin:    os.Stdin,
		Stdout:   os.Stdout,
	}); err != nil {
		fmt.Fprintf(os.Stderr, "berth top: %v\n", err)
		return runner.ExitError
	}
	return runner.ExitOK
}

func parseTopArgs(args []string) (topOptions, int) {
	opts := topOptions{
		interval: 2 * time.Second,
	}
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
			fmt.Fprintln(os.Stderr, "Usage: berth top [--interval <dur>] [--once] [--no-color] [--no-daemon]")
			return opts, runner.ExitUsage
		case "--interval":
			raw, ok := nextVal()
			if !ok {
				fmt.Fprintln(os.Stderr, "berth top: --interval requires a value")
				return opts, runner.ExitUsage
			}
			d, err := config.ParseDurationOrSeconds(raw)
			if err != nil || d <= 0 {
				fmt.Fprintf(os.Stderr, "berth top: invalid --interval %q\n", raw)
				return opts, runner.ExitUsage
			}
			opts.interval = d
		case "--once":
			opts.once = true
		case "--no-color":
			opts.noColor = true
		case "--no-daemon":
			opts.noDaemon = true
		default:
			fmt.Fprintf(os.Stderr, "berth top: unexpected argument %q\n", arg)
			return opts, runner.ExitUsage
		}
	}
	return opts, 0
}

type cliTUIBackend struct {
	cfg      config.Config
	noDaemon bool
}

func (b *cliTUIBackend) Fetch(_ context.Context) tui.Snapshot {
	snap := tui.Snapshot{
		Version:   version.Current(),
		UpdatedAt: time.Now(),
	}

	var status *daemon.StatusResponse
	var stats *daemon.StatsResponse
	var err error

	if b.noDaemon {
		status, err = runner.StatusFallback(b.cfg)
		if err != nil {
			snap.Error = err.Error()
		}
		if st, sErr := store.Open(b.cfg.HomeDir, b.cfg.SampleKeep, b.cfg.SampleDecayDays); sErr == nil {
			res := daemon.BuildStatsResponse(b.cfg, st, 0, time.Now().UTC())
			stats = &res
		}
	} else {
		client, dialErr := daemon.DialOrStart(b.cfg.HomeDir)
		if dialErr != nil {
			snap.Error = dialErr.Error()
			status, _ = runner.StatusFallback(b.cfg)
			if st, sErr := store.Open(b.cfg.HomeDir, b.cfg.SampleKeep, b.cfg.SampleDecayDays); sErr == nil {
				res := daemon.BuildStatsResponse(b.cfg, st, 0, time.Now().UTC())
				stats = &res
			}
		} else {
			defer client.Close()
			if stResp, stErr := client.Status(); stErr == nil {
				status = stResp
			} else {
				snap.Error = stErr.Error()
			}
			if statResp, statErr := client.Stats(false, 0); statErr == nil {
				stats = statResp
			}
		}
	}

	if status != nil {
		status.Swap = platform.ReadSwapSummary()
		status.TestProcesses = platform.ListRunningTestProcesses()
		if projects, cerr := platform.ListDockerComposeProjects(); cerr == nil {
			status.ComposeProjects = projects
		} else if !errors.Is(cerr, platform.ErrContainerRuntimeNotInstalled) {
			status.ComposeError = cerr.Error()
		}
	}

	doc := setup.RunDoctor(b.cfg, setup.Options{})
	snap.Status = status
	snap.Stats = stats
	snap.Doctor = &doc
	return snap
}

func (b *cliTUIBackend) ReleaseLease(label string, shadow bool) (string, error) {
	if shadow {
		runner.ObserveShadowRelease(b.cfg, label)
		return fmt.Sprintf("Released shadow lease %q", label), nil
	}
	var out, errBuf bytes.Buffer
	code := runner.Release(b.cfg, label, b.noDaemon, &out, &errBuf)
	if code != runner.ExitOK {
		msg := strings.TrimSpace(errBuf.String())
		if msg == "" {
			msg = fmt.Sprintf("release %q failed (exit %d)", label, code)
		}
		return "", fmt.Errorf("%s", msg)
	}
	msg := strings.TrimSpace(out.String())
	if msg == "" {
		msg = fmt.Sprintf("Released lease %q", label)
	}
	return msg, nil
}

func (b *cliTUIBackend) BumpWaiter(id uint64) (string, error) {
	if b.noDaemon {
		return "", fmt.Errorf("queue overrides require the berth daemon (unavailable under --no-daemon)")
	}
	client, err := daemon.Dial(b.cfg.HomeDir)
	if err != nil {
		return "", fmt.Errorf("no running berth daemon found")
	}
	defer client.Close()
	resp, err := client.QueueBump(id, "", "")
	if err != nil {
		var qErr *daemon.QueueOverrideError
		if errors.As(err, &qErr) && qErr.AlreadyFinished && qErr.TerminalState == "completed" && qErr.Outcome == "ok" {
			return qErr.Message, nil
		}
		return "", err
	}
	if strings.TrimSpace(resp.Message) != "" {
		return resp.Message, nil
	}
	if resp.AlreadyRunning {
		return fmt.Sprintf("Job [id:%d] is already running", id), nil
	}
	return fmt.Sprintf("Bumped queued job [id:%d]", id), nil
}

func (b *cliTUIBackend) ForceWaiter(id uint64) (string, error) {
	if b.noDaemon {
		return "", fmt.Errorf("queue overrides require the berth daemon (unavailable under --no-daemon)")
	}
	client, err := daemon.Dial(b.cfg.HomeDir)
	if err != nil {
		return "", fmt.Errorf("no running berth daemon found")
	}
	defer client.Close()
	resp, err := client.QueueForce(id, "", "")
	if err != nil {
		var qErr *daemon.QueueOverrideError
		if errors.As(err, &qErr) && qErr.AlreadyFinished && qErr.TerminalState == "completed" && qErr.Outcome == "ok" {
			return qErr.Message, nil
		}
		return "", err
	}
	if strings.TrimSpace(resp.Message) != "" {
		return resp.Message, nil
	}
	if resp.AlreadyRunning {
		return fmt.Sprintf("Job [id:%d] is already running", id), nil
	}
	return fmt.Sprintf("Force-started queued job [id:%d]", id), nil
}

func (b *cliTUIBackend) ResetSamples() (string, error) {
	if b.noDaemon {
		st, err := store.Open(b.cfg.HomeDir, b.cfg.SampleKeep, b.cfg.SampleDecayDays)
		if err != nil {
			return "", err
		}
		if err := st.ResetSamples(); err != nil {
			return "", err
		}
		return "Learned P90 samples reset", nil
	}
	client, err := daemon.DialOrStart(b.cfg.HomeDir)
	if err != nil {
		return "", err
	}
	defer client.Close()
	if _, err := client.Stats(true, 0); err != nil {
		return "", err
	}
	return "Learned P90 samples reset", nil
}

func (b *cliTUIBackend) RunSetup(remove bool) (string, error) {
	res, err := setup.Run(setup.Options{
		Remove: remove,
		Agents: setup.AllAgents,
	})
	if err != nil {
		return "", err
	}
	if !res.OK {
		return "", fmt.Errorf("berth setup reported incomplete result")
	}
	if remove {
		return "Removed agent hooks and skills", nil
	}
	return "Installed agent hooks and skills", nil
}
