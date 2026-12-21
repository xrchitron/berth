import {
  ACTION_TIMEOUT_MS,
  CLI_TIMEOUT_MS,
  buildExecEnv,
  createDefaultCliDeps,
  fetchDoctor,
  findBerthBinary,
  inspectBinary,
  parseJsonSafe,
  parseSetupJson,
  parseStatsJson,
  parseStatusJson,
  type CliRuntimeDeps
} from './cli'
import {
  EXTENSION_VERSION,
  installBerthBinary,
  resolveBerthHome,
  resolvePlatformTarget,
  type InstallOptions,
  type InstallResult
} from './install'
import {
  deriveStatusBar,
  formatGB,
  type ActionResult,
  type BerthConfig,
  type BerthViewState,
  type HostToWebviewMessage,
  type LearnedSort,
  type NoticeBanner,
  type PanelTabId,
  type StatsResponse,
  type StatusBarSnapshot,
  type WebviewToHostMessage
} from './types'
import { renderPanelBody } from './webviewHtml'

export const DEFAULT_POLL_INTERVAL_MS = 5000
export const MIN_POLL_INTERVAL_MS = 1000
export const MAX_POLL_INTERVAL_MS = 60000
export const DOCTOR_REFRESH_INTERVAL_MS = 60000
export const STATS_LEARNED_LIMIT = 200

const UNSUPPORTED_LIMIT_PATTERN =
  /(?:flag provided but not defined|unknown (?:flag|option)|unexpected argument|unrecognized option)[^\n]*limit/i
const INVALID_LIMIT_VALUE_PATTERN = /invalid --limit|--limit requires/i

function isExplicitStatsLimitError(res: { stdout: string; stderr: string }): boolean {
  return UNSUPPORTED_LIMIT_PATTERN.test(`${res.stderr}\n${res.stdout}`)
}

function isUnsupportedStatsLimitError(res: { exitCode: number; stdout: string; stderr: string }): boolean {
  if (res.exitCode === 0) return false
  if (isExplicitStatsLimitError(res)) return true
  return res.exitCode === 2 && !INVALID_LIMIT_VALUE_PATTERN.test(`${res.stderr}\n${res.stdout}`)
}

export interface QuickPickItemLike {
  label: string
  description?: string
  detail?: string
  shadow?: boolean
  waiterId?: number
}

export interface VsCodeHostAdapter {
  getConfig(): BerthConfig
  updateStatusBar(snapshot: StatusBarSnapshot): void
  postWebviewMessage(message: HostToWebviewMessage): void
  focusSidebar(): Promise<void>
  openTuiTerminal(binaryPath: string, berthHome: string, env?: Record<string, string | undefined>): void
  showInfo(message: string): void
  showWarning(message: string): void
  showError(message: string): void
  confirmModal(message: string, confirmLabel: string): Promise<boolean>
  pickLease(items: readonly QuickPickItemLike[]): Promise<QuickPickItemLike | undefined>
  pickWaiter?(items: readonly QuickPickItemLike[], title: string, placeHolder: string): Promise<QuickPickItemLike | undefined>
}

export interface ControllerDeps extends CliRuntimeDeps {
  now: () => number
  installBinary: (options?: InstallOptions) => Promise<InstallResult>
  disablePolling?: boolean
}

function clampPollInterval(raw: number): number {
  if (!Number.isFinite(raw)) return DEFAULT_POLL_INTERVAL_MS
  return Math.max(MIN_POLL_INTERVAL_MS, Math.min(MAX_POLL_INTERVAL_MS, Math.round(raw)))
}

function errorMessage(err: unknown): string {
  if (err instanceof Error) return err.message
  return String(err)
}

function isValidTab(tab: unknown): tab is PanelTabId {
  return tab === 'queue' || tab === 'weights' || tab === 'telemetry' || tab === 'setup'
}

function isValidSortColumn(col: unknown): col is LearnedSort['column'] {
  return col === 'command' || col === 'estimate' || col === 'samples' || col === 'lastPeak' || col === 'source'
}

