import { deriveStatusBar, type BerthViewState } from './status'

const FIXED_NOW_MS = Date.UTC(2026, 11, 16, 12, 0, 0)

function isoAgo(secondsAgo: number): string {
  return new Date(FIXED_NOW_MS - secondsAgo * 1000).toISOString()
}

function isoAhead(secondsAhead: number): string {
  return new Date(FIXED_NOW_MS + secondsAhead * 1000).toISOString()
}

export function makeBusyQueueState(): BerthViewState {
  const binary = {
    status: 'ready' as const,
    path: '/Users/dev/Library/Application Support/berth/bin/berth',
    version: '0.1.0',
    expectedVersion: '0.1.0',
    platform: 'darwin',
    arch: 'arm64',
    berthHome: '/Users/dev/Library/Application Support/berth'
  }

  const status = {
    daemonVersion: '0.1.0',
    daemonPid: 48210,
    mode: 'daemon',
    policy: 'learned',
    budgetMB: 4403,
    heldMB: 3277,
    remainingMB: 1126,
    minFreePct: 25,
    settleSec: 30,
    maxCpuPct: 90,
    cpuPct: 68,
    cpus: 10,
    memory: {
      freePct: 38,
      pressure: 'normal' as const,
      totalBytes: 17179869184,
      freeSource: 'memory_pressure',
      pressureSource: 'sysctl',
      cpuPct: 68,
      cpus: 10,
      cpuSupported: true,
      cpuSource: 'host_statistics'
    },
    swap: 'total = 2048.00M  used = 512.00M  free = 1536.00M',
    running: [
      {
        id: 14,
        label: 'acme-api: unit tests (npx jest)',
        key: 'git:/repos/acme-api/.git\n.\nnpx jest',
        source: 'claude',
        priority: 'background' as const,
        estimateMB: 1741,
        currentMB: 1480,
        estimateSource: 'learned-p90',
        pid: 49102,
        since: isoAgo(42),
        elapsedSec: 42,
        avgDurationMs: 78000
      }
    ],
    leases: [
      {
        id: 9,
        label: 'local-compose-stack',
        source: 'codex',
        weightMB: 0,
        sessionId: 'codex:33104',
        since: isoAgo(1080),
        expiresAt: isoAhead(6120),
        heldSec: 1080,
        expiresInSec: 6120,
        nonBlocking: true
      }
    ],
    waiting: [
      {
        id: 17,
        mode: 'exec' as const,
        pid: 49201,
        position: 1,
        label: 'acme-web: production build (pnpm build)',
        priority: 'interactive' as const,
        promoted: false,
        source: 'agy',
        estimateMB: 3277,
        estimateSource: 'learned-p90',
        queuedAt: isoAgo(19),
        reason: 'budget: 3.2 of 4.3 GB held (need 3.2 GB)',
        etaSec: 36
      },
      {
        id: 18,
        mode: 'exec' as const,
        pid: 49218,
        position: 2,
        label: 'acme-api: integration suite',
        priority: 'background' as const,
        promoted: false,
        source: 'claude',
        estimateMB: 2048,
        estimateSource: 'class',
        queuedAt: isoAgo(8),
        reason: 'head-of-line: waiting behind #1 acme-web: production build'
      }
    ]
  }

  const stats = {
    policy: 'learned',
    minSamples: 3,
    p90SafetyMargin: 1.1,
    learned: [
      {
        key: 'git:/repos/acme-api/.git\n.\nnpx jest',
        display: 'acme-api · npx jest',
        label: 'npx jest',
        sampleCount: 12,
        estimateMB: 1741,
        estimateSource: 'learned-p90',
        lastPeakMB: 1520,
        avgDurationMs: 78000,
        lastSeen: isoAgo(300)
      },
      {
        key: 'git:/repos/acme-web/.git\n.\npnpm build',
        display: 'acme-web · pnpm build',
        label: 'pnpm build',
        sampleCount: 7,
        estimateMB: 3277,
        estimateSource: 'learned-p90',
        lastPeakMB: 2910,
        avgDurationMs: 92000,
        lastSeen: isoAgo(900)
      },
      {
        key: 'git:/repos/acme-web/.git\n.\nnpx playwright test',
        display: 'acme-web · npx playwright test',
        label: 'npx playwright test',
        sampleCount: 4,
        estimateMB: 1126,
        estimateSource: 'learned-p90',
        lastPeakMB: 980,
        avgDurationMs: 54000,
        lastSeen: isoAgo(1800)
      },
      {
        key: 'git:/repos/acme-api/.git\n.\nintegration-suite',
        display: 'acme-api · integration-suite',
        label: 'integration-suite',
        sampleCount: 2,
        estimateMB: 2048,
        estimateSource: 'class',
        lastPeakMB: 1640,
        avgDurationMs: 110000,
        lastSeen: isoAgo(2400)
      }
    ],
    telemetry: {
      totalRuns: 25,
      learnedRuns: 21,
      staticRuns: 4,
      coveragePct: 96.0,
      avgErrorMB: 185,
      totalWaitMs: 94000,
      criticalExcursions: 0,
      recent: [
        {
          timestamp: isoAgo(600),
          label: 'acme-api: unit tests',
          key: 'git:/repos/acme-api/.git\n.\nnpx jest',
          class: 'unit',
          policy: 'learned',
          estimateMB: 1741,
          estimateSource: 'learned-p90',
          learnedEstimateMB: 1741,
          staticEstimateMB: 2560,
          peakMB: 1520,
          waitMs: 0,
          durationMs: 74200,
          exitCode: 0,
          outcome: 'ok',
          pressureAtStart: 'normal',
          pressureAtEnd: 'normal'
        },
        {
          timestamp: isoAgo(1500),
          label: 'acme-web: production build',
          key: 'git:/repos/acme-web/.git\n.\npnpm build',
          class: 'build',
          policy: 'learned',
          estimateMB: 3277,
          estimateSource: 'learned-p90',
          learnedEstimateMB: 3277,
          staticEstimateMB: 4096,
          peakMB: 2910,
          waitMs: 12000,
          durationMs: 89000,
          exitCode: 0,
          outcome: 'ok',
          pressureAtStart: 'normal',
          pressureAtEnd: 'warn'
        }
      ]
    },
    shadow: {
      totalRuns: 0,
      coveragePct: 0,
      wouldWaitCount: 0,
      avgSavedWeightMB: 0,
      avgWaitDeltaMs: 0,
      criticalExcursions: 0,
      footprintSuccessPct: 0,
      recent: []
    }
  }

  const doctor = {
    ok: true,
    version: '0.1.0',
    os: 'darwin',
    arch: 'arm64',
    berthHome: binary.berthHome,
    checks: [
      { id: 'metrics', status: 'ok' as const, summary: 'purego proc_pid_rusage + memory_pressure ready' },
      { id: 'daemon', status: 'ok' as const, summary: 'reachable (pid 48210)' },
      {
        id: 'hook.claude',
        status: 'ok' as const,
        installed: true,
        path: '~/.claude/settings.json',
        summary: 'installed'
      },
      {
        id: 'hook.codex',
        status: 'ok' as const,
        installed: true,
        path: '~/.codex/hooks.json',
        summary: 'installed'
      },
      {
        id: 'hook.agy',
        status: 'ok' as const,
        installed: true,
        path: '~/.gemini/config/hooks.json',
        summary: 'installed'
      },
      { id: 'skills', status: 'ok' as const, installed: true, summary: 'claude, codex, agy linked' }
    ]
  }

  return {
    binary,
    status,
    stats,
    doctor,
    settings: { enableOrcaHook: true, pollIntervalMs: 5000 },
    statusBar: deriveStatusBar(binary, status, null),
    lastUpdatedAt: FIXED_NOW_MS,
    error: null
  }
}

