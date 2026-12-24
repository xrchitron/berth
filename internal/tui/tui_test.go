package tui

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/xrchitron/berth/internal/daemon"
	"github.com/xrchitron/berth/internal/gate"
	"github.com/xrchitron/berth/internal/platform"
	"github.com/xrchitron/berth/internal/setup"
	"github.com/xrchitron/berth/internal/store"
)

func sampleSnapshot() Snapshot {
	now := time.Date(2026, 12, 16, 14, 30, 0, 0, time.UTC)
	okBool := true
	falseBool := false
	cpuPct := 24
	return Snapshot{
		Version:   "0.1.0",
		UpdatedAt: now,
		Status: &daemon.StatusResponse{
			DaemonVersion: "0.1.0",
			DaemonPID:     4242,
			Mode:          "daemon",
			Policy:        "learned",
			BudgetMB:      4403, // ~4.3 GB
			HeldMB:        2150, // ~2.1 GB
			RemainingMB:   2253,
			MinFreePct:    20,
			MaxCPUPct:     0,
			CPUPct:        &cpuPct,
			CPUs:          10,
			Memory: platform.MemoryMetrics{
				FreePct:      46,
				Pressure:     platform.PressureNormal,
				CPUPct:       24,
				CPUs:         10,
				CPUSupported: true,
				CPUSource:    "host_statistics",
			},
			Swap: "total = 2048.00M  used = 512.00M  free = 1536.00M  (encrypted)",
			Running: []daemon.HolderView{
				{
					ID:             1,
					Label:          "unit tests (api)",
					Source:         "claude",
					EstimateMB:     1843,
					CurrentMB:      1229,
					EstimateSource: "learned-p90",
					PID:            9001,
					ElapsedSec:     14,
				},
			},
			Leases: []daemon.LeaseView{
				{
					ID:           10,
					Label:        "dev-stack",
					WeightMB:     0,
					NonBlocking:  true,
					SessionID:    "sess-alpha-01",
					HeldSec:      600,
					ExpiresInSec: 2520,
				},
				{
					ID:           11,
					Label:        "redis-cache",
					WeightMB:     0,
					NonBlocking:  true,
					SessionID:    "sess-beta-02",
					HeldSec:      120,
					ExpiresInSec: 1680,
				},
			},
			Waiting: []gate.WaiterSnapshot{
				{
					ID:         21,
					Mode:       gate.ModeExec,
					PID:        9010,
					Position:   1,
					Label:      "webpack prod build",
					Priority:   gate.PriorityInteractive,
					EstimateMB: 2560,
					QueuedAt:   now.Add(-12 * time.Second),
					Reason:     "memory budget (2.1/4.3 GB held)",
				},
				{
					ID:         22,
					Mode:       gate.ModeExec,
					PID:        9011,
					Position:   2,
					Label:      "background lint sweep",
					Priority:   gate.PriorityBackground,
					EstimateMB: 1024,
					QueuedAt:   now.Add(-45 * time.Second),
					Reason:     "queued behind interactive job",
				},
			},
			TestProcesses: []platform.RunningProcess{
				{PID: 888, Elapsed: "00:12", Command: "jest --maxWorkers=2"},
			},
			ComposeProjects: []platform.ComposeProject{
				{Project: "local-dev", Containers: 4, OldestStatus: "Up 15 minutes"},
			},
		},
		Stats: &daemon.StatsResponse{
			Policy:          "learned",
			MinSamples:      3,
			P90SafetyMargin: 1.20,
			Learned: []daemon.LearnedKeyStat{
				{
					Key:            "go-test",
					Display:        "go test ./...",
					SampleCount:    12,
					EstimateMB:     1536,
					EstimateSource: "learned-p90",
					LastPeakMB:     1280,
				},
				{
					Key:            "vite-build",
					Display:        "pnpm build",
					SampleCount:    8,
					EstimateMB:     2560,
					EstimateSource: "learned-p90",
					LastPeakMB:     2200,
				},
			},
			Telemetry: daemon.TelemetrySummary{
				TotalRuns:          24,
				LearnedRuns:        20,
				StaticRuns:         4,
				CoveragePct:        95.8,
				AvgErrorMB:         142,
				TotalWaitMs:        18000,
				CriticalExcursions: 0,
				Recent: []store.TelemetryEntry{
					{
						Timestamp:      now.Add(-2 * time.Minute),
						Label:          "go test ./...",
						EstimateMB:     1536,
						EstimateSource: "learned-p90",
						PeakMB:         1300,
						WaitMs:         1200,
						Outcome:        "ok",
					},
				},
			},
			Shadow: daemon.ShadowSummary{
				TotalRuns:           6,
				CoveragePct:         91.5,
				FootprintSuccessPct: 100.0,
				AvgSavedWeightMB:    410,
				AvgWaitDeltaMs:      -250,
				WouldWaitCount:      1,
				CriticalExcursions:  0,
			},
		},
		Doctor: &setup.DoctorReport{
			OK:        true,
			Version:   "0.1.0",
			OS:        "darwin",
			Arch:      "arm64",
			BerthHome: "/tmp/berth-test-home",
			Checks: []setup.DoctorCheck{
				{ID: "metrics", Status: "ok", Summary: "footprint=proc_pid_rusage, free=memory_pressure (46%)"},
				{ID: "daemon", Status: "ok", Summary: "running (version 0.1.0, pid 4242)"},
				{ID: "hook.claude", Status: "ok", Installed: &okBool, Summary: "installed (/usr/local/bin/berth)"},
				{ID: "hook.codex", Status: "warn", Installed: &falseBool, Summary: "not installed (run `berth setup`)"},
				{ID: "hook.agy", Status: "ok", Installed: &okBool, Summary: "installed (/usr/local/bin/berth)"},
				{ID: "skills", Status: "ok", Installed: &okBool, Summary: "installed for all 3 agents"},
			},
		},
	}
}

