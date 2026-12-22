package gate_test

import (
	"strings"
	"testing"
	"time"

	"github.com/xrchitron/berth/internal/config"
	"github.com/xrchitron/berth/internal/gate"
	"github.com/xrchitron/berth/internal/platform"
	"github.com/xrchitron/berth/internal/store"
)

func testScheduler() *gate.Scheduler {
	cfg := config.Config{
		BudgetGB:   4.3,
		MinFreePct: 25,
		SettleSec:  30,
		PollSec:    60,
	}
	return gate.NewScheduler(cfg)
}

// Scenario S1 (AC-1): Given no active holder, free = 30%, kernel pressure = warn,
// a lone run is admitted immediately (lone-run exemption).
func TestS1LoneRunAdmittedUnderWarnPressure(t *testing.T) {
	s := testScheduler()
	now := time.Unix(1000, 0)
	metrics := platform.MemoryMetrics{FreePct: 30, Pressure: platform.PressureWarn}

	dec := s.TryAdmitOrEnqueue(gate.Request{
		Token:      1,
		Mode:       gate.ModeExec,
		Label:      "unit tests",
		EstimateMB: 2560,
		Priority:   gate.PriorityBackground,
	}, metrics, now)

	if !dec.Granted {
		t.Fatalf("expected lone run to be granted under warn pressure, got wait: %s", dec.Reason)
	}
}

// Scenario S2 (AC-1): Given no active holder and free = 20% (< 25%),
// job waits with explicit free-memory reason.
func TestS2LoneRunWaitsWhenFreeBelowMinFree(t *testing.T) {
	s := testScheduler()
	now := time.Unix(1000, 0)
	metrics := platform.MemoryMetrics{FreePct: 20, Pressure: platform.PressureNormal}

	dec := s.TryAdmitOrEnqueue(gate.Request{
		Token:      1,
		Mode:       gate.ModeExec,
		Label:      "unit tests",
		EstimateMB: 2560,
		Priority:   gate.PriorityBackground,
	}, metrics, now)

	if dec.Granted {
		t.Fatalf("expected wait when free=20%% < 25%%")
	}
	if !strings.Contains(dec.Reason, "20% free, need 25%") {
		t.Fatalf("wait reason = %q, want substring '20%% free, need 25%%'", dec.Reason)
	}
}

// Scenario S3 (AC-1): Given a blocking job (1.5 GB) held past 30s settle, normal pressure, free = 45%,
// integration (2.0 GB, sum 3.5 <= 4.3 GB) is admitted concurrently.
func TestS3ConcurrentAdmittedWhenAllFourConditionsHold(t *testing.T) {
	s := testScheduler()
	t0 := time.Unix(1000, 0)
	metrics := platform.MemoryMetrics{FreePct: 45, Pressure: platform.PressureNormal}

	first := s.TryAdmitOrEnqueue(gate.Request{
		Token:      1,
		Mode:       gate.ModeExec,
		Label:      "first suite",
		EstimateMB: 1536,
		Priority:   gate.PriorityBackground,
	}, metrics, t0)
	if !first.Granted {
		t.Fatalf("first exec failed: %s", first.Reason)
	}

	second := s.TryAdmitOrEnqueue(gate.Request{
		Token:      2,
		Mode:       gate.ModeExec,
		Label:      "integration suite",
		EstimateMB: 2048,
		Priority:   gate.PriorityBackground,
	}, metrics, t0.Add(35*time.Second))

	if !second.Granted {
		t.Fatalf("expected concurrent admission (3.5 <= 4.3 GB), got wait: %s", second.Reason)
	}
}

// Scenario S4 (AC-1): Given a blocking job started 5s ago under normal pressure,
// second job waits until 30s settle window elapses.
func TestS4ConcurrentWaitsForSettleWindow(t *testing.T) {
	s := testScheduler()
	t0 := time.Unix(1000, 0)
	metrics := platform.MemoryMetrics{FreePct: 45, Pressure: platform.PressureNormal}

	s.TryAdmitOrEnqueue(gate.Request{
		Token:      1,
		Mode:       gate.ModeExec,
		Label:      "first suite",
		EstimateMB: 1536,
		Priority:   gate.PriorityBackground,
	}, metrics, t0)

	dec := s.TryAdmitOrEnqueue(gate.Request{
		Token:      2,
		Mode:       gate.ModeExec,
		Label:      "small test",
		EstimateMB: 512,
		Priority:   gate.PriorityBackground,
	}, metrics, t0.Add(5*time.Second))

	if dec.Granted {
		t.Fatalf("expected settle wait at +5s")
	}
	if !strings.Contains(dec.Reason, "settle") {
		t.Fatalf("reason = %q, want settle reason", dec.Reason)
	}
	if dec.RetryAfter != 25*time.Second {
		t.Fatalf("RetryAfter = %v, want 25s", dec.RetryAfter)
	}

	// Still blocked at +29s.
	if granted := s.EvaluateQueue(metrics, t0.Add(29*time.Second)); len(granted) != 0 {
		t.Fatalf("should still wait at +29s, got %d grants", len(granted))
	}
	// Admitted at +30s.
	granted := s.EvaluateQueue(metrics, t0.Add(30*time.Second))
	if len(granted) != 1 || granted[0].Holder.Label != "small test" {
		t.Fatalf("expected grant at +30s, got %+v", granted)
	}
}

// Scenario S5 (AC-1): Given a blocking job past settle, warn pressure is informational only
// (concurrent admission succeeds when budget and free% allow), while critical pressure blocks
// both lone-run and concurrent admission until pressure is non-critical.
func TestS5WarnPressureAllowedAndCriticalPressureBlocksUntilNonCritical(t *testing.T) {
	s := testScheduler()
	t0 := time.Unix(1000, 0)

	// Lone-run blocks under critical pressure even if free% >= minFreePct.
	critLone := s.TryAdmitOrEnqueue(gate.Request{
		Token:      1,
		Mode:       gate.ModeExec,
		Label:      "lone critical",
		EstimateMB: 1536,
		Priority:   gate.PriorityBackground,
	}, platform.MemoryMetrics{FreePct: 45, Pressure: platform.PressureCritical}, t0)
	if critLone.Granted || !strings.Contains(critLone.Reason, "pressure critical") {
		t.Fatalf("expected lone run to block under critical pressure, got granted=%v reason=%q", critLone.Granted, critLone.Reason)
	}
	s.RemoveWaiter(1)

	// Admit first job under normal pressure.
	h1 := s.TryAdmitOrEnqueue(gate.Request{
		Token:      2,
		Mode:       gate.ModeExec,
		Label:      "first suite",
		EstimateMB: 1536,
		Priority:   gate.PriorityBackground,
	}, platform.MemoryMetrics{FreePct: 45, Pressure: platform.PressureNormal}, t0)
	if !h1.Granted {
		t.Fatalf("first suite failed: %s", h1.Reason)
	}

	// Concurrent job under warn pressure is admitted when budget, settle, and free% allow.
	h2 := s.TryAdmitOrEnqueue(gate.Request{
		Token:      3,
		Mode:       gate.ModeExec,
		Label:      "small test under warn",
		EstimateMB: 512,
		Priority:   gate.PriorityBackground,
	}, platform.MemoryMetrics{FreePct: 45, Pressure: platform.PressureWarn}, t0.Add(40*time.Second))
	if !h2.Granted {
		t.Fatalf("expected concurrent admission under warn pressure, got wait: %q", h2.Reason)
	}

	// Concurrent job under critical pressure waits, then admits when pressure drops to warn.
	dec := s.TryAdmitOrEnqueue(gate.Request{
		Token:      4,
		Mode:       gate.ModeExec,
		Label:      "small test under critical",
		EstimateMB: 512,
		Priority:   gate.PriorityBackground,
	}, platform.MemoryMetrics{FreePct: 45, Pressure: platform.PressureCritical}, t0.Add(80*time.Second))
	if dec.Granted || !strings.Contains(dec.Reason, "pressure critical") {
		t.Fatalf("expected pressure critical wait, got granted=%v reason=%q", dec.Granted, dec.Reason)
	}

	granted := s.EvaluateQueue(platform.MemoryMetrics{FreePct: 45, Pressure: platform.PressureWarn}, t0.Add(85*time.Second))
	if len(granted) != 1 || granted[0].Holder.Label != "small test under critical" {
		t.Fatalf("expected grant when pressure recovers from critical to warn, got %+v", granted)
	}
}

