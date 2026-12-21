import { execFile } from 'node:child_process'
import { rmSync } from 'node:fs'
import { access, chmod, mkdir, mkdtemp, readFile, rm, writeFile } from 'node:fs/promises'
import * as os from 'node:os'
import * as path from 'node:path'
import { afterEach, assert, describe, mockHost, mountWorker, test, type TestWorker } from 'orca/testing'
import { PLUGIN_VERSION } from './install'
import { createBerthWorker, type BerthWorkerController } from './main'
import { buildPanelViewModel } from './view'

const REPO_ROOT = decodeURIComponent(new URL('../../..', import.meta.url).pathname).replace(/\/+$/, '')

let compiledBuildDir: string | null = null
let compiledBinaryBytes: Buffer | null = null
let exitHookRegistered = false

interface ExecOut {
  stdout: string
  stderr: string
  exitCode: number
}

function execAsync(
  file: string,
  args: readonly string[],
  options: { cwd?: string; env?: Record<string, string | undefined>; timeout?: number } = {}
): Promise<ExecOut> {
  return new Promise((resolve, reject) => {
    execFile(
      file,
      args,
      {
        cwd: options.cwd,
        env: options.env ?? process.env,
        timeout: options.timeout ?? 30000,
        maxBuffer: 4 * 1024 * 1024,
        encoding: 'utf8'
      },
      (error, stdout, stderr) => {
        if (!error) {
          resolve({ stdout: String(stdout ?? ''), stderr: String(stderr ?? ''), exitCode: 0 })
          return
        }
        if (typeof error.code === 'number') {
          resolve({ stdout: String(stdout ?? ''), stderr: String(stderr ?? ''), exitCode: error.code })
          return
        }
        reject(error)
      }
    )
  })
}

async function ensureCompiledBinaryBytes(): Promise<Buffer> {
  if (compiledBinaryBytes) {
    return compiledBinaryBytes
  }
  const dir = await mkdtemp(path.join(os.tmpdir(), 'berth-e2e-build-'))
  compiledBuildDir = dir
  if (!exitHookRegistered) {
    exitHookRegistered = true
    process.on('exit', () => {
      if (compiledBuildDir) {
        try {
          rmSync(compiledBuildDir, { recursive: true, force: true })
        } catch {
          // ignore cleanup failure on exit
        }
      }
    })
  }

  const outBin = path.join(dir, 'berth')
  const res = await execAsync(
    'go',
    [
      'build',
      '-trimpath',
      '-ldflags',
      `-s -w -X github.com/xrchitron/berth/internal/version.Version=${PLUGIN_VERSION}`,
      '-o',
      outBin,
      './cmd/berth'
    ],
    {
      cwd: REPO_ROOT,
      env: { ...process.env, CGO_ENABLED: '0' },
      timeout: 60000
    }
  )
  assert.equal(res.exitCode, 0, `go build failed: ${res.stderr}`)
  compiledBinaryBytes = await readFile(outBin)
  return compiledBinaryBytes
}

interface IsolatedSandbox {
  rootDir: string
  homeDir: string
  berthHome: string
  binaryPath: string
  claudeDir: string
  codexDir: string
  agyDir: string
  env: Record<string, string | undefined>
}

const activeSandboxes: IsolatedSandbox[] = []
const childPidsToKill: number[] = []
let worker: TestWorker | undefined
let controller: BerthWorkerController | undefined

