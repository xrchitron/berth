package tui

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/xrchitron/berth/internal/config"
	"github.com/xrchitron/berth/internal/daemon"
	"github.com/xrchitron/berth/internal/gate"
	"github.com/xrchitron/berth/internal/setup"
)

// Tab selects one of the four dashboard views.
type Tab int

const (
	TabQueue Tab = iota
	TabLearned
	TabTelemetry
	TabDoctor
	tabCount
)

// ActionKind identifies a confirmed mutating action triggered from the TUI.
type ActionKind int

const (
	ActionNone ActionKind = iota
	ActionReleaseLease
	ActionBumpWaiter
	ActionForceWaiter
	ActionResetSamples
	ActionSetupInstall
	ActionSetupRemove
)

// ConfirmPrompt represents an inline [y/N] confirmation bar in the footer (or immediate action request).
type ConfirmPrompt struct {
	Kind     ActionKind
	Target   string
	WaiterID uint64
	Shadow   bool
	Message  string
}

// Command describes a side effect requested by Model.HandleKey.
type Command struct {
	Quit    bool
	Refresh bool
	Action  *ConfirmPrompt
}

// Snapshot holds one consistent refresh of daemon status, learned stats, and doctor checks.
type Snapshot struct {
	Version   string
	Status    *daemon.StatusResponse
	Stats     *daemon.StatsResponse
	Doctor    *setup.DoctorReport
	UpdatedAt time.Time
	Error     string
}

// Backend supplies live data and mutating actions for the interactive TUI.
type Backend interface {
	Fetch(ctx context.Context) Snapshot
	ReleaseLease(label string, shadow bool) (string, error)
	BumpWaiter(id uint64) (string, error)
	ForceWaiter(id uint64) (string, error)
	ResetSamples() (string, error)
	RunSetup(remove bool) (string, error)
}

// Model holds pure UI state so rendering and key handling are deterministic and testable.
type Model struct {
	Tab              Tab
	Width            int
	Height           int
	NoColor          bool
	Snapshot         Snapshot
	SelectedQueueRow int
	SelectedLease    int
	SelectedWaiter   int
	SelectedWeight   int
	ShowHelp         bool
	Confirm          *ConfirmPrompt
	Flash            string
	FlashError       bool
}

// NewModel creates a dashboard model with sane viewport defaults.
func NewModel(width, height int, noColor bool) *Model {
	m := &Model{
		Tab:     TabQueue,
		NoColor: noColor,
	}
	m.Resize(width, height)
	return m
}

// Resize updates viewport dimensions with safe minimums.
func (m *Model) Resize(width, height int) {
	if width <= 0 {
		width = 80
	}
	if height <= 0 {
		height = 24
	}
	if width < 40 {
		width = 40
	}
	if height < 12 {
		height = 12
	}
	m.Width = width
	m.Height = height
}

// SetSnapshot updates the displayed snapshot, clears stale confirmations, and clamps row selections.
func (m *Model) SetSnapshot(snap Snapshot) {
	m.Snapshot = snap
	m.pruneStaleConfirm()
	m.clampSelections()
}

func (m *Model) pruneStaleConfirm() {
	if m.Confirm == nil {
		return
	}
	switch m.Confirm.Kind {
	case ActionForceWaiter:
		for _, w := range m.waiters() {
			if w.ID == m.Confirm.WaiterID {
				return
			}
		}
		target := m.Confirm.Target
		m.Confirm = nil
		if target != "" {
			m.SetFlash(fmt.Sprintf("Job %q already left the waiting queue", target), false)
		} else {
			m.SetFlash("Job already left the waiting queue", false)
		}
	case ActionReleaseLease:
		for _, l := range m.leases() {
			if l.Label == m.Confirm.Target && l.Shadow == m.Confirm.Shadow {
				return
			}
		}
		target := m.Confirm.Target
		m.Confirm = nil
		if target != "" {
			m.SetFlash(fmt.Sprintf("Lease %q is no longer active", target), false)
		} else {
			m.SetFlash("Lease is no longer active", false)
		}
	}
}

// SetFlash displays a transient status line in the footer.
func (m *Model) SetFlash(msg string, isErr bool) {
	m.Flash = strings.TrimSpace(msg)
	m.FlashError = isErr
}