export function makeIdleHealthyState(): BerthViewState {
  const base = makeBusyQueueState()
  const status = {
    ...base.status!,
    heldMB: 0,
    remainingMB: 4403,
    maxCpuPct: 90,
    cpuPct: 24,
    cpus: 10,
    memory: {
      freePct: 54,
      pressure: 'normal' as const,
      totalBytes: 17179869184,
      freeSource: 'memory_pressure',
      pressureSource: 'sysctl',
      cpuPct: 24,
      cpus: 10,
      cpuSupported: true,
      cpuSource: 'host_statistics'
    },
    swap: 'total = 1024.00M  used = 64.00M  free = 960.00M',
    running: [],
    leases: [],
    waiting: []
  }

  return {
    ...base,
    status,
    statusBar: deriveStatusBar(base.binary, status, null)
  }
}

export function makeShadowEvaluationState(): BerthViewState {
  const base = makeIdleHealthyState()
  const stats = {
    policy: 'learned',
    minSamples: 3,
    p90SafetyMargin: 1.1,
    learned: base.stats!.learned,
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
      totalRuns: 34,
      coveragePct: 94.1,
      wouldWaitCount: 5,
      avgSavedWeightMB: 512,
      avgWaitDeltaMs: 6000,
      criticalExcursions: 0,
      footprintSuccessPct: 100,
      recent: [
        {
          timestamp: isoAgo(180),
          label: 'acme-api: unit tests',
          key: 'git:/repos/acme-api/.git\n.\nnpx jest',
          class: 'unit',
          heavyRunWeightMB: 2560,
          heavyRunWaitMs: 18000,
          berthEstimateMB: 1741,
          berthEstimateSource: 'learned-p90',
          berthWouldAdmit: true,
          peakMB: 1490,
          durationMs: 71000,
          outcome: 'ok'
        },
        {
          timestamp: isoAgo(540),
          label: 'acme-web: production build',
          key: 'git:/repos/acme-web/.git\n.\npnpm build',
          class: 'build',
          heavyRunWeightMB: 4096,
          heavyRunWaitMs: 0,
          berthEstimateMB: 3277,
          berthEstimateSource: 'learned-p90',
          berthWouldAdmit: false,
          berthWaitReason: 'settle: 12s remaining after previous launch',
          peakMB: 3040,
          durationMs: 91000,
          outcome: 'ok'
        },
        {
          timestamp: isoAgo(1200),
          label: 'acme-web: playwright e2e',
          key: 'git:/repos/acme-web/.git\n.\nnpx playwright test',
          class: 'browser',
          heavyRunWeightMB: 1024,
          heavyRunWaitMs: 0,
          berthEstimateMB: 1126,
          berthEstimateSource: 'learned-p90',
          berthWouldAdmit: true,
          peakMB: 1310,
          durationMs: 53000,
          outcome: 'ok'
        }
      ]
    }
  }

  return {
    ...base,
    stats
  }
}

