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

// Scenario S1 (AC-1, AC-2): Background jobs bumped ahead of interactive in LIFO order;
// new interactive jobs cannot displace promoted jobs; admission gates remain enforced.
func TestS1BumpBackgroundAheadOfInteractiveLIFOAndGatesPreserved(t *testing.T) {
	s := testScheduler()
	t0 := time.Unix(1000, 0)
	metrics := platform.MemoryMetrics{FreePct: 50, Pressure: platform.PressureNormal}

	// Active holder occupies 4.0 / 4.3 GB so subsequent 2.0 GB jobs queue.
	active := s.TryAdmitOrEnqueue(gate.Request{
		Token:      1,
		Mode:       gate.ModeExec,
		Label:      "active-build",
		EstimateMB: 4096,
		Priority:   gate.PriorityBackground,
		PID:        100,
	}, metrics, t0)
	if !active.Granted {
		t.Fatalf("expected active holder granted, got: %s", active.Reason)
	}

	s.TryAdmitOrEnqueue(gate.Request{
		Token:      2,
		Mode:       gate.ModeExec,
		Label:      "job-A",
		EstimateMB: 2048,
		Priority:   gate.PriorityInteractive,
		PID:        101,
		QueuedAt:   t0.Add(1 * time.Second),
	}, metrics, t0.Add(1*time.Second))
	s.TryAdmitOrEnqueue(gate.Request{
		Token:      3,
		Mode:       gate.ModeExec,
		Label:      "job-B",
		EstimateMB: 2048,
		Priority:   gate.PriorityBackground,
		PID:        102,
		QueuedAt:   t0.Add(2 * time.Second),
	}, metrics, t0.Add(2*time.Second))
	s.TryAdmitOrEnqueue(gate.Request{
		Token:      4,
		Mode:       gate.ModeExec,
		Label:      "job-C",
		EstimateMB: 2048,
		Priority:   gate.PriorityBackground,
		PID:        103,
		QueuedAt:   t0.Add(3 * time.Second),
	}, metrics, t0.Add(3*time.Second))

	// Bump B -> [B, A, C], then bump C -> [C, B, A].
	if pos, label, ok := s.PromoteWaiter(3); !ok || pos != 1 || label != "job-B" {
		t.Fatalf("PromoteWaiter(3) = (%d, %q, %v), want (1, job-B, true)", pos, label, ok)
	}
	if pos, label, ok := s.PromoteWaiter(4); !ok || pos != 1 || label != "job-C" {
		t.Fatalf("PromoteWaiter(4) = (%d, %q, %v), want (1, job-C, true)", pos, label, ok)
	}

	// Re-promoting already promoted #1 is idempotent.
	if pos, label, ok := s.PromoteWaiter(4); !ok || pos != 1 || label != "job-C" {
		t.Fatalf("idempotent PromoteWaiter(4) = (%d, %q, %v), want (1, job-C, true)", pos, label, ok)
	}

	// New interactive D arrives: must NOT displace promoted C or B.
	decD := s.TryAdmitOrEnqueue(gate.Request{
		Token:      5,
		Mode:       gate.ModeExec,
		Label:      "job-D",
		EstimateMB: 1024,
		Priority:   gate.PriorityInteractive,
		PID:        104,
		QueuedAt:   t0.Add(4 * time.Second),
	}, metrics, t0.Add(4*time.Second))
	if decD.Granted {
		t.Fatalf("expected job-D to wait behind promoted jobs, got granted")
	}

	waiters := s.Waiters(metrics, t0.Add(5*time.Second))
	if len(waiters) != 4 {
		t.Fatalf("len(waiters) = %d, want 4", len(waiters))
	}
	wantOrder := []struct {
		id       uint64
		label    string
		promoted bool
		pid      int
	}{
		{4, "job-C", true, 103},
		{3, "job-B", true, 102},
		{2, "job-A", false, 101},
		{5, "job-D", false, 104},
	}
	for i, want := range wantOrder {
		w := waiters[i]
		if w.Position != i+1 || w.ID != want.id || w.Label != want.label || w.Promoted != want.promoted || w.Mode != gate.ModeExec || w.PID != want.pid {
			t.Fatalf("waiters[%d] = %+v, want id=%d label=%q promoted=%v pid=%d", i, w, want.id, want.label, want.promoted, want.pid)
		}
	}

	// SimulateAdmit must also respect promoted head even for interactive requests.
	wouldAdmit, reason := s.SimulateAdmit(gate.Request{
		Mode:       gate.ModeExec,
		Label:      "shadow-interactive",
		EstimateMB: 256,
		Priority:   gate.PriorityInteractive,
	}, metrics, t0.Add(40*time.Second))
	if wouldAdmit || !strings.Contains(reason, "job-C") {
		t.Fatalf("SimulateAdmit() = (%v, %q), want (false, queued behind job-C)", wouldAdmit, reason)
	}

	// Gates still enforced: EvaluateQueue admits nobody while 4.0/4.3 GB is held.
	if granted := s.EvaluateQueue(metrics, t0.Add(40*time.Second)); len(granted) != 0 {
		t.Fatalf("expected 0 granted while budget full, got %d", len(granted))
	}
}

