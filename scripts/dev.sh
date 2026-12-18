#!/usr/bin/env bash
# Worktree + symlink development, isolated verification, live dogfooding, and release helper.
set -euo pipefail

WORKTREE_ROOT="$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)"
CHECK_TMP_HOME=""

cleanup_check_tmp() {
  if [ -n "${CHECK_TMP_HOME:-}" ] && [ -d "$CHECK_TMP_HOME" ]; then
    retire_running_daemon "$CHECK_TMP_HOME"
    rm -rf "$CHECK_TMP_HOME"
  fi
}
trap cleanup_check_tmp EXIT

say() {
  printf 'berth(dev): %s\n' "$*" >&2
}

die() {
  printf 'berth(dev): error: %s\n' "$*" >&2
  exit 1
}

primary_worktree() {
  git -C "$WORKTREE_ROOT" worktree list --porcelain | awk '/^worktree / { sub(/^worktree /, ""); print; exit }'
}

default_berth_home() {
  if [ -n "${BERTH_HOME:-}" ]; then
    printf '%s\n' "$BERTH_HOME"
    return
  fi
  case "$(uname -s)" in
    Darwin)
      printf '%s/Library/Application Support/berth\n' "$HOME"
      ;;
    *)
      printf '%s/berth\n' "${XDG_DATA_HOME:-$HOME/.local/share}"
      ;;
  esac
}

branch_slug() {
  local dir="$1"
  local ref
  ref="$(git -C "$dir" rev-parse --abbrev-ref HEAD 2>/dev/null || echo detached)"
  if [ "$ref" = "HEAD" ]; then
    ref="detached-$(git -C "$dir" rev-parse --short HEAD 2>/dev/null || echo unknown)"
  fi
  printf '%s' "$ref" | tr -cs 'A-Za-z0-9._-' '-' | sed 's/^-//; s/-$//'
}

read_manifest_version() {
  local dir="$1"
  python3 - "$dir/orca-plugin.json" <<'PY'
import json, sys
with open(sys.argv[1], "r", encoding="utf-8") as f:
    print(json.load(f)["version"])
PY
}

retire_running_daemon() {
  local bhome="$1"
  local sock="$bhome/berth.sock"
  if [ ! -S "$sock" ]; then
    return 0
  fi
  python3 - "$sock" <<'PY' || true
import json, socket, sys

sock_path = sys.argv[1]
s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
s.settimeout(0.4)
try:
    s.connect(sock_path)
    s.sendall(b'{"type":"retire"}\n')
    raw = b""
    while not raw.endswith(b"\n"):
        chunk = s.recv(4096)
        if not chunk:
            break
        raw += chunk
    if raw:
        resp = json.loads(raw.decode("utf-8", errors="replace"))
        rtype = resp.get("type", "")
        rver = resp.get("version", "unknown")
        if rtype == "ok":
            print(f"berth(dev): retired idle daemon ({rver}); next command starts the new binary.", file=sys.stderr)
        elif rtype == "busy":
            print(f"berth(dev): daemon ({rver}) marked retire-when-idle; active jobs will drain first.", file=sys.stderr)
except Exception:
    pass
finally:
    s.close()
PY
}

print_orca_approval_hint() {
  local subcmd="$1"
  local target_dir="$2"
  local json_out="$3"
  python3 - "$subcmd" "$target_dir" "$json_out" <<'PY'
import json, shlex, sys

subcmd, target_dir, raw = sys.argv[1], sys.argv[2], sys.argv[3]
fp = ""
try:
    data = json.loads(raw)
    for container in (data, data.get("error") or {}, data.get("result") or {}):
        if isinstance(container, dict):
            fp = container.get("consentFingerprint") or container.get("fingerprint") or fp
except Exception:
    pass

quoted_dir = shlex.quote(target_dir)
if fp:
    print(f"berth(dev): Orca requires approval for {target_dir}. Run:", file=sys.stderr)
    print(f"  orca plugin dev {subcmd} {quoted_dir} --approve {shlex.quote(fp)}", file=sys.stderr)
else:
    print(f"berth(dev): Orca requires approval for {target_dir}. Raw response:", file=sys.stderr)
    print(raw, file=sys.stderr)
PY
}