export function makeSetupNeededState(): BerthViewState {
  const binary = {
    status: 'missing' as const,
    path: null,
    version: null,
    expectedVersion: '0.1.0',
    platform: 'darwin',
    arch: 'arm64',
    berthHome: '/Users/dev/Library/Application Support/berth'
  }

  const doctor = {
    ok: false,
    version: '0.1.0',
    os: 'darwin',
    arch: 'arm64',
    berthHome: binary.berthHome,
    checks: [
      { id: 'metrics', status: 'ok' as const, summary: 'purego proc_pid_rusage ready' },
      { id: 'daemon', status: 'warn' as const, summary: 'not started yet' },
      {
        id: 'hook.claude',
        status: 'warn' as const,
        installed: false,
        path: '~/.claude/settings.json',
        summary: 'not installed'
      },
      {
        id: 'hook.codex',
        status: 'warn' as const,
        installed: false,
        path: '~/.codex/hooks.json',
        summary: 'not installed (run /hooks in Codex after setup)'
      },
      {
        id: 'hook.agy',
        status: 'warn' as const,
        installed: false,
        path: '~/.gemini/config/hooks.json',
        summary: 'not installed'
      },
      { id: 'skills', status: 'warn' as const, installed: false, summary: 'not linked yet' }
    ]
  }

  return {
    binary,
    status: null,
    stats: null,
    doctor,
    settings: { enableOrcaHook: true, pollIntervalMs: 5000 },
    statusBar: deriveStatusBar(binary, null, null),
    lastUpdatedAt: FIXED_NOW_MS,
    error: null
  }
}