// Scenario S6 (AC-1): Head-of-line blocking prevents small jobs from starving a waiting build.
func TestS6HeadOfLineBlockingPreventsBuildStarvation(t *testing.T) {
	s := testScheduler()
	t0 := time.Unix(1000, 0)
	metrics := platform.MemoryMetrics{FreePct: 50, Pressure: platform.PressureNormal}

	// Holder: unit (2.5 GB).
	h1 := s.TryAdmitOrEnqueue(gate.Request{
		Token:      1,
		Mode:       gate.ModeExec,
		Label:      "unit",
		EstimateMB: 2560,
		Priority:   gate.PriorityBackground,
	}, metrics, t0)
	if !h1.Granted {
		t.Fatal("unit should be granted")
	}

	// Waiter 1: build (4.0 GB) cannot fit alongside unit (2.5 + 4.0 > 4.3 GB).
	wBuild := s.TryAdmitOrEnqueue(gate.Request{
		Token:      2,
		Mode:       gate.ModeExec,
		Label:      "build",
		EstimateMB: 4096,
		Priority:   gate.PriorityBackground,
	}, metrics, t0.Add(40*time.Second))
	if wBuild.Granted || wBuild.Position != 1 {
		t.Fatalf("build should wait at position 1, got granted=%v pos=%d", wBuild.Granted, wBuild.Position)
	}

	// Waiter 2: small (0.5 GB) WOULD fit (2.5 + 0.5 <= 4.3), but must wait behind build!
	wSmall := s.TryAdmitOrEnqueue(gate.Request{
		Token:      3,
		Mode:       gate.ModeExec,
		Label:      "small",
		EstimateMB: 512,
		Priority:   gate.PriorityBackground,
	}, metrics, t0.Add(41*time.Second))
	if wSmall.Granted || wSmall.Position != 2 {
		t.Fatalf("small must not jump ahead of build: got granted=%v pos=%d", wSmall.Granted, wSmall.Position)
	}

	// Releasing unit admits build first (and small stays queued for settle/budget).
	s.ReleaseHolder(h1.Holder.ID)
	granted := s.EvaluateQueue(metrics, t0.Add(42*time.Second))
	if len(granted) != 1 || granted[0].Holder.Label != "build" {
		t.Fatalf("expected build to be admitted first, got %+v", granted)
	}
}

// Scenario S7 (AC-1): Interactive priority jumps ahead of queued background jobs.
func TestS7InteractivePriorityAheadOfBackground(t *testing.T) {
	s := testScheduler()
	t0 := time.Unix(1000, 0)
	metrics := platform.MemoryMetrics{FreePct: 50, Pressure: platform.PressureNormal}

	// Fill budget with build (4.0 GB).
	h1 := s.TryAdmitOrEnqueue(gate.Request{
		Token:      1,
		Mode:       gate.ModeExec,
		Label:      "active build",
		EstimateMB: 4096,
		Priority:   gate.PriorityBackground,
	}, metrics, t0)

	// Background job enters queue first.
	wBg := s.TryAdmitOrEnqueue(gate.Request{
		Token:      2,
		Mode:       gate.ModeExec,
		Label:      "bg unit",
		EstimateMB: 2560,
		Priority:   gate.PriorityBackground,
	}, metrics, t0.Add(35*time.Second))
	if wBg.Granted || wBg.Position != 1 {
		t.Fatalf("bg should be at pos 1, got %+v", wBg)
	}

	// Interactive job arrives later but jumps to position 1.
	wInt := s.TryAdmitOrEnqueue(gate.Request{
		Token:      3,
		Mode:       gate.ModeExec,
		Label:      "interactive test",
		EstimateMB: 2560,
		Priority:   gate.PriorityInteractive,
	}, metrics, t0.Add(36*time.Second))
	if wInt.Granted || wInt.Position != 1 {
		t.Fatalf("interactive should jump to pos 1, got %+v", wInt)
	}

	s.ReleaseHolder(h1.Holder.ID)
	granted := s.EvaluateQueue(metrics, t0.Add(37*time.Second))
	if len(granted) != 1 || granted[0].Holder.Label != "interactive test" {
		t.Fatalf("expected interactive job admitted first, got %+v", granted)
	}
}

