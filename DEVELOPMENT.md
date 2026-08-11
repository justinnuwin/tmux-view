# Developing tmux-view

Notes for working on tmux-view itself: how the pieces fit, the design
decisions behind them, the tmux/shell gotchas that shaped the code, and how to
build and test.

## Layout

```
core/tmux.go        Thin wrapper over the tmux CLI. One Client == one server.
core/view.go        The composer: move+placeholder and share primitives.
core/view_test.go   Integration tests against scratch tmux servers.
cmd/tview/main.go   Subcommand dispatch (install, __summon/__compose, __dashboard).
cmd/tview/compose.go   Key binding, menu, choose-tree, and the compose steps.
cmd/tview/dashboard.go The manage-this-view window (discovery + restore + end-session).
tmux-view.tmux      TPM plugin entrypoint (runs `tview install` to bind a key).
```

The one boundary that matters is `cmd/tview` (the front-end) vs `core` (the
reusable library): nothing in `core` knows about the TUI or any program that
consumes it, which is what lets peepingClaude import `core` without dragging in
the command. Keep it that way -- `core` must stay usable on its own.

Within `core`, the tmux CLI wrapper (`tmux.go`) and the view composition
(`view.go`) live in separate files but one package. The file split is the
boundary; keep the one-way discipline by convention -- `view.go` builds on the
`Client`/`Session`/`Pane` primitives, and `tmux.go` never reaches back into
composition. (They were once separate packages, which enforced that at compile
time, but the package split bought little that the file split doesn't, so they
were merged.)

## Data model

Everything hangs off two ideas.

- **A pane lives in exactly one window.** That is the tmux invariant the whole
  design bends around: you cannot show one real pane in two places, so bringing
  a pane into a view has to either move it (and leave something behind) or share
  the whole window it lives in.
- **`MovedItem` is the undo record, as a sealed variant type.** It is an
  interface with one concrete case per composition: `MovedPane` (pane id, origin
  session/window, placeholder) and `SharedWindow` (window, destination session).
  Each case carries only the fields it needs and knows how to `restore` itself;
  `Composer.Restore`/`Returned` just dispatch to it. The `restore`/`returned`
  methods are unexported, so the set of variants is closed to the package (adding
  a new one -- e.g. a shared pane or moved window -- means adding a struct and its
  two methods, and nothing else has to switch on a kind). `MovePane` returns
  `*MovedPane` and `ShareWindow` returns `*SharedWindow`; both satisfy `MovedItem`.
  The caller owns the items and is responsible for restoring them -- the library
  holds no per-operation state of its own.

If you find yourself wanting the `Composer` to track "what's currently moved,"
stop: that state belongs to the caller. Keeping the library stateless is what
lets two different front-ends drive it.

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
`core/view.go`) that draws a boxed status screen and, on Enter, pulls the moved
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

## The front-end (cmd/tview) -- one floating popup, no resident process

tmux-view is summoned by a key on any window and composes into *that* window.
There is deliberately **no dedicated window, no anchor pane, and no long-lived
process** -- just a floating dashboard popup plus a few short-lived `tview`
invocations. The whole UI is that one popup: it lists what's composed and offers
the compose actions.

The flow:

1. **`install`** binds the key to `run-shell -b '<self> __summon #{pane_id}'`, so
   `#{pane_id}` is the pane active when the key was pressed -- the compose target.
2. **`__summon`** opens the dashboard in a floating popup over that pane's client
   (`display-popup -c <client> -E '<self> __dashboard <session>'`). display-popup
   blocks `__summon` until the popup closes.
3. **`__dashboard`** (dashboard.go) is the Bubble Tea dashboard. It lists what's
   composed; for compose, `m`/`s` record the choice in the `@tview_pick` option
   and close the popup.
4. Back in **`__summon`**, once the popup has closed, it reads `@tview_pick`; if
   the user chose move/share it runs `choose-tree -Z` over the target pane with a
   template of `run-shell -b '<self> __compose <kind> %%'`. choose-tree runs
   *after* the popup closes -- it is a client overlay and cannot render underneath
   one.
5. **`__compose`** first **validates the selection kind** (`classifySelection`): a
   move must land on a pane line, a share on a window line, and a session is
   rejected in both. On a mismatch it flashes a `display-message` and reopens the
   picker (`openPicker`) rather than composing the wrong thing. On a match it does
   the work via the library -- `move` `MovePane`s the pane into the target's
   window, `share` `ShareWindow`s the window in.

