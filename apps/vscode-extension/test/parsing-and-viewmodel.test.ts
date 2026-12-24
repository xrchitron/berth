import * as assert from 'node:assert/strict'
import { describe, it } from 'node:test'
import { parseDoctorJson, parseSetupJson, parseStatsJson, parseStatusJson } from '../src/cli'
import {
  compareVersions,
  deriveStatusBar,
  formatDurationShort,
  formatGB,
  type BerthViewState,
  type BinaryState,
  type StatusResponse
} from '../src/types'
import { buildPanelViewModel } from '../src/viewModel'

function readyBinary(): BinaryState {
  return {
    status: 'ready',
    path: '/usr/local/bin/berth',
    version: '0.1.0',
    expectedVersion: '0.1.0',
    platform: 'darwin',
    arch: 'arm64',
    berthHome: '/tmp/berth-home'
  }
}

function sampleStatus(overrides: Partial<StatusResponse> = {}): StatusResponse {
  return {
    daemonVersion: '0.1.0',
    mode: 'daemon',
    policy: 'learned',
    budgetMB: 4403,
    heldMB: 0,
    remainingMB: 4403,
    minFreePct: 25,
    settleSec: 30,
    memory: {
      freePct: 46,
      pressure: 'normal',
      totalBytes: 17179869184,
      freeSource: 'memory_pressure',
      pressureSource: 'sysctl'
    },
    running: [],
    leases: [],
    waiting: [],
    ...overrides
  }
}

describe('CLI JSON parsers', () => {
  it('normalizes missing or null arrays in berth status JSON', () => {
    const raw = JSON.stringify({
      daemonVersion: '0.1.0',
      mode: 'fallback',
      policy: 'learned',
      budgetMB: 4096,
      heldMB: 1024,
      remainingMB: 3072,
      minFreePct: 25,
      settleSec: 30,
      memory: {
        freePct: 42,
        pressure: 'normal',
        totalBytes: 17179869184,
        freeSource: 'memory_pressure',
        pressureSource: 'sysctl'
      },
      running: null,
      leases: null,
      waiting: null
    })

    const parsed = parseStatusJson(raw)
    assert.ok(parsed)
    assert.deepEqual(parsed.running, [])
    assert.deepEqual(parsed.leases, [])
    assert.deepEqual(parsed.waiting, [])
    assert.equal(parsed.memory.freePct, 42)
    assert.equal(parsed.cpuPct, null)
  })

  it('parses cpuPct, cpus, and maxCpuPct from status JSON', () => {
    const raw = JSON.stringify({
      daemonVersion: '0.1.0',
      mode: 'daemon',
      policy: 'learned',
      budgetMB: 4403,
      heldMB: 0,
      remainingMB: 4403,
      minFreePct: 25,
      settleSec: 30,
      maxCpuPct: 90,
      cpuPct: 37,
      cpus: 10,
      memory: {
        freePct: 52,
        pressure: 'normal',
        totalBytes: 17179869184,
        freeSource: 'memory_pressure',
        pressureSource: 'sysctl',
        cpuPct: 37,
        cpus: 10,
        cpuSupported: true
      },
      running: [],
      leases: [],
      waiting: []
    })
    const parsed = parseStatusJson(raw)
    assert.ok(parsed)
    assert.equal(parsed.cpuPct, 37)
    assert.equal(parsed.cpus, 10)
    assert.equal(parsed.maxCpuPct, 90)
  })

  it('rejects malformed or incomplete status JSON', () => {
    assert.equal(parseStatusJson('not json'), null)
    assert.equal(parseStatusJson('{}'), null)
  })

  it('parses stats JSON with learned P90, telemetry, and shadow summaries', () => {
    const raw = JSON.stringify({
      policy: 'learned',
      minSamples: 3,
      p90SafetyMargin: 1.1,
      learnedTotalCount: 412,
      learned: [
        {
          key: 'k1',
          display: 'berth · go test ./...',
          label: 'go test',
          sampleCount: 5,
          estimateMB: 1024,
          estimateSource: 'learned-p90',
          lastPeakMB: 912
        }
      ],
      telemetry: {
        totalRuns: 4,
        learnedRuns: 3,
        staticRuns: 1,
        coveragePct: 95.5,
        avgErrorMB: 42,
        totalWaitMs: 6000,
        criticalExcursions: 0,
        recent: null
      },
      shadow: {
        totalRuns: 0,
        coveragePct: 0,
        wouldWaitCount: 0,
        recent: null
      }
    })

    const parsed = parseStatsJson(raw)
    assert.ok(parsed)
    assert.equal(parsed.learned.length, 1)
    assert.equal(parsed.learnedTotalCount, 412)
    assert.deepEqual(parsed.telemetry.recent, [])
    assert.deepEqual(parsed.shadow.recent, [])
  })

  it('parses doctor and setup JSON responses', () => {
    const doctor = parseDoctorJson(
      JSON.stringify({
        ok: true,
        version: '0.1.0',
        os: 'darwin',
        arch: 'arm64',
        berthHome: '/tmp/berth',
        checks: [{ id: 'hook.claude', status: 'ok', installed: true, summary: 'installed' }]
      })
    )
    assert.ok(doctor)
    assert.equal(doctor.checks[0].id, 'hook.claude')

    const setup = parseSetupJson(
      JSON.stringify({
        ok: true,
        action: 'install',
        dryRun: false,
        binaryPath: '/usr/local/bin/berth',
        agents: [
          {
            agent: 'claude',
            hookInstalled: true,
            skillInstalled: true,
            configPath: '/home/dev/.claude/settings.json',
            note: ''
          }
        ]
      })
    )
    assert.ok(setup)
    assert.equal(setup.agents.length, 1)
  })
})

