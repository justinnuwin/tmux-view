package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/justinnuwin/tmux-view/core"
)

// pickOption is a tmux global option the dashboard sets when the user chooses to
// compose ("move" or "share"). The summon process reads it back after the popup
// closes -- separate processes, so the choice is threaded through an option
// rather than shared memory.
const pickOption = "@tview_pick"

// targetOption holds the pane a composition targets (the pane tmux-view was
// summoned from). It is threaded through an option, not the choose-tree template,
// because choose-tree substitutes a literal "%1" as well as "%%" -- and a pane id
// like "%1" embedded in the template would be clobbered by that substitution.
const targetOption = "@tview_target"

// Composed items are tagged with tmux user options at compose time so the
// dashboard can rediscover them with no stored state: a moved pane records its
// placeholder id, a shared window records the session it was shared into.
const (
	tagPlaceholder = "@tview_placeholder"
	tagSharedDest  = "@tview_shared_dest"
)

// The two kinds of composed item, shared by tagging and the dashboard.
const (
	kindPane  = "pane"  // a pane moved into a window
	kindShare = "share" // a window shared into a session
)

// tagFor returns the set-option scope flag and option name that mark a composed
// item of the given kind, keeping the pane/window scope mapping in one place.
func tagFor(kind string) (scope, name string) {
	if kind == kindShare {
		return "-w", tagSharedDest
	}
	return "-p", tagPlaceholder
}

// setTag records the tag identifying a composed item so the dashboard finds it;
// clearTag removes it once the item is restored.
func setTag(c *core.Client, kind, id, val string) {
	scope, name := tagFor(kind)
	_, _ = c.Run("set-option", scope, "-t", id, name, val)
}

func clearTag(c *core.Client, kind, id string) {
	scope, name := tagFor(kind)
	_, _ = c.Run("set-option", scope, "-u", "-t", id, name)
}

func selfPath() string {
	if p, err := os.Executable(); err == nil {
		return p
	}
	return os.Args[0]
}

// runInstall binds a key (prefix table) so tmux-view can be summoned over any
// window. The key defaults to @tmux_view_key, then "V".
func runInstall(args []string) error {
	c := core.New()
	key := "V"
	if len(args) > 0 && args[0] != "" {
		key = args[0]
	} else if k, err := c.Run("show-option", "-gqv", "@tmux_view_key"); err == nil {
		if k = strings.TrimSpace(k); k != "" {
			key = k
		}
	}
	// The key runs __summon in the background with the pressed pane substituted;
	// __summon opens the popup over that pane's client.
	cmd := fmt.Sprintf("%s __summon #{pane_id}", selfPath())
	if _, err := c.Run("bind-key", key, "run-shell", "-b", cmd); err != nil {
		return err
	}
	fmt.Printf("bound prefix + %s to open tmux-view\n", key)
	return nil
}

// runSummon is the entry the key binding fires (backgrounded) with the pressed
// pane as the composition target.
func runSummon(args []string) error {
	if len(args) < 1 || args[0] == "" {
		return fmt.Errorf("__summon: pane required")
	}
	return summon(core.New(), args[0])
}

// summon opens the tmux-view dashboard in a floating popup over pane's client and,
// once it closes, runs choose-tree over pane if the user chose to compose. Compose
// happens after the popup closes because choose-tree is a client overlay and
// cannot render while the popup is up. pane is the target a move/share composes
// into -- the pane tmux-view was summoned from.
func summon(c *core.Client, pane string) error {
	client, err := resolve(c, pane, "#{client_name}")
	if err != nil || client == "" {
		return fmt.Errorf("no client attached to pane %s", pane)
	}
	sess, err := resolve(c, pane, "#{session_name}")
	if err != nil {
		return err
	}
	if _, err := c.Run("set-option", "-g", pickOption, ""); err != nil {
		return err
	}
	if _, err := c.Run("set-option", "-g", targetOption, pane); err != nil {
		return err
	}
	self := selfPath()
	// display-popup blocks until the dashboard closes.
	if _, err := c.Run("display-popup", "-c", client, "-E", "-w", "70%", "-h", "60%",
		self, "__dashboard", sess); err != nil {
		return err
	}
	switch pick, _ := c.Run("show-option", "-gqv", pickOption); strings.TrimSpace(pick) {
	case "move", "share":
		return openPicker(c, strings.TrimSpace(pick), pane)
	}
	return nil
}

