import { assert, describe, test } from 'orca/testing'
import {
  makeBusyQueueState,
  makeIdleHealthyState,
  makeSetupNeededState,
  makeShadowEvaluationState
} from './fixtures'
import { compareVersions, deriveStatusBar, formatDurationShort, formatGB } from './status'
import { buildLearnedItems, buildPanelViewModel, sanitizeLabel, sortLearnedStats } from './view'

describe('status formatting & statusBar derivation', () => {
  test('formats megabytes to one-decimal gigabytes', () => {
    assert.equal(formatGB(4403), '4.3')
    assert.equal(formatGB(512), '0.5')
    assert.equal(formatGB(0), '0.0')
  })

  test('formats durations into compact human labels', () => {
    assert.equal(formatDurationShort(42), '42s')
    assert.equal(formatDurationShort(125), '2m 5s')
    assert.equal(formatDurationShort(6120), '1h 42m')
  })

  test('compares semver versions and treats local dev builds as up to date', () => {
    assert.equal(compareVersions('0.0.9', '0.1.0'), -1)
    assert.equal(compareVersions('v0.1.0', '0.1.0'), 0)
    assert.equal(compareVersions('0.2.0', '0.1.0'), 1)
    assert.equal(compareVersions('dev-abc1234', '0.1.0'), 0)
    assert.equal(compareVersions(null, '0.1.0'), -1)
  })

  test('shows free memory percent in neutral tone and includes CPU % in tooltip when idle and healthy', () => {
    const idle = makeIdleHealthyState()
    assert.equal(idle.statusBar.text, 'Berth · 54% free')
    assert.equal(idle.statusBar.tone, 'neutral')
    assert.match(idle.statusBar.tooltip, /CPU 24%/)
  })

  test('shows waiting count in warning tone when jobs are queued', () => {
    const busy = makeBusyQueueState()
    assert.equal(busy.statusBar.text, 'Berth · 2 waiting')
    assert.equal(busy.statusBar.tone, 'warning')
  })

  test('shows held/budget and running count when running without queue', () => {
    const busy = makeBusyQueueState()
    const runningOnly = { ...busy.status!, waiting: [] }
    const bar = deriveStatusBar(busy.binary, runningOnly, null)
    assert.equal(bar.text, 'Berth 3.2/4.3 GB · 1 running')
    assert.equal(bar.tone, 'neutral')
  })

  test('shows critical pressure in danger tone even when queue is empty', () => {
    const idle = makeIdleHealthyState()
    const criticalStatus = {
      ...idle.status!,
      memory: { ...idle.status!.memory, freePct: 6, pressure: 'critical' as const }
    }
    const bar = deriveStatusBar(idle.binary, criticalStatus, null)
    assert.equal(bar.text, 'Berth · critical')
    assert.equal(bar.tone, 'danger')
  })

  test('shows setup needed in warning tone when binary is missing', () => {
    const setup = makeSetupNeededState()
    assert.equal(setup.statusBar.text, 'Berth · setup needed')
    assert.equal(setup.statusBar.tone, 'warning')
  })

  test('shows free memory percent and lease count when only non-blocking stack leases are active', () => {
    const idle = makeIdleHealthyState()
    const leaseOnly = {
      ...idle.status!,
      heldMB: 0,
      leases: [
        {
          id: 9,
          label: 'local-compose-stack',
          source: 'codex',
          weightMB: 0,
          since: new Date().toISOString(),
          expiresAt: new Date(Date.now() + 600_000).toISOString(),
          heldSec: 12,
          expiresInSec: 588,
          nonBlocking: true
        }
      ]
    }
    const bar = deriveStatusBar(idle.binary, leaseOnly, null)
    assert.equal(bar.text, 'Berth · 54% free · 1 lease')
    assert.equal(bar.tone, 'neutral')
    assert.match(bar.tooltip, /non-blocking/)
  })

  test('ignores shadow-only leases when deriving idle status bar text', () => {
    const idle = makeIdleHealthyState()
    const withShadowLease = {
      ...idle.status!,
      heldMB: 0,
      leases: [
        {
          id: 7,
          label: 'shadow-compose-stack',
          source: 'codex',
          weightMB: 1536,
          since: new Date().toISOString(),
          expiresAt: new Date(Date.now() + 600_000).toISOString(),
          heldSec: 12,
          expiresInSec: 588,
          shadow: true
        }
      ]
    }
    const bar = deriveStatusBar(idle.binary, withShadowLease, null)
    assert.equal(bar.text, 'Berth · 54% free')
    assert.equal(bar.tone, 'neutral')
  })
})

