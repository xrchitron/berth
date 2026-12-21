export type PressureLevel = 'normal' | 'warn' | 'critical'
export type JobPriority = 'interactive' | 'background'
export type Tone = 'neutral' | 'success' | 'warning' | 'danger' | 'accent'
export type PanelTabId = 'queue' | 'weights' | 'telemetry' | 'setup'
export type StatusBarSeverity = 'normal' | 'warning' | 'error'

export interface MemoryMetrics {
  freePct: number
  pressure: PressureLevel
  totalBytes: number
  totalMB?: number
  freeSource: string
  pressureSource: string
  cpuPct?: number
  cpus?: number
  cpuSupported?: boolean
  cpuSource?: string
}

export interface HolderView {
  id: number
  label: string
  key?: string
  source?: string
  priority?: JobPriority
  estimateMB: number
  currentMB?: number
  estimateSource?: string
  pid?: number
  since: string
  elapsedSec: number
  avgDurationMs?: number
  inheritedFrom?: string
  forced?: boolean
  nonBlocking?: boolean
}

export interface LeaseView {
  id: number
  label: string
  source?: string
  weightMB: number
  sessionId?: string
  since: string
  expiresAt: string
  heldSec: number
  expiresInSec: number
  shadow?: boolean
  forced?: boolean
  nonBlocking?: boolean
}

export interface WaiterSnapshot {
  id?: number
  mode?: 'exec' | 'acquire'
  pid?: number
  position: number
  label: string
  priority: JobPriority
  promoted?: boolean
  source?: string
  estimateMB: number
  estimateSource?: string
  queuedAt: string
  reason: string
  etaSec?: number
}

export interface RunningProcess {
  pid: number
  elapsed: string
  command: string
}

export interface ComposeProject {
  project: string
  containers: number
  oldestStatus: string
}

export interface StatusResponse {
  daemonVersion: string
  daemonPid?: number
  mode: string
  policy: string
  budgetMB: number
  heldMB: number
  remainingMB: number
  minFreePct: number
  settleSec: number
  maxCpuPct?: number
  cpuPct?: number | null
  cpus?: number
  memory: MemoryMetrics
  swap?: string
  running: HolderView[]
  leases: LeaseView[]
  waiting: WaiterSnapshot[]
  testProcesses?: RunningProcess[]
  composeProjects?: ComposeProject[]
  composeError?: string
}

export interface LearnedKeyStat {
  key: string
  display: string
  label: string
  sampleCount: number
  estimateMB: number
  estimateSource: string
  lastPeakMB: number
  avgDurationMs?: number
  lastSeen?: string
}

export interface TelemetryEntry {
  timestamp: string
  label: string
  key: string
  class?: string
  policy: string
  estimateMB: number
  estimateSource: string
  learnedEstimateMB?: number
  staticEstimateMB?: number
  peakMB: number
  waitMs: number
  durationMs: number
  exitCode: number
  outcome: string
  inherited?: boolean
  forced?: boolean
  pressureAtStart?: string
  pressureAtEnd?: string
}

export interface TelemetrySummary {
  totalRuns: number
  learnedRuns: number
  staticRuns: number
  coveragePct: number
  avgErrorMB: number
  totalWaitMs: number
  criticalExcursions: number
  recent: TelemetryEntry[]
}

export interface ShadowEntry {
  timestamp: string
  label: string
  key: string
  class?: string
  heavyRunWeightMB: number
  heavyRunWaitMs: number
  berthEstimateMB: number
  berthEstimateSource: string
  berthWouldAdmit: boolean
  berthWaitReason?: string
  peakMB: number
  durationMs: number
  outcome: string
  pressureAtStart?: string
  pressureAtEnd?: string
}

export interface ShadowSummary {
  totalRuns: number
  coveragePct: number
  wouldWaitCount: number
  avgSavedWeightMB?: number
  avgWaitDeltaMs?: number
  criticalExcursions?: number
  footprintSuccessPct?: number
  recent: ShadowEntry[]
}

export interface StatsResponse {
  policy: string
  minSamples: number
  p90SafetyMargin: number
  learnedTotalCount?: number
  learned: LearnedKeyStat[]
  telemetry: TelemetrySummary
  shadow: ShadowSummary
}

export interface VersionInfo {
  version: string
  revision?: string
  goos?: string
  goarch?: string
}

