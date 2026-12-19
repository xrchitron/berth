# Berth for VS Code, Cursor & JetBrains IDEs

Berth ships native IDE integrations alongside the Orca plugin so developers running parallel coding agents in **VS Code**, **Cursor**, **Windsurf**, **VSCodium**, and **JetBrains IDEs** (IntelliJ IDEA, GoLand, WebStorm, PyCharm, Android Studio, CLion, RustRover) share the exact same `berth` CLI queue, learned P90 memory weights, and SHA-256 verified binary installer.

---

## VS Code, Cursor, Windsurf & VSCodium (`apps/vscode-extension`)

### Features
- **Zero runtime npm dependencies** — compiled TypeScript using only Node built-ins and the `vscode` API (`engines.vscode: ^1.85.0`).
- **Live Status Bar** — right-aligned indicator (`$(pulse) Berth · 46% free`, `$(pulse) Berth 2.1/4.3 GB · 1 run`, `$(warning) Berth · 2 waiting`, `$(error) Berth · critical`) with theme-aware warning/error backgrounds; clicking opens the Berth sidebar.
- **Native Sidebar Webview** — styled with `--vscode-*` CSS variables (Dark, Light, and High-Contrast themes) and a strict nonce Content-Security-Policy (`default-src 'none'`), with four tabs:
  1. **Queue & Leases** — shared budget & host RAM bars, pressure badge, running jobs, active stack leases with **Release**, and waiting queue with **Bump** and modal-confirmed **Force Run**.
  2. **Learned P90** — sortable command footprint table with modal-confirmed **Reset**.
  3. **Telemetry & Shadow** — P90 coverage, wait/error metrics, critical excursions, and recent run comparisons.
  4. **Setup & Doctor** — SHA-256 verified **Install / Update Berth**, **Setup Hooks** / **Remove Hooks** (Claude Code, Codex, Antigravity), **Open `berth top` in Terminal**, and Doctor checks.
- **Commands**:
  - `Berth: Show Queue & Memory` (`berth.openDashboard`)
  - `Berth: Open Interactive TUI in Terminal` (`berth.openTui`)
  - `Berth: Refresh Status` (`berth.refresh`)
  - `Berth: Release Stack Lease...` (`berth.releaseLease`)
  - `Berth: Bump Queued Job to Front...` (`berth.bumpWaiter`)
  - `Berth: Force-Start Queued Job...` (`berth.forceWaiter`)
  - `Berth: Install / Update Berth Binary` (`berth.installBinary`)
  - `Berth: Setup Agent Hooks (Claude, Codex, Antigravity)` (`berth.setupHooks`)
  - `Berth: Remove Agent Hooks` (`berth.removeHooks`)
  - `Berth: Reset Learned Memory Weights` (`berth.resetStats`)
- **Settings**: `berth.binaryPath`, `berth.berthHome`, `berth.pollIntervalMs` (default `5000`, range `1000`–`60000`).

### Build, Test & Package Locally

```sh
cd apps/vscode-extension
npm install
npm run typecheck
npm run build
npm test
npm run package   # produces berth-0.1.0.vsix
```

Install the local `.vsix` into VS Code or Cursor:

```sh
code --install-extension apps/vscode-extension/berth-0.1.0.vsix
# or for Cursor:
cursor --install-extension apps/vscode-extension/berth-0.1.0.vsix
```

### Publish to VS Code Marketplace & OpenVSX (Cursor / Windsurf / VSCodium)

```sh
cd apps/vscode-extension
npm run build

# Visual Studio Marketplace (VS Code)
npx @vscode/vsce publish

# OpenVSX Registry (Cursor, Windsurf, VSCodium)
npx ovsx publish berth-0.1.0.vsix -p "$OVSX_PAT"
```

---

## JetBrains IDEs (`apps/jetbrains-plugin`)

Supports **IntelliJ IDEA, GoLand, WebStorm, PyCharm, Android Studio, CLion, and RustRover** (`2024.1+`, `since-build="241"`, with no `until-build` cap).

### Features
- **Zero JCEF memory overhead** — native Swing UI (`JBTabbedPane`, `JBTable`, `JBScrollPane`, `JBLabel`, `JProgressBar`) matching JetBrains New UI (Dark & Light) natively.
- **Bottom-Right Status Bar Widget** — displays live memory/queue status (`Berth · 46% free`, `Berth 2.1/4.3 GB · 1 run`, `Berth · +2 waiting`, `Berth · critical`); clicking toggles the right-side **Berth** tool window.
- **4-Tab Tool Window** — Queue & Leases (with **Release Selected Lease** confirmation and Waiting Queue **Bump** / **Force Run** confirmation), Learned P90 (sortable `JBTable` + **Reset Samples** confirmation), Telemetry & Shadow, and Setup & Doctor (**Install / Update Berth**, **Setup Hooks**, **Remove Hooks**, **Open `berth top` in Terminal**).
- **Settings** — `Settings → Tools → Berth` (`binaryPath`, `BERTH_HOME`, `pollIntervalMs`).
- **Tools Menu** — `Tools → Berth` actions (`Open Dashboard`, `Open TUI in Terminal`, `Refresh Status`, `Setup Agent Hooks`, `Remove Agent Hooks`, `Install / Update Berth Binary`).
- **Pure-JVM SHA-256 Installer** — uses `java.net.http.HttpClient` + `MessageDigest("SHA-256")` to fetch `checksums.txt` and `berth_<ver>_<os>_<arch>` from GitHub Releases and install atomically to `<BERTH_HOME>/bin/berth`.

### Build, Test & Run Locally

Requires **JDK 17+** and **Gradle 8.10+** (or generate a wrapper with `gradle wrapper`).

```sh
cd apps/jetbrains-plugin
gradle test          # run JUnit 5 unit tests
gradle buildPlugin   # produces build/distributions/berth-jetbrains-plugin-0.1.0.zip
gradle runIde        # launch sandboxed IntelliJ IDEA with Berth preloaded
```

Install the built ZIP into any JetBrains IDE via `Settings → Plugins → ⚙ → Install Plugin from Disk...`.

### Publish to JetBrains Marketplace

Set `JETBRAINS_PUBLISH_TOKEN` (and optional `JETBRAINS_CERTIFICATE_CHAIN`, `JETBRAINS_PRIVATE_KEY`, `JETBRAINS_PRIVATE_KEY_PASSWORD`) and run:

```sh
cd apps/jetbrains-plugin
gradle verifyPlugin
gradle publishPlugin
```

---

## Suggested GitHub Actions CI Jobs

When adding IDE build & test checks to `.github/workflows/`, you can run both extensions in parallel:

```yaml
jobs:
  vscode-extension:
    runs-on: ubuntu-latest
    defaults:
      run:
        working-directory: apps/vscode-extension
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-node@v4
        with:
          node-version: 20
      - run: npm ci
      - run: npm run typecheck
      - run: npm run build
      - run: npm test

  jetbrains-plugin:
    runs-on: ubuntu-latest
    defaults:
      run:
        working-directory: apps/jetbrains-plugin
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-java@v4
        with:
          distribution: temurin
          java-version: 17
      - uses: gradle/actions/setup-gradle@v4
        with:
          gradle-version: '8.12'
      - run: gradle test buildPlugin
```
