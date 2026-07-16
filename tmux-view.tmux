#!/usr/bin/env bash
# tmux-view TPM entrypoint: bind a key to open a view in a new window.
#
# The view is run via `tview --serve`, which renders the selector TUI directly
# in the new window's pane. Override the key with: set -g @tmux_view_key 'X'.

CURRENT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

BIN="$CURRENT_DIR/tview"
if [ ! -x "$BIN" ]; then
	BIN="tview" # fall back to PATH
fi

KEY="$(tmux show-option -gqv @tmux_view_key)"
KEY="${KEY:-V}"

tmux bind-key "$KEY" new-window "$BIN --serve"