export type DoctorCheckStatus = 'ok' | 'warn' | 'error'

export interface DoctorCheck {
  id: string
  status: DoctorCheckStatus
  installed?: boolean
  path?: string
  summary: string
}

export interface DoctorResponse {
  ok: boolean
  version: string
  os: string
  arch: string
  berthHome: string
  checks: DoctorCheck[]
}

export interface SetupAgentResult {
  agent: string
  hookInstalled: boolean
  skillInstalled: boolean
  skipped?: boolean
  configPath: string
  note: string
}

export interface SetupResponse {
  ok: boolean
  action: string
  dryRun: boolean
  binaryPath: string
  summary?: string
  agents: SetupAgentResult[]
}

export interface BinaryState {
  status: 'ready' | 'outdated' | 'missing' | 'unsupported'
  path: string | null
  version: string | null
  expectedVersion: string
  platform: string
  arch: string
  berthHome: string
}

export interface StatusBarSnapshot {
  text: string
  severity: StatusBarSeverity
  tooltip: string
}

export interface BerthConfig {
  binaryPath: string
  berthHome: string
  pollIntervalMs: number
}

export interface NoticeBanner {
  tone: Tone
  text: string
}

export interface BerthViewState {
  binary: BinaryState
  status: StatusResponse | null
  stats: StatsResponse | null
  doctor: DoctorResponse | null
  statusBar: StatusBarSnapshot
  lastUpdatedAt: number | null
  error: string | null
}

export interface ActionResult {
  ok: boolean
  tone?: Tone
  message: string
  state: BerthViewState
  setup?: SetupResponse | null
}

export interface LearnedSort {
  column: 'command' | 'estimate' | 'samples' | 'lastPeak' | 'source'
  direction: 'asc' | 'desc'
}

export type WebviewToHostMessage =
  | { type: 'ready' }
  | { type: 'selectTab'; tab: PanelTabId }
  | { type: 'sortLearned'; column: LearnedSort['column'] }
  | { type: 'refresh' }
  | { type: 'installBinary' }
  | { type: 'setupHooks' }
  | { type: 'removeHooks' }
  | { type: 'releaseLease'; label: string; shadow?: boolean }
  | { type: 'bumpWaiter'; id: number }
  | { type: 'forceWaiter'; id: number }
  | { type: 'resetStats' }
  | { type: 'openTui' }
  | { type: 'dismissNotice' }

export type HostToWebviewMessage = {
  type: 'render'
  bodyHtml: string
  activeTab: PanelTabId
}

export function formatGB(mb: number): string {
  const gb = Math.max(0, mb) / 1024
  return gb.toFixed(1)
}

export function formatDurationShort(totalSec: number): string {
  const sec = Math.max(0, Math.floor(totalSec))
  if (sec < 60) {
    return `${sec}s`
  }
  const mins = Math.floor(sec / 60)
  const remSec = sec % 60
  if (mins < 60) {
    return remSec > 0 ? `${mins}m ${remSec}s` : `${mins}m`
  }
  const hours = Math.floor(mins / 60)
  const remMins = mins % 60
  return remMins > 0 ? `${hours}h ${remMins}m` : `${hours}h`
}

export function formatRelativeTime(timestampMs: number, nowMs: number): string {
  const diffSec = Math.max(0, Math.floor((nowMs - timestampMs) / 1000))
  if (diffSec < 5) return 'just now'
  return `${formatDurationShort(diffSec)} ago`
}

export function parseSemver(raw: string | null | undefined): [number, number, number] | null {
  if (!raw) return null
  const cleaned = raw.trim().replace(/^v/, '')
  const match = /^(\d+)\.(\d+)\.(\d+)/.exec(cleaned)
  if (!match) return null
  return [Number(match[1]), Number(match[2]), Number(match[3])]
}

/**
 * Returns -1 when installed < expected, 0 when equal (or local dev build), and 1 when installed > expected.
 */
export function compareVersions(installed: string | null, expected: string): number {
  if (!installed) return -1
  if (installed === 'dev' || installed.startsWith('dev-')) return 0
  const a = parseSemver(installed)
  const b = parseSemver(expected)
  if (!a || !b) return 0
  for (let i = 0; i < 3; i++) {
    if (a[i] < b[i]) return -1
    if (a[i] > b[i]) return 1
  }
  return 0
}

