package main

import (
	"fmt"
	"os"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/justinnguyen/tmux-view/tmux"
	"github.com/justinnguyen/tmux-view/view"
)

// dashItem is one thing composed into this session: a pane moved in, or a window
// shared in. item carries exactly what view.Restore needs to undo it; id/desc are
// its display fields, and id doubles as the tag target.
type dashItem struct {
	kind string // kindPane or kindShare
	id   string // pane id (kindPane) or window id (kindShare)
	desc string // pane current command, or window name
	item *view.MovedItem
}

// label is the item's one-line display form.
func (it dashItem) label() string {
	if it.kind == kindShare {
		return fmt.Sprintf("window %-6s %s (shared)", it.id, it.desc)
	}
	return fmt.Sprintf("pane   %-6s %s", it.id, it.desc)
}

// scanItems discovers everything tmux-view has composed into session by reading
// the tags set at compose time (see compose.go). It needs no stored state: a
// moved pane carries its placeholder id, a shared window carries its
// destination session. A pane reclaimed at its origin has left this session and
// so simply stops being found.
func scanItems(c *tmux.Client, session string) []dashItem {
	var items []dashItem

	paneFmt := "#{pane_id}\x1f#{" + tagPlaceholder + "}\x1f#{pane_current_command}"
	if out, err := c.Run("list-panes", "-s", "-t", session, "-F", paneFmt); err == nil {
		items = append(items, collectTagged(out, func(f []string) (dashItem, bool) {
			return dashItem{kind: kindPane, id: f[0], desc: nth(f, 2),
				item: &view.MovedItem{Kind: view.PaneItem, PaneID: f[0], Placeholder: f[1]}}, true
		})...)
	}

	winFmt := "#{window_id}\x1f#{" + tagSharedDest + "}\x1f#{window_name}"
	if out, err := c.Run("list-windows", "-t", session, "-F", winFmt); err == nil {
		items = append(items, collectTagged(out, func(f []string) (dashItem, bool) {
			if f[1] != session {
				return dashItem{}, false // shared into a different session, not this one
			}
			return dashItem{kind: kindShare, id: f[0], desc: nth(f, 2),
				item: &view.MovedItem{Kind: view.WindowItem, Shared: true, SharedWindow: f[0], DestSession: session}}, true
		})...)
	}
	return items
}

// collectTagged runs the lines of a tmux list command through split-and-guard,
// keeping only lines with an id (field 0) and a non-empty tag (field 1). build
// turns a surviving line's fields into an item and decides whether to keep it.
func collectTagged(out string, build func(f []string) (dashItem, bool)) []dashItem {
	var items []dashItem
	for _, line := range nonEmptyLines(out) {
		f := strings.Split(line, "\x1f")
		if len(f) < 2 || f[1] == "" {
			continue
		}
		if it, ok := build(f); ok {
			items = append(items, it)
		}
	}
	return items
}

func nth(f []string, i int) string {
	if i < len(f) {
		return f[i]
	}
	return ""
}

func nonEmptyLines(s string) []string {
	var out []string
	for _, l := range strings.Split(strings.TrimSpace(s), "\n") {
		if strings.TrimSpace(l) != "" {
			out = append(out, l)
		}
	}
	return out
}

// runDashboard is the __dashboard entry point: a window opened in the current
// session that lists what tmux-view has composed there and lets the user send
// items home, or end the whole session at once.
func runDashboard() error {
	self := os.Getenv("TMUX_PANE")
	if self == "" {
		return fmt.Errorf("__dashboard must run inside a tmux pane")
	}
	c := tmux.New()
	session, err := resolve(c, self, "#{session_name}")
	if err != nil {
		return err
	}
	m := &dashModel{
		comp:    view.NewComposer(c),
		client:  c,
		session: session,
		status:  "close with q; the session and its composition stay",
	}
	m.reload()
	_, err = tea.NewProgram(m, tea.WithAltScreen()).Run()
	return err
}

