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
  panelModule.setComponentAvailabilityForTest(null)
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

  test('navigates to Weights tab, sorts table, and resets learned samples with confirmation', async () => {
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

    assert.equal(panel.rowsOf({ label: 'Learned command weights' }).length, 4)

    await panel.sort({ label: 'Learned command weights' }, 'command')
    assert.equal(panel.rowsOf({ label: 'Learned command weights' })[0], 'git:/repos/acme-api/.git\n.\nintegration-suite')

    await panel.press({ role: 'button', text: 'Reset Samples' })
    assert.equal(resetCalled, false)
    assert.ok(panel.find({ role: 'button', text: 'Confirm Reset' }))

    await panel.press({ role: 'button', text: 'Confirm Reset' })
    assert.equal(resetCalled, true)
    assert.ok(panel.find({ text: /No learned weights yet/ }))
    assert.deepEqual(panel.errors, [])
    assert.deepEqual(panel.refusals, [])
  })

  test('falls back from Table to List on Weights tab when ui.has("Table") is false', async () => {
    const busy = makeBusyQueueState()
    panelModule.setComponentAvailabilityForTest((name) => name !== 'Table')

    const host = mockHost({
      capabilities: ['settings:own'],
      requests: {
        'berth.view.get': () => busy
      }
    })

    panel = await mount(panelModule, { host, persisted: { plugin: { activeTab: 'weights' } } })

    assert.equal(panel.find({ type: 'Table' }), null)
    assert.ok(panel.find({ type: 'List', label: 'Learned command weights' }))
    assert.ok(panel.find({ text: /acme-web · pnpm build/ }))
    assert.ok(panel.find({ text: /est 3\.2 GB · peak 2\.8 GB · 7 samples/ }))
    assert.ok(panel.find({ text: 'P90' }))
    assert.deepEqual(panel.errors, [])
    assert.deepEqual(panel.warnings, [])
    assert.deepEqual(panel.refusals, [])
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
})
