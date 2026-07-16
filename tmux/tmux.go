// Package tmux is a thin, testable wrapper over the tmux command-line binary.
//
// A Client targets one tmux server. The default server is used unless a socket
// name is given (OnSocket), which lets tests run against a scratch server
// created with `tmux -L <name>` without touching the user's real sessions.
package tmux

import (
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// fieldSep separates fields inside a single -F format line. We use ASCII Unit
// Separator (0x1f) rather than a tab so pane titles and window names that
// contain whitespace never break parsing.
const fieldSep = "\x1f"

// Pane is a single tmux pane.
type Pane struct {
	ID             string // e.g. "%3"; stable for the pane's lifetime
	Index          int
	Title          string
	CurrentCommand string // pane_current_command
	CurrentPath    string // pane_current_path (cwd)
	PID            int    // pane_pid
	Width, Height  int
	Active         bool
}

// Window is a tmux window and its panes.
type Window struct {
	ID     string // e.g. "@2"
	Index  int
	Name   string
	Active bool
	Panes  []Pane
}

// Session is a tmux session and its windows.
type Session struct {
	Name     string
	Attached bool
	Windows  []Window
}

// Client runs tmux commands against one server.
type Client struct {
	socket string // -L value; empty means the default server
}

// New returns a Client for the default tmux server.
func New() *Client { return &Client{} }

// OnSocket returns a Client for the server at socket name (tmux -L name).
func OnSocket(name string) *Client { return &Client{socket: name} }

func (c *Client) args(extra ...string) []string {
	var a []string
	if c.socket != "" {
		a = append(a, "-L", c.socket)
	}
	return append(a, extra...)
}

// Run executes a tmux command and returns its combined stdout/stderr, trimmed.
func (c *Client) Run(args ...string) (string, error) {
	cmd := exec.Command("tmux", c.args(args...)...)
	out, err := cmd.CombinedOutput()
	text := strings.TrimRight(string(out), "\n")
	if err != nil {
		return text, fmt.Errorf("tmux %s: %w: %s", strings.Join(args, " "), err, text)
	}
	return text, nil
}

// scanFields is the ordered set of format placeholders requested from
// list-panes; keep parseScanLine in lockstep with this list.
var scanFields = []string{
	"#{session_name}",
	"#{?session_attached,1,0}",
	"#{window_id}",
	"#{window_index}",
	"#{window_name}",
	"#{?window_active,1,0}",
	"#{pane_id}",
	"#{pane_index}",
	"#{pane_current_command}",
	"#{pane_current_path}",
	"#{pane_pid}",
	"#{pane_width}",
	"#{pane_height}",
	"#{?pane_active,1,0}",
	"#{pane_title}",
}

// Scan returns the full server tree (sessions -> windows -> panes) in tmux's
// natural ordering. An empty server yields an empty slice and no error.
func (c *Client) Scan() ([]Session, error) {
	format := strings.Join(scanFields, fieldSep)
	out, err := c.Run("list-panes", "-a", "-F", format)
	if err != nil {
		// The one benign failure is that no server is running yet (the last
		// session closing tears the server down); that is an empty tree, not an
		// error. On a live server list-panes -a always succeeds.
		if strings.Contains(err.Error(), "no server running") {
			return nil, nil
		}
		return nil, err
	}
	if out == "" {
		return nil, nil
	}

	var sessions []Session
	sessIdx := map[string]int{} // session name -> index in sessions
	winIdx := map[string]int{}  // session name + window id -> index in Windows
	for _, line := range strings.Split(out, "\n") {
		s, w, p, ok := parseScanLine(line)
		if !ok {
			continue
		}
		si, seen := sessIdx[s.Name]
		if !seen {
			si = len(sessions)
			sessIdx[s.Name] = si
			sessions = append(sessions, s)
		}
		wkey := s.Name + fieldSep + w.ID
		wi, seen := winIdx[wkey]
		if !seen {
			wi = len(sessions[si].Windows)
			winIdx[wkey] = wi
			sessions[si].Windows = append(sessions[si].Windows, w)
		}
		sessions[si].Windows[wi].Panes = append(sessions[si].Windows[wi].Panes, p)
	}
	return sessions, nil
}

func parseScanLine(line string) (Session, Window, Pane, bool) {
	// A pane whose title or path contains a raw 0x1f or newline (both settable
	// via terminal escape sequences) would split into the wrong field count and
	// is skipped rather than mis-parsed. This is rare in practice.
	f := strings.Split(line, fieldSep)
	if len(f) != len(scanFields) {
		return Session{}, Window{}, Pane{}, false
	}
	s := Session{Name: f[0], Attached: f[1] == "1"}
	w := Window{ID: f[2], Index: atoi(f[3]), Name: f[4], Active: f[5] == "1"}
	p := Pane{
		ID:             f[6],
		Index:          atoi(f[7]),
		CurrentCommand: f[8],
		CurrentPath:    f[9],
		PID:            atoi(f[10]),
		Width:          atoi(f[11]),
		Height:         atoi(f[12]),
		Active:         f[13] == "1",
		Title:          f[14],
	}
	return s, w, p, true
}

func atoi(s string) int {
	n, _ := strconv.Atoi(strings.TrimSpace(s))
	return n
}
