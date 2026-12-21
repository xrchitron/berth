import {
  atom,
  Badge,
  Box,
  Button,
  Callout,
  Card,
  Collapsible,
  EmptyState,
  Heading,
  IconButton,
  KeyValue,
  List,
  ListItem,
  plugin,
  Progress,
  read,
  RelativeTime,
  Row,
  Separator,
  set,
  Skeleton,
  Stack,
  Tab,
  Tabs,
  Text,
  type PanelContext,
  type Tone
} from 'orca'
import type { PanelTabId } from './protocol'
import type { ActionResult, BerthViewState } from './status'
import { buildPanelViewModel, safeItemKey, sanitizeLabel, type PanelViewModel } from './view'

export type { PanelTabId }

interface NoticeBanner {
  tone: Tone
  text: string
}

const stateAtom = atom<BerthViewState | null>(null)
const loadingAtom = atom<boolean>(true)
const busyActionAtom = atom<string | null>(null)
const noticeAtom = atom<NoticeBanner | null>(null)
const confirmResetAtom = atom<boolean>(false)
const confirmForceIdAtom = atom<number | null>(null)
const activeTabAtom = atom<PanelTabId>('activeTab', 'live', { persist: 'plugin' })

function applyViewState(next: BerthViewState | null): void {
  set(stateAtom, next)
  const confirmingId = read(confirmForceIdAtom)
  if (confirmingId !== null && !(next?.status?.waiting ?? []).some((w) => w.id === confirmingId)) {
    set(confirmForceIdAtom, null)
  }
}

async function fetchInitial(signal: AbortSignal): Promise<void> {
  set(loadingAtom, true)
  try {
    const view = await plugin.request('berth.view.get', undefined, { signal })
    if (!signal.aborted) {
      applyViewState(view)
      set(loadingAtom, false)
    }
  } catch (err) {
    if (!signal.aborted) {
      set(loadingAtom, false)
      set(noticeAtom, {
        tone: 'danger',
        text: err instanceof Error ? err.message : 'Unable to reach Berth worker.'
      })
    }
  }
}

export function setup(ctx: PanelContext): void {
  set(loadingAtom, true)
  set(busyActionAtom, null)
  set(noticeAtom, null)
  set(confirmResetAtom, false)
  set(confirmForceIdAtom, null)

  ctx.subscriptions.push(
    plugin.on('berth.state', (next) => {
      applyViewState(next)
      set(loadingAtom, false)
    }),
    plugin.on('berth.tab', (next) => {
      if (next && (next.tab === 'live' || next.tab === 'weights' || next.tab === 'telemetry' || next.tab === 'setup')) {
        set(activeTabAtom, next.tab)
      }
    })
  )

  void fetchInitial(ctx.signal)
}

async function runAction(label: string, fn: () => Promise<ActionResult>): Promise<void> {
  if (read(busyActionAtom)) return
  set(busyActionAtom, label)
  set(noticeAtom, null)
  try {
    const result = await fn()
    applyViewState(result.state)
    set(noticeAtom, {
      tone: result.tone ?? (result.ok ? 'success' : 'danger'),
      text: result.message
    })
  } catch (err) {
    set(noticeAtom, {
      tone: 'danger',
      text: err instanceof Error ? err.message : `${label} failed.`
    })
  } finally {
    set(busyActionAtom, null)
  }
}

async function handleRefresh(): Promise<void> {
  if (read(busyActionAtom)) return
  set(busyActionAtom, 'refresh')
  try {
    const next = await plugin.request('berth.refresh', { includeDoctor: true })
    applyViewState(next)
  } catch (err) {
    set(noticeAtom, {
      tone: 'danger',
      text: err instanceof Error ? err.message : 'Refresh failed.'
    })
  } finally {
    set(busyActionAtom, null)
  }
}