sync_orca_dev_plugin() {
  local target_dir="$1"
  if ! command -v orca >/dev/null 2>&1; then
    say "orca CLI not found on PATH; skipped Orca dev plugin sync."
    return 0
  fi

  local list_json=""
  if list_json="$(orca plugin list --json 2>/dev/null)"; then
    python3 - "$list_json" <<'PY' || true
import json, sys
data = json.loads(sys.argv[1])
keys = {p.get("pluginKey") for p in (data.get("result") or {}).get("plugins", [])}
if "xrchitron.berth" in keys:
    print("berth(dev): warning: community plugin 'xrchitron.berth' is also installed; uninstall or disable it during local dev to avoid duplicate hooks.", file=sys.stderr)
PY
  fi

  if [ ! -d "$target_dir/.orca/types" ]; then
    orca plugin types "$target_dir" >/dev/null 2>&1 || true
  fi

  local out=""
  local rc=0
  set +e
  out="$(orca plugin dev reload "$target_dir" --json 2>&1)"
  rc=$?
  set -e

  if [ "$rc" -eq 0 ]; then
    say "Orca local.berth reloaded at $target_dir"
    return 0
  fi
  if [ "$rc" -eq 3 ]; then
    print_orca_approval_hint "reload" "$target_dir" "$out"
    return 0
  fi

  # Different worktree was previously loaded as local.berth: switch folder cleanly.
  orca plugin dev unload local.berth --json >/dev/null 2>&1 || true
  set +e
  out="$(orca plugin dev load "$target_dir" --json 2>&1)"
  rc=$?
  set -e

  if [ "$rc" -eq 0 ]; then
    say "Orca local.berth switched to $target_dir"
    return 0
  fi
  if [ "$rc" -eq 3 ]; then
    print_orca_approval_hint "load" "$target_dir" "$out"
    return 0
  fi

  printf '%s\n' "$out" >&2
  die "orca plugin dev load failed (exit $rc)"
}

activate_dir() {
  local target_dir="$1"
  [ -d "$target_dir" ] || die "directory does not exist: $target_dir"
  [ -f "$target_dir/orca-plugin.json" ] || die "missing orca-plugin.json in $target_dir"

  local base_ver slug short_sha dirty_suffix="" exact_tag="" build_ver
  base_ver="$(read_manifest_version "$target_dir")"
  slug="$(branch_slug "$target_dir")"
  short_sha="$(git -C "$target_dir" rev-parse --short HEAD 2>/dev/null || echo unknown)"
  if [ -n "$(git -C "$target_dir" status --porcelain 2>/dev/null || true)" ]; then
    dirty_suffix=".dirty"
  fi
  exact_tag="$(git -C "$target_dir" describe --tags --exact-match HEAD 2>/dev/null || true)"
  if [ -z "$dirty_suffix" ] && [ "$exact_tag" = "v${base_ver}" ]; then
    build_ver="${base_ver}"
  else
    build_ver="${base_ver}-dev+${slug}.${short_sha}${dirty_suffix}"
  fi

  local local_bin_dir="$HOME/.local/bin"
  local local_bin="$local_bin_dir/berth"
  mkdir -p "$local_bin_dir"
  local tmp_bin="$local_bin_dir/.berth.tmp.$$"

  say "building $build_ver from $target_dir..."
  if ! (
    cd "$target_dir" &&
    CGO_ENABLED=0 go build \
      -trimpath \
      -ldflags "-s -w -X github.com/xrchitron/berth/internal/version.Version=${build_ver}" \
      -o "$tmp_bin" \
      ./cmd/berth
  ); then
    rm -f "$tmp_bin"
    die "go build failed"
  fi

  chmod 755 "$tmp_bin"
  if ! "$tmp_bin" version >/dev/null 2>&1; then
    rm -f "$tmp_bin"
    die "built binary failed 'berth version' check"
  fi

  # Atomic rename avoids Apple Silicon code-signature SIGKILL on in-use binaries.
  mv -f "$tmp_bin" "$local_bin"
  say "installed $local_bin ($("$local_bin" version | tr '\n' ' ' | sed 's/[[:space:]]*$//'))"

  local bhome
  bhome="$(default_berth_home)"
  mkdir -p "$bhome/bin"
  ln -sfn "$local_bin" "$bhome/bin/berth"
  say "symlinked $bhome/bin/berth -> $local_bin"

  retire_running_daemon "$bhome"
  sync_orca_dev_plugin "$target_dir"
}