type stubBackend struct {
	snap       Snapshot
	fetchCount int
	bumpedIDs  []uint64
	forcedIDs  []uint64
}

func (s *stubBackend) Fetch(_ context.Context) Snapshot {
	s.fetchCount++
	return s.snap
}

func (s *stubBackend) ReleaseLease(label string, _ bool) (string, error) {
	return "Released " + label, nil
}

func (s *stubBackend) BumpWaiter(id uint64) (string, error) {
	s.bumpedIDs = append(s.bumpedIDs, id)
	return "Bumped waiter", nil
}

func (s *stubBackend) ForceWaiter(id uint64) (string, error) {
	s.forcedIDs = append(s.forcedIDs, id)
	return "Force-started waiter", nil
}

func (s *stubBackend) ResetSamples() (string, error) {
	return "Reset samples", nil
}

func (s *stubBackend) RunSetup(remove bool) (string, error) {
	if remove {
		return "Removed hooks", nil
	}
	return "Installed hooks", nil
}

func TestRenderAllTabsStayWithinViewportBounds(t *testing.T) {
	snap := sampleSnapshot()
	viewports := []struct {
		name string
		w, h int
	}{
		{"narrow popup 72x20", 72, 20},
		{"wide terminal 120x36", 120, 36},
	}
	tabs := []struct {
		tab      Tab
		expected []string
	}{
		{TabQueue, []string{"BERTH v0.1.0", "NORMAL", "2.1/4.3 GB", "RAM 46% free", "CPU 24% (10c, info)", "unit tests", "dev-stack", "webpack prod build"}},
		{TabLearned, []string{"COMMAND", "SAMPLES", "ESTIMATE", "LAST PEAK", "SOURCE", "pnpm build", "go test ./..."}},
		{TabTelemetry, []string{"SCHEDULING TELEMETRY", "95.8%", "SHADOW COUNTERFACTUAL", "RECENT RUNS"}},
		{TabDoctor, []string{"SETUP & DOCTOR", "metrics", "daemon", "hook.claude", "hook.codex", "hook.agy", "skills"}},
	}

	for _, vp := range viewports {
		for _, tc := range tabs {
			m := NewModel(vp.w, vp.h, false)
			m.SetSnapshot(snap)
			m.Tab = tc.tab

			frame := m.RenderFrame()
			lines := strings.Split(strings.TrimSuffix(frame, "\n"), "\n")
			if len(lines) != vp.h {
				t.Fatalf("%s tab %d: got %d rows, want exact %d", vp.name, tc.tab, len(lines), vp.h)
			}
			for i, line := range lines {
				if vl := visibleLen(line); vl > vp.w {
					t.Errorf("%s tab %d row %d exceeded width %d (got %d): %q", vp.name, tc.tab, i, vp.w, vl, stripANSI(line))
				}
			}

			plain := stripANSI(frame)
			for _, want := range tc.expected {
				if !strings.Contains(plain, want) {
					t.Errorf("%s tab %d missing %q in rendered frame:\n%s", vp.name, tc.tab, want, plain)
				}
			}
		}
	}
}