// Non-blocking stack scenarios S1–S7: stack leases (`ModeAcquire`) and `--class stack` runs
// never consume scheduler budget, never block other jobs, admit immediately without queueing,
// and never grant same-session admission bypass for non-stack `ModeExec` jobs.
func TestNonBlockingStackSemanticsS1ThroughS7(t *testing.T) {
	const mib = uint64(1024 * 1024)

	t.Run("S1: stack lease does not block 4.0 GB build under warn pressure, within settle, and 95% CPU", func(t *testing.T) {
		cfg := config.Config{BudgetGB: 4.3, MinFreePct: 25, SettleSec: 30, MaxCPUPct: 90, PollSec: 60}
		s := gate.NewScheduler(cfg)
		t0 := time.Unix(1000, 0)
		metrics := platform.MemoryMetrics{FreePct: 35, Pressure: platform.PressureWarn, CPUPct: 95, CPUs: 10, CPUSupported: true}

		acq := s.TryAdmitOrEnqueue(gate.Request{
			Token:     1,
			Mode:      gate.ModeAcquire,
			Class:     config.ClassStack,
			Label:     "dev-stack",
			SessionID: "claude:100|t0",
			TTL:       time.Hour,
		}, metrics, t0)
		if !acq.Granted || !acq.Holder.IsNonBlocking() {
			t.Fatalf("expected non-blocking stack lease grant, got %+v", acq)
		}
		if got := s.HeldMB(); got != 0 {
			t.Fatalf("HeldMB() = %d, want 0", got)
		}

		// 1 second later (inside 30s settle, under warn pressure, CPU 95%, 4.0 GB build):
		// Lone-run exemption applies because no blocking holder exists.
		build := s.TryAdmitOrEnqueue(gate.Request{
			Token:      2,
			Mode:       gate.ModeExec,
			Class:      "build",
			Label:      "web-build",
			EstimateMB: 4096,
			SessionID:  "codex:200|t0",
			Priority:   gate.PriorityBackground,
		}, metrics, t0.Add(1*time.Second))
		if !build.Granted || build.Inherited {
			t.Fatalf("expected 4.0 GB build granted via lone-run alongside stack lease, got %+v", build)
		}
		if got := s.HeldMB(); got != 4096 {
			t.Fatalf("HeldMB() = %d, want 4096", got)
		}
	})

	t.Run("S2: ModeExec --class stack with live 2 GB footprint does not block 4.0 GB build", func(t *testing.T) {
		s := testScheduler()
		t0 := time.Unix(1100, 0)
		metrics := platform.MemoryMetrics{FreePct: 40, Pressure: platform.PressureWarn}

		stackRun := s.TryAdmitOrEnqueue(gate.Request{
			Token:          1,
			Mode:           gate.ModeExec,
			Class:          config.ClassStack,
			Label:          "compose up",
			EstimateMB:     1536,
			EstimateSource: "learned-p90",
			Priority:       gate.PriorityBackground,
		}, metrics, t0)
		if !stackRun.Granted || !stackRun.Holder.IsNonBlocking() {
			t.Fatalf("expected non-blocking stack exec grant, got %+v", stackRun)
		}
		s.UpdateUsage(stackRun.Holder.ID, 2048)
		if got := s.HeldMB(); got != 0 {
			t.Fatalf("HeldMB() with 2 GB live stack exec = %d, want 0", got)
		}

		build := s.TryAdmitOrEnqueue(gate.Request{
			Token:      2,
			Mode:       gate.ModeExec,
			Class:      "build",
			Label:      "full-build",
			EstimateMB: 4096,
			Priority:   gate.PriorityBackground,
		}, metrics, t0.Add(2*time.Second))
		if !build.Granted {
			t.Fatalf("expected 4.0 GB build granted alongside --class stack run, got wait: %s", build.Reason)
		}

		var foundStack *gate.Holder
		for _, h := range s.Holders() {
			if h.ID == stackRun.Holder.ID {
				cp := h
				foundStack = &cp
			}
		}
		if foundStack == nil || !foundStack.IsNonBlocking() || foundStack.CurrentMB != 2048 {
			t.Fatalf("expected stack run to remain tracked with CurrentMB=2048, got %+v", foundStack)
		}
	})

	t.Run("S3: acquiring stack lease mid-run does not reset settle timer or add unmaterializedMB", func(t *testing.T) {
		// Part A: 16 GB host — first blocking job at t0, stack lease at t0+25s, second blocking job at t0+31s admits immediately.
		s16 := testScheduler()
		t0 := time.Unix(1200, 0)
		m16 := platform.MemoryMetrics{FreePct: 50, Pressure: platform.PressureNormal, TotalBytes: 16384 * mib, TotalMB: 16384}

		if d := s16.TryAdmitOrEnqueue(gate.Request{Token: 1, Mode: gate.ModeExec, Label: "unit-1", EstimateMB: 1536}, m16, t0); !d.Granted {
			t.Fatalf("unit-1 failed: %s", d.Reason)
		}
		if d := s16.TryAdmitOrEnqueue(gate.Request{Token: 2, Mode: gate.ModeAcquire, Class: config.ClassStack, Label: "mid-stack", TTL: time.Hour}, m16, t0.Add(25*time.Second)); !d.Granted {
			t.Fatalf("mid-stack acquire failed: %s", d.Reason)
		}
		if d := s16.TryAdmitOrEnqueue(gate.Request{Token: 3, Mode: gate.ModeExec, Label: "unit-2", EstimateMB: 1536}, m16, t0.Add(31*time.Second)); !d.Granted {
			t.Fatalf("expected unit-2 admitted at t0+31s (settle not reset by stack lease), got wait: %s", d.Reason)
		}

		// Part B: 64 GB host — unmaterialized --class stack EstimateMB must not block canBypassSettle.
		s64 := gate.NewScheduler(config.Config{BudgetGB: 24.5, MinFreePct: 14, SettleSec: 30, PollSec: 60})
		// floor@14% = 9175 MB; floor+4096 = 13271 MB; free@25% = 16384 MB.
		// With blocking holder materialized (2048/2048 -> unmaterialized=0) and incoming 2048: 16384 - 2048 = 14336 >= 13271 -> bypasses settle!
		// If stackRun's unmaterialized 4096 MB were mistakenly counted, 16384 - 4096 - 2048 = 10240 < 13271 -> would falsely block.
		m64 := platform.MemoryMetrics{FreePct: 25, Pressure: platform.PressureNormal, TotalBytes: 65536 * mib, TotalMB: 65536}
		first := s64.TryAdmitOrEnqueue(gate.Request{Token: 1, Mode: gate.ModeExec, Label: "job-1", EstimateMB: 2048}, m64, t0)
		s64.UpdateUsage(first.Holder.ID, 2048)
		s64.TryAdmitOrEnqueue(gate.Request{Token: 2, Mode: gate.ModeExec, Class: config.ClassStack, Label: "stack-big", EstimateMB: 4096}, m64, t0.Add(1*time.Second))

		second := s64.TryAdmitOrEnqueue(gate.Request{Token: 3, Mode: gate.ModeExec, Label: "job-2", EstimateMB: 2048}, m64, t0.Add(2*time.Second))
		if !second.Granted {
			t.Fatalf("expected 64 GB settle bypass to ignore stack unmaterializedMB, got wait: %s", second.Reason)
		}
	})

	t.Run("S4: incoming acquire and --class stack admit immediately when budget full, free < minFree, and queue non-empty", func(t *testing.T) {
		s := testScheduler()
		t0 := time.Unix(1300, 0)
		healthy := platform.MemoryMetrics{FreePct: 50, Pressure: platform.PressureNormal}
		stressed := platform.MemoryMetrics{FreePct: 10, Pressure: platform.PressureCritical}

		if d := s.TryAdmitOrEnqueue(gate.Request{Token: 1, Mode: gate.ModeExec, Label: "active-build", EstimateMB: 4096}, healthy, t0); !d.Granted {
			t.Fatalf("active-build failed: %s", d.Reason)
		}
		if w := s.TryAdmitOrEnqueue(gate.Request{Token: 2, Mode: gate.ModeExec, Label: "waiting-build", EstimateMB: 4096}, stressed, t0.Add(time.Second)); w.Granted || w.Position != 1 {
			t.Fatalf("expected waiting-build at #1, got %+v", w)
		}

		acq := s.TryAdmitOrEnqueue(gate.Request{Token: 3, Mode: gate.ModeAcquire, Class: config.ClassStack, Label: "dev-stack", TTL: time.Hour}, stressed, t0.Add(2*time.Second))
		if !acq.Granted {
			t.Fatalf("expected ModeAcquire immediate grant under stressed+queued state, got %+v", acq)
		}
		stackExec := s.TryAdmitOrEnqueue(gate.Request{Token: 4, Mode: gate.ModeExec, Class: config.ClassStack, Label: "compose-up", EstimateMB: 1536}, stressed, t0.Add(3*time.Second))
		if !stackExec.Granted {
			t.Fatalf("expected --class stack exec immediate grant under stressed+queued state, got %+v", stackExec)
		}
		if waiters := s.Waiters(stressed, t0.Add(4*time.Second)); len(waiters) != 1 || waiters[0].Label != "waiting-build" {
			t.Fatalf("expected queue untouched with only waiting-build, got %+v", waiters)
		}
		if ok, why := s.SimulateAdmit(gate.Request{Mode: gate.ModeExec, Class: config.ClassStack, Label: "sim-stack", EstimateMB: 1536}, stressed, t0.Add(4*time.Second)); !ok || why != "" {
			t.Fatalf("expected SimulateAdmit(stack) = (true, \"\"), got (%v, %q)", ok, why)
		}
	})

	t.Run("S5: live OS free% < minFreePct still gates non-stack jobs with active stack lease", func(t *testing.T) {
		s := testScheduler()
		t0 := time.Unix(1400, 0)
		lowMem := platform.MemoryMetrics{FreePct: 20, Pressure: platform.PressureNormal}

		s.TryAdmitOrEnqueue(gate.Request{Token: 1, Mode: gate.ModeAcquire, Class: config.ClassStack, Label: "dev-stack", SessionID: "s1", TTL: time.Hour}, lowMem, t0)

		dec := s.TryAdmitOrEnqueue(gate.Request{Token: 2, Mode: gate.ModeExec, Label: "unit-tests", EstimateMB: 2560, SessionID: "s1"}, lowMem, t0.Add(time.Second))
		if dec.Granted || !strings.Contains(dec.Reason, "memory: 20% free, need 25%") {
			t.Fatalf("expected free%% wait even with same-session stack lease, got granted=%v reason=%q", dec.Granted, dec.Reason)
		}
	})

	t.Run("S6: same-session ModeExec cannot bypass another session's blocking build via stack lease", func(t *testing.T) {
		s := testScheduler()
		t0 := time.Unix(1500, 0)
		metrics := platform.MemoryMetrics{FreePct: 50, Pressure: platform.PressureNormal}

		// Session A holds a non-blocking stack lease.
		s.TryAdmitOrEnqueue(gate.Request{Token: 1, Mode: gate.ModeAcquire, Class: config.ClassStack, Label: "stack-a", SessionID: "claude:100|t0", TTL: time.Hour}, metrics, t0)
		// Session B starts a 4.0 GB build.
		if b := s.TryAdmitOrEnqueue(gate.Request{Token: 2, Mode: gate.ModeExec, Label: "session-b-build", EstimateMB: 4096, SessionID: "codex:200|t0"}, metrics, t0.Add(time.Second)); !b.Granted {
			t.Fatalf("session-b-build failed: %s", b.Reason)
		}
		// Session A tries to run a 2.0 GB integration suite (same session as stack-a, AND same label test):
		// Must NOT bypass admission gates! Wait reason must cite only session-b-build, never stack-a.
		aRun := s.TryAdmitOrEnqueue(gate.Request{Token: 3, Mode: gate.ModeExec, Label: "stack-a", EstimateMB: 2048, SessionID: "claude:100|t0"}, metrics, t0.Add(40*time.Second))
		if aRun.Granted || aRun.Inherited {
			t.Fatalf("expected Session A ModeExec to queue behind Session B's 4.0 GB build (no inheritance bypass), got %+v", aRun)
		}
		if !strings.Contains(aRun.Reason, "session-b-build") || strings.Contains(aRun.Reason, "stack-a") {
			t.Fatalf("expected wait reason to cite only non-stack holder, got %q", aRun.Reason)
		}
	})

	t.Run("S7: legacy leases.json with weightMB=1536 restores as non-blocking with HeldMB=0", func(t *testing.T) {
		s := testScheduler()
		t0 := time.Unix(1600, 0)
		s.RestoreLeases([]store.Lease{
			{ID: 7, Label: "legacy-stack", WeightMB: 1536, SessionID: "claude:99|t0", OwnerPID: 99, OwnerPIDStart: "t0", Since: t0, ExpiresAt: t0.Add(time.Hour)},
		}, t0)

		if got := s.HeldMB(); got != 0 {
			t.Fatalf("HeldMB() after restoring legacy lease = %d, want 0", got)
		}
		holders := s.Holders()
		if len(holders) != 1 || !holders[0].IsNonBlocking() || holders[0].EffectiveMB() != 0 {
			t.Fatalf("unexpected restored legacy holder: %+v", holders)
		}
		exported := s.ExportLeases(t0.Add(time.Minute))
		if len(exported) != 1 || exported[0].WeightMB != 0 || exported[0].OwnerPID != 99 {
			t.Fatalf("unexpected exported legacy lease: %+v", exported)
		}
	})
}

// Scenario S9 (AC-1): Calling acquire again with the same label renews TTL without duplicating the lease.
func TestS9SameLabelAcquireRenewsTTL(t *testing.T) {
	s := testScheduler()
	t0 := time.Unix(1000, 0)
	metrics := platform.MemoryMetrics{FreePct: 45, Pressure: platform.PressureNormal}

	first := s.TryAdmitOrEnqueue(gate.Request{
		Token: 1,
		Mode:  gate.ModeAcquire,
		Class: config.ClassStack,
		Label: "stack-a",
		TTL:   10 * time.Minute,
	}, metrics, t0)
	if !first.Granted || first.Renewed {
		t.Fatalf("first acquire = %+v", first)
	}

	renew := s.TryAdmitOrEnqueue(gate.Request{
		Token: 2,
		Mode:  gate.ModeAcquire,
		Class: config.ClassStack,
		Label: "stack-a",
		TTL:   time.Hour,
	}, metrics, t0.Add(5*time.Minute))
	if !renew.Granted || !renew.Renewed {
		t.Fatalf("expected renewed=true, got %+v", renew)
	}
	if s.HeldMB() != 0 {
		t.Fatalf("HeldMB() = %d, want 0 (non-blocking)", s.HeldMB())
	}
	if len(s.Holders()) != 1 {
		t.Fatalf("expected 1 lease after renewal, got %d", len(s.Holders()))
	}
	wantExp := t0.Add(5*time.Minute + time.Hour)
	if !renew.Holder.ExpiresAt.Equal(wantExp) {
		t.Fatalf("ExpiresAt = %v, want %v", renew.Holder.ExpiresAt, wantExp)
	}
	if !renew.Holder.Since.Equal(t0) {
		t.Fatalf("Since should remain original %v, got %v", t0, renew.Holder.Since)
	}
}

