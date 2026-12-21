package runner

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/xrchitron/berth/internal/config"
	"github.com/xrchitron/berth/internal/daemon"
	"github.com/xrchitron/berth/internal/gate"
	"github.com/xrchitron/berth/internal/jobkey"
	"github.com/xrchitron/berth/internal/platform"
)

const (
	ExitOK             = 0
	ExitError          = 1
	ExitUsage          = 2
	ExitWaitTimeout    = 75
	ExitMemoryStop     = 77
	ExitCommandTimeout = 124
	ExitNotFound       = 127
)

// ExecOptions configures a `berth run` / `berth exec` invocation.
type ExecOptions struct {
	Label        string
	AsLabel      string
	Class        string
	ExplicitGB   float64
	Priority     gate.Priority
	Source       string
	Wait         time.Duration
	Timeout      time.Duration
	MaxMemoryMB  int
	KeepChildren bool
	NoDaemon     bool
	Argv         []string
	Cwd          string
	Stdin        io.Reader
	Stdout       io.Writer
	Stderr       io.Writer
}

// AcquireOptions configures a `berth acquire` invocation.
type AcquireOptions struct {
	Label      string
	Class      string
	ExplicitGB float64
	TTL        time.Duration
	Wait       time.Duration
	Source     string
	Detached   bool
	NoDaemon   bool
	Stdout     io.Writer
	Stderr     io.Writer
}

// Exec schedules and runs a single command, measuring its process-tree physical footprint.
func Exec(cfg config.Config, opts ExecOptions) int {
	if len(opts.Argv) == 0 {
		return ExitUsage
	}
	if opts.Stdout == nil {
		opts.Stdout = os.Stdout
	}
	if opts.Stderr == nil {
		opts.Stderr = os.Stderr
	}
	if opts.Priority == "" {
		opts.Priority = gate.PriorityBackground
	}
	if opts.Wait <= 0 {
		opts.Wait = time.Duration(config.DefaultWaitSec) * time.Second
	}
	if opts.Cwd == "" {
		opts.Cwd, _ = os.Getwd()
	}

	key, normCmd := jobkey.Build(opts.Cwd, opts.AsLabel, opts.Argv)
	label := strings.TrimSpace(opts.Label)
	if label == "" {
		label = normCmd
	}
	sessionID := cfg.Session
	if sessionID == "" {
		sessionID = platform.DetectSession()
	}
	ceilingMB := resolveCeilingMB(cfg, opts.MaxMemoryMB)

	if opts.NoDaemon || cfg.NoDaemon {
		return execFallback(cfg, opts, label, key, normCmd, sessionID, ceilingMB)
	}

	client, err := daemon.DialOrStart(cfg.HomeDir)
	if err != nil {
		fmt.Fprintf(opts.Stderr, "berth: %v\n", err)
		return ExitError
	}
	defer client.Close()

	pid := os.Getpid()
	pidStart, _ := platform.PidStartTime(pid)

	if err := client.Write(daemon.ClientMsg{
		Type:          "admit",
		Mode:          gate.ModeExec,
		Label:         label,
		Key:           key,
		NormalizedCmd: normCmd,
		Class:         opts.Class,
		ExplicitGB:    opts.ExplicitGB,
		Priority:      opts.Priority,
		Source:        opts.Source,
		SessionID:     sessionID,
		PID:           pid,
		PIDStart:      pidStart,
		Policy:        cfg.Policy,
	}); err != nil {
		fmt.Fprintf(opts.Stderr, "berth: send admit: %v\n", err)
		return ExitError
	}

	msgCh, errCh := startClientReader(client)
	waitStart := time.Now()
	grant, code := waitForGrant(msgCh, errCh, cfg, opts.Wait, opts.Stderr)
	if code != 0 {
		return code
	}
	waitMs := time.Since(waitStart).Milliseconds()

	if grant.Inherited {
		fmt.Fprintf(opts.Stderr, "berth: %q runs under acquire %q; running: %s\n",
			label, grant.InheritedFrom, strings.Join(opts.Argv, " "))
	} else if grant.NonBlocking || opts.Class == config.ClassStack {
		fmt.Fprintf(opts.Stderr, "berth: %q started (non-blocking, est %s GB %s); running: %s\n",
			label, config.FormatGB(grant.EstimateMB), grant.EstimateSource, strings.Join(opts.Argv, " "))
	} else if grant.Forced {
		fmt.Fprintf(opts.Stderr, "berth: %q force-started with %s GB (%s); running: %s\n",
			label, config.FormatGB(grant.EstimateMB), grant.EstimateSource, strings.Join(opts.Argv, " "))
	} else {
		fmt.Fprintf(opts.Stderr, "berth: %q started with %s GB (%s); running: %s\n",
			label, config.FormatGB(grant.EstimateMB), grant.EstimateSource, strings.Join(opts.Argv, " "))
	}

	runStart := time.Now()
	result := runChildProcess(opts, ceilingMB, cfg.NiceDelta, msgCh, func(currentMB int) {
		_ = client.Write(daemon.ClientMsg{
			Type:      "usage",
			ID:        grant.ID,
			CurrentMB: currentMB,
		})
	})
	durationMs := time.Since(runStart).Milliseconds()

	_ = client.Write(daemon.ClientMsg{
		Type:       "done",
		ID:         grant.ID,
		PeakMB:     result.peakMB,
		WaitMs:     waitMs,
		DurationMs: durationMs,
		ExitCode:   result.exitCode,
		Outcome:    result.outcome,
	})
	// Wait briefly for daemon ack so samples.json and telemetry.jsonl flush before CLI exits.
	select {
	case <-msgCh:
	case <-time.After(500 * time.Millisecond):
	}
	return result.exitCode
}

