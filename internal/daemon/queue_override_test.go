package daemon_test

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xrchitron/berth/internal/config"
	"github.com/xrchitron/berth/internal/daemon"
	"github.com/xrchitron/berth/internal/gate"
	"github.com/xrchitron/berth/internal/platform"
	"github.com/xrchitron/berth/internal/store"
)

// Scenario S2 (AC-2): Given 2.0/4.3 GB held, #1 big (4.0 GB) blocked on budget, and #2 small (0.5 GB)
// blocked behind #1, queue_bump on small immediately promotes and admits small in the same operation.
func TestS2QueueBumpUnblocksHoLAndAdmitsImmediately(t *testing.T) {
	home := t.TempDir()
	cfg := config.Config{
		BudgetGB:        4.3,
		MinFreePct:      25,
		SettleSec:       0,
		PollSec:         60,
		Policy:          config.PolicyStatic,
		MinSamples:      3,
		P90SafetyMargin: 1.10,
	}
	_, cancel, doneCh := startTestServer(t, home, cfg, 30*time.Second, func() (platform.MemoryMetrics, error) {
		return platform.MemoryMetrics{FreePct: 50, Pressure: platform.PressureNormal}, nil
	})
	defer func() {
		cancel()
		<-doneCh
	}()

	holder, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial holder: %v", err)
	}
	defer holder.Close()
	if resp, err := holder.Send(daemon.ClientMsg{
		Type: "admit", Mode: gate.ModeExec, Label: "running-2g", ExplicitGB: 2.0, Priority: gate.PriorityBackground, PID: os.Getpid(),
	}); err != nil || resp.Type != "grant" {
		t.Fatalf("admit holder: resp=%+v err=%v", resp, err)
	}

	big, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial big: %v", err)
	}
	defer big.Close()
	if resp, err := big.Send(daemon.ClientMsg{
		Type: "admit", Mode: gate.ModeExec, Label: "big-4g", ExplicitGB: 4.0, Priority: gate.PriorityBackground, PID: os.Getpid(),
	}); err != nil || resp.Type != "wait" || resp.Position != 1 {
		t.Fatalf("admit big: resp=%+v err=%v", resp, err)
	}

	small, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial small: %v", err)
	}
	defer small.Close()
	if resp, err := small.Send(daemon.ClientMsg{
		Type: "admit", Mode: gate.ModeExec, Label: "small-0.5g", ExplicitGB: 0.5, Priority: gate.PriorityBackground, PID: os.Getpid(),
	}); err != nil || resp.Type != "wait" || resp.Position != 2 {
		t.Fatalf("admit small: resp=%+v err=%v", resp, err)
	}

	ctrl, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial ctrl: %v", err)
	}
	defer ctrl.Close()

	st, err := ctrl.Status()
	if err != nil || len(st.Waiting) != 2 {
		t.Fatalf("Status before bump: st=%+v err=%v", st, err)
	}
	smallID := st.Waiting[1].ID
	if smallID == 0 || st.Waiting[1].Mode != gate.ModeExec || st.Waiting[1].PID != os.Getpid() {
		t.Fatalf("unexpected waiter snapshot fields: %+v", st.Waiting[1])
	}

	bumpResp, err := ctrl.QueueBump(smallID, "", "")
	if err != nil {
		t.Fatalf("QueueBump: %v", err)
	}
	if !bumpResp.Granted || bumpResp.Position != 0 {
		t.Fatalf("expected immediate grant on HoL unblock, got %+v", bumpResp)
	}

	// small client should receive async grant immediately.
	grantMsg, err := small.ReadWithTimeout(2 * time.Second)
	if err != nil || grantMsg.Type != "grant" || grantMsg.Forced {
		t.Fatalf("small expected non-forced grant, got resp=%+v err=%v", grantMsg, err)
	}

	stAfter, err := ctrl.Status()
	if err != nil {
		t.Fatalf("Status after bump: %v", err)
	}
	if len(stAfter.Running) != 2 || len(stAfter.Waiting) != 1 || stAfter.Waiting[0].Label != "big-4g" {
		t.Fatalf("unexpected status after bump: running=%d waiting=%+v", len(stAfter.Running), stAfter.Waiting)
	}
}