func TestDynamicUsageGrowthPreventsOversubscription(t *testing.T) {
	s := testScheduler()
	t0 := time.Unix(1000, 0)
	metrics := platform.MemoryMetrics{FreePct: 50, Pressure: platform.PressureNormal}

	// Holder estimated at 1.0 GB actually grows to 3.5 GB.
	h1 := s.TryAdmitOrEnqueue(gate.Request{
		Token:      1,
		Mode:       gate.ModeExec,
		Label:      "growing job",
		EstimateMB: 1024,
		Priority:   gate.PriorityBackground,
	}, metrics, t0)
	s.UpdateUsage(h1.Holder.ID, 3584)

	// Next job needs 1.5 GB: 3.5 + 1.5 = 5.0 > 4.3 GB -> must wait!
	w := s.TryAdmitOrEnqueue(gate.Request{
		Token:      2,
		Mode:       gate.ModeExec,
		Label:      "second job",
		EstimateMB: 1536,
		Priority:   gate.PriorityBackground,
	}, metrics, t0.Add(40*time.Second))

	if w.Granted || !strings.Contains(w.Reason, "budget") {
		t.Fatalf("expected budget wait due to dynamic usage growth, got granted=%v reason=%q", w.Granted, w.Reason)
	}
}

func TestHeadroomAwareSettleBypassAcross16GBAnd64GBHosts(t *testing.T) {
	const mib = uint64(1024 * 1024)

	cases := []struct {
		name          string
		totalMB       int
		budgetGB      float64
		minFreePct    int
		freePct       int
		pressure      platform.PressureLevel
		holderEstMB   int
		holderCurMB   int
		incomingEstMB int
		wantAdmitted  bool
		wantReasonSub string
	}{
		{
			name:          "16 GB Mac at 46% free still enforces 30s settle",
			totalMB:       16384,
			budgetGB:      4.3,
			minFreePct:    25, // floor = 4096 MB; floor+4096 = 8192 MB; free = 7536 MB
			freePct:       46,
			pressure:      platform.PressureNormal,
			holderEstMB:   1536,
			holderCurMB:   0,
			incomingEstMB: 512,
			wantAdmitted:  false,
			wantReasonSub: "settle",
		},
		{
			name:          "16 GB Mac at 60% free with ramping holder still enforces 30s settle",
			totalMB:       16384,
			budgetGB:      4.3,
			minFreePct:    25, // floor+4096 = 8192 MB; free = 9830 MB; 9830 - 1536 - 512 = 7782 < 8192
			freePct:       60,
			pressure:      platform.PressureNormal,
			holderEstMB:   1536,
			holderCurMB:   0,
			incomingEstMB: 512,
			wantAdmitted:  false,
			wantReasonSub: "settle",
		},
		{
			name:          "64 GB Mac at 65% free bypasses 30s settle immediately",
			totalMB:       65536,
			budgetGB:      24.5,
			minFreePct:    14, // floor = 9175 MB; floor+4096 = 13271 MB; free = 42598 MB
			freePct:       65,
			pressure:      platform.PressureNormal,
			holderEstMB:   2048,
			holderCurMB:   0,
			incomingEstMB: 2048,
			wantAdmitted:  true,
		},
		{
			name:          "64 GB Mac enforces 30s settle when headroom drops within 4 GB of floor",
			totalMB:       65536,
			budgetGB:      24.5,
			minFreePct:    14, // floor+4096 = 13271 MB; free@25% = 16384 MB; 16384 - 2048 - 2048 = 12288 < 13271
			freePct:       25,
			pressure:      platform.PressureNormal,
			holderEstMB:   2048,
			holderCurMB:   0,
			incomingEstMB: 2048,
			wantAdmitted:  false,
			wantReasonSub: "settle",
		},
		{
			name:          "64 GB Mac bypasses settle once active holder has materialized its RAM",
			totalMB:       65536,
			budgetGB:      24.5,
			minFreePct:    14, // floor+4096 = 13271 MB; free@25% = 16384 MB; unmaterialized = 0; 16384 - 2048 = 14336 >= 13271
			freePct:       25,
			pressure:      platform.PressureNormal,
			holderEstMB:   2048,
			holderCurMB:   2048,
			incomingEstMB: 2048,
			wantAdmitted:  true,
		},
		{
			name:          "64 GB Mac under warn pressure still bypasses settle when headroom allows",
			totalMB:       65536,
			budgetGB:      24.5,
			minFreePct:    14,
			freePct:       65,
			pressure:      platform.PressureWarn,
			holderEstMB:   2048,
			holderCurMB:   0,
			incomingEstMB: 2048,
			wantAdmitted:  true,
		},
		{
			name:          "64 GB Mac under critical pressure never bypasses settle",
			totalMB:       65536,
			budgetGB:      24.5,
			minFreePct:    14,
			freePct:       65,
			pressure:      platform.PressureCritical,
			holderEstMB:   2048,
			holderCurMB:   0,
			incomingEstMB: 2048,
			wantAdmitted:  false,
			wantReasonSub: "settle",
		},
		{
			name:          "unknown TotalMB=0 never bypasses settle",
			totalMB:       0,
			budgetGB:      24.5,
			minFreePct:    14,
			freePct:       80,
			pressure:      platform.PressureNormal,
			holderEstMB:   1024,
			holderCurMB:   0,
			incomingEstMB: 512,
			wantAdmitted:  false,
			wantReasonSub: "settle",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := gate.NewScheduler(config.Config{
				BudgetGB:   tc.budgetGB,
				MinFreePct: tc.minFreePct,
				SettleSec:  30,
				PollSec:    60,
			})
			t0 := time.Unix(2000, 0)
			metrics := platform.MemoryMetrics{
				FreePct:    tc.freePct,
				Pressure:   tc.pressure,
				TotalBytes: uint64(tc.totalMB) * mib,
				TotalMB:    tc.totalMB,
			}

			startMetrics := metrics
			startMetrics.Pressure = platform.PressureNormal
			first := s.TryAdmitOrEnqueue(gate.Request{
				Token:      1,
				Mode:       gate.ModeExec,
				Label:      "first job",
				EstimateMB: tc.holderEstMB,
				Priority:   gate.PriorityBackground,
			}, startMetrics, t0)
			if !first.Granted {
				t.Fatalf("first job unexpectedly waited: %s", first.Reason)
			}
			if tc.holderCurMB > 0 {
				s.UpdateUsage(first.Holder.ID, tc.holderCurMB)
			}

			second := s.TryAdmitOrEnqueue(gate.Request{
				Token:      2,
				Mode:       gate.ModeExec,
				Label:      "second job",
				EstimateMB: tc.incomingEstMB,
				Priority:   gate.PriorityBackground,
			}, metrics, t0.Add(2*time.Second))

			if second.Granted != tc.wantAdmitted {
				t.Fatalf("second.Granted = %v (reason=%q), want %v", second.Granted, second.Reason, tc.wantAdmitted)
			}
			if !tc.wantAdmitted && tc.wantReasonSub != "" && !strings.Contains(second.Reason, tc.wantReasonSub) {
				t.Fatalf("second.Reason = %q, want substring %q", second.Reason, tc.wantReasonSub)
			}
		})
	}

	// Verify 4 parallel 2 GB jobs admit immediately on a 64 GB host at 65% free with zero 30s waits.
	t.Run("64 GB Mac admits 4 parallel 2 GB jobs with zero settle wait", func(t *testing.T) {
		s := gate.NewScheduler(config.Config{
			BudgetGB:   24.5,
			MinFreePct: 14,
			SettleSec:  30,
			PollSec:    60,
		})
		t0 := time.Unix(3000, 0)
		metrics := platform.MemoryMetrics{
			FreePct:    65,
			Pressure:   platform.PressureNormal,
			TotalBytes: 65536 * mib,
			TotalMB:    65536,
		}
		for i := 1; i <= 4; i++ {
			dec := s.TryAdmitOrEnqueue(gate.Request{
				Token:      uint64(i),
				Mode:       gate.ModeExec,
				Label:      "parallel test",
				EstimateMB: 2048,
				Priority:   gate.PriorityBackground,
			}, metrics, t0.Add(time.Duration(i)*time.Second))
			if !dec.Granted {
				t.Fatalf("job #%d should admit immediately on 64 GB host, got wait: %s", i, dec.Reason)
			}
		}
	})
}

