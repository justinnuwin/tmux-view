# Developing tmux-view

Notes for working on tmux-view itself: how the pieces fit, the design
decisions behind them, the tmux/shell gotchas that shaped the code, and how to
build and test.

## Layout

```
tmux/tmux.go        Thin wrapper over the tmux CLI. One Client == one server.
view/view.go        The composer: move+placeholder and share primitives.
view/view_test.go   Integration tests against scratch tmux servers.
cmd/tview/          The TUI: a Bubble Tea tree selector over the library.
tmux-view.tmux      TPM plugin entrypoint (binds a key to `tview --serve`).
```

The dependency direction is one way: `cmd/tview` -> `view` -> `tmux`. Nothing
in `view` or `tmux` knows about the TUI, and nothing knows about any program
that consumes the library. Keep it that way -- the library must stay usable on
its own.

## Data model

Everything hangs off two ideas.

- **A pane lives in exactly one window.** That is the tmux invariant the whole
  design bends around: you cannot show one real pane in two places, so bringing
  a pane into a view has to either move it (and leave something behind) or share
  the whole window it lives in.
- **`MovedItem` is the undo record.** Every compose operation returns a
  `*MovedItem` carrying exactly what `Restore` needs to reverse it: the moved
  pane id, its origin session/window, the placeholder id, and the share fields.
  The caller owns these items and is responsible for restoring them. The library
  holds no per-operation state of its own -- a `Composer` is just a tmux client
  plus an optional placeholder-command hook.

If you find yourself wanting the `Composer` to track "what's currently moved,"
stop: that state belongs to the caller (see how `cmd/tview` keeps a
`map[string]*view.MovedItem`). Keeping the library stateless is what lets two
different front-ends drive it.

## The two primitives

### move + placeholder (default)

`MovePane` does three things in order:

1. `split-window` a placeholder pane into the *source* window, so the window
   survives the move and the slot is visibly held.
2. `join-pane` the real pane into the destination window.
3. Return a `MovedItem`. If step 2 fails, the placeholder from step 1 is killed
   before returning, so a failed move never leaks a pane.

`Restore` joins the pane back next to its placeholder and kills the placeholder.
It is deliberately **idempotent and crash-tolerant** -- read the four guard
cases at the top of `Restore` before touching it:

- nil item -> error (programmer bug).
- placeholder already gone -> the pane went home on its own (someone pressed
  Enter in the placeholder); nothing to do.
- moved pane's process exited while parked -> kill the orphaned placeholder.
- join-back races the placeholder's own Enter path -> a vanished placeholder
  means success, not an error.

These cases are not hypothetical; each corresponds to a real sequence a user or
a monitoring caller can trigger. There are regression tests for the important
ones -- don't collapse the guards.

### share (link-window)

`ShareWindow` uses `link-window` to show a whole window in another session
without moving anything, and `Restore` uses plain `unlink-window`. **Never add
`-k` to that unlink.** Plain `unlink-window` refuses to remove a window's last
link, which is exactly what protects a window whose origin was closed while
shared from being destroyed (and its processes killed). There is a test guarding
this (`TestShareRestoreDoesNotDestroyWhenOriginClosed`); if it starts failing,
the fix is almost never "add -k."

Pair sharing with `SetViewerIgnoreSize` (`refresh-client -f ignore-size`) so the
viewing client drops out of tmux's window-size negotiation and switching to the
shared window never resizes the source.

## The placeholder script -- shell portability

The placeholder pane runs an interactive POSIX-sh script (`placeholderScript` in
`view/view.go`) that draws a boxed status screen and, on Enter, pulls the moved
pane back home. tmux runs it via the user's **default shell**, which on this
machine is zsh, so the script has to survive both sh and zsh. Two bugs already
bit here -- both are load-bearing, do not "simplify" them:

- Escape codes are built with `C=$(printf '\033[1;36m')`, **not** `$E[1;36m`.
  In zsh, `$VAR[...]` is array-subscript syntax and the literal form dies with
  "invalid subscript."