cmd_setup_worktree() {
  cd "$WORKTREE_ROOT"
  if command -v orca >/dev/null 2>&1; then
    orca plugin types .
    say "generated .orca/types/"
  else
    say "orca CLI not found on PATH; skipped .orca/types generation."
  fi

  if [ -f "apps/vscode-extension/package-lock.json" ] && [ ! -d "apps/vscode-extension/node_modules" ]; then
    if [ "${INSTALL_DEPS:-0}" = "1" ]; then
      say "installing apps/vscode-extension devDependencies..."
      (cd apps/vscode-extension && npm ci)
    else
      say "apps/vscode-extension/node_modules missing; run 'INSTALL_DEPS=1 make setup-worktree' if editing the VS Code extension."
    fi
  fi
}

cmd_test_sandbox() {
  cd "$WORKTREE_ROOT"
  local slug sandbox_home
  slug="$(branch_slug "$WORKTREE_ROOT")"
  sandbox_home="${TMPDIR:-/tmp}/berth-sandbox-${slug}"
  mkdir -p "$sandbox_home"
  chmod 700 "$sandbox_home"

  if [ "$#" -eq 0 ]; then
    set -- status
  fi
  say "running in isolated BERTH_HOME=$sandbox_home: berth $*"
  local rc=0
  set +e
  BERTH_HOME="$sandbox_home" CGO_ENABLED=0 go run ./cmd/berth "$@"
  rc=$?
  set -e
  retire_running_daemon "$sandbox_home" >/dev/null 2>&1 || true
  return "$rc"
}

