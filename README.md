# Berth

Memory-aware command scheduler, stack leases, and live queue panel for parallel coding agents in [Orca](https://orca.stably.ai).

![Berth Overview](docs/images/cover.png)

## Why Berth

When multiple coding agents (Claude Code, Codex, Antigravity) run test suites, compilers, headless browsers, and local Docker Compose stacks concurrently on the same developer machine, overlapping memory peaks can trigger swap storms or freeze the host.

**Berth** coordinates heavy commands machine-wide through a single zero-CGO Go daemon (`berth`) and a zero-dependency Orca plugin (`xrchitron.berth`):

- **Real physical footprint + automatic P90 learning**: Measures process-tree `phys_footprint` on macOS via `purego` + `proc_pid_rusage(RUSAGE_INFO_V4)` (capturing compressed memory that `ps` RSS undercounts by 2–3×) and `Pss + SwapPss` from `/proc/<pid>/smaps_rollup` on Linux. Keys share samples across git worktrees (`git rev-parse --git-common-dir`) and graduate to P90 (`× 1.10` safety margin) once `minSamples` (default `3`) are collected.
- **Admission control tuned for real laptops**:
  - **Lone-run exemption**: When nothing else holds budget, a command launches as soon as host free memory is ≥ `minFreePct` (default `25%`), even under macOS `warn` pressure.
  - **Concurrent four-way gate**: Additional concurrent jobs require shared budget headroom (counting `max(estimate, live footprint)`), a post-launch settle window (`30s`), `normal` kernel memory pressure, and ≥ `25%` free RAM.
  - **FIFO + priority + head-of-line blocking**: `interactive` jobs queue ahead of `background` jobs (`nice +10`), while head-of-line blocking prevents large builds from starving behind smaller runs.
- **Stack leases with session inheritance**: `berth acquire` reserves budget for long-lived stacks (e.g. `docker compose up`) with TTL persistence across daemon restarts. Child `berth run` / `berth exec` calls matching the same label or agent session pass through immediately without double-counting budget.
- **Multi-agent shell-AST hooks**: Rewrites only heavy subcommands in-place using `mvdan.cc/sh/v3`, preserving `cd`, env prefixes, pipes, quotes, and heredocs. Supports Claude Code, Codex, Antigravity (`agy`), and Orca's `agent.tool.before` hook—never double-wrapping (`isSelf`) and never modifying external agent configs unless you explicitly run `berth setup` or click **Setup Hooks**.
- **Zero-dependency Orca plugin**: Live status bar indicator (`Berth · 42% free`, `Berth 2.5/4.3 GB · 1 running`, `Berth · 2 waiting`, `Berth · critical`) and a 4-tab TSX components panel for queue, learned weights, telemetry, and one-click SHA-256-verified binary installation.

## Orca Plugin Panel

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/panel-dark.png">
  <source media="(prefers-color-scheme: light)" srcset="docs/images/panel-light.png">
  <img alt="Berth Orca Plugin Panel" src="docs/images/panel-dark.png">
</picture>

- **Queue**: Shared budget & host RAM gauges, kernel pressure badge, running jobs (live vs estimated GB), active stack leases with **Release**, and waiting queue with exact wait reasons.
- **Weights**: Sortable P90 learned-weights table (`repo · command`, estimate, sample count, last peak, source) with two-step sample reset.
- **Telemetry**: Mode indicator, P90 coverage (`actual <= predicted × 1.10`), average error, critical pressure excursions, and collapsible recent run comparisons.
- **Setup**: Binary status + SHA-256-verified **Install / Update Berth** button, Claude Code / Codex / Antigravity / Orca hook status + **Setup Hooks** / **Remove Hooks**, and `berth doctor` diagnostics.

## Installation

### Inside Orca

1. Install `xrchitron.berth` from Orca Plugins (requires Orca `>= 1.4.248`).
2. Open the **Berth** sidebar panel (or click the **Berth** status bar item).
3. Click **Install Berth** to download the release binary for your platform (`darwin/{arm64,amd64}` or `linux/{amd64,arm64}`), verify its SHA-256 digest against `checksums.txt`, and install it into `$BERTH_HOME/bin/berth`.
4. Optionally click **Setup Hooks** to register CLI hooks and skills for Claude Code, Codex, and Antigravity.

### Standalone CLI

Download the archive or raw binary from [GitHub Releases](https://github.com/xrchitron/berth/releases), or build from source (Go 1.23+, `CGO_ENABLED=0`):

```sh
CGO_ENABLED=0 go build -trimpath -o ~/.local/bin/berth ./cmd/berth
```

## CLI Usage

```sh
# Schedule a heavy command (alias: `berth exec`)
berth run --label "api: unit tests" --class unit -- npx jest

# Override weight explicitly or set interactive priority
berth run --label "web: build" --gb 3.5 --priority interactive -- pnpm build

# Reserve a stack lease (persists across daemon restarts until TTL or release)
berth acquire --label "local-compose" --class stack --ttl 2h
docker compose up -d
# Child `berth run` calls in the same agent session inherit the lease automatically
berth release --label "local-compose"

# Inspect live queue, budget, memory pressure, and active processes
berth status
berth status --json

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
| `stack` | `docker compose up` local stack | `1.5 GB` |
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

### Environment Variables

| Variable | Purpose | Default |
|---|---|---|
| `BERTH_HOME` | Isolated state & data directory | macOS: `~/Library/Application Support/berth`<br>Linux: `${XDG_DATA_HOME:-~/.local/share}/berth` |
| `BERTH_BUDGET_GB` | Shared machine-wide memory budget (GB) | `4.3` on 16 GB hosts (`clamp(total * 0.27, 2.0, total * 0.5)`) |
| `BERTH_MIN_FREE` | Minimum host free memory % required to launch | `25` |
| `BERTH_SETTLE` | Post-launch settle window (seconds) before next concurrent job | `30` |
| `BERTH_SESSION` | Explicit agent session ID for stack lease inheritance | Auto-detected from ancestor process tree |
| `BERTH_POLICY` | Weight strategy: `learned` or `static` | `learned` |
| `BERTH_DISABLE` | Set to `1` to bypass hook rewriting for a single command | Unset |
| `BERTH_NO_DAEMON` | Set to `1` to use file-lock fallback instead of daemon | Unset |

## Multi-Agent Hook Integration

| Agent / Host | Config Path | Hook Event / Tool | Notes |
|---|---|---|---|
| **Claude Code** | `~/.claude/settings.json` | `PreToolUse` (`Bash`) | Rewrites heavy subcommands and splits tool timeout between `--max-wait` and `--timeout` |
| **Codex** | `~/.codex/hooks.json` | `PreToolUse` (`Bash`) | Rewrites only in `bypassPermissions` mode; run `/hooks` once to trust |
| **Antigravity (`agy`)** | `~/.gemini/config/hooks.json` | `PreToolUse` (`run_command`) | Preserves permission prompting (`decision: "ask"`) with `overwrite.CommandLine` |
| **Orca Plugin** | `orca-plugin.json` | `agent.tool.before` | Delegates to `berth hook orca` with 1.5s timeout and fail-open error handling |

`berth` never modifies any file outside `BERTH_HOME` until you explicitly run `berth setup` or click **Setup Hooks** in the Orca panel. `berth setup --remove` cleanly removes all Berth entries while preserving other tools' hooks and JSON key order.

## Development & Verification

```sh
# Go core & daemon tests (zero CGO)
CGO_ENABLED=0 go test -race ./...
go vet ./...

# Orca plugin types, typecheck, validation, unit tests, and scenario checks
orca plugin types .
npx -y -p typescript tsc --noEmit -p apps/orca-plugin/tsconfig.json
orca plugin validate . --json
orca plugin test . --json
orca plugin check . --json
```

## License

[MIT](./LICENSE)