func TestCPUBusyGateAcrossBackgroundLoneRunInteractiveAndDisabled(t *testing.T) {
	t.Run("concurrent background job waits when CPU > maxCpuPct and admits once CPU drops", func(t *testing.T) {
		s := gate.NewScheduler(config.Config{
			BudgetGB:   4.3,
			MinFreePct: 25,
			SettleSec:  30,
			PollSec:    60,
			MaxCPUPct:  90,
		})
		t0 := time.Unix(6000, 0)
		base := platform.MemoryMetrics{
			FreePct:      50,
			Pressure:     platform.PressureNormal,
			CPUPct:       40,
			CPUs:         10,
			CPUSupported: true,
		}

		h1 := s.TryAdmitOrEnqueue(gate.Request{
			Token:      1,
			Mode:       gate.ModeExec,
			Label:      "first job",
			EstimateMB: 1024,
			Priority:   gate.PriorityBackground,
		}, base, t0)
		if !h1.Granted {
			t.Fatalf("expected first job granted, got %q", h1.Reason)
		}

		hot := base
		hot.CPUPct = 95
		w := s.TryAdmitOrEnqueue(gate.Request{
			Token:      2,
			Mode:       gate.ModeExec,
			Label:      "second bg job",
			EstimateMB: 1024,
			Priority:   gate.PriorityBackground,
		}, hot, t0.Add(35*time.Second))
		if w.Granted {
			t.Fatalf("expected concurrent background job to wait when CPU=95%% > 90%%")
		}
		if !strings.Contains(w.Reason, "cpu: 95% busy, need <= 90%") {
			t.Fatalf("wait reason = %q, want 'cpu: 95%% busy, need <= 90%%'", w.Reason)
		}

		cooled := base
		cooled.CPUPct = 75
		granted := s.EvaluateQueue(cooled, t0.Add(40*time.Second))
		if len(granted) != 1 || granted[0].Holder.Label != "second bg job" {
			t.Fatalf("expected grant once CPU dropped to 75%%, got %+v", granted)
		}
	})

	t.Run("lone-run and interactive jobs admit even when CPU is 98%", func(t *testing.T) {
		s := gate.NewScheduler(config.Config{
			BudgetGB:   4.3,
			MinFreePct: 25,
			SettleSec:  30,
			PollSec:    60,
			MaxCPUPct:  90,
		})
		t0 := time.Unix(7000, 0)
		saturated := platform.MemoryMetrics{
			FreePct:      55,
			Pressure:     platform.PressureNormal,
			CPUPct:       98,
			CPUs:         10,
			CPUSupported: true,
		}

		// Lone-run background job is never starved by unrelated CPU spikes.
		lone := s.TryAdmitOrEnqueue(gate.Request{
			Token:      1,
			Mode:       gate.ModeExec,
			Label:      "sole job",
			EstimateMB: 1024,
			Priority:   gate.PriorityBackground,
		}, saturated, t0)
		if !lone.Granted {
			t.Fatalf("expected lone run admitted at 98%% CPU, got %q", lone.Reason)
		}

		// Interactive job next to an active holder (past settle) also bypasses CPU gate.
		interactive := s.TryAdmitOrEnqueue(gate.Request{
			Token:      2,
			Mode:       gate.ModeExec,
			Label:      "interactive build",
			EstimateMB: 1024,
			Priority:   gate.PriorityInteractive,
		}, saturated, t0.Add(35*time.Second))
		if !interactive.Granted {
			t.Fatalf("expected interactive job admitted at 98%% CPU, got %q", interactive.Reason)
		}
	})

	t.Run("MaxCPUPct=0 disables CPU gating", func(t *testing.T) {
		s := gate.NewScheduler(config.Config{
			BudgetGB:   4.3,
			MinFreePct: 25,
			SettleSec:  30,
			PollSec:    60,
			MaxCPUPct:  0,
		})
		t0 := time.Unix(8000, 0)
		saturated := platform.MemoryMetrics{
			FreePct:      55,
			Pressure:     platform.PressureNormal,
			CPUPct:       99,
			CPUs:         10,
			CPUSupported: true,
		}

		if d := s.TryAdmitOrEnqueue(gate.Request{
			Token:      1,
			Mode:       gate.ModeExec,
			Label:      "job-1",
			EstimateMB: 1024,
			Priority:   gate.PriorityBackground,
		}, saturated, t0); !d.Granted {
			t.Fatalf("job-1 failed: %q", d.Reason)
		}

		d2 := s.TryAdmitOrEnqueue(gate.Request{
			Token:      2,
			Mode:       gate.ModeExec,
			Label:      "job-2",
			EstimateMB: 1024,
			Priority:   gate.PriorityBackground,
		}, saturated, t0.Add(35*time.Second))
		if !d2.Granted {
			t.Fatalf("expected job-2 admitted when MaxCPUPct=0, got %q", d2.Reason)
		}
	})

	t.Run("64 GB headroom settle bypass does not fire while CPU is saturated", func(t *testing.T) {
		const mib = uint64(1024 * 1024)
		s := gate.NewScheduler(config.Config{
			BudgetGB:   24.5,
			MinFreePct: 14,
			SettleSec:  30,
			PollSec:    60,
			MaxCPUPct:  90,
		})
		t0 := time.Unix(9000, 0)
		saturated64G := platform.MemoryMetrics{
			FreePct:      65,
			Pressure:     platform.PressureNormal,
			TotalBytes:   65536 * mib,
			TotalMB:      65536,
			CPUPct:       95,
			CPUs:         12,
			CPUSupported: true,
		}

		if d := s.TryAdmitOrEnqueue(gate.Request{
			Token:      1,
			Mode:       gate.ModeExec,
			Label:      "burst-1",
			EstimateMB: 2048,
			Priority:   gate.PriorityBackground,
		}, saturated64G, t0); !d.Granted {
			t.Fatalf("burst-1 failed: %q", d.Reason)
		}

		// 1 second later on 64 GB host: RAM headroom is huge, but CPU=95% > 90% blocks settle bypass!
		d2 := s.TryAdmitOrEnqueue(gate.Request{
			Token:      2,
			Mode:       gate.ModeExec,
			Label:      "burst-2",
			EstimateMB: 2048,
			Priority:   gate.PriorityBackground,
		}, saturated64G, t0.Add(1*time.Second))
		if d2.Granted || !strings.Contains(d2.Reason, "settle") {
			t.Fatalf("expected settle wait when CPU is saturated on 64 GB host, got granted=%v reason=%q", d2.Granted, d2.Reason)
		}
	})
}

func TestPruneDeadHoldersCoversExecBoundLeasesAndPreservesDetachedAndLegacy(t *testing.T) {
	s := testScheduler()
	t0 := time.Unix(10000, 0)
	metrics := platform.MemoryMetrics{FreePct: 50, Pressure: platform.PressureNormal}

	// Restore 3 leases: one bound to a dead owner, one detached, one legacy (OwnerPID=0).
	s.RestoreLeases([]store.Lease{
		{ID: 1, Label: "bound-dead", WeightMB: 1536, SessionID: "claude:101|t0", OwnerPID: 101, OwnerPIDStart: "t0", Since: t0, ExpiresAt: t0.Add(time.Hour)},
		{ID: 2, Label: "bound-live", WeightMB: 512, SessionID: "shell:202|t1", OwnerPID: 202, OwnerPIDStart: "t1", Since: t0, ExpiresAt: t0.Add(time.Hour)},
		{ID: 3, Label: "detached-lease", WeightMB: 512, SessionID: "claude:303|t2", Detached: true, Since: t0, ExpiresAt: t0.Add(time.Hour)},
		{ID: 4, Label: "legacy-lease", WeightMB: 512, SessionID: "claude:404|t3", Since: t0, ExpiresAt: t0.Add(time.Hour)},
	}, t0)

	// Add a shadow lease bound to a dead owner and a dead exec holder.
	s.UpsertShadowLease(gate.Request{
		Mode:       gate.ModeAcquire,
		Label:      "shadow-dead",
		EstimateMB: 1024,
		SessionID:  "agy:505|t4",
		PID:        505,
		PIDStart:   "t4",
		TTL:        time.Hour,
	}, t0)
	s.RestoreExecHolder(gate.Holder{
		ID:         10,
		Mode:       gate.ModeExec,
		Label:      "exec-dead",
		EstimateMB: 512,
		PID:        606,
		PIDStart:   "t5",
		Since:      t0,
	})

	deadExecs, deadLeases := s.PruneDeadHolders(func(pid int, start string) bool {
		return pid == 202 && start == "t1"
	})
	if !deadExecs || !deadLeases {
		t.Fatalf("PruneDeadHolders() = (execs=%v, leases=%v), want (true, true)", deadExecs, deadLeases)
	}

	remaining := make(map[string]bool)
	for _, h := range s.Holders() {
		remaining[h.Label] = true
	}
	for _, want := range []string{"bound-live", "detached-lease", "legacy-lease"} {
		if !remaining[want] {
			t.Fatalf("expected %q to survive pruning, remaining=%v", want, remaining)
		}
	}
	for _, gone := range []string{"bound-dead", "shadow-dead", "exec-dead"} {
		if remaining[gone] {
			t.Fatalf("expected %q to be pruned, remaining=%v", gone, remaining)
		}
	}

	// ExportLeases round-trips OwnerPID, OwnerPIDStart, and Detached accurately.
	exported := s.ExportLeases(t0.Add(time.Minute))
	byLabel := make(map[string]store.Lease)
	for _, l := range exported {
		byLabel[l.Label] = l
	}
	if byLabel["bound-live"].OwnerPID != 202 || byLabel["bound-live"].OwnerPIDStart != "t1" || byLabel["bound-live"].Detached {
		t.Fatalf("unexpected bound-live export: %+v", byLabel["bound-live"])
	}
	if byLabel["detached-lease"].OwnerPID != 0 || !byLabel["detached-lease"].Detached {
		t.Fatalf("unexpected detached-lease export: %+v", byLabel["detached-lease"])
	}
	if byLabel["legacy-lease"].OwnerPID != 0 || byLabel["legacy-lease"].Detached {
		t.Fatalf("unexpected legacy-lease export: %+v", byLabel["legacy-lease"])
	}

	// All surviving leases are non-blocking (HeldMB == 0), and same-session exec admits via normal gates (not inherited).
	if got := s.HeldMB(); got != 0 {
		t.Fatalf("HeldMB() = %d, want 0", got)
	}
	run := s.TryAdmitOrEnqueue(gate.Request{
		Token:      99,
		Mode:       gate.ModeExec,
		Label:      "verify-under-detached",
		EstimateMB: 2048,
		SessionID:  "claude:303|t2",
		Priority:   gate.PriorityBackground,
	}, metrics, t0.Add(2*time.Second))
	if !run.Granted || run.Inherited || run.Holder.InheritedFrom != "" {
		t.Fatalf("expected normal non-inherited grant alongside detached lease, got %+v", run)
	}
}

