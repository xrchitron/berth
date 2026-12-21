import { execFile } from 'node:child_process'
import { accessSync, constants as fsConstants } from 'node:fs'
import * as os from 'node:os'
import * as path from 'node:path'
import type { Disposable, OrcaWorkerApi } from 'orca/worker'
import {
  installBerthBinary,
  PLUGIN_VERSION,
  resolveBerthHome,
  resolvePlatformTarget,
  type InstallOptions,
  type InstallResult
} from './install'
import { type PanelTabId } from './protocol'
import {
  compareVersions,
  deriveStatusBar,
  extractCpuMetrics,
  type ActionResult,
  type BerthSettingsState,
  type BerthViewState,
  type BinaryState,
  type DoctorCheck,
  type DoctorResponse,
  type HolderView,
  type HookOrcaRequest,
  type HookOrcaResponse,
  type LearnedKeyStat,
  type LeaseView,
  type SetupResponse,
  type ShadowEntry,
  type StatsResponse,
  type StatusResponse,
  type TelemetryEntry,
  type VersionInfo,
  type WaiterSnapshot
} from './status'
import { sanitizeLabel } from './view'

const DEFAULT_POLL_INTERVAL_MS = 5000
const MIN_POLL_INTERVAL_MS = 1000
const MAX_POLL_INTERVAL_MS = 60000
const DOCTOR_REFRESH_INTERVAL_MS = 60000
export const STATS_REFRESH_INTERVAL_MS = 60000
export const STATS_LEARNED_LIMIT = 200
export const PANEL_STATE_MAX_BYTES = 192 * 1024
const COMPACT_LABEL_MAX_CHARS = 300
const COMPACT_KEY_MAX_CHARS = 120
const MAX_RECENT_TELEMETRY = 10
const HOOK_TIMEOUT_MS = 1500
const CLI_TIMEOUT_MS = 8000
const ACTION_TIMEOUT_MS = 30000

export interface ExecResult {
  stdout: string
  stderr: string
  exitCode: number
}

export interface WorkerRuntimeDeps {
  env: Record<string, string | undefined>
  platform: string
  arch: string
  homedir: () => string
  now: () => number
  isExecutable: (filePath: string) => boolean
  exec: (
    binary: string,
    args: readonly string[],
    options?: { stdin?: string; timeoutMs?: number; env?: Record<string, string | undefined> }
  ) => Promise<ExecResult>
  installBinary: (options?: InstallOptions) => Promise<InstallResult>
  disablePolling?: boolean
}

function defaultIsExecutable(filePath: string): boolean {
  try {
    accessSync(filePath, fsConstants.X_OK)
    return true
  } catch {
    return false
  }
}

function defaultExec(
  binary: string,
  args: readonly string[],
  options?: { stdin?: string; timeoutMs?: number; env?: Record<string, string | undefined> }
): Promise<ExecResult> {
  return new Promise((resolve, reject) => {
    const child = execFile(
      binary,
      args,
      {
        timeout: options?.timeoutMs ?? CLI_TIMEOUT_MS,
        maxBuffer: 4 * 1024 * 1024,
        env: options?.env ?? process.env,
        encoding: 'utf8'
      },
      (error, stdout, stderr) => {
        if (!error) {
          resolve({ stdout: String(stdout ?? ''), stderr: String(stderr ?? ''), exitCode: 0 })
          return
        }
        if (typeof error.code === 'number') {
          resolve({
            stdout: String(stdout ?? ''),
            stderr: String(stderr ?? ''),
            exitCode: error.code
          })
          return
        }
        reject(error)
      }
    )

    if (options?.stdin !== undefined && child.stdin) {
      child.stdin.write(options.stdin)
      child.stdin.end()
    }
  })
}

function createDefaultDeps(): WorkerRuntimeDeps {
  return {
    env: process.env,
    platform: process.platform,
    arch: process.arch,
    homedir: () => os.homedir(),
    now: () => Date.now(),
    isExecutable: defaultIsExecutable,
    exec: defaultExec,
    installBinary: installBerthBinary
  }
}

function gopathBinDirs(env: Record<string, string | undefined>): string[] {
  const gopath = env.GOPATH?.trim()
  if (!gopath) return []
  const dirs: string[] = []
  for (const entry of gopath.split(path.delimiter)) {
    const trimmed = entry.trim()
    if (trimmed) {
      dirs.push(path.join(trimmed, 'bin'))
    }
  }
  return dirs
}

export function candidateBinaryPaths(deps: Pick<WorkerRuntimeDeps, 'env' | 'platform' | 'homedir'>): string[] {
  const home = deps.homedir()
  const berthHome = resolveBerthHome(deps.env, deps.platform, home)
  const candidates: string[] = [path.join(berthHome, 'bin', 'berth')]

  const pathEnv = deps.env.PATH ?? ''
  for (const dir of pathEnv.split(path.delimiter)) {
    const trimmed = dir.trim()
    if (trimmed) {
      candidates.push(path.join(trimmed, 'berth'))
    }
  }

  candidates.push(
    path.join(home, '.local', 'bin', 'berth'),
    '/opt/homebrew/bin/berth',
    '/usr/local/bin/berth',
    '/home/linuxbrew/.linuxbrew/bin/berth'
  )

  for (const goBin of gopathBinDirs(deps.env)) {
    candidates.push(path.join(goBin, 'berth'))
  }
  candidates.push(path.join(home, 'go', 'bin', 'berth'))

  return [...new Set(candidates)]
}

export function findBerthBinary(
  deps: Pick<WorkerRuntimeDeps, 'env' | 'platform' | 'homedir' | 'isExecutable'>
): string | null {
  for (const candidate of candidateBinaryPaths(deps)) {
    if (deps.isExecutable(candidate)) {
      return candidate
    }
  }
  return null
}

export function candidateOrcaCliPaths(deps: Pick<WorkerRuntimeDeps, 'env' | 'homedir'>): string[] {
  const home = deps.homedir()
  const candidates: string[] = []
  const envOverride = deps.env.ORCA_CLI_COMMAND?.trim()
  if (envOverride) {
    candidates.push(envOverride)
  }

  const pathEnv = deps.env.PATH ?? ''
  for (const dir of pathEnv.split(path.delimiter)) {
    const trimmed = dir.trim()
    if (trimmed) {
      candidates.push(path.join(trimmed, 'orca'))
    }
  }

  candidates.push(
    '/Applications/Orca.app/Contents/Resources/bin/orca',
    path.join(home, '.local', 'bin', 'orca'),
    '/opt/homebrew/bin/orca',
    '/usr/local/bin/orca',
    '/home/linuxbrew/.linuxbrew/bin/orca'
  )

  return [...new Set(candidates)]
}

export function findOrcaCli(deps: Pick<WorkerRuntimeDeps, 'env' | 'homedir' | 'isExecutable'>): string | null {
  const envOverride = deps.env.ORCA_CLI_COMMAND?.trim()
  if (envOverride && !envOverride.includes('/') && !envOverride.includes(path.sep)) {
    const pathEnv = deps.env.PATH ?? ''
    for (const dir of pathEnv.split(path.delimiter)) {
      const trimmed = dir.trim()
      if (trimmed) {
        const resolved = path.join(trimmed, envOverride)
        if (deps.isExecutable(resolved)) {
          return resolved
        }
      }
    }
  }
  for (const candidate of candidateOrcaCliPaths(deps)) {
    if (deps.isExecutable(candidate)) {
      return candidate
    }
  }
  return envOverride && !envOverride.includes('/') && !envOverride.includes(path.sep) ? envOverride : null
}

