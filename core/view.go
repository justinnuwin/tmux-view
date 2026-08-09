// Package core composes tmux "views" -- pulling panes and windows from existing
// sessions into a destination window, non-destructively where possible and
// reversibly otherwise -- on top of a thin wrapper over the tmux command-line
// binary (Client). It has no dependencies beyond the tmux CLI.
//
// The default primitive is move+placeholder: a pane is joined into the
// destination window (join-pane) while a labeled placeholder pane is left in the
// source window so the source layout survives and the move can be reversed. The
// alternate is share (link-window), which shares a whole window into another
// session without moving anything.
//
// A Client targets one tmux server; OnSocket points it at a scratch server
// (`tmux -L <name>`) so tests never touch real sessions.
package core

import (
	"fmt"
	"strings"
)

// SplitDir is the orientation of a split from the viewer's perspective. Its value
// is the tmux split flag it maps to; the zero value means LeftRight.
type SplitDir string

const (
	LeftRight SplitDir = "-h" // incoming pane beside the target
	TopBottom SplitDir = "-v" // incoming pane above / below the target
)

// Split describes how an incoming pane divides the target pane.
type Split struct {
	Dir         SplitDir
	Before      bool // -b: place incoming pane to the left of / above the target
	SizePercent int  // -l N%: size of the incoming pane; 0 uses tmux default (50%)
}

// Target is the destination pane that an incoming pane splits.
type Target struct {
	Pane string // pane id, e.g. "%1"; the pane running the viewer/list
}

// MovedItem is one thing composed into a view that Composer.Restore can send back
// to its origin. It is a sealed variant type: the only cases are the concrete
// structs below. External code can build those and pass them back, but cannot add
// new variants (the methods are unexported), so Restore can rely on the set being
// closed. MovePane and ShareWindow return the concrete variant they produce.
type MovedItem interface {
	restore(c *Composer) error
	returned(c *Composer) bool
}

// MovedPane is a pane joined into another window with a placeholder left in its
// origin; restoring it joins the pane back beside the placeholder.
type MovedPane struct {
	PaneID       string // the pane that was moved
	OriginSess   string
	OriginWindow string
	Placeholder  string // placeholder left in the origin window
}

// SharedWindow is a window linked into another session; restoring it unlinks it.
type SharedWindow struct {
	Window      string // the linked window
	DestSession string // session it was linked into
}

// Composer runs view operations against one tmux server.
type Composer struct {
	tm *Client
	// PlaceholderCmd builds the shell command a placeholder pane runs, given the
	// id of the pane that was moved out. If nil, defaultPlaceholderCmd is used.
	PlaceholderCmd func(movedPaneID string) string
}

// NewComposer returns a Composer using the given tmux client.
func NewComposer(tm *Client) *Composer { return &Composer{tm: tm} }

// Scan returns the current server tree.
func (c *Composer) Scan() ([]Session, error) { return c.tm.Scan() }

func (c *Composer) placeholderCmd(movedPaneID string) string {
	if c.PlaceholderCmd != nil {
		return c.PlaceholderCmd(movedPaneID)
	}
	return defaultPlaceholderCmd(movedPaneID)
}

// defaultPlaceholderCmd renders a boxed status screen in the origin slot and,
// crucially, lets whoever is looking at the origin press Enter to pull the
// moved pane back home. It blocks otherwise so the placeholder pane persists
// until either this key press or an external Restore reclaims it.
//
// The script is POSIX-sh portable and is run by tmux via the default shell, so
// no shell-escaping is needed on our side; the moved pane id is substituted for
// the __MOVED__ marker. $TMUX_PANE is the placeholder's own id at runtime.
func defaultPlaceholderCmd(movedPaneID string) string {
	return strings.ReplaceAll(placeholderScript, "__MOVED__", movedPaneID)
}