verify_manifests_and_hygiene() {
  cd "$WORKTREE_ROOT"
  python3 - <<'PY'
import json, os, re, sys

if os.path.exists("package.json") or os.path.exists("apps/orca-plugin/package.json"):
    sys.exit("Unexpected package.json: Berth Orca plugin must remain zero-dependency.")

with open("orca-plugin.json", "r", encoding="utf-8") as f:
    manifest = json.load(f)

assert manifest.get("manifestVersion") == 2, "manifestVersion must be 2"
assert manifest.get("id") == "berth", "id must be berth"
assert "publisher" not in manifest, "publisher must be omitted for manifest v2"
assert manifest.get("execution") == "trusted-worker"
assert manifest.get("license") == "MIT"

for path_field in [manifest.get("icon"), manifest.get("cover", {}).get("path"), manifest.get("main")]:
    assert path_field and os.path.isfile(path_field), f"Missing asset or entry: {path_field}"
for shot in manifest.get("screenshots", []):
    assert os.path.isfile(shot["path"]), f"Missing screenshot: {shot['path']}"

with open("herdr-plugin.toml", "r", encoding="utf-8") as f:
    herdr_ver = re.search(r'^version\s*=\s*"([^"]+)"', f.read(), re.M)
assert herdr_ver, "herdr-plugin.toml missing version"

with open("apps/vscode-extension/package.json", "r", encoding="utf-8") as f:
    vscode_pkg = json.load(f)
assert not vscode_pkg.get("dependencies"), "VS Code extension must have zero runtime dependencies"

with open("apps/jetbrains-plugin/gradle.properties", "r", encoding="utf-8") as f:
    jb_ver = re.search(r'^pluginVersion\s*=\s*(\S+)', f.read(), re.M)
assert jb_ver, "gradle.properties missing pluginVersion"

with open("apps/orca-plugin/src/install.ts", "r", encoding="utf-8") as f:
    orca_const = re.search(r"^export const PLUGIN_VERSION\s*=\s*'([^']+)'", f.read(), re.M)
assert orca_const, "apps/orca-plugin/src/install.ts missing PLUGIN_VERSION"

with open("apps/vscode-extension/src/install.ts", "r", encoding="utf-8") as f:
    vscode_const = re.search(r"^export const EXTENSION_VERSION\s*=\s*'([^']+)'", f.read(), re.M)
assert vscode_const, "apps/vscode-extension/src/install.ts missing EXTENSION_VERSION"

with open("apps/jetbrains-plugin/src/main/kotlin/com/github/xrchitron/berth/BerthModels.kt", "r", encoding="utf-8") as f:
    jb_const = re.search(r'^const val PLUGIN_VERSION\s*=\s*"([^"]+)"', f.read(), re.M)
assert jb_const, "BerthModels.kt missing PLUGIN_VERSION"

versions = {
    "orca-plugin.json": manifest.get("version"),
    "herdr-plugin.toml": herdr_ver.group(1),
    "apps/vscode-extension/package.json": vscode_pkg.get("version"),
    "apps/jetbrains-plugin/gradle.properties": jb_ver.group(1),
    "apps/orca-plugin/src/install.ts": orca_const.group(1),
    "apps/vscode-extension/src/install.ts": vscode_const.group(1),
    "BerthModels.kt": jb_const.group(1),
}
if len(set(versions.values())) != 1:
    sys.exit(f"Manifest version mismatch: {versions}")

print(f"berth(dev): all manifests and installer constants verified at v{manifest['version']}.", file=sys.stderr)
PY

  if git -C "$WORKTREE_ROOT" grep -nE 'git@[a-zA-Z0-9._-]+:|PRIVATE-TOKEN|ghp_[A-Za-z0-9]{20,}' -- ':!.github/workflows/ci.yaml' ':!scripts/dev.sh'; then
    die "hygiene check failed: found private SSH git URL or token pattern"
  fi
}

cmd_check() {
  cd "$WORKTREE_ROOT"
  CHECK_TMP_HOME="$(mktemp -d "${TMPDIR:-/tmp}/berth-check.XXXXXX")"
  local tmp_home="$CHECK_TMP_HOME"

  say "running zero-CGO go vet..."
  BERTH_HOME="$tmp_home" CGO_ENABLED=0 go vet ./...

  say "running zero-CGO go test..."
  BERTH_HOME="$tmp_home" CGO_ENABLED=0 go test -count=1 ./...

  say "running race detector go test..."
  if [ "$(uname -s)" = "Darwin" ]; then
    BERTH_HOME="$tmp_home" CGO_ENABLED=0 go test -race -count=1 ./...
  else
    BERTH_HOME="$tmp_home" CGO_ENABLED=1 go test -race -count=1 ./...
  fi

  verify_manifests_and_hygiene

  if command -v orca >/dev/null 2>&1; then
    [ -d ".orca/types" ] || orca plugin types .
    say "running orca plugin validate / test / check..."
    BERTH_HOME="$tmp_home" orca plugin validate .
    BERTH_HOME="$tmp_home" orca plugin test .
    BERTH_HOME="$tmp_home" orca plugin check .
  else
    say "orca CLI not found on PATH; skipped Orca plugin checks."
  fi

  say "all checks passed."
}

