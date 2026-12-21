import type { KeyValueItem, Tone } from 'orca'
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

// Orca's declarative panel validator caps label/title/description/key strings at 1,024 UTF-16
// code units and total tree nodes at 5,000; exceeding maxLabelLength on a required collection
// prop degrades the component to an Unsupported placeholder or rejects the render tree.
const MAX_LABEL_CHARS = 300
const MAX_KEY_SLUG_CHARS = 120
const MAX_LEARNED_ITEMS = 200

export function sanitizeLabel(raw: string | null | undefined, maxLen = MAX_LABEL_CHARS): string {
  if (!raw) return ''
  const collapsed = raw.replace(/\s+/g, ' ').trim()
  if (collapsed.length <= maxLen) return collapsed
  let end = Math.max(1, maxLen - 1)
  const prev = collapsed.charCodeAt(end - 1)
  if (prev >= 0xd800 && prev <= 0xdbff) {
    end -= 1
  }
  return `${collapsed.slice(0, end)}…`
}

export function safeItemKey(prefix: string, index: number, raw: string | number): string {
  const slug = sanitizeLabel(String(raw), MAX_KEY_SLUG_CHARS)
  return slug ? `${prefix}-${index}-${slug}` : `${prefix}-${index}`
}

export interface LearnedSort {
  column: 'command' | 'estimate' | 'samples' | 'lastPeak' | 'source'
  direction: 'asc' | 'desc'
}

export interface RunningItemView {
  key: string
  id: number
  label: string
  source: string
  liveGB: string | null
  estimateGB: string
  estimateSource: string
  startedAtMs: number
  etaLabel: string | null
  inheritedFrom: string | null
  forced: boolean
  nonBlocking: boolean
}

export interface LeaseItemView {
  key: string
  id: number
  label: string
  rawLabel: string
  weightGB: string
  sessionId: string | null
  expiresInLabel: string
  heldLabel: string
  shadow: boolean
  forced: boolean
  nonBlocking: boolean
}

export interface WaiterItemView {
  key: string
  id: number | null
  position: number
  label: string
  priority: 'interactive' | 'background'
  priorityTone: Tone
  promoted: boolean
  canBump: boolean
  estimateGB: string
  reason: string
  forceWarning: string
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
  avgDurationLabel: string | null
  lastSeenMs: number | null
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
      return sanitizeLabel(source, 32) || 'default'
  }
}

function parseTimestampMs(iso: string | undefined, fallbackMs: number): number {
  if (!iso) return fallbackMs
  const parsed = Date.parse(iso)
  return Number.isFinite(parsed) ? parsed : fallbackMs
}

function parseOptionalTimestampMs(iso: string | undefined): number | null {
  if (!iso) return null
  const parsed = Date.parse(iso)
  return Number.isFinite(parsed) ? parsed : null
}

function mapRunning(r: HolderView, index: number, nowMs: number): RunningItemView {
  const elapsedSec = Number.isFinite(r.elapsedSec) ? Math.max(0, r.elapsedSec) : 0
  const startedAtMs = parseTimestampMs(r.since, nowMs - elapsedSec * 1000)
  let etaLabel: string | null = null
  if (r.avgDurationMs && r.avgDurationMs > 0) {
    const remainingSec = Math.max(0, Math.round(r.avgDurationMs / 1000 - elapsedSec))
    etaLabel = remainingSec > 0 ? `~${formatDurationShort(remainingSec)} left` : 'finishing'
  }
  return {
    key: safeItemKey('run', index, r.id ?? r.label),
    id: r.id,
    label: sanitizeLabel(r.label) || 'command',
    source: sanitizeLabel(r.source, 48) || 'cli',
    liveGB: r.currentMB && r.currentMB > 0 ? formatGB(r.currentMB) : null,
    estimateGB: formatGB(r.estimateMB),
    estimateSource: sourceBadgeLabel(r.estimateSource),
    startedAtMs,
    etaLabel,
    inheritedFrom: r.inheritedFrom ? sanitizeLabel(r.inheritedFrom, 80) : null,
    forced: Boolean(r.forced),
    nonBlocking: Boolean(r.nonBlocking)
  }
}

function mapLease(l: LeaseView, index: number): LeaseItemView {
  return {
    key: safeItemKey('lease', index, l.id ?? l.label),
    id: l.id,
    label: sanitizeLabel(l.label, 200) || 'stack',
    rawLabel: l.label,
    weightGB: formatGB(l.weightMB),
    sessionId: l.sessionId ? sanitizeLabel(l.sessionId, 80) : null,
    expiresInLabel: formatDurationShort(l.expiresInSec),
    heldLabel: formatDurationShort(l.heldSec),
    shadow: Boolean(l.shadow),
    forced: Boolean(l.forced),
    nonBlocking: l.nonBlocking ?? true
  }
}

