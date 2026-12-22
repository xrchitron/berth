# Berth

Memory-aware command scheduler, stack leases, and live queue dashboard for parallel coding agents across [Orca](https://orca.stably.ai), VS Code / Cursor, JetBrains IDEs, `tmux`, Herdr, and standalone terminals.

![Berth Overview](docs/images/cover.png)

## Why Berth

When multiple coding agents (Claude Code, Codex, Antigravity) run test suites, compilers, headless browsers, and local Docker Compose stacks concurrently on the same developer machine, overlapping memory peaks can trigger swap storms or freeze the host.

**Berth** coordinates heavy commands machine-wide through a single zero-CGO Go daemon (`berth`) with native dashboards for every terminal and IDE workflow:

- **Real physical footprint + automatic P90 learning**: Measures process-tree `phys_footprint` on macOS via `purego` + `proc_pid_rusage(RUSAGE_INFO_V4)` (capturing compressed memory that `ps` RSS undercounts by 2–3×) and `Pss + SwapPss` from `/proc/<pid>/smaps_rollup` on Linux. Keys share samples across git worktrees (`git rev-parse --git-common-dir`) and graduate to P90 (`× 1.10` safety margin) once `minSamples` (default `3`) are collected.
- **Admission control auto-scaled to 8–128 GB hosts**:
  - **Dynamic live-headroom shared budget**: By default (unless `budgetGB` / `BERTH_BUDGET_GB` is explicitly pinned), Berth dynamically computes the shared budget from live host headroom (`berthLiveMB + round(max(0, freeMB - floorMB) * elasticity)` with `1.35×` WKdm compressor elasticity on macOS and `1.0×` on Linux, clamped to `[12.5% RAM, 65% RAM]`, i.e., `2.0–10.4 GB` on 16 GB hosts) above a kernel safety floor `minFreePct = clamp(round(100 / totalGB), 10, 15)` (`10%` on ≥ 10 GB hosts, `13%` on 8 GB). Because live Berth usage is added back into the budget, a running job ramping up in RAM leaves the budget invariant instead of oscillating, while external memory pressure shrinks headroom cleanly.
  - **Lone-run exemption**: When nothing else holds budget, a command launches as soon as host free memory is ≥ `minFreePct` and kernel pressure is non-critical (`normal` or `warn`).
  - **Concurrent five-way gate (RAM + lightweight CPU guard)**: Additional concurrent jobs require shared budget headroom (reserving `max(estimate, live footprint)` during ramp-up and releasing phantom unmaterialized estimate down to `max(live, min(estimate, ceil(peak × 1.10)))` once settled), a post-launch settle window (`30s`, automatically bypassed on high-RAM hosts when ≥ 4.0 GB remains above `minFreePct` after reserving remaining unmaterialized peak estimates, pressure is non-critical, and CPU is ≤ `maxCpuPct`), non-critical kernel memory pressure (`warn` is informational only; only `critical` blocks), ≥ `minFreePct` free RAM, and (for concurrent `background` jobs) real-time host CPU busy % ≤ `maxCpuPct` (default `90%`, `0` disables; lone runs and `interactive` jobs are never blocked on CPU).
  - **FIFO + priority + head-of-line blocking**: `interactive` jobs queue ahead of `background` jobs (OS priority untouched by default for Apple Silicon P-core safety; opt in via `BERTH_NICE` / `niceDelta`), while head-of-line blocking prevents large builds from starving behind smaller runs.
- **Non-blocking stack leases & `--class stack` runs with session-bound auto-release**: `berth acquire` and `berth run --class stack` admit immediately without queueing and never reserve scheduler budget or block other jobs from entering `Running`—real host memory impact continues to be protected by live OS `free %`, kernel memory pressure, CPU busy %, and `--max-memory` OOM guards. Stack leases persist across daemon restarts, renew TTL in place on matching `--label`, and automatically release within 1 second if the owning coding agent or interactive shell / `tmux` pane exits (pass `--detached` for intentional background stacks that should outlive the session). Non-stack `berth run` / `berth exec` calls always follow normal admission gates even when the same session holds a stack lease.
- **Multi-agent shell-AST hooks**: Rewrites only heavy subcommands in-place using `mvdan.cc/sh/v3`, preserving `cd`, env prefixes, pipes, quotes, and heredocs across Node/Bun, Go, Rust, Python, Ruby, PHP, Elixir, .NET, Java/Gradle/Maven, C/C++ (`cmake --build`, `ninja`, `bazel`, `buck2`), Swift/Xcode/Flutter, Turborepo/Nx, and Docker/Podman. Supports Claude Code, Codex, Antigravity (`agy`), and Orca's `agent.tool.before` hook—auto-detecting installed agents during `berth setup` / `berth doctor`, never double-wrapping (`isSelf`), and never modifying external agent configs unless you explicitly run `berth setup` or click **Setup Hooks**.
- **Everywhere you work**: Zero-dependency Orca plugin (`orca-plugin.json`), interactive terminal TUI (`berth top`), `tmux` / TPM plugin (`berth.tmux`), Herdr plugin (`herdr-plugin.toml`), VS Code / Cursor extension (`apps/vscode-extension`), and JetBrains IDEs plugin (`apps/jetbrains-plugin`).

## Orca Plugin Panel

![Berth Orca Plugin Panel](docs/images/panel-dark.png)

- **Queue**: Shared budget, host RAM, and live CPU load gauges, kernel pressure badge, running jobs (live vs estimated GB), active stack leases with **Release**, and waiting queue with exact wait reasons plus **Bump** and confirmed **Force Run** controls.
- **Weights**: Sortable P90 learned-weights table (`repo · command`, estimate, sample count, last peak, source) with two-step sample reset.
- **Telemetry**: Mode indicator, P90 coverage (`actual <= predicted × 1.10`), average error, critical pressure excursions, and collapsible recent run comparisons.
- **Setup**: Binary status + SHA-256-verified **Install / Update Berth** button, Claude Code / Codex / Antigravity / Orca hook status + **Setup Hooks** / **Remove Hooks**, and `berth doctor` diagnostics.

## Installation & Host Integrations

### Orca (`orca-plugin.json`)

1. Install `xrchitron.berth` from Orca Plugins (requires Orca `>= 1.4.248`).
2. Open the **Berth** sidebar panel (or click the **Berth** status bar item).
3. Click **Install Berth** to download the release binary (`darwin/{arm64,amd64}` or `linux/{amd64,arm64}`), verify its SHA-256 digest against `checksums.txt`, and install it into `$BERTH_HOME/bin/berth`.
4. Optionally click **Setup Hooks** to register CLI hooks and skills for Claude Code, Codex, and Antigravity.

### Standalone CLI & Interactive TUI (`berth top`)

Download the archive or raw binary from [GitHub Releases](https://github.com/xrchitron/berth/releases), or build from source (Go 1.23+, `CGO_ENABLED=0`):

```sh
CGO_ENABLED=0 go build -trimpath -o ~/.local/bin/berth ./cmd/berth

# Launch the 4-tab interactive terminal dashboard (aliases: `berth ui`, `berth watch`)
berth top
berth top --once --no-color   # single snapshot frame without raw mode
```

Inside `berth top`, press `1`–`4` or `Tab` to switch between **Queue & Leases**, **Learned P90**, **Telemetry & Shadow**, and **Setup & Doctor**; `j`/`k` to select rows across stack leases and the waiting queue; `x` to release a lease; `b` to bump a waiting job to `#1`; `f` to force-start a waiting job (with `[y/N]` confirmation); `X` to reset learned samples; `i`/`u` to install or remove agent hooks; and `q` to exit.

### `tmux` / TPM (`berth.tmux`)

Add to `~/.tmux.conf` and press `prefix + I` (binds `prefix + B` to a floating `berth top` popup and exposes `#{berth_status}`):

```tmux
set -g @plugin 'xrchitron/berth'
set -g status-right '#{berth_status} | %H:%M '
set -g status-interval 5
```

### Herdr (`herdr-plugin.toml`)

```sh
herdr plugin install github:xrchitron/berth
```

Provides `top` (floating popup) and `sidebar` (split) panes plus `open-popup`, `open-split`, `setup`, and `doctor` actions. Full `tmux`, TPM, and Herdr configuration details are in [`docs/herdr-and-tmux.md`](docs/herdr-and-tmux.md).

### VS Code, Cursor, Windsurf & VSCodium (`apps/vscode-extension`)

Zero-runtime-dependency extension (`engines.vscode: ^1.85.0`) providing a live status bar item, 4-tab Activity Bar webview, integrated terminal `berth top` launcher, and SHA-256 binary installer:

```sh
cd apps/vscode-extension && npm ci && npm run package
code --install-extension berth-0.1.0.vsix     # or: cursor --install-extension berth-0.1.0.vsix
```

### JetBrains IDEs (`apps/jetbrains-plugin`)

Native Swing plugin (zero JCEF overhead) for IntelliJ IDEA, GoLand, WebStorm, PyCharm, Android Studio, CLion, and RustRover (`2024.1+`) with a bottom-right status bar widget and 4-tab **Berth** tool window:

```sh
cd apps/jetbrains-plugin && gradle buildPlugin
# Install build/distributions/berth-jetbrains-plugin-0.1.0.zip via Settings -> Plugins -> Install Plugin from Disk...
```

Full build, settings, and Marketplace publishing instructions for both IDE plugins are in [`docs/vscode-and-jetbrains.md`](docs/vscode-and-jetbrains.md).

## CLI Usage

```sh
# Schedule a heavy command (alias: `berth exec`)
berth run --label "api: unit tests" --class unit -- npx jest

# Override weight explicitly or set interactive priority
berth run --label "web: build" --gb 3.5 --priority interactive -- pnpm build

# Register a non-blocking stack lease (auto-releases if the owning agent/shell exits; add --detached for TTL-only background stacks)
berth acquire --label "local-compose" --class stack --ttl 2h
docker compose up -d
# Stack leases never block other jobs; heavy `berth run` commands still follow normal admission gates
berth release --label "local-compose"

# Inspect live queue, budget, memory pressure, and active processes
berth status
berth status --json
berth status --short   # compact status-bar text (skips slow scans, never spawns daemon)
berth status --tmux    # tmux-formatted status segment

# Manual human queue overrides (agents must not call these to bypass queueing)
# Idempotent (exit 0) if the target job is already running; exit 1 with reason if already finished/canceled.
berth queue bump  <id|label> [--id <N> | --label <text>] [--json]   # alias: promote (moves to #1; keeps gates)
berth queue force <id|label> [--id <N> | --label <text>] [--json]   # alias: run (starts now; keeps exit-77 OOM guards)

# Launch interactive 4-tab terminal dashboard
berth top

# Inspect learned P90 weights and telemetry (or reset samples)
berth stats
berth stats --json
berth stats --reset

# Configure or cleanly remove Claude Code, Codex, and Antigravity hooks + skills
berth setup
berth setup --remove

# Check OS metrics, daemon reachability, hooks, and skills
berth doctor
berth doctor --json
```

### Static Fallback Classes (`--class`)

Used before a command accumulates `minSamples` (`3`) real footprint observations:

| `--class` | Typical Workload | Static Weight |
|---|---|---|
| `small` | Single-file test, lint, light check | `0.5 GB` |
| `browser` | Playwright / headless Chrome | `1.0 GB` |
| `stack` | `docker compose up` local stack (non-blocking) | Non-blocking (`1.5 GB` telemetry fallback) |
| `integration` | Scoped integration suite (`--runInBand`) | `2.0 GB` |
| `unit` | Full unit test suite | `2.5 GB` |
| `build` | Full build, `tsc`, `docker build` (default) | `4.0 GB` |

### Exit Codes

| Code | Meaning |
|---|---|
| `0` | Command or control action succeeded |
| `1` | General runtime error |
| `2` | CLI usage / flag error |
| `75` | Wait timeout (`--wait` / `--max-wait` expired); stderr explains why |
| `77` | Stopped by memory ceiling (`--max-memory`) or critical pressure guard |
| `124` | Command exceeded `--timeout` |
| `127` | Executable not found |
| Other | Child process exit status (`128 + signal` when terminated by signal) |

### Environment Variables & RAM-Scaled Defaults

| Variable | Purpose | Default |
|---|---|---|
| `BERTH_HOME` | Isolated state & data directory | macOS: `~/Library/Application Support/berth`<br>Linux: `${XDG_DATA_HOME:-~/.local/share}/berth` |
| `BERTH_BUDGET_GB` | Pin a static shared machine-wide memory budget (GB); disables dynamic live-headroom budgeting | Dynamic `clamp(berthLive + round(max(0, free - floor) * elasticity), 12.5% RAM, 65% RAM)` (fallback `50% RAM`) |
| `BERTH_MIN_FREE` | Minimum host free memory % safety floor required to launch | `clamp(round(100 / totalGB), 10, 15)` (`10%` on ≥ 10 GB hosts) |
| `BERTH_SETTLE` | Post-launch settle window (seconds) before next concurrent job (bypassed when ample headroom ≥ `minFreePct` + 4 GB and CPU ≤ `maxCpuPct`) | `30` |
| `BERTH_MAX_CPU` | Maximum host CPU busy % (`10..100`) allowed before queueing concurrent `background` jobs (`0` disables CPU gating; lone runs and `interactive` jobs are exempt) | `90` |
| `BERTH_NICE` | Optional nice delta (`0..20`) applied to `background` jobs (`0` preserves Apple Silicon P-core scheduling) | `0` |
| `BERTH_SESSION` | Explicit agent session ID for stack lease ownership tracking | Auto-detected from ancestor process tree |
| `BERTH_POLICY` | Weight strategy: `learned` or `static` | `learned` |
| `BERTH_DISABLE` | Set to `1` to bypass hook rewriting for a single command | Unset |
| `BERTH_NO_DAEMON` | Set to `1` to use file-lock fallback instead of daemon | Unset |

Default scaling across common host RAM sizes (when `config.json`, `BERTH_BUDGET_GB`, and `BERTH_MIN_FREE` are unset):

| Host RAM | Default `minFreePct` | Free Floor | Dynamic Budget Range (`12.5%–65%`) | Fallback `budgetGB` (`50%`) |
|---|---|---|---|---|
| `8 GB` | `13%` | `1.0 GB` | `1.0 – 5.2 GB` | `4.0 GB` |
| `16 GB` | `10%` | `1.6 GB` | `2.0 – 10.4 GB` | `8.0 GB` |
| `24 GB` | `10%` | `2.4 GB` | `3.0 – 15.6 GB` | `12.0 GB` |
| `32 GB` | `10%` | `3.2 GB` | `4.0 – 20.8 GB` | `16.0 GB` |
| `64 GB` | `10%` | `6.4 GB` | `8.0 – 41.6 GB` | `32.0 GB` |
| `128 GB` | `10%` | `12.8 GB` | `16.0 – 83.2 GB` | `64.0 GB` |

## Multi-Agent Hook Integration

| Agent / Host | Config Path | Hook Event / Tool | Notes |
|---|---|---|---|
| **Claude Code** | `~/.claude/settings.json` | `PreToolUse` (`Bash`) | Rewrites heavy subcommands and splits tool timeout between `--max-wait` and `--timeout` |
| **Codex** | `~/.codex/hooks.json` | `PreToolUse` (`Bash`) | Rewrites only in `bypassPermissions` mode; run `/hooks` once to trust |
| **Antigravity (`agy`)** | `~/.gemini/config/hooks.json` | `PreToolUse` (`run_command`) | Preserves permission prompting (`decision: "ask"`) with `overwrite.CommandLine` |
| **Orca Plugin** | `orca-plugin.json` | `agent.tool.before` | Delegates to `berth hook orca` with 1.5s timeout and fail-open error handling |

`berth` never modifies any file outside `BERTH_HOME` until you explicitly run `berth setup` or click **Setup Hooks** in an IDE panel or `berth top`. `berth setup --remove` cleanly removes all Berth entries while preserving other tools' hooks and JSON key order.

## Development & Verification

See [CONTRIBUTING.md](./CONTRIBUTING.md) for the full worktree + symlink development workflow (`make setup-worktree`, `make test-sandbox`, `make dev-use` / `make dev-main`, and `make release`).

```sh
# Go core, daemon, and TUI tests (zero-CGO + race detector)
CGO_ENABLED=0 go vet ./...
CGO_ENABLED=0 go test ./...
go test -race ./...

# Orca plugin types, typecheck, validation, unit tests, and scenario checks
orca plugin types .
npx -y -p typescript tsc --noEmit -p apps/orca-plugin/tsconfig.json
orca plugin validate . --json
orca plugin test . --json
orca plugin check . --json

# VS Code / Cursor extension typecheck, build, and unit tests
(cd apps/vscode-extension && npm ci && npm run typecheck && npm run build && npm test)

# JetBrains IDEs plugin unit tests and distribution archive
(cd apps/jetbrains-plugin && gradle test buildPlugin)
```

## License

[MIT](./LICENSE)
