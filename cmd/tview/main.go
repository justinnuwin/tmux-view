// Command tview composes existing tmux panes and windows into whatever window
// you are on, from a floating dashboard popup summoned by a key.
//
// Bind the key once (or via the TPM plugin):
//
//	tview install [key]     bind prefix+<key> (default V) to summon tmux-view
//
// Then press it on any window: the dashboard lists what is composed into the
// session and offers to move a pane in beside your work (leaving a placeholder at
// its origin) or share a whole window into the session.
//
// Internal subcommands wire the popup -> choose-tree -> compose steps together and
// are not meant to be run by hand: __summon, __compose, __dashboard.
package main

import (
	"fmt"
	"os"

	"github.com/justinnuwin/tmux-view/core"
)

func main() {
	args := os.Args[1:]
	sub := ""
	if len(args) > 0 {
		sub = args[0]
	}

	var err error
	switch sub {
	case "install":
		err = runInstall(args[1:])
	case "__summon":
		err = runSummon(args[1:])
	case "__compose":
		err = runCompose(args[1:])
	case "__dashboard":
		err = runDashboard(args[1:])
	default:
		err = runDefault()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "tview:", err)
		os.Exit(1)
	}
}

// runDefault handles a bare `tview`: inside tmux it summons the menu over the
// current window; outside tmux there is no window to compose into, so it points
// the user at `tview install`.
func runDefault() error {
	pane := os.Getenv("TMUX_PANE")
	if pane == "" {
		return fmt.Errorf("run this inside tmux, or use `tview install` to bind a key")
	}
	return summon(core.New(), pane)
}