cmd_shot() {
  cd "$WORKTREE_ROOT"
  command -v orca >/dev/null 2>&1 || die "orca CLI is required for 'make shot'"
  [ -d ".orca/types" ] || orca plugin types . >/dev/null

  local scenario="${SCENARIO:-busy-queue}"
  local out="${OUT:-.orca/shots/preview.png}"
  mkdir -p "$(dirname "$out")"

  local out_msg=""
  local rc=0
  set +e
  if [ -n "${THEME:-}" ]; then
    out_msg="$(orca plugin shot . --scenario "$scenario" --theme "$THEME" --out "$out" 2>&1)"
    rc=$?
  else
    out_msg="$(orca plugin shot . --scenario "$scenario" --out "$out" 2>&1)"
    rc=$?
  fi
  set -e

  if [ "$rc" -ne 0 ]; then
    printf '%s\n' "$out_msg" >&2
    if printf '%s' "$out_msg" | grep -qi "hidden or minimized"; then
      say "hint: hide or minimize the Orca desktop window (e.g. Cmd-H on macOS) and re-run 'make shot'."
    fi
    return "$rc"
  fi
  say "saved scenario '$scenario' screenshot to $out"
}

cmd_release() {
  cd "$WORKTREE_ROOT"
  local raw_ver="${VERSION:-${1:-}}"
  [ -n "$raw_ver" ] || die "usage: make release VERSION=x.y.z [PUSH=1]"

  local ver="${raw_ver#v}"
  if ! printf '%s' "$ver" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+$'; then
    die "VERSION must be strict semver X.Y.Z (got '$raw_ver')"
  fi

  local branch
  branch="$(git rev-parse --abbrev-ref HEAD)"
  [ "$branch" = "main" ] || die "release must run on 'main' branch (currently on '$branch')"

  if [ -n "$(git status --porcelain)" ]; then
    die "working tree is not clean; commit or stash changes before releasing"
  fi

  if git rev-parse -q --verify "refs/tags/v${ver}" >/dev/null 2>&1; then
    die "tag v${ver} already exists"
  fi

  python3 - "$ver" <<'PY'
import json, os, re, sys

ver = sys.argv[1]

def update_json_version(path: str) -> bool:
    if not os.path.isfile(path):
        return False
    with open(path, "r", encoding="utf-8") as f:
        raw = f.read()
    data = json.loads(raw)
    changed = False
    if data.get("version") != ver:
        data["version"] = ver
        changed = True
    pkgs = data.get("packages")
    if isinstance(pkgs, dict) and "" in pkgs and isinstance(pkgs[""], dict):
        if pkgs[""].get("version") != ver:
            pkgs[""]["version"] = ver
            changed = True
    if changed:
        with open(path, "w", encoding="utf-8") as f:
            json.dump(data, f, indent=2)
            f.write("\n")
    return changed

def update_regex(path: str, pattern: str, repl: str) -> bool:
    with open(path, "r", encoding="utf-8") as f:
        raw = f.read()
    updated, count = re.subn(pattern, repl, raw, count=1, flags=re.M)
    if count == 0:
        sys.exit(f"Failed to locate version field in {path}")
    if updated != raw:
        with open(path, "w", encoding="utf-8") as f:
            f.write(updated)
        return True
    return False

touched = []
for jf in ("orca-plugin.json", "apps/vscode-extension/package.json", "apps/vscode-extension/package-lock.json"):
    if update_json_version(jf):
        touched.append(jf)
if update_regex("herdr-plugin.toml", r'^(version\s*=\s*")[^"]+(")', rf'\g<1>{ver}\g<2>'):
    touched.append("herdr-plugin.toml")
if update_regex("apps/jetbrains-plugin/gradle.properties", r'^(pluginVersion\s*=\s*)\S+', rf'\g<1>{ver}'):
    touched.append("apps/jetbrains-plugin/gradle.properties")
if update_regex("apps/orca-plugin/src/install.ts", r"^(export const PLUGIN_VERSION\s*=\s*')[^']+(')", rf"\g<1>{ver}\g<2>"):
    touched.append("apps/orca-plugin/src/install.ts")
if update_regex("apps/vscode-extension/src/install.ts", r"^(export const EXTENSION_VERSION\s*=\s*')[^']+(')", rf"\g<1>{ver}\g<2>"):
    touched.append("apps/vscode-extension/src/install.ts")
if update_regex("apps/jetbrains-plugin/src/main/kotlin/com/github/xrchitron/berth/BerthModels.kt", r'^(const val PLUGIN_VERSION\s*=\s*")[^"]+(")', rf'\g<1>{ver}\g<2>'):
    touched.append("apps/jetbrains-plugin/src/main/kotlin/com/github/xrchitron/berth/BerthModels.kt")

if touched:
    print("berth(dev): updated version in: " + ", ".join(touched), file=sys.stderr)
PY

  if [ -n "$(git status --porcelain)" ]; then
    git add \
      orca-plugin.json \
      herdr-plugin.toml \
      apps/vscode-extension/package.json \
      apps/jetbrains-plugin/gradle.properties \
      apps/orca-plugin/src/install.ts \
      apps/vscode-extension/src/install.ts \
      apps/jetbrains-plugin/src/main/kotlin/com/github/xrchitron/berth/BerthModels.kt
    [ -f apps/vscode-extension/package-lock.json ] && git add apps/vscode-extension/package-lock.json
    git commit -m "chore(release): v${ver}"
    say "committed chore(release): v${ver}"
  else
    say "all manifests already at v${ver}; no version bump commit needed."
  fi

  cmd_check

  git tag -a "v${ver}" -m "v${ver}"
  say "created annotated tag v${ver} at $(git rev-parse --short HEAD)"

  if [ "${PUSH:-0}" = "1" ]; then
    git push origin main "v${ver}"
    say "pushed main and v${ver} to origin."
  else
    say "ready to publish — run:"
    printf '  git push origin main "v%s"\n' "$ver" >&2
  fi
}