// Acquire requests or renews a TTL-backed stack lease.
func Acquire(cfg config.Config, opts AcquireOptions) int {
	if opts.Stdout == nil {
		opts.Stdout = os.Stdout
	}
	if opts.Stderr == nil {
		opts.Stderr = os.Stderr
	}
	if opts.TTL <= 0 {
		opts.TTL = time.Duration(config.DefaultTTLSec) * time.Second
	}
	if opts.Wait <= 0 {
		opts.Wait = time.Duration(config.DefaultWaitSec) * time.Second
	}
	sessInfo := platform.DetectSessionInfo()
	sessionID := cfg.Session
	if sessionID == "" {
		sessionID = sessInfo.ID
	}
	var ownerPID int
	var ownerPIDStart string
	if !opts.Detached {
		ownerPID = sessInfo.OwnerPID
		ownerPIDStart = sessInfo.OwnerPIDStart
	}

	if opts.NoDaemon || cfg.NoDaemon {
		return acquireFallback(cfg, opts, sessionID, ownerPID, ownerPIDStart)
	}

	client, err := daemon.DialOrStart(cfg.HomeDir)
	if err != nil {
		fmt.Fprintf(opts.Stderr, "berth: %v\n", err)
		return ExitError
	}
	defer client.Close()

	if err := client.Write(daemon.ClientMsg{
		Type:       "admit",
		Mode:       gate.ModeAcquire,
		Label:      opts.Label,
		Class:      opts.Class,
		ExplicitGB: opts.ExplicitGB,
		Priority:   gate.PriorityBackground,
		Source:     opts.Source,
		SessionID:  sessionID,
		PID:        ownerPID,
		PIDStart:   ownerPIDStart,
		Detached:   opts.Detached,
		TTLSec:     int(opts.TTL.Seconds()),
	}); err != nil {
		fmt.Fprintf(opts.Stderr, "berth: send acquire: %v\n", err)
		return ExitError
	}

	msgCh, errCh := startClientReader(client)
	grant, code := waitForGrant(msgCh, errCh, cfg, opts.Wait, opts.Stderr)
	if code != 0 {
		return code
	}

	verb := "holds"
	if grant.Renewed {
		verb = "renewed"
	} else if grant.Forced {
		verb = "force-acquired"
	}
	fmt.Fprintf(opts.Stdout, "berth: %q %s stack lease (non-blocking) for %s%s. After stopping your stack: berth release --label %q\n",
		opts.Label, verb, gate.FormatDurationShort(opts.TTL),
		formatAcquireLifecycleNote(opts.Detached, ownerPID), opts.Label)
	return ExitOK
}

func formatAcquireLifecycleNote(detached bool, ownerPID int) string {
	if detached {
		return " (detached; TTL-only)"
	}
	if ownerPID > 0 {
		return fmt.Sprintf(" (auto-releases when session pid %d exits)", ownerPID)
	}
	return ""
}