func TestSameLabelRenewalUpdatesOwnerAndDetachedState(t *testing.T) {
	s := testScheduler()
	t0 := time.Unix(11000, 0)
	metrics := platform.MemoryMetrics{FreePct: 50, Pressure: platform.PressureNormal}

	// 1. Initial bound acquire (owner PID 111).
	d1 := s.TryAdmitOrEnqueue(gate.Request{
		Token:      1,
		Mode:       gate.ModeAcquire,
		Label:      "dev-stack",
		EstimateMB: 1536,
		SessionID:  "claude:111|t1",
		PID:        111,
		PIDStart:   "t1",
		TTL:        time.Hour,
	}, metrics, t0)
	if !d1.Granted || d1.Holder.PID != 111 || d1.Holder.Detached {
		t.Fatalf("initial acquire = %+v", d1)
	}

	// 2. Renew with --detached -> clears owner PID and sets Detached=true.
	d2 := s.TryAdmitOrEnqueue(gate.Request{
		Token:      2,
		Mode:       gate.ModeAcquire,
		Label:      "dev-stack",
		EstimateMB: 1536,
		SessionID:  "claude:111|t1",
		Detached:   true,
		TTL:        2 * time.Hour,
	}, metrics, t0.Add(time.Minute))
	if !d2.Granted || !d2.Renewed || !d2.Holder.Detached || d2.Holder.PID != 0 || d2.Holder.PIDStart != "" {
		t.Fatalf("renew to detached = %+v", d2)
	}

	// 3. Renew from another live session without --detached -> re-binds to new owner PID 222.
	d3 := s.TryAdmitOrEnqueue(gate.Request{
		Token:      3,
		Mode:       gate.ModeAcquire,
		Label:      "dev-stack",
		EstimateMB: 1536,
		SessionID:  "agy:222|t2",
		PID:        222,
		PIDStart:   "t2",
		TTL:        2 * time.Hour,
	}, metrics, t0.Add(2*time.Minute))
	if !d3.Granted || !d3.Renewed || d3.Holder.Detached || d3.Holder.PID != 222 || d3.Holder.PIDStart != "t2" {
		t.Fatalf("renew to new live owner = %+v", d3)
	}

	// 4. Renew from a headless/background environment with no matching session ancestor
	// (PID == 0 && !Detached) -> clears stale PID 222 so old owner exit cannot kill the renewed lease.
	d4 := s.TryAdmitOrEnqueue(gate.Request{
		Token:      4,
		Mode:       gate.ModeAcquire,
		Label:      "dev-stack",
		EstimateMB: 1536,
		PID:        0,
		PIDStart:   "",
		Detached:   false,
		TTL:        2 * time.Hour,
	}, metrics, t0.Add(3*time.Minute))
	if !d4.Granted || !d4.Renewed || d4.Holder.Detached || d4.Holder.PID != 0 || d4.Holder.PIDStart != "" {
		t.Fatalf("renew from unmatched background env = %+v", d4)
	}
	if deadExecs, deadLeases := s.PruneDeadHolders(func(int, string) bool { return false }); deadExecs || deadLeases {
		t.Fatalf("expected TTL-only renewed lease to survive old owner exit, got (%v, %v)", deadExecs, deadLeases)
	}
	if exported := s.ExportLeases(t0.Add(3 * time.Minute)); len(exported) != 1 || exported[0].OwnerPID != 0 || exported[0].OwnerPIDStart != "" || exported[0].Detached {
		t.Fatalf("unexpected exported lease after background renewal: %+v", exported)
	}

	// 5. Renew as --detached and then renew again without --detached from unmatched env -> clears Detached=false.
	s.TryAdmitOrEnqueue(gate.Request{
		Token:      5,
		Mode:       gate.ModeAcquire,
		Label:      "dev-stack",
		EstimateMB: 1536,
		Detached:   true,
		TTL:        2 * time.Hour,
	}, metrics, t0.Add(4*time.Minute))
	d6 := s.TryAdmitOrEnqueue(gate.Request{
		Token:      6,
		Mode:       gate.ModeAcquire,
		Label:      "dev-stack",
		EstimateMB: 1536,
		PID:        0,
		PIDStart:   "",
		Detached:   false,
		TTL:        2 * time.Hour,
	}, metrics, t0.Add(5*time.Minute))
	if !d6.Granted || !d6.Renewed || d6.Holder.Detached || d6.Holder.PID != 0 || d6.Holder.PIDStart != "" {
		t.Fatalf("renew from detached to unmatched non-detached = %+v", d6)
	}

	// 6. UpsertShadowLease mirrors the exact same owner/detached transitions on renewal.
	sh1 := s.UpsertShadowLease(gate.Request{
		Mode:       gate.ModeAcquire,
		Label:      "shadow-stack",
		EstimateMB: 1024,
		SessionID:  "claude:333|t3",
		PID:        333,
		PIDStart:   "t3",
		TTL:        time.Hour,
	}, t0)
	if sh1.PID != 333 || sh1.PIDStart != "t3" || sh1.Detached {
		t.Fatalf("initial shadow lease = %+v", sh1)
	}
	sh2 := s.UpsertShadowLease(gate.Request{
		Mode:       gate.ModeAcquire,
		Label:      "shadow-stack",
		EstimateMB: 1024,
		PID:        0,
		PIDStart:   "",
		Detached:   false,
		TTL:        2 * time.Hour,
	}, t0.Add(time.Minute))
	if sh2.PID != 0 || sh2.PIDStart != "" || sh2.Detached {
		t.Fatalf("shadow renewal from unmatched env = %+v", sh2)
	}
	sh3 := s.UpsertShadowLease(gate.Request{
		Mode:       gate.ModeAcquire,
		Label:      "shadow-stack",
		EstimateMB: 1024,
		Detached:   true,
		TTL:        2 * time.Hour,
	}, t0.Add(2*time.Minute))
	if !sh3.Detached || sh3.PID != 0 || sh3.PIDStart != "" {
		t.Fatalf("shadow renewal with --detached = %+v", sh3)
	}
	sh4 := s.UpsertShadowLease(gate.Request{
		Mode:       gate.ModeAcquire,
		Label:      "shadow-stack",
		EstimateMB: 1024,
		PID:        0,
		PIDStart:   "",
		Detached:   false,
		TTL:        2 * time.Hour,
	}, t0.Add(3*time.Minute))
	if sh4.Detached || sh4.PID != 0 || sh4.PIDStart != "" {
		t.Fatalf("shadow renewal clearing --detached = %+v", sh4)
	}
}

