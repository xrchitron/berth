package runner

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/xrchitron/berth/internal/config"
	"github.com/xrchitron/berth/internal/daemon"
	"github.com/xrchitron/berth/internal/gate"
	"github.com/xrchitron/berth/internal/jobkey"
	"github.com/xrchitron/berth/internal/platform"
	"github.com/xrchitron/berth/internal/store"
)

const (
	observeDaemonTimeout       = 200 * time.Millisecond
	observeFallbackLockTimeout = 600 * time.Millisecond
)

// ObserveOptions configures a non-blocking Shadow Mode `berth observe` run.
type ObserveOptions struct {
	Label            string
	AsLabel          string
	Class            string
	ExplicitGB       float64
	Source           string
	HeavyRunWaitMs   int64
	HeavyRunWeightGB float64
	Argv             []string
	Cwd              string
	Stdin            io.Reader
	Stdout           io.Writer
	Stderr           io.Writer
}

type observeDecision struct {
	estimateMB     int
	estimateSource string
	wouldAdmit     bool
	waitReason     string
}

// Observe executes opts.Argv directly without gating or blocking, sampling process-tree
// physical footprint every 500ms and recording real peak + counterfactual telemetry.
// Any daemon or storage failure is strictly fail-open so the observed command's stdio
// and exit code are never altered.
func Observe(cfg config.Config, opts ObserveOptions) int {
	if len(opts.Argv) == 0 {
		return ExitUsage
	}
	if opts.Stdout == nil {
		opts.Stdout = os.Stdout
	}
	if opts.Stderr == nil {
		opts.Stderr = os.Stderr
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

	// Step 1: Query counterfactual admission (200ms budget, fail-open).
	dec := queryObserveCounterfactual(cfg, label, key, normCmd, sessionID, opts)

	pressureStart := readPressureSafe()

	// Step 2: Execute command directly with full stdio pass-through and 500ms footprint sampling.
	runStart := time.Now()
	result := runObservedProcess(opts)
	durationMs := time.Since(runStart).Milliseconds()

	pressureEnd := readPressureSafe()

	// Step 3: Record real peak sample + shadow counterfactual entry (fail-open).
	heavyWeightMB := resolveHeavyRunWeightMB(opts.HeavyRunWeightGB, opts.Class)
	entry := store.ShadowEntry{
		Timestamp:           time.Now().UTC(),
		Label:               label,
		Key:                 key,
		Class:               opts.Class,
		HeavyRunWeightMB:    heavyWeightMB,
		HeavyRunWaitMs:      opts.HeavyRunWaitMs,
		BerthEstimateMB:     dec.estimateMB,
		BerthEstimateSource: dec.estimateSource,
		BerthWouldAdmit:     dec.wouldAdmit,
		BerthWaitReason:     dec.waitReason,
		PeakMB:              result.peakMB,
		DurationMs:          durationMs,
		Outcome:             result.outcome,
		PressureAtStart:     pressureStart,
		PressureAtEnd:       pressureEnd,
	}
	recordObserveResult(cfg, key, normCmd, result, durationMs, entry)

	return result.exitCode
}

// ObserveShadowAcquire sends a non-blocking shadow lease acquire event (200ms timeout, fail-open).
func ObserveShadowAcquire(cfg config.Config, label, class string, explicitGB float64, ttl time.Duration, source string) {
	if label == "" {
		return
	}
	sessInfo := platform.DetectSessionInfo()
	sessionID := cfg.Session
	if sessionID == "" {
		sessionID = sessInfo.ID
	}
	if ttl <= 0 {
		ttl = time.Duration(config.DefaultTTLSec) * time.Second
	}
	if client, err := daemon.DialTimeout(cfg.HomeDir, observeDaemonTimeout); err == nil {
		defer client.Close()
		if err := client.Write(daemon.ClientMsg{
			Type:       "shadow_acquire",
			Label:      label,
			Class:      class,
			ExplicitGB: explicitGB,
			Source:     source,
			SessionID:  sessionID,
			PID:        sessInfo.OwnerPID,
			PIDStart:   sessInfo.OwnerPIDStart,
			TTLSec:     int(ttl.Seconds()),
		}); err == nil {
			if resp, err := client.ReadWithTimeout(observeDaemonTimeout); err == nil && resp.Type == "ok" {
				return
			}
		}
	}

	// Daemon idle/unreachable: persist shadow lease directly in leases.json (fail-open).
	_ = withFallbackLockTimeout(cfg.HomeDir, observeFallbackLockTimeout, func() error {
		st, err := store.Open(cfg.HomeDir, cfg.SampleKeep, cfg.SampleDecayDays)
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		sched := gate.NewScheduler(cfg)
		if live, err := st.LoadLiveLeases(now); err == nil && len(live) > 0 {
			sched.RestoreLeases(live, now)
			sched.PruneDeadHolders(platform.IsProcessAlive)
		}
		est := st.Estimate(store.EstimateRequest{
			Label:      label,
			Class:      class,
			ExplicitGB: explicitGB,
			Policy:     config.PolicyStatic,
		}, now)
		sched.UpsertShadowLease(gate.Request{
			Mode:           gate.ModeAcquire,
			Label:          label,
			EstimateMB:     est.EstimateMB,
			EstimateSource: est.Source,
			Source:         source,
			SessionID:      sessionID,
			PID:            sessInfo.OwnerPID,
			PIDStart:       sessInfo.OwnerPIDStart,
			TTL:            ttl,
		}, now)
		return st.SaveLeases(sched.ExportLeases(now))
	})
}

// ObserveShadowRelease sends a non-blocking shadow lease release event (200ms timeout, fail-open).
func ObserveShadowRelease(cfg config.Config, label string) {
	if label == "" {
		return
	}
	if client, err := daemon.DialTimeout(cfg.HomeDir, observeDaemonTimeout); err == nil {
		defer client.Close()
		if err := client.Write(daemon.ClientMsg{
			Type:  "shadow_release",
			Label: label,
		}); err == nil {
			if resp, err := client.ReadWithTimeout(observeDaemonTimeout); err == nil && resp.Type == "ok" {
				return
			}
		}
	}

	// Daemon idle/unreachable: remove shadow lease directly from leases.json (fail-open).
	_ = withFallbackLockTimeout(cfg.HomeDir, observeFallbackLockTimeout, func() error {
		st, err := store.Open(cfg.HomeDir, cfg.SampleKeep, cfg.SampleDecayDays)
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		sched := gate.NewScheduler(cfg)
		if live, err := st.LoadLiveLeases(now); err == nil && len(live) > 0 {
			sched.RestoreLeases(live, now)
		}
		if sched.ReleaseShadowLease(label, now) {
			return st.SaveLeases(sched.ExportLeases(now))
		}
		return nil
	})
}

func queryObserveCounterfactual(cfg config.Config, label, key, normCmd, sessionID string, opts ObserveOptions) observeDecision {
	// Fast path: query live daemon with 200ms timeout.
	if client, err := daemon.DialTimeout(cfg.HomeDir, observeDaemonTimeout); err == nil {
		defer client.Close()
		writeErr := client.Write(daemon.ClientMsg{
			Type:          "observe_query",
			Label:         label,
			Key:           key,
			NormalizedCmd: normCmd,
			Class:         opts.Class,
			ExplicitGB:    opts.ExplicitGB,
			Priority:      gate.PriorityBackground,
			Source:        opts.Source,
			SessionID:     sessionID,
		})
		if writeErr == nil {
			if resp, err := client.ReadWithTimeout(observeDaemonTimeout); err == nil && resp.Type == "observe_resp" {
				return observeDecision{
					estimateMB:     resp.EstimateMB,
					estimateSource: resp.EstimateSource,
					wouldAdmit:     resp.WouldAdmit,
					waitReason:     resp.Reason,
				}
			}
		}
	}

	// Fallback when daemon is idle/unreachable: evaluate locally against store + live metrics (fail-open).
	now := time.Now().UTC()
	estMB := resolveHeavyRunWeightMB(opts.ExplicitGB, opts.Class)
	estSrc := "default"
	if opts.ExplicitGB > 0 {
		estSrc = "explicit-gb"
	} else if opts.Class != "" {
		estSrc = "class"
	}

	sched := gate.NewScheduler(cfg)
	if st, err := store.Open(cfg.HomeDir, cfg.SampleKeep, cfg.SampleDecayDays); err == nil {
		est := st.Estimate(store.EstimateRequest{
			Key:          key,
			Label:        normCmd,
			Class:        opts.Class,
			ExplicitGB:   opts.ExplicitGB,
			Policy:       cfg.Policy,
			MinSamples:   cfg.MinSamples,
			SafetyMargin: cfg.P90SafetyMargin,
		}, now)
		estMB = est.EstimateMB
		estSrc = est.Source
		if liveLeases, err := st.LoadLiveLeases(now); err == nil && len(liveLeases) > 0 {
			sched.RestoreLeases(liveLeases, now)
			sched.PruneDeadHolders(platform.IsProcessAlive)
		}
	}

	wouldAdmit := true
	waitReason := ""
	if metrics, err := platform.ReadMemoryMetrics(); err == nil {
		wouldAdmit, waitReason = sched.SimulateAdmit(gate.Request{
			Mode:       gate.ModeExec,
			Label:      label,
			Key:        key,
			EstimateMB: estMB,
			Priority:   gate.PriorityBackground,
			SessionID:  sessionID,
		}, metrics, now)
	}

	return observeDecision{
		estimateMB:     estMB,
		estimateSource: estSrc,
		wouldAdmit:     wouldAdmit,
		waitReason:     waitReason,
	}
}

func recordObserveResult(cfg config.Config, key, normCmd string, result childRunResult, durationMs int64, entry store.ShadowEntry) {
	// Prefer live daemon so in-memory sample cache and files stay coherent.
	if client, err := daemon.DialTimeout(cfg.HomeDir, observeDaemonTimeout); err == nil {
		defer client.Close()
		if err := client.Write(daemon.ClientMsg{
			Type:          "observe_record",
			Key:           key,
			NormalizedCmd: normCmd,
			PeakMB:        result.peakMB,
			DurationMs:    durationMs,
			Outcome:       result.outcome,
			ShadowEntry:   &entry,
		}); err == nil {
			if resp, err := client.ReadWithTimeout(observeDaemonTimeout); err == nil && resp.Type == "ok" {
				return
			}
		}
	}

	// Daemon not running: persist directly to BERTH_HOME under bounded fallback lock (fail-open).
	_ = withFallbackLockTimeout(cfg.HomeDir, observeFallbackLockTimeout, func() error {
		st, err := store.Open(cfg.HomeDir, cfg.SampleKeep, cfg.SampleDecayDays)
		if err != nil {
			return err
		}
		if result.peakMB > 0 && key != "" {
			if st.RecordSample(key, normCmd, store.Sample{
				Timestamp:  entry.Timestamp,
				PeakMB:     result.peakMB,
				DurationMs: durationMs,
				Outcome:    result.outcome,
			}) {
				_ = st.SaveSamples()
			}
		}
		return st.AppendShadow(entry)
	})
}

func runObservedProcess(opts ObserveOptions) childRunResult {
	cmd := exec.Command(opts.Argv[0], opts.Argv[1:]...)
	cmd.Dir = opts.Cwd
	cmd.Stdin = opts.Stdin
	cmd.Stdout = opts.Stdout
	cmd.Stderr = opts.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	if err := cmd.Start(); err != nil {
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
			fmt.Fprintf(opts.Stderr, "berth observe: command not found: %s\n", opts.Argv[0])
			return childRunResult{exitCode: ExitNotFound, outcome: "failed"}
		}
		fmt.Fprintf(opts.Stderr, "berth observe: start %s: %v\n", opts.Argv[0], err)
		return childRunResult{exitCode: ExitError, outcome: "failed"}
	}

	childPID := cmd.Process.Pid

	sigCh := make(chan os.Signal, 4)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(sigCh)

	waitDone := make(chan error, 1)
	go func() {
		waitDone <- cmd.Wait()
	}()

	sampleTicker := time.NewTicker(500 * time.Millisecond)
	defer sampleTicker.Stop()

	var peakBytes uint64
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
	}
	sampleNow()

	var waitErr error
loop:
	for {
		select {
		case waitErr = <-waitDone:
			break loop
		case <-sampleTicker.C:
			sampleNow()
		case sig := <-sigCh:
			if s, ok := sig.(syscall.Signal); ok {
				_ = unix.Kill(-childPID, s)
			}
		}
	}

	peakMB := int(peakBytes / (1024 * 1024))
	if peakBytes > 0 && peakMB == 0 {
		peakMB = 1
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

func resolveHeavyRunWeightMB(explicitGB float64, class string) int {
	if explicitGB > 0 {
		return config.GBToMB(explicitGB)
	}
	if class != "" {
		if w, ok := config.ClassWeightMB(class); ok {
			return w
		}
	}
	w, _ := config.ClassWeightMB(config.DefaultClass)
	return w
}

func readPressureSafe() string {
	m, err := platform.ReadMemoryMetrics()
	if err != nil {
		return ""
	}
	return string(m.Pressure)
}
