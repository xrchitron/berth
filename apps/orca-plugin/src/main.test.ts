import { afterEach, assert, describe, mockHost, mountWorker, test, type TestWorker } from 'orca/testing'
import { makeBusyQueueState, makeSetupNeededState } from './fixtures'
import { PLUGIN_VERSION } from './install'
import {
  candidateBinaryPaths,
  candidateOrcaCliPaths,
  compactViewStateForPanel,
  createBerthWorker,
  findBerthBinary,
  findOrcaCli,
  PANEL_STATE_MAX_BYTES,
  sanitizeStrictJson,
  STATS_LEARNED_LIMIT,
  STATS_REFRESH_INTERVAL_MS,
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
              stdout: JSON.stringify({
                ok: false,
                action: 'force',
                id: 57,
                label: 'api: test',
                alreadyFinished: true,
                terminalState: 'completed',
                outcome: 'ok',
                message: 'job "api: test" [id:57] already finished (ok, 4s ago)'
              }),
              stderr: 'berth queue force: job "api: test" [id:57] already finished (ok, 4s ago)\n'
            }
          }
          if (args[0] === 'queue' && args[1] === 'force' && args[3] === '59') {
            return {
              exitCode: 1,
              stdout: '',
              stderr: 'berth queue force: job "api: legacy" [id:59] already finished (ok, 3s ago)\n'
            }
          }
          if (args[0] === 'queue' && args[1] === 'force' && args[3] === '60') {
            return {
              exitCode: 1,
              stdout: JSON.stringify({
                ok: false,
                action: 'force',
                id: 60,
                label: 'api: broken',
                alreadyFinished: true,
                terminalState: 'completed',
                outcome: 'failed',
                message: 'job "api: broken" [id:60] already finished (failed, 2s ago)'
              }),
              stderr: 'berth queue force: job "api: broken" [id:60] already finished (failed, 2s ago)\n'
            }
          }
          if (args[0] === 'queue' && args[1] === 'bump' && args[3] === '61') {
            return {
              exitCode: 1,
              stdout: JSON.stringify({
                ok: false,
                action: 'bump',
                id: 61,
                label: 'api: canceled',
                alreadyFinished: true,
                terminalState: 'canceled',
                message: 'job "api: canceled" [id:61] was canceled before starting (5s ago)'
              }),
              stderr: 'berth queue bump: job "api: canceled" [id:61] was canceled before starting (5s ago)\n'
            }
          }
          if (args[0] === 'queue' && args[1] === 'force' && args[3] === '62') {
            return {
              exitCode: 1,
              stdout: JSON.stringify({
                ok: false,
                action: 'force',
                message: 'no queued job with id 62'
              }),
              stderr: 'berth queue force: no queued job with id 62\n'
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
    assert.equal(forceFinished.tone, 'neutral')
    assert.match(forceFinished.message, /already finished/)

    const forceLegacyFinished = await worker.request('berth.forceWaiter', { id: 59 })
    assert.equal(forceLegacyFinished.ok, false)
    assert.equal(forceLegacyFinished.tone, 'neutral')
    assert.match(forceLegacyFinished.message, /already finished/)

    const forceFailed = await worker.request('berth.forceWaiter', { id: 60 })
    assert.equal(forceFailed.ok, false)
    assert.equal(forceFailed.tone, 'danger')
    assert.match(forceFailed.message, /failed/)

    const bumpCanceled = await worker.request('berth.bumpWaiter', { id: 61 })
    assert.equal(bumpCanceled.ok, false)
    assert.equal(bumpCanceled.tone, 'danger')
    assert.match(bumpCanceled.message, /canceled/)

    const forceMissing = await worker.request('berth.forceWaiter', { id: 62 })
    assert.equal(forceMissing.ok, false)
    assert.equal(forceMissing.tone, 'danger')

    const forceLongAlready = await worker.request('berth.forceWaiter', { id: 58 })
    assert.equal(forceLongAlready.ok, true)
    assert.match(forceLongAlready.message, /already running/i)
    assert.ok(forceLongAlready.message.length <= 400)
  })
})