export interface CpuMetricsSnapshot {
  cpuPct: number | null
  cpus: number | null
  maxCpuPct: number | null
}

export function extractCpuMetrics(status: StatusResponse | null | undefined): CpuMetricsSnapshot {
  if (!status) {
    return { cpuPct: null, cpus: null, maxCpuPct: null }
  }
  let rawPct: number | null = null
  if (typeof status.cpuPct === 'number' && Number.isFinite(status.cpuPct)) {
    rawPct = status.cpuPct
  } else if (status.memory?.cpuSupported && typeof status.memory.cpuPct === 'number' && Number.isFinite(status.memory.cpuPct)) {
    rawPct = status.memory.cpuPct
  }
  const cpuPct = rawPct !== null ? Math.max(0, Math.min(100, Math.round(rawPct))) : null
  const cpus =
    typeof status.cpus === 'number' && status.cpus > 0
      ? status.cpus
      : typeof status.memory?.cpus === 'number' && status.memory.cpus > 0
        ? status.memory.cpus
        : null
  const maxCpuPct =
    typeof status.maxCpuPct === 'number' && Number.isFinite(status.maxCpuPct) && status.maxCpuPct >= 0
      ? Math.round(status.maxCpuPct)
      : null
  return { cpuPct, cpus, maxCpuPct }
}

export function deriveStatusBar(
  binary: BinaryState,
  status: StatusResponse | null,
  error: string | null
): StatusBarSnapshot {
  if (binary.status === 'unsupported') {
    return {
      text: '$(warning) Berth · unsupported OS',
      severity: 'warning',
      tooltip: `Berth supports macOS and Linux (detected ${binary.platform}/${binary.arch}).`
    }
  }
  if (binary.status === 'missing') {
    return {
      text: '$(warning) Berth · setup needed',
      severity: 'error',
      tooltip: 'Berth binary not installed. Click to open Berth sidebar and install.'
    }
  }
  if (!status) {
    return {
      text: '$(warning) Berth · setup needed',
      severity: 'error',
      tooltip: error ? `Berth status unavailable: ${error}` : 'Berth daemon not reachable yet.'
    }
  }

  const runningCount = status.running.length
  const leaseCount = status.leases.filter((l) => !l.shadow).length
  const waitingCount = status.waiting.length
  const held = formatGB(status.heldMB)
  const budget = formatGB(status.budgetMB)
  const freePct = Math.max(0, Math.min(100, Math.round(status.memory.freePct)))
  const { cpuPct } = extractCpuMetrics(status)
  const cpuTip = cpuPct !== null ? ` · CPU ${cpuPct}%` : ''

  if (status.memory.pressure === 'critical') {
    return {
      text: '$(error) Berth · critical',
      severity: 'error',
      tooltip: `Critical memory pressure (${freePct}% free${cpuTip}, ${held}/${budget} GB held, ${runningCount} running, ${waitingCount} waiting).`
    }
  }

  if (waitingCount > 0) {
    return {
      text: `$(warning) Berth · ${waitingCount} waiting`,
      severity: 'warning',
      tooltip: `${held}/${budget} GB held · ${runningCount} running · ${leaseCount} leases · ${waitingCount} waiting (${freePct}% free${cpuTip}, pressure ${status.memory.pressure}).`
    }
  }

  if (runningCount > 0) {
    const runLabel = runningCount === 1 ? '1 run' : `${runningCount} runs`
    return {
      text: `$(pulse) Berth ${held}/${budget} GB · ${runLabel}`,
      severity: 'normal',
      tooltip: `${held}/${budget} GB held · ${runningCount} running · ${leaseCount} leases · ${freePct}% free${cpuTip} (pressure ${status.memory.pressure}).`
    }
  }

  if (leaseCount > 0) {
    const label = leaseCount === 1 ? '1 lease' : `${leaseCount} leases`
    return {
      text: `$(pulse) Berth · ${freePct}% free · ${label}`,
      severity: 'normal',
      tooltip: `${label} active (non-blocking) · ${budget} GB budget available · ${freePct}% free${cpuTip} (pressure ${status.memory.pressure}).`
    }
  }

  return {
    text: `$(pulse) Berth · ${freePct}% free`,
    severity: 'normal',
    tooltip: `Idle · ${budget} GB budget available · ${freePct}% free${cpuTip} (pressure ${status.memory.pressure}).`
  }
}
