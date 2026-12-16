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
			MaxCPUPct:     90,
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
					WeightMB:     2048,
					SessionID:    "sess-alpha-01",
					HeldSec:      600,
					ExpiresInSec: 2520,
				},
				{
					ID:           11,
					Label:        "redis-cache",
					WeightMB:     512,
					SessionID:    "sess-beta-02",
					HeldSec:      120,
					ExpiresInSec: 1680,
				},
			},
			Waiting: []gate.WaiterSnapshot{
				{
					Position:   1,
					Label:      "webpack prod build",
					Priority:   gate.PriorityInteractive,
					EstimateMB: 2560,
					QueuedAt:   now.Add(-12 * time.Second),
					Reason:     "memory budget (2.1/4.3 GB held)",
				},
				{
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
}

func (s *stubBackend) Fetch(_ context.Context) Snapshot {
	s.fetchCount++
	return s.snap
}

func (s *stubBackend) ReleaseLease(label string, _ bool) (string, error) {
	return "Released " + label, nil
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
		{TabQueue, []string{"BERTH v0.1.0", "NORMAL", "2.1/4.3 GB", "RAM 46% free", "CPU 24% (10c, ≤90%)", "unit tests", "dev-stack", "webpack prod build"}},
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