function mapWaiter(
  w: WaiterSnapshot,
  index: number,
  nowMs: number,
  heldMB: number,
  budgetMB: number,
  pressure: PressureLevel | undefined
): WaiterItemView {
  const id = typeof w.id === 'number' && Number.isInteger(w.id) && w.id > 0 ? w.id : null
  const promoted = Boolean(w.promoted)
  const projectedGB = formatGB(heldMB + Math.max(0, w.estimateMB))
  const budgetGB = formatGB(budgetMB)
  const pressureText = pressure ?? 'unknown'
  const rawWarning =
    budgetMB > 0 && heldMB + Math.max(0, w.estimateMB) > budgetMB
      ? `Will oversubscribe (${projectedGB}/${budgetGB} GB) · pressure ${pressureText}`
      : `Bypass gates (${formatGB(heldMB)}/${budgetGB} GB held) · pressure ${pressureText}`
  return {
    key: safeItemKey('wait', index, id ?? `${w.position}-${w.label}`),
    id,
    position: w.position,
    label: sanitizeLabel(w.label, 280) || 'command',
    priority: w.priority,
    priorityTone: w.priority === 'interactive' ? 'accent' : 'neutral',
    promoted,
    canBump: id !== null && !(w.position === 1 && promoted),
    estimateGB: formatGB(w.estimateMB),
    reason: sanitizeLabel(w.reason, 240),
    forceWarning: sanitizeLabel(rawWarning, 160),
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
  sort?: LearnedSort
): LearnedWeightItemView[] {
  const ordered = sort ? sortLearnedStats(items, sort.column, sort.direction) : items
  return ordered.slice(0, MAX_LEARNED_ITEMS).map((item, idx) => {
    const source = sourceBadgeLabel(item.estimateSource)
    const avgDurationLabel =
      item.avgDurationMs && item.avgDurationMs > 0
        ? formatDurationShort(Math.round(item.avgDurationMs / 1000))
        : null
    return {
      key: safeItemKey('weight', idx, item.key || item.display || item.label),
      command: sanitizeLabel(item.display || item.label) || 'command',
      estimateGB: formatGB(item.estimateMB),
      lastPeakGB: formatGB(item.lastPeakMB),
      samples: Number.isFinite(item.sampleCount) ? Math.max(0, Math.trunc(item.sampleCount)) : 0,
      source,
      sourceTone: source === 'P90' ? 'success' : source === 'explicit' ? 'accent' : 'neutral',
      avgDurationLabel,
      lastSeenMs: parseOptionalTimestampMs(item.lastSeen)
    }
  })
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
      summary: sanitizeLabel(check.summary, 200),
      path: check.path ? sanitizeLabel(check.path, 200) : null
    }
  })

  const skillsCheck = byId.get('skills')
  if (skillsCheck) {
    rows.push({
      id: 'skills',
      name: 'Agent Skills',
      status: skillsCheck.status,
      installed: Boolean(skillsCheck.installed),
      summary: sanitizeLabel(skillsCheck.summary, 200),
      path: skillsCheck.path ? sanitizeLabel(skillsCheck.path, 200) : null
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
        const rawDetail = entry.berthWaitReason
          ? `${sourceBadgeLabel(entry.berthEstimateSource)} · ${entry.berthWaitReason}`
          : `${sourceBadgeLabel(entry.berthEstimateSource)} · legacy ${formatGB(entry.heavyRunWeightMB)} GB`
        return {
          key: safeItemKey('sh', idx, entry.timestamp || entry.label),
          label: sanitizeLabel(entry.label) || 'command',
          predictedGB: formatGB(entry.berthEstimateMB),
          actualGB: formatGB(entry.peakMB),
          outcome: entry.berthWouldAdmit ? 'would admit' : 'would wait',
          tone,
          detail: sanitizeLabel(rawDetail, 180),
          timestampMs: parseTimestampMs(entry.timestamp, nowMs)
        }
      })
      .sort((a, b) => b.timestampMs - a.timestampMs)
      .slice(0, 10)

    const avgDeltaMB =
      typeof sh.avgSavedWeightMB === 'number' && Number.isFinite(sh.avgSavedWeightMB)
        ? -sh.avgSavedWeightMB || 0
        : sh.recent.length > 0
          ? Math.round(
              sh.recent.reduce((acc, e) => acc + (e.berthEstimateMB - e.heavyRunWeightMB), 0) /
                sh.recent.length
            )
          : 0
    const rawShadowCritical = sh.criticalExcursions ?? tel.criticalExcursions
    const shadowCritical = Number.isFinite(rawShadowCritical) ? rawShadowCritical : 0
    const shadowCoverage = Number.isFinite(sh.coveragePct) ? sh.coveragePct : 0

    return {
      mode: 'shadow',
      items: [
        { label: 'Mode', value: 'Shadow (counterfactual)', tone: 'accent' },
        { label: 'Shadow runs', value: Number.isFinite(sh.totalRuns) ? sh.totalRuns : 0 },
        {
          label: 'P90 coverage (≤110%)',
          value: `${shadowCoverage.toFixed(1)}%`,
          tone: shadowCoverage >= 90 ? 'success' : 'warning'
        },
        {
          label: 'Avg weight delta vs static',
          value: `${avgDeltaMB >= 0 ? '+' : ''}${avgDeltaMB} MB`
        },
        { label: 'Counterfactual waits', value: Number.isFinite(sh.wouldWaitCount) ? sh.wouldWaitCount : 0 },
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
        key: safeItemKey('tel', idx, entry.timestamp || entry.label),
        label: sanitizeLabel(entry.label) || 'command',
        predictedGB: formatGB(entry.estimateMB),
        actualGB: formatGB(entry.peakMB),
        outcome: sanitizeLabel(entry.outcome, 48) || 'ok',
        tone,
        detail: `${sourceBadgeLabel(entry.estimateSource)} · wait ${formatDurationShort(entry.waitMs / 1000)}`,
        timestampMs: parseTimestampMs(entry.timestamp, nowMs)
      }
    })
    .sort((a, b) => b.timestampMs - a.timestampMs)
    .slice(0, 10)

  const telCoverage = Number.isFinite(tel.coveragePct) ? tel.coveragePct : 0
  const telCritical = Number.isFinite(tel.criticalExcursions) ? tel.criticalExcursions : 0
  const avgErrorMB = Number.isFinite(tel.avgErrorMB) ? tel.avgErrorMB : 0

  return {
    mode: 'berth',
    items: [
      { label: 'Mode', value: `Berth (${sanitizeLabel(stats.policy, 48) || 'learned'})`, tone: 'success' },
      { label: 'Total runs', value: `${tel.totalRuns} (${tel.learnedRuns} P90 / ${tel.staticRuns} static)` },
      {
        label: 'P90 coverage (≤110%)',
        value: tel.totalRuns > 0 ? `${telCoverage.toFixed(1)}%` : '—',
        tone: tel.totalRuns === 0 ? 'neutral' : telCoverage >= 90 ? 'success' : 'warning'
      },
      { label: 'Avg abs error', value: `${avgErrorMB} MB` },
      { label: 'Total wait time', value: formatDurationShort(tel.totalWaitMs / 1000) },
      {
        label: 'Critical pressure events',
        value: telCritical,
        tone: telCritical > 0 ? 'danger' : 'success'
      }
    ],
    recent
  }
}