describe('buildPanelViewModel', () => {
  test('maps busy queue, leases, running jobs, and learned weight items', () => {
    const vm = buildPanelViewModel(makeBusyQueueState())
    assert.equal(vm.pressureTone, 'success')
    assert.equal(vm.budgetPct, 74)
    assert.equal(vm.ramUsedPct, 62)
    assert.equal(vm.cpuPct, 68)
    assert.equal(vm.cpuSummary, 'CPU 68% · 10 cores (info)')
    assert.equal(vm.cpuOverLimit, false)
    assert.equal(vm.cpuTone, 'neutral')
    assert.equal(vm.running.length, 1)
    assert.equal(vm.running[0].liveGB, '1.4')
    assert.equal(vm.running[0].estimateSource, 'P90')
    assert.equal(vm.leases.length, 1)
    assert.equal(vm.leases[0].label, 'local-compose-stack')
    assert.equal(vm.waiting.length, 2)
    assert.equal(vm.waiting[0].priorityTone, 'accent')
    assert.equal(vm.learnedItems.length, 4)
    assert.equal(vm.learnedItems[0].command, 'acme-api · npx jest')
    assert.equal(vm.learnedItems[0].source, 'P90')
    assert.equal(vm.learnedItems[3].source, 'class')
  })

  test('sorts learned weights by estimate ascending and descending', () => {
    const learned = makeBusyQueueState().stats!.learned
    const asc = sortLearnedStats(learned, 'estimate', 'asc')
    assert.equal(asc[0].display, 'acme-web · npx playwright test')
    const desc = sortLearnedStats(learned, 'estimate', 'desc')
    assert.equal(desc[0].display, 'acme-web · pnpm build')
  })

  test('switches telemetry summary to shadow mode when only shadow runs exist', () => {
    const vm = buildPanelViewModel(makeShadowEvaluationState())
    assert.equal(vm.telemetryMode, 'shadow')
    assert.equal(vm.telemetryItems[0].value, 'Shadow (counterfactual)')
    assert.equal(vm.recentComparisons.length, 3)
    assert.equal(vm.recentComparisons[0].label, 'acme-api: unit tests')
  })

  test('collects doctor warnings and marks install required when binary is missing', () => {
    const vm = buildPanelViewModel(makeSetupNeededState())
    assert.equal(vm.needsInstall, true)
    assert.equal(vm.canSetupHooks, false)
    assert.ok(vm.doctorWarnings.length >= 4)
  })

  test('maps explicit-gb estimate source and shadow summary excursions and saved weight', () => {
    const base = makeShadowEvaluationState()
    const state = {
      ...base,
      status: {
        ...base.status!,
        running: [
          {
            id: 99,
            label: 'manual-override',
            estimateMB: 3072,
            estimateSource: 'explicit-gb',
            since: new Date().toISOString(),
            elapsedSec: 5
          }
        ]
      },
      stats: {
        ...base.stats!,
        shadow: {
          ...base.stats!.shadow,
          avgSavedWeightMB: 819,
          criticalExcursions: 2,
          recent: [
            {
              ...base.stats!.shadow.recent[0],
              pressureAtEnd: 'critical'
            }
          ]
        }
      }
    }

    const vm = buildPanelViewModel(state)
    assert.equal(vm.running[0].estimateSource, 'explicit')

    const deltaItem = vm.telemetryItems.find((i) => i.label === 'Avg weight delta vs static')
    assert.equal(deltaItem?.value, '-819 MB')

    const critItem = vm.telemetryItems.find((i) => i.label === 'Critical pressure events')
    assert.equal(critItem?.value, 2)
    assert.equal(critItem?.tone, 'danger')
    assert.equal(vm.recentComparisons[0].tone, 'danger')
  })

  test('handles legacy status JSON without cpuPct as null and keeps 100% CPU purely informational', () => {
    const idle = makeIdleHealthyState()
    const legacy = {
      ...idle,
      status: {
        ...idle.status!,
        cpuPct: undefined,
        cpus: undefined,
        maxCpuPct: undefined,
        memory: {
          freePct: 54,
          pressure: 'normal' as const,
          totalBytes: 17179869184,
          freeSource: 'memory_pressure',
          pressureSource: 'sysctl'
        }
      }
    }
    const legacyVm = buildPanelViewModel(legacy)
    assert.equal(legacyVm.cpuPct, null)
    assert.equal(legacyVm.cpuSummary, null)
    assert.equal(legacyVm.cpuOverLimit, false)
    assert.equal(legacyVm.cpuTone, 'neutral')

    const overloaded = {
      ...idle,
      status: { ...idle.status!, cpuPct: 100, cpus: 10, maxCpuPct: 90 }
    }
    const hotVm = buildPanelViewModel(overloaded)
    assert.equal(hotVm.cpuPct, 100)
    assert.equal(hotVm.cpuSummary, 'CPU 100% · 10 cores (info)')
    assert.equal(hotVm.cpuOverLimit, false)
    assert.equal(hotVm.cpuTone, 'neutral')
  })

  test('normalizes multi-line command labels, preserves surrogate pairs, and generates unique bounded keys', () => {
    const emojiBoundary = `${'a'.repeat(18)}🚀extra`
    const truncated = sanitizeLabel(emojiBoundary, 20)
    assert.equal(truncated, `${'a'.repeat(18)}…`)

    const longA = `sh -c\n  ${'go test ./... && '.repeat(120)}echo alpha`
    const longB = `sh -c\n  ${'go test ./... && '.repeat(120)}echo beta`
    const items = buildLearnedItems(
      [
        {
          key: `dir:/repos/acme\n${longA}`,
          display: `acme · ${longA}`,
          label: longA,
          sampleCount: 3,
          estimateMB: 1536,
          estimateSource: 'learned-p90',
          lastPeakMB: 1280,
          avgDurationMs: 25000
        },
        {
          key: `dir:/repos/acme\n${longB}`,
          display: `acme · ${longB}`,
          label: longB,
          sampleCount: 9,
          estimateMB: 2048,
          estimateSource: 'learned-p90',
          lastPeakMB: 1792,
          avgDurationMs: 41000
        }
      ],
      { column: 'samples', direction: 'desc' }
    )

    assert.equal(items.length, 2)
    assert.equal(items[0].samples, 9)
    assert.equal(items[0].avgDurationLabel, '41s')
    assert.notEqual(items[0].key, items[1].key)
    assert.ok(items[0].key.length < 200)
    assert.ok(items[0].command.length <= 300)
    assert.ok(!items[0].command.includes('\n'))
  })

  test('maps waiter id, promoted, canBump, forced flags, and bounded forceWarning', () => {
    const busy = makeBusyQueueState()
    const custom = {
      ...busy,
      status: {
        ...busy.status!,
        running: [{ ...busy.status!.running[0], forced: true, nonBlocking: true }],
        leases: [{ ...busy.status!.leases[0], forced: true, nonBlocking: true }],
        waiting: [
          { ...busy.status!.waiting[0], id: 17, position: 1, promoted: true },
          { ...busy.status!.waiting[1], id: undefined, position: 2, promoted: false }
        ]
      }
    }
    const vm = buildPanelViewModel(custom)
    assert.equal(vm.running[0].forced, true)
    assert.equal(vm.running[0].nonBlocking, true)
    assert.equal(vm.leases[0].forced, true)
    assert.equal(vm.leases[0].nonBlocking, true)
    assert.equal(vm.waiting[0].id, 17)
    assert.equal(vm.waiting[0].promoted, true)
    assert.equal(vm.waiting[0].canBump, false)
    assert.match(vm.waiting[0].forceWarning, /oversubscribe/)
    assert.ok(vm.waiting[0].forceWarning.length <= 160)
    assert.equal(vm.waiting[1].id, null)
    assert.equal(vm.waiting[1].canBump, false)
  })

  test('uses learnedTotalCount for vm.learnedCount when stats.learned is truncated', () => {
    const busy = makeBusyQueueState()
    const truncated = {
      ...busy,
      stats: {
        ...busy.stats!,
        learnedTotalCount: 683
      }
    }
    const vm = buildPanelViewModel(truncated)
    assert.equal(vm.learnedItems.length, 4)
    assert.equal(vm.learnedCount, 683)
  })

  test('clamps budgetPct cleanly when dynamic budget contracts below heldMB and distinguishes warn vs critical', () => {
    const busy = makeBusyQueueState()
    const contractedWarn = {
      ...busy,
      status: {
        ...busy.status!,
        budgetMB: 4096,
        heldMB: 6144,
        remainingMB: 0,
        memory: {
          ...busy.status!.memory,
          freePct: 22,
          pressure: 'warn' as const
        }
      }
    }
    const vmWarn = buildPanelViewModel(contractedWarn)
    assert.equal(vmWarn.budgetPct, 100)
    assert.equal(vmWarn.pressureTone, 'warning')
    assert.equal(vmWarn.budgetSummary, '6.0 / 4.0 GB (0.0 GB left)')

    const contractedCritical = {
      ...contractedWarn,
      status: {
        ...contractedWarn.status,
        memory: {
          ...contractedWarn.status.memory,
          freePct: 8,
          pressure: 'critical' as const
        }
      }
    }
    const vmCrit = buildPanelViewModel(contractedCritical)
    assert.equal(vmCrit.pressureTone, 'danger')
  })
})
