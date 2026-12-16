# Berth

Memory-aware command scheduler, stack leases, and queue panel for parallel coding agents in [Orca](https://orca.stably.ai).

## Overview

When multiple coding agents (Claude Code, Codex, Antigravity) run test suites, builds, browsers, and local Docker stacks concurrently on the same machine, uncoordinated memory peaks can freeze the host.

**Berth** coordinates heavy commands machine-wide through a single lightweight Go daemon:

- **Memory-aware admission**: Enforces a shared memory budget, settle window, and live OS memory pressure checks (macOS `kern.memorystatus_vm_pressure_level` + `memory_pressure`, Linux `/proc/meminfo` + cgroup v2 + PSI).
- **Automatic P90 weight learning**: Measures actual process-tree physical footprint (`phys_footprint` on macOS, `Pss + SwapPss` on Linux) and learns per-command P90 weights automatically, with explicit `--class` / `--gb` fallbacks.
- **Stack leases with session inheritance**: `berth acquire` / `berth release` reserves memory for long-lived stacks (such as `docker compose`), letting child `berth exec` calls from the same label or agent session run immediately without double-counting.
- **Zero-dependency Orca plugin**: Live status bar indicator, sidebar queue & lease monitor, learned-weight inspector, and one-click CLI/hook setup.
- **Multi-agent hook integration**: Safe shell-AST in-place rewriting for Claude Code, Codex, Antigravity, and Orca's `agent.tool.before` hook.

## Status

Under active development. See the roadmap and specification before the initial `v0.1.0` release.

## License

[MIT](./LICENSE)