// The box is drawn with rounded borders and a drop shadow. The glyphs are
// emitted as octal UTF-8 via printf (rounded corners U+256D..U+2570, light lines
// U+2500/U+2502, medium shade U+2592) so this source file stays pure ASCII while
// the placeholder still renders unicode. Colors are likewise built with printf,
// and referenced as "${ESC}[..." rather than "$ESC[...", because zsh (a common
// default-shell) parses $VAR[ as an array subscript. read uses REPLY, not _, for
// the same zsh-compatibility reason.
const placeholderScript = `
MOVED='__MOVED__'
ESC=$(printf '\033')
C="${ESC}[1;36m"
S="${ESC}[38;5;238m"
R="${ESC}[0m"
TL=$(printf '\342\225\255'); TR=$(printf '\342\225\256')
BL=$(printf '\342\225\260'); BR=$(printf '\342\225\257')
HZ=$(printf '\342\224\200'); VT=$(printf '\342\224\202')
SH=$(printf '\342\226\222')
rep() { _n=$1; _c=$2; _i=0; while [ "$_i" -lt "$_n" ]; do printf '%s' "$_c"; _i=$((_i+1)); done; }
H=$(rep 54 "$HZ")
BAR=$(rep 56 "$SH")
top() { printf '   %s%s%s%s%s\n' "$C" "$TL" "$H" "$TR" "$R"; }
row() { printf '   %s%s%s %-52s %s%s%s%s%s%s\n' "$C" "$VT" "$R" "$1" "$C" "$VT" "$R" "$S" "$SH" "$R"; }
bot() { printf '   %s%s%s%s%s%s%s%s\n' "$C" "$BL" "$H" "$BR" "$R" "$S" "$SH" "$R"; }
shadow() { printf '    %s%s%s\n' "$S" "$BAR" "$R"; }
draw() {
  printf '\033[2J\033[H\n\n'
  top
  row ""
  row "  tmux-view -- pane parked"
  row ""
  row "  The real pane $MOVED is open in a view."
  row "  This placeholder is holding its spot."
  row ""
  row "  Press [Enter] to bring it back here."
  row ""
  bot
  shadow
  printf '\n'
}
draw
while IFS= read -r REPLY; do
  if tmux join-pane -s "$MOVED" -t "$TMUX_PANE" 2>/dev/null; then
    tmux kill-pane -t "$TMUX_PANE"
    exit 0
  fi
  draw
done
while :; do sleep 86400; done
`

// MovePane moves srcPane into the target window (splitting dst.Pane) and leaves a
// placeholder in srcPane's origin window. If focus is false the destination's
// active pane is left unchanged (join-pane -d).
func (c *Composer) MovePane(srcPane string, dst Target, split Split, focus bool) (*MovedPane, error) {
	if err := validPaneID(srcPane); err != nil {
		return nil, fmt.Errorf("MovePane srcPane: %w", err)
	}
	if err := validPaneID(dst.Pane); err != nil {
		return nil, fmt.Errorf("MovePane dst.Pane: %w", err)
	}
	originSess, originWin, err := c.paneOrigin(srcPane)
	if err != nil {
		return nil, err
	}

	// 1. Create the placeholder in the origin window so the window survives the
	//    move and the slot is visibly held. Split the source pane itself so the
	//    placeholder lands next to where the pane was.
	ph, err := c.tm.Run("split-window", "-d", "-t", srcPane, "-P", "-F", "#{pane_id}",
		c.placeholderCmd(srcPane))
	if err != nil {
		return nil, fmt.Errorf("MovePane: create placeholder: %w", err)
	}
	ph = strings.TrimSpace(ph)

	// 2. Join the source pane into the destination window.
	dir := split.Dir
	if dir == "" {
		dir = LeftRight
	}
	args := []string{"join-pane", "-s", srcPane, "-t", dst.Pane, string(dir)}
	if split.Before {
		args = append(args, "-b")
	}
	if split.SizePercent > 0 {
		args = append(args, "-l", fmt.Sprintf("%d%%", split.SizePercent))
	}
	if !focus {
		args = append(args, "-d")
	}
	if _, err := c.tm.Run(args...); err != nil {
		// Roll back the placeholder so we don't leak a pane.
		_, _ = c.tm.Run("kill-pane", "-t", ph)
		return nil, fmt.Errorf("MovePane: join-pane: %w", err)
	}

	return &MovedPane{
		PaneID:       srcPane,
		OriginSess:   originSess,
		OriginWindow: originWin,
		Placeholder:  ph,
	}, nil
}

// Restore sends a composed item back to its origin. It is safe to call more than
// once and safe when a moved pane's process has since exited.
func (c *Composer) Restore(item MovedItem) error {
	if item == nil {
		return fmt.Errorf("Restore: nil item")
	}
	return item.restore(c)
}

// Returned reports whether an item has already gone back to its origin on its own
// - e.g. someone pressed Enter in a moved pane's placeholder. Callers that track
// an active item can poll this to clear their state.
func (c *Composer) Returned(item MovedItem) bool {
	return item != nil && item.returned(c)
}