interface OrcaPluginListItem {
  pluginKey?: string
  name?: string
  status?: string
  panels?: Array<{ id?: string }>
}

interface OrcaPluginListResponse {
  ok?: boolean
  result?: { plugins?: OrcaPluginListItem[] }
  plugins?: OrcaPluginListItem[]
}

function matchBerthPluginKey(raw: string): string | null {
  const parsed = parseJsonSafe<OrcaPluginListResponse | OrcaPluginListItem[]>(raw)
  if (!parsed) return null
  const list: OrcaPluginListItem[] = Array.isArray(parsed)
    ? parsed
    : Array.isArray(parsed.result?.plugins)
      ? parsed.result.plugins
      : Array.isArray(parsed.plugins)
        ? parsed.plugins
        : []

  const matches = list.filter((p) => {
    const key = p.pluginKey ?? ''
    if (!key) return false
    if (key === 'local.berth' || key === 'xrchitron.berth' || key.endsWith('.berth')) {
      return true
    }
    return p.name === 'Berth' && Array.isArray(p.panels) && p.panels.some((panel) => panel.id === 'details')
  })

  if (matches.length === 0) return null
  const running = matches.find((p) => p.status === 'running')
  return (running ?? matches[0]).pluginKey ?? null
}

function clampPollInterval(raw: unknown): number {
  const num = typeof raw === 'number' && Number.isFinite(raw) ? Math.round(raw) : DEFAULT_POLL_INTERVAL_MS
  return Math.max(MIN_POLL_INTERVAL_MS, Math.min(MAX_POLL_INTERVAL_MS, num))
}

function parseJsonSafe<T>(raw: string): T | null {
  const trimmed = raw.trim()
  if (!trimmed) return null
  try {
    return JSON.parse(trimmed) as T
  } catch {
    return null
  }
}

function errorMessage(err: unknown): string {
  if (err instanceof Error) return err.message
  return String(err)
}

function jsonUtf8Bytes(value: unknown): number {
  return Buffer.byteLength(JSON.stringify(value), 'utf8')
}

/**
 * Recursively strips own properties with `undefined` (or function/symbol) values and normalizes
 * non-finite numbers (`NaN`, `±Infinity`) so every worker RPC response and panel post satisfies
 * Orca's strict recursive `JsonValue` validator (which rejects `{ key: undefined }` even though
 * `JSON.stringify` silently omits it).
 */
export function sanitizeStrictJson<T>(value: T): T {
  if (value === null || typeof value === 'string' || typeof value === 'boolean') {
    return value
  }
  if (typeof value === 'number') {
    return (Number.isFinite(value) ? value : 0) as T
  }
  if (Array.isArray(value)) {
    return value.map((item) => (item === undefined ? null : sanitizeStrictJson(item))) as T
  }
  if (typeof value === 'object') {
    const out: Record<string, unknown> = {}
    for (const [k, v] of Object.entries(value as Record<string, unknown>)) {
      if (v === undefined || typeof v === 'function' || typeof v === 'symbol') {
        continue
      }
      out[k] = sanitizeStrictJson(v)
    }
    return out as T
  }
  return null as T
}

function compactHolder(r: HolderView): HolderView {
  const out: HolderView = {
    id: r.id,
    label: sanitizeLabel(r.label, COMPACT_LABEL_MAX_CHARS),
    estimateMB: r.estimateMB,
    since: r.since,
    elapsedSec: r.elapsedSec
  }
  if (r.source) out.source = sanitizeLabel(r.source, 48)
  if (r.priority) out.priority = r.priority
  if (r.currentMB) out.currentMB = r.currentMB
  if (r.estimateSource) out.estimateSource = sanitizeLabel(r.estimateSource, 32)
  if (r.pid) out.pid = r.pid
  if (r.avgDurationMs) out.avgDurationMs = r.avgDurationMs
  if (r.inheritedFrom) out.inheritedFrom = sanitizeLabel(r.inheritedFrom, 80)
  if (r.forced) out.forced = true
  if (r.nonBlocking) out.nonBlocking = true
  return out
}

function compactLease(l: LeaseView): LeaseView {
  const out: LeaseView = {
    id: l.id,
    label: sanitizeLabel(l.label, COMPACT_LABEL_MAX_CHARS),
    weightMB: l.weightMB,
    since: l.since,
    expiresAt: l.expiresAt,
    heldSec: l.heldSec,
    expiresInSec: l.expiresInSec
  }
  if (l.source) out.source = sanitizeLabel(l.source, 48)
  if (l.sessionId) out.sessionId = sanitizeLabel(l.sessionId, 80)
  if (l.shadow) out.shadow = true
  if (l.forced) out.forced = true
  if (l.nonBlocking !== undefined) out.nonBlocking = l.nonBlocking
  return out
}

function compactWaiter(w: WaiterSnapshot): WaiterSnapshot {
  const out: WaiterSnapshot = {
    position: w.position,
    label: sanitizeLabel(w.label, COMPACT_LABEL_MAX_CHARS),
    priority: w.priority,
    estimateMB: w.estimateMB,
    queuedAt: w.queuedAt,
    reason: sanitizeLabel(w.reason, 240)
  }
  if (w.id !== undefined) out.id = w.id
  if (w.mode !== undefined) out.mode = w.mode
  if (w.pid !== undefined) out.pid = w.pid
  if (w.promoted) out.promoted = true
  if (w.source) out.source = sanitizeLabel(w.source, 48)
  if (w.estimateSource) out.estimateSource = sanitizeLabel(w.estimateSource, 32)
  if (w.etaSec) out.etaSec = w.etaSec
  return out
}

function compactMemory(m: StatusResponse['memory']): StatusResponse['memory'] {
  const out: StatusResponse['memory'] = {
    freePct: Number.isFinite(m.freePct) ? m.freePct : 0,
    pressure: m.pressure,
    totalBytes: Number.isFinite(m.totalBytes) ? m.totalBytes : 0,
    freeSource: sanitizeLabel(m.freeSource, 48),
    pressureSource: sanitizeLabel(m.pressureSource, 48)
  }
  if (typeof m.totalMB === 'number' && Number.isFinite(m.totalMB)) out.totalMB = m.totalMB
  if (typeof m.cpuPct === 'number' && Number.isFinite(m.cpuPct)) out.cpuPct = m.cpuPct
  if (typeof m.cpus === 'number' && Number.isFinite(m.cpus)) out.cpus = m.cpus
  if (typeof m.cpuSupported === 'boolean') out.cpuSupported = m.cpuSupported
  if (m.cpuSource) out.cpuSource = sanitizeLabel(m.cpuSource, 48)
  return out
}

function compactStatus(status: StatusResponse): StatusResponse {
  const out: StatusResponse = {
    daemonVersion: sanitizeLabel(status.daemonVersion, 64),
    mode: sanitizeLabel(status.mode, 32),
    policy: sanitizeLabel(status.policy, 32),
    budgetMB: status.budgetMB,
    heldMB: status.heldMB,
    remainingMB: status.remainingMB,
    minFreePct: status.minFreePct,
    settleSec: status.settleSec,
    memory: compactMemory(status.memory),
    running: status.running.map(compactHolder),
    leases: status.leases.map(compactLease),
    waiting: status.waiting.map(compactWaiter)
  }
  if (status.daemonPid !== undefined) out.daemonPid = status.daemonPid
  if (status.maxCpuPct !== undefined) out.maxCpuPct = status.maxCpuPct
  if (status.cpuPct !== undefined) out.cpuPct = status.cpuPct
  if (status.cpus !== undefined) out.cpus = status.cpus
  if (status.swap) out.swap = sanitizeLabel(status.swap, 200)
  if (status.composeError) out.composeError = sanitizeLabel(status.composeError, 200)
  return out
}