export class BerthController {
  private readonly deps: ControllerDeps
  private config: BerthConfig
  private state: BerthViewState
  private activeTab: PanelTabId = 'queue'
  private learnedSort: LearnedSort = { column: 'samples', direction: 'desc' }
  private busyAction: string | null = null
  private notice: NoticeBanner | null = null
  private pollTimer: ReturnType<typeof setInterval> | null = null
  private inFlightRefresh: Promise<BerthViewState> | null = null
  private lastDoctorAt = 0
  private statsLimitUnsupportedFor: {
    binaryPath: string
    binaryVersion: string | null
    doctorVersion: string | null
  } | null = null
  private windowFocused = true
  private disposed = false

  constructor(
    private readonly host: VsCodeHostAdapter,
    overrides: Partial<ControllerDeps> = {}
  ) {
    this.deps = {
      ...createDefaultCliDeps(),
      now: () => Date.now(),
      installBinary: installBerthBinary,
      ...overrides
    }
    this.config = this.readNormalizedConfig()
    const berthHome = resolveBerthHome(
      this.deps.env,
      this.deps.platform,
      this.deps.homedir(),
      this.config.berthHome
    )
    const supported = resolvePlatformTarget(this.deps.platform, this.deps.arch)
    const initialBinary = {
      status: supported ? ('missing' as const) : ('unsupported' as const),
      path: null,
      version: null,
      expectedVersion: EXTENSION_VERSION,
      platform: this.deps.platform,
      arch: this.deps.arch,
      berthHome
    }
    this.state = {
      binary: initialBinary,
      status: null,
      stats: null,
      doctor: null,
      statusBar: deriveStatusBar(initialBinary, null, null),
      lastUpdatedAt: null,
      error: null
    }
  }

  private readNormalizedConfig(): BerthConfig {
    const raw = this.host.getConfig()
    return {
      binaryPath: raw.binaryPath.trim(),
      berthHome: raw.berthHome.trim(),
      pollIntervalMs: clampPollInterval(raw.pollIntervalMs)
    }
  }

  public start(): void {
    this.host.updateStatusBar(this.state.statusBar)
    this.restartPollTimer()
    void this.refresh(true)
  }

  public getState(): BerthViewState {
    return this.state
  }

  public getCurrentBodyHtml(): string {
    return renderPanelBody(this.state, this.activeTab, this.learnedSort, this.busyAction, this.notice)
  }

  public pushRender(): void {
    this.host.postWebviewMessage({
      type: 'render',
      bodyHtml: this.getCurrentBodyHtml(),
      activeTab: this.activeTab
    })
  }

  public onConfigChanged(): void {
    const prevInterval = this.config.pollIntervalMs
    this.config = this.readNormalizedConfig()
    if (this.config.pollIntervalMs !== prevInterval) {
      this.restartPollTimer()
    }
    void this.refresh(true)
  }

  public onWindowFocusChanged(focused: boolean): void {
    this.windowFocused = focused
    if (focused && !this.disposed) {
      void this.refresh(false)
    }
  }

  private restartPollTimer(): void {
    if (this.pollTimer) {
      clearInterval(this.pollTimer)
      this.pollTimer = null
    }
    if (this.disposed || this.deps.disablePolling) return
    this.pollTimer = setInterval(() => {
      if (!this.disposed && this.windowFocused) {
        void this.refresh(false)
      }
    }, this.config.pollIntervalMs)
    const maybeTimer = this.pollTimer as unknown as { unref?: () => void }
    maybeTimer.unref?.()
  }

  public refresh(forceDoctor = false): Promise<BerthViewState> {
    if (this.inFlightRefresh && !forceDoctor) {
      return this.inFlightRefresh
    }
    const promise = this.performRefresh(forceDoctor).finally(() => {
      if (this.inFlightRefresh === promise) {
        this.inFlightRefresh = null
      }
    })
    this.inFlightRefresh = promise
    return promise
  }

