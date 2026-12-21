---
name: berth
description: >-
  Schedule memory-heavy builds, test suites, browser runs, and local service
  stacks through berth so concurrent coding agents do not freeze the machine.
---

# Berth — Memory-Aware Command Scheduler & Stack Lease

Use `berth` whenever you run a memory-intensive command (full test suites,
integration/e2e tests, builds, browser automation, or `docker compose up`) on a
shared machine with other agents. Lightweight commands (single unit test files,
linters, `git`, `rg`, file reads) do not need `berth`.

## Single Heavy Commands (`berth run`)

Wrap heavy commands with `berth run` (or `berth exec`):

```sh
berth run --label "api: unit tests" --class unit -- npm test
berth run --label "web: build" --class build -- pnpm run build
berth run --label "e2e: checkout" --class browser -- npx playwright test
```

### Static `--class` Weights (Fallback Before P90 Learning)

After 3 measured runs of the same command in the same repository (shared across
git worktrees), `berth` automatically switches to its learned P90 physical
memory footprint. Until then, `--class` sets the initial estimate:

| `--class` | Typical Workload | Initial Weight |
|---|---|---|
| `small` | Small test target or check | 0.5 GB |
| `browser` | Playwright / Cypress browser run | 1.0 GB |
| `stack` | Local `docker compose up` stack (non-blocking) | Non-blocking (telemetry est 1.5 GB) |
| `integration` | Integration / e2e test suite | 2.0 GB |
| `unit` | Full unit test suite | 2.5 GB |
| `build` | Full build (`tsc`, `docker build`, `cargo build`, default) | 4.0 GB |

`--class stack` runs are **non-blocking**: they admit immediately without
queueing and never consume shared scheduler budget or block other jobs, while
keeping process-tree footprint sampling, `--max-memory` / `--timeout` guards,
and `berth stats` telemetry.

Use `--gb <N>` only when you need to override both P90 and `--class`. Do not
pass `--class` and `--gb` together.

## Long-Lived Local Stacks (`berth acquire` / `berth release`)

When starting a persistent local stack (such as `docker compose up`), register
a non-blocking TTL-backed stack lease before starting it and release the lease
after tearing it down:

```sh
berth acquire --label "dev-stack" --class stack --ttl 7200
docker compose up -d
# Verification commands still use normal berth scheduling gates:
berth run --label "verify-live" --class integration -- npm run test:integration
docker compose down
berth release --label "dev-stack"
```

### Non-Blocking Stack Leases, Auto-Release & `--detached`

Stack leases (`berth acquire`) are **non-blocking lifecycle and visibility
registrations**:
- They admit immediately without queueing and reserve `0 GB` of scheduler
  budget, so other sessions' builds and tests can still start normally (guarded
  by real OS free RAM %, kernel memory pressure, CPU busy %, and `--max-memory`
  OOM ceilings).
- They do **not** bypass admission gates for `berth run` / `berth exec` calls
  in the same session — heavy builds and tests always go through normal
  scheduling so a free stack lease cannot skip ahead of another session's build.
- Running `berth acquire` again with the same `--label` renews its TTL in place
  (and updates its session binding or `--detached` mode).

By default, `berth acquire` binds the lease to the owning coding agent (or
interactive shell / `tmux` pane) process. If the session closes or crashes
without running `berth release`, Berth automatically releases the lease so
stale stack entries disappear from `berth status` and dashboards. (Note: Berth
only releases its lease registration — stop background containers or dev
servers explicitly when tearing down.)

For stacks intentionally meant to keep running after the current session exits
(such as a background service handed off to the user), pass `--detached`:

```sh
berth acquire --label "shared-dev-stack" --class stack --ttl 7200 --detached
```

Detached leases remain active until `berth release --label <name>` or `--ttl`
expiry.

## Handling Special Exit Codes

- **Exit `75` (`EX_TEMPFAIL`)**: Your command waited longer than `--wait`
  without gaining admission. Read the stderr reason (`budget`, `settle`,
  `memory pressure`, `free %`, or `cpu`), run `berth status` to inspect active
  holders, and either wait/retry later or report the bottleneck. Do not bypass
  `berth` with an unguarded run when the machine is already under memory or CPU
  pressure. Concurrent `background` jobs also respect `BERTH_MAX_CPU` (default
  `90%`, `0` disables; lone runs and `--priority interactive` are exempt).
- **Exit `77`**: The process tree exceeded `--max-memory` (or a configured host
  memory ceiling / critical pressure guard) and was stopped safely to prevent a
  machine freeze. Reduce concurrency (for example `--maxWorkers=2` or
  `--runInBand`) before retrying.
- **Exit `124`**: The command exceeded `--timeout`.

## Inspecting State

```sh
berth status         # Live budget, holders, stack leases, queue, memory pressure, CPU %
berth stats          # Learned P90 weights, telemetry, and shadow mode metrics
berth doctor         # Check OS metrics, daemon connectivity, hooks, and skills
```

## Manual Queue Overrides (Human-Only — Agents Must Not Call)

`berth queue bump` (alias `promote`) and `berth queue force` (alias `run`) exist
strictly for **human manual intervention** when a user explicitly chooses to
reorder or force-start a waiting job from the CLI or an IDE/TUI panel. Both
commands are idempotent (`exit 0`, `alreadyRunning: true`) if the target job has
already started running, and exit `1` with an explicit status error if it has
already finished or was canceled.

**Coding agents must NEVER call `berth queue bump` or `berth queue force`** to
skip ahead in the queue, bypass memory/CPU/settle gates, or work around Exit
`75` (`EX_TEMPFAIL`). Always respect queue ordering and exit `75` backpressure.