function renderLiveTab(state: BerthViewState, vm: PanelViewModel, busy: string | null) {
  const confirmForceId = read(confirmForceIdAtom)
  if (state.binary.status === 'unsupported') {
    return (
      <Callout tone="warning" title="Unsupported operating system" icon="warning">
        <Text size="sm">
          Berth supports macOS and Linux. Detected {state.binary.platform}/{state.binary.arch}.
        </Text>
      </Callout>
    )
  }

  if (state.binary.status === 'missing') {
    return (
      <Stack gap="md">
        <EmptyState
          title="Berth CLI not installed"
          description="Install the prebuilt Berth binary into your isolated Berth data folder to coordinate parallel agent runs."
          icon="download"
        >
          <Button
            variant="solid"
            tone="accent"
            icon="download"
            disabled={busy !== null}
            onPress={() =>
              void runAction('install', () => plugin.request('berth.installBinary', undefined, { timeoutMs: 60000 }))
            }
          >
            {busy === 'install' ? 'Installing…' : 'Install Berth'}
          </Button>
        </EmptyState>
      </Stack>
    )
  }

  return (
    <Stack gap="md">
      {state.error ? (
        <Callout tone="warning" title="Daemon status unavailable" icon="warning">
          <Text size="sm">{sanitizeLabel(state.error, 500)}</Text>
        </Callout>
      ) : null}

      <Card title="Machine Capacity" description={`Policy: ${vm.policyLabel}`}>
        <Stack gap="sm">
          <Row justify="between" align="center" wrap>
            <Text size="sm" weight="medium">
              Shared Budget
            </Text>
            <Text size="sm" muted>
              {vm.budgetSummary}
            </Text>
          </Row>
          <Progress label="Shared memory budget usage" labelHidden value={vm.budgetPct} />

          <Row justify="between" align="center" wrap>
            <Text size="sm" weight="medium">
              Host Memory
            </Text>
            <Row gap="xs" align="center">
              <Text size="sm" muted>
                {vm.ramSummary}
              </Text>
              <Badge tone={vm.pressureTone}>{vm.pressureLabel}</Badge>
            </Row>
          </Row>
          <Progress label="Host memory utilization" labelHidden value={vm.ramUsedPct} />

          {vm.cpuPct !== null && vm.cpuSummary ? (
            <>
              <Row justify="between" align="center" wrap>
                <Text size="sm" weight="medium">
                  CPU Load
                </Text>
                <Row gap="xs" align="center">
                  <Text size="sm" muted>
                    {vm.cpuSummary}
                  </Text>
                  {vm.cpuOverLimit ? <Badge tone="warning">CPU busy</Badge> : null}
                </Row>
              </Row>
              <Progress label="Host CPU utilization" labelHidden value={vm.cpuPct} />
            </>
          ) : null}

          {vm.swapSummary ? (
            <Text size="xs" muted>
              Swap: {vm.swapSummary}
            </Text>
          ) : null}
        </Stack>
      </Card>

      <Card title={`Running (${vm.running.length})`}>
        {vm.running.length === 0 ? (
          <Text size="sm" muted>
            No heavy commands currently running.
          </Text>
        ) : (
          <List label="Running commands">
            {vm.running.map((job) => (
              <ListItem
                key={job.key}
                title={job.label}
                icon="play"
                description={
                  job.liveGB
                    ? `live ${job.liveGB} GB / est ${job.estimateGB} GB (${job.estimateSource})`
                    : `est ${job.estimateGB} GB (${job.estimateSource})`
                }
              >
                <Row gap="xs" align="center" wrap>
                  <Badge tone="accent">{job.source}</Badge>
                  {job.nonBlocking ? <Badge tone="neutral">non-blocking</Badge> : null}
                  {job.forced ? <Badge tone="warning">forced</Badge> : null}
                  {job.inheritedFrom ? (
                    <Badge tone="success">inherited: {job.inheritedFrom}</Badge>
                  ) : null}
                  <Text size="xs" muted>
                    started <RelativeTime at={job.startedAtMs} format="short" />
                    {job.etaLabel ? ` · ${job.etaLabel}` : ''}
                  </Text>
                </Row>
              </ListItem>
            ))}
          </List>
        )}
      </Card>

      <Card title={`Stack Leases (${vm.leases.length})`}>
        {vm.leases.length === 0 ? (
          <Text size="sm" muted>
            No active stack leases.
          </Text>
        ) : (
          <List label="Active stack leases">
            {vm.leases.map((lease) => (
              <ListItem
                key={lease.key}
                title={lease.label}
                icon="layers"
                description={`non-blocking · expires in ${lease.expiresInLabel}${lease.sessionId ? ` · ${lease.sessionId}` : ''}`}
              >
                <Row gap="xs" align="center" justify="between" wrap>
                  <Row gap="xs" align="center">
                    {lease.shadow ? <Badge tone="neutral">shadow</Badge> : <Badge tone="success">active</Badge>}
                    {lease.forced ? <Badge tone="warning">forced</Badge> : null}
                    <Text size="xs" muted>
                      held {lease.heldLabel}
                    </Text>
                  </Row>
                  <Button
                    size="xs"
                    variant="outline"
                    tone="warning"
                    disabled={busy !== null}
                    onPress={() =>
                      void runAction(`release:${lease.rawLabel}`, () =>
                        plugin.request(
                          'berth.releaseLease',
                          lease.shadow ? { label: lease.rawLabel, shadow: true } : { label: lease.rawLabel }
                        )
                      )
                    }
                  >
                    Release
                  </Button>
                </Row>
              </ListItem>
            ))}
          </List>
        )}
      </Card>

      <Card title={`Waiting Queue (${vm.waiting.length})`}>
        {vm.waiting.length === 0 ? (
          <Text size="sm" muted>
            Queue is clear.
          </Text>
        ) : (
          <List label="Waiting queue">
            {vm.waiting.map((w) => {
              const isConfirmingForce = w.id !== null && confirmForceId === w.id
              return (
                <ListItem
                  key={w.key}
                  title={`#${w.position} ${w.label}`}
                  icon="pause"
                  description={w.reason}
                >
                  <Stack gap="xs">
                    <Row gap="xs" align="center" justify="between" wrap>
                      <Row gap="xs" align="center" wrap>
                        <Badge tone={w.priorityTone}>{w.priority}</Badge>
                        {w.promoted ? <Badge tone="accent">promoted</Badge> : null}
                        <Badge tone="neutral">{w.estimateGB} GB</Badge>
                        <Text size="xs" muted>
                          queued <RelativeTime at={w.queuedAtMs} format="short" />
                          {w.etaLabel ? ` · ETA ${w.etaLabel}` : ''}
                        </Text>
                      </Row>
                      {w.id !== null && !isConfirmingForce ? (
                        <Row gap="xs" align="center">
                          <Button
                            size="xs"
                            variant="outline"
                            disabled={busy !== null || !w.canBump}
                            onPress={() => {
                              const id = w.id!
                              set(confirmForceIdAtom, null)
                              void runAction(`bump:${id}`, () => plugin.request('berth.bumpWaiter', { id }))
                            }}
                          >
                            Bump
                          </Button>
                          <Button
                            size="xs"
                            variant="outline"
                            tone="danger"
                            disabled={busy !== null}
                            onPress={() => set(confirmForceIdAtom, w.id)}
                          >
                            Force Run
                          </Button>
                        </Row>
                      ) : null}
                    </Row>
                    {isConfirmingForce && w.id !== null ? (
                      <Row gap="xs" align="center" justify="between" wrap>
                        <Text size="xs" muted>
                          {w.forceWarning}
                        </Text>
                        <Row gap="xs" align="center">
                          <Button
                            size="xs"
                            variant="solid"
                            tone="danger"
                            disabled={busy !== null}
                            onPress={() => {
                              const id = w.id!
                              set(confirmForceIdAtom, null)
                              void runAction(`force:${id}`, () => plugin.request('berth.forceWaiter', { id }))
                            }}
                          >
                            Confirm Force
                          </Button>
                          <Button size="xs" variant="ghost" onPress={() => set(confirmForceIdAtom, null)}>
                            Cancel
                          </Button>
                        </Row>
                      </Row>
                    ) : null}
                  </Stack>
                </ListItem>
              )
            })}
          </List>
        )}
      </Card>
    </Stack>
  )
}

