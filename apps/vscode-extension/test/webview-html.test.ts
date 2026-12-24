import * as assert from 'node:assert/strict'
import { describe, it } from 'node:test'
import type { BerthViewState } from '../src/types'
import { buildWebviewDocument, createNonce, escapeHtml, renderPanelBody } from '../src/webviewHtml'

function sampleState(): BerthViewState {
  return {
    binary: {
      status: 'ready',
      path: '/usr/local/bin/berth',
      version: '0.1.0',
      expectedVersion: '0.1.0',
      platform: 'darwin',
      arch: 'arm64',
      berthHome: '/tmp/berth'
    },
    status: {
      daemonVersion: '0.1.0',
      mode: 'daemon',
      policy: 'learned',
      budgetMB: 4096,
      heldMB: 1024,
      remainingMB: 3072,
      minFreePct: 25,
      settleSec: 30,
      maxCpuPct: 0,
      cpuPct: 34,
      cpus: 10,
      memory: {
        freePct: 50,
        pressure: 'normal',
        totalBytes: 17179869184,
        freeSource: 'memory_pressure',
        pressureSource: 'sysctl',
        cpuPct: 34,
        cpus: 10,
        cpuSupported: true
      },
      running: [
        {
          id: 1,
          label: '<script>alert("xss")</script>',
          estimateMB: 1024,
          currentMB: 512,
          estimateSource: 'learned-p90',
          since: '2026-01-01T00:00:00Z',
          elapsedSec: 10
        }
      ],
      leases: [
        {
          id: 2,
          label: 'stack "dev" & <api>',
          weightMB: 1024,
          since: '2026-01-01T00:00:00Z',
          expiresAt: '2026-01-01T00:30:00Z',
          heldSec: 60,
          expiresInSec: 1740
        }
      ],
      waiting: []
    },
    stats: {
      policy: 'learned',
      minSamples: 3,
      p90SafetyMargin: 1.1,
      learned: [
        {
          key: 'k1',
          display: 'repo · <b>go test</b>',
          label: 'go test',
          sampleCount: 4,
          estimateMB: 1024,
          estimateSource: 'learned-p90',
          lastPeakMB: 900
        }
      ],
      telemetry: {
        totalRuns: 4,
        learnedRuns: 4,
        staticRuns: 0,
        coveragePct: 100,
        avgErrorMB: 20,
        totalWaitMs: 0,
        criticalExcursions: 0,
        recent: []
      },
      shadow: {
        totalRuns: 0,
        coveragePct: 0,
        wouldWaitCount: 0,
        recent: []
      }
    },
    doctor: {
      ok: true,
      version: '0.1.0',
      os: 'darwin',
      arch: 'arm64',
      berthHome: '/tmp/berth',
      checks: [
        { id: 'metrics', status: 'ok', summary: 'proc_pid_rusage' },
        { id: 'hook.claude', status: 'ok', installed: true, summary: 'installed' }
      ]
    },
    statusBar: { text: '$(pulse) Berth 1.0/4.0 GB · 1 run', severity: 'normal', tooltip: '1 run' },
    lastUpdatedAt: Date.parse('2026-01-01T00:01:00Z'),
    error: null
  }
}

describe('webview HTML rendering and security', () => {
  it('emits strict Content-Security-Policy with unique nonce and VS Code theme variables', () => {
    const nonce = createNonce()
    const body = renderPanelBody(sampleState(), 'queue', { column: 'samples', direction: 'desc' }, null, null)
    const html = buildWebviewDocument(nonce, body)

    assert.match(html, new RegExp(`default-src 'none'; style-src 'unsafe-inline'; script-src 'nonce-${nonce}';`))
    assert.match(html, new RegExp(`<script nonce="${nonce}">`))
    assert.match(html, /var\(--vscode-foreground\)/)
    assert.match(html, /var\(--vscode-button-background\)/)
  })

  it('escapes untrusted HTML across queue labels, lease attributes, and learned commands', () => {
    const queueBody = renderPanelBody(sampleState(), 'queue', { column: 'samples', direction: 'desc' }, null, null)
    assert.ok(queueBody.includes('CPU Load'))
    assert.ok(queueBody.includes('CPU 34% · 10 cores (info)'))
    assert.ok(!queueBody.includes('CPU busy'))
    assert.ok(!queueBody.includes('<script>alert("xss")</script>'))
    assert.ok(queueBody.includes('&lt;script&gt;alert(&quot;xss&quot;)&lt;/script&gt;'))
    assert.ok(queueBody.includes('data-label="stack &quot;dev&quot; &amp; &lt;api&gt;"'))

    const weightsBody = renderPanelBody(sampleState(), 'weights', { column: 'samples', direction: 'desc' }, null, null)
    assert.ok(!weightsBody.includes('<b>go test</b>'))
    assert.ok(weightsBody.includes('&lt;b&gt;go test&lt;/b&gt;'))
    assert.equal(escapeHtml(`a&b<c>d"e'f`), 'a&amp;b&lt;c&gt;d&quot;e&#39;f')
  })

  it('renders all four tabs including setup actions and doctor checks', () => {
    const sort = { column: 'samples' as const, direction: 'desc' as const }
    const telemetryBody = renderPanelBody(sampleState(), 'telemetry', sort, null, null)
    assert.ok(telemetryBody.includes('P90 coverage'))
    assert.ok(telemetryBody.includes('100.0%'))

    const setupBody = renderPanelBody(sampleState(), 'setup', sort, null, null)
    assert.ok(setupBody.includes('data-action="setupHooks"'))
    assert.ok(setupBody.includes('data-action="removeHooks"'))
    assert.ok(setupBody.includes('data-action="openTui"'))
    assert.ok(setupBody.includes('proc_pid_rusage'))
  })

  it('renders Waiting Queue Bump and Force Run buttons, promoted/forced/non-blocking badges, and hides buttons when waiter id is absent', () => {
    const state = sampleState()
    state.status!.running[0].forced = true
    state.status!.running[0].nonBlocking = true
    state.status!.leases[0].forced = true
    state.status!.leases[0].nonBlocking = true
    state.status!.waiting = [
      {
        id: 11,
        position: 1,
        label: 'promoted-job',
        priority: 'background',
        promoted: true,
        estimateMB: 2048,
        queuedAt: '2026-01-01T00:00:00Z',
        reason: 'budget full'
      },
      {
        id: 12,
        position: 2,
        label: 'second-job',
        priority: 'background',
        promoted: false,
        estimateMB: 1024,
        queuedAt: '2026-01-01T00:00:05Z',
        reason: 'queued behind #1'
      },
      {
        position: 3,
        label: 'legacy-job',
        priority: 'background',
        estimateMB: 1024,
        queuedAt: '2026-01-01T00:00:09Z',
        reason: 'legacy daemon'
      }
    ]

    const html = renderPanelBody(state, 'queue', { column: 'samples', direction: 'desc' }, null, null)
    assert.ok(html.includes('>forced</span>'))
    assert.ok(html.includes('>non-blocking</span>'))
    assert.ok(html.includes('non-blocking · expires in'))
    assert.ok(html.includes('>promoted</span>'))
    assert.ok(html.includes('data-action="bumpWaiter" data-id="11" disabled'))
    assert.ok(html.includes('data-action="bumpWaiter" data-id="12">Bump</button>'))
    assert.ok(html.includes('data-action="forceWaiter" data-id="12">Force Run</button>'))
    assert.ok(!html.includes('data-id="undefined"'))
  })
})