function compactLearnedItem(item: LearnedKeyStat): LearnedKeyStat {
  const display = sanitizeLabel(item.display || item.label, COMPACT_LABEL_MAX_CHARS)
  const out: LearnedKeyStat = {
    key: sanitizeLabel(item.key, COMPACT_KEY_MAX_CHARS),
    display,
    label: '',
    sampleCount: item.sampleCount,
    estimateMB: item.estimateMB,
    estimateSource: sanitizeLabel(item.estimateSource, 32),
    lastPeakMB: item.lastPeakMB
  }
  if (item.avgDurationMs) out.avgDurationMs = item.avgDurationMs
  if (item.lastSeen) out.lastSeen = item.lastSeen
  return out
}

function compactTelemetryEntry(entry: TelemetryEntry): TelemetryEntry {
  const out: TelemetryEntry = {
    timestamp: entry.timestamp,
    label: sanitizeLabel(entry.label, COMPACT_LABEL_MAX_CHARS),
    key: '',
    policy: sanitizeLabel(entry.policy, 32),
    estimateMB: entry.estimateMB,
    estimateSource: sanitizeLabel(entry.estimateSource, 32),
    peakMB: entry.peakMB,
    waitMs: entry.waitMs,
    durationMs: entry.durationMs,
    exitCode: entry.exitCode,
    outcome: sanitizeLabel(entry.outcome, 48)
  }
  if (entry.class) out.class = sanitizeLabel(entry.class, 32)
  if (entry.learnedEstimateMB) out.learnedEstimateMB = entry.learnedEstimateMB
  if (entry.staticEstimateMB) out.staticEstimateMB = entry.staticEstimateMB
  if (entry.inherited) out.inherited = true
  if (entry.forced) out.forced = true
  if (entry.pressureAtStart) out.pressureAtStart = sanitizeLabel(entry.pressureAtStart, 24)
  if (entry.pressureAtEnd) out.pressureAtEnd = sanitizeLabel(entry.pressureAtEnd, 24)
  return out
}

function compactShadowEntry(entry: ShadowEntry): ShadowEntry {
  const out: ShadowEntry = {
    timestamp: entry.timestamp,
    label: sanitizeLabel(entry.label, COMPACT_LABEL_MAX_CHARS),
    key: '',
    heavyRunWeightMB: entry.heavyRunWeightMB,
    heavyRunWaitMs: entry.heavyRunWaitMs,
    berthEstimateMB: entry.berthEstimateMB,
    berthEstimateSource: sanitizeLabel(entry.berthEstimateSource, 32),
    berthWouldAdmit: entry.berthWouldAdmit,
    peakMB: entry.peakMB,
    durationMs: entry.durationMs,
    outcome: sanitizeLabel(entry.outcome, 48)
  }
  if (entry.class) out.class = sanitizeLabel(entry.class, 32)
  if (entry.berthWaitReason) out.berthWaitReason = sanitizeLabel(entry.berthWaitReason, 180)
  if (entry.pressureAtStart) out.pressureAtStart = sanitizeLabel(entry.pressureAtStart, 24)
  if (entry.pressureAtEnd) out.pressureAtEnd = sanitizeLabel(entry.pressureAtEnd, 24)
  return out
}

function compactStats(stats: StatsResponse): StatsResponse {
  const rawLearned = Array.isArray(stats.learned) ? stats.learned : []
  const learnedTotalCount =
    typeof stats.learnedTotalCount === 'number' && Number.isFinite(stats.learnedTotalCount)
      ? Math.max(Math.trunc(stats.learnedTotalCount), rawLearned.length)
      : rawLearned.length
  const rawTelRecent = Array.isArray(stats.telemetry?.recent) ? stats.telemetry.recent : []
  const rawShadowRecent = Array.isArray(stats.shadow?.recent) ? stats.shadow.recent : []

  return {
    policy: sanitizeLabel(stats.policy, 32),
    minSamples: stats.minSamples,
    p90SafetyMargin: stats.p90SafetyMargin,
    learnedTotalCount,
    learned: rawLearned.slice(0, STATS_LEARNED_LIMIT).map(compactLearnedItem),
    telemetry: {
      ...stats.telemetry,
      recent: rawTelRecent.slice(-MAX_RECENT_TELEMETRY).map(compactTelemetryEntry)
    },
    shadow: {
      ...stats.shadow,
      recent: rawShadowRecent.slice(-MAX_RECENT_TELEMETRY).map(compactShadowEntry)
    }
  }
}

function compactDoctor(doctor: DoctorResponse): DoctorResponse {
  return {
    ok: Boolean(doctor.ok),
    version: sanitizeLabel(doctor.version, 80),
    os: sanitizeLabel(doctor.os, 32),
    arch: sanitizeLabel(doctor.arch, 32),
    berthHome: sanitizeLabel(doctor.berthHome, 240),
    checks: doctor.checks.map((c) => {
      const out: DoctorCheck = {
        id: sanitizeLabel(c.id, 80),
        status: c.status,
        summary: sanitizeLabel(c.summary, COMPACT_LABEL_MAX_CHARS)
      }
      if (typeof c.installed === 'boolean') out.installed = c.installed
      if (c.path) out.path = sanitizeLabel(c.path, 240)
      return out
    })
  }
}

function trimArrayToFit<T>(
  items: readonly T[],
  keepFromEnd: boolean,
  apply: (slice: T[]) => void,
  fits: () => boolean
): void {
  if (items.length === 0) return
  let lo = 0
  let hi = items.length - 1
  let best = 0
  while (lo <= hi) {
    const mid = Math.floor((lo + hi) / 2)
    const slice = keepFromEnd ? items.slice(items.length - mid) : items.slice(0, mid)
    apply(slice)
    if (fits()) {
      best = mid
      lo = mid + 1
    } else {
      hi = mid - 1
    }
  }
  const finalSlice = keepFromEnd ? items.slice(items.length - best) : items.slice(0, best)
  apply(finalSlice)
}

/**
 * Compacts BerthViewState before posting over Orca panel IPC (`orca.panels.post`) or returning
 * from worker RPC handlers, enforcing a strict UTF-8 byte budget well below Orca's 256 KiB cap.
 */
