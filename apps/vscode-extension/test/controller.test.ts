import * as assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { existsSync } from 'node:fs'
import { mkdir, mkdtemp, rm } from 'node:fs/promises'
import * as os from 'node:os'
import * as path from 'node:path'
import { describe, it } from 'node:test'
import { buildExecEnv, createDefaultCliDeps, findBerthBinary, type ExecResult } from '../src/cli'
import { BerthController, type QuickPickItemLike, type VsCodeHostAdapter } from '../src/controller'
import { EXTENSION_VERSION } from '../src/install'
import type { BerthConfig, HostToWebviewMessage, StatusBarSnapshot } from '../src/types'

interface RecordedHost {
  adapter: VsCodeHostAdapter
  statusBars: StatusBarSnapshot[]
  webviewMessages: HostToWebviewMessage[]
  infos: string[]
  warnings: string[]
  errors: string[]
  tuiCalls: Array<{ binaryPath: string; berthHome: string }>
  sidebarFocused: number
  confirmAnswer: boolean
  confirmMessages: string[]
  pickIndex: number | null
}

function createMockHost(configOverrides: Partial<BerthConfig> = {}): RecordedHost {
  const rec: RecordedHost = {
    statusBars: [],
    webviewMessages: [],
    infos: [],
    warnings: [],
    errors: [],
    tuiCalls: [],
    sidebarFocused: 0,
    confirmAnswer: true,
    confirmMessages: [],
    pickIndex: 0,
    adapter: {
      getConfig: () => ({
        binaryPath: '',
        berthHome: '',
        pollIntervalMs: 5000,
        ...configOverrides
      }),
      updateStatusBar: (snap) => {
        rec.statusBars.push(snap)
      },
      postWebviewMessage: (msg) => {
        rec.webviewMessages.push(msg)
      },
      focusSidebar: async () => {
        rec.sidebarFocused++
      },
      openTuiTerminal: (binaryPath, berthHome) => {
        rec.tuiCalls.push({ binaryPath, berthHome })
      },
      showInfo: (msg) => {
        rec.infos.push(msg)
      },
      showWarning: (msg) => {
        rec.warnings.push(msg)
      },
      showError: (msg) => {
        rec.errors.push(msg)
      },
      confirmModal: async (message) => {
        rec.confirmMessages.push(message)
        return rec.confirmAnswer
      },
      pickLease: async (items: readonly QuickPickItemLike[]) => {
        if (rec.pickIndex === null) return undefined
        return items[rec.pickIndex]
      },
      pickWaiter: async (items: readonly QuickPickItemLike[]) => {
        if (rec.pickIndex === null) return undefined
        return items[rec.pickIndex]
      }
    }
  }
  return rec
}

