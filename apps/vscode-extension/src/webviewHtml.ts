import { randomBytes } from 'node:crypto'
import {
  formatRelativeTime,
  type BerthViewState,
  type LearnedSort,
  type NoticeBanner,
  type PanelTabId,
  type Tone
} from './types'
import { buildPanelViewModel, type PanelViewModel } from './viewModel'

export function createNonce(): string {
  return randomBytes(16).toString('base64url')
}

export function escapeHtml(raw: string): string {
  return raw
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;')
}

function toneClass(tone: Tone | undefined): string {
  switch (tone) {
    case 'success':
      return 'tone-success'
    case 'warning':
      return 'tone-warning'
    case 'danger':
      return 'tone-danger'
    case 'accent':
      return 'tone-accent'
    default:
      return 'tone-neutral'
  }
}

function renderBadge(text: string, tone: Tone = 'neutral'): string {
  return `<span class="badge ${toneClass(tone)}">${escapeHtml(text)}</span>`
}

function renderProgress(pct: number, tone: Tone = 'accent'): string {
  const clamped = Math.max(0, Math.min(100, Math.round(pct)))
  return `<div class="progress-track" role="progressbar" aria-valuenow="${clamped}" aria-valuemin="0" aria-valuemax="100"><div class="progress-fill ${toneClass(tone)}" style="width:${clamped}%"></div></div>`
}

