# tmux-view

Pull existing tmux panes and windows into whatever window you are on. Press a
key, pick a pane from tmux's own tree browser, and it joins your current window
beside your work -- leaving a placeholder at its origin so the move is reversible.

It is also a small Go library (the `core` package) for composing views of tmux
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
CGO_ENABLED=0 go build -o tview ./cmd/tview
```

Requires Go >= 1.22 and tmux >= 3.2. `CGO_ENABLED=0` produces a fully static
binary (no libc dependency), so it runs on any Linux regardless of glibc version;
nothing here needs cgo (it only shells out to `tmux`).

## Use

Bind the summon key once:

```sh
tview install        # binds prefix + V (override: tview install X)
```

Now, on **any** window, press `prefix` + `V` (or run `tview` inside tmux). A
single floating **dashboard** pops up over your current window: it lists
everything composed into the session and offers the compose actions. Keys:

| key           | action                                                     |
|---------------|------------------------------------------------------------|
| `m`           | move a pane in -- opens tmux's `choose-tree` browser; the pane you pick is joined into your window, leaving a placeholder at its origin |
| `s`           | share a window into this session (pick a window, it is linked in) |
| `j`/`k`       | move the cursor over the composed items                    |
| `enter`       | go to the selected item's live view (its window, and the pane for a moved pane) |
| `x`           | send the selected item home (restore a pane / unshare)     |
| `r`           | refresh                                                    |
| `q`/`esc`     | close the popup (the session and its view stay)            |
| `X`           | end the whole session: return every borrowed pane home, unshare everything, then kill the session (confirm with `X`/`y`) |

`m`/`s` close the popup and open `choose-tree` over your window (it can't render
underneath the popup); pick a source and it is composed in. Pick the wrong kind
-- a window or session while moving a pane, or a pane while sharing -- and
tmux-view refuses it and reopens the picker so you can choose again. The dashboard
itself needs nothing running in the background -- it rediscovers what's composed
from tmux each time it opens.

Reclaiming a moved pane is also self-service: go to its placeholder (in the
origin window) and press `Enter`, and the real pane returns home.

Closing the dashboard (`q`) just dismisses the popup and leaves everything
composed as it was. `X` is the deliberate teardown: it never destroys panes owned
by other sessions -- they are returned home first -- and shared windows are
unlinked, not killed.

Once a pane is in your window it is a real tmux pane: switch to it with the normal
tmux keys (`prefix` + arrows) to interact.

## tmux plugin

With [TPM](https://github.com/tmux/tpm), add to `~/.tmux.conf`:

```tmux
set -g @plugin 'justinnuwin/tmux-view'
```

Build the binary once (`CGO_ENABLED=0 go build -o tview ./cmd/tview`) so the
plugin can find it, then reload. The plugin binds `prefix` + `V` to open a view
(override with `set -g @tmux_view_key 'X'`).

## Library

```go
import "github.com/justinnuwin/tmux-view/core"

c := core.New()
comp := core.NewComposer(c)

sessions, _ := comp.Scan()                    // full server tree
item, _ := comp.MovePane("%7", "%1", core.Split{Dir: core.LeftRight}, false)
// ... later ...
comp.Restore(item)                            // send it home
```
