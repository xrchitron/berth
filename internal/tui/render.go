package tui

import (
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/xrchitron/berth/internal/config"
	"github.com/xrchitron/berth/internal/daemon"
	"github.com/xrchitron/berth/internal/gate"
	"github.com/xrchitron/berth/internal/platform"
)

const (
	ansiReset   = "\x1b[0m"
	ansiBold    = "\x1b[1m"
	ansiDim     = "\x1b[2m"
	ansiReverse = "\x1b[7m"
	ansiRed     = "\x1b[31m"
	ansiGreen   = "\x1b[32m"
	ansiYellow  = "\x1b[33m"
	ansiCyan    = "\x1b[36m"
	ansiWhite   = "\x1b[37m"
)

type palette struct {
	noColor bool
}

func (p palette) style(code, s string) string {
	if p.noColor || code == "" || s == "" {
		return s
	}
	return code + s + ansiReset
}

func (p palette) bold(s string) string   { return p.style(ansiBold, s) }
func (p palette) dim(s string) string    { return p.style(ansiDim, s) }
func (p palette) green(s string) string  { return p.style(ansiGreen, s) }
func (p palette) yellow(s string) string { return p.style(ansiYellow, s) }
func (p palette) red(s string) string    { return p.style(ansiRed, s) }
func (p palette) cyan(s string) string   { return p.style(ansiCyan, s) }
func (p palette) activeTab(s string) string {
	if p.noColor {
		return "[" + s + "]"
	}
	return ansiBold + ansiReverse + " " + s + " " + ansiReset
}
func (p palette) selectedRow(s string) string {
	if p.noColor {
		return s
	}
	return ansiBold + ansiCyan + s + ansiReset
}

// RenderFrame renders the full screen frame padded to m.Height rows for interactive display.
func (m *Model) RenderFrame() string {
	return m.render(true)
}

// RenderOnce renders a clean single-snapshot view without trailing blank padding lines.
func (m *Model) RenderOnce() string {
	return m.render(false)
}

func (m *Model) render(padToHeight bool) string {
	p := palette{noColor: m.NoColor}
	w := m.Width

	header := m.renderHeader(p, w)
	footer := m.renderFooter(p, w)

	bodyBudget := m.Height - len(header) - len(footer)
	if bodyBudget < 4 {
		bodyBudget = 4
	}

	var body []string
	switch m.Tab {
	case TabQueue:
		body = m.renderQueueTab(p, w, bodyBudget)
	case TabLearned:
		body = m.renderLearnedTab(p, w, bodyBudget)
	case TabTelemetry:
		body = m.renderTelemetryTab(p, w, bodyBudget)
	case TabDoctor:
		body = m.renderDoctorTab(p, w, bodyBudget)
	}

	if padToHeight {
		if len(body) > bodyBudget {
			body = body[:bodyBudget]
		}
		for len(body) < bodyBudget {
			body = append(body, "")
		}
	}

	all := make([]string, 0, len(header)+len(body)+len(footer))
	all = append(all, header...)
	all = append(all, body...)
	all = append(all, footer...)

	for i, line := range all {
		all[i] = fitLine(line, w)
	}
	return strings.Join(all, "\n") + "\n"
}