func TestNoColorModeEmitsZeroANSIEscapes(t *testing.T) {
	m := NewModel(80, 24, true)
	m.SetSnapshot(sampleSnapshot())

	for tab := TabQueue; tab < tabCount; tab++ {
		m.Tab = tab
		out := m.RenderOnce()
		if strings.Contains(out, "\x1b[") {
			t.Fatalf("tab %d emitted ANSI escape sequence in no-color mode: %q", tab, out)
		}
	}
}

func TestLeaseReleaseConfirmationStateMachine(t *testing.T) {
	m := NewModel(80, 24, true)
	m.SetSnapshot(sampleSnapshot())

	// Move selection from first lease ("dev-stack") to second lease ("redis-cache").
	m.HandleKey(Key{Kind: KeyRune, Rune: 'j'})
	if m.SelectedLease != 1 {
		t.Fatalf("SelectedLease = %d, want 1", m.SelectedLease)
	}

	// Press 'x' to open inline confirmation prompt.
	cmd := m.HandleKey(Key{Kind: KeyRune, Rune: 'x'})
	if cmd.Action != nil || m.Confirm == nil {
		t.Fatalf("expected inline confirmation prompt, got cmd=%+v confirm=%+v", cmd, m.Confirm)
	}
	if m.Confirm.Kind != ActionReleaseLease || m.Confirm.Target != "redis-cache" {
		t.Fatalf("unexpected confirm prompt: %+v", m.Confirm)
	}
	if !strings.Contains(m.RenderFrame(), `Release stack lease "redis-cache"? [y/N]`) {
		t.Fatalf("footer missing confirmation prompt:\n%s", m.RenderFrame())
	}

	// Unrelated keys while confirming must not quit or switch tabs.
	if cmd := m.HandleKey(Key{Kind: KeyRune, Rune: 'q'}); cmd.Quit || m.Confirm == nil {
		t.Fatalf("expected 'q' to be ignored during confirmation, got cmd=%+v confirm=%+v", cmd, m.Confirm)
	}
	if cmd := m.HandleKey(Key{Kind: KeyRune, Rune: '2'}); m.Tab != TabQueue || cmd.Action != nil {
		t.Fatalf("expected tab switch to be ignored during confirmation")
	}

	// Pressing 'n' cancels confirmation cleanly.
	m.HandleKey(Key{Kind: KeyRune, Rune: 'n'})
	if m.Confirm != nil {
		t.Fatalf("expected confirmation cleared after 'n'")
	}

	// Re-open confirmation and press 'y' to trigger ActionReleaseLease.
	m.HandleKey(Key{Kind: KeyRune, Rune: 'x'})
	cmd = m.HandleKey(Key{Kind: KeyRune, Rune: 'y'})
	if cmd.Action == nil || cmd.Action.Kind != ActionReleaseLease || cmd.Action.Target != "redis-cache" {
		t.Fatalf("expected ActionReleaseLease for redis-cache, got %+v", cmd)
	}
	if m.Confirm != nil {
		t.Fatalf("expected confirmation cleared after confirming")
	}
}

