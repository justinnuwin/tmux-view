package core

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// scratch spins up an isolated tmux server on a per-process socket so tests
// never touch the user's real sessions. It returns a Client and a cleanup func.
func scratch(t *testing.T) *Client {
	t.Helper()
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	sock := fmt.Sprintf("tview-test-%d-%s", os.Getpid(),
		strings.NewReplacer("/", "_").Replace(t.Name()))
	c := OnSocket(sock)
	t.Cleanup(func() { _, _ = c.Run("kill-server") })
	return c
}

// newSession creates a detached, fixed-size session and returns its first pane id.
func newSession(t *testing.T, c *Client, name string) string {
	t.Helper()
	out, err := c.Run("new-session", "-d", "-s", name, "-x", "200", "-y", "50",
		"-P", "-F", "#{pane_id}")
	if err != nil {
		t.Fatalf("new-session %s: %v", name, err)
	}
	return strings.TrimSpace(out)
}

// panesIn returns the pane ids in the given "session:window" or window target.
func panesIn(t *testing.T, c *Client, target string) []string {
	t.Helper()
	out, err := c.Run("list-panes", "-t", target, "-F", "#{pane_id}")
	if err != nil {
		t.Fatalf("list-panes %s: %v", target, err)
	}
	if strings.TrimSpace(out) == "" {
		return nil
	}
	return strings.Split(strings.TrimSpace(out), "\n")
}

func contains(ss []string, want string) bool {
	for _, s := range ss {
		if s == want {
			return true
		}
	}
	return false
}

func TestScan(t *testing.T) {
	c := scratch(t)
	newSession(t, c, "alpha")
	newSession(t, c, "beta")

	sessions, err := NewComposer(c).Scan()
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	got := map[string]int{} // session name -> pane count
	for _, s := range sessions {
		for _, w := range s.Windows {
			got[s.Name] += len(w.Panes)
		}
	}
	if got["alpha"] != 1 || got["beta"] != 1 {
		t.Fatalf("Scan pane counts = %v, want alpha:1 beta:1", got)
	}
	// Every pane should carry a non-empty id and a running command.
	for _, s := range sessions {
		for _, w := range s.Windows {
			for _, p := range w.Panes {
				if p.ID == "" || !strings.HasPrefix(p.ID, "%") {
					t.Fatalf("bad pane id %q in %s", p.ID, s.Name)
				}
			}
		}
	}
}

func TestMoveAndRestore(t *testing.T) {
	c := scratch(t)
	comp := NewComposer(c)

	srcPane := newSession(t, c, "src")
	viewPane := newSession(t, c, "view")

	// Record the origin window so we can check the placeholder lands there.
	originWin, err := c.Run("display-message", "-p", "-t", srcPane, "-F", "#{window_id}")
	if err != nil {
		t.Fatalf("origin window: %v", err)
	}
	originWin = strings.TrimSpace(originWin)

	item, err := comp.MovePane(srcPane, Target{Pane: viewPane}, Split{Dir: LeftRight}, false)
	if err != nil {
		t.Fatalf("MovePane: %v", err)
	}

	// The moved pane now lives in the view window beside viewPane.
	viewPanes := panesIn(t, c, "view")
	if !contains(viewPanes, srcPane) || !contains(viewPanes, viewPane) {
		t.Fatalf("view window panes = %v, want to contain %s and %s", viewPanes, srcPane, viewPane)
	}

	// The origin window survives and holds only the placeholder now.
	origPanes := panesIn(t, c, originWin)
	if contains(origPanes, srcPane) {
		t.Fatalf("origin still has moved pane %s: %v", srcPane, origPanes)
	}
	if item.Placeholder == "" || !contains(origPanes, item.Placeholder) {
		t.Fatalf("placeholder %q not in origin window panes %v", item.Placeholder, origPanes)
	}

	// Restore: pane returns to origin, placeholder is gone.
	if err := comp.Restore(item); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	origAfter := panesIn(t, c, originWin)
	if !contains(origAfter, srcPane) {
		t.Fatalf("after restore origin lacks pane %s: %v", srcPane, origAfter)
	}
	if contains(origAfter, item.Placeholder) {
		t.Fatalf("placeholder %s still present after restore: %v", item.Placeholder, origAfter)
	}
}