export function buildPanelViewModel(
  state: BerthViewState,
  sort: LearnedSort = { column: 'samples', direction: 'desc' }
): PanelViewModel {
  const nowMs = state.lastUpdatedAt && Number.isFinite(state.lastUpdatedAt) ? state.lastUpdatedAt : Date.now()
  const st = state.status
  const budgetMB = st && Number.isFinite(st.budgetMB) ? st.budgetMB : 0
  const heldMB = st && Number.isFinite(st.heldMB) ? st.heldMB : 0
  const budgetPct = budgetMB > 0 ? Math.max(0, Math.min(100, Math.round((heldMB / budgetMB) * 100))) : 0
  const rawFreePct = st && Number.isFinite(st.memory.freePct) ? st.memory.freePct : 0
  const freePct = st ? Math.max(0, Math.min(100, Math.round(rawFreePct))) : 0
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
  const doctorWarnings = (state.doctor?.checks ?? [])
    .filter((c) => c.status !== 'ok')
    .map((c) => ({
      ...c,
      id: sanitizeLabel(c.id, 80) || 'check',
      summary: sanitizeLabel(c.summary, 300)
    }))
  const telemetry = buildTelemetrySection(state, nowMs)
  const learned = state.stats?.learned ?? []
  const learnedTotalCount =
    typeof state.stats?.learnedTotalCount === 'number' && Number.isFinite(state.stats.learnedTotalCount)
      ? Math.max(Math.trunc(state.stats.learnedTotalCount), learned.length)
      : learned.length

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
    swapSummary: st?.swap ? sanitizeLabel(st.swap, 200) : null,
    policyLabel: sanitizeLabel(st ? `${st.policy} · ${st.mode}` : state.stats?.policy || 'learned', 120),
    running: (st?.running ?? []).map((r, idx) => mapRunning(r, idx, nowMs)),
    leases: (st?.leases ?? []).map((l, idx) => mapLease(l, idx)),
    waiting: (st?.waiting ?? []).map((w, idx) => mapWaiter(w, idx, nowMs, heldMB, budgetMB, st?.memory.pressure)),
    learnedItems: buildLearnedItems(learned, sort),
    learnedCount: learnedTotalCount,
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
