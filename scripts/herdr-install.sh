#!/bin/sh
# Build or install the berth binary into <plugin-root>/bin/berth for Herdr.
#
# Resolution order:
#   1. Build from source with `go build` when Go is available (unless BERTH_HERDR_PREFER_DOWNLOAD=1).
#   2. Download the release binary for the version in herdr-plugin.toml and verify SHA-256 against checksums.txt.
#   3. Reuse an already-installed berth binary ($BERTH_HOME/bin/berth, ~/.local/bin/berth, ~/go/bin/berth, PATH).
set -u

ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd) || exit 1
cd "$ROOT" || exit 1

BIN_DIR="$ROOT/bin"
TARGET="$BIN_DIR/berth"
REPO_URL="https://github.com/xrchitron/berth"

say() { printf 'berth(herdr-install): %s\n' "$*" >&2; }

version=$(sed -n 's/^version[[:space:]]*=[[:space:]]*"\([^"]*\)".*/\1/p' "$ROOT/herdr-plugin.toml" | head -n 1)
if [ -z "$version" ]; then
  say "cannot read version from herdr-plugin.toml"
  exit 1
fi

detect_platform() {
  case "$(uname -s)" in
    Darwin) os="darwin" ;;
    Linux)  os="linux" ;;
    *) return 1 ;;
  esac
  arch="$(uname -m)"
  # A shell under Rosetta reports x86_64 on Apple Silicon; select native arm64.
  if [ "$os" = "darwin" ] && [ "$(sysctl -n hw.optional.arm64 2>/dev/null || true)" = "1" ]; then
    arch="arm64"
  fi
  case "$arch" in
    arm64 | aarch64) arch="arm64" ;;
    x86_64 | amd64)  arch="amd64" ;;
    *) return 1 ;;
  esac
  printf '%s_%s\n' "$os" "$arch"
}

fetch() {
  url="$1"
  dest="$2"
  if command -v curl >/dev/null 2>&1; then
    curl -fsSL --retry 2 --connect-timeout 15 --max-time 300 -o "$dest" "$url"
  elif command -v wget >/dev/null 2>&1; then
    wget -q -T 30 --tries=2 -O "$dest" "$url"
  else
    say "neither curl nor wget is available"
    return 1
  fi
}

sha256_file() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$1" | awk '{print $1}'
  else
    say "neither sha256sum nor shasum is available"
    return 1
  fi
}

install_atomic() {
  src="$1"
  mkdir -p "$BIN_DIR" || return 1
  tmpbin="$BIN_DIR/.berth.tmp.$$"
  if ! cp "$src" "$tmpbin" || ! chmod 755 "$tmpbin"; then
    rm -f "$tmpbin"
    return 1
  fi
  if ! "$tmpbin" version >/dev/null 2>&1; then
    rm -f "$tmpbin"
    say "candidate binary failed 'berth version' sanity check"
    return 1
  fi
  if ! mv -f "$tmpbin" "$TARGET"; then
    rm -f "$tmpbin"
    return 1
  fi
  return 0
}

build_from_source() {
  if ! command -v go >/dev/null 2>&1; then
    return 1
  fi
  if [ ! -f "$ROOT/go.mod" ] || [ ! -d "$ROOT/cmd/berth" ]; then
    return 1
  fi
  mkdir -p "$BIN_DIR" || return 1
  tmpbin="$BIN_DIR/.berth.build.$$"
  say "building berth v$version from source..."
  if CGO_ENABLED=0 go build -trimpath \
    -ldflags "-s -w -X github.com/xrchitron/berth/internal/version.Version=$version" \
    -o "$tmpbin" ./cmd/berth; then
    chmod 755 "$tmpbin" && mv -f "$tmpbin" "$TARGET" && return 0
  fi
  rm -f "$tmpbin"
  say "go build failed; trying fallback installation paths"
  return 1
}

download_release() {
  plat=$(detect_platform) || {
    say "unsupported platform $(uname -s)/$(uname -m)"
    return 1
  }
  asset="berth_${version}_${plat}"
  base="${BERTH_DOWNLOAD_BASE:-$REPO_URL/releases/download/v$version}"
  tmp=$(mktemp -d 2>/dev/null || mktemp -d -t berth-herdr) || return 1
  say "downloading $asset from $base..."
  ok=1
  if fetch "$base/$asset" "$tmp/$asset" && fetch "$base/checksums.txt" "$tmp/checksums.txt"; then
    expected=$(awk -v name="$asset" '$2 == name || $2 == "*" name {print tolower($1); exit}' "$tmp/checksums.txt")
    actual=$(sha256_file "$tmp/$asset" | tr '[:upper:]' '[:lower:]')
    if [ -z "$expected" ]; then
      say "checksums.txt has no entry for $asset"
    elif [ "$expected" != "$actual" ]; then
      say "SHA-256 mismatch for $asset (expected $expected, got $actual)"
    elif install_atomic "$tmp/$asset"; then
      ok=0
    fi
  else
    say "release download unavailable for v$version"
  fi
  rm -rf "$tmp"
  return $ok
}

reuse_existing() {
  if [ -n "${BERTH_HOME:-}" ] && [ -x "$BERTH_HOME/bin/berth" ]; then
    if install_atomic "$BERTH_HOME/bin/berth"; then
      say "installed berth from existing binary at $BERTH_HOME/bin/berth"
      return 0
    fi
  fi
  for cand in \
    "$HOME/Library/Application Support/berth/bin/berth" \
    "${XDG_DATA_HOME:-$HOME/.local/share}/berth/bin/berth" \
    "$HOME/.local/bin/berth" \
    "$HOME/go/bin/berth" \
    "/opt/homebrew/bin/berth" \
    "/usr/local/bin/berth"
  do
    if [ -n "$cand" ] && [ -x "$cand" ]; then
      if install_atomic "$cand"; then
        say "installed berth from existing binary at $cand"
        return 0
      fi
    fi
  done
  if existing=$(command -v berth 2>/dev/null); then
    if install_atomic "$existing"; then
      say "installed berth from PATH ($existing)"
      return 0
    fi
  fi
  return 1
}

if [ "${BERTH_HERDR_PREFER_DOWNLOAD:-0}" = "1" ]; then
  download_release || build_from_source || reuse_existing
else
  build_from_source || download_release || reuse_existing
fi

if [ -x "$TARGET" ]; then
  say "ready: $TARGET ($("$TARGET" version 2>/dev/null || printf 'v%s' "$version"))"
  exit 0
fi

say "failed to install berth. Install Go 1.23+ or download berth from $REPO_URL/releases"
exit 1