describe('panel state compaction, poll decoupling & view freshness', () => {
  test('compacts 1,000+ multi-KB UTF-8 learned entries and oversized telemetry under 192 KiB while preserving learnedTotalCount', () => {
    const busy = makeBusyQueueState()
    const multiKbCmd = `sh -c set -e\n${'🚀測試ビルド && go test ./... && '.repeat(80)}`
    const hugeLearned = Array.from({ length: 1100 }, (_, i) => ({
      key: `git:/repos/monorepo-${i}/.git\n.\n${multiKbCmd}--shard=${i}`,
      display: `monorepo-${i} · ${multiKbCmd}--shard=${i}`,
      label: `${multiKbCmd}--shard=${i}`,
      sampleCount: 1100 - i,
      estimateMB: 2048,
      estimateSource: 'learned-p90',
      lastPeakMB: 1800,
      avgDurationMs: 12000,
      lastSeen: new Date().toISOString()
    }))
    const hugeTelemetry = Array.from({ length: 30 }, (_, i) => ({
      timestamp: new Date(Date.now() - i * 1000).toISOString(),
      label: `run-${i}: ${multiKbCmd}`,
      key: `key-${i}: ${multiKbCmd}`,
      policy: 'learned',
      estimateMB: 2048,
      estimateSource: 'learned-p90',
      peakMB: 1700,
      waitMs: 500,
      durationMs: 4000,
      exitCode: 0,
      outcome: 'ok'
    }))

    const oversized = {
      ...busy,
      status: {
        ...busy.status!,
        testProcesses: [{ pid: 100, elapsed: '01:00', command: multiKbCmd }],
        composeProjects: [{ project: 'stack', containers: 5, oldestStatus: 'Up 1 hour' }]
      },
      stats: {
        ...busy.stats!,
        learnedTotalCount: 1100,
        learned: hugeLearned,
        telemetry: {
          ...busy.stats!.telemetry,
          recent: hugeTelemetry
        }
      }
    }

    const rawBytes = Buffer.byteLength(JSON.stringify(oversized), 'utf8')
    assert.ok(rawBytes > 1024 * 1024, `expected oversized input > 1 MiB, got ${rawBytes}`)

    const compacted = compactViewStateForPanel(oversized)
    const compactedBytes = Buffer.byteLength(JSON.stringify(compacted), 'utf8')
    assert.ok(
      compactedBytes <= PANEL_STATE_MAX_BYTES,
      `compacted payload ${compactedBytes} bytes exceeds ${PANEL_STATE_MAX_BYTES}`
    )
    assert.equal(compacted.stats?.learnedTotalCount, 1100)
    assert.ok((compacted.stats?.learned.length ?? 0) <= STATS_LEARNED_LIMIT)
    assert.ok((compacted.stats?.learned.length ?? 0) > 0)
    assert.equal(compacted.stats?.telemetry.recent.length, 10)
    assert.equal(compacted.stats?.telemetry.recent[0].key, '')
    assert.equal(compacted.status?.testProcesses, undefined)
    assert.equal(compacted.status?.composeProjects, undefined)
    assert.equal(compacted.status?.running[0].key, undefined)
    assert.equal(compacted.stats?.learned[0].label, '')
    assert.ok(!compacted.stats!.learned[0].display.includes('\n'))

    // Tight byte budget forces progressive trimming of learned entries while preserving learnedTotalCount.
    const tightMax = 8 * 1024
    const tight = compactViewStateForPanel(oversized, tightMax)
    const tightBytes = Buffer.byteLength(JSON.stringify(tight), 'utf8')
    assert.ok(tightBytes <= tightMax, `tight payload ${tightBytes} exceeds ${tightMax}`)
    assert.equal(tight.stats?.learnedTotalCount, 1100)
  })

  test('decouples stats from idle 5s polls, refreshes stats on job completion or 60s cadence, and refreshes stale berth.view.get', async () => {
    const busy = makeBusyQueueState()
    const idle = {
      ...busy.status!,
      heldMB: 0,
      remainingMB: busy.status!.budgetMB,
      running: [],
      waiting: []
    }
    let currentTime = 1_700_000_000_000
    let currentStatus = busy.status!
    const calls: string[][] = []

    const host = mockHost({
      capabilities: ['settings:own'],
      settings: { enableOrcaHook: true, pollIntervalMs: 5000 }
    })

    worker = await mountWorker(
      makeWorkerModule({
        env: { BERTH_HOME: '/tmp/berth-decouple' },
        platform: 'darwin',
        arch: 'arm64',
        homedir: () => '/Users/dev',
        now: () => currentTime,
        isExecutable: (p) => p === '/tmp/berth-decouple/bin/berth',
        exec: async (_bin, args): Promise<ExecResult> => {
          calls.push([...args])
          if (args[0] === 'version') {
            return { exitCode: 0, stdout: JSON.stringify({ version: PLUGIN_VERSION }), stderr: '' }
          }
          if (args[0] === 'status') {
            return { exitCode: 0, stdout: JSON.stringify(currentStatus), stderr: '' }
          }
          if (args[0] === 'stats') {
            return {
              exitCode: 0,
              stdout: JSON.stringify({ ...busy.stats!, learnedTotalCount: 683 }),
              stderr: ''
            }
          }
          if (args[0] === 'doctor') {
            return { exitCode: 0, stdout: JSON.stringify(busy.doctor), stderr: '' }
          }
          return { exitCode: 1, stdout: '', stderr: 'unexpected' }
        }
      }),
      { host }
    )

    // Initial load calls status, stats --json --limit 200, and doctor.
    const initial = await worker.request('berth.view.get')
    assert.equal(initial.stats?.learnedTotalCount, 683)
    const statsCallsAfterInit = calls.filter((c) => c[0] === 'stats')
    assert.equal(statsCallsAfterInit.length, 1)
    assert.deepEqual(statsCallsAfterInit[0], ['stats', '--json', '--limit', String(STATS_LEARNED_LIMIT)])

    // Fresh berth.view.get (2s later < 5s pollIntervalMs) uses cache with no extra CLI calls.
    currentTime += 2000
    const countBeforeFreshGet = calls.length
    await worker.request('berth.view.get')
    assert.equal(calls.length, countBeforeFreshGet)

    // Idle/steady 5s poll runs status only — skips stats and doctor.
    currentTime += 3000
    const statsBeforeIdlePoll = calls.filter((c) => c[0] === 'stats').length
    const statusBeforeIdlePoll = calls.filter((c) => c[0] === 'status').length
    await controller!.refresh(false)
    assert.equal(calls.filter((c) => c[0] === 'status').length, statusBeforeIdlePoll + 1)
    assert.equal(calls.filter((c) => c[0] === 'stats').length, statsBeforeIdlePoll)

    // Stale berth.view.get (6s >= 5s pollIntervalMs) triggers refresh(false) (status only when unchanged).
    currentTime += 6000
    const statusBeforeStaleGet = calls.filter((c) => c[0] === 'status').length
    const statsBeforeStaleGet = calls.filter((c) => c[0] === 'stats').length
    await worker.request('berth.view.get')
    assert.equal(calls.filter((c) => c[0] === 'status').length, statusBeforeStaleGet + 1)
    assert.equal(calls.filter((c) => c[0] === 'stats').length, statsBeforeStaleGet)

    // When running job finishes (busy -> idle), next poll triggers stats --json --limit 200.
    currentTime += 5000
    currentStatus = idle
    const statsBeforeFinish = calls.filter((c) => c[0] === 'stats').length
    await controller!.refresh(false)
    assert.equal(calls.filter((c) => c[0] === 'stats').length, statsBeforeFinish + 1)

    // Another idle 5s poll skips stats again.
    currentTime += 5000
    const statsAfterFinish = calls.filter((c) => c[0] === 'stats').length
    await controller!.refresh(false)
    assert.equal(calls.filter((c) => c[0] === 'stats').length, statsAfterFinish)

    // After 60s cadence, stats is refreshed automatically.
    currentTime += STATS_REFRESH_INTERVAL_MS
    await controller!.refresh(false)
    assert.equal(calls.filter((c) => c[0] === 'stats').length, statsAfterFinish + 1)
  })

  test('serializes slow in-flight 5s status poll with concurrent berth.refresh so fresh stats are never clobbered', async () => {
    const busy = makeBusyQueueState()
    let currentTime = 1_700_000_000_000
    let statsSampleTotal = 10
    let inFlightStatusCalls = 0
    let maxConcurrentStatusCalls = 0
    let releaseSlowPollStatus: (() => void) | null = null
    let slowPollArmed = false
    let slowPollEntered!: () => void
    const slowPollEnteredPromise = new Promise<void>((res) => {
      slowPollEntered = res
    })

    const host = mockHost({
      capabilities: ['settings:own'],
      settings: { enableOrcaHook: true, pollIntervalMs: 5000 }
    })

    worker = await mountWorker(
      makeWorkerModule({
        env: { BERTH_HOME: '/tmp/berth-serialize-poll' },
        platform: 'darwin',
        arch: 'arm64',
        homedir: () => '/Users/dev',
        now: () => currentTime,
        isExecutable: (p) => p === '/tmp/berth-serialize-poll/bin/berth',
        exec: async (_bin, args): Promise<ExecResult> => {
          if (args[0] === 'version') {
            return { exitCode: 0, stdout: JSON.stringify({ version: PLUGIN_VERSION }), stderr: '' }
          }
          if (args[0] === 'status') {
            inFlightStatusCalls++
            maxConcurrentStatusCalls = Math.max(maxConcurrentStatusCalls, inFlightStatusCalls)
            try {
              if (slowPollArmed) {
                slowPollArmed = false
                slowPollEntered()
                await new Promise<void>((res) => {
                  releaseSlowPollStatus = res
                })
              }
              return { exitCode: 0, stdout: JSON.stringify(busy.status), stderr: '' }
            } finally {
              inFlightStatusCalls--
            }
          }
          if (args[0] === 'stats') {
            return {
              exitCode: 0,
              stdout: JSON.stringify({ ...busy.stats!, learnedTotalCount: statsSampleTotal }),
              stderr: ''
            }
          }
          if (args[0] === 'doctor') {
            return { exitCode: 0, stdout: JSON.stringify(busy.doctor), stderr: '' }
          }
          return { exitCode: 1, stdout: '', stderr: 'unexpected' }
        }
      }),
      { host }
    )

    // Complete initial refresh (learnedTotalCount = 10).
    const initial = await worker.request('berth.view.get')
    assert.equal(initial.stats?.learnedTotalCount, 10)

    // Start a slow 5s status-only poll (`forceStats: false`) while stats has updated upstream to 99.
    currentTime += 5000
    statsSampleTotal = 99
    slowPollArmed = true
    const pollPromise = controller!.refresh(false)
    await slowPollEnteredPromise

    // Trigger explicit `berth.refresh` (`forceStats: true`) while the 5s status-only poll is still in flight.
    const manualRefreshPromise = worker.request('berth.refresh', { includeDoctor: false })

    // Give microtasks a chance to run; manual refresh must queue rather than running concurrently.
    await Promise.resolve()
    assert.equal(maxConcurrentStatusCalls, 1, 'performRefresh must never run concurrently')

    // Let the slow status-only poll finish; the queued forced refresh runs immediately afterwards.
    releaseSlowPollStatus!()
    const [, refreshedView] = await Promise.all([pollPromise, manualRefreshPromise])

    assert.equal(maxConcurrentStatusCalls, 1)
    assert.equal(refreshedView.stats?.learnedTotalCount, 99)
    assert.equal(controller!.getState().stats?.learnedTotalCount, 99)

    const statePosts = worker.posts.filter((p) => p.event === 'berth.state')
    assert.ok(statePosts.length >= 2)
    const lastPostedState = statePosts[statePosts.length - 1].payload as typeof refreshedView
    assert.equal(lastPostedState.stats?.learnedTotalCount, 99)
  })

  test('runs a post-reset refresh after in-flight forced refresh when berth.resetStats completes', async () => {
    const busy = makeBusyQueueState()
    let currentTime = 1_700_000_000_000
    let isReset = false
    let releasePreResetStats: (() => void) | null = null
    let armSlowStats = false
    let slowStatsEntered!: () => void
    const slowStatsEnteredPromise = new Promise<void>((res) => {
      slowStatsEntered = res
    })
    const events: string[] = []

    const host = mockHost({
      capabilities: ['settings:own'],
      settings: { enableOrcaHook: true, pollIntervalMs: 5000 }
    })

    worker = await mountWorker(
      makeWorkerModule({
        env: { BERTH_HOME: '/tmp/berth-serialize-reset' },
        platform: 'darwin',
        arch: 'arm64',
        homedir: () => '/Users/dev',
        now: () => currentTime,
        isExecutable: (p) => p === '/tmp/berth-serialize-reset/bin/berth',
        exec: async (_bin, args): Promise<ExecResult> => {
          if (args[0] === 'version') {
            return { exitCode: 0, stdout: JSON.stringify({ version: PLUGIN_VERSION }), stderr: '' }
          }
          if (args[0] === 'status') {
            return { exitCode: 0, stdout: JSON.stringify(busy.status), stderr: '' }
          }
          if (args[0] === 'stats' && args.includes('--reset')) {
            isReset = true
            events.push('stats:reset')
            return { exitCode: 0, stdout: '{}', stderr: '' }
          }
          if (args[0] === 'stats') {
            const snapshotReset = isReset
            events.push(snapshotReset ? 'stats:fetch:post-reset' : 'stats:fetch:pre-reset')
            if (armSlowStats) {
              armSlowStats = false
              slowStatsEntered()
              await new Promise<void>((res) => {
                releasePreResetStats = res
              })
            }
            const payload = snapshotReset
              ? {
                  ...busy.stats!,
                  learnedTotalCount: 0,
                  learned: []
                }
              : {
                  ...busy.stats!,
                  learnedTotalCount: busy.stats!.learned.length,
                  learned: busy.stats!.learned
                }
            return { exitCode: 0, stdout: JSON.stringify(payload), stderr: '' }
          }
          if (args[0] === 'doctor') {
            return { exitCode: 0, stdout: JSON.stringify(busy.doctor), stderr: '' }
          }
          return { exitCode: 1, stdout: '', stderr: 'unexpected' }
        }
      }),
      { host }
    )

    const initial = await worker.request('berth.view.get')
    assert.ok((initial.stats?.learned.length ?? 0) > 0)
    events.length = 0

    // Start a forced refresh BEFORE `berth.resetStats` runs; hold it inside its pre-reset stats fetch.
    currentTime += 1000
    armSlowStats = true
    const inFlightForced = worker.request('berth.refresh', { includeDoctor: false })
    await slowStatsEnteredPromise

    // Now invoke `berth.resetStats`: `stats --reset` finishes while `inFlightForced` is still running.
    const resetPromise = worker.request('berth.resetStats')
    // Let `stats --reset` complete and enqueue its post-mutation refresh before releasing `inFlightForced`.
    await new Promise((res) => setTimeout(res, 10))
    assert.ok(events.includes('stats:reset'))

    releasePreResetStats!()
    const [, resetResult] = await Promise.all([inFlightForced, resetPromise])

    assert.equal(resetResult.ok, true)
    assert.equal(resetResult.state.stats?.learned.length, 0)
    assert.equal(resetResult.state.stats?.learnedTotalCount, 0)
    assert.equal(controller!.getState().stats?.learned.length, 0)

    const resetIdx = events.indexOf('stats:reset')
    const postResetFetchIdx = events.indexOf('stats:fetch:post-reset')
    assert.ok(postResetFetchIdx > resetIdx, `expected post-reset stats fetch after reset, got ${events.join(' -> ')}`)

    const statePosts = worker.posts.filter((p) => p.event === 'berth.state')
    const lastPosted = statePosts[statePosts.length - 1].payload as typeof initial
    assert.equal(lastPosted.stats?.learned.length, 0)
    assert.equal(lastPosted.stats?.learnedTotalCount, 0)
  })

  test('falls back to stats --json when legacy binary rejects --limit, caches capability per binary/daemon version, and avoids 5s tight retry loops on stats error', async () => {
    const busy = makeBusyQueueState()
    const idle = {
      ...busy.status!,
      heldMB: 0,
      remainingMB: busy.status!.budgetMB,
      running: [],
      waiting: []
    }
    let currentTime = 1_700_000_000_000
    let binaryVersion = '0.1.4'
    let daemonVersion = '0.1.4'
    let failAllStats = false
    let currentStatus = busy.status!
    const statsArgsCalls: string[][] = []

    const legacyLearned = Array.from({ length: 260 }, (_, i) => ({
      key: `git:/repos/app/.git\n.\nnpm test -- shard-${i}`,
      display: `app · npm test -- shard-${i}`,
      label: `npm test -- shard-${i}`,
      sampleCount: 300 - i,
      estimateMB: 1536,
      estimateSource: 'learned-p90',
      lastPeakMB: 1200,
      avgDurationMs: 4000,
      lastSeen: new Date().toISOString()
    }))

    const host = mockHost({
      capabilities: ['settings:own'],
      settings: { enableOrcaHook: true, pollIntervalMs: 5000 }
    })

    worker = await mountWorker(
      makeWorkerModule({
        env: { BERTH_HOME: '/tmp/berth-legacy-limit' },
        platform: 'darwin',
        arch: 'arm64',
        homedir: () => '/Users/dev',
        now: () => currentTime,
        isExecutable: (p) => p === '/tmp/berth-legacy-limit/bin/berth',
        exec: async (_bin, args): Promise<ExecResult> => {
          if (args[0] === 'version') {
            return { exitCode: 0, stdout: JSON.stringify({ version: binaryVersion }), stderr: '' }
          }
          if (args[0] === 'status') {
            return {
              exitCode: 0,
              stdout: JSON.stringify({ ...currentStatus, daemonVersion }),
              stderr: ''
            }
          }
          if (args[0] === 'stats') {
            statsArgsCalls.push([...args])
            if (failAllStats) {
              return { exitCode: 1, stdout: '', stderr: 'berth stats: corrupted store' }
            }
            if (args.includes('--limit') && binaryVersion === '0.1.4') {
              return {
                exitCode: 2,
                stdout: '',
                stderr: 'flag provided but not defined: -limit\n'
              }
            }
            return {
              exitCode: 0,
              stdout: JSON.stringify({
                ...busy.stats!,
                learnedTotalCount: args.includes('--limit') ? 260 : undefined,
                learned: args.includes('--limit') ? legacyLearned.slice(0, STATS_LEARNED_LIMIT) : legacyLearned
              }),
              stderr: ''
            }
          }
          if (args[0] === 'doctor') {
            return {
              exitCode: 0,
              stdout: JSON.stringify({ ...busy.doctor!, version: daemonVersion }),
              stderr: ''
            }
          }
          return { exitCode: 1, stdout: '', stderr: 'unexpected' }
        }
      }),
      { host }
    )

    // 1. Initial refresh on v0.1.4 tries --limit 200, gets exit 2, immediately retries ['stats', '--json'], and compacts < 192 KiB.
    const initial = await worker.request('berth.view.get')
    assert.deepEqual(statsArgsCalls, [
      ['stats', '--json', '--limit', String(STATS_LEARNED_LIMIT)],
      ['stats', '--json']
    ])
    assert.equal(initial.stats?.learnedTotalCount, 260)
    assert.equal(initial.stats?.learned.length, STATS_LEARNED_LIMIT)
    assert.ok(Buffer.byteLength(JSON.stringify(initial), 'utf8') <= PANEL_STATE_MAX_BYTES)

    // 2. Subsequent 60s refresh on same v0.1.4 binary uses cached capability and skips --limit directly.
    statsArgsCalls.length = 0
    currentTime += STATS_REFRESH_INTERVAL_MS
    await controller!.refresh(false)
    assert.deepEqual(statsArgsCalls, [['stats', '--json']])

    // 3. Upgrading binary/daemon to 0.1.5 automatically re-enables --limit 200.
    statsArgsCalls.length = 0
    binaryVersion = '0.1.5'
    daemonVersion = '0.1.5'
    currentTime += STATS_REFRESH_INTERVAL_MS
    const upgraded = await controller!.refresh(false)
    assert.deepEqual(statsArgsCalls, [['stats', '--json', '--limit', String(STATS_LEARNED_LIMIT)]])
    assert.equal(upgraded.stats?.learnedTotalCount, 260)

    // 4. Genuine stats CLI failure when state.stats === null does NOT cause a 5s tight retry loop.
    statsArgsCalls.length = 0
    failAllStats = true
    currentStatus = busy.status!
    // Simulate missing -> present reset so state.stats starts null with failing stats CLI.
    const hostFail = mockHost({
      capabilities: ['settings:own'],
      settings: { enableOrcaHook: true, pollIntervalMs: 5000 }
    })
    await worker.deactivate()
    controller?.dispose()
    worker = await mountWorker(
      makeWorkerModule({
        env: { BERTH_HOME: '/tmp/berth-legacy-limit' },
        platform: 'darwin',
        arch: 'arm64',
        homedir: () => '/Users/dev',
        now: () => currentTime,
        isExecutable: (p) => p === '/tmp/berth-legacy-limit/bin/berth',
        exec: async (_bin, args): Promise<ExecResult> => {
          if (args[0] === 'version') {
            return { exitCode: 0, stdout: JSON.stringify({ version: PLUGIN_VERSION }), stderr: '' }
          }
          if (args[0] === 'status') {
            return { exitCode: 0, stdout: JSON.stringify(currentStatus), stderr: '' }
          }
          if (args[0] === 'stats') {
            statsArgsCalls.push([...args])
            return { exitCode: 1, stdout: '', stderr: 'berth stats: store locked' }
          }
          if (args[0] === 'doctor') {
            return { exitCode: 0, stdout: JSON.stringify(busy.doctor), stderr: '' }
          }
          return { exitCode: 1, stdout: '', stderr: 'unexpected' }
        }
      }),
      { host: hostFail }
    )

    const failedInitial = await worker.request('berth.view.get')
    assert.equal(failedInitial.stats, null)
    assert.equal(statsArgsCalls.length, 1)

    // Passive 5s polls do NOT re-spawn failing stats while < 60s has elapsed.
    currentTime += 5000
    await controller!.refresh(false)
    currentTime += 5000
    await controller!.refresh(false)
    assert.equal(statsArgsCalls.length, 1, '5s polls must not tight-loop failing stats')

    // Job completion still triggers a retry immediately.
    currentTime += 5000
    currentStatus = idle
    await controller!.refresh(false)
    assert.equal(statsArgsCalls.length, 2, 'job completion should retry stats')

    // 60s cadence also retries stats.
    currentTime += STATS_REFRESH_INTERVAL_MS
    await controller!.refresh(false)
    assert.equal(statsArgsCalls.length, 3, '60s cadence should retry stats')
  })

  test('all RPC handlers and panel posts emit strict Orca JsonValue objects with zero undefined own properties', async () => {
    function assertStrictJsonValue(val: unknown, keyPath = 'root'): void {
      if (val === null || typeof val === 'string' || typeof val === 'boolean') {
        return
      }
      if (typeof val === 'number') {
        assert.ok(Number.isFinite(val), `Non-finite number at ${keyPath}: ${String(val)}`)
        return
      }
      if (Array.isArray(val)) {
        val.forEach((item, idx) => assertStrictJsonValue(item, `${keyPath}[${idx}]`))
        return
      }
      assert.equal(typeof val, 'object', `Non-JSON primitive/function at ${keyPath}: ${typeof val}`)
      const proto = Object.getPrototypeOf(val)
      assert.ok(proto === Object.prototype || proto === null, `Non-plain object at ${keyPath}`)
      for (const k of Object.keys(val as Record<string, unknown>)) {
        const child = (val as Record<string, unknown>)[k]
        assert.notEqual(
          child,
          undefined,
          `Own property "${k}" at ${keyPath}.${k} is undefined (rejected by Orca strict JsonValue validator)`
        )
        assertStrictJsonValue(child, `${keyPath}.${k}`)
      }
    }

    // Unit-check sanitizeStrictJson & compactViewStateForPanel with missing doctor.checks[].path and NaN/undefined.
    const rawBusy = makeBusyQueueState()
    const compacted = compactViewStateForPanel({
      ...rawBusy,
      stats: {
        ...rawBusy.stats!,
        p90SafetyMargin: Number.NaN
      }
    })
    assertStrictJsonValue(compacted, 'compacted')
    const metricsCheck = compacted.doctor!.checks.find((c) => c.id === 'metrics')!
    assert.equal('path' in metricsCheck, false, 'omitted DoctorCheck.path must not exist as { path: undefined }')
    assert.deepEqual(sanitizeStrictJson({ a: 1, b: undefined, c: [1, undefined, Number.POSITIVE_INFINITY] }), {
      a: 1,
      c: [1, null, 0]
    })

    // Integration-check idle, single-flight coalesced, post-in-flight queued, error, and action RPCs.
    const host = mockHost({
      capabilities: ['settings:own'],
      settings: { enableOrcaHook: true, pollIntervalMs: 5000 }
    })

    let failStatus = false
    let gateStatus: (() => void) | null = null
    let currentTime = 1_700_000_000_000

    worker = await mountWorker(
      makeWorkerModule({
        env: { BERTH_HOME: '/tmp/berth-strict-json' },
        platform: 'darwin',
        arch: 'arm64',
        homedir: () => '/Users/dev',
        now: () => currentTime,
        isExecutable: (p) => p === '/tmp/berth-strict-json/bin/berth',
        exec: async (_bin, args): Promise<ExecResult> => {
          if (args[0] === 'version') {
            return { exitCode: 0, stdout: JSON.stringify({ version: PLUGIN_VERSION }), stderr: '' }
          }
          if (args[0] === 'status') {
            if (gateStatus) {
              await new Promise<void>((resolve) => {
                const prev = gateStatus
                gateStatus = () => {
                  prev?.()
                  resolve()
                }
              })
            }
            if (failStatus) {
              return { exitCode: 1, stdout: '', stderr: 'daemon unavailable' }
            }
            const statusNoCpus = { ...rawBusy.status!, cpus: undefined, maxCpuPct: undefined }
            return { exitCode: 0, stdout: JSON.stringify(statusNoCpus), stderr: '' }
          }
          if (args[0] === 'stats') {
            return { exitCode: 0, stdout: JSON.stringify(rawBusy.stats), stderr: '' }
          }
          if (args[0] === 'doctor') {
            return { exitCode: 0, stdout: JSON.stringify(rawBusy.doctor), stderr: '' }
          }
          if (args[0] === 'setup') {
            return { exitCode: 1, stdout: '', stderr: 'setup error' }
          }
          if (args[0] === 'queue') {
            return {
              exitCode: 1,
              stdout: JSON.stringify({
                ok: false,
                alreadyFinished: true,
                terminalState: 'completed',
                outcome: 'ok',
                message: 'job already finished (ok, exit 0)'
              }),
              stderr: ''
            }
          }
          if (args[0] === 'release') {
            return { exitCode: 0, stdout: '', stderr: '' }
          }
          return { exitCode: 1, stdout: '', stderr: 'unexpected' }
        }
      }),
      { host }
    )

    // 1. Initial berth.view.get & idle berth.refresh (with doctor checks lacking path)
    assertStrictJsonValue(await worker.request('berth.view.get'), 'view.get')
    assertStrictJsonValue(await worker.request('berth.refresh', { includeDoctor: true }), 'refresh.idle')
    assertStrictJsonValue(await worker.request('berth.refresh', { includeDoctor: false }), 'refresh.noDoctor')

    // 2. Single-flight coalesced + post-in-flight queued berth.refresh
    currentTime += 6000
    let releaseGate!: () => void
    gateStatus = () => {}
    const gatePromise = new Promise<void>((resolve) => {
      releaseGate = resolve
    })
    gateStatus = () => {
      gateStatus = null
      releaseGate()
    }
    let unblockCli!: () => void
    const cliBlock = new Promise<void>((res) => {
      unblockCli = res
    })
    await worker.deactivate()
    controller?.dispose()

    let blockStatusOnce = true
    worker = await mountWorker(
      makeWorkerModule({
        env: { BERTH_HOME: '/tmp/berth-strict-json' },
        platform: 'darwin',
        arch: 'arm64',
        homedir: () => '/Users/dev',
        now: () => currentTime,
        isExecutable: (p) => p === '/tmp/berth-strict-json/bin/berth',
        exec: async (_bin, args): Promise<ExecResult> => {
          if (args[0] === 'version') {
            return { exitCode: 0, stdout: JSON.stringify({ version: PLUGIN_VERSION }), stderr: '' }
          }
          if (args[0] === 'status') {
            if (blockStatusOnce) {
              blockStatusOnce = false
              await cliBlock
            }
            if (failStatus) {
              return { exitCode: 1, stdout: '', stderr: 'daemon unavailable' }
            }
            return { exitCode: 0, stdout: JSON.stringify(rawBusy.status), stderr: '' }
          }
          if (args[0] === 'stats') {
            return { exitCode: 0, stdout: JSON.stringify(rawBusy.stats), stderr: '' }
          }
          if (args[0] === 'doctor') {
            return { exitCode: 0, stdout: JSON.stringify(rawBusy.doctor), stderr: '' }
          }
          if (args[0] === 'setup') {
            return { exitCode: 1, stdout: '', stderr: 'setup failed (non-json stdout)' }
          }
          if (args[0] === 'queue') {
            return {
              exitCode: 1,
              stdout: JSON.stringify({
                ok: false,
                alreadyFinished: true,
                terminalState: 'completed',
                outcome: 'ok',
                message: 'job already finished (ok, exit 0)'
              }),
              stderr: ''
            }
          }
          if (args[0] === 'release') {
            return { exitCode: 0, stdout: '', stderr: '' }
          }
          return { exitCode: 1, stdout: '', stderr: 'unexpected' }
        }
      }),
      { host }
    )

    const pCoalescedA = worker.request('berth.view.get')
    const pCoalescedB = worker.request('berth.view.get')
    const pQueuedRefresh1 = worker.request('berth.refresh', { includeDoctor: false })
    const pQueuedRefresh2 = worker.request('berth.refresh', { includeDoctor: true })
    unblockCli()
    const [resA, resB, resQ1, resQ2] = await Promise.all([
      pCoalescedA,
      pCoalescedB,
      pQueuedRefresh1,
      pQueuedRefresh2
    ])
    assertStrictJsonValue(resA, 'view.get.coalescedA')
    assertStrictJsonValue(resB, 'view.get.coalescedB')
    assertStrictJsonValue(resQ1, 'refresh.queued1')
    assertStrictJsonValue(resQ2, 'refresh.queued2')
    void gatePromise

    // 3. Error path on berth.refresh and action RPCs (including setup: null when stdout is empty)
    failStatus = true
    assertStrictJsonValue(await worker.request('berth.refresh', { includeDoctor: true }), 'refresh.error')
    assertStrictJsonValue(await worker.request('berth.setupHooks'), 'setupHooks.nonJson')
    assertStrictJsonValue(await worker.request('berth.removeHooks'), 'removeHooks.nonJson')
    assertStrictJsonValue(await worker.request('berth.bumpWaiter', { id: 17 }), 'bumpWaiter')
    assertStrictJsonValue(await worker.request('berth.forceWaiter', { id: 17 }), 'forceWaiter')
    assertStrictJsonValue(await worker.request('berth.releaseLease', { label: 'local-compose-stack' }), 'releaseLease')
    assertStrictJsonValue(await worker.request('berth.resetStats'), 'resetStats')
    assertStrictJsonValue(await worker.request('berth.selectTab', { tab: 'weights' }), 'selectTab')

    for (let i = 0; i < worker.posts.length; i++) {
      assertStrictJsonValue(worker.posts[i].payload, `posts[${i}].payload`)
    }
  })
})