func TestDynamicSharedBudgetLiveHeadroomClampsAndInvariance(t *testing.T) {
	const mib = uint64(1024 * 1024)

	t.Run("idle dynamic budget formula, platform elasticity, and [12.5%, 65%] clamps across 8 GB, 16 GB, and 32 GB hosts", func(t *testing.T) {
		cases := []struct {
			name       string
			totalMB    int
			minFreePct int
			elasticity float64
			freePct    int
			wantMB     int
		}{
			{name: "16 GB Linux at 40% free (10% floor, 1.0x)", totalMB: 16384, minFreePct: 10, elasticity: config.LinuxHeadroomElasticity, freePct: 40, wantMB: 4915},
			{name: "16 GB Linux at 55% free (10% floor, 1.0x)", totalMB: 16384, minFreePct: 10, elasticity: config.LinuxHeadroomElasticity, freePct: 55, wantMB: 7373},
			{name: "16 GB Linux at 90% free clamps to 65% max", totalMB: 16384, minFreePct: 10, elasticity: config.LinuxHeadroomElasticity, freePct: 90, wantMB: 10650},
			{name: "16 GB Linux at 15% free clamps to 12.5% min", totalMB: 16384, minFreePct: 10, elasticity: config.LinuxHeadroomElasticity, freePct: 15, wantMB: 2048},
			{name: "16 GB Darwin at 32% free (10% floor, 1.35x -> ~4.8 GB)", totalMB: 16384, minFreePct: 10, elasticity: config.DarwinHeadroomElasticity, freePct: 32, wantMB: 4865},
			{name: "16 GB Darwin at 35% free (10% floor, 1.35x -> ~5.4 GB)", totalMB: 16384, minFreePct: 10, elasticity: config.DarwinHeadroomElasticity, freePct: 35, wantMB: 5530},
			{name: "16 GB Darwin at 40% free (10% floor, 1.35x -> ~6.5 GB)", totalMB: 16384, minFreePct: 10, elasticity: config.DarwinHeadroomElasticity, freePct: 40, wantMB: 6635},
			{name: "16 GB Darwin at 90% free clamps to 65% max", totalMB: 16384, minFreePct: 10, elasticity: config.DarwinHeadroomElasticity, freePct: 90, wantMB: 10650},
			{name: "8 GB Linux at 50% free (13% floor)", totalMB: 8192, minFreePct: 13, elasticity: config.LinuxHeadroomElasticity, freePct: 50, wantMB: 3032},
			{name: "8 GB Linux at 14% free clamps to 12.5% min (1024 MB)", totalMB: 8192, minFreePct: 13, elasticity: config.LinuxHeadroomElasticity, freePct: 14, wantMB: 1024},
			{name: "32 GB Linux at 50% free (10% floor)", totalMB: 32768, minFreePct: 10, elasticity: config.LinuxHeadroomElasticity, freePct: 50, wantMB: 13108},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				s := gate.NewScheduler(config.Config{
					BudgetGB:           config.DefaultBudgetGB(uint64(tc.totalMB) * mib),
					MinFreePct:         tc.minFreePct,
					DynamicBudget:      true,
					HeadroomElasticity: tc.elasticity,
					SettleSec:          30,
					PollSec:            60,
				})
				m := platform.MemoryMetrics{
					FreePct:    tc.freePct,
					Pressure:   platform.PressureNormal,
					TotalBytes: uint64(tc.totalMB) * mib,
					TotalMB:    tc.totalMB,
				}
				if got := s.EffectiveBudgetMB(m); got != tc.wantMB {
					t.Fatalf("EffectiveBudgetMB() = %d, want %d", got, tc.wantMB)
				}
			})
		}
	})

	t.Run("low-RAM 12.5% floor blocks 2x integration at 12% free on 16 GB Darwin", func(t *testing.T) {
		s := gate.NewScheduler(config.Config{
			BudgetGB:           8.0,
			MinFreePct:         10,
			DynamicBudget:      true,
			HeadroomElasticity: config.DarwinHeadroomElasticity,
			SettleSec:          30,
			PollSec:            60,
		})
		t0 := time.Unix(19000, 0)
		// At 12% free on 16 GB: freeMB=1966, floorMB=1638 (headroom=328).
		// With running holder at 500 MB live: raw = 500 + round(328 * 1.35) = 943 -> clamped to 2048 MB (12.5%).
		m12 := platform.MemoryMetrics{
			FreePct:    12,
			Pressure:   platform.PressureWarn,
			TotalBytes: 16384 * mib,
			TotalMB:    16384,
		}
		h1 := s.TryAdmitOrEnqueue(gate.Request{
			Token:      1,
			Mode:       gate.ModeExec,
			Label:      "int-1",
			EstimateMB: 2048,
			Priority:   gate.PriorityBackground,
		}, m12, t0)
		if !h1.Granted {
			t.Fatalf("lone integration job should admit at 12%% >= 10%% floor: %s", h1.Reason)
		}
		s.UpdateUsage(h1.Holder.ID, 500)
		if got := s.EffectiveBudgetMB(m12); got != 2048 {
			t.Fatalf("EffectiveBudgetMB at 12%% free with 500 MB live = %d, want 2048", got)
		}

		// Even after h1 settles at 550 MB (550 + 2048 = 2598 > 2048), a second 2048 MB integration job is blocked!
		h2 := s.TryAdmitOrEnqueue(gate.Request{
			Token:      2,
			Mode:       gate.ModeExec,
			Label:      "int-2",
			EstimateMB: 2048,
			Priority:   gate.PriorityBackground,
		}, m12, t0.Add(40*time.Second))
		if h2.Granted || !strings.Contains(h2.Reason, "budget") {
			t.Fatalf("expected 2x integration blocked at 12%% free, got granted=%v reason=%q", h2.Granted, h2.Reason)
		}
	})

	t.Run("berthLiveMB keeps budget invariant as running job ramps RAM and shrinks under external pressure", func(t *testing.T) {
		s := gate.NewScheduler(config.Config{
			BudgetGB:      8.0,
			MinFreePct:    10,
			DynamicBudget: true,
			SettleSec:     0,
			PollSec:       60,
		})
		t0 := time.Unix(20000, 0)

		// 16 GB host at 50% free (8192 MB free, 1638 MB floor -> 6554 MB headroom).
		mStart := platform.MemoryMetrics{
			FreePct:    50,
			Pressure:   platform.PressureWarn,
			TotalBytes: 16384 * mib,
			TotalMB:    16384,
		}
		if got := s.EffectiveBudgetMB(mStart); got != 6554 {
			t.Fatalf("initial EffectiveBudgetMB = %d, want 6554", got)
		}

		// Admit 2.5 GB job (2560 MB).
		h1 := s.TryAdmitOrEnqueue(gate.Request{
			Token:      1,
			Mode:       gate.ModeExec,
			Label:      "jest-a",
			EstimateMB: 2560,
			Priority:   gate.PriorityBackground,
		}, mStart, t0)
		if !h1.Granted {
			t.Fatalf("jest-a failed: %s", h1.Reason)
		}

		// As jest-a ramps to 2048 MB, OS free drops by ~12.5% (50% -> 38%, freeMB=6225).
		// berthLiveMB (2048) compensates so EffectiveBudgetMB stays near ~6635 MB instead of collapsing!
		s.UpdateUsage(h1.Holder.ID, 2048)
		mRamped := platform.MemoryMetrics{
			FreePct:    38,
			Pressure:   platform.PressureWarn,
			TotalBytes: 16384 * mib,
			TotalMB:    16384,
		}
		// 2048 + (6225 - 1638) = 6635 MB.
		if got := s.EffectiveBudgetMB(mRamped); got != 6635 {
			t.Fatalf("ramped EffectiveBudgetMB = %d, want 6635", got)
		}

		// Second 2.5 GB job (2560 + 2560 = 5120 <= 6635) admits concurrently even under warn pressure!
		h2 := s.TryAdmitOrEnqueue(gate.Request{
			Token:      2,
			Mode:       gate.ModeExec,
			Label:      "jest-b",
			EstimateMB: 2560,
			Priority:   gate.PriorityBackground,
		}, mRamped, t0.Add(time.Second))
		if !h2.Granted {
			t.Fatalf("expected jest-b admitted concurrently under dynamic budget + warn pressure, got wait: %s", h2.Reason)
		}

		// External app consumes RAM so host free drops to 15% (2457 MB) while Berth jobs still hold 2048 MB live:
		// budget = 2048 + (2457 - 1638) = 2867 MB (above 12.5% floor 2048 MB).
		// HeldMB = 5120 > 2867 -> third job must wait on budget.
		mExternalPressure := platform.MemoryMetrics{
			FreePct:    15,
			Pressure:   platform.PressureWarn,
			TotalBytes: 16384 * mib,
			TotalMB:    16384,
		}
		if got := s.EffectiveBudgetMB(mExternalPressure); got != 2867 {
			t.Fatalf("contracted EffectiveBudgetMB = %d, want 2867", got)
		}
		w3 := s.TryAdmitOrEnqueue(gate.Request{
			Token:      3,
			Mode:       gate.ModeExec,
			Label:      "jest-c",
			EstimateMB: 1024,
			Priority:   gate.PriorityBackground,
		}, mExternalPressure, t0.Add(2*time.Second))
		if w3.Granted || !strings.Contains(w3.Reason, "budget") {
			t.Fatalf("expected jest-c to wait on contracted budget, got granted=%v reason=%q", w3.Granted, w3.Reason)
		}
	})

	t.Run("unmaterialized reservation prevents admitting past free floor during ramp-up", func(t *testing.T) {
		// 16 GB host at 35% free (elasticity 1.0): freeMB=5734, floorMB=1638 -> headroom=4096 MB.
		// Holder 1 is admitted with EstimateMB=2560, CurrentMB=0 (unmaterialized=2560).
		// Incoming job needs 2048 MB: HeldMB(2560) + 2048 = 4608 > 4096 -> blocked, protecting floor!
		s := gate.NewScheduler(config.Config{
			BudgetGB:      8.0,
			MinFreePct:    10,
			DynamicBudget: true,
			SettleSec:     0,
			PollSec:       60,
		})
		t0 := time.Unix(21000, 0)
		m := platform.MemoryMetrics{
			FreePct:    35,
			Pressure:   platform.PressureNormal,
			TotalBytes: 16384 * mib,
			TotalMB:    16384,
		}
		if d := s.TryAdmitOrEnqueue(gate.Request{Token: 1, Mode: gate.ModeExec, Label: "job-1", EstimateMB: 2560}, m, t0); !d.Granted {
			t.Fatalf("job-1 failed: %s", d.Reason)
		}
		d2 := s.TryAdmitOrEnqueue(gate.Request{Token: 2, Mode: gate.ModeExec, Label: "job-2", EstimateMB: 2048}, m, t0.Add(time.Second))
		if d2.Granted || !strings.Contains(d2.Reason, "budget") {
			t.Fatalf("expected job-2 blocked to protect unmaterialized headroom, got granted=%v reason=%q", d2.Granted, d2.Reason)
		}
	})

	t.Run("explicit static budget pins BudgetMB regardless of freePct, elasticity, or berthLiveMB", func(t *testing.T) {
		s := gate.NewScheduler(config.Config{
			BudgetGB:           5.0,
			BudgetExplicit:     true,
			DynamicBudget:      false,
			HeadroomElasticity: config.DarwinHeadroomElasticity,
			MinFreePct:         10,
			SettleSec:          0,
			PollSec:            60,
		})
		for _, freePct := range []int{15, 45, 90} {
			m := platform.MemoryMetrics{
				FreePct:    freePct,
				Pressure:   platform.PressureNormal,
				TotalBytes: 16384 * mib,
				TotalMB:    16384,
			}
			if got := s.EffectiveBudgetMB(m); got != 5120 {
				t.Fatalf("pinned EffectiveBudgetMB(free=%d%%) = %d, want 5120", freePct, got)
			}
		}
	})
}