function renderWeightsTab(state: BerthViewState, vm: PanelViewModel, busy: string | null) {
  const confirming = read(confirmResetAtom)

  return (
    <Stack gap="md">
      <Row justify="between" align="center" wrap>
        <Stack gap="none">
          <Heading level={3}>Learned P90 Weights</Heading>
          <Text size="xs" muted>
            Measured from real process-tree physical footprint (min {state.stats?.minSamples ?? 3} samples for P90).
          </Text>
        </Stack>
        {!confirming ? (
          <Button
            size="sm"
            variant="outline"
            tone="danger"
            icon="delete"
            disabled={busy !== null || vm.learnedCount === 0}
            onPress={() => set(confirmResetAtom, true)}
          >
            Reset Samples
          </Button>
        ) : (
          <Row gap="xs">
            <Button
              size="sm"
              variant="solid"
              tone="danger"
              disabled={busy !== null}
              onPress={() => {
                set(confirmResetAtom, false)
                void runAction('reset', () => plugin.request('berth.resetStats'))
              }}
            >
              Confirm Reset
            </Button>
            <Button size="sm" variant="ghost" onPress={() => set(confirmResetAtom, false)}>
              Cancel
            </Button>
          </Row>
        )}
      </Row>

      {vm.learnedCount === 0 ? (
        <EmptyState
          title="No learned weights yet"
          description="Run commands through berth to record physical memory peaks and build P90 estimates."
          icon="bar-chart-3"
        />
      ) : (
        <Stack gap="xs">
          <List label="Learned Command Weights">
            {vm.learnedItems.map((item) => (
              <ListItem
                key={item.key}
                title={item.command}
                description={`est ${item.estimateGB} GB · peak ${item.lastPeakGB} GB · ${item.samples} ${item.samples === 1 ? 'sample' : 'samples'}`}
              >
                <Row gap="xs" align="center" justify="between" wrap>
                  <Row gap="xs" align="center" wrap>
                    <Badge tone={item.sourceTone}>{item.source}</Badge>
                    {item.avgDurationLabel ? (
                      <Text size="xs" muted>
                        avg {item.avgDurationLabel}
                      </Text>
                    ) : null}
                  </Row>
                  {item.lastSeenMs !== null ? (
                    <Text size="xs" muted>
                      <RelativeTime at={item.lastSeenMs} format="short" />
                    </Text>
                  ) : null}
                </Row>
              </ListItem>
            ))}
          </List>
          {vm.learnedCount > vm.learnedItems.length ? (
            <Text size="xs" muted>
              Showing top {vm.learnedItems.length} of {vm.learnedCount} learned commands by sample count.
            </Text>
          ) : null}
        </Stack>
      )}
    </Stack>
  )
}