// Release releases a named acquire lease.
func Release(cfg config.Config, label string, noDaemon bool, stdout, stderr io.Writer) int {
	if stdout == nil {
		stdout = os.Stdout
	}
	if stderr == nil {
		stderr = os.Stderr
	}
	if noDaemon || cfg.NoDaemon {
		return releaseFallback(cfg, label, stdout, stderr)
	}

	client, err := daemon.DialOrStart(cfg.HomeDir)
	if err != nil {
		fmt.Fprintf(stderr, "berth: %v\n", err)
		return ExitError
	}
	defer client.Close()

	resp, err := client.Send(daemon.ClientMsg{
		Type:  "release",
		Label: label,
	})
	if err != nil {
		fmt.Fprintf(stderr, "berth: release: %v\n", err)
		return ExitError
	}
	if resp.Type == "error" {
		fmt.Fprintf(stderr, "berth: %s\n", resp.Message)
		return ExitError
	}
	if resp.Released {
		fmt.Fprintf(stdout, "berth: released %q\n", label)
		return ExitOK
	}
	if resp.Remaining != "" {
		fmt.Fprintf(stderr, "berth: %q holds nothing (held by %s); not released\n", label, resp.Remaining)
		return ExitError
	}
	fmt.Fprintf(stdout, "berth: nothing is held; nothing to release\n")
	return ExitOK
}

func startClientReader(client *daemon.Client) (<-chan daemon.ServerMsg, <-chan error) {
	msgCh := make(chan daemon.ServerMsg, 8)
	errCh := make(chan error, 1)
	go func() {
		defer close(msgCh)
		for {
			msg, err := client.ReadWithTimeout(0)
			if err != nil {
				errCh <- err
				return
			}
			msgCh <- msg
		}
	}()
	return msgCh, errCh
}

func waitForGrant(msgCh <-chan daemon.ServerMsg, errCh <-chan error, cfg config.Config, maxWait time.Duration, stderr io.Writer) (daemon.ServerMsg, int) {
	start := time.Now()
	deadline := time.NewTimer(maxWait)
	defer deadline.Stop()

	poll := time.Duration(cfg.PollSec) * time.Second
	if poll <= 0 {
		poll = 60 * time.Second
	}
	progressTicker := time.NewTicker(poll)
	defer progressTicker.Stop()

	lastReason := "scheduler"
	printedInitial := false

	for {
		select {
		case msg, ok := <-msgCh:
			if !ok {
				select {
				case err := <-errCh:
					fmt.Fprintf(stderr, "berth: daemon connection closed: %v\n", err)
				default:
					fmt.Fprintf(stderr, "berth: daemon connection closed\n")
				}
				return daemon.ServerMsg{}, ExitError
			}
			switch msg.Type {
			case "grant":
				return msg, 0
			case "wait":
				if msg.Reason != "" {
					lastReason = msg.Reason
				}
				if !printedInitial {
					left := time.Until(start.Add(maxWait))
					if left < 0 {
						left = 0
					}
					fmt.Fprintf(stderr, "berth: waiting on %s; giving up in %s\n", lastReason, gate.FormatDurationShort(left))
					printedInitial = true
				}
			case "error":
				fmt.Fprintf(stderr, "berth: %s\n", msg.Message)
				return daemon.ServerMsg{}, ExitError
			}
		case <-progressTicker.C:
			left := time.Until(start.Add(maxWait))
			if left < 0 {
				left = 0
			}
			fmt.Fprintf(stderr, "berth: waiting on %s; giving up in %s\n", lastReason, gate.FormatDurationShort(left))
			printedInitial = true
		case <-deadline.C:
			fmt.Fprintf(stderr, "berth: gave up after %s waiting on %s\n", gate.FormatDurationShort(time.Since(start)), lastReason)
			return daemon.ServerMsg{}, ExitWaitTimeout
		}
	}
}

type childRunResult struct {
	exitCode int
	peakMB   int
	outcome  string
}

type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}