describe('deriveStatusBar and formatting helpers', () => {
  it('shows free percentage when idle and includes CPU % in tooltip', () => {
    const snap = deriveStatusBar(readyBinary(), sampleStatus({ cpuPct: 24, cpus: 10, maxCpuPct: 90 }), null)
    assert.equal(snap.text, '$(pulse) Berth · 46% free')
    assert.equal(snap.severity, 'normal')
    assert.match(snap.tooltip, /CPU 24%/)
  })

  it('shows held budget and run count when jobs are running', () => {
    const snap = deriveStatusBar(
      readyBinary(),
      sampleStatus({
        heldMB: 2150,
        remainingMB: 2253,
        running: [
          {
            id: 1,
            label: 'go test',
            estimateMB: 2150,
            since: '2026-01-01T00:00:00Z',
            elapsedSec: 12
          }
        ]
      }),
      null
    )
    assert.equal(snap.text, '$(pulse) Berth 2.1/4.3 GB · 1 run')
    assert.equal(snap.severity, 'normal')
  })

  it('shows free percentage and lease count when only non-blocking stack leases are active', () => {
    const snap = deriveStatusBar(
      readyBinary(),
      sampleStatus({
        heldMB: 0,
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
        ]
      }),
      null
    )
    assert.equal(snap.text, '$(pulse) Berth · 46% free · 1 lease')
    assert.equal(snap.severity, 'normal')
    assert.match(snap.tooltip, /non-blocking/)
  })

  it('uses warning severity when jobs are waiting in queue', () => {
    const snap = deriveStatusBar(
      readyBinary(),
      sampleStatus({
        waiting: [
          {
            position: 1,
            label: 'npm test',
            priority: 'interactive',
            estimateMB: 1024,
            queuedAt: '2026-01-01T00:00:00Z',
            reason: 'budget full'
          },
          {
            position: 2,
            label: 'playwright',
            priority: 'background',
            estimateMB: 2048,
            queuedAt: '2026-01-01T00:00:01Z',
            reason: 'budget full'
          }
        ]
      }),
      null
    )
    assert.equal(snap.text, '$(warning) Berth · 2 waiting')
    assert.equal(snap.severity, 'warning')
  })

  it('uses error severity when pressure is critical or binary is missing', () => {
    const critical = deriveStatusBar(
      readyBinary(),
      sampleStatus({
        memory: {
          freePct: 8,
          pressure: 'critical',
          totalBytes: 17179869184,
          freeSource: 'memory_pressure',
          pressureSource: 'sysctl'
        }
      }),
      null
    )
    assert.equal(critical.text, '$(error) Berth · critical')
    assert.equal(critical.severity, 'error')

    const missing = deriveStatusBar({ ...readyBinary(), status: 'missing', path: null, version: null }, null, null)
    assert.equal(missing.text, '$(warning) Berth · setup needed')
    assert.equal(missing.severity, 'error')
  })

  it('compares semver strings and treats dev builds as up to date', () => {
    assert.equal(compareVersions('0.0.9', '0.1.0'), -1)
    assert.equal(compareVersions('v0.1.0', '0.1.0'), 0)
    assert.equal(compareVersions('0.2.0', '0.1.0'), 1)
    assert.equal(compareVersions('dev-abc1234', '0.1.0'), 0)
    assert.equal(formatGB(2048), '2.0')
    assert.equal(formatDurationShort(3665), '1h 1m')
  })
})