func (m *Model) renderHeader(p palette, w int) []string {
	st := m.Snapshot.Status
	ver := m.Snapshot.Version
	if ver == "" {
		ver = "dev"
	}
	if !strings.HasPrefix(ver, "v") && !strings.HasPrefix(ver, "dev") {
		ver = "v" + ver
	}

	mode := "offline"
	policy := "learned"
	pressure := platform.PressureNormal
	freePct := 0
	heldMB, budgetMB := 0, 0
	swap := ""
	if st != nil {
		mode = st.Mode
		policy = st.Policy
		pressure = st.Memory.Pressure
		freePct = clampPct(st.Memory.FreePct)
		heldMB = st.HeldMB
		budgetMB = st.BudgetMB
		swap = compactSwap(st.Swap)
	} else if m.Snapshot.Stats != nil && m.Snapshot.Stats.Policy != "" {
		policy = m.Snapshot.Stats.Policy
	}

	leftTitle := p.bold("BERTH "+ver) + p.dim(fmt.Sprintf(" · %s · %s", mode, policy))
	badgeText := " " + strings.ToUpper(string(pressure)) + " "
	var badge string
	switch pressure {
	case platform.PressureCritical:
		badge = p.style(ansiBold+ansiRed, "["+strings.TrimSpace(badgeText)+"]")
	case platform.PressureWarn:
		badge = p.style(ansiBold+ansiYellow, "["+strings.TrimSpace(badgeText)+"]")
	default:
		badge = p.style(ansiBold+ansiGreen, "["+strings.TrimSpace(badgeText)+"]")
	}
	line1 := joinLeftRight(leftTitle, badge, w)

	barWidth := 12
	if w >= 100 {
		barWidth = 18
	} else if w < 76 {
		barWidth = 10
	}
	budgetPct := 0
	if budgetMB > 0 {
		budgetPct = clampPct((heldMB * 100) / budgetMB)
	}
	bar := renderBar(budgetPct, barWidth, p)
	ramPart := fmt.Sprintf("RAM %d%% free", freePct)
	if st == nil {
		ramPart = "RAM n/a"
	}
	line2 := fmt.Sprintf("Budget %s %s/%s GB · %s", bar, config.FormatGB(heldMB), config.FormatGB(budgetMB), ramPart)

	var cpuLine string
	if cpuPct, cpus, hasCPU := statusCPU(st); hasCPU {
		maxCPU := 0
		if st != nil {
			maxCPU = st.MaxCPUPct
		}
		cpuBar := renderCPUBar(cpuPct, maxCPU, barWidth, p)
		cpuText := formatCPUHeaderText(cpuPct, cpus, maxCPU, p)
		cpuLine = fmt.Sprintf("CPU    %s %s", cpuBar, cpuText)
		if swap != "" && visibleLen(cpuLine)+len(" · Swap ")+len(swap) <= w {
			cpuLine += p.dim(" · Swap " + swap)
		}
	} else if swap != "" {
		if visibleLen(line2)+len(" · Swap ")+len(swap) <= w {
			line2 += p.dim(" · Swap " + swap)
		} else {
			cpuLine = p.dim("Swap: " + swap)
		}
	}

	tabs := m.renderTabBar(p, w)
	rule := p.dim(strings.Repeat("─", w))

	lines := []string{line1, line2}
	if cpuLine != "" {
		lines = append(lines, cpuLine)
	}
	lines = append(lines, tabs, rule)
	return lines
}

func statusCPU(st *daemon.StatusResponse) (pct int, cpus int, ok bool) {
	if st == nil {
		return 0, 0, false
	}
	cpus = st.CPUs
	if cpus <= 0 {
		cpus = st.Memory.CPUs
	}
	if st.CPUPct != nil {
		return clampPct(*st.CPUPct), cpus, true
	}
	if st.Memory.CPUSupported {
		return clampPct(st.Memory.CPUPct), cpus, true
	}
	return 0, cpus, false
}

func renderCPUBar(pct, maxCPU, width int, p palette) string {
	pct = clampPct(pct)
	filled := (pct * width) / 100
	if pct > 0 && filled == 0 {
		filled = 1
	}
	if filled > width {
		filled = width
	}
	fillStr := strings.Repeat("█", filled)
	emptyStr := strings.Repeat("░", width-filled)
	switch {
	case maxCPU > 0 && pct > maxCPU, maxCPU == 0 && pct >= 90:
		fillStr = p.red(fillStr)
	case maxCPU > 0 && pct >= maxCPU-15, pct >= 75:
		fillStr = p.yellow(fillStr)
	default:
		fillStr = p.green(fillStr)
	}
	return "[" + fillStr + p.dim(emptyStr) + "]"
}

func formatCPUHeaderText(pct, cpus, maxCPU int, p palette) string {
	meta := ""
	switch {
	case cpus > 0 && maxCPU > 0:
		meta = fmt.Sprintf(" (%dc, ≤%d%%)", cpus, maxCPU)
	case cpus > 0 && maxCPU == 0:
		meta = fmt.Sprintf(" (%dc, off)", cpus)
	case maxCPU > 0:
		meta = fmt.Sprintf(" (≤%d%%)", maxCPU)
	}
	label := fmt.Sprintf("CPU %d%%%s", pct, meta)
	switch {
	case maxCPU > 0 && pct > maxCPU:
		return p.style(ansiBold+ansiRed, label+" [BUSY]")
	case maxCPU > 0 && pct >= maxCPU-15, pct >= 75:
		return p.yellow(label)
	default:
		return label
	}
}

