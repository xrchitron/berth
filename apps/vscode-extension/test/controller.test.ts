import * as assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { existsSync } from 'node:fs'
import { mkdir, mkdtemp, rm } from 'node:fs/promises'
import * as os from 'node:os'
import * as path from 'node:path'
import { describe, it } from 'node:test'
import { buildExecEnv, createDefaultCliDeps, findBerthBinary } from '../src/cli'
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
      confirmModal: async () => rec.confirmAnswer,
      pickLease: async (items: readonly QuickPickItemLike[]) => {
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
              heldMB: 1024,
              remainingMB: 3072,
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
                  weightMB: 1024,
                  since: '2026-01-01T00:00:00Z',
                  expiresAt: '2026-01-01T00:30:00Z',
                  heldSec: 30,
                  expiresInSec: 1770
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
      assert.equal(host.statusBars.at(-1)?.text, '$(pulse) Berth 1.0/4.0 GB · 1 lease')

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
