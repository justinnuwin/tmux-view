package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/justinnguyen/tmux-view/tmux"
	"github.com/justinnguyen/tmux-view/view"
)

// targetOption is a tmux global option holding the pane a composition targets --
// the pane that was active when tmux-view was summoned. The menu, choose-tree,
// and compose steps run as separate short-lived tmux commands, so the target is
// threaded through this option rather than through process state.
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
func setTag(c *tmux.Client, kind, id, val string) {
	scope, name := tagFor(kind)
	_, _ = c.Run("set-option", scope, "-t", id, name, val)
}

func clearTag(c *tmux.Client, kind, id string) {
	scope, name := tagFor(kind)
	_, _ = c.Run("set-option", scope, "-u", "-t", id, name)
}

// tviewAction is a global option the menu sets to the chosen action, read back by
// the summoning process so it can open the dashboard in the right place.
const tviewAction = "@tview_action"

func selfPath() string {
	if p, err := os.Executable(); err == nil {
		return p
	}
	return os.Args[0]
}

// runInstall binds a key (prefix table) so tmux-view can be summoned over any
// window. The key defaults to @tmux_view_key, then "V".
func runInstall(args []string) error {
	c := tmux.New()
	key := "V"
	if len(args) > 0 && args[0] != "" {
		key = args[0]
	} else if k, err := c.Run("show-option", "-gqv", "@tmux_view_key"); err == nil {
		if k = strings.TrimSpace(k); k != "" {
			key = k
		}
	}
	// The key runs __summon in the background with the pressed pane substituted;
	// __summon captures the target and shows the menu.
	cmd := fmt.Sprintf("%s __summon #{pane_id}", selfPath())
	if _, err := c.Run("bind-key", key, "run-shell", "-b", cmd); err != nil {
		return err
	}
	fmt.Printf("bound prefix + %s to open tmux-view\n", key)
	return nil
}

// runSummon captures the given pane as the composition target and opens the menu.
// It is the key-binding path: __summon runs backgrounded with no pane of its own,
// so a chosen dashboard is launched into the pane the key was pressed on -- as if
// typed there -- to match bare `tview` (takes over the pane, returns to the shell
// when closed) instead of opening a new window.
func runSummon(args []string) error {
	if len(args) < 1 || args[0] == "" {
		return fmt.Errorf("__summon: pane required")
	}
	c := tmux.New()
	pane := args[0]
	action, err := summonMenu(c, pane)
	if err != nil {
		return err
	}
	if action == "dashboard" {
		_, err = c.Run("send-keys", "-t", pane, selfPath()+" __dashboard", "Enter")
	}
	return err
}

// summonMenu records pane as the target and shows the tmux-view menu on the
// client viewing it, returning the action the user chose ("dashboard" or ""). The
// move/share items launch choose-tree via __pick themselves; the dashboard item
// only records the choice so the caller opens it in the right place. display-menu
// blocks until the menu closes, and the item command runs before it returns, so
// the option read afterwards reflects the selection.
func summonMenu(c *tmux.Client, pane string) (string, error) {
	if _, err := c.Run("set-option", "-g", tviewAction, ""); err != nil {
		return "", err
	}
	if _, err := c.Run("set-option", "-g", targetOption, pane); err != nil {
		return "", err
	}
	client, err := resolve(c, pane, "#{client_name}")
	if err != nil || client == "" {
		return "", fmt.Errorf("no client attached to pane %s", pane)
	}
	self := selfPath()
	if _, err := c.Run("display-menu", "-c", client, "-T", "#[align=centre] tmux-view ",
		"-x", "C", "-y", "C",
		"Move a pane here", "m", fmt.Sprintf("run-shell -b '%s __pick move'", self),
		"Share a window into this session", "s", fmt.Sprintf("run-shell -b '%s __pick share'", self),
		"Manage this view (dashboard)", "d", fmt.Sprintf("set-option -g %s dashboard", tviewAction),
		"Cancel", "q", "",
	); err != nil {
		return "", err
	}
	action, _ := c.Run("show-option", "-gqv", tviewAction)
	return strings.TrimSpace(action), nil
}

// runPick opens choose-tree over the target pane so the user can select a source;
// on selection, choose-tree runs __compose with the chosen target substituted for
// "%%". kind is "move" or "share".
func runPick(args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("__pick: kind required")
	}
	kind := args[0]
	c := tmux.New()
	target, err := c.Run("show-option", "-gv", targetOption)
	if err != nil {
		return err
	}
	target = strings.TrimSpace(target)
	if target == "" {
		return fmt.Errorf("__pick: no target pane captured")
	}
	template := fmt.Sprintf("run-shell -b '%s __compose %s %%%% %s'", selfPath(), kind, target)
	_, err = c.Run("choose-tree", "-Z", "-t", target, template)
	return err
}

// runCompose performs the actual composition. args are: kind, srcTarget,
// targetPane. srcTarget is whatever choose-tree yielded; the kind decides whether
// it is resolved to a pane (move) or a window (share).
func runCompose(args []string) error {
	if len(args) < 3 {
		return fmt.Errorf("__compose: kind src target required")
	}
	return composeInto(tmux.New(), args[0], args[1], args[2])
}

// composeInto is the testable core of runCompose.
func composeInto(c *tmux.Client, kind, src, target string) error {
	comp := view.NewComposer(c)
	switch kind {
	case "move":
		pane, err := resolve(c, src, "#{pane_id}")
		if err != nil {
			return err
		}
		if pane == target {
			return nil // selecting the target pane itself is a no-op, not an error
		}
		item, err := comp.MovePane(pane, view.Target{Pane: target}, view.Split{Dir: view.LeftRight}, false)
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
		setTag(c, kindShare, item.SharedWindow, item.DestSession)
		return nil
	}
	return fmt.Errorf("__compose: unknown kind %q", kind)
}

// resolve maps a tmux target to a single id/field via the given -F format.
func resolve(c *tmux.Client, target, format string) (string, error) {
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