func (m *Model) renderTabBar(p palette, w int) string {
	type tabDef struct {
		tab   Tab
		full  string
		short string
	}
	defs := []tabDef{
		{TabQueue, "1 Queue & Leases", "1 Queue"},
		{TabLearned, "2 Learned P90", "2 P90"},
		{TabTelemetry, "3 Telemetry & Shadow", "3 Telemetry"},
		{TabDoctor, "4 Setup & Doctor", "4 Doctor"},
	}

	useFull := w >= 84
	parts := make([]string, 0, len(defs))
	for _, d := range defs {
		label := d.short
		if useFull {
			label = d.full
		}
		if m.Tab == d.tab {
			parts = append(parts, p.activeTab(label))
		} else {
			parts = append(parts, p.dim(" "+label+" "))
		}
	}
	return strings.Join(parts, " ")
}

func (m *Model) renderQueueTab(p palette, w, maxLines int) []string {
	st := m.Snapshot.Status
	if st == nil {
		msg := m.Snapshot.Error
		if msg == "" {
			msg = "Waiting for daemon status..."
		}
		return []string{
			p.yellow("Status unavailable: " + msg),
			p.dim("Press r to retry or switch to [4] Setup & Doctor."),
		}
	}

	var lines []string

	// Running jobs
	lines = append(lines, p.bold(fmt.Sprintf("RUNNING (%d)", len(st.Running))))
	if len(st.Running) == 0 {
		lines = append(lines, p.dim("  none — budget idle"))
	} else {
		for _, r := range st.Running {
			src := r.Source
			if src == "" {
				src = "cli"
			}
			memStr := fmt.Sprintf("%sG %s", config.FormatGB(r.EstimateMB), shortSource(r.EstimateSource))
			if r.CurrentMB > 0 {
				memStr = fmt.Sprintf("%s/%sG %s", config.FormatGB(r.CurrentMB), config.FormatGB(r.EstimateMB), shortSource(r.EstimateSource))
			}
			if r.InheritedFrom != "" {
				memStr = fmt.Sprintf("under %s", r.InheritedFrom)
			}
			tags := ""
			if r.NonBlocking {
				tags += " [non-blocking]"
			}
			if r.Forced {
				tags += " [forced]"
			}
			elapsed := gate.FormatDurationShort(time.Duration(maxInt(0, r.ElapsedSec)) * time.Second)
			right := fmt.Sprintf("%-6s  %14s%s  %5s", truncatePlain(src, 6), memStr, tags, elapsed)
			labelMax := w - visibleLen(right) - 4
			if labelMax < 12 {
				labelMax = 12
			}
			left := "  " + p.cyan("●") + " " + truncatePlain(r.Label, labelMax)
			lines = append(lines, joinLeftRight(left, p.dim(right), w))
		}
	}

	lines = append(lines, "")

	// Active Stack Leases
	selLeaseIdx := m.selectedLeaseIndex()
	leaseHeader := fmt.Sprintf("STACK LEASES (%d)", len(st.Leases))
	if len(st.Leases) > 0 {
		leaseHeader += p.dim("  j/k select · x release")
	}
	lines = append(lines, p.bold(leaseHeader))
	if len(st.Leases) == 0 {
		lines = append(lines, p.dim("  none — acquire with `berth acquire --label <name> --class stack`"))
	} else {
		for i, l := range st.Leases {
			cursor := "  "
			if i == selLeaseIdx {
				cursor = "▸ "
			}
			exp := gate.FormatDurationShort(time.Duration(maxInt(0, l.ExpiresInSec)) * time.Second)
			sess := ""
			if l.SessionID != "" && w >= 86 {
				sess = "  " + truncatePlain(l.SessionID, 12)
			}
			tag := ""
			if l.Shadow {
				tag += " [shadow]"
			}
			if l.Forced {
				tag += " [forced]"
			}
			right := fmt.Sprintf("non-blocking%s  exp %s%s", sess, exp, tag)
			labelMax := w - visibleLen(right) - 4
			if labelMax < 12 {
				labelMax = 12
			}
			row := joinLeftRight(cursor+truncatePlain(l.Label, labelMax), right, w)
			if i == selLeaseIdx {
				lines = append(lines, p.selectedRow(row))
			} else {
				lines = append(lines, row)
			}
		}
	}

	lines = append(lines, "")

	// Waiting Queue
	selWaitIdx := m.selectedWaiterIndex()
	waitHeader := fmt.Sprintf("WAITING (%d)", len(st.Waiting))
	if len(st.Waiting) > 0 {
		waitHeader += p.dim("  j/k select · b bump · f force")
	}
	lines = append(lines, p.bold(waitHeader))
	if len(st.Waiting) == 0 {
		lines = append(lines, p.dim("  none"))
	} else {
		now := m.Snapshot.UpdatedAt
		if now.IsZero() {
			now = time.Now()
		}
		for i, wt := range st.Waiting {
			selected := i == selWaitIdx
			cursor := "  "
			if selected {
				cursor = "▸ "
			}
			prio := string(wt.Priority)
			if w < 88 {
				if wt.Priority == gate.PriorityInteractive {
					prio = "INT"
				} else {
					prio = "BG"
				}
			}
			if wt.Promoted {
				prio += ",promoted"
			}
			waitDur := "0s"
			if !wt.QueuedAt.IsZero() && now.After(wt.QueuedAt) {
				waitDur = gate.FormatDurationShort(now.Sub(wt.QueuedAt))
			}
			idPart := ""
			if wt.ID > 0 && w >= 88 {
				idPart = fmt.Sprintf("id:%d ", wt.ID)
			}
			prefix := fmt.Sprintf("%s#%d [%s%s] ", cursor, wt.Position, idPart, prio)
			meta := fmt.Sprintf("%sG · wait %s · %s", config.FormatGB(wt.EstimateMB), waitDur, wt.Reason)
			if w < 80 {
				row1 := prefix + truncatePlain(wt.Label, maxInt(14, w-visibleLen(prefix)))
				if selected {
					lines = append(lines, p.selectedRow(row1))
				} else {
					lines = append(lines, row1)
				}
				lines = append(lines, "      "+p.yellow(truncatePlain(meta, maxInt(16, w-6))))
			} else {
				left := prefix + truncatePlain(wt.Label, maxInt(14, w/3))
				if selected {
					row := joinLeftRight(left, truncatePlain(meta, maxInt(20, w-visibleLen(left)-2)), w)
					lines = append(lines, p.selectedRow(row))
				} else {
					lines = append(lines, joinLeftRight(left, p.yellow(truncatePlain(meta, maxInt(20, w-visibleLen(left)-2))), w))
				}
			}
		}
	}

	// Compact Background summary if space allows (always include in --once / when room permits)
	if len(lines)+2 <= maxLines || maxLines < 12 {
		lines = append(lines, "")
		testSummary := "none"
		if len(st.TestProcesses) > 0 {
			testSummary = fmt.Sprintf("%d running (%s)", len(st.TestProcesses), truncatePlain(st.TestProcesses[0].Command, 24))
		}
		composeSummary := "none"
		if st.ComposeError != "" {
			composeSummary = "unavailable"
		} else if len(st.ComposeProjects) > 0 {
			names := make([]string, 0, len(st.ComposeProjects))
			for _, cp := range st.ComposeProjects {
				names = append(names, fmt.Sprintf("%s(%d)", cp.Project, cp.Containers))
			}
			composeSummary = strings.Join(names, ", ")
		}
		bg := fmt.Sprintf("Detected  tests: %s · compose: %s", testSummary, composeSummary)
		lines = append(lines, p.dim(truncatePlain(bg, w)))
	}

	return lines
}