// field returns one -F field of a target via display-message.
func field(t *testing.T, c *Client, target, format string) string {
	t.Helper()
	out, err := c.Run("display-message", "-p", "-t", target, "-F", format)
	if err != nil {
		t.Fatalf("display-message %s %s: %v", target, format, err)
	}
	return strings.TrimSpace(out)
}

// TestRestoreDoesNotStealFocus checks that returning a moved pane does not yank
// the origin session's client to the pane's window.
func TestRestoreDoesNotStealFocus(t *testing.T) {
	c := scratch(t)
	comp := NewComposer(c)

	srcPane := newSession(t, c, "src")
	viewPane := newSession(t, c, "view")
	originWin := field(t, c, srcPane, "#{window_id}")

	// Give "src" a second window and leave it focused there, so restoring the pane
	// into originWin is a visible jump if it steals focus.
	other := strings.TrimSpace(mustRun(t, c, "new-window", "-t", "src:", "-P", "-F", "#{window_id}"))
	if field(t, c, "src", "#{window_id}") != other {
		t.Fatalf("precondition: src current window != new window")
	}

	item, err := comp.MovePane(srcPane, Target{Pane: viewPane}, Split{Dir: LeftRight}, false)
	if err != nil {
		t.Fatalf("MovePane: %v", err)
	}
	if err := comp.Restore(item); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	if cur := field(t, c, "src", "#{window_id}"); cur != other {
		t.Errorf("Restore stole focus: src current window = %s, want %s (pane returned to %s)",
			cur, other, originWin)
	}
	if !contains(panesIn(t, c, originWin), srcPane) {
		t.Errorf("pane %s not restored to origin window %s", srcPane, originWin)
	}
}

// mustRun runs a tmux command and returns its trimmed output, failing on error.
func mustRun(t *testing.T, c *Client, args ...string) string {
	t.Helper()
	out, err := c.Run(args...)
	if err != nil {
		t.Fatalf("tmux %v: %v: %s", args, err, out)
	}
	return out
}