- The read loop uses `read -r REPLY`. `_` is a special variable in zsh; REPLY is
  the safe, portable scratch name.

If you edit the script, test it under both `sh` and `zsh` as the interactive
default shell, not just whatever your login shell happens to be. The moved pane
id is substituted for the `__MOVED__` marker; `$TMUX_PANE` is the placeholder's
own id at runtime. The script is swappable per-Composer via the
`PlaceholderCmd` field if a caller wants a different look.

## tmux CLI gotchas baked into the code

- **`display-message` lies about missing panes.** Targeting a dead pane makes
  tmux silently fall back to the *current* pane instead of erroring, so a naive
  existence check returns a false positive. `paneExists` defends against this by
  echoing `#{pane_id}` and comparing it to the id we asked for. Reuse
  `paneExists`; don't reintroduce a bare `display-message` existence check.
- **Field separator is 0x1f, not tab.** `list-panes -F` output is split on ASCII
  Unit Separator because pane titles and paths can contain whitespace (and even
  newlines/0x1f via terminal escapes). A line whose field count is wrong is
  skipped rather than mis-parsed -- rare, and better than corrupting the tree.
  Keep `scanFields` and `parseScanLine` in lockstep; they are positional.
- **Empty server is not an error.** The last session closing tears down the
  server, so `list-panes -a` fails with "no server running." `Scan` treats only
  that specific string as an empty tree. Don't broaden the match -- a real tmux
  error should still surface.
- **Pane ids are validated before use.** `validPaneID` rejects anything that
  isn't `%<digits>` before it reaches a command or the placeholder script.

## The TUI (cmd/tview)

`tview` bootstraps itself: run outside tmux it creates a session and attaches;
inside tmux it opens a new window; the actual Bubble Tea program runs behind the
hidden `--serve` flag inside a tmux pane (which is how it gets a `TMUX_PANE` to
use as the split target). The model is a flattened session->window->pane tree
with collapse state.

Bubble Tea rule that matters here: **Cmds run on their own goroutine and must
not mutate the model.** `rescan` returns a `scanMsg`; the model is only mutated
in `Update`. If you add async work, follow that split or you'll race the
renderer.

The model prunes moved items that returned home on their own (`pruneReturned`,
called on every rescan) so a pane reclaimed via its placeholder stops showing as
"(in view)."

## Build

```sh
go build -o tview ./cmd/tview
```

System Go is at `/usr/bin/go` (add `/usr/bin` to PATH if `go` isn't found).
Requires Go >= 1.22 and tmux >= 3.2.

## Test

```sh
go test ./... -count=1 -race
```

The `view` tests spin up **isolated scratch tmux servers** (`tmux -L <socket>`)
so they never touch your real sessions. Conventions that keep them reliable:

- The socket name includes both the pid and `t.Name()`, so parallel tests and
  repeated runs never collide on a socket.
- Scratch servers inherit the user's `tmux.conf`, and on this machine
  **base-index is 1** -- window/pane index 0 does not exist. Address windows by
  id (`@N`) and panes by id (`%N`), never by a hardcoded `S:0`.
- These are real-tmux integration tests, not mocks. They are the proof that the
  primitives actually compose and restore; keep new behavior covered by one.

## Development preferences

- **Keep the library front-end-agnostic.** No import of, reference to, or
  comment about any specific consuming program in `view/` or `tmux/`. Doc
  comments describe a function in terms of its own inputs and outputs.
- **Stateless composer, caller-owned undo.** New operations return a
  `MovedItem` (or extend it) rather than stashing state inside `Composer`.
- **Prefer reversible and non-destructive.** Given a choice, pick the tmux verb
  that a later `Restore` can cleanly undo, and never one that can destroy a
  user's real window or kill their processes.
- **Every tmux quirk gets a comment and, where it can bite, a test.** The
  gotchas above are subtle enough that the next person (or the next you) will
  "clean them up" and reintroduce the bug otherwise.
- Minimal diffs, boring code, ASCII only in source (including comments and
  string literals).
