package gate_test

import (
	"strings"
	"testing"
	"time"

	"github.com/xrchitron/berth/internal/config"
	"github.com/xrchitron/berth/internal/gate"
	"github.com/xrchitron/berth/internal/platform"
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

// Scenario S3 (AC-1): Given stack (1.5 GB) held past 30s settle, normal pressure, free = 45%,
// integration (2.0 GB, sum 3.5 <= 4.3 GB) is admitted concurrently.
func TestS3ConcurrentAdmittedWhenAllFourConditionsHold(t *testing.T) {
	s := testScheduler()
	t0 := time.Unix(1000, 0)
	metrics := platform.MemoryMetrics{FreePct: 45, Pressure: platform.PressureNormal}

	first := s.TryAdmitOrEnqueue(gate.Request{
		Token:      1,
		Mode:       gate.ModeAcquire,
		Label:      "dev stack",
		EstimateMB: 1536,
		TTL:        time.Hour,
	}, metrics, t0)
	if !first.Granted {
		t.Fatalf("first acquire failed: %s", first.Reason)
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

// Scenario S4 (AC-1): Given stack started 5s ago under normal pressure,
// second job waits until 30s settle window elapses.
func TestS4ConcurrentWaitsForSettleWindow(t *testing.T) {
	s := testScheduler()
	t0 := time.Unix(1000, 0)
	metrics := platform.MemoryMetrics{FreePct: 45, Pressure: platform.PressureNormal}

	s.TryAdmitOrEnqueue(gate.Request{
		Token:      1,
		Mode:       gate.ModeAcquire,
		Label:      "dev stack",
		EstimateMB: 1536,
		TTL:        time.Hour,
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

// Scenario S5 (AC-1): Given stack past settle, concurrent job waits while pressure is warn,
// then admits once pressure returns to normal.
func TestS5ConcurrentBlockedByWarnPressureUntilNormal(t *testing.T) {
	s := testScheduler()
	t0 := time.Unix(1000, 0)

	s.TryAdmitOrEnqueue(gate.Request{
		Token:      1,
		Mode:       gate.ModeAcquire,
		Label:      "dev stack",
		EstimateMB: 1536,
		TTL:        time.Hour,
	}, platform.MemoryMetrics{FreePct: 45, Pressure: platform.PressureNormal}, t0)

	dec := s.TryAdmitOrEnqueue(gate.Request{
		Token:      2,
		Mode:       gate.ModeExec,
		Label:      "small test",
		EstimateMB: 512,
		Priority:   gate.PriorityBackground,
	}, platform.MemoryMetrics{FreePct: 45, Pressure: platform.PressureWarn}, t0.Add(40*time.Second))

	if dec.Granted || !strings.Contains(dec.Reason, "pressure warn") {
		t.Fatalf("expected pressure warn wait, got granted=%v reason=%q", dec.Granted, dec.Reason)
	}

	granted := s.EvaluateQueue(platform.MemoryMetrics{FreePct: 45, Pressure: platform.PressureNormal}, t0.Add(45*time.Second))
	if len(granted) != 1 || granted[0].Holder.Label != "small test" {
		t.Fatalf("expected grant when pressure returns normal, got %+v", granted)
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

// Scenario S8 (AC-1): Exec in the same session (or same label) inherits an active acquire lease
// immediately without double-counting budget or waiting for settle/pressure.
func TestS8SameSessionExecInheritsAcquireLease(t *testing.T) {
	s := testScheduler()
	t0 := time.Unix(1000, 0)

	acq := s.TryAdmitOrEnqueue(gate.Request{
		Token:      1,
		Mode:       gate.ModeAcquire,
		Label:      "verify-live",
		EstimateMB: 1536,
		SessionID:  "claude:9001|t0",
		TTL:        time.Hour,
	}, platform.MemoryMetrics{FreePct: 45, Pressure: platform.PressureNormal}, t0)
	if !acq.Granted {
		t.Fatalf("acquire failed: %s", acq.Reason)
	}

	// 1 second later (inside settle window!) and under warn pressure: same-session exec still runs immediately!
	child := s.TryAdmitOrEnqueue(gate.Request{
		Token:      2,
		Mode:       gate.ModeExec,
		Label:      "run tests",
		EstimateMB: 2048,
		SessionID:  "claude:9001|t0",
		Priority:   gate.PriorityBackground,
	}, platform.MemoryMetrics{FreePct: 40, Pressure: platform.PressureWarn}, t0.Add(1*time.Second))

	if !child.Granted || !child.Inherited {
		t.Fatalf("expected immediate inherited grant, got granted=%v inherited=%v reason=%q", child.Granted, child.Inherited, child.Reason)
	}
	// Effective held budget must remain 1536 MB (not 1536 + 2048).
	if got := s.HeldMB(); got != 1536 {
		t.Fatalf("HeldMB() = %d, want 1536 (no double counting)", got)
	}

	// A second acquire with a DIFFERENT label in the same session still requires its own weight and normal checks.
	secondAcq := s.TryAdmitOrEnqueue(gate.Request{
		Token:      3,
		Mode:       gate.ModeAcquire,
		Label:      "second-stack",
		EstimateMB: 1536,
		SessionID:  "claude:9001|t0",
		TTL:        time.Hour,
	}, platform.MemoryMetrics{FreePct: 45, Pressure: platform.PressureNormal}, t0.Add(5*time.Second))
	if secondAcq.Granted {
		t.Fatalf("distinct-label second acquire should not inherit lease and must respect settle")
	}
}

// Scenario S9 (AC-1): Calling acquire again with the same label renews TTL without duplicating weight.
func TestS9SameLabelAcquireRenewsTTL(t *testing.T) {
	s := testScheduler()
	t0 := time.Unix(1000, 0)
	metrics := platform.MemoryMetrics{FreePct: 45, Pressure: platform.PressureNormal}

	first := s.TryAdmitOrEnqueue(gate.Request{
		Token:      1,
		Mode:       gate.ModeAcquire,
		Label:      "stack-a",
		EstimateMB: 1536,
		TTL:        10 * time.Minute,
	}, metrics, t0)
	if !first.Granted || first.Renewed {
		t.Fatalf("first acquire = %+v", first)
	}

	renew := s.TryAdmitOrEnqueue(gate.Request{
		Token:      2,
		Mode:       gate.ModeAcquire,
		Label:      "stack-a",
		EstimateMB: 1536,
		TTL:        time.Hour,
	}, metrics, t0.Add(5*time.Minute))
	if !renew.Granted || !renew.Renewed {
		t.Fatalf("expected renewed=true, got %+v", renew)
	}
	if s.HeldMB() != 1536 {
		t.Fatalf("HeldMB() = %d, want 1536", s.HeldMB())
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