// Scenario S3 & S5 (AC-3, AC-5): QueueForce bypasses all gates for both exec and acquire,
// accounts oversubscribed HeldMB (clamping RemainingMB=0), sets Forced=true on HolderView/LeaseView
// and TelemetryEntry, and rejects ambiguous/stale targets cleanly.
func TestS3AndS5QueueForceOversubscriptionTelemetryAndAmbiguity(t *testing.T) {
	home := t.TempDir()
	cfg := config.Config{
		BudgetGB:        4.3,
		MinFreePct:      25,
		SettleSec:       30,
		MaxCPUPct:       90,
		PollSec:         60,
		Policy:          config.PolicyStatic,
		MinSamples:      3,
		P90SafetyMargin: 1.10,
	}

	var mu sync.Mutex
	curMetrics := platform.MemoryMetrics{FreePct: 50, Pressure: platform.PressureNormal, CPUPct: 20, CPUSupported: true}
	_, cancel, doneCh := startTestServer(t, home, cfg, 30*time.Second, func() (platform.MemoryMetrics, error) {
		mu.Lock()
		defer mu.Unlock()
		return curMetrics, nil
	})
	defer func() {
		cancel()
		<-doneCh
	}()

	// Admit initial 4.0 GB holder under healthy conditions.
	h1, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial h1: %v", err)
	}
	defer h1.Close()
	if resp, err := h1.Send(daemon.ClientMsg{
		Type: "admit", Mode: gate.ModeExec, Label: "initial-4g", ExplicitGB: 4.0, Priority: gate.PriorityBackground, PID: os.Getpid(),
	}); err != nil || resp.Type != "grant" {
		t.Fatalf("admit h1: resp=%+v err=%v", resp, err)
	}

	// Transition host to stressed: warn pressure, 18% free, 95% CPU, still inside 30s settle.
	mu.Lock()
	curMetrics = platform.MemoryMetrics{FreePct: 18, Pressure: platform.PressureWarn, CPUPct: 95, CPUSupported: true}
	mu.Unlock()

	w1, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial w1: %v", err)
	}
	defer w1.Close()
	if resp, err := w1.Send(daemon.ClientMsg{
		Type: "admit", Mode: gate.ModeExec, Label: "api: unit", Key: "dir:/repo\napi-unit", ExplicitGB: 2.0, Priority: gate.PriorityBackground, PID: os.Getpid(),
	}); err != nil || resp.Type != "wait" {
		t.Fatalf("admit w1: resp=%+v err=%v", resp, err)
	}

	w2, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial w2: %v", err)
	}
	defer w2.Close()
	if resp, err := w2.Send(daemon.ClientMsg{
		Type: "admit", Mode: gate.ModeExec, Label: "api: integration", Key: "dir:/repo\napi-int", NormalizedCmd: "npm run int", ExplicitGB: 2.5, Priority: gate.PriorityBackground, PID: os.Getpid(),
	}); err != nil || resp.Type != "wait" {
		t.Fatalf("admit w2: resp=%+v err=%v", resp, err)
	}

	// Acquire lease admits immediately (non-blocking) even while initial-4g is running under stress.
	wLease, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial wLease: %v", err)
	}
	defer wLease.Close()
	if resp, err := wLease.Send(daemon.ClientMsg{
		Type: "admit", Mode: gate.ModeAcquire, Label: "dev-stack", ExplicitGB: 1.5, TTLSec: 600, Detached: true,
	}); err != nil || resp.Type != "grant" || !resp.NonBlocking || resp.EstimateMB != 0 {
		t.Fatalf("admit wLease expected immediate non-blocking grant, got resp=%+v err=%v", resp, err)
	}

	ctrl, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial ctrl: %v", err)
	}
	defer ctrl.Close()

	// S5: Ambiguous label "api" fails and lists both candidate IDs.
	if _, err := ctrl.QueueForce(0, "", "api"); err == nil || !strings.Contains(err.Error(), "ambiguous") || !strings.Contains(err.Error(), "api: unit") || !strings.Contains(err.Error(), "api: integration") {
		t.Fatalf("expected ambiguous error for 'api', got: %v", err)
	}

	// S5: Unknown ID fails cleanly without affecting waiters.
	if _, err := ctrl.QueueForce(999, "", ""); err == nil || !strings.Contains(err.Error(), "no queued job with id 999") {
		t.Fatalf("expected not-found error for id 999, got: %v", err)
	}

	// S3: Force #2 ("api: integration") by unique prefix.
	forceResp, err := ctrl.QueueForce(0, "", "api: int")
	if err != nil || !forceResp.Granted || !forceResp.Forced {
		t.Fatalf("QueueForce('api: int') = (%+v, %v)", forceResp, err)
	}

	grant2 := readUntilGrant(t, w2, 2*time.Second)
	if !grant2.Forced {
		t.Fatalf("w2 expected forced grant, got resp=%+v", grant2)
	}

	// Verify oversubscribed status: 4.0 + 2.5 = 6.5 GB held > 4.3 GB budget (dev-stack contributes 0); RemainingMB == 0.
	st, err := ctrl.Status()
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if st.HeldMB != 4096+2560 || st.RemainingMB != 0 {
		t.Fatalf("HeldMB=%d RemainingMB=%d, want 6656 and 0", st.HeldMB, st.RemainingMB)
	}
	foundForcedRun := false
	for _, r := range st.Running {
		if r.Label == "api: integration" {
			foundForcedRun = r.Forced && r.Priority == gate.PriorityBackground
		}
	}
	if !foundForcedRun {
		t.Fatalf("expected forced background running holder, got %+v", st.Running)
	}
	if len(st.Leases) != 1 || !st.Leases[0].NonBlocking || st.Leases[0].WeightMB != 0 {
		t.Fatalf("expected non-blocking acquire lease, got %+v", st.Leases)
	}
	if len(st.Waiting) != 1 || !strings.Contains(st.Waiting[0].Reason, "6.5 of 4.3 GB held") || strings.Contains(st.Waiting[0].Reason, "dev-stack") {
		t.Fatalf("expected remaining waiter to see 6.5 of 4.3 GB held (without dev-stack), got %+v", st.Waiting)
	}

	// Complete forced exec job and confirm PeakMB sample + TelemetryEntry.Forced=true are persisted.
	if ack, err := w2.Send(daemon.ClientMsg{
		Type: "done", ID: grant2.ID, PeakMB: 1900, WaitMs: 250, DurationMs: 1200, ExitCode: 0, Outcome: "ok",
	}); err != nil || ack.Type != "ok" {
		t.Fatalf("done w2: resp=%+v err=%v", ack, err)
	}

	stStore, err := store.Open(home, 20, 30)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	recs := stStore.Records()
	if rec, ok := recs["dir:/repo\napi-int"]; !ok || len(rec.Samples) != 1 || rec.Samples[0].PeakMB != 1900 {
		t.Fatalf("expected learned sample PeakMB=1900 for forced job, got %+v", recs)
	}
	tel, err := stStore.ReadTelemetry()
	if err != nil || len(tel) != 1 || !tel[0].Forced || tel[0].PeakMB != 1900 {
		t.Fatalf("expected TelemetryEntry.Forced=true, got tel=%+v err=%v", tel, err)
	}
}