async function createIsolatedSandbox(): Promise<IsolatedSandbox> {
  const bytes = await ensureCompiledBinaryBytes()
  const rootDir = await mkdtemp(path.join(os.tmpdir(), 'berth-e2e-'))
  const homeDir = path.join(rootDir, 'home')
  const berthHome = path.join(rootDir, 'berth-home')
  const binDir = path.join(berthHome, 'bin')
  const binaryPath = path.join(binDir, 'berth')
  const claudeDir = path.join(homeDir, '.claude')
  const codexDir = path.join(homeDir, '.codex')
  const agyDir = path.join(homeDir, '.gemini', 'config')

  await mkdir(homeDir, { recursive: true })
  await mkdir(binDir, { recursive: true })
  await writeFile(binaryPath, bytes, { mode: 0o755 })
  await chmod(binaryPath, 0o755)
  await writeFile(path.join(berthHome, 'config.json'), JSON.stringify({ daemonIdleSec: 15 }), { mode: 0o600 })

  // Deliberately exclude berthHome/bin from PATH so worker discovery and hook rewriting
  // exercise the real Orca GUI install layout ($BERTH_HOME/bin/berth not on PATH).
  const env: Record<string, string | undefined> = {
    PATH: '/usr/bin:/bin:/usr/sbin:/sbin',
    HOME: homeDir,
    BERTH_HOME: berthHome,
    CLAUDE_CONFIG_DIR: claudeDir,
    CODEX_HOME: codexDir,
    BERTH_AGY_CONFIG_DIR: agyDir,
    BERTH_AGENT_LOOKUP_PATH_ONLY: '1',
    BERTH_BUDGET_GB: '4.0',
    BERTH_SETTLE: '1',
    BERTH_MIN_FREE: '1',
    BERTH_FAKE_FREE: '60',
    BERTH_FAKE_PRESSURE: 'normal'
  }

  const sb: IsolatedSandbox = {
    rootDir,
    homeDir,
    berthHome,
    binaryPath,
    claudeDir,
    codexDir,
    agyDir,
    env
  }
  activeSandboxes.push(sb)
  return sb
}

function sleepMs(ms: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, ms))
}

function safeKill(pid: number | undefined): void {
  if (!pid || pid <= 0) return
  try {
    process.kill(pid, 'SIGTERM')
  } catch {
    // already exited
  }
}

afterEach(async () => {
  const daemonPid = controller?.getState().status?.daemonPid
  controller?.dispose()
  controller = undefined
  if (worker) {
    await worker.deactivate()
    worker = undefined
  }

  while (childPidsToKill.length > 0) {
    safeKill(childPidsToKill.pop())
  }
  safeKill(daemonPid)

  while (activeSandboxes.length > 0) {
    const sb = activeSandboxes.pop()
    if (!sb) continue
    // Also query status --json without starting a new daemon? Use doctor --json or lock cleanup.
    try {
      const res = await execAsync(sb.binaryPath, ['doctor', '--json'], { env: sb.env, timeout: 3000 })
      const m = /pid\s+(\d+)/.exec(res.stdout)
      if (m) {
        safeKill(Number(m[1]))
      }
    } catch {
      // ignore
    }
    await sleepMs(60)
    await rm(sb.rootDir, { recursive: true, force: true })
  }
})

function mountRealBerthWorker(sb: IsolatedSandbox) {
  const host = mockHost({
    capabilities: ['settings:own'],
    settings: { enableOrcaHook: true, pollIntervalMs: 5000 }
  })

  const mod = {
    default(orca: Parameters<typeof createBerthWorker>[0]) {
      controller = createBerthWorker(orca, {
        disablePolling: true,
        env: sb.env,
        homedir: () => sb.homeDir,
        platform: process.platform,
        arch: process.arch
      })
    },
    deactivate() {
      controller?.dispose()
      controller = undefined
    }
  }

  return mountWorker(mod, {
    host,
    hooks: [{ event: 'agent.tool.before', onError: 'pass' }]
  })
}

