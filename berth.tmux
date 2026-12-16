#!/usr/bin/env bash
# Root TPM entrypoint (`set -g @plugin 'xrchitron/berth'`).
CURRENT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
exec "$CURRENT_DIR/contrib/tmux/berth.tmux" "$@"