// Promoting unpromoted #1 locks PromoteSeq > 0 so later interactive jobs cannot overtake it.
func TestPromoteHeadLocksTopAgainstLaterInteractive(t *testing.T) {
	s := testScheduler()
	t0 := time.Unix(1000, 0)
	metrics := platform.MemoryMetrics{FreePct: 50, Pressure: platform.PressureNormal}

	s.TryAdmitOrEnqueue(gate.Request{Token: 1, Mode: gate.ModeExec, Label: "holder", EstimateMB: 4096}, metrics, t0)
	s.TryAdmitOrEnqueue(gate.Request{Token: 2, Mode: gate.ModeExec, Label: "bg-head", EstimateMB: 2048, Priority: gate.PriorityBackground}, metrics, t0.Add(time.Second))

	if pos, _, ok := s.PromoteWaiter(2); !ok || pos != 1 {
		t.Fatalf("PromoteWaiter(2) = (%d, %v), want (1, true)", pos, ok)
	}
	s.TryAdmitOrEnqueue(gate.Request{Token: 3, Mode: gate.ModeExec, Label: "int-new", EstimateMB: 1024, Priority: gate.PriorityInteractive}, metrics, t0.Add(2*time.Second))

	waiters := s.Waiters(metrics, t0.Add(3*time.Second))
	if len(waiters) != 2 || waiters[0].ID != 2 || !waiters[0].Promoted || waiters[1].ID != 3 {
		t.Fatalf("unexpected queue after promoting head: %+v", waiters)
	}
}

// Scenario S3 (AC-3, AC-4): ForceAdmitWaiter bypasses all gates from any queue position,
// preserves Priority, marks Forced=true, and accumulates real oversubscribed HeldMB.
func TestS3ForceAdmitBypassesAllGatesAndAccountsOversubscription(t *testing.T) {
	cfg := config.Config{
		BudgetGB:   4.3,
		MinFreePct: 25,
		SettleSec:  30,
		MaxCPUPct:  90,
		PollSec:    60,
	}
	s := gate.NewScheduler(cfg)
	t0 := time.Unix(1000, 0)
	healthy := platform.MemoryMetrics{FreePct: 50, Pressure: platform.PressureNormal, CPUPct: 20, CPUSupported: true}

	s.TryAdmitOrEnqueue(gate.Request{
		Token:      1,
		Mode:       gate.ModeExec,
		Label:      "active",
		EstimateMB: 4096,
		Priority:   gate.PriorityBackground,
	}, healthy, t0)

	stressed := platform.MemoryMetrics{
		FreePct:      18,
		Pressure:     platform.PressureWarn,
		CPUPct:       95,
		CPUSupported: true,
	}
	t5 := t0.Add(5 * time.Second)
	s.TryAdmitOrEnqueue(gate.Request{
		Token:      2,
		Mode:       gate.ModeExec,
		Label:      "jobA",
		EstimateMB: 2048,
		Priority:   gate.PriorityBackground,
	}, stressed, t5)
	s.TryAdmitOrEnqueue(gate.Request{
		Token:      3,
		Mode:       gate.ModeExec,
		Label:      "jobB",
		EstimateMB: 2560,
		Priority:   gate.PriorityBackground,
	}, stressed, t5.Add(time.Second))

	dec, ok := s.ForceAdmitWaiter(3, t5.Add(2*time.Second))
	if !ok || !dec.Granted || !dec.Forced || !dec.Holder.Forced {
		t.Fatalf("ForceAdmitWaiter(3) = (%+v, %v), want granted+forced", dec, ok)
	}
	if dec.Holder.Priority != gate.PriorityBackground {
		t.Fatalf("forced holder priority = %q, want background (must not be rewritten)", dec.Holder.Priority)
	}
	if got := s.HeldMB(); got != 4096+2560 {
		t.Fatalf("HeldMB = %d, want %d", got, 4096+2560)
	}

	// LargestBackgroundExecHolder must still consider the forced job eligible for critical-pressure stop!
	victim, hasVictim := s.LargestBackgroundExecHolder()
	if !hasVictim || victim.ID != 1 { // 4096 > 2560
		t.Fatalf("LargestBackgroundExecHolder = (%+v, %v), want active holder 1", victim, hasVictim)
	}
	s.UpdateUsage(dec.Holder.ID, 5000)
	victim, hasVictim = s.LargestBackgroundExecHolder()
	if !hasVictim || victim.ID != dec.Holder.ID {
		t.Fatalf("after growing forced job, LargestBackgroundExecHolder = (%+v, %v), want forced holder %d", victim, hasVictim, dec.Holder.ID)
	}

	// Remaining waiter #1 sees the real oversubscribed heldMB.
	waiters := s.Waiters(stressed, t5.Add(3*time.Second))
	if len(waiters) != 1 || waiters[0].Label != "jobA" || !strings.Contains(waiters[0].Reason, "budget:") {
		t.Fatalf("remaining waiters = %+v, want jobA waiting on budget", waiters)
	}
}