  private isStatsLimitUnsupported(
    binaryPath: string,
    binaryVersion: string | null,
    doctorVersion: string | null
  ): boolean {
    if (!this.statsLimitUnsupportedFor) return false
    if (this.statsLimitUnsupportedFor.binaryPath !== binaryPath) return false
    if (this.statsLimitUnsupportedFor.binaryVersion !== binaryVersion) return false
    if (
      this.statsLimitUnsupportedFor.doctorVersion !== null &&
      doctorVersion !== null &&
      this.statsLimitUnsupportedFor.doctorVersion !== doctorVersion
    ) {
      return false
    }
    return true
  }

  private async fetchStats(
    binaryPath: string,
    binaryVersion: string | null,
    doctorVersion: string | null,
    env: Record<string, string | undefined>
  ): Promise<StatsResponse | null> {
    try {
      const skipLimit = this.isStatsLimitUnsupported(binaryPath, binaryVersion, doctorVersion)
      if (!skipLimit && this.statsLimitUnsupportedFor) {
        this.statsLimitUnsupportedFor = null
      }

      if (skipLimit) {
        const res = await this.deps.exec(binaryPath, ['stats', '--json'], { timeoutMs: CLI_TIMEOUT_MS, env })
        if (res.exitCode !== 0) return null
        const parsed = parseStatsJson(res.stdout)
        return parsed && parsed.learned.length > STATS_LEARNED_LIMIT
          ? { ...parsed, learned: parsed.learned.slice(0, STATS_LEARNED_LIMIT) }
          : parsed
      }

      const res = await this.deps.exec(binaryPath, ['stats', '--json', '--limit', String(STATS_LEARNED_LIMIT)], {
        timeoutMs: CLI_TIMEOUT_MS,
        env
      })
      if (res.exitCode === 0) {
        return parseStatsJson(res.stdout)
      }
      if (isUnsupportedStatsLimitError(res)) {
        const fallback = await this.deps.exec(binaryPath, ['stats', '--json'], {
          timeoutMs: CLI_TIMEOUT_MS,
          env
        })
        if (isExplicitStatsLimitError(res) || fallback.exitCode === 0) {
          this.statsLimitUnsupportedFor = {
            binaryPath,
            binaryVersion,
            doctorVersion
          }
        }
        if (fallback.exitCode !== 0) return null
        const parsed = parseStatsJson(fallback.stdout)
        return parsed && parsed.learned.length > STATS_LEARNED_LIMIT
          ? { ...parsed, learned: parsed.learned.slice(0, STATS_LEARNED_LIMIT) }
          : parsed
      }
      return null
    } catch {
      return null
    }
  }