// restore joins the pane back next to its placeholder, then kills the placeholder.
func (p *MovedPane) restore(c *Composer) error {
	if p.Placeholder == "" {
		return fmt.Errorf("Restore: no placeholder recorded for pane %s", p.PaneID)
	}
	if !c.paneExists(p.Placeholder) {
		// The placeholder is gone: the pane already returned home, e.g. via the
		// Enter key in the placeholder itself. Nothing left to do.
		return nil
	}
	if !c.paneExists(p.PaneID) {
		// The moved pane's process exited while parked, so there is nothing to
		// join back. Kill the now-purposeless placeholder to reclaim the slot
		// instead of leaking it.
		_, err := c.tm.Run("kill-pane", "-t", p.Placeholder)
		return err
	}
	// Join the pane back adjacent to the placeholder, then remove the placeholder
	// so the pane expands to reclaim the slot. -d so the origin session's client
	// is not yanked to this window -- restoring is a background operation and must
	// not steal focus from whoever is looking at the origin.
	if _, err := c.tm.Run("join-pane", "-d", "-s", p.PaneID, "-t", p.Placeholder, "-h", "-b"); err != nil {
		// The placeholder's own Enter path may have raced us and already brought
		// the pane home; a vanished placeholder means the pane is where we want.
		if !c.paneExists(p.Placeholder) {
			return nil
		}
		return fmt.Errorf("Restore: join back: %w", err)
	}
	if _, err := c.tm.Run("kill-pane", "-t", p.Placeholder); err != nil {
		return fmt.Errorf("Restore: kill placeholder: %w", err)
	}
	return nil
}

func (p *MovedPane) returned(c *Composer) bool {
	return p.Placeholder != "" && !c.paneExists(p.Placeholder)
}

// restore unlinks the shared window from its destination session. Plain
// unlink-window (no -k) refuses to remove a window's last link, so a window whose
// origin was closed while shared is never destroyed and its processes never
// killed.
func (w *SharedWindow) restore(c *Composer) error {
	_, err := c.tm.Run("unlink-window", "-t", w.DestSession+":"+w.Window)
	return err
}

// returned is always false: a shared window has no placeholder to reclaim.
func (w *SharedWindow) returned(c *Composer) bool { return false }

// SetViewerIgnoreSize marks the client attached to the current session so it no
// longer participates in tmux's window-size negotiation. Call it before sharing
// a window into the viewer so switching to the shared window never resizes the
// source. It is best-effort: a no-op error when no client is attached.
func (c *Composer) SetViewerIgnoreSize() error {
	_, err := c.tm.Run("refresh-client", "-f", "ignore-size")
	return err
}

// ShareWindow links a whole window into dstSession without moving it. Pair it
// with SetViewerIgnoreSize on the viewer so the share does not resize the
// source.
func (c *Composer) ShareWindow(srcWindow, dstSession string) (*SharedWindow, error) {
	if srcWindow == "" || dstSession == "" {
		return nil, fmt.Errorf("ShareWindow: srcWindow and dstSession are required")
	}
	if _, err := c.tm.Run("link-window", "-s", srcWindow, "-t", dstSession+":"); err != nil {
		return nil, fmt.Errorf("ShareWindow: link-window: %w", err)
	}
	return &SharedWindow{
		Window:      srcWindow,
		DestSession: dstSession,
	}, nil
}

// validPaneID rejects empty or malformed pane ids before they are embedded in a
// command or the placeholder script. tmux pane ids are always "%<digits>".
func validPaneID(id string) error {
	if len(id) < 2 || id[0] != '%' {
		return fmt.Errorf("invalid pane id %q (want \"%%<n>\")", id)
	}
	for _, r := range id[1:] {
		if r < '0' || r > '9' {
			return fmt.Errorf("invalid pane id %q (want \"%%<n>\")", id)
		}
	}
	return nil
}

// paneExists reports whether a pane id still refers to a live pane. It compares
// the echoed pane id because display-message silently falls back to the current
// pane (rather than erroring) when the target is gone.
func (c *Composer) paneExists(paneID string) bool {
	out, err := c.tm.Run("display-message", "-p", "-t", paneID, "-F", "#{pane_id}")
	return err == nil && strings.TrimSpace(out) == paneID
}

// paneOrigin returns the session name and window id containing paneID.
func (c *Composer) paneOrigin(paneID string) (session, window string, err error) {
	out, err := c.tm.Run("display-message", "-p", "-t", paneID,
		"-F", "#{session_name}\x1f#{window_id}")
	if err != nil {
		return "", "", fmt.Errorf("paneOrigin %s: %w", paneID, err)
	}
	parts := strings.SplitN(strings.TrimSpace(out), "\x1f", 2)
	if len(parts) != 2 {
		return "", "", fmt.Errorf("paneOrigin %s: unexpected output %q", paneID, out)
	}
	return parts[0], parts[1], nil
}
