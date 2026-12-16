# Contributing to Berth

Berth coordinates live builds, test suites, and local service stacks for parallel coding agents. To iterate safely without disrupting active jobs—or triggering macOS Apple Silicon code-signature `SIGKILL` crashes when overwriting an in-use binary—use the **Worktree + Symlink** workflow built into `Makefile` and `scripts/dev.sh`.

## Prerequisites

- **Go 1.23+** (`CGO_ENABLED=0` for production binaries; C toolchain on Linux when running `-race`)
- **Python 3** (manifest parity checks and local daemon handoff)
- **Orca CLI** *(optional)* — required for `.orca/types` generation, `orca plugin validate/test/check`, and `make shot`
- **Node.js 20+** *(optional)* — only when modifying `apps/vscode-extension`
- **JDK 17 + Gradle 8.12+** *(optional)* — only when modifying `apps/jetbrains-plugin`

Configure an open-source author identity in your local checkout before committing (all linked worktrees inherit the repository config automatically):

```sh
git config user.name "Your Name"
git config user.email "you@users.noreply.github.com"
```

## 3-Step Worktree + Symlink Workflow

### 1. Create an Isolated Worktree & Bootstrap Types

Keep your primary `main` checkout clean and open a linked worktree for each feature or fix:

```sh
# Via Orca:
orca worktree create feat/my-change

# Or via plain Git:
git worktree add ../berth-my-change -b feat/my-change main
cd ../berth-my-change

# Generate .orca/types/ (pass INSTALL_DEPS=1 if editing apps/vscode-extension):
make setup-worktree
```

### 2. Verify in an Isolated Sandbox (Zero Impact on Live Daemon)

Run commands and UI scenario renders against a disposable `BERTH_HOME` (`/tmp/berth-sandbox-<branch>`) so your live `~/.local/bin/berth` daemon, Unix socket, and `samples.json` remain untouched:

```sh
# Run arbitrary CLI commands in an isolated sandbox BERTH_HOME:
make test-sandbox ARGS="status"
make test-sandbox ARGS="run --class small -- echo hello"

# Render an isolated Orca panel preview PNG without switching local.berth
# (hide or minimize the Orca window first so Orca can draw the off-screen replay):
make shot
make shot SCENARIO=learned-weights THEME=light OUT=.orca/shots/weights-light.png

# Run full Go vet, zero-CGO tests, race detector, manifest/hygiene checks, and Orca checks:
make check
```

Available panel check scenarios in `apps/orca-plugin/src/panel.check.ts`:
`busy-queue`, `idle-healthy`, `learned-weights`, `shadow-evaluation`, `setup-needed`.

### 3. Dogfood Live (`make dev-use`) & Switch Back (`make dev-main`)

When you are ready to exercise your branch against real agent workloads on your machine:

```sh
make dev-use
```

`make dev-use` performs four safe operations in order:

1. Compiles `./cmd/berth` (`CGO_ENABLED=0`) with version `<semver>-dev+<branch>.<sha>` to a temporary file and atomically `mv`s it over `~/.local/bin/berth` (preventing `SIGKILL` on running processes).
2. Points `<BERTH_HOME>/bin/berth` (`~/Library/Application Support/berth/bin/berth` on macOS, `${XDG_DATA_HOME:-~/.local/share}/berth/bin/berth` on Linux) as a symlink to `~/.local/bin/berth` so every agent hook and IDE plugin resolves the exact same binary.
3. Sends a graceful `retire` request to any running Berth daemon (retiring immediately if idle, or draining active jobs first while preserving stack leases).
4. Switches or reloads Orca's `local.berth` development plugin to the current worktree (printing the `--approve` command if Orca requests new consent).

> **Avoid duplicate hooks:** While `local.berth` is loaded in Orca, keep the community `xrchitron.berth` plugin uninstalled or disabled so `agent.tool.before` hooks and status bar items are not registered twice.

To switch both `~/.local/bin/berth` and Orca's `local.berth` back to your primary `main` checkout from any worktree:

```sh
make dev-main
```

## Cutting a Release

From a clean `main` checkout:

```sh
# Sync all 4 plugin manifests, run `make check`, and create annotated tag vX.Y.Z:
make release VERSION=0.2.0

# Or push `main` and `vX.Y.Z` to origin in one step (triggers GoReleaser):
make release VERSION=0.2.0 PUSH=1
```

Pushing `vX.Y.Z` triggers `.github/workflows/release.yaml`, which verifies tag-to-manifest parity, runs the test suite, and publishes `darwin`/`linux` (`arm64`/`amd64`) archives, raw binaries, and `checksums.txt` via GoReleaser.
