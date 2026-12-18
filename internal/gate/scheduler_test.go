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
			name:          "64 GB Mac under warn pressure never bypasses settle",
			totalMB:       65536,
			budgetGB:      24.5,
			minFreePct:    14,
			freePct:       65,
			pressure:      platform.PressureWarn,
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

			first := s.TryAdmitOrEnqueue(gate.Request{
				Token:      1,
				Mode:       gate.ModeExec,
				Label:      "first job",
				EstimateMB: tc.holderEstMB,
				Priority:   gate.PriorityBackground,
			}, metrics, t0)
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

func TestInheritedExecLiveUsageIsCountedForOtherSessions(t *testing.T) {
	const mib = uint64(1024 * 1024)

	t.Run("16 GB host counts inherited child CurrentMB against other sessions while keeping S8 deadlock-free", func(t *testing.T) {
		s := testScheduler() // 4.3 GB (4403 MB) budget
		t0 := time.Unix(4000, 0)
		metrics := platform.MemoryMetrics{
			FreePct:    45,
			Pressure:   platform.PressureNormal,
			TotalBytes: 16384 * mib,
			TotalMB:    16384,
		}

		// Session A acquires a 1.5 GB stack lease.
		acq := s.TryAdmitOrEnqueue(gate.Request{
			Token:      1,
			Mode:       gate.ModeAcquire,
			Label:      "stack-a",
			EstimateMB: 1536,
			SessionID:  "claude:9001|t0",
			TTL:        time.Hour,
		}, metrics, t0)
		if !acq.Granted {
			t.Fatalf("acquire failed: %s", acq.Reason)
		}

		// Session A launches an inherited child exec (2.0 GB static estimate) — admitted immediately without double counting.
		child := s.TryAdmitOrEnqueue(gate.Request{
			Token:      2,
			Mode:       gate.ModeExec,
			Label:      "integration-a",
			EstimateMB: 2048,
			SessionID:  "claude:9001|t0",
			Priority:   gate.PriorityBackground,
		}, metrics, t0.Add(1*time.Second))
		if !child.Granted || !child.Inherited {
			t.Fatalf("expected immediate inherited grant, got %+v", child)
		}
		if got := s.HeldMB(); got != 1536 {
			t.Fatalf("HeldMB() before usage report = %d, want 1536", got)
		}

		// Child process reports real measured phys_footprint = 2048 MB.
		s.UpdateUsage(child.Holder.ID, 2048)
		if got := s.HeldMB(); got != 1536+2048 {
			t.Fatalf("HeldMB() after usage report = %d, want %d", got, 1536+2048)
		}

		// Session B tries to start a 1.5 GB job past settle: 3584 + 1536 = 5120 > 4403 -> waits on budget!
		other := s.TryAdmitOrEnqueue(gate.Request{
			Token:      3,
			Mode:       gate.ModeExec,
			Label:      "other-session-job",
			EstimateMB: 1536,
			SessionID:  "claude:9002|t0",
			Priority:   gate.PriorityBackground,
		}, metrics, t0.Add(40*time.Second))
		if other.Granted || !strings.Contains(other.Reason, "budget") {
			t.Fatalf("expected Session B to wait on budget due to inherited child usage, got granted=%v reason=%q", other.Granted, other.Reason)
		}
		if !strings.Contains(other.Reason, "integration-a") {
			t.Fatalf("expected budget wait reason to cite active inherited child, got %q", other.Reason)
		}

		// Session A itself can still run another command under its own lease (no deadlock).
		child2 := s.TryAdmitOrEnqueue(gate.Request{
			Token:      4,
			Mode:       gate.ModeExec,
			Label:      "smoke-a",
			EstimateMB: 512,
			SessionID:  "claude:9001|t0",
			Priority:   gate.PriorityBackground,
		}, metrics, t0.Add(41*time.Second))
		if !child2.Granted || !child2.Inherited {
			t.Fatalf("expected Session A second inherited exec to remain deadlock-free, got %+v", child2)
		}

		// Once child finishes and is released, Session B fits (1536 + 1536 <= 4403) and is admitted!
		s.ReleaseHolder(child.Holder.ID)
		s.ReleaseHolder(child2.Holder.ID)
		granted := s.EvaluateQueue(metrics, t0.Add(80*time.Second))
		if len(granted) != 1 || granted[0].Holder.Label != "other-session-job" {
			t.Fatalf("expected Session B to be admitted after child release, got %+v", granted)
		}
	})

	t.Run("64 GB host accounts for heavy inherited build across two worktree sessions", func(t *testing.T) {
		s := gate.NewScheduler(config.Config{
			BudgetGB:   24.5, // 25088 MB
			MinFreePct: 14,
			SettleSec:  30,
			PollSec:    60,
		})
		t0 := time.Unix(5000, 0)
		metrics := platform.MemoryMetrics{
			FreePct:    65,
			Pressure:   platform.PressureNormal,
			TotalBytes: 65536 * mib,
			TotalMB:    65536,
		}

		acq := s.TryAdmitOrEnqueue(gate.Request{
			Token:      1,
			Mode:       gate.ModeAcquire,
			Label:      "worktree-1-stack",
			EstimateMB: 4096,
			SessionID:  "claude:101|t0",
			TTL:        time.Hour,
		}, metrics, t0)
		if !acq.Granted {
			t.Fatalf("acquire failed: %s", acq.Reason)
		}

		build := s.TryAdmitOrEnqueue(gate.Request{
			Token:      2,
			Mode:       gate.ModeExec,
			Label:      "worktree-1-build",
			EstimateMB: 4096,
			SessionID:  "claude:101|t0",
			Priority:   gate.PriorityBackground,
		}, metrics, t0.Add(1*time.Second))
		if !build.Granted || !build.Inherited {
			t.Fatalf("expected inherited build grant, got %+v", build)
		}
		// Build grows to 18 GB live footprint: total held = 4 + 18 = 22 GB (22528 MB).
		s.UpdateUsage(build.Holder.ID, 18432)
		if got := s.HeldMB(); got != 22528 {
			t.Fatalf("HeldMB() = %d, want 22528", got)
		}

		// Session 2 requests a 4 GB build: 22528 + 4096 = 26624 > 25088 -> waits on budget!
		s2 := s.TryAdmitOrEnqueue(gate.Request{
			Token:      3,
			Mode:       gate.ModeExec,
			Label:      "worktree-2-build",
			EstimateMB: 4096,
			SessionID:  "claude:202|t0",
			Priority:   gate.PriorityBackground,
		}, metrics, t0.Add(5*time.Second))
		if s2.Granted || !strings.Contains(s2.Reason, "budget") {
			t.Fatalf("expected worktree-2 to wait on budget (22 + 4 > 24.5 GB), got granted=%v reason=%q", s2.Granted, s2.Reason)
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

	// Detached lease still grants same-session exec inheritance!
	inh := s.TryAdmitOrEnqueue(gate.Request{
		Token:      99,
		Mode:       gate.ModeExec,
		Label:      "verify-under-detached",
		EstimateMB: 2048,
		SessionID:  "claude:303|t2",
		Priority:   gate.PriorityBackground,
	}, metrics, t0.Add(2*time.Second))
	if !inh.Granted || !inh.Inherited || inh.Holder.InheritedFrom != "detached-lease" {
		t.Fatalf("expected detached lease to grant same-session inheritance, got %+v", inh)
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