func TestLearnedResetAndDoctorSetupConfirmationsAndNavigation(t *testing.T) {
	m := NewModel(80, 24, true)
	m.SetSnapshot(sampleSnapshot())

	// Tab cycling via Tab / Shift-Tab / digits / h / l.
	m.HandleKey(Key{Kind: KeyTab})
	if m.Tab != TabLearned {
		t.Fatalf("Tab after KeyTab = %d, want TabLearned", m.Tab)
	}
	// Reset learned samples with 'X' + 'y'.
	m.HandleKey(Key{Kind: KeyRune, Rune: 'X'})
	if m.Confirm == nil || m.Confirm.Kind != ActionResetSamples {
		t.Fatalf("expected ActionResetSamples confirm prompt on TabLearned, got %+v", m.Confirm)
	}
	cmd := m.HandleKey(Key{Kind: KeyRune, Rune: 'Y'})
	if cmd.Action == nil || cmd.Action.Kind != ActionResetSamples {
		t.Fatalf("expected ActionResetSamples on 'Y', got %+v", cmd)
	}

	// Jump to Doctor tab with '4', confirm 'i' (install) and 'u' (remove).
	m.HandleKey(Key{Kind: KeyRune, Rune: '4'})
	if m.Tab != TabDoctor {
		t.Fatalf("Tab after '4' = %d, want TabDoctor", m.Tab)
	}
	m.HandleKey(Key{Kind: KeyRune, Rune: 'i'})
	cmd = m.HandleKey(Key{Kind: KeyRune, Rune: 'y'})
	if cmd.Action == nil || cmd.Action.Kind != ActionSetupInstall {
		t.Fatalf("expected ActionSetupInstall, got %+v", cmd)
	}
	m.HandleKey(Key{Kind: KeyRune, Rune: 'u'})
	cmd = m.HandleKey(Key{Kind: KeyRune, Rune: 'y'})
	if cmd.Action == nil || cmd.Action.Kind != ActionSetupRemove {
		t.Fatalf("expected ActionSetupRemove, got %+v", cmd)
	}

	// Help toggle, refresh, and quit.
	m.HandleKey(Key{Kind: KeyRune, Rune: '?'})
	if !m.ShowHelp || !strings.Contains(m.RenderFrame(), "Keys:") {
		t.Fatalf("expected '?' to display keybinding help footer")
	}
	if cmd := m.HandleKey(Key{Kind: KeyRune, Rune: ' '}); !cmd.Refresh {
		t.Fatalf("expected Space to request immediate refresh")
	}
	if cmd := m.HandleKey(Key{Kind: KeyEsc}); !cmd.Quit {
		t.Fatalf("expected Esc to request quit")
	}
}

func TestParseKeyHandlesRawAndEscapeSequences(t *testing.T) {
	cases := []struct {
		name     string
		in       []byte
		wantKind KeyKind
		wantRune rune
		wantCons int
	}{
		{"rune q", []byte("q"), KeyRune, 'q', 1},
		{"ctrl-c", []byte{0x03}, KeyCtrlC, 0, 1},
		{"tab", []byte{'\t'}, KeyTab, 0, 1},
		{"bare esc", []byte{0x1b}, KeyEsc, 0, 1},
		{"arrow up CSI", []byte("\x1b[A"), KeyUp, 0, 3},
		{"arrow down CSI", []byte("\x1b[B"), KeyDown, 0, 3},
		{"shift-tab", []byte("\x1b[Z"), KeyShiftTab, 0, 3},
		{"arrow left SS3", []byte("\x1bOD"), KeyLeft, 0, 3},
		{"unknown CSI skipped", []byte("\x1b[15~"), KeyNone, 0, 5},
		{"utf8 multibyte rune", []byte("測"), KeyRune, '測', len("測")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			k, n := ParseKey(tc.in)
			if k.Kind != tc.wantKind || k.Rune != tc.wantRune || n != tc.wantCons {
				t.Fatalf("ParseKey(%q) = (%+v, %d), want (%v %q, %d)", tc.in, k, n, tc.wantKind, tc.wantRune, tc.wantCons)
			}
		})
	}
}