func TestAcquireAdmitsImmediatelyAndRestoreRoundTripsForcedFlag(t *testing.T) {
	s := testScheduler()
	t0 := time.Unix(1000, 0)
	metrics := platform.MemoryMetrics{FreePct: 50, Pressure: platform.PressureNormal}

	s.TryAdmitOrEnqueue(gate.Request{Token: 1, Mode: gate.ModeExec, Label: "holder", EstimateMB: 4096}, metrics, t0)
	dec := s.TryAdmitOrEnqueue(gate.Request{
		Token: 2,
		Mode:  gate.ModeAcquire,
		Class: config.ClassStack,
		Label: "dev-stack",
		TTL:   time.Hour,
	}, metrics, t0.Add(time.Second))
	if !dec.Granted || dec.Forced || !dec.Holder.IsNonBlocking() {
		t.Fatalf("expected immediate non-blocking acquire grant without queueing, got %+v", dec)
	}

	// Legacy leases.json with Forced=true still round-trips Forced cleanly while remaining non-blocking (WeightMB=0).
	s2 := testScheduler()
	s2.RestoreLeases([]store.Lease{
		{ID: 2, Label: "dev-stack", WeightMB: 1536, Since: t0, ExpiresAt: t0.Add(time.Hour), Forced: true},
	}, t0.Add(2*time.Second))
	if got := s2.HeldMB(); got != 0 {
		t.Fatalf("HeldMB() = %d, want 0", got)
	}
	exported := s2.ExportLeases(t0.Add(3 * time.Second))
	if len(exported) != 1 || !exported[0].Forced || exported[0].WeightMB != 0 {
		t.Fatalf("exported leases = %+v, want Forced=true WeightMB=0", exported)
	}
}

// Scenario S5 (AC-5): Atomic target resolution by ID, exact label, unique prefix, case-insensitive
// prefix, positional auto-detect, and clear ambiguity/not-found errors.
func TestResolveWaiterResolutionAndAmbiguity(t *testing.T) {
	s := testScheduler()
	t0 := time.Unix(1000, 0)
	metrics := platform.MemoryMetrics{FreePct: 50, Pressure: platform.PressureNormal}

	s.TryAdmitOrEnqueue(gate.Request{Token: 1, Mode: gate.ModeExec, Label: "holder", EstimateMB: 4096}, metrics, t0)
	s.TryAdmitOrEnqueue(gate.Request{Token: 4, Mode: gate.ModeExec, Label: "api: unit", EstimateMB: 2048}, metrics, t0.Add(time.Second))
	s.TryAdmitOrEnqueue(gate.Request{Token: 5, Mode: gate.ModeExec, Label: "api: integration", EstimateMB: 2048}, metrics, t0.Add(2*time.Second))
	s.TryAdmitOrEnqueue(gate.Request{Token: 6, Mode: gate.ModeExec, Label: "Web: Build", EstimateMB: 2048}, metrics, t0.Add(3*time.Second))

	// Explicit ID
	if req, err := s.ResolveWaiter(5, "", ""); err != nil || req.Token != 5 {
		t.Fatalf("ResolveWaiter(id=5) = (%+v, %v)", req, err)
	}
	// Missing ID lists queued candidates
	if _, err := s.ResolveWaiter(99, "", ""); err == nil || !strings.Contains(err.Error(), "[id:4]") || !strings.Contains(err.Error(), "[id:5]") {
		t.Fatalf("ResolveWaiter(id=99) err = %v, want candidate list", err)
	}
	// Exact label
	if req, err := s.ResolveWaiter(0, "api: unit", ""); err != nil || req.Token != 4 {
		t.Fatalf("ResolveWaiter(exact) = (%+v, %v)", req, err)
	}
	// Unique case-sensitive prefix
	if req, err := s.ResolveWaiter(0, "api: int", ""); err != nil || req.Token != 5 {
		t.Fatalf("ResolveWaiter(cs prefix) = (%+v, %v)", req, err)
	}
	// Unique case-insensitive prefix
	if req, err := s.ResolveWaiter(0, "web:", ""); err != nil || req.Token != 6 {
		t.Fatalf("ResolveWaiter(ci prefix) = (%+v, %v)", req, err)
	}
	// Ambiguous prefix lists all matching candidates
	if _, err := s.ResolveWaiter(0, "", "api"); err == nil || !strings.Contains(err.Error(), "ambiguous") || !strings.Contains(err.Error(), "[id:4]") || !strings.Contains(err.Error(), "[id:5]") {
		t.Fatalf("ResolveWaiter(ambiguous 'api') err = %v", err)
	}
	// Positional integer resolves to token
	if req, err := s.ResolveWaiter(0, "", "6"); err != nil || req.Token != 6 {
		t.Fatalf("ResolveWaiter(target='6') = (%+v, %v)", req, err)
	}
}

