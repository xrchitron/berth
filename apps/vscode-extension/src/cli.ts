import { execFile } from 'node:child_process'
import { accessSync, constants as fsConstants } from 'node:fs'
import * as os from 'node:os'
import * as path from 'node:path'
import {
  EXTENSION_VERSION,
  resolveBerthHome,
  resolvePlatformTarget
} from './install'
import {
  compareVersions,
  extractCpuMetrics,
  type BinaryState,
  type DoctorResponse,
  type SetupResponse,
  type StatsResponse,
  type StatusResponse,
  type VersionInfo
} from './types'

export const CLI_TIMEOUT_MS = 8000
export const ACTION_TIMEOUT_MS = 30000

export interface ExecResult {
  stdout: string
  stderr: string
  exitCode: number
}

export interface CliRuntimeDeps {
  env: Record<string, string | undefined>
  platform: string
  arch: string
  homedir: () => string
  isExecutable: (filePath: string) => boolean
  exec: (
    binary: string,
    args: readonly string[],
    options?: { timeoutMs?: number; env?: Record<string, string | undefined> }
  ) => Promise<ExecResult>
}

export function defaultIsExecutable(filePath: string): boolean {
  try {
    accessSync(filePath, fsConstants.X_OK)
    return true
  } catch {
    return false
  }
}

