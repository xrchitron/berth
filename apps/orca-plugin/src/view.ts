import type { KeyValueItem, TableRow, Tone } from 'orca'
import {
  extractCpuMetrics,
  formatDurationShort,
  formatGB,
  type BerthViewState,
  type DoctorCheck,
  type HolderView,
  type LearnedKeyStat,
  type LeaseView,
  type PressureLevel,
  type WaiterSnapshot
} from './status'

export interface RunningItemView {
  id: number
  label: string
  source: string
  liveGB: string | null
  estimateGB: string
  estimateSource: string
  startedAtMs: number
  etaLabel: string | null
  inheritedFrom: string | null
}

export interface LeaseItemView {
  id: number
  label: string
  weightGB: string
  sessionId: string | null
  expiresInLabel: string
  heldLabel: string
  shadow: boolean
}

export interface WaiterItemView {
  position: number
  label: string
  priority: 'interactive' | 'background'
  priorityTone: Tone
  estimateGB: string
  reason: string
  queuedAtMs: number
  etaLabel: string | null
}

export interface AgentIntegrationView {
  id: string
  name: string
  status: 'ok' | 'warn' | 'error'
  installed: boolean
  summary: string
  path: string | null
}

export interface ComparisonRowView {
  key: string
  label: string
  predictedGB: string
  actualGB: string
  outcome: string
  tone: Tone
  detail: string
  timestampMs: number
}

export interface LearnedWeightItemView {
  key: string
  command: string
  estimateGB: string
  lastPeakGB: string
  samples: number
  source: string
  sourceTone: Tone
}

export interface PanelViewModel {
  pressureLabel: string
  pressureTone: Tone
  budgetPct: number
  budgetSummary: string
  ramUsedPct: number
  ramSummary: string
  cpuPct: number | null
  cpuSummary: string | null
  cpuTone: Tone
  cpuOverLimit: boolean
  swapSummary: string | null
  policyLabel: string
  running: RunningItemView[]
  leases: LeaseItemView[]
  waiting: WaiterItemView[]
  learnedItems: LearnedWeightItemView[]
  learnedRows: TableRow[]
  learnedCount: number
  telemetryMode: 'shadow' | 'berth'
  telemetryItems: KeyValueItem[]
  recentComparisons: ComparisonRowView[]
  integrations: AgentIntegrationView[]
  doctorWarnings: DoctorCheck[]
  needsInstall: boolean
  canSetupHooks: boolean
  anyHookInstalled: boolean
}

export function pressureTone(level: PressureLevel | undefined): Tone {
  switch (level) {
    case 'normal':
      return 'success'
    case 'warn':
      return 'warning'
    case 'critical':
      return 'danger'
    default:
      return 'neutral'
  }
}

export function sourceBadgeLabel(source: string | undefined): string {
  switch (source) {
    case 'learned-p90':
      return 'P90'
    case 'explicit':
    case 'explicit-gb':
      return 'explicit'
    case 'prior':
      return 'prior'
    case 'class':
      return 'class'
    default:
      return source || 'default'
  }
}

function parseTimestampMs(iso: string | undefined, fallbackMs: number): number {
  if (!iso) return fallbackMs
  const parsed = Date.parse(iso)
  return Number.isFinite(parsed) ? parsed : fallbackMs
}

function mapRunning(r: HolderView, nowMs: number): RunningItemView {
  const startedAtMs = parseTimestampMs(r.since, nowMs - Math.max(0, r.elapsedSec) * 1000)
  let etaLabel: string | null = null
  if (r.avgDurationMs && r.avgDurationMs > 0) {
    const remainingSec = Math.max(0, Math.round(r.avgDurationMs / 1000 - r.elapsedSec))
    etaLabel = remainingSec > 0 ? `~${formatDurationShort(remainingSec)} left` : 'finishing'
  }
  return {
    id: r.id,
    label: r.label,
    source: r.source || 'cli',
    liveGB: r.currentMB && r.currentMB > 0 ? formatGB(r.currentMB) : null,
    estimateGB: formatGB(r.estimateMB),
    estimateSource: sourceBadgeLabel(r.estimateSource),
    startedAtMs,
    etaLabel,
    inheritedFrom: r.inheritedFrom || null
  }
}

function mapLease(l: LeaseView): LeaseItemView {
  return {
    id: l.id,
    label: l.label,
    weightGB: formatGB(l.weightMB),
    sessionId: l.sessionId || null,
    expiresInLabel: formatDurationShort(l.expiresInSec),
    heldLabel: formatDurationShort(l.heldSec),
    shadow: Boolean(l.shadow)
  }
}