export function compactViewStateForPanel(
  raw: BerthViewState,
  maxBytes = PANEL_STATE_MAX_BYTES
): BerthViewState {
  const compacted: BerthViewState = sanitizeStrictJson({
    binary: {
      ...raw.binary,
      path: raw.binary.path ? sanitizeLabel(raw.binary.path, 300) : null,
      version: raw.binary.version ? sanitizeLabel(raw.binary.version, 80) : null,
      berthHome: sanitizeLabel(raw.binary.berthHome, 300)
    },
    status: raw.status ? compactStatus(raw.status) : null,
    stats: raw.stats ? compactStats(raw.stats) : null,
    doctor: raw.doctor ? compactDoctor(raw.doctor) : null,
    settings: { ...raw.settings },
    statusBar: {
      ...raw.statusBar,
      text: sanitizeLabel(raw.statusBar.text, 160),
      tooltip: sanitizeLabel(raw.statusBar.tooltip, 400)
    },
    lastUpdatedAt: raw.lastUpdatedAt,
    error: raw.error ? sanitizeLabel(raw.error, 500) : null
  })

  const fits = (): boolean => jsonUtf8Bytes(compacted) <= maxBytes
  if (fits()) {
    return compacted
  }

  if (compacted.stats && compacted.stats.learned.length > 0) {
    const learned = compacted.stats.learned
    trimArrayToFit(
      learned,
      false,
      (slice) => {
        compacted.stats = { ...compacted.stats!, learned: slice }
      },
      fits
    )
    if (fits()) return compacted
  }

  if (compacted.stats && compacted.stats.telemetry.recent.length > 0) {
    const recent = compacted.stats.telemetry.recent
    trimArrayToFit(
      recent,
      true,
      (slice) => {
        compacted.stats = {
          ...compacted.stats!,
          telemetry: { ...compacted.stats!.telemetry, recent: slice }
        }
      },
      fits
    )
    if (fits()) return compacted
  }

  if (compacted.stats && compacted.stats.shadow.recent.length > 0) {
    const recent = compacted.stats.shadow.recent
    trimArrayToFit(
      recent,
      true,
      (slice) => {
        compacted.stats = {
          ...compacted.stats!,
          shadow: { ...compacted.stats!.shadow, recent: slice }
        }
      },
      fits
    )
    if (fits()) return compacted
  }

  if (compacted.doctor && compacted.doctor.checks.length > 0) {
    const checks = compacted.doctor.checks
    trimArrayToFit(
      checks,
      false,
      (slice) => {
        compacted.doctor = { ...compacted.doctor!, checks: slice }
      },
      fits
    )
    if (fits()) return compacted
  }

  if (compacted.status && compacted.status.waiting.length > 0) {
    const waiting = compacted.status.waiting
    trimArrayToFit(
      waiting,
      false,
      (slice) => {
        compacted.status = { ...compacted.status!, waiting: slice }
      },
      fits
    )
    if (fits()) return compacted
  }

  if (compacted.status && compacted.status.leases.length > 0) {
    const leases = compacted.status.leases
    trimArrayToFit(
      leases,
      false,
      (slice) => {
        compacted.status = { ...compacted.status!, leases: slice }
      },
      fits
    )
    if (fits()) return compacted
  }

  if (compacted.status && compacted.status.running.length > 0) {
    const running = compacted.status.running
    trimArrayToFit(
      running,
      false,
      (slice) => {
        compacted.status = { ...compacted.status!, running: slice }
      },
      fits
    )
  }

  return compacted
}

function hasCompletedJobs(
  prevRunningIds: ReadonlySet<number>,
  prevWaitingIds: ReadonlySet<number>,
  nextStatus: StatusResponse | null
): boolean {
  if (!nextStatus) return false
  const nextRunningIds = new Set(nextStatus.running.map((r) => r.id))
  const nextWaitingIds = new Set(
    nextStatus.waiting
      .map((w) => w.id)
      .filter((id): id is number => typeof id === 'number' && Number.isInteger(id) && id > 0)
  )
  for (const id of prevRunningIds) {
    if (!nextRunningIds.has(id)) {
      return true
    }
  }
  for (const id of prevWaitingIds) {
    if (!nextWaitingIds.has(id) && !nextRunningIds.has(id)) {
      return true
    }
  }
  return false
}

const UNSUPPORTED_LIMIT_PATTERN =
  /(?:flag provided but not defined|unknown (?:flag|option)|unexpected argument|unrecognized option)[^\n]*limit/i
const INVALID_LIMIT_VALUE_PATTERN = /invalid --limit|--limit requires/i

function isExplicitStatsLimitError(res: ExecResult): boolean {
  return UNSUPPORTED_LIMIT_PATTERN.test(`${res.stderr}\n${res.stdout}`)
}

function isUnsupportedStatsLimitError(res: ExecResult): boolean {
  if (res.exitCode === 0) return false
  if (isExplicitStatsLimitError(res)) return true
  return res.exitCode === 2 && !INVALID_LIMIT_VALUE_PATTERN.test(`${res.stderr}\n${res.stdout}`)
}

export interface RefreshOptions {
  forceStats?: boolean
  mustRunAfterInFlight?: boolean
}

export interface BerthWorkerController {
  refresh: (includeDoctor?: boolean, options?: RefreshOptions) => Promise<BerthViewState>
  getState: () => BerthViewState
  dispose: () => void
}

let activeController: BerthWorkerController | null = null

