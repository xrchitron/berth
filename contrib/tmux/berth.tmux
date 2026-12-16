#!/usr/bin/env bash
# Berth tmux / TPM plugin:
#   - Interpolates #{berth_status} in status-right and status-left.
#   - Binds prefix + B (configurable via @berth_popup_key; "off" to disable)
#     to open `berth top` in a floating popup (or new-window on tmux < 3.2).
set -uo pipefail

get_tmux_option() {
  local option="$1"
  local default_value="$2"
  local value
  value="$(tmux show-option -gqv "$option" 2>/dev/null || true)"
  if [ -z "$value" ]; then
    printf '%s' "$default_value"
  else
    printf '%s' "$value"
  fi
}

resolve_berth_bin() {
  local configured
  configured="$(get_tmux_option "@berth_bin" "")"
  if [ -n "$configured" ]; then
    # Expand a leading tilde if the user set @berth_bin "~/.local/bin/berth".
    configured="${configured/#\~/$HOME}"
    if [ -x "$configured" ]; then
      printf '%s' "$configured"
      return 0
    fi
  fi

  local candidates=()
  if [ -n "${BERTH_HOME:-}" ]; then
    candidates+=("${BERTH_HOME}/bin/berth")
  fi
  candidates+=(
    "$HOME/Library/Application Support/berth/bin/berth"
    "${XDG_DATA_HOME:-$HOME/.local/share}/berth/bin/berth"
  )

  local c
  for c in "${candidates[@]}"; do
    if [ -x "$c" ]; then
      printf '%s' "$c"
      return 0
    fi
  done

  if command -v berth >/dev/null 2>&1; then
    command -v berth
    return 0
  fi

  local fallback_candidates=(
    "$HOME/.local/bin/berth"
    "/opt/homebrew/bin/berth"
    "/usr/local/bin/berth"
    "/home/linuxbrew/.linuxbrew/bin/berth"
  )
  if [ -n "${GOPATH:-}" ]; then
    local IFS=':'
    local gp
    for gp in $GOPATH; do
      if [ -n "$gp" ]; then
        fallback_candidates+=("${gp}/bin/berth")
      fi
    done
  fi
  fallback_candidates+=("$HOME/go/bin/berth")

  for c in "${fallback_candidates[@]}"; do
    if [ -x "$c" ]; then
      printf '%s' "$c"
      return 0
    fi
  done

  return 1
}

supports_display_popup() {
  local raw ver major minor
  raw="$(tmux -V 2>/dev/null || true)"
  # Parse "tmux 3.6a", "tmux next-3.4", "tmux 3.2", etc.
  ver="$(printf '%s' "$raw" | sed -nE 's/.*([0-9]+\.[0-9]+).*/\1/p' | head -n 1)"
  if [ -z "$ver" ]; then
    return 1
  fi
  major="${ver%%.*}"
  minor="${ver#*.}"
  if [ "$major" -gt 3 ] || { [ "$major" -eq 3 ] && [ "$minor" -ge 2 ]; }; then
    return 0
  fi
  return 1
}

interpolate_status_option() {
  local option="$1"
  local replacement="$2"
  local current updated
  current="$(tmux show-option -gqv "$option" 2>/dev/null || true)"
  if [ -z "$current" ]; then
    return 0
  fi
  if [[ "$current" != *"#{berth_status}"* ]]; then
    return 0
  fi
  updated="${current//\#\{berth_status\}/$replacement}"
  tmux set-option -gq "$option" "$updated"
}

sh_quote() {
  local s="$1"
  printf "'%s'" "${s//\'/\'\\\'\'}"
}

main() {
  local berth_bin=""
  berth_bin="$(resolve_berth_bin || true)"

  local status_cmd popup_cmd quoted_bin
  if [ -n "$berth_bin" ]; then
    quoted_bin="$(sh_quote "$berth_bin")"
    status_cmd="#(${quoted_bin} status --tmux)"
    popup_cmd="${quoted_bin} top"
  else
    status_cmd='#(sh -c '\''command -v berth >/dev/null 2>&1 && exec berth status --tmux || printf "#[fg=yellow]Berth (not installed)#[default]"'\'')'
    popup_cmd='sh -c '\''if command -v berth >/dev/null 2>&1; then exec berth top; fi; printf "berth binary not found.\nInstall: go install github.com/xrchitron/berth/cmd/berth@latest\nReleases: https://github.com/xrchitron/berth/releases\n\nPress Enter to close..."; read -r _'\'''
  fi

  interpolate_status_option "status-right" "$status_cmd"
  interpolate_status_option "status-left" "$status_cmd"

  local popup_key popup_w popup_h
  popup_key="$(get_tmux_option "@berth_popup_key" "B")"
  if [ "$popup_key" != "off" ] && [ "$popup_key" != "none" ]; then
    popup_w="$(get_tmux_option "@berth_popup_width" "85%")"
    popup_h="$(get_tmux_option "@berth_popup_height" "80%")"
    if supports_display_popup; then
      tmux bind-key "$popup_key" display-popup -E -w "$popup_w" -h "$popup_h" -T " Berth " "$popup_cmd"
    else
      tmux bind-key "$popup_key" new-window -n berth "$popup_cmd"
    fi
  fi
}

main "$@"