func TestResolveActiveHolderPreservesTokenAcrossCounterDivergence(t *testing.T) {
	s := testScheduler()
	t0 := time.Unix(1000, 0)
	metrics := platform.MemoryMetrics{FreePct: 50, Pressure: platform.PressureNormal}

	// Restore a legacy lease with ID=5 and Token=0: advances Scheduler.nextID to 6 while
	// request tokens still start at 1 (and Token==0 must never match ID lookups).
	s.RestoreLeases([]store.Lease{
		{ID: 5, Label: "restored-stack", Since: t0, ExpiresAt: t0.Add(time.Hour)},
	}, t0)

	// Admit holder with Token=1 -> gets Holder.ID=6 (Token != Holder.ID).
	dec1 := s.TryAdmitOrEnqueue(gate.Request{
		Token:      1,
		Mode:       gate.ModeExec,
		Label:      "build",
		EstimateMB: 4096,
		Priority:   gate.PriorityBackground,
	}, metrics, t0.Add(time.Second))
	if !dec1.Granted || dec1.Holder.Token != 1 || dec1.Holder.ID != 6 {
		t.Fatalf("dec1 = %+v, want granted with Token=1 Holder.ID=6", dec1)
	}

	// Enqueue waiter Token=2 (will be removed/canceled) and waiter Token=3 ("build").
	s.TryAdmitOrEnqueue(gate.Request{
		Token:      2,
		Mode:       gate.ModeExec,
		Label:      "canceled-job",
		EstimateMB: 2048,
		Priority:   gate.PriorityBackground,
	}, metrics, t0.Add(2*time.Second))
	s.TryAdmitOrEnqueue(gate.Request{
		Token:      3,
		Mode:       gate.ModeExec,
		Label:      "build",
		EstimateMB: 2048,
		Priority:   gate.PriorityBackground,
	}, metrics, t0.Add(3*time.Second))
	s.RemoveWaiter(2)

	// Lookup by Token=1 resolves running holder (even though Holder.ID is 6).
	if h, ok, err := s.ResolveActiveHolder(1, "", ""); err != nil || !ok || h.ID != 6 || h.Token != 1 {
		t.Fatalf("ResolveActiveHolder(id=1) = (%+v, %v, %v), want Holder.ID=6 Token=1", h, ok, err)
	}
	// Lookup by Holder.ID=6 must NOT match Token=1 (prevents wrong-job collision on diverged counters).
	if h, ok, err := s.ResolveActiveHolder(6, "", ""); err != nil || ok {
		t.Fatalf("ResolveActiveHolder(id=6) = (%+v, %v, %v), want no match", h, ok, err)
	}
	// Lookup by restored lease ID=5 (Token==0) must NOT match.
	if h, ok, err := s.ResolveActiveHolder(5, "", ""); err != nil || ok {
		t.Fatalf("ResolveActiveHolder(id=5) = (%+v, %v, %v), want no match for Token==0", h, ok, err)
	}
	// Lookup by ID=0 must NOT match Token==0 restored lease.
	if h, ok, err := s.ResolveActiveHolder(0, "", ""); err != nil || ok {
		t.Fatalf("ResolveActiveHolder(id=0) = (%+v, %v, %v), want no match", h, ok, err)
	}
	// Waiter queue still has Token=3 ("build"); ResolveWaiter must find queued waiter first.
	if req, err := s.ResolveWaiter(0, "", "build"); err != nil || req.Token != 3 {
		t.Fatalf("ResolveWaiter('build') = (%+v, %v), want queued Token=3", req, err)
	}
	// Lookup by positional numeric target "1" resolves running Token=1.
	if h, ok, err := s.ResolveActiveHolder(0, "", "1"); err != nil || !ok || h.Token != 1 {
		t.Fatalf("ResolveActiveHolder(target='1') = (%+v, %v, %v), want Token=1", h, ok, err)
	}
}