func TestRunOnceHonorsNoColorEnvAndSkipsAltScreen(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	backend := &stubBackend{snap: sampleSnapshot()}
	var out bytes.Buffer

	err := Run(context.Background(), backend, Options{
		Once:   true,
		Width:  80,
		Height: 24,
		Stdout: &out,
	})
	if err != nil {
		t.Fatalf("Run(--once) failed: %v", err)
	}
	if backend.fetchCount != 1 {
		t.Fatalf("fetchCount = %d, want 1", backend.fetchCount)
	}
	rendered := out.String()
	if strings.Contains(rendered, "\x1b[?1049h") {
		t.Fatalf("Run(--once) must not emit alternate screen sequence")
	}
	if strings.Contains(rendered, "\x1b[") {
		t.Fatalf("Run(--once) with NO_COLOR=1 must not emit ANSI color codes")
	}
	if !strings.Contains(rendered, "BERTH v0.1.0") || !strings.Contains(rendered, "dev-stack") {
		t.Fatalf("unexpected --once snapshot output:\n%s", rendered)
	}
}

func TestNonFileStdoutRendersSingleSnapshotWithoutEnteringRawMode(t *testing.T) {
	backend := &stubBackend{snap: sampleSnapshot()}
	var out bytes.Buffer

	if err := Run(context.Background(), backend, Options{
		Once:   false,
		Width:  72,
		Height: 20,
		Stdout: &out,
	}); err != nil {
		t.Fatalf("Run(non-file stdout) failed: %v", err)
	}
	if strings.Contains(out.String(), "\x1b[?1049h") {
		t.Fatalf("non-file stdout must not enter alternate screen")
	}
}

func TestS7QueueNavigationBumpAndForceConfirmFlow(t *testing.T) {
	m := NewModel(100, 28, true)
	snap := sampleSnapshot()
	snap.Status.Memory.Pressure = platform.PressureWarn
	snap.Status.Running[0].Forced = true
	snap.Status.Waiting[0].Promoted = true
	m.SetSnapshot(snap)

	// 2 leases (rows 0, 1) + 2 waiters (rows 2, 3). Move down to waiter #2 (row 3).
	m.HandleKey(Key{Kind: KeyRune, Rune: 'j'}) // lease 1
	m.HandleKey(Key{Kind: KeyRune, Rune: 'j'}) // waiter 0 (id 21)
	m.HandleKey(Key{Kind: KeyRune, Rune: 'j'}) // waiter 1 (id 22)
	if m.selectedLeaseIndex() != -1 || m.selectedWaiterIndex() != 1 {
		t.Fatalf("expected waiter index 1, got lease=%d waiter=%d", m.selectedLeaseIndex(), m.selectedWaiterIndex())
	}

	frame := m.RenderFrame()
	for _, want := range []string{"[forced]", "promoted", "▸ #2 [id:22 background] background lint sweep", "b bump · f force"} {
		if !strings.Contains(frame, want) {
			t.Errorf("rendered frame missing %q:\n%s", want, frame)
		}
	}

	// Pressing 'b' immediately emits ActionBumpWaiter with WaiterID=22.
	cmd := m.HandleKey(Key{Kind: KeyRune, Rune: 'b'})
	if cmd.Action == nil || cmd.Action.Kind != ActionBumpWaiter || cmd.Action.WaiterID != 22 {
		t.Fatalf("expected immediate ActionBumpWaiter(22), got %+v", cmd)
	}

	// Pressing 'f' opens inline [y/N] confirmation showing label, weight, held/budget, and pressure.
	cmd = m.HandleKey(Key{Kind: KeyRune, Rune: 'f'})
	if cmd.Action != nil || m.Confirm == nil || m.Confirm.Kind != ActionForceWaiter || m.Confirm.WaiterID != 22 {
		t.Fatalf("expected ActionForceWaiter confirm prompt, got cmd=%+v confirm=%+v", cmd, m.Confirm)
	}
	for _, want := range []string{`Force-start "background lint sweep"`, "1.0 GB", "held 2.1/4.3 GB", "pressure warn", "[y/N]"} {
		if !strings.Contains(m.Confirm.Message, want) {
			t.Errorf("force confirm message %q missing %q", m.Confirm.Message, want)
		}
	}

	// Cancel with 'n', then re-open and confirm with 'y'.
	m.HandleKey(Key{Kind: KeyRune, Rune: 'n'})
	if m.Confirm != nil {
		t.Fatalf("expected confirm cleared after 'n'")
	}
	m.HandleKey(Key{Kind: KeyRune, Rune: 'f'})
	cmd = m.HandleKey(Key{Kind: KeyRune, Rune: 'y'})
	if cmd.Action == nil || cmd.Action.Kind != ActionForceWaiter || cmd.Action.WaiterID != 22 {
		t.Fatalf("expected ActionForceWaiter(22) after 'y', got %+v", cmd)
	}

	// Verify executeAction wires BumpWaiter and ForceWaiter to Backend.
	backend := &stubBackend{snap: snap}
	executeAction(context.Background(), backend, m, &ConfirmPrompt{Kind: ActionBumpWaiter, WaiterID: 22})
	executeAction(context.Background(), backend, m, &ConfirmPrompt{Kind: ActionForceWaiter, WaiterID: 22})
	if len(backend.bumpedIDs) != 1 || backend.bumpedIDs[0] != 22 || len(backend.forcedIDs) != 1 || backend.forcedIDs[0] != 22 {
		t.Fatalf("unexpected backend calls: bumped=%v forced=%v", backend.bumpedIDs, backend.forcedIDs)
	}
}