function renderQueueTab(state: BerthViewState, vm: PanelViewModel, busy: string | null): string {
  const disabled = busy !== null ? ' disabled' : ''

  if (state.binary.status === 'unsupported') {
    return `<div class="callout tone-warning">
      <div class="callout-title">Unsupported operating system</div>
      <p>Berth supports macOS and Linux (detected ${escapeHtml(state.binary.platform)}/${escapeHtml(state.binary.arch)}).</p>
    </div>`
  }

  if (state.binary.status === 'missing') {
    return `<div class="empty-card">
      <div class="empty-title">Berth CLI not installed</div>
      <p class="muted">Install the prebuilt Berth binary into <code>${escapeHtml(state.binary.berthHome)}/bin/berth</code> with SHA-256 verification to coordinate parallel agent runs.</p>
      <div class="btn-row">
        <button class="btn btn-primary" data-action="installBinary"${disabled}>${busy === 'install' ? 'Installing…' : 'Install Berth'}</button>
      </div>
    </div>`
  }

  const parts: string[] = []

  if (state.error) {
    parts.push(`<div class="callout tone-warning">
      <div class="callout-title">Daemon status unavailable</div>
      <p>${escapeHtml(state.error)}</p>
    </div>`)
  }

  const budgetTone: Tone = vm.budgetPct >= 90 ? 'danger' : vm.budgetPct >= 70 ? 'warning' : 'accent'
  const ramTone: Tone = vm.pressureTone

  parts.push(`<section class="card">
    <div class="card-head">
      <span class="card-title">Machine Capacity</span>
      <span class="muted small">${escapeHtml(vm.policyLabel)}</span>
    </div>
    <div class="metric-row">
      <span class="metric-label">Shared Budget</span>
      <span class="muted small">${escapeHtml(vm.budgetSummary)}</span>
    </div>
    ${renderProgress(vm.budgetPct, budgetTone)}
    <div class="metric-row">
      <span class="metric-label">Host Memory</span>
      <span class="inline-group">
        <span class="muted small">${escapeHtml(vm.ramSummary)}</span>
        ${renderBadge(vm.pressureLabel, vm.pressureTone)}
      </span>
    </div>
    ${renderProgress(vm.ramUsedPct, ramTone)}
    ${
      vm.cpuPct !== null && vm.cpuSummary
        ? `<div class="metric-row">
      <span class="metric-label">CPU Load</span>
      <span class="inline-group">
        <span class="muted small">${escapeHtml(vm.cpuSummary)}</span>
        ${vm.cpuOverLimit ? renderBadge('CPU busy', 'warning') : ''}
      </span>
    </div>
    ${renderProgress(vm.cpuPct, vm.cpuTone)}`
        : ''
    }
    ${vm.swapSummary ? `<div class="muted xs swap-line">Swap: ${escapeHtml(vm.swapSummary)}</div>` : ''}
  </section>`)

  // Running jobs
  const runningBody =
    vm.running.length === 0
      ? '<p class="muted small">No heavy commands currently running.</p>'
      : `<ul class="item-list">${vm.running
          .map((job) => {
            const mem = job.liveGB
              ? `live ${job.liveGB} GB / est ${job.estimateGB} GB (${job.estimateSource})`
              : `est ${job.estimateGB} GB (${job.estimateSource})`
            const started = formatRelativeTime(job.startedAtMs, vm.nowMs)
            return `<li class="list-item">
              <div class="item-title">${escapeHtml(job.label)}</div>
              <div class="item-sub muted small">${escapeHtml(mem)}</div>
              <div class="item-meta">
                ${renderBadge(job.source, 'accent')}
                ${job.nonBlocking ? renderBadge('non-blocking', 'neutral') : ''}
                ${job.forced ? renderBadge('forced', 'warning') : ''}
                ${job.inheritedFrom ? renderBadge(`inherited: ${job.inheritedFrom}`, 'success') : ''}
                <span class="muted xs">started ${escapeHtml(started)}${job.etaLabel ? ` · ${escapeHtml(job.etaLabel)}` : ''}</span>
              </div>
            </li>`
          })
          .join('')}</ul>`

  parts.push(`<section class="card">
    <div class="card-head"><span class="card-title">Running (${vm.running.length})</span></div>
    ${runningBody}
  </section>`)

  // Active Stack Leases
  const leasesBody =
    vm.leases.length === 0
      ? '<p class="muted small">No active stack leases.</p>'
      : `<ul class="item-list">${vm.leases
          .map((lease) => {
            const desc = `non-blocking · expires in ${lease.expiresInLabel}${lease.sessionId ? ` · ${lease.sessionId}` : ''}`
            return `<li class="list-item">
              <div class="item-title">${escapeHtml(lease.label)}</div>
              <div class="item-sub muted small">${escapeHtml(desc)}</div>
              <div class="item-meta between">
                <span class="inline-group">
                  ${lease.shadow ? renderBadge('shadow', 'neutral') : renderBadge('active', 'success')}
                  ${lease.forced ? renderBadge('forced', 'warning') : ''}
                  <span class="muted xs">held ${escapeHtml(lease.heldLabel)}</span>
                </span>
                <button class="btn btn-secondary btn-xs" data-action="releaseLease" data-label="${escapeHtml(lease.label)}" data-shadow="${lease.shadow ? 'true' : 'false'}"${disabled}>Release</button>
              </div>
            </li>`
          })
          .join('')}</ul>`

  parts.push(`<section class="card">
    <div class="card-head"><span class="card-title">Stack Leases (${vm.leases.length})</span></div>
    ${leasesBody}
  </section>`)

  // Waiting Queue
  const waitingBody =
    vm.waiting.length === 0
      ? '<p class="muted small">Queue is clear.</p>'
      : `<ul class="item-list">${vm.waiting
          .map((w) => {
            const queued = formatRelativeTime(w.queuedAtMs, vm.nowMs)
            const bumpDisabled = busy !== null || !w.canBump ? ' disabled' : ''
            const actions =
              w.id !== null
                ? `<span class="inline-group">
                    <button class="btn btn-secondary btn-xs" data-action="bumpWaiter" data-id="${escapeHtml(String(w.id))}"${bumpDisabled}>Bump</button>
                    <button class="btn btn-danger btn-xs" data-action="forceWaiter" data-id="${escapeHtml(String(w.id))}"${disabled}>Force Run</button>
                  </span>`
                : ''
            return `<li class="list-item">
              <div class="item-title">#${escapeHtml(String(w.position))} ${escapeHtml(w.label)}</div>
              <div class="item-sub muted small">${escapeHtml(w.reason)}</div>
              <div class="item-meta between">
                <span class="inline-group">
                  ${renderBadge(w.priority, w.priorityTone)}
                  ${w.promoted ? renderBadge('promoted', 'accent') : ''}
                  ${renderBadge(`${w.estimateGB} GB`, 'neutral')}
                  <span class="muted xs">queued ${escapeHtml(queued)}${w.etaLabel ? ` · ETA ${escapeHtml(w.etaLabel)}` : ''}</span>
                </span>
                ${actions}
              </div>
            </li>`
          })
          .join('')}</ul>`

  parts.push(`<section class="card">
    <div class="card-head"><span class="card-title">Waiting Queue (${vm.waiting.length})</span></div>
    ${waitingBody}
  </section>`)

  return parts.join('')
}