export function createBerthWorker(
  orca: OrcaWorkerApi,
  overrides: Partial<WorkerRuntimeDeps> = {}
): BerthWorkerController {
  const deps: WorkerRuntimeDeps = { ...createDefaultDeps(), ...overrides }
  const disposables: Disposable[] = []
  let pollTimer: ReturnType<typeof setInterval> | null = null
  let disposed = false
  let lastDoctorAt = 0
  let lastStatsAt = 0
  let lastStatsAttemptAt = 0
  let prevRunningIds = new Set<number>()
  let prevWaitingIds = new Set<number>()
  let statsLimitUnsupportedForBinary: {
    path: string
    binaryVersion: string | null
    daemonVersion: string | null
  } | null = null
  let activeRefresh: {
    promise: Promise<BerthViewState>
    forceDoctor: boolean
    forceStats: boolean
  } | null = null
  let queuedRefresh: {
    forceDoctor: boolean
    forceStats: boolean
    promise: Promise<BerthViewState>
    resolve: (state: BerthViewState) => void
    reject: (err: unknown) => void
  } | null = null
  let cachedPluginKey: string | null = null

  const homeDir = deps.homedir()
  const berthHome = resolveBerthHome(deps.env, deps.platform, homeDir)
  const execEnv: Record<string, string | undefined> = {
    ...deps.env,
    HOME: deps.env.HOME || homeDir,
    BERTH_HOME: berthHome
  }
  const supportedTarget = resolvePlatformTarget(deps.platform, deps.arch)

  function runCli(
    binary: string,
    args: readonly string[],
    options?: { stdin?: string; timeoutMs?: number }
  ): Promise<ExecResult> {
    return deps.exec(binary, args, { ...options, env: execEnv })
  }

  let settings: BerthSettingsState = {
    enableOrcaHook: true,
    pollIntervalMs: DEFAULT_POLL_INTERVAL_MS
  }

  let state: BerthViewState = {
    binary: {
      status: supportedTarget ? 'missing' : 'unsupported',
      path: null,
      version: null,
      expectedVersion: PLUGIN_VERSION,
      platform: deps.platform,
      arch: deps.arch,
      berthHome
    },
    status: null,
    stats: null,
    doctor: null,
    settings: { ...settings },
    statusBar: deriveStatusBar(
      {
        status: supportedTarget ? 'missing' : 'unsupported',
        path: null,
        version: null,
        expectedVersion: PLUGIN_VERSION,
        platform: deps.platform,
        arch: deps.arch,
        berthHome
      },
      null,
      null
    ),
    lastUpdatedAt: null,
    error: null
  }

  async function syncSettings(): Promise<void> {
    try {
      const raw = await orca.settings.get()
      const enableOrcaHook = typeof raw.enableOrcaHook === 'boolean' ? raw.enableOrcaHook : true
      const pollIntervalMs = clampPollInterval(raw.pollIntervalMs)
      const pollChanged = pollIntervalMs !== settings.pollIntervalMs
      settings = { enableOrcaHook, pollIntervalMs }
      state = sanitizeStrictJson({ ...state, settings: { ...settings } })
      if (pollChanged && !deps.disablePolling) {
        restartPollTimer()
      }
    } catch (err) {
      orca.log(`settings read failed: ${errorMessage(err)}`)
    }
  }

  function postPanelState(next: BerthViewState): void {
    orca.panels.post('berth.state', sanitizeStrictJson(next))
  }

  async function updateStatusBar(next: BerthViewState): Promise<void> {
    try {
      await orca.host.call('statusBar.update', {
        id: 'capacity',
        text: next.statusBar.text,
        tone: next.statusBar.tone,
        tooltip: next.statusBar.tooltip
      })
    } catch (err) {
      orca.log(`statusBar.update skipped: ${errorMessage(err)}`)
    }
  }

  async function inspectBinary(binaryPath: string | null): Promise<BinaryState> {
    if (!supportedTarget) {
      return {
        status: 'unsupported',
        path: binaryPath,
        version: null,
        expectedVersion: PLUGIN_VERSION,
        platform: deps.platform,
        arch: deps.arch,
        berthHome
      }
    }
    if (!binaryPath) {
      return {
        status: 'missing',
        path: null,
        version: null,
        expectedVersion: PLUGIN_VERSION,
        platform: deps.platform,
        arch: deps.arch,
        berthHome
      }
    }

    let version: string | null = null
    try {
      const res = await runCli(binaryPath, ['version', '--json'], { timeoutMs: CLI_TIMEOUT_MS })
      if (res.exitCode === 0) {
        const parsed = parseJsonSafe<VersionInfo>(res.stdout)
        version = parsed?.version ?? res.stdout.trim()
      }
    } catch {
      version = null
    }

    const cmp = compareVersions(version, PLUGIN_VERSION)
    return {
      status: version && cmp < 0 ? 'outdated' : 'ready',
      path: binaryPath,
      version,
      expectedVersion: PLUGIN_VERSION,
      platform: deps.platform,
      arch: deps.arch,
      berthHome
    }
  }

  async function runDoctor(binaryPath: string): Promise<DoctorResponse | null> {
    try {
      const res = await runCli(binaryPath, ['doctor', '--json'], { timeoutMs: CLI_TIMEOUT_MS })
      // `berth doctor --json` exits 0 when healthy or 1 when checks warn/fail; parse stdout in both cases.
      if (res.exitCode === 0 || res.exitCode === 1) {
        const parsed = parseJsonSafe<DoctorResponse>(res.stdout)
        if (parsed && Array.isArray(parsed.checks)) {
          lastDoctorAt = deps.now()
          return parsed
        }
      }
      return null
    } catch {
      return null
    }
  }

  function parseStatsPayload(raw: string): StatsResponse | null {
    const parsed = parseJsonSafe<StatsResponse>(raw)
    if (!parsed) {
      return null
    }
    const learned = Array.isArray(parsed.learned) ? parsed.learned : []
    const learnedTotalCount =
      typeof parsed.learnedTotalCount === 'number' && Number.isFinite(parsed.learnedTotalCount)
        ? Math.max(Math.trunc(parsed.learnedTotalCount), learned.length)
        : learned.length
    return {
      ...parsed,
      learnedTotalCount,
      learned,
      telemetry: {
        ...parsed.telemetry,
        recent: Array.isArray(parsed.telemetry?.recent) ? parsed.telemetry.recent : []
      },
      shadow: {
        ...parsed.shadow,
        recent: Array.isArray(parsed.shadow?.recent) ? parsed.shadow.recent : []
      }
    }
  }

  function isStatsLimitUnsupported(
    binaryPath: string,
    binaryVersion: string | null,
    daemonVersion: string | null
  ): boolean {
    if (!statsLimitUnsupportedForBinary) return false
    if (statsLimitUnsupportedForBinary.path !== binaryPath) return false
    if (statsLimitUnsupportedForBinary.binaryVersion !== binaryVersion) return false
    if (
      statsLimitUnsupportedForBinary.daemonVersion !== null &&
      daemonVersion !== null &&
      statsLimitUnsupportedForBinary.daemonVersion !== daemonVersion
    ) {
      return false
    }
    return true
  }

  async function fetchStats(
    binaryPath: string,
    binaryVersion: string | null,
    daemonVersion: string | null
  ): Promise<StatsResponse | null> {
    lastStatsAttemptAt = deps.now()
    try {
      const skipLimit = isStatsLimitUnsupported(binaryPath, binaryVersion, daemonVersion)
      if (!skipLimit && statsLimitUnsupportedForBinary) {
        statsLimitUnsupportedForBinary = null
      }

      if (skipLimit) {
        const legacyResult = await runCli(binaryPath, ['stats', '--json'], { timeoutMs: CLI_TIMEOUT_MS })
        if (legacyResult.exitCode !== 0) {
          return null
        }
        const normalized = parseStatsPayload(legacyResult.stdout)
        if (!normalized) {
          return null
        }
        lastStatsAt = deps.now()
        lastStatsAttemptAt = lastStatsAt
        return normalized
      }

      const statsResult = await runCli(binaryPath, ['stats', '--json', '--limit', String(STATS_LEARNED_LIMIT)], {
        timeoutMs: CLI_TIMEOUT_MS
      })
      if (statsResult.exitCode === 0) {
        const normalized = parseStatsPayload(statsResult.stdout)
        if (!normalized) {
          return null
        }
        lastStatsAt = deps.now()
        lastStatsAttemptAt = lastStatsAt
        return normalized
      }

      if (isUnsupportedStatsLimitError(statsResult)) {
        const fallbackResult = await runCli(binaryPath, ['stats', '--json'], {
          timeoutMs: CLI_TIMEOUT_MS
        })
        if (isExplicitStatsLimitError(statsResult) || fallbackResult.exitCode === 0) {
          statsLimitUnsupportedForBinary = {
            path: binaryPath,
            binaryVersion,
            daemonVersion
          }
        }
        if (fallbackResult.exitCode !== 0) {
          return null
        }
        const normalized = parseStatsPayload(fallbackResult.stdout)
        if (!normalized) {
          return null
        }
        lastStatsAt = deps.now()
        lastStatsAttemptAt = lastStatsAt
        return normalized
      }

      return null
    } catch {
      return null
    }
  }

  async function performRefresh(forceDoctor = false, forceStats = false): Promise<BerthViewState> {
    const binaryPath = findBerthBinary(deps)
    const binary = await inspectBinary(binaryPath)

    if (!binaryPath || binary.status === 'missing' || binary.status === 'unsupported') {
      const statusBar = deriveStatusBar(binary, null, null)
      const next = compactViewStateForPanel({
        binary,
        status: null,
        stats: null,
        doctor: null,
        settings: { ...settings },
        statusBar,
        lastUpdatedAt: deps.now(),
        error: null
      })
      lastDoctorAt = 0
      lastStatsAt = 0
      lastStatsAttemptAt = 0
      statsLimitUnsupportedForBinary = null
      prevRunningIds = new Set<number>()
      prevWaitingIds = new Set<number>()
      state = next
      if (!disposed) {
        await updateStatusBar(next)
        if (!disposed) {
          postPanelState(next)
        }
      }
      return next
    }

    const now = deps.now()
    const shouldRunDoctor = forceDoctor || !state.doctor || now - lastDoctorAt >= DOCTOR_REFRESH_INTERVAL_MS
    const needStatsUpfront =
      forceStats ||
      lastStatsAttemptAt === 0 ||
      now - Math.max(lastStatsAt, lastStatsAttemptAt) >= STATS_REFRESH_INTERVAL_MS
    const knownDaemonVersion = state.status?.daemonVersion ?? state.doctor?.version ?? null

    let nextStatus: StatusResponse | null = null
    let nextStats: StatsResponse | null = state.stats
    let nextDoctor: DoctorResponse | null = state.doctor
    let refreshError: string | null = null

    const [statusResult, upfrontStats, doctorResult] = await Promise.all([
      runCli(binaryPath, ['status', '--json'], { timeoutMs: CLI_TIMEOUT_MS }).catch((err: unknown) => ({
        error: errorMessage(err)
      })),
      needStatsUpfront ? fetchStats(binaryPath, binary.version, knownDaemonVersion) : Promise.resolve(null),
      shouldRunDoctor ? runDoctor(binaryPath) : Promise.resolve(state.doctor)
    ])

    if ('error' in statusResult) {
      refreshError = statusResult.error
    } else if (statusResult.exitCode !== 0) {
      refreshError = statusResult.stderr.trim() || `berth status exited with code ${statusResult.exitCode}`
    } else {
      const parsed = parseJsonSafe<StatusResponse>(statusResult.stdout)
      if (parsed && parsed.memory && typeof parsed.memory.freePct === 'number') {
        const cpu = extractCpuMetrics(parsed)
        const normalizedStatus: StatusResponse = {
          ...parsed,
          cpuPct: cpu.cpuPct,
          running: Array.isArray(parsed.running) ? parsed.running : [],
          leases: Array.isArray(parsed.leases) ? parsed.leases : [],
          waiting: Array.isArray(parsed.waiting) ? parsed.waiting : []
        }
        if (cpu.cpus !== null) {
          normalizedStatus.cpus = cpu.cpus
        } else {
          delete normalizedStatus.cpus
        }
        if (cpu.maxCpuPct !== null) {
          normalizedStatus.maxCpuPct = cpu.maxCpuPct
        } else {
          delete normalizedStatus.maxCpuPct
        }
        nextStatus = normalizedStatus
      } else {
        refreshError = 'berth status returned invalid JSON'
      }
    }

    const resolvedDaemonVersion = nextStatus?.daemonVersion ?? doctorResult?.version ?? null
    if (statsLimitUnsupportedForBinary && statsLimitUnsupportedForBinary.path === binaryPath) {
      if (statsLimitUnsupportedForBinary.daemonVersion === null) {
        statsLimitUnsupportedForBinary.daemonVersion = resolvedDaemonVersion
      } else if (
        resolvedDaemonVersion !== null &&
        statsLimitUnsupportedForBinary.daemonVersion !== resolvedDaemonVersion
      ) {
        statsLimitUnsupportedForBinary = null
      }
    }

    const jobFinished = hasCompletedJobs(prevRunningIds, prevWaitingIds, nextStatus)
    if (nextStatus) {
      prevRunningIds = new Set(nextStatus.running.map((r) => r.id))
      prevWaitingIds = new Set(
        nextStatus.waiting
          .map((w) => w.id)
          .filter((id): id is number => typeof id === 'number' && Number.isInteger(id) && id > 0)
      )
    }

    if (upfrontStats) {
      nextStats = upfrontStats
    } else if (!needStatsUpfront && jobFinished) {
      const postFinishStats = await fetchStats(binaryPath, binary.version, resolvedDaemonVersion)
      if (postFinishStats) {
        nextStats = postFinishStats
      }
    }

    nextDoctor = doctorResult

    const statusBar = deriveStatusBar(binary, nextStatus, refreshError)
    const next = compactViewStateForPanel({
      binary,
      status: nextStatus,
      stats: nextStats,
      doctor: nextDoctor,
      settings: { ...settings },
      statusBar,
      lastUpdatedAt: deps.now(),
      error: refreshError
    })
    state = next
    if (!disposed) {
      await updateStatusBar(next)
      if (!disposed) {
        postPanelState(next)
      }
    }
    return next
  }

  function runRefreshPass(
    forceDoctor: boolean,
    forceStats: boolean,
    deferred?: {
      promise: Promise<BerthViewState>
      resolve: (state: BerthViewState) => void
      reject: (err: unknown) => void
    }
  ): Promise<BerthViewState> {
    let resolvePass!: (state: BerthViewState) => void
    let rejectPass!: (err: unknown) => void
    const promise =
      deferred?.promise ??
      new Promise<BerthViewState>((res, rej) => {
        resolvePass = res
        rejectPass = rej
      })
    const resolve = deferred?.resolve ?? resolvePass
    const reject = deferred?.reject ?? rejectPass

    activeRefresh = { promise, forceDoctor, forceStats }

    performRefresh(forceDoctor, forceStats).then(
      (result) => {
        advanceRefreshQueue()
        resolve(result)
      },
      (err) => {
        advanceRefreshQueue()
        reject(err)
      }
    )

    return promise
  }

  function advanceRefreshQueue(): void {
    if (queuedRefresh && !disposed) {
      const next = queuedRefresh
      queuedRefresh = null
      runRefreshPass(next.forceDoctor, next.forceStats, next)
      return
    }
    if (queuedRefresh && disposed) {
      const next = queuedRefresh
      queuedRefresh = null
      activeRefresh = null
      next.resolve(state)
      return
    }
    activeRefresh = null
  }

  function refresh(forceDoctor = false, options?: RefreshOptions): Promise<BerthViewState> {
    const forceStats = options?.forceStats ?? forceDoctor
    const mustRunAfterInFlight = options?.mustRunAfterInFlight ?? (forceDoctor || forceStats)

    if (!activeRefresh) {
      return runRefreshPass(forceDoctor, forceStats)
    }

    const satisfiesFlags =
      (!forceDoctor || activeRefresh.forceDoctor) &&
      (!forceStats || activeRefresh.forceStats)

    if (!mustRunAfterInFlight && satisfiesFlags) {
      return activeRefresh.promise
    }

    if (queuedRefresh) {
      queuedRefresh.forceDoctor = queuedRefresh.forceDoctor || forceDoctor
      queuedRefresh.forceStats = queuedRefresh.forceStats || forceStats
      return queuedRefresh.promise
    }

    let resolveQueued!: (state: BerthViewState) => void
    let rejectQueued!: (err: unknown) => void
    const promise = new Promise<BerthViewState>((res, rej) => {
      resolveQueued = res
      rejectQueued = rej
    })
    queuedRefresh = {
      forceDoctor,
      forceStats,
      promise,
      resolve: resolveQueued,
      reject: rejectQueued
    }
    return promise
  }

  function restartPollTimer(): void {
    if (pollTimer) {
      clearInterval(pollTimer)
      pollTimer = null
    }
    if (disposed || deps.disablePolling) return
    pollTimer = setInterval(() => {
      if (!disposed) {
        void refresh(false)
      }
    }, settings.pollIntervalMs)
    const maybeTimer = pollTimer as unknown as { unref?: () => void }
    maybeTimer.unref?.()
  }

  // Register hook: delegate shell-AST rewriting to `berth hook orca` with strict fail-open semantics.
  disposables.push(
    orca.hooks.on('agent.tool.before', async (event, next) => {
      if (!settings.enableOrcaHook) {
        return next(event)
      }
      const binaryPath = state.binary.path ?? findBerthBinary(deps)
      if (!binaryPath) {
        return next(event)
      }

      const payload: HookOrcaRequest = {
        agent: event.agent,
        workspaceId: event.workspaceId,
        terminalId: event.terminalId,
        tool: event.tool,
        input: event.input
      }

      try {
        const res = await runCli(binaryPath, ['hook', 'orca'], {
          stdin: JSON.stringify(payload),
          timeoutMs: HOOK_TIMEOUT_MS
        })
        if (res.exitCode !== 0) {
          orca.log(`berth hook orca exited ${res.exitCode}; passing through`)
          return next(event)
        }
        const decision = parseJsonSafe<HookOrcaResponse>(res.stdout)
        if (!decision) {
          return next(event)
        }
        if (typeof decision.deny === 'string' && decision.deny.trim() !== '') {
          return { deny: decision.deny }
        }
        if (decision.rewritten && decision.input !== undefined) {
          return next({ ...event, input: decision.input as typeof event.input })
        }
        return next(event)
      } catch (err) {
        orca.log(`berth hook orca failed open: ${errorMessage(err)}`)
        return next(event)
      }
    })
  )

  // Register panel request handlers (every RPC response passes through sanitizeStrictJson so Orca's
  // strict recursive JsonValue check never rejects optional undefined properties).
  disposables.push(
    orca.panels.handle('berth.view.get', async () => {
      if (state.lastUpdatedAt === null) {
        return sanitizeStrictJson(await refresh(true, { mustRunAfterInFlight: false }))
      }
      if (deps.now() - state.lastUpdatedAt >= settings.pollIntervalMs) {
        return sanitizeStrictJson(await refresh(false, { mustRunAfterInFlight: false }))
      }
      return sanitizeStrictJson(state)
    })
  )

  disposables.push(
    orca.panels.handle('berth.refresh', async (input) => {
      return sanitizeStrictJson(
        await refresh(Boolean(input?.includeDoctor), { forceStats: true, mustRunAfterInFlight: true })
      )
    })
  )

  disposables.push(
    orca.panels.handle('berth.installBinary', async (): Promise<ActionResult> => {
      try {
        const result = await deps.installBinary({
          version: PLUGIN_VERSION,
          platform: deps.platform,
          arch: deps.arch,
          env: deps.env,
          homedir: deps.homedir()
        })
        const nextState = await refresh(true, { mustRunAfterInFlight: true })
        return sanitizeStrictJson({
          ok: true,
          message: `Installed berth v${result.version} to ${result.binaryPath} (SHA-256 verified).`,
          state: nextState
        })
      } catch (err) {
        const nextState = await refresh(false, { mustRunAfterInFlight: true })
        return sanitizeStrictJson({
          ok: false,
          message: errorMessage(err),
          state: nextState
        })
      }
    })
  )

  disposables.push(
    orca.panels.handle('berth.setupHooks', async (input): Promise<ActionResult> => {
      const binaryPath = state.binary.path ?? findBerthBinary(deps)
      if (!binaryPath) {
        return sanitizeStrictJson({
          ok: false,
          message: 'Install the berth binary before setting up agent hooks.',
          state
        })
      }
      const args = ['setup']
      if (input?.agents && input.agents.length > 0) {
        args.push('--agents', input.agents.join(','))
      }
      args.push('--json')
      try {
        const res = await runCli(binaryPath, args, { timeoutMs: ACTION_TIMEOUT_MS })
        const parsed = parseJsonSafe<SetupResponse>(res.stdout)
        const nextState = await refresh(true, { mustRunAfterInFlight: true })
        if (res.exitCode !== 0 || (parsed && !parsed.ok)) {
          return sanitizeStrictJson({
            ok: false,
            message: res.stderr.trim() || `berth setup failed (exit ${res.exitCode}).`,
            setup: parsed,
            state: nextState
          })
        }
        const activeAgents = (parsed?.agents ?? []).filter((a) => !a.skipped)
        const skippedAgents = (parsed?.agents ?? []).filter((a) => a.skipped)
        const notes = activeAgents
          .map((a) => a.note)
          .filter((n) => n && n.trim().length > 0)
        let summary: string
        if (activeAgents.length === 0 && parsed?.summary) {
          summary = parsed.summary
        } else if (notes.length > 0) {
          summary = `Agent hooks configured. ${notes.join(' ')}`
        } else if (skippedAgents.length > 0) {
          summary = `Agent hooks configured (skipped absent: ${skippedAgents.map((a) => a.agent).join(', ')}).`
        } else {
          summary = 'Agent hooks and skills configured.'
        }
        return sanitizeStrictJson({
          ok: true,
          message: summary,
          setup: parsed,
          state: nextState
        })
      } catch (err) {
        return sanitizeStrictJson({
          ok: false,
          message: errorMessage(err),
          state: await refresh(true, { mustRunAfterInFlight: true })
        })
      }
    })
  )

  disposables.push(
    orca.panels.handle('berth.removeHooks', async (input): Promise<ActionResult> => {
      const binaryPath = state.binary.path ?? findBerthBinary(deps)
      if (!binaryPath) {
        return sanitizeStrictJson({
          ok: false,
          message: 'berth binary not found.',
          state
        })
      }
      const args = ['setup', '--remove']
      if (input?.agents && input.agents.length > 0) {
        args.push('--agents', input.agents.join(','))
      }
      args.push('--json')
      try {
        const res = await runCli(binaryPath, args, { timeoutMs: ACTION_TIMEOUT_MS })
        const parsed = parseJsonSafe<SetupResponse>(res.stdout)
        const nextState = await refresh(true, { mustRunAfterInFlight: true })
        if (res.exitCode !== 0 || (parsed && !parsed.ok)) {
          return sanitizeStrictJson({
            ok: false,
            message: res.stderr.trim() || `berth setup --remove failed (exit ${res.exitCode}).`,
            setup: parsed,
            state: nextState
          })
        }
        return sanitizeStrictJson({
          ok: true,
          message: 'Removed Berth hooks and skills cleanly.',
          setup: parsed,
          state: nextState
        })
      } catch (err) {
        return sanitizeStrictJson({
          ok: false,
          message: errorMessage(err),
          state: await refresh(true, { mustRunAfterInFlight: true })
        })
      }
    })
  )

  disposables.push(
    orca.panels.handle('berth.releaseLease', async (input): Promise<ActionResult> => {
      const label = input?.label?.trim()
      if (!label) {
        return sanitizeStrictJson({ ok: false, message: 'Lease label is required.', state })
      }
      const binaryPath = state.binary.path ?? findBerthBinary(deps)
      if (!binaryPath) {
        return sanitizeStrictJson({ ok: false, message: 'berth binary not found.', state })
      }
      const isShadow = Boolean(input?.shadow)
      const releaseArgs = isShadow
        ? ['observe', '--shadow-release', '--label', label]
        : ['release', '--label', label]
      try {
        const res = await runCli(binaryPath, releaseArgs, { timeoutMs: ACTION_TIMEOUT_MS })
        const nextState = await refresh(false, { mustRunAfterInFlight: true })
        if (res.exitCode !== 0) {
          return sanitizeStrictJson({
            ok: false,
            message: res.stderr.trim() || `Failed to release lease "${label}".`,
            state: nextState
          })
        }
        return sanitizeStrictJson({
          ok: true,
          message: `Released lease "${label}".`,
          state: nextState
        })
      } catch (err) {
        return sanitizeStrictJson({
          ok: false,
          message: errorMessage(err),
          state: await refresh(false, { mustRunAfterInFlight: true })
        })
      }
    })
  )

  async function runQueueAction(action: 'bump' | 'force', rawId: unknown): Promise<ActionResult> {
    const id = typeof rawId === 'number' && Number.isInteger(rawId) && rawId > 0 ? rawId : null
    if (id === null) {
      return sanitizeStrictJson({ ok: false, message: 'Valid queued job id is required.', state })
    }
    const binaryPath = state.binary.path ?? findBerthBinary(deps)
    if (!binaryPath) {
      return sanitizeStrictJson({ ok: false, message: 'berth binary not found.', state })
    }
    try {
      const res = await runCli(binaryPath, ['queue', action, '--id', String(id), '--json'], {
        timeoutMs: ACTION_TIMEOUT_MS
      })
      const nextState = await refresh(false, { mustRunAfterInFlight: true })
      const parsed = parseJsonSafe<{
        message?: string
        alreadyRunning?: boolean
        alreadyFinished?: boolean
        terminalState?: string
        outcome?: string
        label?: string
      }>(res.stdout)
      if (res.exitCode !== 0) {
        const rawMsg =
          parsed?.message?.trim() || res.stderr.trim() || `Failed to ${action} queued job #${id}.`
        const isAlreadyFinishedOk =
          parsed?.alreadyFinished === true
            ? parsed.terminalState === 'completed' && parsed.outcome === 'ok'
            : /already finished \(ok,/i.test(rawMsg)
        return sanitizeStrictJson({
          ok: false,
          tone: isAlreadyFinishedOk ? 'neutral' : 'danger',
          message: sanitizeLabel(rawMsg, 400),
          state: nextState
        })
      }
      const fallback = parsed?.alreadyRunning
        ? parsed.label
          ? `Job [id:${id}] is already running: "${parsed.label.slice(0, 200)}${parsed.label.length > 200 ? '…' : ''}"`
          : `Job [id:${id}] is already running.`
        : action === 'bump'
          ? `Bumped queued job [id:${id}].`
          : `Force-started queued job [id:${id}].`
      const rawMsg = parsed?.message?.trim() ?? ''
      const message =
        parsed?.alreadyRunning && rawMsg.length > 400
          ? fallback
          : rawMsg || fallback
      return sanitizeStrictJson({
        ok: true,
        message,
        state: nextState
      })
    } catch (err) {
      return sanitizeStrictJson({
        ok: false,
        message: errorMessage(err),
        state: await refresh(false, { mustRunAfterInFlight: true })
      })
    }
  }

  disposables.push(
    orca.panels.handle('berth.bumpWaiter', async (input): Promise<ActionResult> => {
      return runQueueAction('bump', input?.id)
    })
  )

  disposables.push(
    orca.panels.handle('berth.forceWaiter', async (input): Promise<ActionResult> => {
      return runQueueAction('force', input?.id)
    })
  )

  disposables.push(
    orca.panels.handle('berth.resetStats', async (): Promise<ActionResult> => {
      const binaryPath = state.binary.path ?? findBerthBinary(deps)
      if (!binaryPath) {
        return sanitizeStrictJson({ ok: false, message: 'berth binary not found.', state })
      }
      try {
        const res = await runCli(binaryPath, ['stats', '--reset', '--json'], { timeoutMs: ACTION_TIMEOUT_MS })
        const nextState = await refresh(false, { forceStats: true, mustRunAfterInFlight: true })
        if (res.exitCode !== 0) {
          return sanitizeStrictJson({
            ok: false,
            message: res.stderr.trim() || 'Failed to reset learned samples.',
            state: nextState
          })
        }
        return sanitizeStrictJson({
          ok: true,
          message: 'Learned memory samples reset.',
          state: nextState
        })
      } catch (err) {
        return sanitizeStrictJson({
          ok: false,
          message: errorMessage(err),
          state: await refresh(false, { mustRunAfterInFlight: true })
        })
      }
    })
  )

  disposables.push(
    orca.panels.handle('berth.selectTab', (input): { ok: boolean; tab: PanelTabId } => {
      const validTabs: readonly PanelTabId[] = ['live', 'weights', 'telemetry', 'setup']
      const requested = input?.tab
      const tab: PanelTabId = validTabs.includes(requested as PanelTabId) ? (requested as PanelTabId) : 'live'
      if (!disposed) {
        orca.panels.post('berth.tab', { tab })
      }
      return { ok: validTabs.includes(requested as PanelTabId), tab }
    })
  )

  async function resolvePluginKey(orcaCli: string): Promise<string | null> {
    if (cachedPluginKey) {
      return cachedPluginKey
    }
    try {
      const res = await runCli(orcaCli, ['plugin', 'list', '--json'], { timeoutMs: CLI_TIMEOUT_MS })
      if (res.exitCode !== 0) {
        return null
      }
      const key = matchBerthPluginKey(res.stdout)
      if (key) {
        cachedPluginKey = key
      }
      return key
    } catch (err) {
      orca.log(`orca plugin list failed: ${errorMessage(err)}`)
      return null
    }
  }

  async function openDetailsPanel(): Promise<boolean> {
    const orcaCli = findOrcaCli(deps)
    if (!orcaCli) {
      orca.log('details command: orca CLI not found')
      return false
    }
    let pluginKey = await resolvePluginKey(orcaCli)
    if (!pluginKey) {
      orca.log('details command: unable to resolve Berth pluginKey from orca plugin list')
      return false
    }
    try {
      const res = await runCli(orcaCli, ['plugin', 'open', pluginKey, '--panel', 'details'], {
        timeoutMs: CLI_TIMEOUT_MS
      })
      if (res.exitCode === 0) {
        return true
      }
      // Retry once with a fresh plugin list lookup in case pluginKey changed (e.g. local -> published).
      const prevKey = pluginKey
      cachedPluginKey = null
      pluginKey = await resolvePluginKey(orcaCli)
      if (pluginKey && pluginKey !== prevKey) {
        const retry = await runCli(orcaCli, ['plugin', 'open', pluginKey, '--panel', 'details'], {
          timeoutMs: CLI_TIMEOUT_MS
        })
        if (retry.exitCode === 0) {
          return true
        }
      }
      orca.log(`orca plugin open ${prevKey} failed (exit ${res.exitCode}): ${res.stderr.trim()}`)
      return false
    } catch (err) {
      orca.log(`orca plugin open failed: ${errorMessage(err)}`)
      return false
    }
  }

  // Status bar click & command palette: directly open and focus the Berth sidebar panel tab.
  disposables.push(
    orca.commands.register('details', async () => {
      return openDetailsPanel()
    })
  )

  // Command palette refresh command.
  disposables.push(
    orca.commands.register('refresh', async () => {
      const next = await refresh(true, { forceStats: true, mustRunAfterInFlight: true })
      return next.statusBar.text
    })
  )

  // Listen to settings changes.
  disposables.push(
    orca.settings.onDidChange(() => {
      void syncSettings().then(() => {
        if (!disposed) {
          postPanelState(state)
        }
      })
    })
  )

  // Initial settings load + initial refresh + polling.
  void syncSettings().then(() => {
    if (disposed) return
    restartPollTimer()
    void refresh(true, { mustRunAfterInFlight: false })
  })

  return {
    refresh,
    getState: () => state,
    dispose: () => {
      disposed = true
      if (pollTimer) {
        clearInterval(pollTimer)
        pollTimer = null
      }
      for (const d of disposables) {
        try {
          d.dispose()
        } catch {
          // ignore cleanup errors
        }
      }
      disposables.length = 0
    }
  }
}

export default function activate(orca: OrcaWorkerApi): void {
  activeController?.dispose()
  activeController = createBerthWorker(orca)
}

export function deactivate(): void {
  activeController?.dispose()
  activeController = null
}