// Scenario S4 (AC-4): CriticalStopEnabled still stops a force-started background exec job
// when host stays in PressureCritical + FreePct < 10% for >= 5s.
func TestS4ForcedBackgroundJobStillSubjectToCriticalStop(t *testing.T) {
	home := t.TempDir()
	cfg := config.Config{
		BudgetGB:            4.3,
		MinFreePct:          25,
		SettleSec:           0,
		PollSec:             60,
		Policy:              config.PolicyStatic,
		CriticalStopEnabled: true,
	}

	var mu sync.Mutex
	curMetrics := platform.MemoryMetrics{FreePct: 50, Pressure: platform.PressureNormal}
	_, cancel, doneCh := startTestServer(t, home, cfg, 30*time.Second, func() (platform.MemoryMetrics, error) {
		mu.Lock()
		defer mu.Unlock()
		return curMetrics, nil
	})
	defer func() {
		cancel()
		<-doneCh
	}()

	normalJob, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial normalJob: %v", err)
	}
	defer normalJob.Close()
	if resp, err := normalJob.Send(daemon.ClientMsg{
		Type: "admit", Mode: gate.ModeExec, Label: "normal-bg", ExplicitGB: 3.0, Priority: gate.PriorityBackground, PID: os.Getpid(),
	}); err != nil || resp.Type != "grant" {
		t.Fatalf("admit normalJob: %+v %v", resp, err)
	}

	forcedJob, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial forcedJob: %v", err)
	}
	defer forcedJob.Close()
	if resp, err := forcedJob.Send(daemon.ClientMsg{
		Type: "admit", Mode: gate.ModeExec, Label: "forced-bg", ExplicitGB: 4.0, Priority: gate.PriorityBackground, PID: os.Getpid(),
	}); err != nil || resp.Type != "wait" {
		t.Fatalf("admit forcedJob: %+v %v", resp, err)
	}

	ctrl, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial ctrl: %v", err)
	}
	defer ctrl.Close()
	if _, err := ctrl.QueueForce(0, "forced-bg", ""); err != nil {
		t.Fatalf("QueueForce: %v", err)
	}
	grant, err := forcedJob.ReadWithTimeout(2 * time.Second)
	if err != nil || grant.Type != "grant" || !grant.Forced {
		t.Fatalf("forcedJob grant: %+v %v", grant, err)
	}

	// Trigger sustained critical pressure (<10% free) for >5s.
	mu.Lock()
	curMetrics = platform.MemoryMetrics{FreePct: 5, Pressure: platform.PressureCritical}
	mu.Unlock()

	stopMsg, err := forcedJob.ReadWithTimeout(7 * time.Second)
	if err != nil || stopMsg.Type != "stop" || stopMsg.Reason != "machine-critical-pressure" {
		t.Fatalf("expected critical stop for largest forced background job, got resp=%+v err=%v", stopMsg, err)
	}
}

// Old daemon compatibility: when a busy older daemon returns "unknown message type",
// Client.QueueBump/QueueForce wraps it in a friendly upgrade hint.
func readUntilGrant(t *testing.T, c *daemon.Client, timeout time.Duration) daemon.ServerMsg {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		rem := time.Until(deadline)
		if rem <= 0 {
			break
		}
		msg, err := c.ReadWithTimeout(rem)
		if err != nil {
			t.Fatalf("readUntilGrant: %v", err)
		}
		if msg.Type == "grant" {
			return msg
		}
		if msg.Type != "wait" {
			t.Fatalf("readUntilGrant: unexpected message %+v", msg)
		}
	}
	t.Fatalf("readUntilGrant: timed out waiting for grant")
	return daemon.ServerMsg{}
}

func TestOldDaemonUnknownMessageTypeReturnsFriendlyHint(t *testing.T) {
	home := t.TempDir()
	sock := daemon.SocketPath(home)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("listen fake old daemon: %v", err)
	}
	defer ln.Close()

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		sc := bufio.NewScanner(conn)
		if sc.Scan() {
			resp, _ := json.Marshal(daemon.ServerMsg{
				Type:    "error",
				Version: "0.1.0",
				Message: `unknown message type "queue_bump"`,
			})
			_, _ = conn.Write(append(resp, '\n'))
		}
	}()

	c, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial fake old daemon: %v", err)
	}
	defer c.Close()

	_, err = c.QueueBump(1, "", "")
	if err == nil || !strings.Contains(err.Error(), "does not support queue overrides") {
		t.Fatalf("expected friendly old-daemon hint, got: %v", err)
	}
}