func (m *Model) renderLearnedTab(p palette, w, maxLines int) []string {
	stats := m.Snapshot.Stats
	if stats == nil {
		return []string{p.dim("No learned weight stats available yet.")}
	}

	var lines []string
	hdr := fmt.Sprintf("Policy: %s · minSamples=%d · P90 margin=%.2fx", stats.Policy, stats.MinSamples, stats.P90SafetyMargin)
	lines = append(lines, joinLeftRight(p.bold(hdr), p.dim("X reset"), w))
	lines = append(lines, "")

	weights := m.SortedLearned()
	if len(weights) == 0 {
		lines = append(lines, p.dim("  No learned command weights yet. Run heavy commands via `berth run` to build P90 estimates."))
		return lines
	}

	// Fixed right columns: SAMPLES (7) + ESTIMATE (8) + LAST PEAK (9) + SOURCE (8) + spacing (8) = 40
	cmdWidth := w - 42
	if cmdWidth < 16 {
		cmdWidth = 16
	}
	colHdr := fmt.Sprintf("  %-*s  %7s  %8s  %9s  %-8s", cmdWidth, "COMMAND", "SAMPLES", "ESTIMATE", "LAST PEAK", "SOURCE")
	lines = append(lines, p.dim(colHdr))

	availRows := maxLines - len(lines)
	if availRows < 1 {
		availRows = len(weights)
	}

	start := 0
	if m.SelectedWeight >= availRows {
		start = m.SelectedWeight - availRows + 1
	}
	end := start + availRows
	if end > len(weights) {
		end = len(weights)
	}

	for i := start; i < end; i++ {
		item := weights[i]
		cursor := "  "
		if i == m.SelectedWeight {
			cursor = "▸ "
		}
		name := truncatePlain(learnedDisplayName(item), cmdWidth)
		est := config.FormatGB(item.EstimateMB) + " GB"
		peak := config.FormatGB(item.LastPeakMB) + " GB"
		src := shortSource(item.EstimateSource)
		row := fmt.Sprintf("%s%-*s  %7d  %8s  %9s  %-8s", cursor, cmdWidth, name, item.SampleCount, est, peak, src)
		if i == m.SelectedWeight {
			lines = append(lines, p.selectedRow(row))
		} else {
			lines = append(lines, row)
		}
	}

	return lines
}