type dashModel struct {
	comp    *view.Composer
	client  *tmux.Client
	session string

	items   []dashItem
	cursor  int
	status  string
	confirm bool // armed to end the session
}

func (m *dashModel) reload() {
	m.items = scanItems(m.client, m.session)
	if m.cursor >= len(m.items) {
		m.cursor = len(m.items) - 1
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
}

func (m *dashModel) Init() tea.Cmd { return tickCmd() }

type tickMsg struct{}

func tickCmd() tea.Cmd {
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return tickMsg{} })
}

func (m *dashModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tickMsg:
		m.reload()
		return m, tickCmd()
	case tea.KeyMsg:
		return m.handleKey(msg)
	}
	return m, nil
}

func (m *dashModel) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if m.confirm {
		if key == "X" || key == "y" {
			return m, m.endSession()
		}
		m.confirm = false
		m.status = "end-session cancelled"
		return m, nil
	}
	switch key {
	case "q", "esc":
		return m, tea.Quit // closes just this window; the session stays
	case "j", "down":
		if m.cursor < len(m.items)-1 {
			m.cursor++
		}
	case "k", "up":
		if m.cursor > 0 {
			m.cursor--
		}
	case "g":
		m.cursor = 0
	case "G":
		if len(m.items) > 0 {
			m.cursor = len(m.items) - 1
		}
	case "enter", "x":
		m.restoreSelected()
	case "r":
		m.reload()
		m.status = "refreshed"
	case "X":
		m.confirm = true
		m.status = "end session? this returns every pane home, unshares all, then kills the session -- press X again (or y) to confirm"
	}
	return m, nil
}

func (m *dashModel) restoreSelected() {
	if m.cursor < 0 || m.cursor >= len(m.items) {
		m.status = "nothing to restore"
		return
	}
	it := m.items[m.cursor]
	if err := m.restoreItem(it); err != nil {
		m.status = "restore failed: " + err.Error()
		return
	}
	verb := "sent home"
	if it.kind == kindShare {
		verb = "unshared"
	}
	m.status = strings.TrimSpace(it.label()) + " " + verb
	m.reload()
}

// restoreItem sends one item home (via the library) and clears the tag that
// marked it, so a pane restored within its own session stops being discovered.
func (m *dashModel) restoreItem(it dashItem) error {
	if err := m.comp.Restore(it.item); err != nil {
		return err
	}
	clearTag(m.client, it.kind, it.id)
	return nil
}

// endSession returns every borrowed pane home and unshares every shared window
// -- so nothing owned by another session is destroyed -- then kills the session.
func (m *dashModel) endSession() tea.Cmd {
	for _, it := range m.items {
		_ = m.restoreItem(it)
	}
	_, _ = m.client.Run("kill-session", "-t", m.session)
	return tea.Quit
}

var (
	titleStyle  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("6"))
	dimStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	cursorStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("15")).Background(lipgloss.Color("4"))
	warnStyle   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("1"))
)

func (m *dashModel) View() string {
	var b strings.Builder
	b.WriteString(titleStyle.Render("tmux-view") +
		dimStyle.Render(fmt.Sprintf("  session %s  %d item(s)", m.session, len(m.items))) + "\n\n")

	if len(m.items) == 0 {
		b.WriteString(dimStyle.Render("Nothing is composed into this session.\n"))
	}
	for i, it := range m.items {
		gutter := "  "
		line := it.label()
		if i == m.cursor {
			gutter = "> "
			line = cursorStyle.Render(line)
		}
		b.WriteString(gutter + line + "\n")
	}

	help := "j/k move  enter/x send back  r refresh  q close window  X end session"
	b.WriteString("\n" + dimStyle.Render(help) + "\n")
	if m.confirm {
		b.WriteString(warnStyle.Render(m.status) + "\n")
	} else if m.status != "" {
		b.WriteString(dimStyle.Render("status: ") + m.status + "\n")
	}
	return b.String()
}