// openPicker runs choose-tree over pane so the user picks a source for a
// move/share. The chosen source is substituted for "%%" and handed to __compose;
// the target pane rides in targetOption, not the template (see targetOption).
func openPicker(c *core.Client, kind, pane string) error {
	template := fmt.Sprintf("run-shell -b '%s __compose %s %%%%'", selfPath(), kind)
	_, err := c.Run("choose-tree", "-Z", "-t", pane, template)
	return err
}

// classifySelection reports what a choose-tree target refers to: choose-tree
// yields "=sess:win.pane" for a pane, "=sess:win." for a window (trailing dot,
// no pane), and "=sess:" for a session (trailing colon).
func classifySelection(target string) string {
	switch {
	case strings.HasSuffix(target, ":"):
		return "session"
	case strings.HasSuffix(target, "."):
		return "window"
	default:
		return "pane"
	}
}

// runCompose is invoked by choose-tree's template with the chosen target. It
// enforces that the selection matches the action -- a move needs a pane, a share
// needs a window -- and on a mismatch nudges the user and reopens the picker
// rather than silently composing the wrong thing.
func runCompose(args []string) error {
	if len(args) < 2 {
		return fmt.Errorf("__compose: kind and src required")
	}
	kind, src := args[0], args[1]
	c := core.New()
	target, err := c.Run("show-option", "-gv", targetOption)
	if err != nil {
		return err
	}
	if target = strings.TrimSpace(target); target == "" {
		return fmt.Errorf("__compose: no target pane captured")
	}

	want := "pane"
	if kind == "share" {
		want = "window"
	}
	if got := classifySelection(src); got != want {
		_, _ = c.Run("display-message", "-t", target,
			fmt.Sprintf("tmux-view: select a %s, not a %s", want, got))
		return openPicker(c, kind, target) // let the user try again
	}
	return composeInto(c, kind, src, target)
}

// composeInto is the testable core of runCompose.
func composeInto(c *core.Client, kind, src, target string) error {
	comp := core.NewComposer(c)
	switch kind {
	case "move":
		pane, err := resolve(c, src, "#{pane_id}")
		if err != nil {
			return err
		}
		if pane == target {
			return nil // selecting the target pane itself is a no-op, not an error
		}
		item, err := comp.MovePane(pane, core.Target{Pane: target}, core.Split{Dir: core.LeftRight}, false)
		if err != nil {
			return err
		}
		// Tag the moved pane with its placeholder so the dashboard can restore it.
		setTag(c, kindPane, item.PaneID, item.Placeholder)
		return nil
	case "share":
		win, err := resolve(c, src, "#{window_id}")
		if err != nil {
			return err
		}
		sess, err := resolve(c, target, "#{session_name}")
		if err != nil {
			return err
		}
		_ = comp.SetViewerIgnoreSize()
		item, err := comp.ShareWindow(win, sess)
		if err != nil {
			return err
		}
		// Tag the shared window with its destination session for the dashboard.
		setTag(c, kindShare, item.Window, item.DestSession)
		return nil
	}
	return fmt.Errorf("__compose: unknown kind %q", kind)
}

// resolve maps a tmux target to a single id/field via the given -F format.
func resolve(c *core.Client, target, format string) (string, error) {
	out, err := c.Run("display-message", "-p", "-t", target, "-F", format)
	if err != nil {
		return "", err
	}
	id := strings.TrimSpace(out)
	if id == "" {
		return "", fmt.Errorf("no value for %q of target %q", format, target)
	}
	return id, nil
}
