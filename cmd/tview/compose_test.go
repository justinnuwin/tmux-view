package main

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/justinnuwin/tmux-view/core"
)

// scratch spins up an isolated tmux server so the test never touches real
// sessions. The socket name includes the pid and test name to avoid collisions.
func scratch(t *testing.T) *core.Client {
	t.Helper()
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	sock := fmt.Sprintf("tview-cmd-%d-%s", os.Getpid(),
		strings.NewReplacer("/", "_").Replace(t.Name()))
	c := core.OnSocket(sock)
	if _, err := c.Run("new-session", "-d", "-s", "a", "-x", "80", "-y", "24"); err != nil {
		t.Fatalf("new-session: %v", err)
	}
	t.Cleanup(func() { _, _ = c.Run("kill-server") })
	return c
}

func mustRun(t *testing.T, c *core.Client, args ...string) string {
	t.Helper()
	out, err := c.Run(args...)
	if err != nil {
		t.Fatalf("tmux %s: %v", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(out)
}

// field returns one -F field of a tmux target via display-message.
func field(t *testing.T, c *core.Client, target, format string) string {
	t.Helper()
	return mustRun(t, c, "display-message", "-p", "-t", target, "-F", format)
}

// TestClassifySelection pins the choose-tree target forms so a move accepts only
// panes and a share only windows (see the harness capture in cmd/tview docs).
func TestClassifySelection(t *testing.T) {
	cases := map[string]string{
		"=work:1.%0":     "pane",
		"=my-sess:3.%12": "pane",
		"=work:1.":       "window",
		"=work:":         "session",
	}
	for target, want := range cases {
		if got := classifySelection(target); got != want {
			t.Errorf("classifySelection(%q) = %q, want %q", target, got, want)
		}
	}
}

// TestResolveFields confirms a single target resolves to the pane, window, and
// session ids the compose steps need.
func TestResolveFields(t *testing.T) {
	c := scratch(t)
	target := field(t, c, "a", "#{pane_id}")
	if got, err := resolve(c, target, "#{pane_id}"); err != nil || got != target {
		t.Fatalf("resolve pane_id = %q, %v; want %q", got, err, target)
	}
	if got, _ := resolve(c, target, "#{window_id}"); !strings.HasPrefix(got, "@") {
		t.Errorf("resolve window_id = %q, want @<n>", got)
	}
	if got, _ := resolve(c, target, "#{session_name}"); got != "a" {
		t.Errorf("resolve session_name = %q, want a", got)
	}
}

// TestComposeMoveIntoTargetWindow verifies a move pulls the source pane into the
// target's window and leaves a placeholder behind in the source's window.
func TestComposeMoveIntoTargetWindow(t *testing.T) {
	c := scratch(t)
	target := field(t, c, "a", "#{pane_id}")
	targetWin := field(t, c, target, "#{window_id}")

	// A second window whose sole pane is the move source.
	srcWin := mustRun(t, c, "new-window", "-t", "a:", "-P", "-F", "#{window_id}")
	src := field(t, c, srcWin, "#{pane_id}")

	if err := composeInto(c, "move", src, target); err != nil {
		t.Fatalf("composeInto move: %v", err)
	}

	// The source pane now lives in the target window.
	if got := field(t, c, src, "#{window_id}"); got != targetWin {
		t.Errorf("moved pane window = %q, want target %q", got, targetWin)
	}
	// A placeholder remains in the origin window (it did not collapse).
	if got := field(t, c, srcWin, "#{window_panes}"); got != "1" {
		t.Errorf("origin window pane count = %q, want 1 (placeholder)", got)
	}
}

// TestComposeMoveSelfIsNoop guards that selecting the target pane itself does
// nothing rather than trying to move a pane onto itself.
func TestComposeMoveSelfIsNoop(t *testing.T) {
	c := scratch(t)
	target := field(t, c, "a", "#{pane_id}")
	before := field(t, c, "a", "#{window_panes}")

	if err := composeInto(c, "move", target, target); err != nil {
		t.Fatalf("composeInto self: %v", err)
	}
	if after := field(t, c, "a", "#{window_panes}"); after != before {
		t.Errorf("pane count changed on self-move: %q -> %q", before, after)
	}
}

// TestComposeShareLinksWindow verifies a share links the source window into the
// target's session.
func TestComposeShareLinksWindow(t *testing.T) {
	c := scratch(t)
	target := field(t, c, "a", "#{pane_id}")

	// A separate session provides the window to share in.
	if _, err := c.Run("new-session", "-d", "-s", "b"); err != nil {
		t.Fatalf("new-session b: %v", err)
	}
	srcWin := field(t, c, "b", "#{window_id}")
	srcPane := field(t, c, "b", "#{pane_id}")

	beforeWins := field(t, c, "a", "#{session_windows}")
	if err := composeInto(c, "share", srcPane, target); err != nil {
		t.Fatalf("composeInto share: %v", err)
	}
	afterWins := field(t, c, "a", "#{session_windows}")
	if afterWins == beforeWins {
		t.Errorf("session a window count unchanged after share (%s); want the linked window", afterWins)
	}
	// The shared window is the same window id, now linked into session a.
	if got := mustRun(t, c, "list-windows", "-t", "a", "-F", "#{window_id}"); !strings.Contains(got, srcWin) {
		t.Errorf("session a windows %q do not include shared %q", got, srcWin)
	}
}