function mapWaiter(w: WaiterSnapshot, nowMs: number): WaiterItemView {
  return {
    position: w.position,
    label: w.label,
    priority: w.priority,
    priorityTone: w.priority === 'interactive' ? 'accent' : 'neutral',
    estimateGB: formatGB(w.estimateMB),
    reason: w.reason,
    queuedAtMs: parseTimestampMs(w.queuedAt, nowMs),
    etaLabel: w.etaSec && w.etaSec > 0 ? `~${formatDurationShort(w.etaSec)}` : null
  }
}

export function sortLearnedStats(
  items: readonly LearnedKeyStat[],
  column: string,
  direction: 'asc' | 'desc'
): LearnedKeyStat[] {
  const dir = direction === 'asc' ? 1 : -1
  return [...items].sort((a, b) => {
    switch (column) {
      case 'command':
        return a.display.localeCompare(b.display) * dir
      case 'estimate':
        return (a.estimateMB - b.estimateMB) * dir
      case 'samples':
        return (a.sampleCount - b.sampleCount) * dir
      case 'lastPeak':
        return (a.lastPeakMB - b.lastPeakMB) * dir
      case 'source':
        return sourceBadgeLabel(a.estimateSource).localeCompare(sourceBadgeLabel(b.estimateSource)) * dir
      default:
        return 0
    }
  })
}

export function buildLearnedItems(
  items: readonly LearnedKeyStat[],
  sort?: { column: string; direction: 'asc' | 'desc' }
): LearnedWeightItemView[] {
  const ordered = sort ? sortLearnedStats(items, sort.column, sort.direction) : items
  return ordered.map((item) => {
    const source = sourceBadgeLabel(item.estimateSource)
    return {
      key: item.key,
      command: item.display || item.label,
      estimateGB: formatGB(item.estimateMB),
      lastPeakGB: formatGB(item.lastPeakMB),
      samples: item.sampleCount,
      source,
      sourceTone: source === 'P90' ? 'success' : source === 'explicit' ? 'accent' : 'neutral'
    }
  })
}

export function buildLearnedRows(
  items: readonly LearnedKeyStat[],
  sort?: { column: string; direction: 'asc' | 'desc' }
): TableRow[] {
  const ordered = sort ? sortLearnedStats(items, sort.column, sort.direction) : items
  return ordered.map((item) => ({
    key: item.key,
    cells: {
      command: item.display || item.label,
      estimate: `${formatGB(item.estimateMB)} GB`,
      samples: item.sampleCount,
      lastPeak: `${formatGB(item.lastPeakMB)} GB`,
      source: sourceBadgeLabel(item.estimateSource)
    }
  }))
}

function buildIntegrations(state: BerthViewState): AgentIntegrationView[] {
  const checks = state.doctor?.checks ?? []
  const byId = new Map(checks.map((c) => [c.id, c]))

  const agentDefs: { id: string; checkId: string; name: string }[] = [
    { id: 'claude', checkId: 'hook.claude', name: 'Claude Code' },
    { id: 'codex', checkId: 'hook.codex', name: 'Codex' },
    { id: 'agy', checkId: 'hook.agy', name: 'Antigravity (agy)' }
  ]

  const rows: AgentIntegrationView[] = agentDefs.map(({ id, checkId, name }) => {
    const check = byId.get(checkId)
    if (!check) {
      return {
        id,
        name,
        status: 'warn',
        installed: false,
        summary: state.binary.status === 'missing' ? 'Install berth binary first' : 'Status unknown',
        path: null
      }
    }
    return {
      id,
      name,
      status: check.status,
      installed: Boolean(check.installed),
      summary: check.summary,
      path: check.path ?? null
    }
  })

  const skillsCheck = byId.get('skills')
  if (skillsCheck) {
    rows.push({
      id: 'skills',
      name: 'Agent Skills',
      status: skillsCheck.status,
      installed: Boolean(skillsCheck.installed),
      summary: skillsCheck.summary,
      path: skillsCheck.path ?? null
    })
  }

  rows.push({
    id: 'orca',
    name: 'Orca agent.tool.before',
    status: state.settings.enableOrcaHook ? 'ok' : 'warn',
    installed: state.settings.enableOrcaHook,
    summary: state.settings.enableOrcaHook
      ? 'Enabled in Orca plugin settings'
      : 'Disabled in Orca plugin settings',
    path: null
  })

  return rows
}