  private async performRefresh(forceDoctor: boolean): Promise<BerthViewState> {
    const { berthHome, env } = buildExecEnv(this.deps, this.config.berthHome)
    const binaryPath = findBerthBinary(this.deps, this.config.binaryPath, this.config.berthHome)
    const binary = await inspectBinary(this.deps, binaryPath, berthHome, env)
    if (this.disposed) {
      return this.state
    }

    if (!binaryPath || binary.status === 'missing' || binary.status === 'unsupported') {
      this.statsLimitUnsupportedFor = null
      const statusBar = deriveStatusBar(binary, null, null)
      this.state = {
        binary,
        status: null,
        stats: null,
        doctor: null,
        statusBar,
        lastUpdatedAt: this.deps.now(),
        error: null
      }
      this.host.updateStatusBar(statusBar)
      this.pushRender()
      return this.state
    }

    const now = this.deps.now()
    const shouldRunDoctor =
      forceDoctor || !this.state.doctor || now - this.lastDoctorAt >= DOCTOR_REFRESH_INTERVAL_MS
    const knownDoctorVersion = this.state.doctor?.version ?? this.state.status?.daemonVersion ?? null

    const [statusResult, fetchedStats, doctorResult] = await Promise.all([
      this.deps
        .exec(binaryPath, ['status', '--json'], { timeoutMs: CLI_TIMEOUT_MS, env })
        .catch((err: unknown) => ({ error: errorMessage(err) })),
      this.fetchStats(binaryPath, binary.version, knownDoctorVersion, env),
      shouldRunDoctor ? fetchDoctor(this.deps, binaryPath, env) : Promise.resolve(this.state.doctor)
    ])
    if (this.disposed) {
      return this.state
    }

    let nextStatus = null
    let nextStats = this.state.stats
    let refreshError: string | null = null

    if ('error' in statusResult) {
      refreshError = statusResult.error
    } else if (statusResult.exitCode !== 0) {
      refreshError = statusResult.stderr.trim() || `berth status exited with code ${statusResult.exitCode}`
    } else {
      const parsed = parseStatusJson(statusResult.stdout)
      if (parsed) {
        nextStatus = parsed
      } else {
        refreshError = 'berth status returned invalid JSON'
      }
    }

    const resolvedDoctorVersion = doctorResult?.version ?? nextStatus?.daemonVersion ?? null
    if (this.statsLimitUnsupportedFor && this.statsLimitUnsupportedFor.binaryPath === binaryPath) {
      if (this.statsLimitUnsupportedFor.doctorVersion === null) {
        this.statsLimitUnsupportedFor.doctorVersion = resolvedDoctorVersion
      } else if (
        resolvedDoctorVersion !== null &&
        this.statsLimitUnsupportedFor.doctorVersion !== resolvedDoctorVersion
      ) {
        this.statsLimitUnsupportedFor = null
      }
    }

    if (fetchedStats) {
      nextStats = fetchedStats
    }

    if (shouldRunDoctor && doctorResult) {
      this.lastDoctorAt = this.deps.now()
    }

    const statusBar = deriveStatusBar(binary, nextStatus, refreshError)
    this.state = {
      binary,
      status: nextStatus,
      stats: nextStats,
      doctor: doctorResult,
      statusBar,
      lastUpdatedAt: this.deps.now(),
      error: refreshError
    }
    this.host.updateStatusBar(statusBar)
    this.pushRender()
    return this.state
  }

  public async handleWebviewMessage(message: WebviewToHostMessage): Promise<void> {
    switch (message.type) {
      case 'ready':
        this.pushRender()
        if (this.state.lastUpdatedAt === null) {
          await this.refresh(true)
        }
        return
      case 'selectTab':
        if (!isValidTab(message.tab)) return
        this.activeTab = message.tab
        this.pushRender()
        return
      case 'sortLearned':
        if (!isValidSortColumn(message.column)) return
        if (this.learnedSort.column === message.column) {
          this.learnedSort = {
            column: message.column,
            direction: this.learnedSort.direction === 'asc' ? 'desc' : 'asc'
          }
        } else {
          this.learnedSort = { column: message.column, direction: 'desc' }
        }
        this.pushRender()
        return
      case 'dismissNotice':
        this.notice = null
        this.pushRender()
        return
      case 'refresh':
        await this.refresh(true)
        return
      case 'installBinary':
        await this.installBinary()
        return
      case 'setupHooks':
        await this.setupHooks()
        return
      case 'removeHooks':
        await this.removeHooks()
        return
      case 'releaseLease':
        await this.releaseLease(message.label, Boolean(message.shadow))
        return
      case 'bumpWaiter':
        await this.bumpWaiter(message.id)
        return
      case 'forceWaiter':
        await this.forceWaiterWithConfirm(message.id)
        return
      case 'resetStats':
        await this.resetStatsWithConfirm()
        return
      case 'openTui':
        await this.openTui()
        return
    }
  }

  public async openDashboard(): Promise<void> {
    await this.host.focusSidebar()
    await this.refresh(true)
  }

  public async openTui(): Promise<void> {
    const { berthHome, env } = buildExecEnv(this.deps, this.config.berthHome)
    const binaryPath =
      this.state.binary.path ?? findBerthBinary(this.deps, this.config.binaryPath, this.config.berthHome)
    if (!binaryPath) {
      this.host.showWarning('Berth binary is not installed yet. Run "Berth: Install / Update Berth Binary" first.')
      return
    }
    this.host.openTuiTerminal(binaryPath, berthHome, env)
  }