function renderTelemetryTab(vm: PanelViewModel) {
  return (
    <Stack gap="md">
      <Card
        title="Shadow & Telemetry Summary"
        description={
          vm.telemetryMode === 'shadow'
            ? 'Counterfactual comparison while legacy scheduler remains authoritative.'
            : 'Live scheduling accuracy and pressure excursion metrics.'
        }
      >
        <KeyValue label="Telemetry summary" items={vm.telemetryItems} />
      </Card>

      <Collapsible
        title={`Recent Comparisons (${vm.recentComparisons.length})`}
        description="Predicted estimate vs measured physical footprint peak"
        defaultOpen={vm.recentComparisons.length > 0}
      >
        {vm.recentComparisons.length === 0 ? (
          <Text size="sm" muted>
            No completed runs recorded yet.
          </Text>
        ) : (
          <List label="Recent comparisons">
            {vm.recentComparisons.map((entry) => (
              <ListItem
                key={entry.key}
                title={entry.label}
                description={`pred ${entry.predictedGB} GB · peak ${entry.actualGB} GB · ${entry.detail}`}
              >
                <Row gap="xs" align="center" justify="between" wrap>
                  <Badge tone={entry.tone}>{entry.outcome}</Badge>
                  <Text size="xs" muted>
                    <RelativeTime at={entry.timestampMs} format="short" />
                  </Text>
                </Row>
              </ListItem>
            ))}
          </List>
        )}
      </Collapsible>
    </Stack>
  )
}