func TestNonBlockingStackRenderingAndKeyScopingInTUI(t *testing.T) {
	m := NewModel(100, 28, true)
	snap := sampleSnapshot()
	snap.Status.Running = append(snap.Status.Running, daemon.HolderView{
		ID:             2,
		Label:          "docker compose up",
		Source:         "cli",
		EstimateMB:     1536,
		CurrentMB:      1024,
		EstimateSource: "class",
		PID:            9002,
		ElapsedSec:     30,
		NonBlocking:    true,
	})
	m.SetSnapshot(snap)

	frame := m.RenderFrame()
	if !strings.Contains(frame, "non-blocking") {
		t.Fatalf("expected non-blocking label on stack leases in:\n%s", frame)
	}
	if !strings.Contains(frame, "[non-blocking]") {
		t.Fatalf("expected [non-blocking] tag on stack running job in:\n%s", frame)
	}
	if strings.Contains(frame, "0.0 GB") {
		t.Fatalf("TUI should not display 0.0 GB for stack leases:\n%s", frame)
	}

	// Row 0 is a STACK LEASE: pressing 'b' or 'f' must be a no-op (only 'x' acts on leases).
	if m.selectedLeaseIndex() != 0 || m.selectedWaiterIndex() != -1 {
		t.Fatalf("expected initial selection on lease 0, got lease=%d waiter=%d", m.selectedLeaseIndex(), m.selectedWaiterIndex())
	}
	if cmd := m.HandleKey(Key{Kind: KeyRune, Rune: 'b'}); cmd.Action != nil || m.Confirm != nil {
		t.Fatalf("pressing 'b' on a stack lease should be a no-op, got cmd=%+v confirm=%+v", cmd, m.Confirm)
	}
	if cmd := m.HandleKey(Key{Kind: KeyRune, Rune: 'f'}); cmd.Action != nil || m.Confirm != nil {
		t.Fatalf("pressing 'f' on a stack lease should be a no-op, got cmd=%+v confirm=%+v", cmd, m.Confirm)
	}

	// Move to WAITING QUEUE row 0 (index 2): pressing 'x' must be a no-op (only 'b'/'f' act on waiters).
	m.HandleKey(Key{Kind: KeyRune, Rune: 'j'})
	m.HandleKey(Key{Kind: KeyRune, Rune: 'j'})
	if m.selectedLeaseIndex() != -1 || m.selectedWaiterIndex() != 0 {
		t.Fatalf("expected waiter 0 selected, got lease=%d waiter=%d", m.selectedLeaseIndex(), m.selectedWaiterIndex())
	}
	if cmd := m.HandleKey(Key{Kind: KeyRune, Rune: 'x'}); cmd.Action != nil || m.Confirm != nil {
		t.Fatalf("pressing 'x' on a waiting row should be a no-op, got cmd=%+v confirm=%+v", cmd, m.Confirm)
	}
}

