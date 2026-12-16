#!/bin/sh
# Herdr plugin entrypoint wrapper for Berth panes and actions.
set -u

PLUGIN_ROOT="${HERDR_PLUGIN_ROOT:-$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)}"
HERDR_BIN="${HERDR_BIN_PATH:-herdr}"
PLUGIN_ID="${HERDR_PLUGIN_ID:-xrchitron.berth}"

resolve_berth() {
  if [ -n "${BERTH_BIN:-}" ] && [ -x "$BERTH_BIN" ]; then
    printf '%s\n' "$BERTH_BIN"
    return 0
  fi
  if [ -x "$PLUGIN_ROOT/bin/berth" ]; then
    printf '%s\n' "$PLUGIN_ROOT/bin/berth"
    return 0
  fi
  if [ -n "${BERTH_HOME:-}" ] && [ -x "$BERTH_HOME/bin/berth" ]; then
    printf '%s\n' "$BERTH_HOME/bin/berth"
    return 0
  fi
  for cand in \
    "$HOME/Library/Application Support/berth/bin/berth" \
    "${XDG_DATA_HOME:-$HOME/.local/share}/berth/bin/berth"
  do
    if [ -n "$cand" ] && [ -x "$cand" ]; then
      printf '%s\n' "$cand"
      return 0
    fi
  done
  if existing=$(command -v berth 2>/dev/null); then
    printf '%s\n' "$existing"
    return 0
  fi
  for cand in \
    "$HOME/.local/bin/berth" \
    "/opt/homebrew/bin/berth" \
    "/usr/local/bin/berth" \
    "/home/linuxbrew/.linuxbrew/bin/berth"
  do
    if [ -n "$cand" ] && [ -x "$cand" ]; then
      printf '%s\n' "$cand"
      return 0
    fi
  done
  if [ -n "${GOPATH:-}" ]; then
    old_ifs=$IFS
    IFS=:
    for gp in $GOPATH; do
      if [ -n "$gp" ] && [ -x "$gp/bin/berth" ]; then
        IFS=$old_ifs
        printf '%s\n' "$gp/bin/berth"
        return 0
      fi
    done
    IFS=$old_ifs
  fi
  if [ -x "$HOME/go/bin/berth" ]; then
    printf '%s\n' "$HOME/go/bin/berth"
    return 0
  fi
  return 1
}

missing_binary_notice() {
  printf 'berth binary not found.\n' >&2
  printf 'Run: sh "%s/scripts/herdr-install.sh"\n' "$PLUGIN_ROOT" >&2
  printf 'Or:  go install github.com/xrchitron/berth/cmd/berth@latest\n' >&2
  if [ -t 0 ] && [ -t 1 ]; then
    printf '\nPress Enter to close...' >&2
    read -r _
  fi
  exit 1
}

cmd="${1:-top}"
if [ $# -gt 0 ]; then
  shift
fi

case "$cmd" in
  top)
    berth_bin=$(resolve_berth) || missing_binary_notice
    exec "$berth_bin" top "$@"
    ;;
  open-popup)
    exec "$HERDR_BIN" plugin pane open \
      --plugin "$PLUGIN_ID" \
      --entrypoint top \
      --placement popup \
      --focus
    ;;
  open-split)
    if [ -n "${HERDR_PANE_ID:-}" ]; then
      exec "$HERDR_BIN" plugin pane open \
        --plugin "$PLUGIN_ID" \
        --entrypoint sidebar \
        --placement split \
        --direction right \
        --target-pane "$HERDR_PANE_ID" \
        --focus
    fi
    exec "$HERDR_BIN" plugin pane open \
      --plugin "$PLUGIN_ID" \
      --entrypoint sidebar \
      --placement split \
      --direction right \
      --focus
    ;;
  setup)
    berth_bin=$(resolve_berth) || missing_binary_notice
    exec "$berth_bin" setup "$@"
    ;;
  doctor)
    berth_bin=$(resolve_berth) || missing_binary_notice
    exec "$berth_bin" doctor "$@"
    ;;
  *)
    printf 'herdr-berth.sh: unknown command %s\n' "$cmd" >&2
    exit 2
    ;;
esac