function renderSetupTab(state: BerthViewState, vm: PanelViewModel, busy: string | null) {
  const bin = state.binary

  return (
    <Stack gap="md">
      {bin.status === 'missing' ? (
        <Callout tone="warning" title="Berth binary not installed" icon="download">
          <Stack gap="sm">
            <Text size="sm">
              Download v{bin.expectedVersion} for {bin.platform}/{bin.arch} with SHA-256 verification into{' '}
              {sanitizeLabel(bin.berthHome, 300)}/bin/berth.
            </Text>
            <Row gap="sm">
              <Button
                variant="solid"
                tone="accent"
                icon="download"
                disabled={busy !== null}
                onPress={() =>
                  void runAction('install', () =>
                    plugin.request('berth.installBinary', undefined, { timeoutMs: 60000 })
                  )
                }
              >
                {busy === 'install' ? 'Installing…' : 'Install Berth'}
              </Button>
            </Row>
          </Stack>
        </Callout>
      ) : bin.status === 'outdated' ? (
        <Callout tone="warning" title={`Update available (v${bin.expectedVersion})`} icon="download">
          <Stack gap="sm">
            <Text size="sm">
              Installed version {bin.version ?? 'unknown'} is older than plugin version v{bin.expectedVersion}.
            </Text>
            <Row gap="sm">
              <Button
                variant="solid"
                tone="accent"
                icon="download"
                disabled={busy !== null}
                onPress={() =>
                  void runAction('install', () =>
                    plugin.request('berth.installBinary', undefined, { timeoutMs: 60000 })
                  )
                }
              >
                {busy === 'install' ? 'Updating…' : 'Update Berth'}
              </Button>
            </Row>
          </Stack>
        </Callout>
      ) : bin.status === 'unsupported' ? (
        <Callout tone="danger" title="Unsupported platform" icon="error">
          <Text size="sm">
            Berth binaries are published for macOS and Linux (detected {bin.platform}/{bin.arch}).
          </Text>
        </Callout>
      ) : (
        <Card title="Berth CLI Binary" description={sanitizeLabel(bin.path, 300) || 'Detected on PATH'}>
          <KeyValue
            label="Binary info"
            items={[
              { label: 'Version', value: sanitizeLabel(bin.version, 80) || 'unknown', tone: 'success' },
              { label: 'Platform', value: `${bin.platform}/${bin.arch}` },
              { label: 'Data Dir', value: sanitizeLabel(bin.berthHome, 300), code: true }
            ]}
          />
        </Card>
      )}

      <Card title="Agent Hooks & Skills" description="Nothing outside BERTH_HOME is edited until you press Setup Hooks.">
        <Stack gap="sm">
          <List label="Agent hook status">
            {vm.integrations.map((item) => (
              <ListItem
                key={item.id}
                title={item.name}
                description={item.path ? `${item.summary} (${item.path})` : item.summary}
                icon={item.installed ? 'check' : 'plug'}
              >
                <Badge tone={item.status === 'ok' ? 'success' : item.status === 'error' ? 'danger' : 'warning'}>
                  {item.installed ? 'active' : 'not set'}
                </Badge>
              </ListItem>
            ))}
          </List>

          <Separator />

          <Row gap="sm" wrap>
            <Button
              variant="solid"
              tone="accent"
              icon="wrench"
              disabled={busy !== null || !vm.canSetupHooks}
              onPress={() => void runAction('setup', () => plugin.request('berth.setupHooks'))}
            >
              {busy === 'setup' ? 'Configuring…' : 'Setup Hooks'}
            </Button>
            <Button
              variant="outline"
              tone="warning"
              icon="remove"
              disabled={busy !== null || !vm.canSetupHooks || !vm.anyHookInstalled}
              onPress={() => void runAction('remove', () => plugin.request('berth.removeHooks'))}
            >
              {busy === 'remove' ? 'Removing…' : 'Remove Hooks'}
            </Button>
          </Row>
        </Stack>
      </Card>

      {vm.doctorWarnings.length > 0 ? (
        <Callout tone="warning" title={`Doctor Checks (${vm.doctorWarnings.length} attention)`} icon="warning">
          <Stack gap="xs">
            {vm.doctorWarnings.map((check, idx) => (
              <Text key={safeItemKey('doc', idx, check.id)} size="sm">
                {check.id}: {check.summary}
              </Text>
            ))}
          </Stack>
        </Callout>
      ) : null}
    </Stack>
  )
}