func TestQueueOverridesIdempotentWhenAlreadyRunningAndDivergedTokenIDs(t *testing.T) {
	home := t.TempDir()
	cfg := config.Config{
		BudgetGB:        4.3,
		MinFreePct:      25,
		SettleSec:       0,
		PollSec:         60,
		Policy:          config.PolicyStatic,
		MinSamples:      3,
		P90SafetyMargin: 1.10,
	}

	// Pre-seed a restored lease with ID=10 (Token=0) so Scheduler.nextID starts at 11 while Server.nextToken starts at 1.
	stStore, err := store.Open(home, 20, 30)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	now := time.Now().UTC()
	if err := stStore.SaveLeases([]store.Lease{{
		ID:        10,
		Label:     "preexisting-stack",
		Detached:  true,
		Since:     now,
		ExpiresAt: now.Add(time.Hour),
	}}); err != nil {
		t.Fatalf("SaveLeases: %v", err)
	}

	_, cancel, doneCh := startTestServer(t, home, cfg, 30*time.Second, func() (platform.MemoryMetrics, error) {
		return platform.MemoryMetrics{FreePct: 50, Pressure: platform.PressureNormal}, nil
	})
	defer func() {
		cancel()
		<-doneCh
	}()

	// Token=1 -> Holder.ID=11 (2.0 GB running).
	h1, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial h1: %v", err)
	}
	defer h1.Close()
	g1, err := h1.Send(daemon.ClientMsg{
		Type: "admit", Mode: gate.ModeExec, Label: "running-2g", ExplicitGB: 2.0, Priority: gate.PriorityBackground, PID: os.Getpid(),
	})
	if err != nil || g1.Type != "grant" || g1.ID != 11 {
		t.Fatalf("admit h1: resp=%+v err=%v", g1, err)
	}

	// Token=2 -> big job blocked on budget (#1).
	big, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial big: %v", err)
	}
	defer big.Close()
	if resp, err := big.Send(daemon.ClientMsg{
		Type: "admit", Mode: gate.ModeExec, Label: "big-4g", ExplicitGB: 4.0, Priority: gate.PriorityBackground, PID: os.Getpid(),
	}); err != nil || resp.Type != "wait" {
		t.Fatalf("admit big: resp=%+v err=%v", resp, err)
	}

	// Token=3 -> canceled waiter (disconnects before admission to further diverge counters).
	canceled, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial canceled: %v", err)
	}
	if resp, err := canceled.Send(daemon.ClientMsg{
		Type: "admit", Mode: gate.ModeExec, Label: "temp-waiter", ExplicitGB: 1.0, Priority: gate.PriorityBackground, PID: os.Getpid(),
	}); err != nil || resp.Type != "wait" {
		t.Fatalf("admit canceled: resp=%+v err=%v", resp, err)
	}

	// Token=4 -> small job HoL-blocked behind big (#3, then #2 after canceled leaves).
	small, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial small: %v", err)
	}
	defer small.Close()
	if resp, err := small.Send(daemon.ClientMsg{
		Type: "admit", Mode: gate.ModeExec, Label: "small-job", ExplicitGB: 0.5, Priority: gate.PriorityBackground, PID: os.Getpid(),
	}); err != nil || resp.Type != "wait" {
		t.Fatalf("admit small: resp=%+v err=%v", resp, err)
	}

	ctrl, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial ctrl: %v", err)
	}
	defer ctrl.Close()

	st, err := ctrl.Status()
	if err != nil || len(st.Waiting) != 3 {
		t.Fatalf("Status before cancel: st=%+v err=%v", st, err)
	}
	canceledID := st.Waiting[1].ID // 3
	smallID := st.Waiting[2].ID    // 4

	// Disconnect canceled waiter so it enters recent terminal history as canceled.
	_ = canceled.Close()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		st, err = ctrl.Status()
		if err == nil && len(st.Waiting) == 2 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if len(st.Waiting) != 2 {
		t.Fatalf("expected 2 waiters after cancel, got %+v", st.Waiting)
	}

	// bump-then-force sequence: bump smallID immediately admits it (Holder.ID=12, Token=4).
	bumpResp, err := ctrl.QueueBump(smallID, "", "")
	if err != nil || !bumpResp.Granted || bumpResp.AlreadyRunning {
		t.Fatalf("QueueBump(smallID=%d) = (%+v, %v), want immediate grant (not alreadyRunning)", smallID, bumpResp, err)
	}
	grantSmall := readUntilGrant(t, small, 2*time.Second)
	if grantSmall.ID != 12 {
		t.Fatalf("expected small Holder.ID=12 (diverged from Token=%d), got %+v", smallID, grantSmall)
	}

	// Immediately calling QueueForce(smallID) succeeds idempotently with AlreadyRunning=true!
	forceResp, err := ctrl.QueueForce(smallID, "", "")
	if err != nil || !forceResp.AlreadyRunning || !forceResp.Granted || forceResp.Forced || forceResp.ID != smallID {
		t.Fatalf("QueueForce(smallID=%d) after bump = (%+v, %v), want AlreadyRunning=true Forced=false ID=%d", smallID, forceResp, err, smallID)
	}
	if !strings.Contains(forceResp.Message, "already running") || !strings.Contains(forceResp.Message, "small-job") {
		t.Fatalf("unexpected alreadyRunning message: %q", forceResp.Message)
	}

	// Calling QueueBump(smallID) and QueueForce by label also succeed idempotently.
	bumpAgain, err := ctrl.QueueBump(smallID, "", "")
	if err != nil || !bumpAgain.AlreadyRunning || !bumpAgain.Granted || bumpAgain.ID != smallID {
		t.Fatalf("QueueBump(smallID) while running = (%+v, %v)", bumpAgain, err)
	}
	forceByLabel, err := ctrl.QueueForce(0, "", "small-job")
	if err != nil || !forceByLabel.AlreadyRunning || !forceByLabel.Granted || forceByLabel.ID != smallID {
		t.Fatalf("QueueForce('small-job') while running = (%+v, %v)", forceByLabel, err)
	}

	// Holder.ID (12) and restored lease ID (10, Token=0) must NOT falsely match as waiter IDs.
	if _, err := ctrl.QueueForce(12, "", ""); err == nil || !strings.Contains(err.Error(), "no queued job with id 12") {
		t.Fatalf("QueueForce(holderID=12) err = %v, want no queued job", err)
	}
	if _, err := ctrl.QueueForce(10, "", ""); err == nil || !strings.Contains(err.Error(), "no queued job with id 10") {
		t.Fatalf("QueueForce(restoredLeaseID=10) err = %v, want no queued job", err)
	}

	// Canceled waiter returns clear canceled error (not "no queued job").
	if _, err := ctrl.QueueForce(canceledID, "", ""); err == nil || !strings.Contains(err.Error(), `job "temp-waiter"`) || !strings.Contains(err.Error(), "was canceled before starting") {
		t.Fatalf("QueueForce(canceledID=%d) err = %v, want canceled message", canceledID, err)
	}

	// Complete small-job -> QueueForce(smallID) returns clear finished error.
	if ack, err := small.Send(daemon.ClientMsg{
		Type: "done", ID: grantSmall.ID, PeakMB: 400, WaitMs: 50, DurationMs: 300, ExitCode: 0, Outcome: "ok",
	}); err != nil || ack.Type != "ok" {
		t.Fatalf("done small: resp=%+v err=%v", ack, err)
	}
	if _, err := ctrl.QueueForce(smallID, "", ""); err == nil || !strings.Contains(err.Error(), `job "small-job"`) || !strings.Contains(err.Error(), "already finished (ok,") {
		t.Fatalf("QueueForce(finished smallID=%d) err = %v, want already finished message", smallID, err)
	}
	if _, err := ctrl.QueueBump(0, "small-job", ""); err == nil || !strings.Contains(err.Error(), "already finished (ok,") {
		t.Fatalf("QueueBump(finished label) err = %v, want already finished message", err)
	}

	// Unknown ID still returns standard no queued job error.
	if _, err := ctrl.QueueForce(999, "", ""); err == nil || !strings.Contains(err.Error(), "no queued job with id 999") {
		t.Fatalf("QueueForce(999) err = %v, want no queued job", err)
	}
}

