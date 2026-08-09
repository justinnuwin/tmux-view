//go:build livetest

// End-to-end interaction tests for the popup dashboard, the choose-tree picker,
// and the compose flow. These are the parts that need an *attached client* --
// display-popup and choose-tree are client-side overlays that server-side
// capture-pane cannot see. The trick: run an inner tmux client inside a pane of
// an outer tmux server, drive it with the outer server's send-keys, and assert on
// the outer server's capture-pane, which renders exactly what the inner client
// draws (overlays included).
//
// They are slow and timing-based, so they are gated behind a build tag and left
// out of the normal suite:
//
//	go test -tags livetest ./cmd/tview/
package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// tviewBinary builds the tview command once and returns its path.
var (
	buildOnce sync.Once
	builtBin  string
	buildErr  error
)

func tviewBinary(t *testing.T) string {
	t.Helper()
	buildOnce.Do(func() {
		dir, err := os.MkdirTemp("", "tview-live")
		if err != nil {
			buildErr = err
			return
		}
		bin := filepath.Join(dir, "tview")
		if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
			buildErr = fmt.Errorf("go build: %v: %s", err, out)
			return
		}
		builtBin = bin
	})
	if buildErr != nil {
		t.Fatalf("build tview: %v", buildErr)
	}
	return builtBin
}

// harness runs an inner tmux client inside an outer tmux pane so overlays drawn by
// the inner client can be captured from the outer pane.
type harness struct {
	t       *testing.T
	outSock string
	inSock  string
	bin     string
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	slug := strings.NewReplacer("/", "_").Replace(t.Name())
	h := &harness{
		t:       t,
		outSock: fmt.Sprintf("tvlive-out-%d-%s", os.Getpid(), slug),
		inSock:  fmt.Sprintf("tvlive-in-%d-%s", os.Getpid(), slug),
		bin:     tviewBinary(t),
	}
	// -f /dev/null gives both servers default, config-free behavior (default keys,
	// no user bindings) so the captures and choose-tree shortcuts are predictable.
	h.mustIn("-f", "/dev/null", "new-session", "-d", "-s", "work", "-x", "90", "-y", "26")
	h.mustOut("-f", "/dev/null", "new-session", "-d", "-s", "o", "-x", "100", "-y", "30")
	h.mustOut("send-keys", "-t", "o",
		fmt.Sprintf("exec env -u TMUX tmux -L %s attach -t work", h.inSock), "Enter")
	h.waitUntil(3*time.Second, func() bool {
		out, _ := h.in("list-clients", "-F", "x")
		return strings.TrimSpace(out) != ""
	}, "inner client to attach")
	t.Cleanup(func() {
		_, _ = h.in("kill-server")
		_, _ = h.out("kill-server")
	})
	return h
}

func (h *harness) run(sock string, args ...string) (string, error) {
	out, err := exec.Command("tmux", append([]string{"-L", sock}, args...)...).CombinedOutput()
	return strings.TrimRight(string(out), "\n"), err
}
func (h *harness) in(a ...string) (string, error)  { return h.run(h.inSock, a...) }
func (h *harness) out(a ...string) (string, error) { return h.run(h.outSock, a...) }

func (h *harness) mustIn(a ...string) string {
	h.t.Helper()
	s, err := h.in(a...)
	if err != nil {
		h.t.Fatalf("inner tmux %v: %v: %s", a, err, s)
	}
	return s
}
func (h *harness) mustOut(a ...string) string {
	h.t.Helper()
	s, err := h.out(a...)
	if err != nil {
		h.t.Fatalf("outer tmux %v: %v: %s", a, err, s)
	}
	return s
}

// field returns one -F field of an inner target.
func (h *harness) field(target, format string) string {
	return h.mustIn("display-message", "-p", "-t", target, "-F", format)
}

// sendKeys sends keys to the inner client (via the outer pane hosting it).
func (h *harness) sendKeys(keys ...string) {
	h.t.Helper()
	h.mustOut(append([]string{"send-keys", "-t", "o"}, keys...)...)
}

// capture returns the current rendering of the inner client.
func (h *harness) capture() string {
	out, _ := h.out("capture-pane", "-p", "-t", "o")
	return out
}

func (h *harness) waitUntil(timeout time.Duration, cond func() bool, what string) {
	h.t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(60 * time.Millisecond)
	}
	h.t.Fatalf("timed out waiting for %s\nlast capture:\n%s", what, h.capture())
}

// waitForText blocks until the inner client shows sub, returning that capture.
func (h *harness) waitForText(sub string) string {
	h.t.Helper()
	var last string
	h.waitUntil(5*time.Second, func() bool {
		last = h.capture()
		return strings.Contains(last, sub)
	}, fmt.Sprintf("text %q", sub))
	return last
}