export function defaultExec(
  binary: string,
  args: readonly string[],
  options?: { timeoutMs?: number; env?: Record<string, string | undefined> }
): Promise<ExecResult> {
  return new Promise((resolve, reject) => {
    execFile(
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
  })
}

export function createDefaultCliDeps(): CliRuntimeDeps {
  return {
    env: process.env,
    platform: process.platform,
    arch: process.arch,
    homedir: () => os.homedir(),
    isExecutable: defaultIsExecutable,
    exec: defaultExec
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

export function candidateBinaryPaths(
  deps: Pick<CliRuntimeDeps, 'env' | 'platform' | 'homedir'>,
  configuredBinaryPath?: string,
  configuredBerthHome?: string
): string[] {
  const home = deps.homedir()
  const berthHome = resolveBerthHome(deps.env, deps.platform, home, configuredBerthHome)
  const candidates: string[] = []

  const custom = configuredBinaryPath?.trim()
  if (custom) {
    candidates.push(custom)
  }

  candidates.push(path.join(berthHome, 'bin', 'berth'))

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
  deps: Pick<CliRuntimeDeps, 'env' | 'platform' | 'homedir' | 'isExecutable'>,
  configuredBinaryPath?: string,
  configuredBerthHome?: string
): string | null {
  for (const candidate of candidateBinaryPaths(deps, configuredBinaryPath, configuredBerthHome)) {
    if (deps.isExecutable(candidate)) {
      return candidate
    }
  }
  return null
}

export function parseJsonSafe<T>(raw: string): T | null {
  const trimmed = raw.trim()
  if (!trimmed) return null
  try {
    return JSON.parse(trimmed) as T
  } catch {
    return null
  }
}

export function parseStatusJson(raw: string): StatusResponse | null {
  const parsed = parseJsonSafe<StatusResponse>(raw)
  if (!parsed || !parsed.memory || typeof parsed.memory.freePct !== 'number') {
    return null
  }
  const cpu = extractCpuMetrics(parsed)
  return {
    ...parsed,
    cpuPct: cpu.cpuPct,
    cpus: cpu.cpus ?? undefined,
    maxCpuPct: cpu.maxCpuPct ?? undefined,
    running: Array.isArray(parsed.running) ? parsed.running : [],
    leases: Array.isArray(parsed.leases) ? parsed.leases : [],
    waiting: Array.isArray(parsed.waiting) ? parsed.waiting : []
  }
}

export function parseStatsJson(raw: string): StatsResponse | null {
  const parsed = parseJsonSafe<StatsResponse>(raw)
  if (!parsed || !parsed.telemetry || !parsed.shadow) {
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
      recent: Array.isArray(parsed.telemetry.recent) ? parsed.telemetry.recent : []
    },
    shadow: {
      ...parsed.shadow,
      recent: Array.isArray(parsed.shadow.recent) ? parsed.shadow.recent : []
    }
  }
}

export function parseDoctorJson(raw: string): DoctorResponse | null {
  const parsed = parseJsonSafe<DoctorResponse>(raw)
  if (!parsed || !Array.isArray(parsed.checks)) {
    return null
  }
  return parsed
}

export function parseSetupJson(raw: string): SetupResponse | null {
  const parsed = parseJsonSafe<SetupResponse>(raw)
  if (!parsed || !Array.isArray(parsed.agents)) {
    return null
  }
  return parsed
}

export function buildExecEnv(
  deps: Pick<CliRuntimeDeps, 'env' | 'platform' | 'homedir'>,
  configuredBerthHome?: string
): { berthHome: string; env: Record<string, string | undefined> } {
  const homeDir = deps.homedir()
  const berthHome = resolveBerthHome(deps.env, deps.platform, homeDir, configuredBerthHome)
  const pathEntries: string[] = [path.join(berthHome, 'bin')]
  for (const dir of (deps.env.PATH ?? '').split(path.delimiter)) {
    const trimmed = dir.trim()
    if (trimmed) {
      pathEntries.push(trimmed)
    }
  }
  pathEntries.push(
    path.join(homeDir, '.local', 'bin'),
    '/opt/homebrew/bin',
    '/usr/local/bin',
    '/home/linuxbrew/.linuxbrew/bin',
    ...gopathBinDirs(deps.env),
    path.join(homeDir, 'go', 'bin')
  )
  const mergedPath = [...new Set(pathEntries.filter(Boolean))].join(path.delimiter)
  return {
    berthHome,
    env: {
      ...deps.env,
      HOME: deps.env.HOME || homeDir,
      BERTH_HOME: berthHome,
      PATH: mergedPath
    }
  }
}

export async function inspectBinary(
  deps: CliRuntimeDeps,
  binaryPath: string | null,
  berthHome: string,
  env: Record<string, string | undefined>
): Promise<BinaryState> {
  const supported = resolvePlatformTarget(deps.platform, deps.arch)
  if (!supported) {
    return {
      status: 'unsupported',
      path: binaryPath,
      version: null,
      expectedVersion: EXTENSION_VERSION,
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
      expectedVersion: EXTENSION_VERSION,
      platform: deps.platform,
      arch: deps.arch,
      berthHome
    }
  }

  let version: string | null = null
  try {
    const res = await deps.exec(binaryPath, ['version', '--json'], { timeoutMs: CLI_TIMEOUT_MS, env })
    if (res.exitCode === 0) {
      const parsed = parseJsonSafe<VersionInfo>(res.stdout)
      version = parsed?.version ?? (res.stdout.trim() || null)
    }
  } catch {
    version = null
  }

  const cmp = compareVersions(version, EXTENSION_VERSION)
  return {
    status: version && cmp < 0 ? 'outdated' : 'ready',
    path: binaryPath,
    version,
    expectedVersion: EXTENSION_VERSION,
    platform: deps.platform,
    arch: deps.arch,
    berthHome
  }
}

export async function fetchDoctor(
  deps: CliRuntimeDeps,
  binaryPath: string,
  env: Record<string, string | undefined>
): Promise<DoctorResponse | null> {
  try {
    const res = await deps.exec(binaryPath, ['doctor', '--json'], { timeoutMs: CLI_TIMEOUT_MS, env })
    // `berth doctor --json` exits 0 when healthy or 1 when any check errors; parse stdout in both cases.
    if (res.exitCode === 0 || res.exitCode === 1) {
      return parseDoctorJson(res.stdout)
    }
    return null
  } catch {
    return null
  }
}
