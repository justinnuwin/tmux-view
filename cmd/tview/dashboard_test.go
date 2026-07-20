package main

import (
	"strings"
	"testing"

	"github.com/justinnguyen/tmux-view/tmux"
	"github.com/justinnguyen/tmux-view/view"
)

// TestDashboardDiscoversAndRestoresMove verifies a moved pane is tagged so
// scanItems finds it, and that restoring it (as the dashboard's "send back"
// does) removes it from the scan.
func TestDashboardDiscoversAndRestoresMove(t *testing.T) {
	c := scratch(t)
	target := field(t, c, "a", "#{pane_id}")
	srcWin := mustRun(t, c, "new-window", "-t", "a:", "-P", "-F", "#{window_id}")
	src := field(t, c, srcWin, "#{pane_id}")

	if err := composeInto(c, "move", src, target); err != nil {
		t.Fatalf("composeInto move: %v", err)
	}

	m := &dashModel{comp: view.NewComposer(c), client: c, session: "a"}
	items := scanItems(c, "a")
	if len(items) != 1 || items[0].kind != kindPane {
		t.Fatalf("scanItems after move = %+v, want one pane item", items)
	}
	if items[0].item.PaneID != src {
		t.Errorf("discovered pane = %q, want %q", items[0].item.PaneID, src)
	}

	if err := m.restoreItem(items[0]); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if got := scanItems(c, "a"); len(got) != 0 {
		t.Errorf("scanItems after restore = %+v, want empty", got)
	}
}

// TestDashboardDiscoversAndRestoresShare verifies a shared window is tagged with
// its destination session, discovered, and unshared by Restore.
func TestDashboardDiscoversAndRestoresShare(t *testing.T) {
	c := scratch(t)
	target := field(t, c, "a", "#{pane_id}")
	if _, err := c.Run("new-session", "-d", "-s", "b"); err != nil {
		t.Fatalf("new-session b: %v", err)
	}
	srcPane := field(t, c, "b", "#{pane_id}")

	if err := composeInto(c, "share", srcPane, target); err != nil {
		t.Fatalf("composeInto share: %v", err)
	}

	m := &dashModel{comp: view.NewComposer(c), client: c, session: "a"}
	items := scanItems(c, "a")
	if len(items) != 1 || items[0].kind != kindShare {
		t.Fatalf("scanItems after share = %+v, want one share item", items)
	}

	if err := m.restoreItem(items[0]); err != nil {
		t.Fatalf("restore (unshare): %v", err)
	}
	if got := scanItems(c, "a"); len(got) != 0 {
		t.Errorf("scanItems after unshare = %+v, want empty", got)
	}
}

// TestEndSessionRestoresThenKills verifies the teardown returns a pane borrowed
// from another session home (not killing it) and then kills the current session.
func TestEndSessionRestoresThenKills(t *testing.T) {
	c := scratch(t)
	target := field(t, c, "a", "#{pane_id}")

	// The pane to borrow lives in a different session, b, so restoring it home
	// takes it out of session a before a is killed.
	if _, err := c.Run("new-session", "-d", "-s", "b"); err != nil {
		t.Fatalf("new-session b: %v", err)
	}
	src := field(t, c, "b", "#{pane_id}")
	if err := composeInto(c, "move", src, target); err != nil {
		t.Fatalf("composeInto move: %v", err)
	}
	if got := scanItems(c, "a"); len(got) != 1 {
		t.Fatalf("expected the borrowed pane in session a's scan, got %+v", got)
	}

	m := &dashModel{comp: view.NewComposer(c), client: c, session: "a"}
	m.reload()
	m.endSession()

	// The borrowed pane survived (sent home to b), and session a is gone.
	if !paneAlive(c, src) {
		t.Errorf("borrowed pane %s was destroyed instead of sent home", src)
	}
	if sessionExists(c, "a") {
		t.Errorf("session a still exists after endSession")
	}
}

// paneAlive reports whether pane still refers to a live pane; resolve returns a
// different id (tmux falls back to the current pane) when the target is gone.
func paneAlive(c *tmux.Client, pane string) bool {
	got, err := resolve(c, pane, "#{pane_id}")
	return err == nil && got == pane
}

func sessionExists(c *tmux.Client, name string) bool {
	out, err := c.Run("list-sessions", "-F", "#{session_name}")
	if err != nil {
		return false
	}
	for _, l := range nonEmptyLines(out) {
		if strings.TrimSpace(l) == name {
			return true
		}
	}
	return false
}