describe('BerthController with mock VS Code host', () => {
  it('refreshes status, updates status bar, releases picked lease, and respects reset confirmation', async () => {
    const calls: string[][] = []
    const host = createMockHost({ binaryPath: '/fake/bin/berth', berthHome: '/tmp/fake-berth' })

    const controller = new BerthController(host.adapter, {
      platform: 'darwin',
      arch: 'arm64',
      env: {},
      homedir: () => '/Users/demo',
      now: () => 1700000000000,
      isExecutable: (p) => p === '/fake/bin/berth',
      disablePolling: true,
      exec: async (_bin, args) => {
        calls.push([...args])
        if (args[0] === 'version') {
          return { exitCode: 0, stdout: JSON.stringify({ version: EXTENSION_VERSION }), stderr: '' }
        }
        if (args[0] === 'status') {
          return {
            exitCode: 0,
            stdout: JSON.stringify({
              daemonVersion: EXTENSION_VERSION,
              mode: 'daemon',
              policy: 'learned',
              budgetMB: 4096,
              heldMB: 0,
              remainingMB: 4096,
              minFreePct: 25,
              settleSec: 30,
              memory: {
                freePct: 55,
                pressure: 'normal',
                totalBytes: 17179869184,
                freeSource: 'memory_pressure',
                pressureSource: 'sysctl'
              },
              running: [],
              leases: [
                {
                  id: 7,
                  label: 'dev-stack',
                  weightMB: 0,
                  since: '2026-01-01T00:00:00Z',
                  expiresAt: '2026-01-01T00:30:00Z',
                  heldSec: 30,
                  expiresInSec: 1770,
                  nonBlocking: true
                }
              ],
              waiting: []
            }),
            stderr: ''
          }
        }
        if (args[0] === 'stats' && args.includes('--reset')) {
          return { exitCode: 0, stdout: '{}', stderr: '' }
        }
        if (args[0] === 'stats') {
          return {
            exitCode: 0,
            stdout: JSON.stringify({
              policy: 'learned',
              minSamples: 3,
              p90SafetyMargin: 1.1,
              learned: [],
              telemetry: {
                totalRuns: 0,
                learnedRuns: 0,
                staticRuns: 0,
                coveragePct: 0,
                avgErrorMB: 0,
                totalWaitMs: 0,
                criticalExcursions: 0,
                recent: []
              },
              shadow: { totalRuns: 0, coveragePct: 0, wouldWaitCount: 0, recent: [] }
            }),
            stderr: ''
          }
        }
        if (args[0] === 'doctor') {
          return {
            exitCode: 0,
            stdout: JSON.stringify({
              ok: true,
              version: EXTENSION_VERSION,
              os: 'darwin',
              arch: 'arm64',
              berthHome: '/tmp/fake-berth',
              checks: [{ id: 'daemon', status: 'ok', summary: 'running' }]
            }),
            stderr: ''
          }
        }
        if (args[0] === 'release') {
          return { exitCode: 0, stdout: 'released', stderr: '' }
        }
        return { exitCode: 0, stdout: '{}', stderr: '' }
      }
    })

    try {
      const state = await controller.refresh(true)
      assert.equal(state.binary.status, 'ready')
      assert.equal(host.statusBars.at(-1)?.text, '$(pulse) Berth · 55% free · 1 lease')

      // Release lease via QuickPick
      const releaseRes = await controller.releaseLeaseInteractive()
      assert.ok(releaseRes?.ok)
      assert.ok(calls.some((c) => c[0] === 'release' && c[1] === '--label' && c[2] === 'dev-stack'))

      // Open TUI terminal
      await controller.openTui()
      assert.deepEqual(host.tuiCalls, [{ binaryPath: '/fake/bin/berth', berthHome: '/tmp/fake-berth' }])

      // Reset stats cancelled -> should not call berth stats --reset
      host.confirmAnswer = false
      const cancelled = await controller.resetStatsWithConfirm()
      assert.equal(cancelled, null)
      assert.equal(
        calls.some((c) => c.includes('--reset')),
        false
      )

      // Reset stats confirmed -> calls berth stats --reset --json
      host.confirmAnswer = true
      const confirmed = await controller.resetStatsWithConfirm()
      assert.ok(confirmed?.ok)
      assert.equal(
        calls.some((c) => c[0] === 'stats' && c.includes('--reset')),
        true
      )
    } finally {
      controller.dispose()
    }
  })

  it('bumps and force-starts queued jobs via webview messages and QuickPick with budget/pressure confirmation', async () => {
    const calls: string[][] = []
    const host = createMockHost({ binaryPath: '/fake/bin/berth', berthHome: '/tmp/fake-berth' })
    const controller = new BerthController(host.adapter, {
      platform: 'darwin',
      arch: 'arm64',
      env: {},
      homedir: () => '/Users/demo',
      now: () => 1700000000000,
      isExecutable: (p) => p === '/fake/bin/berth',
      disablePolling: true,
      exec: async (_bin, args) => {
        calls.push([...args])
        if (args[0] === 'version') return { exitCode: 0, stdout: JSON.stringify({ version: EXTENSION_VERSION }), stderr: '' }
        if (args[0] === 'status') {
          return {
            exitCode: 0,
            stdout: JSON.stringify({
              daemonVersion: EXTENSION_VERSION,
              mode: 'daemon',
              policy: 'learned',
              budgetMB: 4403,
              heldMB: 3584,
              remainingMB: 819,
              minFreePct: 25,
              settleSec: 30,
              memory: {
                freePct: 22,
                pressure: 'warn',
                totalBytes: 17179869184,
                freeSource: 'memory_pressure',
                pressureSource: 'sysctl'
              },
              running: [],
              leases: [],
              waiting: [
                {
                  id: 31,
                  mode: 'exec',
                  pid: 5100,
                  position: 1,
                  label: 'api: unit tests',
                  priority: 'background',
                  promoted: false,
                  estimateMB: 2560,
                  queuedAt: '2026-01-01T00:00:00Z',
                  reason: 'budget: 3.5 of 4.3 GB held'
                }
              ]
            }),
            stderr: ''
          }
        }
        if (args[0] === 'stats') {
          return {
            exitCode: 0,
            stdout: JSON.stringify({
              policy: 'learned',
              minSamples: 3,
              p90SafetyMargin: 1.1,
              learned: [],
              telemetry: { totalRuns: 0, learnedRuns: 0, staticRuns: 0, coveragePct: 0, avgErrorMB: 0, totalWaitMs: 0, criticalExcursions: 0, recent: [] },
              shadow: { totalRuns: 0, coveragePct: 0, wouldWaitCount: 0, recent: [] }
            }),
            stderr: ''
          }
        }
        if (args[0] === 'doctor') {
          return { exitCode: 0, stdout: JSON.stringify({ ok: true, version: EXTENSION_VERSION, os: 'darwin', arch: 'arm64', berthHome: '/tmp/fake-berth', checks: [] }), stderr: '' }
        }
        if (args[0] === 'queue' && args[1] === 'bump') {
          return { exitCode: 0, stdout: JSON.stringify({ ok: true, action: 'bump', id: 31, position: 1, message: 'bumped "api: unit tests" [id:31] to #1' }), stderr: '' }
        }
        if (args[0] === 'queue' && args[1] === 'force') {
          return { exitCode: 0, stdout: JSON.stringify({ ok: true, action: 'force', id: 40, granted: true, forced: true, message: 'force-started "api: unit tests" (holder id:40)' }), stderr: '' }
        }
        return { exitCode: 0, stdout: '{}', stderr: '' }
      }
    })

    try {
      await controller.refresh(true)
      await controller.handleWebviewMessage({ type: 'bumpWaiter', id: 31 })
      assert.ok(calls.some((c) => c[0] === 'queue' && c[1] === 'bump' && c[2] === '--id' && c[3] === '31' && c[4] === '--json'))

      // Force cancelled -> confirmModal includes held/budget and pressure, CLI not invoked
      host.confirmAnswer = false
      await controller.handleWebviewMessage({ type: 'forceWaiter', id: 31 })
      assert.equal(calls.some((c) => c[0] === 'queue' && c[1] === 'force'), false)
      assert.match(host.confirmMessages.at(-1) ?? '', /3\.5 \/ 4\.3 GB held/)
      assert.match(host.confirmMessages.at(-1) ?? '', /pressure: warn/)

      // Force confirmed via interactive QuickPick command
      host.confirmAnswer = true
      const forceRes = await controller.forceWaiterInteractive()
      assert.ok(forceRes?.ok)
      assert.ok(calls.some((c) => c[0] === 'queue' && c[1] === 'force' && c[2] === '--id' && c[3] === '31' && c[4] === '--json'))
    } finally {
      controller.dispose()
    }
  })

  it('handles idempotent alreadyRunning responses cleanly for force and bump and refreshes QuickPick', async () => {
    const calls: string[][] = []
    let statusPolls = 0
    const host = createMockHost()
    const controller = new BerthController(host.adapter, {
      env: { PATH: '/usr/local/bin' },
      platform: 'darwin',
      arch: 'arm64',
      homedir: () => '/Users/dev',
      now: () => 1_700_000_000_000,
      isExecutable: (p) => p === '/usr/local/bin/berth',
      installBinary: async () => {
        throw new Error('not expected')
      },
      disablePolling: true,
      exec: async (_bin, args): Promise<ExecResult> => {
        calls.push([...args])
        if (args[0] === 'version') {
          return { exitCode: 0, stdout: JSON.stringify({ version: EXTENSION_VERSION }), stderr: '' }
        }
        if (args[0] === 'status') {
          statusPolls++
          return {
            exitCode: 0,
            stdout: JSON.stringify({
              daemonVersion: EXTENSION_VERSION,
              mode: 'daemon',
              policy: 'learned',
              budgetMB: 4403,
              heldMB: 3584,
              remainingMB: 819,
              minFreePct: 25,
              settleSec: 30,
              memory: { freePct: 45, pressure: 'normal', totalBytes: 17179869184, freeSource: 'memory_pressure', pressureSource: 'sysctl' },
              running: [{ id: 10, label: 'api: build', estimateMB: 3584, since: '2026-12-21T06:00:00Z', elapsedSec: 12 }],
              leases: [],
              waiting: [
                { id: 56, position: 1, label: 'api: build', priority: 'background', estimateMB: 2048, queuedAt: '2026-12-21T06:00:00Z', reason: 'budget: full' }
              ]
            }),
            stderr: ''
          }
        }
        if (args[0] === 'stats') {
          return {
            exitCode: 0,
            stdout: JSON.stringify({
              policy: 'learned',
              minSamples: 3,
              p90SafetyMargin: 1.1,
              learned: [],
              telemetry: { totalRuns: 0, learnedRuns: 0, staticRuns: 0, coveragePct: 0, avgErrorMB: 0, totalWaitMs: 0, criticalExcursions: 0, recent: [] },
              shadow: { totalRuns: 0, coveragePct: 0, wouldWaitCount: 0, recent: [] }
            }),
            stderr: ''
          }
        }
        if (args[0] === 'doctor') {
          return { exitCode: 0, stdout: JSON.stringify({ ok: true, version: EXTENSION_VERSION, os: 'darwin', arch: 'arm64', berthHome: '/tmp/fake-berth', checks: [] }), stderr: '' }
        }
        if (args[0] === 'queue' && args[1] === 'force') {
          return {
            exitCode: 0,
            stdout: JSON.stringify({ ok: true, action: 'force', id: 56, label: 'api: build', granted: true, alreadyRunning: true, message: '' }),
            stderr: ''
          }
        }
        if (args[0] === 'queue' && args[1] === 'bump') {
          return {
            exitCode: 0,
            stdout: JSON.stringify({ ok: true, action: 'bump', id: 56, label: 'api: build', granted: true, alreadyRunning: true, message: 'job "api: build" [id:56] is already running (started 2s ago)' }),
            stderr: ''
          }
        }
        return { exitCode: 0, stdout: '{}', stderr: '' }
      }
    })

    try {
      await controller.refresh(true)
      const pollsBeforePick = statusPolls
      host.confirmAnswer = true
      const forceRes = await controller.forceWaiterInteractive()
      assert.ok(statusPolls > pollsBeforePick, 'pickQueuedWaiter should refresh status before opening QuickPick')
      assert.equal(forceRes?.ok, true)
      assert.match(forceRes?.message ?? '', /already running/i)
      assert.doesNotMatch(forceRes?.message ?? '', /Force-started/i)

      const bumpRes = await controller.bumpWaiter(56)
      assert.equal(bumpRes.ok, true)
      assert.match(bumpRes.message, /already running/i)
      assert.equal(host.errors.length, 0)
      assert.ok(calls.some((c) => c[0] === 'stats' && c[1] === '--json' && c[2] === '--limit' && c[3] === '200'))
    } finally {
      controller.dispose()
    }
  })

  it('uses informational notice for already-finished ok queue overrides and error for failed/canceled jobs', async () => {
    const host = createMockHost({ binaryPath: '/fake/bin/berth', berthHome: '/tmp/fake-berth' })
    const controller = new BerthController(host.adapter, {
      platform: 'darwin',
      arch: 'arm64',
      env: {},
      homedir: () => '/Users/demo',
      now: () => 1700000000000,
      isExecutable: (p) => p === '/fake/bin/berth',
      disablePolling: true,
      exec: async (_bin, args) => {
        if (args[0] === 'version') return { exitCode: 0, stdout: JSON.stringify({ version: EXTENSION_VERSION }), stderr: '' }
        if (args[0] === 'status') {
          return {
            exitCode: 0,
            stdout: JSON.stringify({
              daemonVersion: EXTENSION_VERSION,
              mode: 'daemon',
              policy: 'learned',
              budgetMB: 4403,
              heldMB: 0,
              remainingMB: 4403,
              minFreePct: 25,
              settleSec: 30,
              memory: { freePct: 50, pressure: 'normal', totalBytes: 17179869184, freeSource: 'memory_pressure', pressureSource: 'sysctl' },
              running: [],
              leases: [],
              waiting: []
            }),
            stderr: ''
          }
        }
        if (args[0] === 'stats') {
          return {
            exitCode: 0,
            stdout: JSON.stringify({
              policy: 'learned',
              minSamples: 3,
              p90SafetyMargin: 1.1,
              learnedTotalCount: 350,
              learned: [],
              telemetry: { totalRuns: 0, learnedRuns: 0, staticRuns: 0, coveragePct: 0, avgErrorMB: 0, totalWaitMs: 0, criticalExcursions: 0, recent: [] },
              shadow: { totalRuns: 0, coveragePct: 0, wouldWaitCount: 0, recent: [] }
            }),
            stderr: ''
          }
        }
        if (args[0] === 'doctor') {
          return { exitCode: 0, stdout: JSON.stringify({ ok: true, version: EXTENSION_VERSION, os: 'darwin', arch: 'arm64', berthHome: '/tmp/fake-berth', checks: [] }), stderr: '' }
        }
        if (args[0] === 'queue' && args[3] === '11') {
          return {
            exitCode: 1,
            stdout: JSON.stringify({
              ok: false,
              action: 'bump',
              id: 11,
              label: 'api: unit',
              alreadyFinished: true,
              terminalState: 'completed',
              outcome: 'ok',
              message: 'job "api: unit" [id:11] already finished (ok, 2s ago)'
            }),
            stderr: 'berth queue bump: job "api: unit" [id:11] already finished (ok, 2s ago)\n'
          }
        }
        if (args[0] === 'queue' && args[3] === '12') {
          return {
            exitCode: 1,
            stdout: JSON.stringify({
              ok: false,
              action: 'bump',
              id: 12,
              label: 'api: broken',
              alreadyFinished: true,
              terminalState: 'completed',
              outcome: 'failed',
              message: 'job "api: broken" [id:12] already finished (failed, 2s ago)'
            }),
            stderr: 'berth queue bump: job "api: broken" [id:12] already finished (failed, 2s ago)\n'
          }
        }
        return { exitCode: 0, stdout: '{}', stderr: '' }
      }
    })

    try {
      await controller.refresh(true)
      const okFinished = await controller.bumpWaiter(11)
      assert.equal(okFinished.ok, false)
      assert.equal(okFinished.tone, 'neutral')
      assert.equal(host.errors.length, 0)
      assert.equal(host.infos.length, 1)
      assert.match(host.infos[0], /already finished \(ok/)

      const failedFinished = await controller.bumpWaiter(12)
      assert.equal(failedFinished.ok, false)
      assert.equal(failedFinished.tone, 'danger')
      assert.equal(host.errors.length, 1)
      assert.match(host.errors[0], /failed/)
    } finally {
      controller.dispose()
    }
  })

  it('propagates BERTH_HOME and GUI PATH fallbacks on macOS/Linux when shell PATH is minimal', () => {
    const { berthHome, env } = buildExecEnv({
      env: { PATH: '/usr/bin:/bin', GOPATH: '/work/gopath' },
      platform: 'darwin',
      homedir: () => '/Users/demo'
    })

    assert.equal(berthHome, '/Users/demo/Library/Application Support/berth')
    assert.equal(env.BERTH_HOME, '/Users/demo/Library/Application Support/berth')
    assert.equal(env.HOME, '/Users/demo')

    const parts = (env.PATH ?? '').split(path.delimiter)
    assert.ok(parts.includes('/Users/demo/Library/Application Support/berth/bin'))
    assert.ok(parts.includes('/Users/demo/.local/bin'))
    assert.ok(parts.includes('/opt/homebrew/bin'))
    assert.ok(parts.includes('/usr/local/bin'))
    assert.ok(parts.includes('/home/linuxbrew/.linuxbrew/bin'))
    assert.ok(parts.includes('/work/gopath/bin'))
    assert.ok(parts.includes('/Users/demo/go/bin'))
  })

  it('falls back to stats --json when legacy binary rejects --limit and resets capability cache on binary path or version upgrade', async () => {
    let activeBinaryPath = '/legacy/bin/berth'
    let binaryVersion = '0.1.4'
    let doctorVersion = '0.1.4'
    const statsCalls: Array<{ bin: string; args: string[] }> = []

    const legacyLearned = Array.from({ length: 240 }, (_, i) => ({
      key: `k-${i}`,
      display: `repo · cmd-${i}`,
      label: `cmd-${i}`,
      sampleCount: 250 - i,
      estimateMB: 1024,
      estimateSource: 'learned-p90',
      lastPeakMB: 900
    }))

    const host = createMockHost({ berthHome: '/tmp/fake-berth' })
    Object.assign(host.adapter, {
      getConfig: () => ({
        binaryPath: activeBinaryPath,
        berthHome: '/tmp/fake-berth',
        pollIntervalMs: 5000
      })
    })

    const controller = new BerthController(host.adapter, {
      platform: 'darwin',
      arch: 'arm64',
      env: {},
      homedir: () => '/Users/demo',
      now: () => 1700000000000,
      isExecutable: (p) => p === activeBinaryPath,
      disablePolling: true,
      exec: async (bin, args) => {
        if (args[0] === 'version') {
          return { exitCode: 0, stdout: JSON.stringify({ version: binaryVersion }), stderr: '' }
        }
        if (args[0] === 'status') {
          return {
            exitCode: 0,
            stdout: JSON.stringify({
              daemonVersion: doctorVersion,
              mode: 'daemon',
              policy: 'learned',
              budgetMB: 4096,
              heldMB: 0,
              remainingMB: 4096,
              minFreePct: 25,
              settleSec: 30,
              memory: {
                freePct: 55,
                pressure: 'normal',
                totalBytes: 17179869184,
                freeSource: 'memory_pressure',
                pressureSource: 'sysctl'
              },
              running: [],
              leases: [],
              waiting: []
            }),
            stderr: ''
          }
        }
        if (args[0] === 'stats') {
          statsCalls.push({ bin, args: [...args] })
          if (args.includes('--limit') && binaryVersion === '0.1.4') {
            return {
              exitCode: 2,
              stdout: '',
              stderr: 'berth stats: unexpected argument "--limit"\n'
            }
          }
          return {
            exitCode: 0,
            stdout: JSON.stringify({
              policy: 'learned',
              minSamples: 3,
              p90SafetyMargin: 1.1,
              learnedTotalCount: args.includes('--limit') ? 240 : undefined,
              learned: args.includes('--limit') ? legacyLearned.slice(0, 200) : legacyLearned,
              telemetry: {
                totalRuns: 2,
                learnedRuns: 2,
                staticRuns: 0,
                coveragePct: 100,
                avgErrorMB: 20,
                totalWaitMs: 0,
                criticalExcursions: 0,
                recent: []
              },
              shadow: { totalRuns: 0, coveragePct: 0, wouldWaitCount: 0, recent: [] }
            }),
            stderr: ''
          }
        }
        if (args[0] === 'doctor') {
          return {
            exitCode: 0,
            stdout: JSON.stringify({
              ok: true,
              version: doctorVersion,
              os: 'darwin',
              arch: 'arm64',
              berthHome: '/tmp/fake-berth',
              checks: []
            }),
            stderr: ''
          }
        }
        return { exitCode: 0, stdout: '{}', stderr: '' }
      }
    })

    try {
      // 1. First refresh detects unknown --limit on v0.1.4 and immediately retries ['stats', '--json'].
      const first = await controller.refresh(true)
      assert.deepEqual(statsCalls, [
        { bin: '/legacy/bin/berth', args: ['stats', '--json', '--limit', '200'] },
        { bin: '/legacy/bin/berth', args: ['stats', '--json'] }
      ])
      assert.equal(first.stats?.learnedTotalCount, 240)
      assert.equal(first.stats?.learned.length, 200)

      // 2. Second refresh on same binary + version uses cache and skips --limit directly.
      statsCalls.length = 0
      await controller.refresh(false)
      assert.deepEqual(statsCalls, [{ bin: '/legacy/bin/berth', args: ['stats', '--json'] }])

      // 3. Doctor/daemon version upgrade resets cache for subsequent refresh.
      statsCalls.length = 0
      doctorVersion = '0.1.5'
      await controller.refresh(true)
      // During this refresh inspectBinary still saw 0.1.4, doctor returned 0.1.5 -> resets cache;
      // upgrading binaryVersion / binaryPath re-enables --limit 200 immediately.
      statsCalls.length = 0
      binaryVersion = '0.1.5'
      activeBinaryPath = '/upgraded/bin/berth'
      controller.onConfigChanged()
      await controller.refresh(true)
      assert.ok(
        statsCalls.some(
          (c) =>
            c.bin === '/upgraded/bin/berth' &&
            c.args[0] === 'stats' &&
            c.args[1] === '--json' &&
            c.args[2] === '--limit' &&
            c.args[3] === '200'
        )
      )
    } finally {
      controller.dispose()
    }
  })
})

describe('Berth CLI E2E integration (isolated BERTH_HOME)', () => {
  const defaultDeps = createDefaultCliDeps()

  it('refreshes status, stats, and doctor against real berth binary in an isolated temp dir', async (t) => {
    const tmpBerthHome = await mkdtemp(path.join(os.tmpdir(), 'berth-vscode-e2e-'))
    let berthBin: string | null = process.env.BERTH_E2E_BIN?.trim() || null

    if (!berthBin) {
      const repoRoot = [process.cwd(), path.resolve(process.cwd(), '..', '..')].find((d) =>
        existsSync(path.join(d, 'go.mod'))
      )
      if (repoRoot) {
        try {
          const binDir = path.join(tmpBerthHome, 'bin')
          await mkdir(binDir, { recursive: true })
          const outBin = path.join(binDir, 'berth')
          execFileSync(
            'go',
            [
              'build',
              '-trimpath',
              '-ldflags',
              `-s -w -X github.com/xrchitron/berth/internal/version.Version=${EXTENSION_VERSION}`,
              '-o',
              outBin,
              './cmd/berth'
            ],
            { cwd: repoRoot, env: { ...process.env, CGO_ENABLED: '0' }, stdio: 'ignore' }
          )
          berthBin = outBin
        } catch {
          // Fall back to pre-installed binary when Go toolchain is unavailable (e.g. Node-only CI).
        }
      }
      if (!berthBin) {
        berthBin = findBerthBinary(defaultDeps)
      }
    }

    if (!berthBin) {
      await rm(tmpBerthHome, { recursive: true, force: true })
      t.skip('berth binary not installed in this environment')
      return
    }

    const host = createMockHost({ binaryPath: berthBin, berthHome: tmpBerthHome })
    const controller = new BerthController(host.adapter, {
      env: { ...process.env, BERTH_HOME: tmpBerthHome, BERTH_NO_DAEMON: '1' },
      disablePolling: true
    })

    try {
      const state = await controller.refresh(true)
      assert.equal(state.binary.status, 'ready')
      assert.ok(state.status, 'expected parsed StatusResponse from real berth CLI')
      assert.equal(state.status.mode, 'fallback')
      assert.ok(state.status.budgetMB > 0)
      assert.ok(state.stats, 'expected parsed StatsResponse from real berth CLI')
      assert.ok(state.doctor, 'expected parsed DoctorResponse from real berth CLI')
      assert.ok(state.doctor.checks.length > 0)
      assert.match(state.statusBar.text, /^\$\(pulse\) Berth/)

      const resetRes = await controller.resetStatsWithConfirm()
      assert.ok(resetRes?.ok, `expected resetStats to succeed, got: ${resetRes?.message}`)
    } finally {
      controller.dispose()
      await rm(tmpBerthHome, { recursive: true, force: true })
    }
  })
})
