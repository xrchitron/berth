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
  type DoctorResponse,
  type HookOrcaRequest,
  type HookOrcaResponse,
  type SetupResponse,
  type StatsResponse,
  type StatusResponse,
  type VersionInfo
} from './status'

const DEFAULT_POLL_INTERVAL_MS = 5000
const MIN_POLL_INTERVAL_MS = 1000
const MAX_POLL_INTERVAL_MS = 60000
const DOCTOR_REFRESH_INTERVAL_MS = 60000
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

export interface BerthWorkerController {
  refresh: (includeDoctor?: boolean) => Promise<BerthViewState>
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
  let inFlightRefresh: Promise<BerthViewState> | null = null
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
      state = { ...state, settings: { ...settings } }
      if (pollChanged && !deps.disablePolling) {
        restartPollTimer()
      }
    } catch (err) {
      orca.log(`settings read failed: ${errorMessage(err)}`)
    }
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

  async function performRefresh(forceDoctor = false): Promise<BerthViewState> {
    const binaryPath = findBerthBinary(deps)
    const binary = await inspectBinary(binaryPath)

    if (!binaryPath || binary.status === 'missing' || binary.status === 'unsupported') {
      const statusBar = deriveStatusBar(binary, null, null)
      const next: BerthViewState = {
        binary,
        status: null,
        stats: null,
        doctor: null,
        settings: { ...settings },
        statusBar,
        lastUpdatedAt: deps.now(),
        error: null
      }
      state = next
      await updateStatusBar(next)
      orca.panels.post('berth.state', next)
      return next
    }

    const now = deps.now()
    const shouldRunDoctor = forceDoctor || !state.doctor || now - lastDoctorAt >= DOCTOR_REFRESH_INTERVAL_MS

    let nextStatus: StatusResponse | null = null
    let nextStats: StatsResponse | null = state.stats
    let nextDoctor: DoctorResponse | null = state.doctor
    let refreshError: string | null = null

    const [statusResult, statsResult, doctorResult] = await Promise.all([
      runCli(binaryPath, ['status', '--json'], { timeoutMs: CLI_TIMEOUT_MS }).catch((err: unknown) => ({
        error: errorMessage(err)
      })),
      runCli(binaryPath, ['stats', '--json'], { timeoutMs: CLI_TIMEOUT_MS }).catch((err: unknown) => ({
        error: errorMessage(err)
      })),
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
        nextStatus = {
          ...parsed,
          cpuPct: cpu.cpuPct,
          cpus: cpu.cpus ?? undefined,
          maxCpuPct: cpu.maxCpuPct ?? undefined,
          running: Array.isArray(parsed.running) ? parsed.running : [],
          leases: Array.isArray(parsed.leases) ? parsed.leases : [],
          waiting: Array.isArray(parsed.waiting) ? parsed.waiting : []
        }
      } else {
        refreshError = 'berth status returned invalid JSON'
      }
    }

    if (!('error' in statsResult) && statsResult.exitCode === 0) {
      const parsed = parseJsonSafe<StatsResponse>(statsResult.stdout)
      if (parsed) {
        nextStats = {
          ...parsed,
          learned: Array.isArray(parsed.learned) ? parsed.learned : [],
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
    }

    nextDoctor = doctorResult

    const statusBar = deriveStatusBar(binary, nextStatus, refreshError)
    const next: BerthViewState = {
      binary,
      status: nextStatus,
      stats: nextStats,
      doctor: nextDoctor,
      settings: { ...settings },
      statusBar,
      lastUpdatedAt: deps.now(),
      error: refreshError
    }
    state = next
    await updateStatusBar(next)
    orca.panels.post('berth.state', next)
    return next
  }

  function refresh(forceDoctor = false): Promise<BerthViewState> {
    if (inFlightRefresh && !forceDoctor) {
      return inFlightRefresh
    }
    const promise = performRefresh(forceDoctor).finally(() => {
      if (inFlightRefresh === promise) {
        inFlightRefresh = null
      }
    })
    inFlightRefresh = promise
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

  // Register panel request handlers.
  disposables.push(
    orca.panels.handle('berth.view.get', async () => {
      if (state.lastUpdatedAt === null) {
        return refresh(true)
      }
      return state
    })
  )

  disposables.push(
    orca.panels.handle('berth.refresh', async (input) => {
      return refresh(Boolean(input?.includeDoctor))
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
        const nextState = await refresh(true)
        return {
          ok: true,
          message: `Installed berth v${result.version} to ${result.binaryPath} (SHA-256 verified).`,
          state: nextState
        }
      } catch (err) {
        const nextState = await refresh(false)
        return {
          ok: false,
          message: errorMessage(err),
          state: nextState
        }
      }
    })
  )

  disposables.push(
    orca.panels.handle('berth.setupHooks', async (input): Promise<ActionResult> => {
      const binaryPath = state.binary.path ?? findBerthBinary(deps)
      if (!binaryPath) {
        return {
          ok: false,
          message: 'Install the berth binary before setting up agent hooks.',
          state
        }
      }
      const args = ['setup']
      if (input?.agents && input.agents.length > 0) {
        args.push('--agents', input.agents.join(','))
      }
      args.push('--json')
      try {
        const res = await runCli(binaryPath, args, { timeoutMs: ACTION_TIMEOUT_MS })
        const parsed = parseJsonSafe<SetupResponse>(res.stdout)
        const nextState = await refresh(true)
        if (res.exitCode !== 0 || (parsed && !parsed.ok)) {
          return {
            ok: false,
            message: res.stderr.trim() || `berth setup failed (exit ${res.exitCode}).`,
            setup: parsed,
            state: nextState
          }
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
        return {
          ok: true,
          message: summary,
          setup: parsed,
          state: nextState
        }
      } catch (err) {
        return {
          ok: false,
          message: errorMessage(err),
          state: await refresh(true)
        }
      }
    })
  )

  disposables.push(
    orca.panels.handle('berth.removeHooks', async (input): Promise<ActionResult> => {
      const binaryPath = state.binary.path ?? findBerthBinary(deps)
      if (!binaryPath) {
        return {
          ok: false,
          message: 'berth binary not found.',
          state
        }
      }
      const args = ['setup', '--remove']
      if (input?.agents && input.agents.length > 0) {
        args.push('--agents', input.agents.join(','))
      }
      args.push('--json')
      try {
        const res = await runCli(binaryPath, args, { timeoutMs: ACTION_TIMEOUT_MS })
        const parsed = parseJsonSafe<SetupResponse>(res.stdout)
        const nextState = await refresh(true)
        if (res.exitCode !== 0 || (parsed && !parsed.ok)) {
          return {
            ok: false,
            message: res.stderr.trim() || `berth setup --remove failed (exit ${res.exitCode}).`,
            setup: parsed,
            state: nextState
          }
        }
        return {
          ok: true,
          message: 'Removed Berth hooks and skills cleanly.',
          setup: parsed,
          state: nextState
        }
      } catch (err) {
        return {
          ok: false,
          message: errorMessage(err),
          state: await refresh(true)
        }
      }
    })
  )

  disposables.push(
    orca.panels.handle('berth.releaseLease', async (input): Promise<ActionResult> => {
      const label = input?.label?.trim()
      if (!label) {
        return { ok: false, message: 'Lease label is required.', state }
      }
      const binaryPath = state.binary.path ?? findBerthBinary(deps)
      if (!binaryPath) {
        return { ok: false, message: 'berth binary not found.', state }
      }
      const isShadow = Boolean(input?.shadow)
      const releaseArgs = isShadow
        ? ['observe', '--shadow-release', '--label', label]
        : ['release', '--label', label]
      try {
        const res = await runCli(binaryPath, releaseArgs, { timeoutMs: ACTION_TIMEOUT_MS })
        const nextState = await refresh(false)
        if (res.exitCode !== 0) {
          return {
            ok: false,
            message: res.stderr.trim() || `Failed to release lease "${label}".`,
            state: nextState
          }
        }
        return {
          ok: true,
          message: `Released lease "${label}".`,
          state: nextState
        }
      } catch (err) {
        return {
          ok: false,
          message: errorMessage(err),
          state: await refresh(false)
        }
      }
    })
  )

  async function runQueueAction(action: 'bump' | 'force', rawId: unknown): Promise<ActionResult> {
    const id = typeof rawId === 'number' && Number.isInteger(rawId) && rawId > 0 ? rawId : null
    if (id === null) {
      return { ok: false, message: 'Valid queued job id is required.', state }
    }
    const binaryPath = state.binary.path ?? findBerthBinary(deps)
    if (!binaryPath) {
      return { ok: false, message: 'berth binary not found.', state }
    }
    try {
      const res = await runCli(binaryPath, ['queue', action, '--id', String(id), '--json'], {
        timeoutMs: ACTION_TIMEOUT_MS
      })
      const nextState = await refresh(false)
      if (res.exitCode !== 0) {
        return {
          ok: false,
          message: res.stderr.trim() || `Failed to ${action} queued job #${id}.`,
          state: nextState
        }
      }
      const parsed = parseJsonSafe<{ message?: string; alreadyRunning?: boolean; label?: string }>(res.stdout)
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
      return {
        ok: true,
        message,
        state: nextState
      }
    } catch (err) {
      return {
        ok: false,
        message: errorMessage(err),
        state: await refresh(false)
      }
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
        return { ok: false, message: 'berth binary not found.', state }
      }
      try {
        const res = await runCli(binaryPath, ['stats', '--reset', '--json'], { timeoutMs: ACTION_TIMEOUT_MS })
        const nextState = await refresh(false)
        if (res.exitCode !== 0) {
          return {
            ok: false,
            message: res.stderr.trim() || 'Failed to reset learned samples.',
            state: nextState
          }
        }
        return {
          ok: true,
          message: 'Learned memory samples reset.',
          state: nextState
        }
      } catch (err) {
        return {
          ok: false,
          message: errorMessage(err),
          state: await refresh(false)
        }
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
      const next = await refresh(true)
      return next.statusBar.text
    })
  )

  // Listen to settings changes.
  disposables.push(
    orca.settings.onDidChange(() => {
      void syncSettings().then(() => {
        if (!disposed) {
          orca.panels.post('berth.state', state)
        }
      })
    })
  )

  // Initial settings load + initial refresh + polling.
  void syncSettings().then(() => {
    if (disposed) return
    restartPollTimer()
    void refresh(true)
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