func TestQueueOverrideSameLabelActsOnQueuedJobBeforeRunningJob(t *testing.T) {
	home := t.TempDir()
	cfg := config.Config{
		BudgetGB:        4.3,
		MinFreePct:      25,
		SettleSec:       0,
		PollSec:         60,
		Policy:          config.PolicyStatic,
		MinSamples:      3,
		P90SafetyMargin: 1.10,
	}
	_, cancel, doneCh := startTestServer(t, home, cfg, 30*time.Second, func() (platform.MemoryMetrics, error) {
		return platform.MemoryMetrics{FreePct: 50, Pressure: platform.PressureNormal}, nil
	})
	defer func() {
		cancel()
		<-doneCh
	}()

	// Job A ("build") is Running (4.0 GB).
	runA, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial runA: %v", err)
	}
	defer runA.Close()
	if resp, err := runA.Send(daemon.ClientMsg{
		Type: "admit", Mode: gate.ModeExec, Label: "build", ExplicitGB: 4.0, Priority: gate.PriorityBackground, PID: os.Getpid(),
	}); err != nil || resp.Type != "grant" {
		t.Fatalf("admit runA: resp=%+v err=%v", resp, err)
	}

	// Job B ("build") is Waiting (4.0 GB).
	waitB, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial waitB: %v", err)
	}
	defer waitB.Close()
	if resp, err := waitB.Send(daemon.ClientMsg{
		Type: "admit", Mode: gate.ModeExec, Label: "build", ExplicitGB: 4.0, Priority: gate.PriorityBackground, PID: os.Getpid(),
	}); err != nil || resp.Type != "wait" {
		t.Fatalf("admit waitB: resp=%+v err=%v", resp, err)
	}

	ctrl, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial ctrl: %v", err)
	}
	defer ctrl.Close()

	// Bump "build" must act on queued Job B, NOT short-circuit on running Job A.
	bumpResp, err := ctrl.QueueBump(0, "", "build")
	if err != nil || bumpResp.AlreadyRunning || bumpResp.Position != 1 {
		t.Fatalf("QueueBump('build') = (%+v, %v), want bumped queued Job B to #1", bumpResp, err)
	}

	// Force "build" must force-start queued Job B, NOT short-circuit on running Job A.
	forceResp, err := ctrl.QueueForce(0, "", "build")
	if err != nil || forceResp.AlreadyRunning || !forceResp.Forced || !forceResp.Granted {
		t.Fatalf("QueueForce('build') = (%+v, %v), want force-started queued Job B", forceResp, err)
	}
	grantB := readUntilGrant(t, waitB, 2*time.Second)
	if !grantB.Forced {
		t.Fatalf("expected waitB to receive forced grant, got %+v", grantB)
	}
}