  public async installBinary(): Promise<ActionResult> {
    return this.runBusyAction('install', async () => {
      try {
        const result = await this.deps.installBinary({
          version: EXTENSION_VERSION,
          platform: this.deps.platform,
          arch: this.deps.arch,
          env: this.deps.env,
          homedir: this.deps.homedir(),
          berthHomeOverride: this.config.berthHome || undefined
        })
        const nextState = await this.refresh(true)
        return {
          ok: true,
          message: `Installed berth v${result.version} to ${result.binaryPath} (SHA-256 verified).`,
          state: nextState
        }
      } catch (err) {
        return {
          ok: false,
          message: errorMessage(err),
          state: await this.refresh(false)
        }
      }
    })
  }

  public async setupHooks(): Promise<ActionResult> {
    return this.runBusyAction('setup', async () => {
      const { env } = buildExecEnv(this.deps, this.config.berthHome)
      const binaryPath =
        this.state.binary.path ?? findBerthBinary(this.deps, this.config.binaryPath, this.config.berthHome)
      if (!binaryPath) {
        return {
          ok: false,
          message: 'Install the berth binary before setting up agent hooks.',
          state: this.state
        }
      }
      try {
        const res = await this.deps.exec(binaryPath, ['setup', '--json'], {
          timeoutMs: ACTION_TIMEOUT_MS,
          env
        })
        const parsed = parseSetupJson(res.stdout)
        const nextState = await this.refresh(true)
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
        let message: string
        if (activeAgents.length === 0 && parsed?.summary) {
          message = parsed.summary
        } else if (notes.length > 0) {
          message = `Agent hooks configured. ${notes.join(' ')}`
        } else if (skippedAgents.length > 0) {
          message = `Agent hooks configured (skipped absent: ${skippedAgents.map((a) => a.agent).join(', ')}).`
        } else {
          message = 'Agent hooks and skills configured.'
        }
        return {
          ok: true,
          message,
          setup: parsed,
          state: nextState
        }
      } catch (err) {
        return {
          ok: false,
          message: errorMessage(err),
          state: await this.refresh(true)
        }
      }
    })
  }