// SortedLearned returns learned weights ordered deterministically by estimate desc, then display asc.
func (m *Model) SortedLearned() []daemon.LearnedKeyStat {
	if m.Snapshot.Stats == nil || len(m.Snapshot.Stats.Learned) == 0 {
		return nil
	}
	out := make([]daemon.LearnedKeyStat, len(m.Snapshot.Stats.Learned))
	copy(out, m.Snapshot.Stats.Learned)
	sort.Slice(out, func(i, j int) bool {
		if out[i].EstimateMB != out[j].EstimateMB {
			return out[i].EstimateMB > out[j].EstimateMB
		}
		di := learnedDisplayName(out[i])
		dj := learnedDisplayName(out[j])
		if di != dj {
			return di < dj
		}
		return out[i].Key < out[j].Key
	})
	return out
}

func learnedDisplayName(item daemon.LearnedKeyStat) string {
	if strings.TrimSpace(item.Display) != "" {
		return item.Display
	}
	if strings.TrimSpace(item.Label) != "" {
		return item.Label
	}
	return item.Key
}

func (m *Model) leases() []daemon.LeaseView {
	if m.Snapshot.Status == nil {
		return nil
	}
	return m.Snapshot.Status.Leases
}

func (m *Model) waiters() []gate.WaiterSnapshot {
	if m.Snapshot.Status == nil {
		return nil
	}
	return m.Snapshot.Status.Waiting
}

// selectedLeaseIndex returns the active lease index when TabQueue selection is on Stack Leases, else -1.
func (m *Model) selectedLeaseIndex() int {
	leases := m.leases()
	if len(leases) == 0 || m.SelectedQueueRow < 0 || m.SelectedQueueRow >= len(leases) {
		return -1
	}
	return m.SelectedQueueRow
}

// selectedWaiterIndex returns the active waiter index when TabQueue selection is on Waiting Queue, else -1.
func (m *Model) selectedWaiterIndex() int {
	leases := m.leases()
	waiters := m.waiters()
	idx := m.SelectedQueueRow - len(leases)
	if len(waiters) == 0 || idx < 0 || idx >= len(waiters) {
		return -1
	}
	return idx
}

func (m *Model) clampSelections() {
	leases := m.leases()
	waiters := m.waiters()
	totalQueueRows := len(leases) + len(waiters)
	if totalQueueRows == 0 {
		m.SelectedQueueRow = 0
		m.SelectedLease = 0
		m.SelectedWaiter = -1
	} else {
		if m.SelectedQueueRow >= totalQueueRows {
			m.SelectedQueueRow = totalQueueRows - 1
		}
		if m.SelectedQueueRow < 0 {
			m.SelectedQueueRow = 0
		}
		if m.SelectedQueueRow < len(leases) {
			m.SelectedLease = m.SelectedQueueRow
			m.SelectedWaiter = -1
		} else {
			m.SelectedLease = -1
			m.SelectedWaiter = m.SelectedQueueRow - len(leases)
		}
	}

	weights := m.SortedLearned()
	if len(weights) == 0 {
		m.SelectedWeight = 0
	} else if m.SelectedWeight >= len(weights) {
		m.SelectedWeight = len(weights) - 1
	} else if m.SelectedWeight < 0 {
		m.SelectedWeight = 0
	}
}