func TestTerminalHistoryIsBoundedAndEvictsOldestEntries(t *testing.T) {
	home := t.TempDir()
	cfg := config.Config{
		BudgetGB:        4.3,
		MinFreePct:      25,
		SettleSec:       0,
		PollSec:         60,
		Policy:          config.PolicyStatic,
		MinSamples:      3,
		P90SafetyMargin: 1.10,
	}
	_, cancel, doneCh := startTestServer(t, home, cfg, 30*time.Second, func() (platform.MemoryMetrics, error) {
		return platform.MemoryMetrics{FreePct: 50, Pressure: platform.PressureNormal}, nil
	})
	defer func() {
		cancel()
		<-doneCh
	}()

	// Complete 260 quick jobs (tokens 1..260) to exceed the 256-entry bounded history.
	for i := 1; i <= 260; i++ {
		c, err := daemon.Dial(home)
		if err != nil {
			t.Fatalf("Dial #%d: %v", i, err)
		}
		g, err := c.Send(daemon.ClientMsg{
			Type: "admit", Mode: gate.ModeExec, Label: "quick-job", ExplicitGB: 0.5, Priority: gate.PriorityBackground, PID: os.Getpid(),
		})
		if err != nil || g.Type != "grant" {
			_ = c.Close()
			t.Fatalf("admit #%d: resp=%+v err=%v", i, g, err)
		}
		if ack, err := c.Send(daemon.ClientMsg{
			Type: "done", ID: g.ID, PeakMB: 100, WaitMs: 0, DurationMs: 5, ExitCode: 0, Outcome: "ok",
		}); err != nil || ack.Type != "ok" {
			_ = c.Close()
			t.Fatalf("done #%d: resp=%+v err=%v", i, ack, err)
		}
		_ = c.Close()
	}

	ctrl, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial ctrl: %v", err)
	}
	defer ctrl.Close()

	// Token 1 was evicted (>256 jobs ago) -> falls back to standard "no queued job".
	if _, err := ctrl.QueueForce(1, "", ""); err == nil || !strings.Contains(err.Error(), "no queued job with id 1") {
		t.Fatalf("QueueForce(evicted token=1) err = %v, want no queued job", err)
	}
	// Token 260 is retained -> reports accurate "already finished".
	if _, err := ctrl.QueueForce(260, "", ""); err == nil || !strings.Contains(err.Error(), "already finished (ok,") {
		t.Fatalf("QueueForce(recent token=260) err = %v, want already finished", err)
	}
}

