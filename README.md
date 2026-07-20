# tmux-view

Pull existing tmux panes and windows into whatever window you are on. Press a
key, pick a pane from tmux's own tree browser, and it joins your current window
beside your work -- leaving a placeholder at its origin so the move is reversible.

It is also a small Go library (`tmux`, `view`) for composing views of tmux
sessions from your own Go programs, and it has no external dependencies.

## How it works

A tmux pane lives in exactly one window, so tmux-view offers two ways to bring
one into your window:

- **move + placeholder (default)** - `join-pane` the pane into your current window
  and leave a placeholder pane in its origin so the source layout survives and
  the move is reversible. The placeholder shows a boxed status screen, and
  pressing `Enter` **in the placeholder** pulls the pane straight back home - so
  whoever is looking at the origin can reclaim it without touching your view.
- **share** - `link-window` a whole window into your session without moving
  anything. The viewing client is set to `-f ignore-size` so sharing never
  resizes the source.

## Build

```sh
go build -o tview ./cmd/tview
```

Requires Go >= 1.22 and tmux >= 3.2.

## Use

Bind the summon key once:

```sh
tview install        # binds prefix + V (override: tview install X)
```

Now, on **any** window, press `prefix` + `V`. A small menu pops up:

- **Move a pane here** - opens tmux's built-in `choose-tree` browser (with its
  live pane preview, search, and filtering). Pick a pane and it is joined into
  your current window, leaving a placeholder at its origin.
- **Share a window into this session** - pick a window and it is linked in.
- **Manage this view (dashboard)** - opens the dashboard listing everything
  composed into this session (see below). However tmux-view was summoned, the
  dashboard takes over the pane you launched it from and returns to your shell
  when closed.

There is no dedicated window and no background process: the menu, the tree
browser, and the compose step are driven by tmux itself, so tmux-view leaves
nothing running once a pane is placed.

Running `tview` with no arguments inside tmux summons the same menu once, without
binding a key.

Reclaiming a moved pane is self-service: go to its placeholder (in the origin
window) and press `Enter`, and the real pane returns home.

### The dashboard

The dashboard lists every pane moved into the current session and every window
shared into it (it rediscovers these from tmux each second, so it needs nothing
running in the background). Keys:

| key           | action                                                     |
|---------------|------------------------------------------------------------|
| `j`/`k`       | move the cursor                                            |
| `enter`/`x`   | send the selected item home (restore a pane / unshare)     |
| `r`           | refresh                                                    |
| `q`/`esc`     | close the dashboard (the session and its view stay)        |
| `X`           | end the whole session: return every borrowed pane home, unshare everything, then kill the session (confirm with `X`/`y`) |

Closing the dashboard (`q`) leaves everything composed as it was -- when it took
over the pane that ran `tview`, that pane returns to your shell. `X` is the
deliberate teardown: it never destroys panes owned by other sessions -- they are
returned home first -- and shared windows are unlinked, not killed.

Once a pane is in your window it is a real tmux pane: switch to it with the normal
tmux keys (`prefix` + arrows) to interact.

## tmux plugin

With [TPM](https://github.com/tmux/tpm), add to `~/.tmux.conf`:

```tmux
set -g @plugin 'justinnguyen/tmux-view'
```

Build the binary once (`go build -o tview ./cmd/tview`) so the plugin can find
it, then reload. The plugin binds `prefix` + `V` to open a view (override with
`set -g @tmux_view_key 'X'`).

## Library

```go
import (
    "github.com/justinnguyen/tmux-view/tmux"
    "github.com/justinnguyen/tmux-view/view"
)

c := tmux.New()
comp := view.NewComposer(c)

sessions, _ := comp.Scan()                    // full server tree
item, _ := comp.MovePane("%7", view.Target{Pane: "%1"}, view.Split{Dir: view.LeftRight}, false)
// ... later ...
comp.Restore(item)                            // send it home
```
