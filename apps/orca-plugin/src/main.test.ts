import { afterEach, assert, describe, mockHost, mountWorker, test, type TestWorker } from 'orca/testing'
import { makeBusyQueueState, makeSetupNeededState } from './fixtures'
import { PLUGIN_VERSION } from './install'
import {
  candidateBinaryPaths,
  candidateOrcaCliPaths,
  createBerthWorker,
  findBerthBinary,
  findOrcaCli,
  type BerthWorkerController,
  type ExecResult,
  type WorkerRuntimeDeps
} from './main'

let worker: TestWorker | undefined
let controller: BerthWorkerController | undefined

afterEach(async () => {
  controller?.dispose()
  controller = undefined
  if (worker) {
    await worker.deactivate()
    worker = undefined
  }
})

function makeWorkerModule(deps: Partial<WorkerRuntimeDeps>) {
  return {
    default(orca: Parameters<typeof createBerthWorker>[0]) {
      controller = createBerthWorker(orca, { disablePolling: true, ...deps })
    },
    deactivate() {
      controller?.dispose()
      controller = undefined
    }
  }
}

describe('binary discovery', () => {
  test('prefers $BERTH_HOME/bin/berth ahead of PATH and searches Homebrew, Linuxbrew, local, and GOPATH bins', () => {
    const candidates = candidateBinaryPaths({
      env: { BERTH_HOME: '/custom/berth', PATH: '/usr/bin:/opt/bin', GOPATH: '/work/go:/extra/go' },
      platform: 'darwin',
      homedir: () => '/Users/dev'
    })
    assert.equal(candidates[0], '/custom/berth/bin/berth')
    assert.ok(candidates.includes('/usr/bin/berth'))
    assert.ok(candidates.includes('/Users/dev/.local/bin/berth'))
    assert.ok(candidates.includes('/opt/homebrew/bin/berth'))
    assert.ok(candidates.includes('/usr/local/bin/berth'))
    assert.ok(candidates.includes('/home/linuxbrew/.linuxbrew/bin/berth'))
    assert.ok(candidates.includes('/work/go/bin/berth'))
    assert.ok(candidates.includes('/extra/go/bin/berth'))
    assert.ok(candidates.includes('/Users/dev/go/bin/berth'))

    const found = findBerthBinary({
      env: { BERTH_HOME: '/custom/berth', PATH: '/usr/bin' },
      platform: 'darwin',
      homedir: () => '/Users/dev',
      isExecutable: (p) => p === '/opt/homebrew/bin/berth'
    })
    assert.equal(found, '/opt/homebrew/bin/berth')
  })

  test('discovers Orca CLI from ORCA_CLI_COMMAND, PATH, app bundle, and ~/.local/bin', () => {
    const candidates = candidateOrcaCliPaths({
      env: { ORCA_CLI_COMMAND: '/custom/orca', PATH: '/usr/bin' },
      homedir: () => '/Users/dev'
    })
    assert.equal(candidates[0], '/custom/orca')
    assert.ok(candidates.includes('/Applications/Orca.app/Contents/Resources/bin/orca'))
    assert.ok(candidates.includes('/Users/dev/.local/bin/orca'))

    const found = findOrcaCli({
      env: { PATH: '/usr/bin' },
      homedir: () => '/Users/dev',
      isExecutable: (p) => p === '/Applications/Orca.app/Contents/Resources/bin/orca'
    })
    assert.equal(found, '/Applications/Orca.app/Contents/Resources/bin/orca')
  })
})