func TestQueueOverridesIgnoreAcquireStackLeasesForRunningFinishedAndDirectTargets(t *testing.T) {
	home := t.TempDir()
	cfg := config.Config{
		BudgetGB:        4.3,
		MinFreePct:      25,
		SettleSec:       0,
		PollSec:         60,
		Policy:          config.PolicyStatic,
		MinSamples:      3,
		P90SafetyMargin: 1.10,
	}

	// Pre-seed a restored ModeAcquire stack lease sharing the "verify-209:" prefix.
	stStore, err := store.Open(home, 20, 30)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	now := time.Now().UTC()
	if err := stStore.SaveLeases([]store.Lease{{
		ID:        10,
		Label:     "verify-209: restored-stack",
		Detached:  true,
		Since:     now,
		ExpiresAt: now.Add(time.Hour),
	}}); err != nil {
		t.Fatalf("SaveLeases: %v", err)
	}

	_, cancel, doneCh := startTestServer(t, home, cfg, 30*time.Second, func() (platform.MemoryMetrics, error) {
		return platform.MemoryMetrics{FreePct: 50, Pressure: platform.PressureNormal}, nil
	})
	defer func() {
		cancel()
		<-doneCh
	}()

	// Token=1 -> active ModeAcquire stack lease sharing the "verify-209:" prefix.
	lease1, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial lease1: %v", err)
	}
	defer lease1.Close()
	if resp, err := lease1.Send(daemon.ClientMsg{
		Type: "admit", Mode: gate.ModeAcquire, Class: config.ClassStack, Label: "verify-209: live-stack", TTLSec: 600, Detached: true,
	}); err != nil || resp.Type != "grant" || !resp.NonBlocking {
		t.Fatalf("admit lease1: resp=%+v err=%v", resp, err)
	}
	_ = lease1.Close()

	// Token=2 -> standalone active ModeAcquire stack lease (no ModeExec job shares its prefix).
	lease2, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial lease2: %v", err)
	}
	defer lease2.Close()
	if resp, err := lease2.Send(daemon.ClientMsg{
		Type: "admit", Mode: gate.ModeAcquire, Class: config.ClassStack, Label: "standalone-stack", TTLSec: 600, Detached: true,
	}); err != nil || resp.Type != "grant" || !resp.NonBlocking {
		t.Fatalf("admit lease2: resp=%+v err=%v", resp, err)
	}
	_ = lease2.Close()

	// Token=3 -> running ModeExec job sharing the "verify-209:" prefix.
	execJob, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial execJob: %v", err)
	}
	defer execJob.Close()
	execGrant, err := execJob.Send(daemon.ClientMsg{
		Type: "admit", Mode: gate.ModeExec, Label: "verify-209: integration", ExplicitGB: 2.0, Priority: gate.PriorityBackground, PID: os.Getpid(),
	})
	if err != nil || execGrant.Type != "grant" {
		t.Fatalf("admit execJob: resp=%+v err=%v", execGrant, err)
	}

	ctrl, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial ctrl: %v", err)
	}
	defer ctrl.Close()

	// 1. Shared prefix alongside active + restored ModeAcquire leases resolves cleanly to the running ModeExec job.
	forceRunning, err := ctrl.QueueForce(0, "", "verify-209")
	if err != nil || !forceRunning.AlreadyRunning || !forceRunning.Granted || forceRunning.ID != 3 || forceRunning.Label != "verify-209: integration" {
		t.Fatalf("QueueForce(prefix 'verify-209') = (%+v, %v), want AlreadyRunning=true ID=3", forceRunning, err)
	}
	bumpRunning, err := ctrl.QueueBump(0, "verify-209", "")
	if err != nil || !bumpRunning.AlreadyRunning || !bumpRunning.Granted || bumpRunning.ID != 3 || bumpRunning.Label != "verify-209: integration" {
		t.Fatalf("QueueBump(prefix 'verify-209') = (%+v, %v), want AlreadyRunning=true ID=3", bumpRunning, err)
	}

	// 2. Targeting a ModeAcquire lease's token or label directly returns "no queued job ..." (never alreadyRunning).
	if _, err := ctrl.QueueForce(1, "", ""); err == nil || !strings.Contains(err.Error(), "no queued job with id 1") {
		t.Fatalf("QueueForce(lease token=1) err = %v, want no queued job with id 1", err)
	}
	if _, err := ctrl.QueueBump(0, "", "2"); err == nil || !strings.Contains(err.Error(), "no queued job with id 2") {
		t.Fatalf("QueueBump(positional lease token='2') err = %v, want no queued job with id 2", err)
	}
	if _, err := ctrl.QueueForce(0, "verify-209: live-stack", ""); err == nil || !strings.Contains(err.Error(), `no queued job matching "verify-209: live-stack"`) {
		t.Fatalf("QueueForce(active lease label) err = %v, want no queued job", err)
	}
	if _, err := ctrl.QueueBump(0, "", "verify-209: restored-stack"); err == nil || !strings.Contains(err.Error(), `no queued job matching "verify-209: restored-stack"`) {
		t.Fatalf("QueueBump(restored lease label) err = %v, want no queued job", err)
	}
	if _, err := ctrl.QueueForce(0, "", "standalone-stack"); err == nil || !strings.Contains(err.Error(), `no queued job matching "standalone-stack"`) {
		t.Fatalf("QueueForce(standalone lease label) err = %v, want no queued job", err)
	}

	// 3. Complete the ModeExec job while shared-prefix (and even exact-label) ModeAcquire stack leases remain open:
	// force/bump must return "already finished (...)" error, NOT alreadyRunning.
	if ack, err := execJob.Send(daemon.ClientMsg{
		Type: "done", ID: execGrant.ID, PeakMB: 900, WaitMs: 0, DurationMs: 400, ExitCode: 0, Outcome: "ok",
	}); err != nil || ack.Type != "ok" {
		t.Fatalf("done execJob: resp=%+v err=%v", ack, err)
	}
	if _, err := ctrl.QueueForce(0, "", "verify-209"); err == nil || !strings.Contains(err.Error(), `job "verify-209: integration" [id:3] already finished (ok,`) {
		t.Fatalf("QueueForce(prefix after exec finished) err = %v, want already finished", err)
	}
	if _, err := ctrl.QueueBump(0, "verify-209", ""); err == nil || !strings.Contains(err.Error(), `job "verify-209: integration" [id:3] already finished (ok,`) {
		t.Fatalf("QueueBump(prefix after exec finished) err = %v, want already finished", err)
	}

	// Even an active ModeAcquire lease with the exact same label must not shadow the finished ModeExec job.
	sameLabelLease, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial sameLabelLease: %v", err)
	}
	defer sameLabelLease.Close()
	if resp, err := sameLabelLease.Send(daemon.ClientMsg{
		Type: "admit", Mode: gate.ModeAcquire, Class: config.ClassStack, Label: "verify-209: integration", TTLSec: 600, Detached: true,
	}); err != nil || resp.Type != "grant" {
		t.Fatalf("admit sameLabelLease: resp=%+v err=%v", resp, err)
	}
	if _, err := ctrl.QueueForce(0, "", "verify-209: integration"); err == nil || !strings.Contains(err.Error(), `job "verify-209: integration" [id:3] already finished (ok,`) {
		t.Fatalf("QueueForce(exact label with open acquire lease) err = %v, want already finished", err)
	}

	// 4. Releasing a ModeAcquire stack lease never records a terminal job history entry.
	if relResp, err := ctrl.Send(daemon.ClientMsg{Type: "release", Label: "standalone-stack"}); err != nil || !relResp.Released {
		t.Fatalf("release standalone-stack: resp=%+v err=%v", relResp, err)
	}
	if _, err := ctrl.QueueForce(2, "", ""); err == nil || !strings.Contains(err.Error(), "no queued job with id 2") {
		t.Fatalf("QueueForce(released lease token=2) err = %v, want no queued job", err)
	}
	if _, err := ctrl.QueueForce(0, "", "standalone-stack"); err == nil || !strings.Contains(err.Error(), `no queued job matching "standalone-stack"`) {
		t.Fatalf("QueueForce(released lease label) err = %v, want no queued job", err)
	}
}