cmd_help() {
  cat <<'EOF'
Usage: make <target> [VAR=value]  (or ./scripts/dev.sh <command>)

Targets:
  setup-worktree               Generate .orca/types/ in a fresh git worktree (set INSTALL_DEPS=1 for VS Code npm ci)
  test-sandbox ARGS="status"   Run ./cmd/berth against an isolated /tmp/berth-sandbox-<branch> BERTH_HOME
  check                        Run Go vet, zero-CGO + race tests, manifest/hygiene checks, and Orca plugin checks
  shot [SCENARIO=busy-queue]   Render an isolated Orca panel preview PNG without switching the live plugin
  dev-use                      Atomically install current worktree binary to ~/.local/bin/berth, symlink BERTH_HOME/bin/berth, and switch Orca local.berth
  dev-main                     Restore ~/.local/bin/berth and Orca local.berth back to the primary main checkout
  release VERSION=x.y.z        Sync manifest versions, run full checks, and create annotated tag vX.Y.Z (set PUSH=1 to push)
EOF
}

subcmd="${1:-help}"
if [ "$#" -gt 0 ]; then
  shift
fi

case "$subcmd" in
  help|-h|--help)
    cmd_help
    ;;
  setup-worktree)
    cmd_setup_worktree "$@"
    ;;
  test-sandbox)
    cmd_test_sandbox "$@"
    ;;
  check)
    cmd_check "$@"
    ;;
  shot)
    cmd_shot "$@"
    ;;
  dev-use)
    activate_dir "$WORKTREE_ROOT"
    ;;
  dev-main)
    main_dir="$(primary_worktree)"
    [ -n "$main_dir" ] || die "unable to determine primary git worktree"
    activate_dir "$main_dir"
    ;;
  release)
    cmd_release "$@"
    ;;
  *)
    die "unknown command '$subcmd' (run './scripts/dev.sh help')"
    ;;
esac