describe('Berth worker lifecycle, polling & actions', () => {
  test('polls status, stats, and doctor (including exit code 1 JSON) and updates status bar', async () => {
    const fixture = makeBusyQueueState()
    const doctorWarn = makeSetupNeededState().doctor!

    const host = mockHost({
      capabilities: ['settings:own'],
      settings: { enableOrcaHook: true, pollIntervalMs: 5000 }
    })

    worker = await mountWorker(
      makeWorkerModule({
        env: { BERTH_HOME: '/tmp/berth-test' },
        platform: 'darwin',
        arch: 'arm64',
        homedir: () => '/Users/dev',
        isExecutable: (p) => p === '/tmp/berth-test/bin/berth',
        exec: async (_bin, args): Promise<ExecResult> => {
          if (args[0] === 'version') {
            return { exitCode: 0, stdout: JSON.stringify({ version: PLUGIN_VERSION }), stderr: '' }
          }
          if (args[0] === 'status') {
            return { exitCode: 0, stdout: JSON.stringify(fixture.status), stderr: '' }
          }
          if (args[0] === 'stats') {
            return { exitCode: 0, stdout: JSON.stringify(fixture.stats), stderr: '' }
          }
          if (args[0] === 'doctor') {
            return { exitCode: 1, stdout: JSON.stringify(doctorWarn), stderr: '' }
          }
          return { exitCode: 1, stdout: '', stderr: 'unexpected' }
        }
      }),
      { host }
    )

    const view = await worker.request('berth.view.get')
    assert.equal(view.binary.status, 'ready')
    assert.equal(view.status?.waiting.length, 2)
    assert.equal(view.doctor?.ok, false)
    assert.equal(view.doctor?.checks.length, doctorWarn.checks.length)
    assert.equal(view.statusBar.text, 'Berth · 2 waiting')
    assert.equal(view.statusBar.tone, 'warning')

    const statusBarCalls = host.callsOf('statusBar.update')
    assert.ok(statusBarCalls.length >= 1)
    const lastBar = statusBarCalls[statusBarCalls.length - 1] as { text: string; tone: string }
    assert.equal(lastBar.text, 'Berth · 2 waiting')
    assert.equal(lastBar.tone, 'warning')
    assert.deepEqual(worker.refusals, [])
  })

  test('executes setupHooks, removeHooks, releaseLease, resetStats, and installBinary requests', async () => {
    const fixture = makeBusyQueueState()
    const calls: string[][] = []
    let installed = false

    const host = mockHost({
      capabilities: ['settings:own'],
      settings: { enableOrcaHook: true, pollIntervalMs: 5000 }
    })

    worker = await mountWorker(
      makeWorkerModule({
        env: { BERTH_HOME: '/tmp/berth-actions' },
        platform: 'darwin',
        arch: 'arm64',
        homedir: () => '/Users/dev',
        isExecutable: (p) => installed && p === '/tmp/berth-actions/bin/berth',
        installBinary: async () => {
          installed = true
          return {
            binaryPath: '/tmp/berth-actions/bin/berth',
            version: PLUGIN_VERSION,
            sha256: 'a'.repeat(64),
            assetName: `berth_${PLUGIN_VERSION}_darwin_arm64`
          }
        },
        exec: async (_bin, args): Promise<ExecResult> => {
          calls.push([...args])
          if (args[0] === 'version') return { exitCode: 0, stdout: JSON.stringify({ version: PLUGIN_VERSION }), stderr: '' }
          if (args[0] === 'status') return { exitCode: 0, stdout: JSON.stringify(fixture.status), stderr: '' }
          if (args[0] === 'stats') return { exitCode: 0, stdout: JSON.stringify(fixture.stats), stderr: '' }
          if (args[0] === 'doctor') return { exitCode: 0, stdout: JSON.stringify(fixture.doctor), stderr: '' }
          if (args[0] === 'setup') {
            return {
              exitCode: 0,
              stdout: JSON.stringify({
                ok: true,
                action: args.includes('--remove') ? 'remove' : 'install',
                dryRun: false,
                binaryPath: '/tmp/berth-actions/bin/berth',
                agents: [
                  {
                    agent: 'codex',
                    hookInstalled: !args.includes('--remove'),
                    skillInstalled: !args.includes('--remove'),
                    configPath: '~/.codex/hooks.json',
                    note: args.includes('--remove') ? '' : 'Run /hooks in Codex once to trust the hook'
                  }
                ]
              }),
              stderr: ''
            }
          }
          if (args[0] === 'release' || args[0] === 'observe') return { exitCode: 0, stdout: '', stderr: '' }
          if (args[0] === 'queue' && args[1] === 'bump') {
            return {
              exitCode: 0,
              stdout: JSON.stringify({ ok: true, action: 'bump', id: 18, position: 1, message: 'bumped "acme-api: integration suite" [id:18] to #1' }),
              stderr: ''
            }
          }
          if (args[0] === 'queue' && args[1] === 'force') {
            return {
              exitCode: 0,
              stdout: JSON.stringify({ ok: true, action: 'force', id: 22, granted: true, forced: true, message: 'force-started "acme-api: integration suite" (holder id:22)' }),
              stderr: ''
            }
          }
          return { exitCode: 1, stdout: '', stderr: 'unexpected' }
        }
      }),
      { host }
    )

    const initial = await worker.request('berth.view.get')
    assert.equal(initial.binary.status, 'missing')

    const installRes = await worker.request('berth.installBinary')
    assert.equal(installRes.ok, true)
    assert.equal(installRes.state.binary.status, 'ready')

    const setupRes = await worker.request('berth.setupHooks')
    assert.equal(setupRes.ok, true)
    assert.match(setupRes.message, /Codex/)

    const releaseRes = await worker.request('berth.releaseLease', { label: 'local-compose-stack' })
    assert.equal(releaseRes.ok, true)
    assert.ok(calls.some((c) => c[0] === 'release' && c[1] === '--label' && c[2] === 'local-compose-stack'))

    const shadowReleaseRes = await worker.request('berth.releaseLease', {
      label: 'shadow-compose-stack',
      shadow: true
    })
    assert.equal(shadowReleaseRes.ok, true)
    assert.ok(
      calls.some(
        (c) =>
          c[0] === 'observe' &&
          c[1] === '--shadow-release' &&
          c[2] === '--label' &&
          c[3] === 'shadow-compose-stack'
      )
    )

    const resetRes = await worker.request('berth.resetStats')
    assert.equal(resetRes.ok, true)
    assert.ok(calls.some((c) => c[0] === 'stats' && c[1] === '--reset'))

    const bumpRes = await worker.request('berth.bumpWaiter', { id: 18 })
    assert.equal(bumpRes.ok, true)
    assert.match(bumpRes.message, /bumped/)
    assert.ok(calls.some((c) => c[0] === 'queue' && c[1] === 'bump' && c[2] === '--id' && c[3] === '18' && c[4] === '--json'))

    const forceRes = await worker.request('berth.forceWaiter', { id: 18 })
    assert.equal(forceRes.ok, true)
    assert.match(forceRes.message, /force-started/)
    assert.ok(calls.some((c) => c[0] === 'queue' && c[1] === 'force' && c[2] === '--id' && c[3] === '18' && c[4] === '--json'))

    const invalidBump = await worker.request('berth.bumpWaiter', { id: 0 })
    assert.equal(invalidBump.ok, false)

    const removeRes = await worker.request('berth.removeHooks')
    assert.equal(removeRes.ok, true)
    assert.ok(calls.some((c) => c[0] === 'setup' && c[1] === '--remove'))

    const cmdOutput = await worker.command('refresh')
    assert.equal(cmdOutput, 'Berth · 2 waiting')
    assert.deepEqual(worker.refusals, [])
  })

  test('details command opens Berth panel directly via cached pluginKey from orca plugin list', async () => {
    const orcaCalls: Array<{ bin: string; args: string[] }> = []
    const host = mockHost({
      capabilities: ['settings:own'],
      settings: { enableOrcaHook: true, pollIntervalMs: 5000 }
    })

    worker = await mountWorker(
      makeWorkerModule({
        env: { BERTH_HOME: '/tmp/berth-details', PATH: '/usr/bin' },
        platform: 'darwin',
        arch: 'arm64',
        homedir: () => '/Users/dev',
        isExecutable: (p) => p === '/Applications/Orca.app/Contents/Resources/bin/orca',
        exec: async (bin, args): Promise<ExecResult> => {
          orcaCalls.push({ bin, args: [...args] })
          if (args[0] === 'plugin' && args[1] === 'list') {
            return {
              exitCode: 0,
              stdout: JSON.stringify({
                ok: true,
                result: {
                  plugins: [
                    { pluginKey: 'stablyai.theme', name: 'Theme', status: 'idle' },
                    {
                      pluginKey: 'local.berth',
                      name: 'Berth',
                      status: 'running',
                      panels: [{ id: 'details' }]
                    }
                  ]
                }
              }),
              stderr: ''
            }
          }
          if (args[0] === 'plugin' && args[1] === 'open') {
            return { exitCode: 0, stdout: '{"ok":true}', stderr: '' }
          }
          return { exitCode: 1, stdout: '', stderr: 'unexpected' }
        }
      }),
      { host }
    )

    const first = await worker.command('details')
    assert.equal(first, true)
    const second = await worker.command('details')
    assert.equal(second, true)

    const listCalls = orcaCalls.filter((c) => c.args[0] === 'plugin' && c.args[1] === 'list')
    const openCalls = orcaCalls.filter((c) => c.args[0] === 'plugin' && c.args[1] === 'open')
    assert.equal(listCalls.length, 1, 'pluginKey should be resolved once and cached')
    assert.equal(openCalls.length, 2)
    assert.deepEqual(openCalls[0].args, ['plugin', 'open', 'local.berth', '--panel', 'details'])
    assert.deepEqual(openCalls[1].args, ['plugin', 'open', 'local.berth', '--panel', 'details'])
  })
})