func TestResolveActiveHolderIgnoresAcquireStackLeases(t *testing.T) {
	s := testScheduler()
	t0 := time.Unix(1000, 0)
	metrics := platform.MemoryMetrics{FreePct: 50, Pressure: platform.PressureNormal}

	// Restored ModeAcquire stack lease (Token == 0) sharing the "verify-209:" prefix.
	s.RestoreLeases([]store.Lease{
		{ID: 7, Label: "verify-209: restored-stack", Detached: true, Since: t0, ExpiresAt: t0.Add(time.Hour)},
	}, t0)

	// Active ModeAcquire stack lease (Token == 1) sharing the "verify-209:" prefix.
	acqDec := s.TryAdmitOrEnqueue(gate.Request{
		Token: 1,
		Mode:  gate.ModeAcquire,
		Class: config.ClassStack,
		Label: "verify-209: dev-stack",
		TTL:   time.Hour,
	}, metrics, t0.Add(time.Second))
	if !acqDec.Granted || acqDec.Holder.Token != 1 {
		t.Fatalf("expected active acquire lease granted with Token=1, got %+v", acqDec)
	}

	// Active ModeExec job (Token == 2) sharing the "verify-209:" prefix.
	execDec := s.TryAdmitOrEnqueue(gate.Request{
		Token:      2,
		Mode:       gate.ModeExec,
		Label:      "verify-209: unit tests",
		EstimateMB: 2048,
		Priority:   gate.PriorityBackground,
	}, metrics, t0.Add(2*time.Second))
	if !execDec.Granted || execDec.Holder.Token != 2 {
		t.Fatalf("expected active exec job granted with Token=2, got %+v", execDec)
	}

	// 1. Prefix lookup resolves cleanly to the ModeExec job (no false ambiguity with ModeAcquire leases).
	if h, ok, err := s.ResolveActiveHolder(0, "", "verify-209"); err != nil || !ok || h.Token != 2 || h.Label != "verify-209: unit tests" {
		t.Fatalf("ResolveActiveHolder(prefix 'verify-209') = (%+v, %v, %v), want ModeExec Token=2", h, ok, err)
	}
	if h, ok, err := s.ResolveActiveHolder(0, "VERIFY-209", ""); err != nil || !ok || h.Token != 2 {
		t.Fatalf("ResolveActiveHolder(ci prefix 'VERIFY-209') = (%+v, %v, %v), want ModeExec Token=2", h, ok, err)
	}

	// 2. Targeting an active or restored ModeAcquire lease's token/ID or label directly must NOT match.
	if h, ok, err := s.ResolveActiveHolder(1, "", ""); err != nil || ok {
		t.Fatalf("ResolveActiveHolder(active lease token=1) = (%+v, %v, %v), want no match", h, ok, err)
	}
	if h, ok, err := s.ResolveActiveHolder(0, "", "1"); err != nil || ok {
		t.Fatalf("ResolveActiveHolder(positional lease token='1') = (%+v, %v, %v), want no match", h, ok, err)
	}
	if h, ok, err := s.ResolveActiveHolder(7, "", ""); err != nil || ok {
		t.Fatalf("ResolveActiveHolder(restored lease id=7) = (%+v, %v, %v), want no match", h, ok, err)
	}
	if h, ok, err := s.ResolveActiveHolder(0, "", "verify-209: dev-stack"); err != nil || ok {
		t.Fatalf("ResolveActiveHolder(active lease label) = (%+v, %v, %v), want no match", h, ok, err)
	}
	if h, ok, err := s.ResolveActiveHolder(0, "verify-209: restored-stack", ""); err != nil || ok {
		t.Fatalf("ResolveActiveHolder(restored lease label) = (%+v, %v, %v), want no match", h, ok, err)
	}

	// 3. Once the ModeExec job finishes, prefix lookup returns no active holder even while stack leases remain open.
	if !s.ReleaseHolder(execDec.Holder.ID) {
		t.Fatalf("expected exec holder %d to be released", execDec.Holder.ID)
	}
	if h, ok, err := s.ResolveActiveHolder(0, "", "verify-209"); err != nil || ok {
		t.Fatalf("ResolveActiveHolder(prefix after exec finished) = (%+v, %v, %v), want no match", h, ok, err)
	}
}