  public async removeHooks(): Promise<ActionResult> {
    return this.runBusyAction('remove', async () => {
      const { env } = buildExecEnv(this.deps, this.config.berthHome)
      const binaryPath =
        this.state.binary.path ?? findBerthBinary(this.deps, this.config.binaryPath, this.config.berthHome)
      if (!binaryPath) {
        return { ok: false, message: 'berth binary not found.', state: this.state }
      }
      try {
        const res = await this.deps.exec(binaryPath, ['setup', '--remove', '--json'], {
          timeoutMs: ACTION_TIMEOUT_MS,
          env
        })
        const parsed = parseSetupJson(res.stdout)
        const nextState = await this.refresh(true)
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
          state: await this.refresh(true)
        }
      }
    })
  }

  public async releaseLeaseInteractive(): Promise<ActionResult | null> {
    const current = this.state.status ? this.state : await this.refresh(false)
    const leases = current.status?.leases ?? []
    if (leases.length === 0) {
      this.host.showInfo('No active Berth stack leases to release.')
      return null
    }
    const items: QuickPickItemLike[] = leases.map((l) => ({
      label: l.label,
      description: `non-blocking${l.shadow ? ' (shadow)' : ''}`,
      detail: l.sessionId ? `session ${l.sessionId}` : undefined,
      shadow: Boolean(l.shadow)
    }))
    const picked = await this.host.pickLease(items)
    if (!picked) return null
    return this.releaseLease(picked.label, Boolean(picked.shadow))
  }

  public async bumpWaiterInteractive(): Promise<ActionResult | null> {
    const picked = await this.pickQueuedWaiter(
      'Bump Berth Queued Job to Front',
      'Select a waiting job to promote to #1 (respects admission gates)'
    )
    if (!picked?.waiterId) return null
    return this.bumpWaiter(picked.waiterId)
  }

  public async forceWaiterInteractive(): Promise<ActionResult | null> {
    const picked = await this.pickQueuedWaiter(
      'Force-Start Berth Queued Job',
      'Select a waiting job to force-start immediately (bypasses admission gates)'
    )
    if (!picked?.waiterId) return null
    return this.forceWaiterWithConfirm(picked.waiterId)
  }

  private async pickQueuedWaiter(title: string, placeHolder: string): Promise<QuickPickItemLike | undefined> {
    const refreshed = await this.refresh(false)
    const current = refreshed.status ? refreshed : this.state
    const waiters = (current.status?.waiting ?? []).filter(
      (w): w is typeof w & { id: number } => typeof w.id === 'number' && Number.isInteger(w.id) && w.id > 0
    )
    if (waiters.length === 0) {
      this.host.showInfo('No queued Berth jobs available.')
      return undefined
    }
    const items: QuickPickItemLike[] = waiters.map((w) => ({
      label: `#${w.position} ${w.label}`,
      description: `${formatGB(w.estimateMB)} GB · ${w.priority}${w.promoted ? ' · promoted' : ''}`,
      detail: w.reason,
      waiterId: w.id
    }))
    if (this.host.pickWaiter) {
      return this.host.pickWaiter(items, title, placeHolder)
    }
    return this.host.pickLease(items)
  }

  public async bumpWaiter(id: number): Promise<ActionResult> {
    if (!Number.isInteger(id) || id <= 0) {
      return { ok: false, message: 'Valid queued job id is required.', state: this.state }
    }
    return this.runQueueOverride('bump', id)
  }

  public async forceWaiterWithConfirm(id: number): Promise<ActionResult | null> {
    if (!Number.isInteger(id) || id <= 0) {
      return { ok: false, message: 'Valid queued job id is required.', state: this.state }
    }
    const st = this.state.status
    const waiter = st?.waiting.find((w) => w.id === id)
    const jobDesc = waiter ? `"${waiter.label}" (${formatGB(waiter.estimateMB)} GB)` : `queued job [id:${id}]`
    const budgetDesc = st
      ? `Current budget: ${formatGB(st.heldMB)} / ${formatGB(st.budgetMB)} GB held, host memory pressure: ${st.memory.pressure} (${Math.round(st.memory.freePct)}% free).`
      : 'This bypasses budget, settle, memory pressure, and CPU gates.'
    const confirmed = await this.host.confirmModal(
      `Force-start ${jobDesc} immediately? ${budgetDesc} Runtime --max-memory and critical-pressure protections remain active.`,
      'Force Run'
    )
    if (!confirmed) return null
    return this.runQueueOverride('force', id)
  }

  private async runQueueOverride(action: 'bump' | 'force', id: number): Promise<ActionResult> {
    return this.runBusyAction(`${action}:${id}`, async () => {
      const { env } = buildExecEnv(this.deps, this.config.berthHome)
      const binaryPath =
        this.state.binary.path ?? findBerthBinary(this.deps, this.config.binaryPath, this.config.berthHome)
      if (!binaryPath) {
        return { ok: false, message: 'berth binary not found.', state: this.state }
      }
      try {
        const res = await this.deps.exec(binaryPath, ['queue', action, '--id', String(id), '--json'], {
          timeoutMs: ACTION_TIMEOUT_MS,
          env
        })
        const nextState = await this.refresh(false)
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
            parsed?.message?.trim() || res.stderr.trim() || `Failed to ${action} queued job [id:${id}].`
          const isAlreadyFinishedOk =
            parsed?.alreadyFinished === true
              ? parsed.terminalState === 'completed' && parsed.outcome === 'ok'
              : /already finished \(ok,/i.test(rawMsg)
          return {
            ok: false,
            tone: isAlreadyFinishedOk ? 'neutral' : 'danger',
            message: rawMsg,
            state: nextState
          }
        }
        const fallback = parsed?.alreadyRunning
          ? parsed.label
            ? `Job "${parsed.label}" [id:${id}] is already running.`
            : `Job [id:${id}] is already running.`
          : action === 'bump'
            ? `Bumped queued job [id:${id}].`
            : `Force-started queued job [id:${id}].`
        return {
          ok: true,
          message: parsed?.message?.trim() || fallback,
          state: nextState
        }
      } catch (err) {
        return {
          ok: false,
          message: errorMessage(err),
          state: await this.refresh(false)
        }
      }
    })
  }

  public async releaseLease(label: string, shadow = false): Promise<ActionResult> {
    const trimmed = label.trim()
    if (!trimmed) {
      return { ok: false, message: 'Lease label is required.', state: this.state }
    }
    return this.runBusyAction(`release:${trimmed}`, async () => {
      const { env } = buildExecEnv(this.deps, this.config.berthHome)
      const binaryPath =
        this.state.binary.path ?? findBerthBinary(this.deps, this.config.binaryPath, this.config.berthHome)
      if (!binaryPath) {
        return { ok: false, message: 'berth binary not found.', state: this.state }
      }
      const args = shadow
        ? ['observe', '--shadow-release', '--label', trimmed]
        : ['release', '--label', trimmed]
      try {
        const res = await this.deps.exec(binaryPath, args, { timeoutMs: ACTION_TIMEOUT_MS, env })
        const nextState = await this.refresh(false)
        if (res.exitCode !== 0) {
          return {
            ok: false,
            message: res.stderr.trim() || `Failed to release lease "${trimmed}".`,
            state: nextState
          }
        }
        return {
          ok: true,
          message: `Released lease "${trimmed}".`,
          state: nextState
        }
      } catch (err) {
        return {
          ok: false,
          message: errorMessage(err),
          state: await this.refresh(false)
        }
      }
    })
  }

  public async resetStatsWithConfirm(): Promise<ActionResult | null> {
    const confirmed = await this.host.confirmModal(
      'Reset all learned Berth P90 memory weights? Future runs will re-learn peaks from scratch.',
      'Reset'
    )
    if (!confirmed) return null
    return this.runBusyAction('reset', async () => {
      const { env } = buildExecEnv(this.deps, this.config.berthHome)
      const binaryPath =
        this.state.binary.path ?? findBerthBinary(this.deps, this.config.binaryPath, this.config.berthHome)
      if (!binaryPath) {
        return { ok: false, message: 'berth binary not found.', state: this.state }
      }
      try {
        const res = await this.deps.exec(binaryPath, ['stats', '--reset', '--json'], {
          timeoutMs: ACTION_TIMEOUT_MS,
          env
        })
        const nextState = await this.refresh(false)
        if (res.exitCode !== 0) {
          return {
            ok: false,
            message: res.stderr.trim() || 'Failed to reset learned memory weights.',
            state: nextState
          }
        }
        return {
          ok: true,
          message: 'Learned memory weights reset.',
          state: nextState
        }
      } catch (err) {
        return {
          ok: false,
          message: errorMessage(err),
          state: await this.refresh(false)
        }
      }
    })
  }

  private async runBusyAction(name: string, fn: () => Promise<ActionResult>): Promise<ActionResult> {
    if (this.busyAction) {
      return { ok: false, message: `Another action (${this.busyAction}) is already running.`, state: this.state }
    }
    this.busyAction = name
    this.notice = null
    this.pushRender()
    try {
      const result = await fn()
      const noticeTone = result.tone ?? (result.ok ? 'success' : 'danger')
      this.notice = { tone: noticeTone, text: result.message }
      if (result.ok || noticeTone !== 'danger') {
        this.host.showInfo(result.message)
      } else {
        this.host.showError(result.message)
      }
      return result
    } finally {
      this.busyAction = null
      this.pushRender()
    }
  }

  public dispose(): void {
    this.disposed = true
    if (this.pollTimer) {
      clearInterval(this.pollTimer)
      this.pollTimer = null
    }
  }
}