func (m *Model) renderTelemetryTab(p palette, w, maxLines int) []string {
	stats := m.Snapshot.Stats
	if stats == nil {
		return []string{p.dim("No telemetry or shadow data available yet.")}
	}

	tel := stats.Telemetry
	sh := stats.Shadow
	var lines []string

	lines = append(lines, p.bold("SCHEDULING TELEMETRY"))
	if tel.TotalRuns == 0 {
		lines = append(lines, p.dim("  No gated runs recorded yet."))
	} else {
		lines = append(lines, fmt.Sprintf("  Runs:       %d total (%d learned P90, %d static)", tel.TotalRuns, tel.LearnedRuns, tel.StaticRuns))
		covStr := fmt.Sprintf("%.1f%%", tel.CoveragePct)
		if tel.CoveragePct >= 90 {
			covStr = p.green(covStr)
		} else {
			covStr = p.yellow(covStr)
		}
		critStr := fmt.Sprintf("%d", tel.CriticalExcursions)
		if tel.CriticalExcursions > 0 {
			critStr = p.red(critStr)
		} else {
			critStr = p.green(critStr)
		}
		lines = append(lines, fmt.Sprintf("  P90 cover:  %s   Avg abs error: %d MB", covStr, tel.AvgErrorMB))
		lines = append(lines, fmt.Sprintf("  Total wait: %s   Critical excursions: %s",
			gate.FormatDurationShort(time.Duration(tel.TotalWaitMs)*time.Millisecond), critStr))
	}

	lines = append(lines, "")
	lines = append(lines, p.bold("SHADOW COUNTERFACTUAL"))
	if sh.TotalRuns == 0 {
		lines = append(lines, p.dim("  No shadow runs recorded yet (`berth observe -- <cmd>`)."))
	} else {
		lines = append(lines, fmt.Sprintf("  Runs:       %d   Coverage: %.1f%%   Footprint: %.1f%%", sh.TotalRuns, sh.CoveragePct, sh.FootprintSuccessPct))
		lines = append(lines, fmt.Sprintf("  Saved wt:   %d MB avg   Wait delta: %dms avg   Would-wait: %d   Critical: %d",
			sh.AvgSavedWeightMB, sh.AvgWaitDeltaMs, sh.WouldWaitCount, sh.CriticalExcursions))
	}

	// Recent entries (prefer telemetry if present, else shadow)
	lines = append(lines, "")
	if len(tel.Recent) > 0 {
		lines = append(lines, p.bold("RECENT RUNS"))
		type telRow struct {
			ts      time.Time
			label   string
			predMB  int
			peakMB  int
			outcome string
			detail  string
		}
		entries := make([]telRow, 0, len(tel.Recent))
		for _, e := range tel.Recent {
			entries = append(entries, telRow{
				ts:      e.Timestamp,
				label:   e.Label,
				predMB:  e.EstimateMB,
				peakMB:  e.PeakMB,
				outcome: e.Outcome,
				detail:  shortSource(e.EstimateSource),
			})
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].ts.After(entries[j].ts) })
		limit := maxLines - len(lines)
		if limit < 3 {
			limit = 3
		}
		if len(entries) > limit {
			entries = entries[:limit]
		}
		for _, e := range entries {
			right := fmt.Sprintf("est %sG · peak %sG · %s (%s)", config.FormatGB(e.predMB), config.FormatGB(e.peakMB), e.outcome, e.detail)
			labelMax := maxInt(12, w-visibleLen(right)-4)
			lines = append(lines, joinLeftRight("  "+truncatePlain(e.label, labelMax), p.dim(right), w))
		}
	} else if len(sh.Recent) > 0 {
		lines = append(lines, p.bold("RECENT SHADOW RUNS"))
		type shadowRow struct {
			ts         time.Time
			label      string
			predMB     int
			peakMB     int
			wouldAdmit bool
			source     string
		}
		entries := make([]shadowRow, 0, len(sh.Recent))
		for _, e := range sh.Recent {
			entries = append(entries, shadowRow{
				ts:         e.Timestamp,
				label:      e.Label,
				predMB:     e.BerthEstimateMB,
				peakMB:     e.PeakMB,
				wouldAdmit: e.BerthWouldAdmit,
				source:     e.BerthEstimateSource,
			})
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].ts.After(entries[j].ts) })
		limit := maxLines - len(lines)
		if limit < 3 {
			limit = 3
		}
		if len(entries) > limit {
			entries = entries[:limit]
		}
		for _, e := range entries {
			verdict := "would admit"
			if !e.wouldAdmit {
				verdict = "would wait"
			}
			right := fmt.Sprintf("est %sG · peak %sG · %s", config.FormatGB(e.predMB), config.FormatGB(e.peakMB), verdict)
			labelMax := maxInt(12, w-visibleLen(right)-4)
			lines = append(lines, joinLeftRight("  "+truncatePlain(e.label, labelMax), p.dim(right), w))
		}
	}

	return lines
}

