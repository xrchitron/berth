package runner

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/xrchitron/berth/internal/config"
	"github.com/xrchitron/berth/internal/daemon"
	"github.com/xrchitron/berth/internal/gate"
	"github.com/xrchitron/berth/internal/platform"
	"github.com/xrchitron/berth/internal/store"
	"github.com/xrchitron/berth/internal/version"
)

type fallbackHoldersFile struct {
	Version int           `json:"version"`
	Holders []gate.Holder `json:"holders"`
}

func fallbackLockPath(home string) string    { return filepath.Join(home, "fallback.lock") }
func fallbackHoldersPath(home string) string { return filepath.Join(home, "fallback_holders.json") }

func withFallbackLock(home string, fn func() error) error {
	fl, err := platform.OpenFileLock(fallbackLockPath(home))
	if err != nil {
		return err
	}
	defer fl.Close()
	if err := fl.Lock(); err != nil {
		return err
	}
	fl.TouchProgress()
	defer fl.TouchProgress()
	return fn()
}

func withFallbackLockTimeout(home string, timeout time.Duration, fn func() error) error {
	fl, err := platform.OpenFileLock(fallbackLockPath(home))
	if err != nil {
		return err
	}
	defer fl.Close()

	now := time.Now()
	idleDeadline := now.Add(timeout)
	hardDeadline := now.Add(max(10*timeout, 5*time.Second))
	lastProgress := fl.ReadProgress()

	for {
		locked, err := fl.TryLock()
		if err != nil {
			return err
		}
		if locked {
			fl.TouchProgress()
			defer fl.TouchProgress()
			return fn()
		}
		if cur := fl.ReadProgress(); cur != lastProgress {
			lastProgress = cur
			nextIdle := time.Now().Add(timeout)
			if hardDeadline.Before(nextIdle) {
				nextIdle = hardDeadline
			}
			idleDeadline = nextIdle
		}
		if !time.Now().Before(idleDeadline) {
			return errors.New("fallback lock timeout")
		}
		sleep := 5 * time.Millisecond
		if rem := time.Until(idleDeadline); rem < sleep {
			sleep = rem
		}
		if sleep > 0 {
			time.Sleep(sleep)
		}
	}
}

func loadFallbackScheduler(cfg config.Config, st *store.Store, now time.Time) (*gate.Scheduler, bool, error) {
	sched := gate.NewScheduler(cfg)
	prunedLeases := false
	if leases, err := st.LoadLiveLeases(now); err == nil {
		sched.RestoreLeases(leases, now)
		if _, deadLeases := sched.PruneDeadHolders(platform.IsProcessAlive); deadLeases {
			prunedLeases = true
		}
	}
	raw, err := os.ReadFile(fallbackHoldersPath(cfg.HomeDir))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return sched, prunedLeases, nil
		}
		return nil, false, err
	}
	var fh fallbackHoldersFile
	if err := json.Unmarshal(raw, &fh); err != nil {
		return sched, prunedLeases, nil
	}
	for _, h := range fh.Holders {
		if h.Mode != gate.ModeExec {
			continue
		}
		if h.PID > 0 && !platform.IsProcessAlive(h.PID, h.PIDStart) {
			continue
		}
		// Re-inject live exec holders directly via RestoreHolders.
		sched.RestoreExecHolder(h)
	}
	return sched, prunedLeases, nil
}

