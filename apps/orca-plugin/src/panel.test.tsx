import { afterEach, assert, describe, mockHost, mount, test, type TestPanel } from 'orca/testing'
import {
  makeBusyQueueState,
  makeIdleHealthyState,
  makeSetupNeededState,
  makeShadowEvaluationState
} from './fixtures'
import * as panelModule from './panel'

let panel: TestPanel | undefined

afterEach(() => {
  panel?.unmount()
  panel = undefined
})

describe('BerthPanel', () => {
  test('renders busy queue with running job, stack lease, waiting queue, and handles Release button', async () => {
    const busy = makeBusyQueueState()
    const releasedLabels: string[] = []
    const afterRelease = {
      ...busy,
      status: { ...busy.status!, leases: [] }
    }

    const host = mockHost({
      capabilities: ['settings:own'],
      requests: {
        'berth.view.get': () => busy,
        'berth.releaseLease': (input) => {
          const { label } = input as { label: string }
          releasedLabels.push(label)
          return { ok: true, message: `Released lease "${label}".`, state: afterRelease }
        }
      }
    })

    panel = await mount(panelModule, { host, persisted: { plugin: { activeTab: 'live' } } })

    assert.ok(panel.find({ text: /CPU 68% · 10 cores \(gate ≤ 90%\)/ }))
    assert.ok(panel.find({ text: /acme-api: unit tests/ }))
    assert.ok(panel.find({ text: /local-compose-stack/ }))
    assert.ok(panel.find({ text: /non-blocking · expires in/ }))
    assert.ok(panel.find({ text: /#1 acme-web: production build/ }))
    assert.ok(panel.find({ text: /budget: 3.2 of 4.3 GB held/ }))

    await panel.press({ role: 'button', text: 'Release' })
    assert.deepEqual(releasedLabels, ['local-compose-stack'])
    assert.ok(panel.find({ text: /Released lease "local-compose-stack"/ }))
    assert.ok(panel.find({ text: /No active stack leases/ }))
    assert.deepEqual(panel.errors, [])
    assert.deepEqual(panel.warnings, [])
    assert.deepEqual(panel.refusals, [])
  })

  test('renders learned weights as List and ListItem on Weights tab and resets samples with confirmation', async () => {
    const busy = makeBusyQueueState()
    let resetCalled = false
    const afterReset = {
      ...busy,
      stats: { ...busy.stats!, learned: [] }
    }

    const host = mockHost({
      capabilities: ['settings:own'],
      requests: {
        'berth.view.get': () => busy,
        'berth.resetStats': () => {
          resetCalled = true
          return { ok: true, message: 'Learned memory samples reset.', state: afterReset }
        }
      }
    })

    panel = await mount(panelModule, { host, persisted: { plugin: { activeTab: 'live' } } })
    await panel.select({ label: 'Berth sections' }, 'weights')

    assert.equal(panel.find({ type: 'Table' }), null)
    assert.equal(panel.find({ text: /is not available in this version of Orca/ }), null)
    assert.ok(panel.find({ type: 'List', label: 'Learned Command Weights' }))
    assert.equal(panel.findAll({ type: 'ListItem' }).length, 4)
    assert.ok(panel.find({ type: 'ListItem', label: 'acme-api · npx jest' }))
    assert.ok(panel.find({ type: 'ListItem', label: 'acme-web · pnpm build' }))
    assert.ok(panel.find({ text: /est 3\.2 GB · peak 2\.8 GB · 7 samples/ }))
    assert.ok(panel.find({ text: 'P90' }))
    assert.ok(panel.find({ text: 'class' }))

    await panel.press({ role: 'button', text: 'Reset Samples' })
    assert.equal(resetCalled, false)
    assert.ok(panel.find({ role: 'button', text: 'Confirm Reset' }))

    await panel.press({ role: 'button', text: 'Confirm Reset' })
    assert.equal(resetCalled, true)
    assert.ok(panel.find({ type: 'EmptyState', label: 'No learned weights yet' }))
    assert.equal(panel.find({ type: 'List', label: 'Learned Command Weights' }), null)
    assert.equal(panel.find({ role: 'button', text: 'Reset Samples' })?.disabled, true)
    assert.deepEqual(panel.errors, [])
    assert.deepEqual(panel.warnings, [])
    assert.deepEqual(panel.refusals, [])
  })

  test('renders EmptyState on Weights tab when no learned weights exist', async () => {
    const busy = makeBusyQueueState()
    const emptyWeights = {
      ...busy,
      stats: { ...busy.stats!, learned: [] }
    }

    const host = mockHost({
      capabilities: ['settings:own'],
      requests: {
        'berth.view.get': () => emptyWeights
      }
    })

    panel = await mount(panelModule, { host, persisted: { plugin: { activeTab: 'weights' } } })

    assert.equal(panel.find({ type: 'Table' }), null)
    assert.equal(panel.find({ type: 'List', label: 'Learned Command Weights' }), null)
    assert.ok(panel.find({ type: 'EmptyState', label: 'No learned weights yet' }))
    assert.equal(panel.find({ role: 'button', text: 'Reset Samples' })?.disabled, true)
    assert.deepEqual(panel.errors, [])
    assert.deepEqual(panel.warnings, [])
    assert.deepEqual(panel.refusals, [])
  })

  test('renders multi-kilobyte multi-line command weights without Orca prop or key limit warnings', async () => {
    const busy = makeBusyQueueState()
    const sharedPrefix = `sh -c set -e\n${'echo step && CGO_ENABLED=0 go test ./... && '.repeat(45)}`
    const oversizedWeights = {
      ...busy,
      stats: {
        ...busy.stats!,
        learned: [
          {
            key: `dir:/repos/acme-monorepo\n${sharedPrefix}--suite alpha`,
            display: `acme-monorepo · ${sharedPrefix}--suite alpha`,
            label: `${sharedPrefix}--suite alpha`,
            sampleCount: 6,
            estimateMB: 2560,
            estimateSource: 'learned-p90',
            lastPeakMB: 2150,
            avgDurationMs: 42000,
            lastSeen: new Date().toISOString()
          },
          {
            key: `dir:/repos/acme-monorepo\n${sharedPrefix}--suite beta`,
            display: `acme-monorepo · ${sharedPrefix}--suite beta`,
            label: `${sharedPrefix}--suite beta`,
            sampleCount: 4,
            estimateMB: 1843,
            estimateSource: 'learned-p90',
            lastPeakMB: 1620,
            avgDurationMs: 31000,
            lastSeen: new Date().toISOString()
          }
        ]
      }
    }

    const host = mockHost({
      capabilities: ['settings:own'],
      requests: {
        'berth.view.get': () => oversizedWeights
      }
    })

    panel = await mount(panelModule, { host, persisted: { plugin: { activeTab: 'weights' } } })

    assert.equal(panel.find({ type: 'Unsupported' }), null)
    assert.equal(panel.find({ text: /is not available in this version of Orca/ }), null)
    assert.ok(panel.find({ type: 'List', label: 'Learned Command Weights' }))
    assert.equal(panel.findAll({ type: 'ListItem' }).length, 2)
    assert.deepEqual(panel.errors, [])
    assert.deepEqual(panel.warnings, [])
    assert.deepEqual(panel.refusals, [])
  })

  test('renders all four tabs without any unsupported component placeholders or warnings', async () => {
    const busy = makeBusyQueueState()
    const host = mockHost({
      capabilities: ['settings:own'],
      requests: {
        'berth.view.get': () => busy
      }
    })

    panel = await mount(panelModule, { host, persisted: { plugin: { activeTab: 'live' } } })

    for (const tab of ['live', 'weights', 'telemetry', 'setup'] as const) {
      await panel.select({ label: 'Berth sections' }, tab)
      assert.equal(panel.find({ type: 'Unsupported' }), null, `unexpected Unsupported stub on tab ${tab}`)
      assert.equal(
        panel.find({ text: /is not available in this version of Orca/ }),
        null,
        `unexpected unsupported message on tab ${tab}`
      )
      assert.deepEqual(panel.errors, [], `unexpected errors on tab ${tab}`)
      assert.deepEqual(panel.warnings, [], `unexpected warnings on tab ${tab}`)
    }
  })

  test('displays Shadow Mode counterfactual metrics and recent comparisons on Telemetry tab', async () => {
    const shadow = makeShadowEvaluationState()
    const host = mockHost({
      capabilities: ['settings:own'],
      requests: {
        'berth.view.get': () => shadow
      }
    })

    panel = await mount(panelModule, { host, persisted: { plugin: { activeTab: 'telemetry' } } })

    assert.ok(panel.find({ text: /Shadow \(counterfactual\)/ }))
    assert.ok(panel.find({ text: /94\.1%/ }))
    assert.ok(panel.find({ text: /acme-web: production build/ }))
    assert.deepEqual(panel.errors, [])
    assert.deepEqual(panel.refusals, [])
  })

  test('renders setup needed state, installs binary, and runs Setup Hooks on explicit press', async () => {
    const missing = makeSetupNeededState()
    const ready = makeIdleHealthyState()
    let installCount = 0
    let setupCount = 0

    const host = mockHost({
      capabilities: ['settings:own'],
      requests: {
        'berth.view.get': () => missing,
        'berth.installBinary': () => {
          installCount++
          return {
            ok: true,
            message: 'Installed berth v0.1.0 (SHA-256 verified).',
            state: ready
          }
        },
        'berth.setupHooks': () => {
          setupCount++
          return {
            ok: true,
            message: 'Agent hooks and skills configured.',
            state: ready
          }
        }
      }
    })

    panel = await mount(panelModule, { host, persisted: { plugin: { activeTab: 'setup' } } })

    assert.ok(panel.find({ text: /Berth binary not installed/ }))
    assert.ok(panel.find({ text: /Doctor Checks/ }))
    assert.equal(installCount, 0)

    await panel.press({ role: 'button', text: 'Install Berth' })
    assert.equal(installCount, 1)
    assert.ok(panel.find({ text: /Installed berth v0\.1\.0/ }))

    await panel.press({ role: 'button', text: 'Setup Hooks' })
    assert.equal(setupCount, 1)
    assert.ok(panel.find({ text: /Agent hooks and skills configured/ }))
    assert.deepEqual(panel.errors, [])
    assert.deepEqual(panel.warnings, [])
    assert.deepEqual(panel.refusals, [])
  })

  test('updates live UI when worker pushes berth.state event', async () => {
    const idle = makeIdleHealthyState()
    const busy = makeBusyQueueState()
    const host = mockHost({
      capabilities: ['settings:own'],
      requests: {
        'berth.view.get': () => idle
      }
    })

    panel = await mount(panelModule, { host, persisted: { plugin: { activeTab: 'live' } } })
    assert.ok(panel.find({ text: /Queue is clear/ }))

    panel.post('berth.state', busy)
    await panel.settled()

    assert.ok(panel.find({ text: /#1 acme-web: production build/ }))

    await panel.post('berth.tab', { tab: 'weights' })
    await panel.settled()
    assert.ok(panel.find({ type: 'List', label: 'Learned Command Weights' }))
    assert.deepEqual(panel.errors, [])
    assert.deepEqual(panel.refusals, [])
  })

  test('passes shadow flag when releasing a shadow lease from the Queue tab', async () => {
    const idle = makeIdleHealthyState()
    const withShadow = {
      ...idle,
      status: {
        ...idle.status!,
        leases: [
          {
            id: 21,
            label: 'shadow-compose',
            weightMB: 1536,
            since: new Date().toISOString(),
            expiresAt: new Date(Date.now() + 600_000).toISOString(),
            heldSec: 15,
            expiresInSec: 585,
            shadow: true
          }
        ]
      }
    }
    const calls: unknown[] = []
    const host = mockHost({
      capabilities: ['settings:own'],
      requests: {
        'berth.view.get': () => withShadow,
        'berth.releaseLease': (input) => {
          calls.push(input)
          return { ok: true, message: 'Released shadow lease "shadow-compose".', state: idle }
        }
      }
    })

    panel = await mount(panelModule, { host, persisted: { plugin: { activeTab: 'live' } } })
    await panel.press({ role: 'button', text: 'Release' })
    assert.deepEqual(calls, [{ label: 'shadow-compose', shadow: true }])
    assert.deepEqual(panel.errors, [])
    assert.deepEqual(panel.refusals, [])
  })

  test('S7: bumps and force-starts waiting jobs with inline confirmation and ADR-22 compliance for oversized labels', async () => {
    const busy = makeBusyQueueState()
    const longLabel = `acme-long-suite: ${'integration-target-'.repeat(28)}end`
    const withLongLabel = {
      ...busy,
      status: {
        ...busy.status!,
        memory: { ...busy.status!.memory, pressure: 'warn' as const },
        waiting: [
          { ...busy.status!.waiting[0], id: 17, position: 1, promoted: true },
          { ...busy.status!.waiting[1], id: 18, position: 2, label: longLabel, promoted: false }
        ]
      }
    }
    const bumpedIds: number[] = []
    const forcedIds: number[] = []
    const afterForce = {
      ...withLongLabel,
      status: {
        ...withLongLabel.status!,
        running: [
          ...withLongLabel.status!.running,
          {
            ...withLongLabel.status!.running[0],
            id: 22,
            label: longLabel,
            forced: true
          }
        ],
        waiting: [withLongLabel.status!.waiting[0]]
      }
    }

    const host = mockHost({
      capabilities: ['settings:own'],
      requests: {
        'berth.view.get': () => withLongLabel,
        'berth.bumpWaiter': (input) => {
          const { id } = input as { id: number }
          bumpedIds.push(id)
          return { ok: true, message: `Bumped queued job [id:${id}].`, state: withLongLabel }
        },
        'berth.forceWaiter': (input) => {
          const { id } = input as { id: number }
          forcedIds.push(id)
          return { ok: true, message: `Force-started queued job [id:${id}].`, state: afterForce }
        }
      }
    })

    panel = await mount(panelModule, { host, persisted: { plugin: { activeTab: 'live' } } })

    const bumpButtons = panel.findAll({ role: 'button', text: 'Bump' })
    assert.equal(bumpButtons.length, 2)
    assert.equal(bumpButtons[0].disabled, true) // #1 already promoted
    assert.equal(bumpButtons[1].disabled, false)

    await panel.press(bumpButtons[1])
    assert.deepEqual(bumpedIds, [18])

    const forceButtons = panel.findAll({ role: 'button', text: 'Force Run' })
    assert.equal(forceButtons.length, 2)
    await panel.press(forceButtons[1])
    assert.equal(forcedIds.length, 0)
    assert.ok(panel.find({ text: /Will oversubscribe/ }))
    assert.ok(panel.find({ text: /pressure warn/ }))

    await panel.press({ role: 'button', text: 'Confirm Force' })
    assert.deepEqual(forcedIds, [18])
    assert.ok(panel.find({ text: 'forced' }))
    assert.deepEqual(panel.errors, [])
    assert.deepEqual(panel.warnings, [])
    assert.deepEqual(panel.refusals, [])
  })

  test('clears inline force confirmation when waiter leaves queue and surfaces alreadyRunning notice safely', async () => {
    const busy = makeBusyQueueState()
    const longLabel = `api: ${'verify-'.repeat(160)}suite`
    const clearedState = {
      ...busy,
      status: {
        ...busy.status!,
        waiting: [busy.status!.waiting[0]]
      }
    }

    const host = mockHost({
      capabilities: ['settings:own'],
      requests: {
        'berth.view.get': () => busy,
        'berth.refresh': () => clearedState,
        'berth.forceWaiter': () => ({
          ok: true,
          message: `Job [id:18] is already running: "${longLabel}"`,
          state: clearedState
        })
      }
    })

    panel = await mount(panelModule, { host, persisted: { plugin: { activeTab: 'live' } } })

    const forceButtons = panel.findAll({ role: 'button', text: 'Force Run' })
    await panel.press(forceButtons[1])
    assert.ok(panel.find({ role: 'button', text: 'Confirm Force' }))

    // Push a state update where waiter 18 left the queue; confirmForceIdAtom must clear.
    await panel.post('berth.state', clearedState)
    assert.equal(panel.find({ role: 'button', text: 'Confirm Force' }), null)

    // If waiter 18 reappears later (e.g. after daemon restart reusing IDs), Confirm Force must NOT auto-open.
    await panel.post('berth.state', busy)
    assert.equal(panel.find({ role: 'button', text: 'Confirm Force' }), null)

    // Manual Refresh icon button setting state directly also prunes stale Confirm Force.
    await panel.press(panel.findAll({ role: 'button', text: 'Force Run' })[1])
    assert.ok(panel.find({ role: 'button', text: 'Confirm Force' }))
    await panel.press({ label: 'Refresh Berth status' })
    assert.equal(panel.find({ role: 'button', text: 'Confirm Force' }), null)
    await panel.post('berth.state', busy)

    // Clicking Force Run -> Confirm Force when daemon returns alreadyRunning shows non-error notice safely under ADR-22.
    await panel.press(panel.findAll({ role: 'button', text: 'Force Run' })[1])
    await panel.press({ role: 'button', text: 'Confirm Force' })
    assert.ok(panel.find({ text: /already running/ }))
    assert.deepEqual(panel.errors, [])
    assert.deepEqual(panel.warnings, [])
    assert.deepEqual(panel.refusals, [])
  })

  test('renders non-blocking badge for running stack jobs without warnings', async () => {
    const busy = makeBusyQueueState()
    const withStackRun = {
      ...busy,
      status: {
        ...busy.status!,
        running: [
          {
            ...busy.status!.running[0],
            id: 25,
            label: 'dev-server-stack',
            nonBlocking: true
          }
        ]
      }
    }
    const host = mockHost({
      capabilities: ['settings:own'],
      requests: { 'berth.view.get': () => withStackRun }
    })

    panel = await mount(panelModule, { host, persisted: { plugin: { activeTab: 'live' } } })
    assert.ok(panel.find({ text: /dev-server-stack/ }))
    assert.ok(panel.find({ text: 'non-blocking' }))
    assert.deepEqual(panel.errors, [])
    assert.deepEqual(panel.warnings, [])
    assert.deepEqual(panel.refusals, [])
  })

  test('hides Bump and Force Run buttons cleanly when talking to a legacy daemon without waiter IDs', async () => {
    const busy = makeBusyQueueState()
    const legacy = {
      ...busy,
      status: {
        ...busy.status!,
        waiting: busy.status!.waiting.map((w) => ({ ...w, id: undefined }))
      }
    }
    const host = mockHost({
      capabilities: ['settings:own'],
      requests: { 'berth.view.get': () => legacy }
    })

    panel = await mount(panelModule, { host, persisted: { plugin: { activeTab: 'live' } } })
    assert.equal(panel.find({ role: 'button', text: 'Bump' }), null)
    assert.equal(panel.find({ role: 'button', text: 'Force Run' }), null)
    assert.deepEqual(panel.errors, [])
    assert.deepEqual(panel.warnings, [])
    assert.deepEqual(panel.refusals, [])
  })

  test('renders learnedTotalCount truncation footer and non-danger Callout for already-finished ok jobs vs danger for failed', async () => {
    const busy = makeBusyQueueState()
    const truncated = {
      ...busy,
      stats: {
        ...busy.stats!,
        learnedTotalCount: 683
      }
    }
    let callCount = 0

    const host = mockHost({
      capabilities: ['settings:own'],
      requests: {
        'berth.view.get': () => truncated,
        'berth.forceWaiter': () => {
          callCount++
          if (callCount === 1) {
            return {
              ok: false,
              tone: 'neutral',
              message: 'job "acme-api: integration suite" [id:18] already finished (ok, 4s ago)',
              state: truncated
            }
          }
          return {
            ok: false,
            tone: 'danger',
            message: 'job "acme-api: integration suite" [id:18] already finished (failed, 4s ago)',
            state: truncated
          }
        }
      }
    })

    panel = await mount(panelModule, { host, persisted: { plugin: { activeTab: 'weights' } } })
    assert.ok(panel.find({ text: /Showing top 4 of 683 learned commands/ }))

    await panel.select({ label: 'Berth sections' }, 'live')

    // First Force Run -> finished ok -> non-danger neutral Callout
    await panel.press(panel.findAll({ role: 'button', text: 'Force Run' })[1])
    await panel.press({ role: 'button', text: 'Confirm Force' })
    assert.ok(panel.find({ text: /already finished \(ok, 4s ago\)/ }))
    const softCallout = panel.find({ type: 'Callout' })
    assert.ok(softCallout)
    assert.equal((softCallout as unknown as { props?: { tone?: string; icon?: string } }).props?.tone, 'neutral')

    // Second Force Run -> finished failed -> danger Callout
    await panel.press(panel.findAll({ role: 'button', text: 'Force Run' })[1])
    await panel.press({ role: 'button', text: 'Confirm Force' })
    assert.ok(panel.find({ text: /already finished \(failed, 4s ago\)/ }))
    const dangerCallout = panel.find({ type: 'Callout' })
    assert.ok(dangerCallout)
    assert.equal((dangerCallout as unknown as { props?: { tone?: string; icon?: string } }).props?.tone, 'danger')

    assert.deepEqual(panel.errors, [])
    assert.deepEqual(panel.warnings, [])
    assert.deepEqual(panel.refusals, [])
  })
})