describe('real Go binary <-> Orca plugin worker E2E integration', () => {
  test('polls idle status, empty stats, and pre-setup doctor warnings from the real berth binary', async () => {
    const sb = await createIsolatedSandbox()
    worker = await mountRealBerthWorker(sb)

    const view = await worker.request('berth.view.get')
    assert.equal(view.error, null)
    assert.equal(view.binary.status, 'ready')
    assert.equal(view.binary.version, PLUGIN_VERSION)
    assert.equal(view.binary.path, sb.binaryPath)

    assert.ok(view.status)
    assert.equal(view.status.mode, 'daemon')
    assert.equal(view.status.daemonVersion, PLUGIN_VERSION)
    assert.equal(view.status.budgetMB, 4096)
    assert.equal(view.status.heldMB, 0)
    assert.equal(view.status.memory.freePct, 60)
    assert.equal(view.status.memory.pressure, 'normal')
    assert.deepEqual(view.status.running, [])
    assert.deepEqual(view.status.leases, [])
    assert.deepEqual(view.status.waiting, [])
    assert.equal(view.statusBar.text, 'Berth · 60% free')

    assert.ok(view.stats)
    assert.deepEqual(view.stats.learned, [])
    assert.equal(view.stats.telemetry.totalRuns, 0)
    assert.equal(view.stats.shadow.totalRuns, 0)

    assert.ok(view.doctor)
    assert.equal(view.doctor.berthHome, sb.berthHome)
    const hookChecks = view.doctor.checks.filter((c) => c.id.startsWith('hook.'))
    assert.equal(hookChecks.length, 3)
    for (const check of hookChecks) {
      assert.equal(check.installed, false)
    }
    assert.deepEqual(worker.refusals, [])
  })

  test('delegates agent.tool.before to real berth hook orca for light pass-through and heavy AST rewrite', async () => {
    const sb = await createIsolatedSandbox()
    worker = await mountRealBerthWorker(sb)
    await worker.request('berth.view.get')

    const light = await worker.hooks.fire('agent.tool.before', {
      agent: 'claude',
      workspaceId: null,
      tool: 'Bash',
      input: { command: 'echo hi' }
    })
    assert.equal(light.kind, 'continue')
    if (light.kind === 'continue') {
      assert.deepEqual(light.event.input, { command: 'echo hi' })
    }

    const heavy = await worker.hooks.fire('agent.tool.before', {
      agent: 'claude',
      workspaceId: 'ws-e2e',
      terminalId: 'term-1',
      tool: 'Bash',
      input: { command: 'cd apps/api && npx jest' }
    })
    assert.equal(heavy.kind, 'continue')
    assert.ok(heavy.kind === 'continue')
    const rewrittenInput = heavy.event.input as { command: string; timeout: number }
    assert.equal(rewrittenInput.timeout, 600000)
    assert.match(rewrittenInput.command, /^cd apps\/api && .*berth.* run --class unit --source claude/)
    assert.match(rewrittenInput.command, /-- npx jest$/)

    // Re-firing on an already-wrapped command must pass through without double-wrapping.
    const secondPass = await worker.hooks.fire('agent.tool.before', {
      agent: 'claude',
      workspaceId: 'ws-e2e',
      tool: 'Bash',
      input: rewrittenInput
    })
    assert.equal(secondPass.kind, 'continue')
    if (secondPass.kind === 'continue') {
      assert.deepEqual(secondPass.event.input, rewrittenInput)
    }
  })

  test('configures and removes isolated agent hooks and skills via setupHooks and removeHooks', async () => {
    const sb = await createIsolatedSandbox()
    // Simulate all three agents present on this machine.
    await mkdir(sb.claudeDir, { recursive: true })
    await mkdir(sb.codexDir, { recursive: true })
    await mkdir(sb.agyDir, { recursive: true })

    worker = await mountRealBerthWorker(sb)
    await worker.request('berth.view.get')

    const setupRes = await worker.request('berth.setupHooks')
    assert.equal(setupRes.ok, true)
    assert.match(setupRes.message, /Codex/)

    await access(path.join(sb.claudeDir, 'settings.json'))
    await access(path.join(sb.codexDir, 'hooks.json'))
    await access(path.join(sb.agyDir, 'hooks.json'))
    await access(path.join(sb.claudeDir, 'skills', 'berth', 'SKILL.md'))

    const installedChecks = setupRes.state.doctor?.checks.filter(
      (c) => c.id.startsWith('hook.') || c.id === 'skills'
    )
    assert.equal(installedChecks?.length, 4)
    for (const check of installedChecks ?? []) {
      assert.equal(check.installed, true, `expected ${check.id} to be installed: ${check.summary}`)
      assert.equal(check.status, 'ok', `expected ${check.id} status ok: ${check.summary}`)
    }

    const removeRes = await worker.request('berth.removeHooks')
    assert.equal(removeRes.ok, true)
    const afterRemoveChecks = removeRes.state.doctor?.checks.filter(
      (c) => c.id.startsWith('hook.') || c.id === 'skills'
    )
    assert.equal(afterRemoveChecks?.length, 4)
    for (const check of afterRemoveChecks ?? []) {
      assert.equal(check.installed, false, `expected ${check.id} to be removed`)
    }
  })

  test('auto-detects present agents, skips absent agents without creating dirs, and keeps doctor green', async () => {
    const sb = await createIsolatedSandbox()
    // Only Claude Code exists in this isolated home directory.
    await mkdir(sb.claudeDir, { recursive: true })

    worker = await mountRealBerthWorker(sb)
    await worker.request('berth.view.get')

    const setupRes = await worker.request('berth.setupHooks')
    assert.equal(setupRes.ok, true)
    await access(path.join(sb.claudeDir, 'settings.json'))

    // Absent agents must not have directories created.
    await assert.rejects(() => access(sb.codexDir))
    await assert.rejects(() => access(sb.agyDir))

    const byId = new Map((setupRes.state.doctor?.checks ?? []).map((c) => [c.id, c]))
    assert.equal(byId.get('hook.claude')?.status, 'ok')
    assert.equal(byId.get('hook.claude')?.installed, true)
    assert.equal(byId.get('hook.codex')?.status, 'ok')
    assert.equal(byId.get('hook.codex')?.installed, false)
    assert.equal(byId.get('hook.agy')?.status, 'ok')
    assert.equal(byId.get('hook.agy')?.installed, false)
    assert.equal(byId.get('skills')?.status, 'ok')
  })

  test('tracks active and shadow leases, running and waiting jobs, P90 learned weights, shadow telemetry, releaseLease, and resetStats end to end', async () => {
    const sb = await createIsolatedSandbox()
    worker = await mountRealBerthWorker(sb)
    await worker.request('berth.view.get')

    // 1. Active stack lease acquire + releaseLease
    const acq = await execAsync(
      sb.binaryPath,
      ['acquire', '--label', 'e2e-stack', '--class', 'stack', '--ttl', '30m', '--source', 'claude'],
      { env: sb.env, cwd: sb.rootDir }
    )
    assert.equal(acq.exitCode, 0, acq.stderr)

    const withLease = await worker.request('berth.refresh', { includeDoctor: false })
    assert.equal(withLease.status?.leases.length, 1)
    assert.equal(withLease.status?.leases[0].label, 'e2e-stack')
    assert.equal(withLease.status?.leases[0].weightMB, 0)
    assert.equal(withLease.status?.leases[0].nonBlocking, true)
    assert.equal(withLease.status?.heldMB, 0)
    assert.equal(withLease.statusBar.text, 'Berth · 60% free · 1 lease')

    const relActive = await worker.request('berth.releaseLease', { label: 'e2e-stack' })
    assert.equal(relActive.ok, true)
    assert.equal(relActive.state.status?.leases.length, 0)

    // 2. Shadow stack lease acquire + releaseLease({ shadow: true })
    const shadowAcq = await execAsync(
      sb.binaryPath,
      ['observe', '--shadow-acquire', '--label', 'e2e-shadow-stack', '--class', 'stack', '--ttl', '15m'],
      { env: sb.env, cwd: sb.rootDir }
    )
    assert.equal(shadowAcq.exitCode, 0)

    const withShadowLease = await worker.request('berth.refresh', { includeDoctor: false })
    assert.equal(withShadowLease.status?.leases.length, 1)
    assert.equal(withShadowLease.status?.leases[0].shadow, true)
    assert.equal(withShadowLease.statusBar.text, 'Berth · 60% free')

    const relShadow = await worker.request('berth.releaseLease', {
      label: 'e2e-shadow-stack',
      shadow: true
    })
    assert.equal(relShadow.ok, true)
    assert.equal(relShadow.state.status?.leases.length, 0)

    // 3. Concurrent running + waiting jobs
    const run1Promise = new Promise<ExecOut>((resolve, reject) => {
      const child = execFile(
        sb.binaryPath,
        ['run', '--label', 'e2e: holder', '--gb', '3.0', '--source', 'claude', '--', '/bin/sleep', '2'],
        { cwd: sb.rootDir, env: { ...sb.env, BERTH_SESSION: 'sess-holder' }, encoding: 'utf8' },
        (err, stdout, stderr) => {
          if (!err) resolve({ stdout, stderr, exitCode: 0 })
          else if (typeof err.code === 'number') resolve({ stdout, stderr, exitCode: err.code })
          else reject(err)
        }
      )
    })

    await sleepMs(300)

    const run2Promise = new Promise<ExecOut>((resolve, reject) => {
      execFile(
        sb.binaryPath,
        [
          'run',
          '--label',
          'e2e: waiter',
          '--gb',
          '3.0',
          '--priority',
          'interactive',
          '--source',
          'agy',
          '--',
          '/bin/echo',
          'waiter-done'
        ],
        { cwd: sb.rootDir, env: { ...sb.env, BERTH_SESSION: 'sess-waiter' }, encoding: 'utf8' },
        (err, stdout, stderr) => {
          if (!err) resolve({ stdout, stderr, exitCode: 0 })
          else if (typeof err.code === 'number') resolve({ stdout, stderr, exitCode: err.code })
          else reject(err)
        }
      )
    })

    await sleepMs(350)

    const busyState = await worker.request('berth.refresh', { includeDoctor: false })
    assert.equal(busyState.status?.running.length, 1)
    assert.equal(busyState.status?.running[0].label, 'e2e: holder')
    assert.equal(busyState.status?.waiting.length, 1)
    assert.equal(busyState.status?.waiting[0].label, 'e2e: waiter')
    assert.equal(busyState.status?.waiting[0].priority, 'interactive')
    assert.equal(busyState.statusBar.text, 'Berth · 1 waiting')

    const busyVm = buildPanelViewModel(busyState)
    assert.equal(busyVm.running[0].estimateSource, 'explicit')

    const [r1, r2] = await Promise.all([run1Promise, run2Promise])
    assert.equal(r1.exitCode, 0, r1.stderr)
    assert.equal(r2.exitCode, 0, r2.stderr)

    // 4. Graduate 3 samples to learned-p90 + 1 shadow observe run
    for (let i = 0; i < 3; i++) {
      const sampleRes = await execAsync(
        sb.binaryPath,
        ['run', '--label', 'e2e: unit-suite', '--class', 'unit', '--', '/bin/sleep', '0.2'],
        { env: sb.env, cwd: sb.rootDir }
      )
      assert.equal(sampleRes.exitCode, 0, sampleRes.stderr)
    }

    const obsRes = await execAsync(
      sb.binaryPath,
      [
        'observe',
        '--label',
        'e2e: shadow-suite',
        '--class',
        'unit',
        '--heavy-run-wait',
        '900',
        '--heavy-run-weight-gb',
        '2.5',
        '--',
        '/bin/sleep',
        '0.2'
      ],
      { env: sb.env, cwd: sb.rootDir }
    )
    assert.equal(obsRes.exitCode, 0, obsRes.stderr)

    const statsState = await worker.request('berth.refresh', { includeDoctor: false })
    assert.ok(statsState.stats)
    const graduated = statsState.stats.learned.find((item) => item.sampleCount >= 3)
    assert.ok(graduated, 'expected command with >= 3 samples to appear in stats.learned')
    assert.equal(graduated.estimateSource, 'learned-p90')
    assert.ok(statsState.stats.telemetry.totalRuns >= 5)
    assert.equal(statsState.stats.shadow.totalRuns, 1)
    assert.equal(typeof statsState.stats.shadow.avgSavedWeightMB, 'number')
    assert.equal(typeof statsState.stats.shadow.footprintSuccessPct, 'number')

    // 5. Reset learned samples via worker action
    const resetRes = await worker.request('berth.resetStats')
    assert.equal(resetRes.ok, true)
    assert.deepEqual(resetRes.state.stats?.learned, [])
  })
})