// waitUntil polls cond up to ~3s, returning false on timeout.
func waitUntil(cond func() bool) bool {
	for i := 0; i < 150; i++ {
		if cond() {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

func TestPlaceholderReturnsPaneOnEnter(t *testing.T) {
	c := scratch(t)
	comp := NewComposer(c)

	srcPane := newSession(t, c, "src")
	viewPane := newSession(t, c, "view")
	originWin, _ := c.Run("display-message", "-p", "-t", srcPane, "-F", "#{window_id}")
	originWin = strings.TrimSpace(originWin)

	item, err := comp.MovePane(srcPane, Target{Pane: viewPane}, Split{Dir: LeftRight}, false)
	if err != nil {
		t.Fatalf("MovePane: %v", err)
	}

	// Wait for the placeholder script to render before sending input.
	if !waitUntil(func() bool {
		out, _ := c.Run("capture-pane", "-p", "-t", item.Placeholder)
		return strings.Contains(out, "pane parked")
	}) {
		t.Fatal("placeholder never rendered")
	}

	// Press Enter in the placeholder; the pane should come home on its own.
	if _, err := c.Run("send-keys", "-t", item.Placeholder, "Enter"); err != nil {
		t.Fatalf("send-keys: %v", err)
	}
	ok := waitUntil(func() bool {
		return contains(panesIn(t, c, originWin), srcPane) && !comp.paneExists(item.Placeholder)
	})
	if !ok {
		t.Fatalf("pane %s did not return to origin %s after Enter; panes=%v",
			srcPane, originWin, panesIn(t, c, originWin))
	}

	// Restore must be a safe no-op now that the placeholder is gone.
	if err := comp.Restore(item); err != nil {
		t.Fatalf("Restore after placeholder return should be nil, got %v", err)
	}
}

func TestRestoreKillsPlaceholderWhenMovedPaneDied(t *testing.T) {
	c := scratch(t)
	comp := NewComposer(c)

	srcPane := newSession(t, c, "src")
	viewPane := newSession(t, c, "view")

	item, err := comp.MovePane(srcPane, Target{Pane: viewPane}, Split{Dir: LeftRight}, false)
	if err != nil {
		t.Fatalf("MovePane: %v", err)
	}
	// The moved pane's process exits while parked in the view.
	if _, err := c.Run("kill-pane", "-t", srcPane); err != nil {
		t.Fatalf("kill moved pane: %v", err)
	}
	// Restore must not leak the placeholder: it should be gone afterward.
	if err := comp.Restore(item); err != nil {
		t.Fatalf("Restore after moved pane died: %v", err)
	}
	if comp.paneExists(item.Placeholder) {
		t.Fatalf("placeholder %s orphaned after Restore of a dead pane", item.Placeholder)
	}
}

func TestShareRestoreDoesNotDestroyWhenOriginClosed(t *testing.T) {
	c := scratch(t)
	comp := NewComposer(c)

	newSession(t, c, "worker")
	newSession(t, c, "dash")
	srcWin, err := c.Run("display-message", "-p", "-t", "worker", "-F", "#{window_id}")
	if err != nil {
		t.Fatalf("src window: %v", err)
	}
	srcWin = strings.TrimSpace(srcWin)

	item, err := comp.ShareWindow(srcWin, "dash")
	if err != nil {
		t.Fatalf("ShareWindow: %v", err)
	}
	// Close the origin while the window is shared: dash becomes the sole link.
	if _, err := c.Run("kill-session", "-t", "worker"); err != nil {
		t.Fatalf("kill worker: %v", err)
	}
	// Restore must not destroy the sole-linked window or kill its processes.
	_ = comp.Restore(item) // plain unlink refuses the last link; that is the safe path
	out, err := c.Run("list-windows", "-t", "dash", "-F", "#{window_id}")
	if err != nil {
		t.Fatalf("list-windows dash: %v", err)
	}
	if !strings.Contains(out, srcWin) {
		t.Fatalf("shared window %s destroyed on restore after origin closed: %q", srcWin, out)
	}
}

func TestMovePaneRejectsBadPaneID(t *testing.T) {
	c := scratch(t)
	comp := NewComposer(c)
	good := newSession(t, c, "v")
	if _, err := comp.MovePane("not-a-pane", Target{Pane: good}, Split{}, false); err == nil {
		t.Fatal("expected error for malformed srcPane")
	}
	if _, err := comp.MovePane(good, Target{Pane: "@0"}, Split{}, false); err == nil {
		t.Fatal("expected error for malformed dst pane")
	}
}

func TestShareWindow(t *testing.T) {
	c := scratch(t)
	comp := NewComposer(c)

	newSession(t, c, "worker")
	newSession(t, c, "dash")

	srcWin, err := c.Run("display-message", "-p", "-t", "worker", "-F", "#{window_id}")
	if err != nil {
		t.Fatalf("src window: %v", err)
	}
	srcWin = strings.TrimSpace(srcWin)

	item, err := comp.ShareWindow(srcWin, "dash")
	if err != nil {
		t.Fatalf("ShareWindow: %v", err)
	}
	// dash now sees the linked window (same window id present in dash).
	out, err := c.Run("list-windows", "-t", "dash", "-F", "#{window_id}")
	if err != nil {
		t.Fatalf("list-windows dash: %v", err)
	}
	if !strings.Contains(out, srcWin) {
		t.Fatalf("dash windows %q do not include shared window %s", out, srcWin)
	}
	// Unlink via Restore; dash no longer sees it, worker still does.
	if err := comp.Restore(item); err != nil {
		t.Fatalf("Restore(share): %v", err)
	}
	out, _ = c.Run("list-windows", "-t", "dash", "-F", "#{window_id}")
	if strings.Contains(out, srcWin) {
		t.Fatalf("dash still linked to %s after unlink: %q", srcWin, out)
	}
}