describe('buildPanelViewModel', () => {
  it('sorts learned rows and detects shadow telemetry mode', () => {
    const state: BerthViewState = {
      binary: readyBinary(),
      status: sampleStatus(),
      stats: {
        policy: 'learned',
        minSamples: 3,
        p90SafetyMargin: 1.1,
        learned: [
          {
            key: 'a',
            display: 'repo-a · jest',
            label: 'jest',
            sampleCount: 2,
            estimateMB: 2048,
            estimateSource: 'class',
            lastPeakMB: 1500
          },
          {
            key: 'b',
            display: 'repo-b · go test',
            label: 'go test',
            sampleCount: 7,
            estimateMB: 512,
            estimateSource: 'learned-p90',
            lastPeakMB: 450
          }
        ],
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
        shadow: {
          totalRuns: 3,
          coveragePct: 100,
          wouldWaitCount: 1,
          avgSavedWeightMB: 512,
          criticalExcursions: 0,
          recent: [
            {
              timestamp: '2026-01-01T00:00:00Z',
              label: 'shadow-run',
              key: 'k',
              heavyRunWeightMB: 2048,
              heavyRunWaitMs: 0,
              berthEstimateMB: 1024,
              berthEstimateSource: 'learned-p90',
              berthWouldAdmit: true,
              peakMB: 900,
              durationMs: 3000,
              outcome: 'ok'
            }
          ]
        }
      },
      doctor: {
        ok: true,
        version: '0.1.0',
        os: 'darwin',
        arch: 'arm64',
        berthHome: '/tmp/berth-home',
        checks: [
          { id: 'hook.claude', status: 'ok', installed: true, summary: 'installed' },
          { id: 'hook.codex', status: 'warn', installed: false, summary: 'not installed' },
          { id: 'hook.agy', status: 'ok', installed: true, summary: 'installed' }
        ]
      },
      statusBar: { text: '$(pulse) Berth · 46% free', severity: 'normal', tooltip: 'Idle' },
      lastUpdatedAt: Date.parse('2026-01-01T00:01:00Z'),
      error: null
    }

    const vm = buildPanelViewModel(state, { column: 'samples', direction: 'desc' })
    assert.equal(vm.telemetryMode, 'shadow')
    assert.equal(vm.learnedRows[0].command, 'repo-b · go test')
    assert.equal(vm.learnedRows[0].source, 'P90')
    assert.equal(vm.learnedRows[1].source, 'class')
    assert.equal(vm.anyHookInstalled, true)
    assert.equal(vm.doctorWarnings.length, 1)
  })

  it('maps waiter id, promoted, canBump, and forced fields in panel view model', () => {
    const state: BerthViewState = {
      binary: readyBinary(),
      status: sampleStatus({
        running: [
          {
            id: 1,
            label: 'run-forced',
            estimateMB: 1024,
            since: '2026-01-01T00:00:00Z',
            elapsedSec: 5,
            forced: true,
            nonBlocking: true
          }
        ],
        leases: [
          {
            id: 2,
            label: 'lease-forced',
            weightMB: 0,
            since: '2026-01-01T00:00:00Z',
            expiresAt: '2026-01-01T01:00:00Z',
            heldSec: 10,
            expiresInSec: 3590,
            forced: true,
            nonBlocking: true
          }
        ],
        waiting: [
          { id: 10, position: 1, label: 'head-promoted', priority: 'background', promoted: true, estimateMB: 1024, queuedAt: '2026-01-01T00:00:00Z', reason: 'budget' },
          { id: 11, position: 2, label: 'tail', priority: 'background', promoted: false, estimateMB: 1024, queuedAt: '2026-01-01T00:00:01Z', reason: 'behind #1' }
        ]
      }),
      stats: null,
      doctor: null,
      statusBar: { text: '$(warning) Berth · 2 waiting', severity: 'warning', tooltip: '2 waiting' },
      lastUpdatedAt: Date.parse('2026-01-01T00:01:00Z'),
      error: null
    }
    const vm = buildPanelViewModel(state)
    assert.equal(vm.running[0].forced, true)
    assert.equal(vm.running[0].nonBlocking, true)
    assert.equal(vm.leases[0].forced, true)
    assert.equal(vm.leases[0].nonBlocking, true)
    assert.equal(vm.waiting[0].id, 10)
    assert.equal(vm.waiting[0].promoted, true)
    assert.equal(vm.waiting[0].canBump, false)
    assert.equal(vm.waiting[1].id, 11)
    assert.equal(vm.waiting[1].canBump, true)
  })

  it('clamps budgetPct within [0, 100] when heldMB exceeds contracted budget or is negative', () => {
    const overHeld: BerthViewState = {
      binary: readyBinary(),
      status: sampleStatus({ budgetMB: 2048, heldMB: 4096, remainingMB: 0 }),
      stats: null,
      doctor: null,
      statusBar: { text: 'Berth', severity: 'normal', tooltip: '' },
      lastUpdatedAt: Date.parse('2026-01-01T00:01:00Z'),
      error: null
    }
    assert.equal(buildPanelViewModel(overHeld).budgetPct, 100)

    const negHeld: BerthViewState = {
      ...overHeld,
      status: sampleStatus({ budgetMB: 4096, heldMB: -512, remainingMB: 4096 })
    }
    assert.equal(buildPanelViewModel(negHeld).budgetPct, 0)
  })

  it('keeps 100% CPU purely informational without error tone or over-limit flag', () => {
    const hot: BerthViewState = {
      binary: readyBinary(),
      status: sampleStatus({ cpuPct: 100, cpus: 8, maxCpuPct: 90 }),
      stats: null,
      doctor: null,
      statusBar: { text: 'Berth', severity: 'normal', tooltip: '' },
      lastUpdatedAt: Date.parse('2026-01-01T00:01:00Z'),
      error: null
    }
    const vm = buildPanelViewModel(hot)
    assert.equal(vm.cpuPct, 100)
    assert.equal(vm.cpuSummary, 'CPU 100% · 8 cores (info)')
    assert.equal(vm.cpuOverLimit, false)
    assert.equal(vm.cpuTone, 'neutral')
  })
})