function renderSortIndicator(sort: LearnedSort, col: LearnedSort['column']): string {
  if (sort.column !== col) return ''
  return sort.direction === 'asc' ? ' ▲' : ' ▼'
}

function renderWeightsTab(vm: PanelViewModel, sort: LearnedSort, busy: string | null): string {
  const disabled = busy !== null || vm.learnedCount === 0 ? ' disabled' : ''

  const header = `<div class="section-bar">
    <div>
      <div class="card-title">Learned P90 Weights</div>
      <div class="muted xs">Physical process-tree peaks (min ${escapeHtml(String(vm.minSamples))} samples for P90).</div>
    </div>
    <button class="btn btn-danger btn-xs" data-action="resetStats"${disabled}>${busy === 'reset' ? 'Resetting…' : 'Reset'}</button>
  </div>`

  if (vm.learnedCount === 0) {
    return `${header}<div class="empty-card">
      <div class="empty-title">No learned weights yet</div>
      <p class="muted small">Run commands through berth to record physical memory peaks and build P90 estimates.</p>
    </div>`
  }

  const rows = vm.learnedRows
    .map(
      (row) => `<tr>
        <td class="col-cmd" title="${escapeHtml(row.command)}">${escapeHtml(row.command)}</td>
        <td class="num">${escapeHtml(String(row.samples))}</td>
        <td class="num">${escapeHtml(row.estimate)}</td>
        <td class="num">${escapeHtml(row.lastPeak)}</td>
        <td class="num">${renderBadge(row.source, row.source === 'P90' ? 'success' : 'neutral')}</td>
      </tr>`
    )
    .join('')

  const truncationFooter =
    vm.learnedCount > vm.learnedRows.length
      ? `<p class="muted xs">Showing top ${escapeHtml(String(vm.learnedRows.length))} of ${escapeHtml(String(vm.learnedCount))} learned commands by sample count.</p>`
      : ''

  return `${header}<div class="table-wrap">
    <table class="data-table">
      <thead>
        <tr>
          <th><button class="th-sort" data-action="sortLearned" data-column="command">Repo · Command${renderSortIndicator(sort, 'command')}</button></th>
          <th class="num"><button class="th-sort" data-action="sortLearned" data-column="samples">n${renderSortIndicator(sort, 'samples')}</button></th>
          <th class="num"><button class="th-sort" data-action="sortLearned" data-column="estimate">Est${renderSortIndicator(sort, 'estimate')}</button></th>
          <th class="num"><button class="th-sort" data-action="sortLearned" data-column="lastPeak">Peak${renderSortIndicator(sort, 'lastPeak')}</button></th>
          <th class="num"><button class="th-sort" data-action="sortLearned" data-column="source">Src${renderSortIndicator(sort, 'source')}</button></th>
        </tr>
      </thead>
      <tbody>${rows}</tbody>
    </table>
  </div>${truncationFooter}`
}

function renderTelemetryTab(vm: PanelViewModel): string {
  const desc =
    vm.telemetryMode === 'shadow'
      ? 'Counterfactual comparison while legacy scheduler remains authoritative.'
      : 'Live scheduling accuracy and pressure excursion metrics.'

  const kvRows = vm.telemetryItems
    .map(
      (item) => `<div class="kv-row">
        <span class="muted small">${escapeHtml(item.label)}</span>
        <span class="kv-val ${toneClass(item.tone)}">${escapeHtml(item.value)}</span>
      </div>`
    )
    .join('')

  const recentBody =
    vm.recentComparisons.length === 0
      ? '<p class="muted small">No completed runs recorded yet.</p>'
      : `<ul class="item-list">${vm.recentComparisons
          .map(
            (entry) => `<li class="list-item">
              <div class="item-title">${escapeHtml(entry.label)}</div>
              <div class="item-sub muted small">pred ${escapeHtml(entry.predictedGB)} GB · peak ${escapeHtml(entry.actualGB)} GB · ${escapeHtml(entry.detail)}</div>
              <div class="item-meta between">
                ${renderBadge(entry.outcome, entry.tone)}
                <span class="muted xs">${escapeHtml(formatRelativeTime(entry.timestampMs, vm.nowMs))}</span>
              </div>
            </li>`
          )
          .join('')}</ul>`

  return `<section class="card">
    <div class="card-head"><span class="card-title">Telemetry &amp; Shadow</span></div>
    <p class="muted xs card-desc">${escapeHtml(desc)}</p>
    <div class="kv-list">${kvRows}</div>
  </section>
  <section class="card">
    <div class="card-head"><span class="card-title">Recent Runs (${vm.recentComparisons.length})</span></div>
    ${recentBody}
  </section>`
}