func TestSettledPeakReservationReleasesPhantomUnmaterializedAndAdmitsTargetWorkloads(t *testing.T) {
	const mib = uint64(1024 * 1024)

	t.Run("PeakMB tracking, ramp-up protection, settled 1.10x peak release, and live ratchet above EstimateMB", func(t *testing.T) {
		s := gate.NewScheduler(config.Config{
			BudgetGB:           8.0,
			MinFreePct:         10,
			DynamicBudget:      true,
			HeadroomElasticity: config.DarwinHeadroomElasticity,
			SettleSec:          30,
			PollSec:            60,
		})
		t0 := time.Unix(30000, 0)
		m32 := platform.MemoryMetrics{
			FreePct:    32,
			Pressure:   platform.PressureWarn,
			TotalBytes: 16384 * mib,
			TotalMB:    16384,
		}

		// 1. Admit a 2048 MB job that peaks at 500 MB and settles at 490 MB live.
		h1 := s.TryAdmitOrEnqueue(gate.Request{
			Token:      1,
			Mode:       gate.ModeExec,
			Label:      "long-integration",
			EstimateMB: 2048,
			Priority:   gate.PriorityBackground,
		}, m32, t0)
		if !h1.Granted {
			t.Fatalf("long-integration failed: %s", h1.Reason)
		}

		// Unsampled even after 35s: PeakMB == 0 -> still holds full EstimateMB (2048 MB).
		if got := s.HeldMBAt(t0.Add(35 * time.Second)); got != 2048 {
			t.Fatalf("unsampled HeldMBAt(+35s) = %d, want 2048", got)
		}

		s.UpdateUsage(h1.Holder.ID, 500)
		s.UpdateUsage(h1.Holder.ID, 490)

		// During ramp-up (+10s < 30s): still holds full EstimateMB (2048 MB), blocking a 4096 MB build (2048 + 4096 = 6144 > 5355).
		if got := s.HeldMBAt(t0.Add(10 * time.Second)); got != 2048 {
			t.Fatalf("ramp-up HeldMBAt(+10s) = %d, want 2048", got)
		}
		if ok, why := s.SimulateAdmit(gate.Request{
			Mode:       gate.ModeExec,
			Label:      "heavy-build",
			EstimateMB: 4096,
		}, m32, t0.Add(10*time.Second)); ok || !strings.Contains(why, "budget: 2.0 of 5.2 GB") {
			t.Fatalf("expected budget wait during ramp-up, got ok=%v why=%q", ok, why)
		}

		// Once settled (+35s >= 30s): EffectiveMBAt = max(490, min(2048, ceil(500*1.10))) = 550 MB!
		if got := s.HeldMBAt(t0.Add(35 * time.Second)); got != 550 {
			t.Fatalf("settled HeldMBAt(+35s) = %d, want 550", got)
		}
		// Now heavy-build (4096 MB) admits cleanly at 32% free (550 + 4096 = 4646 <= 5355 MB)!
		h2 := s.TryAdmitOrEnqueue(gate.Request{
			Token:      2,
			Mode:       gate.ModeExec,
			Label:      "heavy-build",
			EstimateMB: 4096,
			Priority:   gate.PriorityBackground,
		}, m32, t0.Add(35*time.Second))
		if !h2.Granted {
			t.Fatalf("expected heavy-build admitted alongside settled job at 32%% free, got wait: %s", h2.Reason)
		}
		s.ReleaseHolder(h2.Holder.ID)

		// Verify ratchet above EstimateMB: Est=2560, Peak=3000, Cur=3000 -> 3000 MB!
		hGrow := s.TryAdmitOrEnqueue(gate.Request{
			Token:      3,
			Mode:       gate.ModeExec,
			Label:      "growing-unit",
			EstimateMB: 2560,
			Priority:   gate.PriorityBackground,
		}, m32, t0.Add(40*time.Second))
		if !hGrow.Granted {
			t.Fatalf("growing-unit failed: %s", hGrow.Reason)
		}
		s.UpdateUsage(hGrow.Holder.ID, 3000)
		// At +80s (both settled): 550 + max(3000, min(2560, 3300)) = 550 + 3000 = 3550 MB.
		if got := s.HeldMBAt(t0.Add(80 * time.Second)); got != 3550 {
			t.Fatalf("settled HeldMBAt with growing job = %d, want 3550", got)
		}

		// If growing-unit drops from 3000 MB to 2200 MB after peaking at 3000 MB:
		// min(2560, 3300) = 2560, max(2200, 2560) = 2560 MB.
		s.UpdateUsage(hGrow.Holder.ID, 2200)
		if got := s.HeldMBAt(t0.Add(85 * time.Second)); got != 550+2560 {
			t.Fatalf("settled HeldMBAt after spike drop = %d, want %d", got, 550+2560)
		}
	})

	t.Run("canBypassSettle uses settled unmaterializedMB rather than stale EstimateMB", func(t *testing.T) {
		s64 := gate.NewScheduler(config.Config{
			BudgetGB:   24.5,
			MinFreePct: 14, // floor = 9175 MB; floor+4096 = 13271 MB
			SettleSec:  30,
			PollSec:    60,
		})
		t0 := time.Unix(40000, 0)
		// free@25% = 16384 MB.
		m64 := platform.MemoryMetrics{
			FreePct:    25,
			Pressure:   platform.PressureNormal,
			TotalBytes: 65536 * mib,
			TotalMB:    65536,
		}

		// Holder 1 has EstimateMB=4096, peaks at 500 MB, settles at 490 MB (settled weight=550, unmaterialized=60 MB).
		h1 := s64.TryAdmitOrEnqueue(gate.Request{Token: 1, Mode: gate.ModeExec, Label: "settled-big-est", EstimateMB: 4096}, m64, t0)
		s64.UpdateUsage(h1.Holder.ID, 500)
		s64.UpdateUsage(h1.Holder.ID, 490)

		// At t0+60s (h1 is settled), Holder 2 (EstimateMB=1024, CurrentMB=1024 -> unmaterialized=0) starts.
		h2 := s64.TryAdmitOrEnqueue(gate.Request{Token: 2, Mode: gate.ModeExec, Label: "just-started", EstimateMB: 1024}, m64, t0.Add(60*time.Second))
		if !h2.Granted {
			t.Fatalf("h2 failed: %s", h2.Reason)
		}
		s64.UpdateUsage(h2.Holder.ID, 1024)

		// 2s later (inside h2's 30s settle window!), Holder 3 (EstimateMB=2048) arrives:
		// With settled unmaterializedMB=60: 16384 - 60 - 2048 = 14276 >= 13271 -> bypasses settle!
		// (With old stale unmaterializedMB=3606: 16384 - 3606 - 2048 = 10730 < 13271 -> would falsely wait!)
		h3 := s64.TryAdmitOrEnqueue(gate.Request{Token: 3, Mode: gate.ModeExec, Label: "burst-3", EstimateMB: 2048}, m64, t0.Add(62*time.Second))
		if !h3.Granted {
			t.Fatalf("expected settle bypass once h1 released phantom unmaterialized RAM, got wait: %s", h3.Reason)
		}
	})

	t.Run("all 5 target concurrent workloads admit on 16 GB Darwin at 32%-40% free once settled", func(t *testing.T) {
		type holderSpec struct {
			estMB  int
			peakMB int
			curMB  int
		}
		workloads := []struct {
			name     string
			settled  []holderSpec
			incoming int
		}{
			{
				name:     "2x unit",
				settled:  []holderSpec{{estMB: 2560, peakMB: 1600, curMB: 1500}},
				incoming: 2560,
			},
			{
				name:     "build + small",
				settled:  []holderSpec{{estMB: 4096, peakMB: 3800, curMB: 3600}},
				incoming: 512,
			},
			{
				name:     "build + unit",
				settled:  []holderSpec{{estMB: 4096, peakMB: 2200, curMB: 2100}},
				incoming: 2560,
			},
			{
				name: "3x integration",
				settled: []holderSpec{
					{estMB: 2048, peakMB: 1200, curMB: 1150},
					{estMB: 2048, peakMB: 1200, curMB: 1150},
				},
				incoming: 2048,
			},
			{
				name:     "settled 2 GB suite at 490 MB live + 4 GB build",
				settled:  []holderSpec{{estMB: 2048, peakMB: 500, curMB: 490}},
				incoming: 4096,
			},
		}

		for _, freePct := range []int{32, 35, 40} {
			for _, wl := range workloads {
				s := gate.NewScheduler(config.Config{
					BudgetGB:           8.0,
					MinFreePct:         10,
					DynamicBudget:      true,
					HeadroomElasticity: config.DarwinHeadroomElasticity,
					SettleSec:          30,
					PollSec:            60,
				})
				t0 := time.Unix(50000, 0)
				m := platform.MemoryMetrics{
					FreePct:    freePct,
					Pressure:   platform.PressureWarn,
					TotalBytes: 16384 * mib,
					TotalMB:    16384,
				}
				now := t0
				for i, sp := range wl.settled {
					d := s.TryAdmitOrEnqueue(gate.Request{
						Token:      uint64(i + 1),
						Mode:       gate.ModeExec,
						Label:      "settled-holder",
						EstimateMB: sp.estMB,
						Priority:   gate.PriorityBackground,
					}, m, now)
					if !d.Granted {
						t.Fatalf("[%s @ %d%% free] holder #%d failed: %s", wl.name, freePct, i+1, d.Reason)
					}
					s.UpdateUsage(d.Holder.ID, sp.peakMB)
					s.UpdateUsage(d.Holder.ID, sp.curMB)
					now = now.Add(35 * time.Second)
				}

				inc := s.TryAdmitOrEnqueue(gate.Request{
					Token:      99,
					Mode:       gate.ModeExec,
					Label:      "incoming-job",
					EstimateMB: wl.incoming,
					Priority:   gate.PriorityBackground,
				}, m, now)
				if !inc.Granted {
					t.Fatalf("[%s @ %d%% free] expected incoming %d MB job granted, got wait: %s",
						wl.name, freePct, wl.incoming, inc.Reason)
				}
			}
		}
	})
}
