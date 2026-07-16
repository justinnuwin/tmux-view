// Command tview opens a TUI tree of every tmux session, window, and pane and
// lets you compose selected panes/windows into a view.
//
// Run outside tmux, it creates a new session and attaches. Run inside tmux, it
// opens the view as a new window in the current session. The TUI itself runs via
// the hidden --serve flag inside a tmux pane.
package main

import (
	"fmt"
	"os"
	"os/exec"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/justinnguyen/tmux-view/tmux"
	"github.com/justinnguyen/tmux-view/view"
)

func main() {
	serve := false
	for _, a := range os.Args[1:] {
		if a == "--serve" {
			serve = true
		}
	}
	if serve {
		if err := runTUI(); err != nil {
			fmt.Fprintln(os.Stderr, "tview:", err)
			os.Exit(1)
		}
		return
	}
	if err := bootstrap(); err != nil {
		fmt.Fprintln(os.Stderr, "tview:", err)
		os.Exit(1)
	}
}

// bootstrap launches the TUI inside a tmux pane. Outside tmux it creates and
// attaches a new session; inside tmux it opens a new window in the current one.
func bootstrap() error {
	if _, err := exec.LookPath("tmux"); err != nil {
		return fmt.Errorf("tmux not found on PATH")
	}
	self, err := os.Executable()
	if err != nil {
		self = os.Args[0]
	}

	if os.Getenv("TMUX") == "" {
		name := fmt.Sprintf("tview-%d", os.Getpid())
		cmd := exec.Command("tmux", "new-session", "-s", name, self, "--serve")
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		return cmd.Run()
	}

	// Inside tmux: extend the current session with a new view window.
	cmd := exec.Command("tmux", "new-window", "-n", "tview", self, "--serve")
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
}

// runTUI runs the Bubble Tea selector inside the current tmux pane.
func runTUI() error {
	selfPane := os.Getenv("TMUX_PANE")
	if selfPane == "" {
		return fmt.Errorf("--serve must run inside a tmux pane (TMUX_PANE unset)")
	}
	client := tmux.New()
	viewSession, err := client.Run("display-message", "-p", "-F", "#{session_name}")
	if err != nil {
		return fmt.Errorf("determine view session: %w", err)
	}
	comp := view.NewComposer(client)
	m := newModel(comp, selfPane, strings.TrimSpace(viewSession))
	_, err = tea.NewProgram(m, tea.WithAltScreen()).Run()
	return err
}