The pick and the target pane are threaded through the `@tview_pick` and
`@tview_target` options, not process state, because `__summon`, the popup, and
`__compose` are separate processes. The target rides in `@tview_target`
specifically -- **not** the choose-tree template -- because choose-tree
substitutes a literal `%1` as well as `%%`, so a pane id like `%1` embedded in the
template would be clobbered by the selection. `classifySelection` keys off the
target form choose-tree yields (`=sess:win.pane` / `=sess:win.` / `=sess:`);
`compose_test.go` pins those forms, and the tmux-in-tmux harness live-tests the
reject-and-reopen (see below). Per-item reclaim is placeholder-driven (Enter in
the placeholder), so the compose path needs no stored state.

## The dashboard (dashboard.go)

The dashboard is the single popup, and its two jobs -- compose (`m`/`s`, deferred
to `__summon` as above) and manage what's already composed (`enter` to jump to an
item's live view, `x` to send it home, `X` to end the whole session) -- share one
Bubble Tea model.

A popup can host the dashboard even though it can't host the compose flow: the
dashboard issues no interactive tmux modes, so Bubble Tea runs in the popup's pty
exactly as in a real pane (the way `fzf`/`lazygit` do). The one thing that must
happen outside the popup is `choose-tree`, which is why it is deferred to step 4.
The session is passed to `__dashboard` as an argument rather than derived from
`$TMUX_PANE`, since a popup has no window pane of its own to resolve one from.

The hard part is that there is no resident process holding "what's composed", so
the dashboard **rediscovers it from tmux** via tags written at compose time
(`compose.go`):

- a moved pane gets a pane option `@tview_placeholder` = its placeholder id;
- a shared window gets a window option `@tview_shared_dest` = the session it was
  shared into.

`scanItems` lists the session's panes/windows and keeps the tagged ones,
rebuilding a `core.MovedItem` from each tag -- enough for `core.Restore`. Unset
options expand to empty in `-F`, so filtering is just "tag non-empty". A pane
reclaimed at its origin has left the session, so it simply stops being found;
`restoreItem` also clears the tag after a restore so a pane moved *within* its
own session (which stays in the session) stops showing too.

`endSession` is the teardown: it `Restore`s every item first -- returning
borrowed panes to their origin session and unlinking shares, so nothing owned
elsewhere dies -- and only then `kill-session`s the current one. Closing the
window with `q` is just `tea.Quit`; the session and its composition stay.

Testing: `dashboard_test.go` drives the whole discover -> restore -> teardown
path against scratch servers (no client needed -- only the interactive summon
menu and choose-tree do). The `endSession` test borrows a pane from a *second*
session to prove it is sent home rather than killed with the session.

Testing split: `display-popup` and `choose-tree` need an attached client, so the
summon/compose steps can't run on a plain headless scratch server.
`compose_test.go` covers the pure/headless part -- `classifySelection`,
`resolve`, and `composeInto` (move into a window with a placeholder left behind,
the self-move no-op, and share linking a window) -- against real scratch servers.
The interactive popup/choose-tree flow is covered by the live suite (see "Live
(interaction) tests" under Test).

## Build

```sh
CGO_ENABLED=0 go build -o tview ./cmd/tview
```

`CGO_ENABLED=0` gives a fully static binary with no libc dependency, so it runs on
any Linux regardless of glibc version. With cgo on (the default), `os/user` --
pulled in transitively by the terminal libs -- dynamically links glibc; nothing
here actually needs cgo (the tool only shells out to `tmux`).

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

### Live (interaction) tests

The interactive UI -- the dashboard popup, `choose-tree`, the reject-and-reopen
-- can't be asserted with plain `capture-pane`, because `display-popup` and
`choose-tree` are *client-side overlays*: server-side `capture-pane` never sees
them. `cmd/tview/live_test.go` gets around this with a **tmux-in-tmux harness**:
it runs an inner tmux client inside a pane of an *outer* tmux server, drives it
with the outer server's `send-keys`, and asserts on the outer server's
`capture-pane` -- which renders exactly what the inner client draws, overlays
included.

They are slow, timing-based (they poll captures rather than sleep), and gated
behind a build tag so the normal suite stays fast:

```sh
go test -tags livetest ./cmd/tview/
```

The harness builds the real `tview` binary once and starts both servers with
`-f /dev/null` for predictable, config-free behavior. These tests are the only
automated coverage of the popup/choose-tree flow, and have already caught two
real bugs (an empty-state render glitch and the choose-tree `%1`-substitution
collision) -- extend them when you touch that flow.

## Development preferences

- **Keep the library front-end-agnostic.** No import of, reference to, or
  comment about any specific consuming program in `core/`. Doc comments describe
  a function in terms of its own inputs and outputs.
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