// HandleKey transitions the model on a single keypress and returns any side-effect Command.
func (m *Model) HandleKey(k Key) Command {
	if k.Kind == KeyNone {
		return Command{}
	}

	// Inline confirmation captures the next keypress exclusively.
	if m.Confirm != nil {
		switch {
		case k.Kind == KeyRune && (k.Rune == 'y' || k.Rune == 'Y'):
			act := m.Confirm
			m.Confirm = nil
			return Command{Action: act}
		case k.Kind == KeyRune && (k.Rune == 'n' || k.Rune == 'N'),
			k.Kind == KeyEsc,
			k.Kind == KeyCtrlC:
			m.Confirm = nil
			m.SetFlash("Canceled", false)
			return Command{}
		default:
			return Command{}
		}
	}

	// Clear transient flash on normal interaction.
	m.Flash = ""
	m.FlashError = false

	switch k.Kind {
	case KeyCtrlC, KeyEsc:
		return Command{Quit: true}
	case KeyTab, KeyRight:
		m.Tab = (m.Tab + 1) % tabCount
		return Command{}
	case KeyShiftTab, KeyLeft:
		m.Tab = (m.Tab + tabCount - 1) % tabCount
		return Command{}
	case KeyDown:
		m.moveSelection(1)
		return Command{}
	case KeyUp:
		m.moveSelection(-1)
		return Command{}
	case KeyRune:
		switch k.Rune {
		case 'q', 'Q':
			return Command{Quit: true}
		case '1':
			m.Tab = TabQueue
		case '2':
			m.Tab = TabLearned
		case '3':
			m.Tab = TabTelemetry
		case '4':
			m.Tab = TabDoctor
		case 'l':
			m.Tab = (m.Tab + 1) % tabCount
		case 'h':
			m.Tab = (m.Tab + tabCount - 1) % tabCount
		case 'j':
			m.moveSelection(1)
		case 'k':
			m.moveSelection(-1)
		case 'r', ' ':
			return Command{Refresh: true}
		case '?':
			m.ShowHelp = !m.ShowHelp
		case 'x':
			if m.Tab == TabQueue {
				m.clampSelections()
				leaseIdx := m.selectedLeaseIndex()
				if leaseIdx < 0 {
					if len(m.leases()) == 0 {
						m.SetFlash("No active stack leases to release", false)
					} else {
						m.SetFlash("Select a stack lease to release (use b/f for waiting jobs)", false)
					}
					return Command{}
				}
				lease := m.leases()[leaseIdx]
				m.Confirm = &ConfirmPrompt{
					Kind:    ActionReleaseLease,
					Target:  lease.Label,
					Shadow:  lease.Shadow,
					Message: fmt.Sprintf("Release stack lease %q? [y/N]", lease.Label),
				}
			}
		case 'b':
			if m.Tab == TabQueue {
				m.clampSelections()
				waitIdx := m.selectedWaiterIndex()
				if waitIdx < 0 {
					if len(m.waiters()) == 0 {
						m.SetFlash("No waiting jobs to bump", false)
					} else {
						m.SetFlash("Select a waiting job (j/k) to bump", false)
					}
					return Command{}
				}
				wt := m.waiters()[waitIdx]
				if wt.ID == 0 {
					m.SetFlash("Waiter ID unavailable (daemon does not support queue overrides)", true)
					return Command{}
				}
				return Command{
					Action: &ConfirmPrompt{
						Kind:     ActionBumpWaiter,
						WaiterID: wt.ID,
						Target:   wt.Label,
					},
				}
			}
		case 'f':
			if m.Tab == TabQueue {
				m.clampSelections()
				waitIdx := m.selectedWaiterIndex()
				if waitIdx < 0 {
					if len(m.waiters()) == 0 {
						m.SetFlash("No waiting jobs to force-start", false)
					} else {
						m.SetFlash("Select a waiting job (j/k) to force-start", false)
					}
					return Command{}
				}
				wt := m.waiters()[waitIdx]
				if wt.ID == 0 {
					m.SetFlash("Waiter ID unavailable (daemon does not support queue overrides)", true)
					return Command{}
				}
				heldStr, budgetStr, pressureStr := "0.0", "0.0", "unknown"
				if st := m.Snapshot.Status; st != nil {
					heldStr = config.FormatGB(st.HeldMB)
					budgetStr = config.FormatGB(st.BudgetMB)
					pressureStr = string(st.Memory.Pressure)
				}
				m.Confirm = &ConfirmPrompt{
					Kind:     ActionForceWaiter,
					WaiterID: wt.ID,
					Target:   wt.Label,
					Message: fmt.Sprintf("Force-start %q (%s GB; held %s/%s GB, pressure %s)? [y/N]",
						wt.Label, config.FormatGB(wt.EstimateMB), heldStr, budgetStr, pressureStr),
				}
			}
		case 'X':
			if m.Tab == TabLearned {
				m.Confirm = &ConfirmPrompt{
					Kind:    ActionResetSamples,
					Message: "Reset all learned P90 samples? [y/N]",
				}
			}
		case 'i':
			if m.Tab == TabDoctor {
				m.Confirm = &ConfirmPrompt{
					Kind:    ActionSetupInstall,
					Message: "Install agent hooks and skills (`berth setup`)? [y/N]",
				}
			}
		case 'u':
			if m.Tab == TabDoctor {
				m.Confirm = &ConfirmPrompt{
					Kind:    ActionSetupRemove,
					Message: "Remove agent hooks and skills (`berth setup --remove`)? [y/N]",
				}
			}
		}
	}
	return Command{}
}

func (m *Model) moveSelection(delta int) {
	switch m.Tab {
	case TabQueue:
		n := len(m.leases()) + len(m.waiters())
		if n == 0 {
			m.SelectedQueueRow = 0
			m.clampSelections()
			return
		}
		m.SelectedQueueRow = (m.SelectedQueueRow + delta + n) % n
		m.clampSelections()
	case TabLearned:
		n := len(m.SortedLearned())
		if n == 0 {
			m.SelectedWeight = 0
			return
		}
		m.SelectedWeight = (m.SelectedWeight + delta + n) % n
	}
}
