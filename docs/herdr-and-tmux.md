# Using Berth in Standalone Terminals, `tmux` (TPM), and Herdr

Berth ships as a single multi-host repository. Alongside its Orca plugin (`orca-plugin.json`), the same repository works directly in any terminal, as a native `tmux` / TPM plugin (`berth.tmux`), and as a Herdr plugin (`herdr-plugin.toml`).

---

## 1. Interactive Terminal Dashboard (`berth top`)

Run the zero-dependency terminal UI from any shell (macOS and Linux):

```sh
berth top
# aliases:
berth ui
berth watch
```

### Flags

| Flag | Default | Description |
| --- | --- | --- |
| `--interval <dur>` | `2s` | Refresh interval (for example `1s`, `500ms`, or `5`) |
| `--once` | `false` | Render one snapshot frame to stdout without raw mode or alternate screen, then exit `0` |
| `--no-color` | `false` | Disable ANSI colors (also enabled automatically when `NO_COLOR` is non-empty) |
| `--no-daemon` | `false` | Read fallback state files directly instead of dialing the daemon |

### Views & Keybindings

The dashboard is responsive down to `72×20` for floating popups and narrow split panes, and mirrors the four Orca panel tabs:

1. **`[1] Queue & Leases`** — live budget progress bar, system RAM & pressure badge, swap summary, running jobs with live `phys_footprint`, selectable active stack leases, waiting queue with wait reasons, and detected background test runners / `docker compose` stacks.
2. **`[2] Learned P90`** — learned command weight table (`COMMAND`, `SAMPLES`, `ESTIMATE`, `LAST PEAK`, `SOURCE`) with `X` to reset learned samples.
3. **`[3] Telemetry & Shadow`** — live scheduling telemetry (runs, P90 coverage, average error, wait time, critical pressure excursions) plus Shadow Mode counterfactual runs.
4. **`[4] Setup & Doctor`** — live `berth doctor` diagnostics (`metrics`, `daemon`, `hook.claude`, `hook.codex`, `hook.agy`, `skills`) with `i` (`berth setup`) and `u` (`berth setup --remove`).

| Key | Action |
| --- | --- |
| `1`–`4` | Jump directly to a tab |
| `Tab` / `Shift-Tab`, `h` / `l`, `←` / `→` | Cycle tabs |
| `j` / `k`, `↑` / `↓` | Move selection (Stack Leases + Waiting Queue / Learned P90) |
| `x` | Release the selected stack lease (prompts `[y/N]`) |
| `b` | Bump the selected waiting job to `#1` (keeps normal admission gates) |
| `f` | Force-start the selected waiting job immediately (prompts `[y/N]` with held/budget & pressure) |
| `X` | Reset learned P90 samples on tab 2 (prompts `[y/N]`) |
| `i` / `u` | Install or remove agent hooks on tab 4 (prompts `[y/N]`) |
| `r` / `Space` | Refresh immediately |
| `?` | Toggle compact keybinding help in the footer |
| `q` / `Esc` / `Ctrl-C` | Restore terminal cleanly and exit |

---

## 2. Fast Status-Line Output (`--short` and `--tmux`)

For status bars and prompt segments, `berth status` provides a fast path that skips slow `sysctl`/`ps`/`docker` scans and queries an active daemon without auto-spawning one on idle polls:

```sh
berth status --short
# Idle:     Berth 46%
# Running:  Berth 2.1/4.3G (1 run)
# Waiting:  Berth 3.6/4.3G (1 run, 2 wait)
# Critical: Berth CRIT 9%

berth status --tmux
# Idle:     #[fg=green]●#[default] Berth 46%
# Warn:     #[fg=yellow]●#[default] Berth 46%
# Running:  #[fg=cyan]●#[default] Berth 2.1/4.3G · 1 run
# Waiting:  #[fg=yellow,bold]⏳ Berth 3.6/4.3G · +2 wait#[default]
# Critical: #[fg=red,bold]▲ Berth CRIT 9%#[default]
```

---

## 3. Native `tmux` & TPM Integration

### Install with TPM (Recommended)

Add Berth to `~/.tmux.conf` and press `prefix + I`:

```tmux
set -g @plugin 'xrchitron/berth'

# Insert live Berth capacity into your status bar:
set -g status-right '#{berth_status} | %H:%M '
set -g status-interval 5
```

### Configuration Options

| Option | Default | Description |
| --- | --- | --- |
| `@berth_popup_key` | `B` | Key bound with `prefix` to open `berth top` in a floating popup (falls back to `new-window` on tmux < 3.2). Set to `"off"` to disable. |
| `@berth_popup_width` | `85%` | Popup width passed to `display-popup -w` |
| `@berth_popup_height` | `80%` | Popup height passed to `display-popup -h` |
| `@berth_bin` | *(auto)* | Explicit path to the `berth` binary (otherwise checks `$BERTH_HOME/bin`, default data dir, `~/.local/bin`, `~/go/bin`, and `PATH`) |

### Manual Setup (Without TPM)

```tmux
run-shell '/path/to/berth/berth.tmux'
# Or bind directly:
set -g status-right '#(berth status --tmux) | %H:%M '
bind-key B display-popup -E -w 85% -h 80% -T " Berth " "berth top"
```

---

## 4. Herdr Plugin (`herdr-plugin.toml`)

### Install

```sh
herdr plugin install github:xrchitron/berth
```

For local development from a checkout (`plugin link` skips `[[build]]`, so run the build script once):

```sh
sh scripts/herdr-install.sh
herdr plugin link /path/to/berth
```

On `herdr plugin install`, `scripts/herdr-install.sh` builds `./cmd/berth` into `<plugin>/bin/berth` when Go is available, otherwise downloads and SHA-256 verifies the matching GitHub Release binary, or reuses an existing `berth` installation on your machine.

### Panes & Actions

| Type | ID | Description |
| --- | --- | --- |
| Pane (`popup`) | `top` | Floating 85%×80% Berth dashboard (`berth top`) |
| Pane (`split`) | `sidebar` | Persistent split pane running `berth top` |
| Action | `open-popup` | Open the Berth dashboard in a floating popup |
| Action | `open-split` | Open the Berth dashboard in a split pane beside the current work |
| Action | `setup` | Run `berth setup` to install Claude Code, Codex, and Antigravity hooks and skills |
| Action | `doctor` | Run `berth doctor` diagnostics |

### Example Herdr Keybindings (`~/.config/herdr/config.toml`)

```toml
[[keybindings]]
key = "prefix+b"
command = { plugin_action = { plugin = "xrchitron.berth", action = "open-popup" } }

[[keybindings]]
key = "prefix+B"
command = { plugin_action = { plugin = "xrchitron.berth", action = "open-split" } }
```