function buildTelemetrySection(state: BerthViewState, nowMs: number): {
  mode: 'shadow' | 'berth'
  items: KeyValueItem[]
  recent: ComparisonRowView[]
} {
  const stats = state.stats
  if (!stats) {
    return {
      mode: 'berth',
      items: [
        { label: 'Mode', value: 'berth' },
        { label: 'Runs recorded', value: 0 },
        { label: 'P90 coverage', value: '—' },
        { label: 'Critical pressure events', value: 0 }
      ],
      recent: []
    }
  }

  const tel = stats.telemetry
  const sh = stats.shadow
  const isShadow = sh.totalRuns > 0 && tel.totalRuns === 0

  if (isShadow) {
    const recent: ComparisonRowView[] = [...sh.recent]
      .map((entry, idx) => {
        const covered = entry.peakMB <= entry.berthEstimateMB * 1.1
        const tone: Tone =
          entry.pressureAtEnd === 'critical'
            ? 'danger'
            : !covered
              ? 'warning'
              : entry.berthWouldAdmit
                ? 'success'
                : 'accent'
        return {
          key: `sh-${idx}-${entry.timestamp}`,
          label: entry.label,
          predictedGB: formatGB(entry.berthEstimateMB),
          actualGB: formatGB(entry.peakMB),
          outcome: entry.berthWouldAdmit ? 'would admit' : 'would wait',
          tone,
          detail: entry.berthWaitReason
            ? `${sourceBadgeLabel(entry.berthEstimateSource)} · ${entry.berthWaitReason}`
            : `${sourceBadgeLabel(entry.berthEstimateSource)} · legacy ${formatGB(entry.heavyRunWeightMB)} GB`,
          timestampMs: parseTimestampMs(entry.timestamp, nowMs)
        }
      })
      .sort((a, b) => b.timestampMs - a.timestampMs)
      .slice(0, 10)

    const avgDeltaMB =
      typeof sh.avgSavedWeightMB === 'number'
        ? -sh.avgSavedWeightMB || 0
        : sh.recent.length > 0
          ? Math.round(
              sh.recent.reduce((acc, e) => acc + (e.berthEstimateMB - e.heavyRunWeightMB), 0) /
                sh.recent.length
            )
          : 0
    const shadowCritical = sh.criticalExcursions ?? tel.criticalExcursions

    return {
      mode: 'shadow',
      items: [
        { label: 'Mode', value: 'Shadow (counterfactual)', tone: 'accent' },
        { label: 'Shadow runs', value: sh.totalRuns },
        {
          label: 'P90 coverage (≤110%)',
          value: `${sh.coveragePct.toFixed(1)}%`,
          tone: sh.coveragePct >= 90 ? 'success' : 'warning'
        },
        {
          label: 'Avg weight delta vs static',
          value: `${avgDeltaMB >= 0 ? '+' : ''}${avgDeltaMB} MB`
        },
        { label: 'Counterfactual waits', value: sh.wouldWaitCount },
        {
          label: 'Critical pressure events',
          value: shadowCritical,
          tone: shadowCritical > 0 ? 'danger' : 'success'
        }
      ],
      recent
    }
  }

  const recent: ComparisonRowView[] = [...tel.recent]
    .map((entry, idx) => {
      const covered = entry.peakMB <= entry.estimateMB * 1.1
      const tone: Tone =
        entry.outcome === 'ceiling' || entry.pressureAtEnd === 'critical'
          ? 'danger'
          : !covered
            ? 'warning'
            : 'success'
      return {
        key: `tel-${idx}-${entry.timestamp}`,
        label: entry.label,
        predictedGB: formatGB(entry.estimateMB),
        actualGB: formatGB(entry.peakMB),
        outcome: entry.outcome,
        tone,
        detail: `${sourceBadgeLabel(entry.estimateSource)} · wait ${formatDurationShort(entry.waitMs / 1000)}`,
        timestampMs: parseTimestampMs(entry.timestamp, nowMs)
      }
    })
    .sort((a, b) => b.timestampMs - a.timestampMs)
    .slice(0, 10)

  return {
    mode: 'berth',
    items: [
      { label: 'Mode', value: `Berth (${stats.policy})`, tone: 'success' },
      { label: 'Total runs', value: `${tel.totalRuns} (${tel.learnedRuns} P90 / ${tel.staticRuns} static)` },
      {
        label: 'P90 coverage (≤110%)',
        value: tel.totalRuns > 0 ? `${tel.coveragePct.toFixed(1)}%` : '—',
        tone: tel.totalRuns === 0 ? 'neutral' : tel.coveragePct >= 90 ? 'success' : 'warning'
      },
      { label: 'Avg abs error', value: `${tel.avgErrorMB} MB` },
      { label: 'Total wait time', value: formatDurationShort(tel.totalWaitMs / 1000) },
      {
        label: 'Critical pressure events',
        value: tel.criticalExcursions,
        tone: tel.criticalExcursions > 0 ? 'danger' : 'success'
      }
    ],
    recent
  }
}