function renderSetupTab(state: BerthViewState, vm: PanelViewModel, busy: string | null): string {
  const bin = state.binary
  const disabled = busy !== null ? ' disabled' : ''
  const parts: string[] = []

  if (bin.status === 'missing') {
    parts.push(`<div class="callout tone-warning">
      <div class="callout-title">Berth binary not installed</div>
      <p>Download v${escapeHtml(bin.expectedVersion)} for ${escapeHtml(bin.platform)}/${escapeHtml(bin.arch)} with SHA-256 verification into <code>${escapeHtml(bin.berthHome)}/bin/berth</code>.</p>
      <div class="btn-row">
        <button class="btn btn-primary" data-action="installBinary"${disabled}>${busy === 'install' ? 'Installing…' : 'Install Berth'}</button>
      </div>
    </div>`)
  } else if (bin.status === 'outdated') {
    parts.push(`<div class="callout tone-warning">
      <div class="callout-title">Update available (v${escapeHtml(bin.expectedVersion)})</div>
      <p>Installed version ${escapeHtml(bin.version ?? 'unknown')} is older than v${escapeHtml(bin.expectedVersion)}.</p>
      <div class="btn-row">
        <button class="btn btn-primary" data-action="installBinary"${disabled}>${busy === 'install' ? 'Updating…' : 'Update Berth'}</button>
      </div>
    </div>`)
  } else if (bin.status === 'unsupported') {
    parts.push(`<div class="callout tone-danger">
      <div class="callout-title">Unsupported platform</div>
      <p>Berth binaries are published for macOS and Linux (detected ${escapeHtml(bin.platform)}/${escapeHtml(bin.arch)}).</p>
    </div>`)
  } else {
    parts.push(`<section class="card">
      <div class="card-head">
        <span class="card-title">Berth CLI Binary</span>
        ${renderBadge(bin.version ?? 'ready', 'success')}
      </div>
      <div class="kv-list">
        <div class="kv-row"><span class="muted small">Path</span><code class="mono-val">${escapeHtml(bin.path ?? 'PATH')}</code></div>
        <div class="kv-row"><span class="muted small">Platform</span><span class="kv-val">${escapeHtml(bin.platform)}/${escapeHtml(bin.arch)}</span></div>
        <div class="kv-row"><span class="muted small">Data Dir</span><code class="mono-val">${escapeHtml(bin.berthHome)}</code></div>
      </div>
      <div class="btn-row">
        <button class="btn btn-secondary" data-action="openTui"${disabled}>Open berth top in Terminal</button>
        <button class="btn btn-secondary" data-action="installBinary"${disabled}>${busy === 'install' ? 'Updating…' : 'Reinstall / Update'}</button>
      </div>
    </section>`)
  }

  const hooksList = `<ul class="item-list">${vm.integrations
    .map((item) => {
      const badgeTone: Tone = item.status === 'ok' ? 'success' : item.status === 'error' ? 'danger' : 'warning'
      const desc = item.path ? `${item.summary} (${item.path})` : item.summary
      return `<li class="list-item">
        <div class="item-meta between">
          <span class="item-title">${escapeHtml(item.name)}</span>
          ${renderBadge(item.installed ? 'active' : 'not set', badgeTone)}
        </div>
        <div class="item-sub muted xs">${escapeHtml(desc)}</div>
      </li>`
    })
    .join('')}</ul>`

  const setupDisabled = busy !== null || !vm.canSetupHooks ? ' disabled' : ''
  const removeDisabled = busy !== null || !vm.canSetupHooks || !vm.anyHookInstalled ? ' disabled' : ''

  parts.push(`<section class="card">
    <div class="card-head"><span class="card-title">Agent Hooks &amp; Skills</span></div>
    <p class="muted xs card-desc">Nothing outside BERTH_HOME is modified until you click Setup Hooks.</p>
    ${hooksList}
    <div class="btn-row">
      <button class="btn btn-primary" data-action="setupHooks"${setupDisabled}>${busy === 'setup' ? 'Configuring…' : 'Setup Hooks'}</button>
      <button class="btn btn-secondary" data-action="removeHooks"${removeDisabled}>${busy === 'remove' ? 'Removing…' : 'Remove Hooks'}</button>
    </div>
  </section>`)

  if (vm.doctorChecks.length > 0) {
    const checksHtml = vm.doctorChecks
      .map((c) => {
        const tone: Tone = c.status === 'ok' ? 'success' : c.status === 'error' ? 'danger' : 'warning'
        return `<li class="list-item">
          <div class="item-meta between">
            <code class="mono-val">${escapeHtml(c.id)}</code>
            ${renderBadge(c.status, tone)}
          </div>
          <div class="item-sub muted xs">${escapeHtml(c.summary)}</div>
        </li>`
      })
      .join('')
    parts.push(`<section class="card">
      <div class="card-head"><span class="card-title">Doctor Checks (${vm.doctorChecks.length})</span></div>
      <ul class="item-list">${checksHtml}</ul>
    </section>`)
  }

  return parts.join('')
}