func runChildProcess(opts ExecOptions, ceilingMB int, niceDelta int, srvMsgCh <-chan daemon.ServerMsg, onUsage func(currentMB int)) childRunResult {
	safeStderr := &syncWriter{w: opts.Stderr}
	cmd := exec.Command(opts.Argv[0], opts.Argv[1:]...)
	cmd.Dir = opts.Cwd
	cmd.Stdin = opts.Stdin
	cmd.Stdout = opts.Stdout
	cmd.Stderr = safeStderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	if err := cmd.Start(); err != nil {
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
			fmt.Fprintf(safeStderr, "berth: command not found: %s\n", opts.Argv[0])
			return childRunResult{exitCode: ExitNotFound, outcome: "failed"}
		}
		fmt.Fprintf(safeStderr, "berth: start %s: %v\n", opts.Argv[0], err)
		return childRunResult{exitCode: ExitError, outcome: "failed"}
	}

	childPID := cmd.Process.Pid
	if opts.Priority == gate.PriorityBackground && niceDelta > 0 {
		_ = platform.ApplyBackgroundPriority(childPID, niceDelta)
	}

	sigCh := make(chan os.Signal, 4)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(sigCh)

	waitDone := make(chan error, 1)
	go func() {
		waitDone <- cmd.Wait()
	}()

	sampleTicker := time.NewTicker(500 * time.Millisecond)
	defer sampleTicker.Stop()
	usageTicker := time.NewTicker(2 * time.Second)
	defer usageTicker.Stop()

	var timeoutCh <-chan time.Time
	if opts.Timeout > 0 {
		t := time.NewTimer(opts.Timeout)
		defer t.Stop()
		timeoutCh = t.C
	}

	var peakBytes uint64
	var latestMB int
	sigintCount := 0
	forcedCode := 0
	forcedOutcome := ""

	sampleNow := func() {
		sm, err := platform.ProcessTreeFootprint(childPID)
		if err != nil {
			return
		}
		if sm.CurrentBytes > peakBytes {
			peakBytes = sm.CurrentBytes
		}
		if sm.LifetimeMaxBytes > peakBytes {
			peakBytes = sm.LifetimeMaxBytes
		}
		latestMB = int(sm.CurrentBytes / (1024 * 1024))
	}

	// Take an initial sample quickly so short commands still get measured when possible.
	sampleNow()

	stopTree := func() {
		if opts.KeepChildren {
			_ = cmd.Process.Signal(syscall.SIGTERM)
			return
		}
		platform.TerminateProcessTree(childPID, childPID, 3*time.Second)
	}

	var waitErr error
loop:
	for {
		select {
		case waitErr = <-waitDone:
			break loop

		case <-sampleTicker.C:
			sampleNow()
			if ceilingMB > 0 && latestMB > ceilingMB && forcedCode == 0 {
				fmt.Fprintf(safeStderr, "berth: memory ceiling exceeded (%d MB > %d MB); stopping process tree\n", latestMB, ceilingMB)
				forcedCode = ExitMemoryStop
				forcedOutcome = "ceiling"
				stopTree()
			}

		case <-usageTicker.C:
			if onUsage != nil && latestMB > 0 {
				onUsage(latestMB)
			}

		case <-timeoutCh:
			if forcedCode == 0 {
				fmt.Fprintf(safeStderr, "berth: command timed out after %s; stopping process tree\n", opts.Timeout)
				forcedCode = ExitCommandTimeout
				forcedOutcome = "timeout"
				stopTree()
			}

		case msg, ok := <-srvMsgCh:
			if ok && msg.Type == "stop" && forcedCode == 0 {
				fmt.Fprintf(safeStderr, "berth: stopped by daemon (%s)\n", msg.Reason)
				forcedCode = ExitMemoryStop
				forcedOutcome = "machine"
				stopTree()
			}

		case sig := <-sigCh:
			if sig == syscall.SIGINT && sigintCount == 0 {
				sigintCount++
				// Forward first Ctrl-C cleanly to child process group.
				_ = unix.Kill(-childPID, unix.SIGINT)
			} else {
				stopTree()
			}
		}
	}

	peakMB := int(peakBytes / (1024 * 1024))
	if peakBytes > 0 && peakMB == 0 {
		peakMB = 1
	}

	if forcedCode != 0 {
		return childRunResult{
			exitCode: forcedCode,
			peakMB:   peakMB,
			outcome:  forcedOutcome,
		}
	}

	code := exitCodeFromError(waitErr)
	outcome := "ok"
	if code != 0 {
		outcome = "failed"
	}
	return childRunResult{
		exitCode: code,
		peakMB:   peakMB,
		outcome:  outcome,
	}
}

func exitCodeFromError(err error) int {
	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		if ws, ok := exitErr.Sys().(syscall.WaitStatus); ok {
			if ws.Signaled() {
				return 128 + int(ws.Signal())
			}
			return ws.ExitStatus()
		}
		return exitErr.ExitCode()
	}
	return ExitError
}

func resolveCeilingMB(cfg config.Config, explicitMaxMB int) int {
	if explicitMaxMB > 0 {
		return explicitMaxMB
	}
	if cfg.JobCeilingFraction > 0 {
		total := platform.TotalRAMBytes()
		if total > 0 {
			return int((float64(total) * cfg.JobCeilingFraction) / (1024 * 1024))
		}
	}
	return 0
}