func (m *Model) renderDoctorTab(p palette, w, _ int) []string {
	doc := m.Snapshot.Doctor
	if doc == nil {
		return []string{p.dim("Doctor diagnostics unavailable.")}
	}

	var lines []string
	overall := p.green("HEALTHY")
	if !doc.OK {
		overall = p.red("ISSUES FOUND")
	}
	lines = append(lines, joinLeftRight(
		p.bold(fmt.Sprintf("SETUP & DOCTOR (%s/%s)", doc.OS, doc.Arch)),
		overall,
		w,
	))
	lines = append(lines, p.dim("BERTH_HOME: "+truncatePlain(doc.BerthHome, maxInt(16, w-12))))
	lines = append(lines, "")

	for _, c := range doc.Checks {
		var badge string
		switch c.Status {
		case "ok":
			badge = p.green("[OK]   ")
		case "warn":
			badge = p.yellow("[WARN] ")
		default:
			badge = p.red("[ERROR]")
		}
		prefix := fmt.Sprintf("  %s %-12s ", badge, c.ID)
		avail := w - visibleLen(prefix)
		if avail < 12 {
			avail = 12
		}
		lines = append(lines, prefix+truncatePlain(c.Summary, avail))
	}

	lines = append(lines, "")
	lines = append(lines, p.dim("  Actions: [i] install agent hooks & skills (`berth setup`)  ·  [u] remove (`berth setup --remove`)"))
	return lines
}

func (m *Model) renderFooter(p palette, w int) []string {
	rule := p.dim(strings.Repeat("─", w))

	if m.Confirm != nil {
		prompt := " " + m.Confirm.Message + " "
		if m.NoColor {
			return []string{rule, prompt}
		}
		return []string{rule, ansiBold + ansiYellow + prompt + ansiReset}
	}

	if m.ShowHelp {
		help := "Keys: 1-4/Tab/h/l tabs · j/k/↑/↓ select · x release · b bump · f force · X reset P90 · i/u setup · r refresh · ? help · q quit"
		return []string{rule, p.cyan(truncatePlain(help, w))}
	}

	ts := ""
	if !m.Snapshot.UpdatedAt.IsZero() {
		ts = m.Snapshot.UpdatedAt.Format("15:04:05")
	}

	if m.Flash != "" {
		msg := m.Flash
		if m.FlashError {
			msg = p.red(msg)
		} else {
			msg = p.green(msg)
		}
		return []string{rule, joinLeftRight(msg, p.dim(ts), w)}
	}

	hint := "1-4/Tab tabs · r refresh · ? help · q quit"
	switch m.Tab {
	case TabQueue:
		hint = "1-4/Tab tabs · j/k nav · x release · b bump · f force · r refresh · ? help · q quit"
	case TabLearned:
		hint = "1-4/Tab tabs · j/k nav · X reset P90 · r refresh · ? help · q quit"
	case TabDoctor:
		hint = "1-4/Tab tabs · i setup · u remove · r refresh · ? help · q quit"
	}
	return []string{rule, joinLeftRight(p.dim(hint), p.dim(ts), w)}
}