export function renderPanelBody(
  state: BerthViewState,
  activeTab: PanelTabId,
  sort: LearnedSort,
  busy: string | null,
  notice: NoticeBanner | null
): string {
  const vm = buildPanelViewModel(state, sort)
  const tabs: { id: PanelTabId; label: string }[] = [
    { id: 'queue', label: 'Queue' },
    { id: 'weights', label: `P90 (${vm.learnedCount})` },
    { id: 'telemetry', label: 'Telemetry' },
    { id: 'setup', label: vm.doctorWarnings.length > 0 ? `Setup (${vm.doctorWarnings.length})` : 'Setup' }
  ]

  const headerBadgeText = state.status
    ? vm.pressureLabel
    : state.statusBar.text.replace(/^\$\([^)]+\)\s*/, '').replace(/^Berth\s*·\s*/, '')
  const headerBadgeTone: Tone = state.status
    ? vm.pressureTone
    : state.statusBar.severity === 'error'
      ? 'danger'
      : state.statusBar.severity === 'warning'
        ? 'warning'
        : 'neutral'

  const noticeHtml = notice
    ? `<div class="callout ${toneClass(notice.tone)} notice-row">
        <span>${escapeHtml(notice.text)}</span>
        <button class="icon-btn" data-action="dismissNotice" aria-label="Dismiss notice">✕</button>
      </div>`
    : ''

  const tabBar = `<nav class="tab-bar" role="tablist" aria-label="Berth sections">${tabs
    .map(
      (t) =>
        `<button class="tab-btn${t.id === activeTab ? ' active' : ''}" role="tab" aria-selected="${t.id === activeTab ? 'true' : 'false'}" data-action="selectTab" data-tab="${t.id}">${escapeHtml(t.label)}</button>`
    )
    .join('')}</nav>`

  let content = ''
  switch (activeTab) {
    case 'queue':
      content = renderQueueTab(state, vm, busy)
      break
    case 'weights':
      content = renderWeightsTab(vm, sort, busy)
      break
    case 'telemetry':
      content = renderTelemetryTab(vm)
      break
    case 'setup':
      content = renderSetupTab(state, vm, busy)
      break
  }

  return `<header class="top-bar">
    <div class="inline-group">
      <span class="brand">Berth</span>
      ${renderBadge(headerBadgeText, headerBadgeTone)}
    </div>
    <div class="inline-group">
      <button class="icon-btn" data-action="openTui" title="Open berth top in Terminal" aria-label="Open TUI">⌘</button>
      <button class="icon-btn" data-action="refresh" title="Refresh Berth status" aria-label="Refresh"${busy !== null ? ' disabled' : ''}>↻</button>
    </div>
  </header>
  ${noticeHtml}
  ${tabBar}
  <main class="tab-content">${content}</main>`
}

