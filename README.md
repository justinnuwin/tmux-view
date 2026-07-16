# tmux-view

Compose views of existing tmux sessions. `tview` opens a TUI tree of every
session -> window -> pane and lets you pull selected panes/windows into the
current view.

It is also a small Go library (`tmux`, `view`) for composing views of tmux
sessions from your own Go programs.

## How it works

A tmux pane lives in exactly one window, so tmux-view offers two ways to bring
one into your view:

- **move + placeholder (default)** - `join-pane` the pane into your view window
  and leave a placeholder pane in its origin so the source layout survives and
  the move is reversible. The placeholder shows a boxed status screen, and
  pressing `Enter` **in the placeholder** pulls the pane straight back home - so
  whoever is looking at the origin can reclaim it without touching the view.
  Closing the view (or pressing `x`) returns it too; either path is safe.
- **share** - `link-window` a whole window into your session without moving
  anything. Attach the viewing client with `-f ignore-size` so sharing never
  resizes the source.

## Build

```sh
go build -o tview ./cmd/tview
```

Requires Go >= 1.22 and tmux >= 3.2.

## Use

Run `tview`:

- Outside tmux, it creates a new session and attaches.
- Inside tmux, it opens the view as a new window in the current session.

Keys:

| key           | action                                        |
|---------------|-----------------------------------------------|
| `j`/`k`       | move cursor                                   |
| `enter`/`space` | expand/collapse a session/window, or move a pane |
| `m`           | move the selected pane into the view          |
| `s`           | share the selected window (non-destructive)   |
| `x`           | restore the selected item to its origin       |
| `|` / `-`     | split left-right / top-bottom for the next add |
| `r`           | refresh                                        |
| `q`           | quit (restores everything moved)              |

Once a pane is in your view it is a real tmux pane: switch to it with the normal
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