func TestDaemonStatsWithLimitAndStructuredTerminalErrors(t *testing.T) {
	home := t.TempDir()
	stStore, err := store.Open(home, 20, 90)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	now := time.Now().UTC()
	for i := 1; i <= 6; i++ {
		key := fmt.Sprintf("dir:/repo\ntask-%02d", i)
		for s := 0; s < i; s++ {
			stStore.RecordSample(key, fmt.Sprintf("task-%02d", i), store.Sample{
				Timestamp:  now.Add(-time.Minute),
				PeakMB:     400 + i*50,
				DurationMs: 800,
				Outcome:    "ok",
			})
		}
	}
	if err := stStore.SaveSamples(); err != nil {
		t.Fatalf("SaveSamples: %v", err)
	}

	cfg := config.Config{
		BudgetGB:        4.3,
		MinFreePct:      25,
		SettleSec:       0,
		PollSec:         60,
		Policy:          config.PolicyStatic,
		MinSamples:      3,
		P90SafetyMargin: 1.10,
	}
	_, cancel, doneCh := startTestServer(t, home, cfg, 30*time.Second, func() (platform.MemoryMetrics, error) {
		return platform.MemoryMetrics{FreePct: 50, Pressure: platform.PressureNormal}, nil
	})
	defer func() {
		cancel()
		<-doneCh
	}()

	ctrl, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial ctrl: %v", err)
	}
	defer ctrl.Close()

	// StatsWithLimit over daemon socket returns top 3 while LearnedTotalCount == 6.
	limited, err := ctrl.StatsWithLimit(false, 0, 3)
	if err != nil {
		t.Fatalf("StatsWithLimit(3): %v", err)
	}
	if limited.LearnedTotalCount != 6 || len(limited.Learned) != 3 {
		t.Fatalf("StatsWithLimit(3): total=%d len=%d, want 6 and 3", limited.LearnedTotalCount, len(limited.Learned))
	}
	if limited.Learned[0].Label != "task-06" || limited.Learned[2].Label != "task-04" {
		t.Fatalf("StatsWithLimit(3) wrong sort order: %+v", limited.Learned)
	}

	// Unlimited Stats returns all 6.
	full, err := ctrl.Stats(false, 0)
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if full.LearnedTotalCount != 6 || len(full.Learned) != 6 {
		t.Fatalf("Stats(): total=%d len=%d, want 6 and 6", full.LearnedTotalCount, len(full.Learned))
	}

	// Job 1 completes with outcome=ok -> QueueForce returns structured QueueOverrideError.
	okJob, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial okJob: %v", err)
	}
	defer okJob.Close()
	g1, err := okJob.Send(daemon.ClientMsg{
		Type: "admit", Mode: gate.ModeExec, Label: "unit-ok", ExplicitGB: 4.0, Priority: gate.PriorityBackground, PID: os.Getpid(),
	})
	if err != nil || g1.Type != "grant" {
		t.Fatalf("admit okJob: %+v %v", g1, err)
	}

	// Queue a second job and cancel it before admission (token=2).
	canceledJob, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial canceledJob: %v", err)
	}
	if resp, err := canceledJob.Send(daemon.ClientMsg{
		Type: "admit", Mode: gate.ModeExec, Label: "unit-canceled", ExplicitGB: 4.0, Priority: gate.PriorityBackground, PID: os.Getpid(),
	}); err != nil || resp.Type != "wait" {
		t.Fatalf("admit canceledJob: %+v %v", resp, err)
	}
	_ = canceledJob.Close()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		st, err := ctrl.Status()
		if err == nil && len(st.Waiting) == 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	if ack, err := okJob.Send(daemon.ClientMsg{
		Type: "done", ID: g1.ID, PeakMB: 600, WaitMs: 0, DurationMs: 200, ExitCode: 0, Outcome: "ok",
	}); err != nil || ack.Type != "ok" {
		t.Fatalf("done okJob: %+v %v", ack, err)
	}

	// Job 3 completes with failure (exit 1).
	failJob, err := daemon.Dial(home)
	if err != nil {
		t.Fatalf("Dial failJob: %v", err)
	}
	defer failJob.Close()
	g3, err := failJob.Send(daemon.ClientMsg{
		Type: "admit", Mode: gate.ModeExec, Label: "unit-fail", ExplicitGB: 1.0, Priority: gate.PriorityBackground, PID: os.Getpid(),
	})
	if err != nil || g3.Type != "grant" {
		t.Fatalf("admit failJob: %+v %v", g3, err)
	}
	if ack, err := failJob.Send(daemon.ClientMsg{
		Type: "done", ID: g3.ID, PeakMB: 600, WaitMs: 0, DurationMs: 200, ExitCode: 1, Outcome: "failed",
	}); err != nil || ack.Type != "ok" {
		t.Fatalf("done failJob: %+v %v", ack, err)
	}

	_, err = ctrl.QueueForce(1, "", "")
	var qErr *daemon.QueueOverrideError
	if !errors.As(err, &qErr) || !qErr.AlreadyFinished || qErr.TerminalState != "completed" || qErr.Outcome != "ok" || qErr.ID != 1 || qErr.Label != "unit-ok" {
		t.Fatalf("QueueForce(ok job) error = %+v, want alreadyFinished completed/ok", qErr)
	}

	_, err = ctrl.QueueBump(2, "", "")
	qErr = nil
	if !errors.As(err, &qErr) || !qErr.AlreadyFinished || qErr.TerminalState != "canceled" || qErr.Outcome != "" || qErr.ID != 2 || qErr.Label != "unit-canceled" {
		t.Fatalf("QueueBump(canceled job) error = %+v, want alreadyFinished canceled", qErr)
	}

	_, err = ctrl.QueueForce(3, "", "")
	qErr = nil
	if !errors.As(err, &qErr) || !qErr.AlreadyFinished || qErr.TerminalState != "completed" || qErr.Outcome != "failed" || qErr.ID != 3 || qErr.Label != "unit-fail" {
		t.Fatalf("QueueForce(failed job) error = %+v, want alreadyFinished completed/failed", qErr)
	}
}