describe('agent.tool.before hook delegation', () => {
  test('rewrites heavy tool command when berth hook orca returns rewritten input', async () => {
    const host = mockHost({
      capabilities: ['settings:own'],
      settings: { enableOrcaHook: true, pollIntervalMs: 5000 }
    })

    worker = await mountWorker(
      makeWorkerModule({
        env: { BERTH_HOME: '/tmp/berth-hook' },
        platform: 'darwin',
        arch: 'arm64',
        homedir: () => '/Users/dev',
        isExecutable: (p) => p === '/tmp/berth-hook/bin/berth',
        exec: async (_bin, args, opts): Promise<ExecResult> => {
          if (args[0] === 'hook' && args[1] === 'orca') {
            const req = JSON.parse(opts?.stdin ?? '{}')
            assert.equal(req.tool, 'Bash')
            return {
              exitCode: 0,
              stdout: JSON.stringify({
                rewritten: true,
                input: { command: 'berth run --class unit -- npx jest' }
              }),
              stderr: ''
            }
          }
          return { exitCode: 1, stdout: '', stderr: '' }
        }
      }),
      { host, hooks: [{ event: 'agent.tool.before', onError: 'pass' }] }
    )

    const decision = await worker.hooks.fire('agent.tool.before', {
      agent: 'claude',
      workspaceId: 'ws-1',
      tool: 'Bash',
      input: { command: 'npx jest' }
    })

    assert.equal(decision.kind, 'continue')
    if (decision.kind === 'continue') {
      assert.deepEqual(decision.event.input, { command: 'berth run --class unit -- npx jest' })
    }
    assert.deepEqual(worker.refusals, [])
  })

  test('passes through unchanged when enableOrcaHook setting is false', async () => {
    let hookInvoked = false
    const host = mockHost({
      capabilities: ['settings:own'],
      settings: { enableOrcaHook: false, pollIntervalMs: 5000 }
    })

    worker = await mountWorker(
      makeWorkerModule({
        env: { BERTH_HOME: '/tmp/berth-hook' },
        platform: 'darwin',
        arch: 'arm64',
        homedir: () => '/Users/dev',
        isExecutable: (p) => p === '/tmp/berth-hook/bin/berth',
        exec: async (_bin, args): Promise<ExecResult> => {
          if (args[0] === 'hook') hookInvoked = true
          return { exitCode: 0, stdout: '{}', stderr: '' }
        }
      }),
      { host, hooks: [{ event: 'agent.tool.before', onError: 'pass' }] }
    )

    // Allow initial async settings sync to finish.
    await worker.request('berth.view.get')

    const decision = await worker.hooks.fire('agent.tool.before', {
      agent: 'claude',
      workspaceId: 'ws-1',
      tool: 'Bash',
      input: { command: 'npx jest' }
    })

    assert.equal(decision.kind, 'continue')
    assert.equal(hookInvoked, false)
  })

  test('fails open when berth hook orca throws or times out', async () => {
    const host = mockHost({
      capabilities: ['settings:own'],
      settings: { enableOrcaHook: true, pollIntervalMs: 5000 }
    })

    worker = await mountWorker(
      makeWorkerModule({
        env: { BERTH_HOME: '/tmp/berth-hook' },
        platform: 'darwin',
        arch: 'arm64',
        homedir: () => '/Users/dev',
        isExecutable: (p) => p === '/tmp/berth-hook/bin/berth',
        exec: async (_bin, args): Promise<ExecResult> => {
          if (args[0] === 'hook') {
            throw new Error('ETIMEDOUT')
          }
          return { exitCode: 1, stdout: '', stderr: '' }
        }
      }),
      { host, hooks: [{ event: 'agent.tool.before', onError: 'pass' }] }
    )

    const decision = await worker.hooks.fire('agent.tool.before', {
      agent: 'claude',
      workspaceId: 'ws-1',
      tool: 'Bash',
      input: { command: 'pnpm build' }
    })

    assert.equal(decision.kind, 'continue')
    if (decision.kind === 'continue') {
      assert.deepEqual(decision.event.input, { command: 'pnpm build' })
    }
  })

  test('forwards explicit deny decision from berth hook orca', async () => {
    const host = mockHost({
      capabilities: ['settings:own'],
      settings: { enableOrcaHook: true, pollIntervalMs: 5000 }
    })

    worker = await mountWorker(
      makeWorkerModule({
        env: { BERTH_HOME: '/tmp/berth-hook' },
        platform: 'darwin',
        arch: 'arm64',
        homedir: () => '/Users/dev',
        isExecutable: (p) => p === '/tmp/berth-hook/bin/berth',
        exec: async (_bin, args): Promise<ExecResult> => {
          if (args[0] === 'hook') {
            return {
              exitCode: 0,
              stdout: JSON.stringify({ rewritten: false, deny: 'Blocked by policy' }),
              stderr: ''
            }
          }
          return { exitCode: 1, stdout: '', stderr: '' }
        }
      }),
      { host, hooks: [{ event: 'agent.tool.before', onError: 'pass' }] }
    )

    const decision = await worker.hooks.fire('agent.tool.before', {
      agent: 'claude',
      workspaceId: 'ws-1',
      tool: 'Bash',
      input: { command: 'rm -rf /' }
    })

    assert.equal(decision.kind, 'deny')
    if (decision.kind === 'deny') {
      assert.equal(decision.reason, 'Blocked by policy')
    }
  })

  test('queue force and bump handle alreadyRunning responses and finished errors accurately', async () => {
    const busy = makeBusyQueueState()
    const host = mockHost({
      capabilities: ['settings:own'],
      settings: { enableOrcaHook: true, pollIntervalMs: 5000 }
    })

    worker = await mountWorker(
      makeWorkerModule({
        env: { BERTH_HOME: '/tmp/berth-queue-idempotent' },
        platform: 'darwin',
        arch: 'arm64',
        homedir: () => '/Users/dev',
        isExecutable: (p) => p === '/tmp/berth-queue-idempotent/bin/berth',
        exec: async (_bin, args): Promise<ExecResult> => {
          if (args[0] === 'version') {
            return { exitCode: 0, stdout: JSON.stringify({ version: PLUGIN_VERSION }), stderr: '' }
          }
          if (args[0] === 'status') {
            return { exitCode: 0, stdout: JSON.stringify(busy.status), stderr: '' }
          }
          if (args[0] === 'stats') {
            return { exitCode: 0, stdout: JSON.stringify(busy.stats), stderr: '' }
          }
          if (args[0] === 'doctor') {
            return { exitCode: 0, stdout: JSON.stringify(busy.doctor), stderr: '' }
          }
          if (args[0] === 'queue' && args[1] === 'force' && args[3] === '56') {
            return {
              exitCode: 0,
              stdout: JSON.stringify({ ok: true, action: 'force', id: 56, label: 'api: build', granted: true, alreadyRunning: true, message: '' }),
              stderr: ''
            }
          }
          if (args[0] === 'queue' && args[1] === 'bump' && args[3] === '56') {
            return {
              exitCode: 0,
              stdout: JSON.stringify({ ok: true, action: 'bump', id: 56, label: 'api: build', granted: true, alreadyRunning: true, message: 'job "api: build" [id:56] is already running (started 3s ago)' }),
              stderr: ''
            }
          }
          if (args[0] === 'queue' && args[1] === 'force' && args[3] === '58') {
            const longLabel = `api: ${'verify-'.repeat(160)}suite`
            return {
              exitCode: 0,
              stdout: JSON.stringify({
                ok: true,
                action: 'force',
                id: 58,
                label: longLabel,
                granted: true,
                alreadyRunning: true,
                message: `job "${longLabel}" [id:58] is already running (started 2s ago)`
              }),
              stderr: ''
            }
          }
          if (args[0] === 'queue' && args[1] === 'force' && args[3] === '57') {
            return {
              exitCode: 1,
              stdout: '',
              stderr: 'berth queue force: job "api: test" [id:57] already finished (ok, 4s ago)\n'
            }
          }
          return { exitCode: 1, stdout: '', stderr: 'unexpected' }
        }
      }),
      { host }
    )

    const forceAlready = await worker.request('berth.forceWaiter', { id: 56 })
    assert.equal(forceAlready.ok, true)
    assert.match(forceAlready.message, /already running/i)
    assert.doesNotMatch(forceAlready.message, /Force-started/i)

    const bumpAlready = await worker.request('berth.bumpWaiter', { id: 56 })
    assert.equal(bumpAlready.ok, true)
    assert.match(bumpAlready.message, /already running/i)

    const forceFinished = await worker.request('berth.forceWaiter', { id: 57 })
    assert.equal(forceFinished.ok, false)
    assert.match(forceFinished.message, /already finished/)

    const forceLongAlready = await worker.request('berth.forceWaiter', { id: 58 })
    assert.equal(forceLongAlready.ok, true)
    assert.match(forceLongAlready.message, /already running/i)
    assert.ok(forceLongAlready.message.length <= 400)
  })
})