export function buildPanelViewModel(
  state: BerthViewState,
  sort?: { column: string; direction: 'asc' | 'desc' }
): PanelViewModel {
  const nowMs = state.lastUpdatedAt ?? Date.now()
  const st = state.status
  const budgetMB = st?.budgetMB ?? 0
  const heldMB = st?.heldMB ?? 0
  const budgetPct = budgetMB > 0 ? Math.min(100, Math.round((heldMB / budgetMB) * 100)) : 0
  const freePct = st ? Math.max(0, Math.min(100, Math.round(st.memory.freePct))) : 0
  const ramUsedPct = st ? 100 - freePct : 0
  const cpu = extractCpuMetrics(st)
  const cpuOverLimit = cpu.cpuPct !== null && cpu.maxCpuPct !== null && cpu.maxCpuPct > 0 && cpu.cpuPct > cpu.maxCpuPct
  const cpuTone: Tone =
    cpu.cpuPct === null
      ? 'neutral'
      : cpuOverLimit
        ? 'danger'
        : (cpu.maxCpuPct !== null && cpu.maxCpuPct > 0 && cpu.cpuPct >= cpu.maxCpuPct - 15) || cpu.cpuPct >= 75
          ? 'warning'
          : 'success'
  let cpuSummary: string | null = null
  if (cpu.cpuPct !== null) {
    const coresPart = cpu.cpus !== null ? ` · ${cpu.cpus} ${cpu.cpus === 1 ? 'core' : 'cores'}` : ''
    const gatePart =
      cpu.maxCpuPct === 0 ? ' (gate off)' : cpu.maxCpuPct !== null ? ` (gate ≤ ${cpu.maxCpuPct}%)` : ''
    cpuSummary = `CPU ${cpu.cpuPct}%${coresPart}${gatePart}`
  }

  const integrations = buildIntegrations(state)
  const doctorWarnings = (state.doctor?.checks ?? []).filter((c) => c.status !== 'ok')
  const telemetry = buildTelemetrySection(state, nowMs)
  const learned = state.stats?.learned ?? []

  return {
    pressureLabel: st ? `Pressure: ${st.memory.pressure}` : 'Pressure: unknown',
    pressureTone: pressureTone(st?.memory.pressure),
    budgetPct,
    budgetSummary: st
      ? `${formatGB(heldMB)} / ${formatGB(budgetMB)} GB (${formatGB(st.remainingMB)} GB left)`
      : 'No active daemon status',
    ramUsedPct,
    ramSummary: st ? `${freePct}% free (min ${st.minFreePct}%)` : 'Unavailable',
    cpuPct: cpu.cpuPct,
    cpuSummary,
    cpuTone,
    cpuOverLimit,
    swapSummary: st?.swap || null,
    policyLabel: st ? `${st.policy} · ${st.mode}` : state.stats?.policy || 'learned',
    running: (st?.running ?? []).map((r) => mapRunning(r, nowMs)),
    leases: (st?.leases ?? []).map(mapLease),
    waiting: (st?.waiting ?? []).map((w) => mapWaiter(w, nowMs)),
    learnedItems: buildLearnedItems(learned, sort),
    learnedRows: buildLearnedRows(learned, sort),
    learnedCount: learned.length,
    telemetryMode: telemetry.mode,
    telemetryItems: telemetry.items,
    recentComparisons: telemetry.recent,
    integrations,
    doctorWarnings,
    needsInstall: state.binary.status === 'missing' || state.binary.status === 'outdated',
    canSetupHooks: state.binary.status === 'ready' || state.binary.status === 'outdated',
    anyHookInstalled: integrations
      .filter((i) => i.id !== 'orca')
      .some((i) => i.installed)
  }
}
