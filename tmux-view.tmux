#!/usr/bin/env bash
# tmux-view TPM entrypoint: bind a key to summon tmux-view over any window.
#
# The key opens the tmux-view dashboard popup to move a pane in or share a window.
# Override the key with: set -g @tmux_view_key 'X'.

CURRENT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

BIN="$CURRENT_DIR/tview"
if [ ! -x "$BIN" ]; then
	BIN="tview" # fall back to PATH
fi

KEY="$(tmux show-option -gqv @tmux_view_key)"
KEY="${KEY:-V}"

"$BIN" install "$KEY"