export default function BerthPanel() {
  const state = read(stateAtom)
  const loading = read(loadingAtom)
  const busy = read(busyActionAtom)
  const notice = read(noticeAtom)
  const activeTab = read(activeTabAtom)

  if (loading && !state) {
    return (
      <Box padding="md" gap="md">
        <Row justify="between" align="center">
          <Heading level={2}>Berth</Heading>
          <Badge tone="neutral">Loading</Badge>
        </Row>
        <Skeleton shape="block" lines={4} label="Loading Berth status" />
      </Box>
    )
  }

  if (!state) {
    return (
      <Box padding="md" gap="md">
        <EmptyState
          title="Berth unavailable"
          description={sanitizeLabel(notice?.text, 300) || 'Could not connect to the Berth plugin worker.'}
          icon="warning"
        >
          <Button variant="solid" icon="refresh" onPress={() => void handleRefresh()}>
            Retry
          </Button>
        </EmptyState>
      </Box>
    )
  }

  const vm = buildPanelViewModel(state)

  return (
    <Box padding="md" gap="md">
      <Row justify="between" align="center" wrap>
        <Row gap="xs" align="center">
          <Heading level={2}>Berth</Heading>
          <Badge tone={state.status ? vm.pressureTone : state.statusBar.tone}>
            {state.status ? vm.pressureLabel : state.statusBar.text.replace(/^Berth\s*·\s*/, '')}
          </Badge>
        </Row>
        <IconButton
          icon="refresh"
          label="Refresh Berth status"
          tooltip="Refresh queue, memory, and doctor checks"
          variant="ghost"
          size="sm"
          disabled={busy !== null}
          onPress={() => void handleRefresh()}
        />
      </Row>

      {notice ? (
        <Callout tone={notice.tone} icon={notice.tone === 'danger' ? 'error' : 'info'}>
          <Row justify="between" align="center" gap="sm">
            <Text size="sm">{sanitizeLabel(notice.text, 500)}</Text>
            <IconButton
              icon="close"
              label="Dismiss notice"
              variant="ghost"
              size="xs"
              onPress={() => set(noticeAtom, null)}
            />
          </Row>
        </Callout>
      ) : null}

      <Tabs
        label="Berth sections"
        value={activeTab}
        onChange={(value) => set(activeTabAtom, value as PanelTabId)}
      >
        <Tab value="live" label="Queue" icon="gauge">
          {renderLiveTab(state, vm, busy)}
        </Tab>
        <Tab value="weights" label="Weights" icon="bar-chart-3">
          {renderWeightsTab(state, vm, busy)}
        </Tab>
        <Tab value="telemetry" label="Telemetry" icon="activity">
          {renderTelemetryTab(vm)}
        </Tab>
        <Tab value="setup" label="Setup" icon="settings">
          {renderSetupTab(state, vm, busy)}
        </Tab>
      </Tabs>
    </Box>
  )
}