func TestStaleConfirmClearedWhenWaiterOrLeaseDisappearsOnSnapshotRefresh(t *testing.T) {
	m := NewModel(100, 28, true)
	snap := sampleSnapshot()
	m.SetSnapshot(snap)

	// Open force confirm for waiter #2 (id 22).
	m.HandleKey(Key{Kind: KeyRune, Rune: 'j'}) // lease 1
	m.HandleKey(Key{Kind: KeyRune, Rune: 'j'}) // waiter 0 (id 21)
	m.HandleKey(Key{Kind: KeyRune, Rune: 'j'}) // waiter 1 (id 22)
	m.HandleKey(Key{Kind: KeyRune, Rune: 'f'})
	if m.Confirm == nil || m.Confirm.Kind != ActionForceWaiter || m.Confirm.WaiterID != 22 {
		t.Fatalf("expected ActionForceWaiter(22) confirm, got %+v", m.Confirm)
	}

	// Snapshot refreshes with waiter 22 gone (auto-admitted into Running).
	nextSnap := sampleSnapshot()
	nextSnap.Status.Waiting = nextSnap.Status.Waiting[:1]
	m.SetSnapshot(nextSnap)
	if m.Confirm != nil {
		t.Fatalf("expected stale force confirm cleared, got %+v", m.Confirm)
	}
	if m.FlashError || !strings.Contains(m.Flash, "already left the waiting queue") {
		t.Fatalf("expected neutral flash notice, got flash=%q err=%v", m.Flash, m.FlashError)
	}
	// Pressing 'y' after stale confirm cleared must NOT fire ForceWaiter.
	if cmd := m.HandleKey(Key{Kind: KeyRune, Rune: 'y'}); cmd.Action != nil {
		t.Fatalf("pressing 'y' after stale confirm cleared should not trigger action, got %+v", cmd)
	}

	// Open release confirm for lease 0 ("dev-stack"), then refresh with leases empty.
	m.SelectedQueueRow = 0
	m.HandleKey(Key{Kind: KeyRune, Rune: 'x'})
	if m.Confirm == nil || m.Confirm.Kind != ActionReleaseLease || m.Confirm.Target != "dev-stack" {
		t.Fatalf("expected ActionReleaseLease confirm, got %+v", m.Confirm)
	}
	emptyLeaseSnap := sampleSnapshot()
	emptyLeaseSnap.Status.Leases = nil
	m.SetSnapshot(emptyLeaseSnap)
	if m.Confirm != nil || m.FlashError || !strings.Contains(m.Flash, "no longer active") {
		t.Fatalf("expected stale lease confirm cleared with neutral flash, got confirm=%+v flash=%q err=%v", m.Confirm, m.Flash, m.FlashError)
	}
}

func TestHighCPURendersPurelyInformationalWithoutRedOrBusyBadge(t *testing.T) {
	snap := sampleSnapshot()
	fullCPU := 100
	snap.Status.CPUPct = &fullCPU
	snap.Status.MaxCPUPct = 90 // even against a legacy daemon payload
	snap.Status.Memory.CPUPct = 100

	m := NewModel(100, 28, false)
	m.SetSnapshot(snap)
	frame := m.RenderOnce()

	var cpuLine string
	for _, line := range strings.Split(frame, "\n") {
		if strings.HasPrefix(stripANSI(line), "CPU ") {
			cpuLine = line
			break
		}
	}
	if cpuLine == "" {
		t.Fatalf("CPU header line not found in frame:\n%s", stripANSI(frame))
	}
	plain := stripANSI(cpuLine)
	if !strings.Contains(plain, "CPU 100% (10c, info)") {
		t.Fatalf("CPU line = %q, want 'CPU 100%% (10c, info)'", plain)
	}
	if strings.Contains(plain, "[BUSY]") || strings.Contains(plain, "≤") {
		t.Fatalf("CPU line should not contain gating badge/threshold: %q", plain)
	}
	if strings.Contains(cpuLine, ansiRed) || strings.Contains(cpuLine, ansiYellow) {
		t.Fatalf("CPU line should not use error/warning ANSI color at 100%% CPU: %q", cpuLine)
	}
}