export function buildWebviewDocument(nonce: string, initialBodyHtml: string): string {
  const safeNonce = escapeHtml(nonce)
  const csp = `default-src 'none'; style-src 'unsafe-inline'; script-src 'nonce-${safeNonce}';`
  return `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="UTF-8" />
  <meta http-equiv="Content-Security-Policy" content="${csp}" />
  <meta name="viewport" content="width=device-width, initial-scale=1.0" />
  <title>Berth — Queue &amp; Memory</title>
  <style>
    :root {
      color-scheme: light dark;
    }
    * {
      box-sizing: border-box;
    }
    body {
      margin: 0;
      padding: 10px;
      font-family: var(--vscode-font-family, system-ui, sans-serif);
      font-size: var(--vscode-font-size, 13px);
      color: var(--vscode-foreground);
      background: var(--vscode-sideBar-background, var(--vscode-editor-background));
      line-height: 1.4;
    }
    code, .mono-val {
      font-family: var(--vscode-editor-font-family, ui-monospace, monospace);
      font-size: 11px;
      word-break: break-all;
    }
    p {
      margin: 4px 0;
    }
    .top-bar {
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 6px;
      margin-bottom: 8px;
    }
    .brand {
      font-weight: 600;
      font-size: 14px;
    }
    .inline-group {
      display: inline-flex;
      align-items: center;
      gap: 6px;
      flex-wrap: wrap;
    }
    .tab-bar {
      display: grid;
      grid-template-columns: repeat(4, minmax(0, 1fr));
      gap: 4px;
      margin-bottom: 10px;
      border-bottom: 1px solid var(--vscode-panel-border, rgba(128,128,128,0.25));
      padding-bottom: 6px;
    }
    .tab-btn {
      background: transparent;
      color: var(--vscode-descriptionForeground);
      border: 1px solid transparent;
      border-radius: 4px;
      padding: 4px 2px;
      font-size: 11px;
      font-weight: 500;
      cursor: pointer;
      white-space: nowrap;
      overflow: hidden;
      text-overflow: ellipsis;
    }
    .tab-btn:hover {
      color: var(--vscode-foreground);
      background: var(--vscode-list-hoverBackground, rgba(128,128,128,0.12));
    }
    .tab-btn.active {
      color: var(--vscode-foreground);
      background: var(--vscode-list-activeSelectionBackground, rgba(128,128,128,0.2));
      border-color: var(--vscode-focusBorder, transparent);
    }
    .card, .empty-card {
      background: var(--vscode-editor-background, rgba(128,128,128,0.06));
      border: 1px solid var(--vscode-panel-border, rgba(128,128,128,0.2));
      border-radius: 6px;
      padding: 10px;
      margin-bottom: 10px;
    }
    .card-head {
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 6px;
      margin-bottom: 6px;
    }
    .card-title, .empty-title {
      font-weight: 600;
      font-size: 12px;
    }
    .card-desc {
      margin-bottom: 8px;
    }
    .muted {
      color: var(--vscode-descriptionForeground);
    }
    .small {
      font-size: 12px;
    }
    .xs {
      font-size: 11px;
    }
    .metric-row {
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 6px;
      margin-top: 6px;
      flex-wrap: wrap;
    }
    .metric-label {
      font-size: 12px;
      font-weight: 500;
    }
    .progress-track {
      height: 6px;
      border-radius: 3px;
      background: var(--vscode-panel-border, rgba(128,128,128,0.25));
      overflow: hidden;
      margin: 4px 0 6px 0;
    }
    .progress-fill {
      height: 100%;
      border-radius: 3px;
      background: var(--vscode-progressBar-background, #0e70c0);
      transition: width 160ms ease;
    }
    .progress-fill.tone-success { background: var(--vscode-testing-iconPassed, #2ea043); }
    .progress-fill.tone-warning { background: var(--vscode-editorWarning-foreground, #cca700); }
    .progress-fill.tone-danger { background: var(--vscode-editorError-foreground, #f14c4c); }
    .swap-line {
      margin-top: 4px;
    }
    .badge {
      display: inline-block;
      padding: 1px 6px;
      border-radius: 10px;
      font-size: 10px;
      font-weight: 600;
      border: 1px solid var(--vscode-panel-border, rgba(128,128,128,0.3));
      background: var(--vscode-badge-background, rgba(128,128,128,0.18));
      color: var(--vscode-badge-foreground, var(--vscode-foreground));
    }
    .badge.tone-success {
      color: var(--vscode-testing-iconPassed, #2ea043);
      border-color: var(--vscode-testing-iconPassed, #2ea043);
      background: transparent;
    }
    .badge.tone-warning {
      color: var(--vscode-editorWarning-foreground, #cca700);
      border-color: var(--vscode-editorWarning-foreground, #cca700);
      background: transparent;
    }
    .badge.tone-danger {
      color: var(--vscode-editorError-foreground, #f14c4c);
      border-color: var(--vscode-editorError-foreground, #f14c4c);
      background: transparent;
    }
    .badge.tone-accent {
      color: var(--vscode-textLink-foreground, #3794ff);
      border-color: var(--vscode-textLink-foreground, #3794ff);
      background: transparent;
    }
    .callout {
      border-radius: 6px;
      padding: 8px 10px;
      margin-bottom: 10px;
      border: 1px solid var(--vscode-panel-border, rgba(128,128,128,0.3));
      background: var(--vscode-editor-background, rgba(128,128,128,0.08));
      font-size: 12px;
    }
    .callout.tone-warning { border-left: 3px solid var(--vscode-editorWarning-foreground, #cca700); }
    .callout.tone-danger { border-left: 3px solid var(--vscode-editorError-foreground, #f14c4c); }
    .callout.tone-success { border-left: 3px solid var(--vscode-testing-iconPassed, #2ea043); }
    .callout-title {
      font-weight: 600;
      margin-bottom: 4px;
    }
    .notice-row {
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 8px;
    }
    .item-list {
      list-style: none;
      margin: 0;
      padding: 0;
      display: flex;
      flex-direction: column;
      gap: 8px;
    }
    .list-item {
      padding-top: 6px;
      border-top: 1px solid var(--vscode-panel-border, rgba(128,128,128,0.18));
    }
    .list-item:first-child {
      padding-top: 0;
      border-top: none;
    }
    .item-title {
      font-weight: 500;
      font-size: 12px;
      word-break: break-word;
    }
    .item-sub {
      margin-top: 2px;
      word-break: break-word;
    }
    .item-meta {
      display: flex;
      align-items: center;
      gap: 6px;
      margin-top: 4px;
      flex-wrap: wrap;
    }
    .item-meta.between {
      justify-content: space-between;
    }
    .section-bar {
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 8px;
      margin-bottom: 8px;
    }
    .btn-row {
      display: flex;
      gap: 6px;
      flex-wrap: wrap;
      margin-top: 8px;
    }
    .btn {
      border: 1px solid transparent;
      border-radius: 4px;
      padding: 5px 10px;
      font-size: 12px;
      font-weight: 500;
      cursor: pointer;
    }
    .btn:disabled, .icon-btn:disabled {
      opacity: 0.5;
      cursor: default;
    }
    .btn-xs {
      padding: 2px 7px;
      font-size: 11px;
    }
    .btn-primary {
      background: var(--vscode-button-background);
      color: var(--vscode-button-foreground);
    }
    .btn-primary:hover:not(:disabled) {
      background: var(--vscode-button-hoverBackground);
    }
    .btn-secondary {
      background: var(--vscode-button-secondaryBackground);
      color: var(--vscode-button-secondaryForeground);
    }
    .btn-secondary:hover:not(:disabled) {
      background: var(--vscode-button-secondaryHoverBackground, var(--vscode-list-hoverBackground));
    }
    .btn-danger {
      background: transparent;
      color: var(--vscode-editorError-foreground, #f14c4c);
      border-color: var(--vscode-editorError-foreground, #f14c4c);
    }
    .btn-danger:hover:not(:disabled) {
      background: rgba(241, 76, 76, 0.14);
    }
    .icon-btn {
      background: transparent;
      color: var(--vscode-foreground);
      border: 1px solid transparent;
      border-radius: 4px;
      padding: 2px 6px;
      cursor: pointer;
      font-size: 13px;
    }
    .icon-btn:hover:not(:disabled) {
      background: var(--vscode-toolbar-hoverBackground, rgba(128,128,128,0.18));
    }
    .table-wrap {
      overflow-x: auto;
      border: 1px solid var(--vscode-panel-border, rgba(128,128,128,0.2));
      border-radius: 6px;
      background: var(--vscode-editor-background, transparent);
    }
    .data-table {
      width: 100%;
      border-collapse: collapse;
      font-size: 11px;
    }
    .data-table th, .data-table td {
      padding: 5px 6px;
      border-bottom: 1px solid var(--vscode-panel-border, rgba(128,128,128,0.18));
      text-align: left;
      vertical-align: middle;
    }
    .data-table tr:last-child td {
      border-bottom: none;
    }
    .data-table .num {
      text-align: right;
      white-space: nowrap;
    }
    .col-cmd {
      max-width: 140px;
      overflow: hidden;
      text-overflow: ellipsis;
      white-space: nowrap;
    }
    .th-sort {
      background: none;
      border: none;
      color: var(--vscode-descriptionForeground);
      font-size: 11px;
      font-weight: 600;
      padding: 0;
      cursor: pointer;
    }
    .th-sort:hover {
      color: var(--vscode-foreground);
    }
    .kv-list {
      display: flex;
      flex-direction: column;
      gap: 5px;
    }
    .kv-row {
      display: flex;
      justify-content: space-between;
      align-items: baseline;
      gap: 8px;
      font-size: 12px;
    }
    .kv-val {
      font-weight: 500;
      text-align: right;
    }
    .kv-val.tone-success { color: var(--vscode-testing-iconPassed, #2ea043); }
    .kv-val.tone-warning { color: var(--vscode-editorWarning-foreground, #cca700); }
    .kv-val.tone-danger { color: var(--vscode-editorError-foreground, #f14c4c); }
    .kv-val.tone-accent { color: var(--vscode-textLink-foreground, #3794ff); }
  </style>
</head>
<body>
  <div id="app">${initialBodyHtml}</div>
  <script nonce="${safeNonce}">
    (function () {
      const vscode = acquireVsCodeApi();
      const app = document.getElementById('app');

      window.addEventListener('message', (event) => {
        const msg = event.data;
        if (!msg || typeof msg !== 'object') return;
        if (msg.type === 'render' && typeof msg.bodyHtml === 'string') {
          app.innerHTML = msg.bodyHtml;
          if (msg.activeTab) {
            vscode.setState({ activeTab: msg.activeTab });
          }
        }
      });

      app.addEventListener('click', (event) => {
        const target = event.target instanceof Element ? event.target.closest('[data-action]') : null;
        if (!target || target.hasAttribute('disabled')) return;
        const action = target.getAttribute('data-action');
        if (!action) return;

        switch (action) {
          case 'selectTab': {
            const tab = target.getAttribute('data-tab');
            if (tab) vscode.postMessage({ type: 'selectTab', tab });
            break;
          }
          case 'sortLearned': {
            const column = target.getAttribute('data-column');
            if (column) vscode.postMessage({ type: 'sortLearned', column });
            break;
          }
          case 'releaseLease': {
            const label = target.getAttribute('data-label') || '';
            const shadow = target.getAttribute('data-shadow') === 'true';
            vscode.postMessage({ type: 'releaseLease', label, shadow });
            break;
          }
          case 'bumpWaiter':
          case 'forceWaiter': {
            const id = Number(target.getAttribute('data-id'));
            if (Number.isInteger(id) && id > 0) {
              vscode.postMessage({ type: action, id });
            }
            break;
          }
          case 'refresh':
          case 'installBinary':
          case 'setupHooks':
          case 'removeHooks':
          case 'resetStats':
          case 'openTui':
          case 'dismissNotice':
            vscode.postMessage({ type: action });
            break;
        }
      });

      const saved = vscode.getState();
      if (saved && typeof saved.activeTab === 'string') {
        vscode.postMessage({ type: 'selectTab', tab: saved.activeTab });
      }
      vscode.postMessage({ type: 'ready' });
    })();
  </script>
</body>
</html>`
}