// summon runs `tview __summon <pane>` on the inner server (backgrounded), opening
// the dashboard popup on the inner client.
func (h *harness) summon(pane string) {
	h.mustIn("run-shell", "-b", fmt.Sprintf("%s __summon %s", h.bin, pane))
}

// leadingShortcut returns the choose-tree "(N)" digit at the start of a line.
func leadingShortcut(line string) string {
	line = strings.TrimSpace(line)
	if len(line) >= 3 && line[0] == '(' && line[2] == ')' {
		return line[1:2]
	}
	return ""
}

// windowKey returns the shortcut digit of the choose-tree line naming a window.
func windowKey(capture, name string) string {
	for _, l := range strings.Split(capture, "\n") {
		if strings.Contains(l, name) {
			return leadingShortcut(l)
		}
	}
	return ""
}

// firstPaneKeyUnder returns the shortcut digit of the pane line directly below the
// window named `name` (its first pane).
func firstPaneKeyUnder(capture, name string) string {
	lines := strings.Split(capture, "\n")
	for i, l := range lines {
		if strings.Contains(l, name) && i+1 < len(lines) {
			return leadingShortcut(lines[i+1])
		}
	}
	return ""
}

// TestLiveDashboardContents: summoning opens the dashboard popup listing the
// compose options and the empty state.
func TestLiveDashboardContents(t *testing.T) {
	h := newHarness(t)
	pane := h.field("work", "#{pane_id}")
	h.summon(pane)

	// Wait for the help line (rendered below the title and body) so the whole
	// dashboard frame has landed, not just the title.
	cap := h.waitForText("m move pane")
	for _, want := range []string{"tmux-view", "Nothing composed", "s share window", "enter go to"} {
		if !strings.Contains(cap, want) {
			t.Errorf("dashboard missing %q; capture:\n%s", want, cap)
		}
	}
	h.sendKeys("q")
}

// TestLiveMenuKeyOpensPicker: pressing m in the dashboard closes the popup and
// opens choose-tree over the window.
func TestLiveMenuKeyOpensPicker(t *testing.T) {
	h := newHarness(t)
	pane := h.field("work", "#{pane_id}")
	h.summon(pane)
	h.waitForText("m move pane") // dashboard is up

	h.sendKeys("m") // choose to move a pane in
	cap := h.waitForText("windows (attached)")
	if !strings.Contains(cap, "work") {
		t.Errorf("choose-tree did not show the session tree; capture:\n%s", cap)
	}
}

// TestLiveMoveRejectsWindowThenComposes: in the move picker, selecting a window is
// rejected and the picker reopens; selecting a pane composes it into the target's
// window. The target pane is deliberately the low id (%1) that would collide with
// choose-tree's literal-%1 substitution if it were embedded in the template.
func TestLiveMoveRejectsWindowThenComposes(t *testing.T) {
	h := newHarness(t)
	h.mustIn("split-window", "-t", "work", "-v")
	target := h.field("work", "#{pane_id}") // active pane after split
	w1 := h.field("work", "#{window_id}")
	h.mustIn("new-window", "-t", "work", "-n", "other")
	src := h.field("work", "#{pane_id}") // pane in the new window
	w2 := h.field("work", "#{window_id}")
	h.mustIn("select-window", "-t", w1)
	t.Logf("target=%s (want %%1) src=%s w1=%s w2=%s", target, src, w1, w2)

	// Simulate summon: capture the target, open the move picker over it.
	h.mustIn("set-option", "-g", "@tview_target", target)
	h.mustIn("choose-tree", "-Z", fmt.Sprintf("run-shell -b '%s __compose move %%%%'", h.bin))
	cap := h.waitForText("windows (attached)")

	// Wrong kind: pick the window "other".
	wkey := windowKey(cap, "other")
	if wkey == "" {
		t.Fatalf("could not find window 'other' key in:\n%s", cap)
	}
	h.sendKeys(wkey)

	// The window pick must NOT compose anything -- src stays in its own window --
	// and the picker must reopen so a second pick is possible.
	h.waitUntil(3*time.Second, func() bool {
		return h.field(src, "#{window_id}") == w2 && strings.Contains(h.capture(), "windows (attached)")
	}, "window pick to be rejected and the picker to reopen")

	// Right kind: pick the pane under "other" -> it composes into the target window.
	cap = h.capture()
	pkey := firstPaneKeyUnder(cap, "other")
	if pkey == "" {
		t.Fatalf("could not find pane under 'other' in:\n%s", cap)
	}
	h.sendKeys(pkey)

	h.waitUntil(4*time.Second, func() bool {
		return h.field(src, "#{window_id}") == w1
	}, "the picked pane to compose into the target window")

	// A placeholder was left behind in the source window.
	if got := h.field(w2, "#{window_panes}"); got != "1" {
		t.Errorf("source window pane count = %s, want 1 (placeholder)", got)
	}
}