func saveFallbackHolders(home string, sched *gate.Scheduler, st *store.Store, now time.Time) error {
	if err := st.SaveLeases(sched.ExportLeases(now)); err != nil {
		return err
	}
	var execHolders []gate.Holder
	for _, h := range sched.Holders() {
		if h.Mode == gate.ModeExec {
			execHolders = append(execHolders, h)
		}
	}
	if execHolders == nil {
		execHolders = []gate.Holder{}
	}
	data, err := json.MarshalIndent(fallbackHoldersFile{Version: 1, Holders: execHolders}, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(home, ".tmp-fb-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	_ = tmp.Chmod(0o600)
	_, wErr := tmp.Write(append(data, '\n'))
	sErr := tmp.Sync()
	cErr := tmp.Close()
	if wErr != nil || sErr != nil || cErr != nil {
		_ = os.Remove(tmpName)
		if wErr != nil {
			return wErr
		}
		if sErr != nil {
			return sErr
		}
		return cErr
	}
	return os.Rename(tmpName, fallbackHoldersPath(home))
}

func execFallback(cfg config.Config, opts ExecOptions, label, key, normCmd, sessionID string, ceilingMB int) int {
	st, err := store.Open(cfg.HomeDir, cfg.SampleKeep, cfg.SampleDecayDays)
	if err != nil {
		fmt.Fprintf(opts.Stderr, "berth: %v\n", err)
		return ExitError
	}

	pid := os.Getpid()
	pidStart, _ := platform.PidStartTime(pid)
	waitStart := time.Now()
	deadline := waitStart.Add(opts.Wait)

	var grantedHolder gate.Holder
	var inherited bool
	var est store.EstimateResult
	var pressureAtStart platform.PressureLevel

	for {
		metrics, err := platform.ReadMemoryMetrics()
		if err != nil {
			fmt.Fprintf(opts.Stderr, "berth: read memory metrics: %v\n", err)
			return ExitError
		}
		effCfg := cfg.WithResolvedDefaults(metrics.EffectiveTotalBytes())
		now := time.Now().UTC()

		var dec gate.Decision
		lockErr := withFallbackLock(cfg.HomeDir, func() error {
			sched, prunedLeases, err := loadFallbackScheduler(effCfg, st, now)
			if err != nil {
				return err
			}
			est = st.Estimate(store.EstimateRequest{
				Key:          key,
				Label:        normCmd,
				Class:        opts.Class,
				ExplicitGB:   opts.ExplicitGB,
				Policy:       cfg.Policy,
				MinSamples:   cfg.MinSamples,
				SafetyMargin: cfg.P90SafetyMargin,
			}, now)
			dec = sched.TryAdmitOrEnqueue(gate.Request{
				Token:          1,
				Mode:           gate.ModeExec,
				Class:          opts.Class,
				Label:          label,
				Key:            key,
				EstimateMB:     est.EstimateMB,
				EstimateSource: est.Source,
				Priority:       opts.Priority,
				Source:         opts.Source,
				SessionID:      sessionID,
				PID:            pid,
				PIDStart:       pidStart,
				AvgDurationMs:  est.AvgDurationMs,
				QueuedAt:       now,
			}, metrics, now)
			if dec.Granted {
				return saveFallbackHolders(cfg.HomeDir, sched, st, now)
			}
			if prunedLeases {
				return st.SaveLeases(sched.ExportLeases(now))
			}
			return nil
		})
		if lockErr != nil {
			fmt.Fprintf(opts.Stderr, "berth: fallback lock: %v\n", lockErr)
			return ExitError
		}

		if dec.Granted {
			grantedHolder = dec.Holder
			inherited = dec.Inherited
			pressureAtStart = metrics.Pressure
			break
		}

		left := time.Until(deadline)
		if left <= 0 {
			fmt.Fprintf(opts.Stderr, "berth: gave up after %s waiting on %s\n", gate.FormatDurationShort(time.Since(waitStart)), dec.Reason)
			return ExitWaitTimeout
		}
		fmt.Fprintf(opts.Stderr, "berth: waiting on %s; giving up in %s\n", dec.Reason, gate.FormatDurationShort(left))
		nap := dec.RetryAfter
		if nap <= 0 || nap > 2*time.Second {
			nap = time.Second
		}
		if nap > left {
			nap = left
		}
		time.Sleep(nap)
	}

	waitMs := time.Since(waitStart).Milliseconds()
	if inherited {
		fmt.Fprintf(opts.Stderr, "berth: %q runs under acquire %q; running: %s\n",
			label, grantedHolder.InheritedFrom, strings.Join(opts.Argv, " "))
	} else if grantedHolder.IsNonBlocking() {
		fmt.Fprintf(opts.Stderr, "berth: %q started (non-blocking, est %s GB %s); running: %s\n",
			label, config.FormatGB(grantedHolder.EstimateMB), est.Source, strings.Join(opts.Argv, " "))
	} else {
		fmt.Fprintf(opts.Stderr, "berth: %q started with %s GB (%s); running: %s\n",
			label, config.FormatGB(grantedHolder.EstimateMB), est.Source, strings.Join(opts.Argv, " "))
	}

	runStart := time.Now()
	result := runChildProcess(opts, ceilingMB, cfg.NiceDelta, nil, nil)
	durationMs := time.Since(runStart).Milliseconds()

	endMetrics, _ := platform.ReadMemoryMetrics()
	now := time.Now().UTC()
	_ = withFallbackLock(cfg.HomeDir, func() error {
		sched, _, err := loadFallbackScheduler(cfg, st, now)
		if err != nil {
			return err
		}
		sched.ReleaseHolder(grantedHolder.ID)
		_ = saveFallbackHolders(cfg.HomeDir, sched, st, now)

		if result.peakMB > 0 && key != "" {
			if st.RecordSample(key, normCmd, store.Sample{
				Timestamp:  now,
				PeakMB:     result.peakMB,
				DurationMs: durationMs,
				Outcome:    result.outcome,
			}) {
				_ = st.SaveSamples()
			}
		}
		_ = st.AppendTelemetry(store.TelemetryEntry{
			Timestamp:         now,
			Label:             label,
			Key:               key,
			Class:             opts.Class,
			Policy:            cfg.Policy,
			EstimateMB:        est.EstimateMB,
			EstimateSource:    est.Source,
			LearnedEstimateMB: est.LearnedMB,
			StaticEstimateMB:  est.StaticMB,
			PeakMB:            result.peakMB,
			WaitMs:            waitMs,
			DurationMs:        durationMs,
			ExitCode:          result.exitCode,
			Outcome:           result.outcome,
			Inherited:         inherited,
			PressureAtStart:   string(pressureAtStart),
			PressureAtEnd:     string(endMetrics.Pressure),
		})
		return nil
	})
	return result.exitCode
}

func acquireFallback(cfg config.Config, opts AcquireOptions, sessionID string, ownerPID int, ownerPIDStart string) int {
	st, err := store.Open(cfg.HomeDir, cfg.SampleKeep, cfg.SampleDecayDays)
	if err != nil {
		fmt.Fprintf(opts.Stderr, "berth: %v\n", err)
		return ExitError
	}
	waitStart := time.Now()
	deadline := waitStart.Add(opts.Wait)

	for {
		metrics, err := platform.ReadMemoryMetrics()
		if err != nil {
			fmt.Fprintf(opts.Stderr, "berth: read memory metrics: %v\n", err)
			return ExitError
		}
		effCfg := cfg.WithResolvedDefaults(metrics.EffectiveTotalBytes())
		now := time.Now().UTC()

		var dec gate.Decision
		lockErr := withFallbackLock(cfg.HomeDir, func() error {
			sched, prunedLeases, err := loadFallbackScheduler(effCfg, st, now)
			if err != nil {
				return err
			}
			dec = sched.TryAdmitOrEnqueue(gate.Request{
				Token:          1,
				Mode:           gate.ModeAcquire,
				Class:          opts.Class,
				Label:          opts.Label,
				EstimateMB:     0,
				EstimateSource: "non-blocking",
				Priority:       gate.PriorityBackground,
				Source:         opts.Source,
				SessionID:      sessionID,
				PID:            ownerPID,
				PIDStart:       ownerPIDStart,
				Detached:       opts.Detached,
				TTL:            opts.TTL,
				QueuedAt:       now,
			}, metrics, now)
			if dec.Granted {
				return saveFallbackHolders(cfg.HomeDir, sched, st, now)
			}
			if prunedLeases {
				return st.SaveLeases(sched.ExportLeases(now))
			}
			return nil
		})
		if lockErr != nil {
			fmt.Fprintf(opts.Stderr, "berth: fallback lock: %v\n", lockErr)
			return ExitError
		}
		if dec.Granted {
			verb := "holds"
			if dec.Renewed {
				verb = "renewed"
			}
			fmt.Fprintf(opts.Stdout, "berth: %q %s stack lease (non-blocking) for %s%s. After stopping your stack: berth release --label %q\n",
				opts.Label, verb, gate.FormatDurationShort(opts.TTL),
				formatAcquireLifecycleNote(opts.Detached, ownerPID), opts.Label)
			return ExitOK
		}
		left := time.Until(deadline)
		if left <= 0 {
			fmt.Fprintf(opts.Stderr, "berth: gave up after %s waiting on %s\n", gate.FormatDurationShort(time.Since(waitStart)), dec.Reason)
			return ExitWaitTimeout
		}
		time.Sleep(min(time.Second, left))
	}
}

func releaseFallback(cfg config.Config, label string, stdout, stderr io.Writer) int {
	st, err := store.Open(cfg.HomeDir, cfg.SampleKeep, cfg.SampleDecayDays)
	if err != nil {
		fmt.Fprintf(stderr, "berth: %v\n", err)
		return ExitError
	}
	now := time.Now().UTC()
	var released bool
	var remaining string
	if err := withFallbackLock(cfg.HomeDir, func() error {
		sched, prunedLeases, err := loadFallbackScheduler(cfg, st, now)
		if err != nil {
			return err
		}
		released, remaining = sched.ReleaseLeaseByLabel(label, now)
		if released || prunedLeases {
			return saveFallbackHolders(cfg.HomeDir, sched, st, now)
		}
		return nil
	}); err != nil {
		fmt.Fprintf(stderr, "berth: fallback lock: %v\n", err)
		return ExitError
	}
	if released {
		fmt.Fprintf(stdout, "berth: released %q\n", label)
		return ExitOK
	}
	if remaining != "" {
		fmt.Fprintf(stderr, "berth: %q holds nothing (held by %s); not released\n", label, remaining)
		return ExitError
	}
	fmt.Fprintf(stdout, "berth: nothing is held; nothing to release\n")
	return ExitOK
}

// StatusFallback builds a StatusResponse directly from files without connecting to a daemon.
func StatusFallback(cfg config.Config) (*daemon.StatusResponse, error) {
	st, err := store.Open(cfg.HomeDir, cfg.SampleKeep, cfg.SampleDecayDays)
	if err != nil {
		return nil, err
	}
	metrics, _ := platform.ReadMemoryMetrics()
	cfg = cfg.WithResolvedDefaults(metrics.EffectiveTotalBytes())
	now := time.Now().UTC()
	var resp *daemon.StatusResponse
	err = withFallbackLock(cfg.HomeDir, func() error {
		sched, prunedLeases, err := loadFallbackScheduler(cfg, st, now)
		if err != nil {
			return err
		}
		expired := sched.PruneExpired(now)
		if expired || prunedLeases {
			_ = st.SaveLeases(sched.ExportLeases(now))
		}
		heldMB := sched.HeldMBAt(now)
		budgetMB := sched.EffectiveBudgetMB(metrics)
		rem := budgetMB - heldMB
		if rem < 0 {
			rem = 0
		}
		running := []daemon.HolderView{}
		leases := []daemon.LeaseView{}
		for _, h := range sched.Holders() {
			if h.Mode == gate.ModeAcquire {
				expIn := int(h.ExpiresAt.Sub(now).Seconds())
				if expIn < 0 {
					expIn = 0
				}
				leases = append(leases, daemon.LeaseView{
					ID:           h.ID,
					Label:        h.Label,
					Source:       h.Source,
					WeightMB:     h.EffectiveMB(),
					SessionID:    h.SessionID,
					OwnerPID:     h.PID,
					Detached:     h.Detached,
					Since:        h.Since,
					ExpiresAt:    h.ExpiresAt,
					HeldSec:      int(now.Sub(h.Since).Seconds()),
					ExpiresInSec: expIn,
					Shadow:       h.Shadow,
					Forced:       h.Forced,
					NonBlocking:  h.IsNonBlocking(),
				})
			} else {
				running = append(running, daemon.HolderView{
					ID:             h.ID,
					Label:          h.Label,
					Key:            h.Key,
					Source:         h.Source,
					Priority:       h.Priority,
					EstimateMB:     h.EstimateMB,
					CurrentMB:      h.CurrentMB,
					EstimateSource: h.EstimateSource,
					PID:            h.PID,
					Since:          h.Since,
					ElapsedSec:     int(now.Sub(h.Since).Seconds()),
					InheritedFrom:  h.InheritedFrom,
					Forced:         h.Forced,
					NonBlocking:    h.IsNonBlocking(),
				})
			}
		}
		var cpuPctPtr *int
		if metrics.CPUSupported {
			v := metrics.CPUPct
			cpuPctPtr = &v
		}
		resp = &daemon.StatusResponse{
			DaemonVersion: version.Current(),
			Mode:          "fallback",
			Policy:        cfg.Policy,
			BudgetMB:      budgetMB,
			HeldMB:        heldMB,
			RemainingMB:   rem,
			MinFreePct:    cfg.MinFreePct,
			SettleSec:     cfg.SettleSec,
			MaxCPUPct:     cfg.MaxCPUPct,
			CPUPct:        cpuPctPtr,
			CPUs:          metrics.CPUs,
			Memory:        metrics,
			Running:       running,
			Leases:        leases,
			Waiting:       []gate.WaiterSnapshot{},
		}
		return nil
	})
	return resp, err
}