func renderBar(pct, width int, p palette) string {
	pct = clampPct(pct)
	filled := (pct * width) / 100
	if pct > 0 && filled == 0 {
		filled = 1
	}
	if filled > width {
		filled = width
	}
	fillStr := strings.Repeat("█", filled)
	emptyStr := strings.Repeat("░", width-filled)
	switch {
	case pct >= 90:
		fillStr = p.red(fillStr)
	case pct >= 70:
		fillStr = p.yellow(fillStr)
	default:
		fillStr = p.cyan(fillStr)
	}
	return "[" + fillStr + p.dim(emptyStr) + "]"
}

func shortSource(src string) string {
	switch src {
	case "learned-p90":
		return "P90"
	case "explicit", "explicit-gb":
		return "explicit"
	case "prior":
		return "prior"
	case "class":
		return "class"
	case "":
		return "default"
	default:
		return src
	}
}

func compactSwap(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || s == "unavailable" {
		return ""
	}
	// Darwin vm.swapusage format: "total = 2048.00M  used = 512.00M  free = 1536.00M  (encrypted)"
	if strings.Contains(s, "total =") && strings.Contains(s, "used =") {
		var total, used string
		fields := strings.Fields(s)
		for i := 0; i+2 < len(fields); i++ {
			if fields[i] == "total" && fields[i+1] == "=" {
				total = fields[i+2]
			}
			if fields[i] == "used" && fields[i+1] == "=" {
				used = fields[i+2]
			}
		}
		if total != "" && used != "" {
			return fmt.Sprintf("%s/%s", used, total)
		}
	}
	return truncatePlain(s, 28)
}

func clampPct(v int) int {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func joinLeftRight(left, right string, width int) string {
	lw := visibleLen(left)
	rw := visibleLen(right)
	if lw+rw+1 <= width {
		return left + strings.Repeat(" ", width-lw-rw) + right
	}
	// Trim left side to preserve right badge when space is tight.
	availLeft := width - rw - 1
	if availLeft <= 0 {
		return fitLine(right, width)
	}
	return fitLine(left, availLeft) + " " + right
}

func truncatePlain(s string, maxCols int) string {
	if maxCols <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= maxCols {
		return s
	}
	if maxCols == 1 {
		return "…"
	}
	runes := []rune(s)
	return string(runes[:maxCols-1]) + "…"
}

func stripANSI(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '[' {
			j := i + 2
			for j < len(s) && !(s[j] >= 0x40 && s[j] <= 0x7e) {
				j++
			}
			if j < len(s) {
				i = j + 1
				continue
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

func visibleLen(s string) int {
	return utf8.RuneCountInString(stripANSI(s))
}

// fitLine truncates s (preserving ANSI SGR sequences) so its visible column count never exceeds maxCols.
func fitLine(s string, maxCols int) string {
	if maxCols <= 0 {
		return ""
	}
	if visibleLen(s) <= maxCols {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	cols := 0
	hasANSI := false
	for i := 0; i < len(s); {
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '[' {
			j := i + 2
			for j < len(s) && !(s[j] >= 0x40 && s[j] <= 0x7e) {
				j++
			}
			if j < len(s) {
				b.WriteString(s[i : j+1])
				hasANSI = true
				i = j + 1
				continue
			}
		}
		r, sz := utf8.DecodeRuneInString(s[i:])
		if cols+1 >= maxCols {
			if maxCols >= 1 {
				b.WriteRune('…')
			}
			break
		}
		b.WriteRune(r)
		cols++
		i += sz
	}
	if hasANSI {
		b.WriteString(ansiReset)
	}
	return b.String()
}
