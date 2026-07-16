package main

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/justinnguyen/tmux-view/tmux"
	"github.com/justinnguyen/tmux-view/view"
)

type nodeKind int

const (
	sessionNode nodeKind = iota
	windowNode
	paneNode
)

// row is one visible line in the flattened tree.
type row struct {
	kind     nodeKind
	depth    int
	label    string
	session  string
	windowID string
	paneID   string
	cmd      string // pane current command
}

type model struct {
	composer    *view.Composer
	selfPane    string // $TMUX_PANE: the TUI pane, used as the split target
	viewSession string // session this TUI runs in (share destination)

	sessions  []tmux.Session
	rows      []row
	collapsed map[string]bool // key: session, or session\x1fwindowID
	cursor    int
	split     view.Split
	moved     map[string]*view.MovedItem // paneID or "@share:<win>" -> item

	status string
	width  int
	height int
}

func newModel(comp *view.Composer, selfPane, viewSession string) *model {
	return &model{
		composer:    comp,
		selfPane:    selfPane,
		viewSession: viewSession,
		collapsed:   map[string]bool{},
		moved:       map[string]*view.MovedItem{},
		split:       view.Split{Dir: view.LeftRight},
		status:      "loaded",
	}
}

func (m *model) Init() tea.Cmd { return m.rescan }

// scanMsg carries a fresh tree (or an error) back into Update.
type scanMsg struct {
	sessions []tmux.Session
	err      error
}

func (m *model) rescan() tea.Msg {
	s, err := m.composer.Scan()
	return scanMsg{sessions: s, err: err}
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		return m, nil
	case scanMsg:
		if msg.err != nil {
			m.status = "scan error: " + msg.err.Error()
			return m, nil
		}
		m.sessions = msg.sessions
		m.pruneReturned()
		m.rebuildRows()
		return m, nil
	case tea.KeyMsg:
		return m.handleKey(msg)
	}
	return m, nil
}

func (m *model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "q", "ctrl+c":
		m.restoreAll()
		return m, tea.Quit
	case "j", "down":
		if m.cursor < len(m.rows)-1 {
			m.cursor++
		}
	case "k", "up":
		if m.cursor > 0 {
			m.cursor--
		}
	case "g":
		m.cursor = 0
	case "G":
		m.cursor = len(m.rows) - 1
	case "|":
		m.split.Dir = view.LeftRight
		m.status = "split: left|right"
	case "-":
		m.split.Dir = view.TopBottom
		m.status = "split: top-bottom"
	case "r":
		return m, m.rescan
	case "enter", " ":
		return m.activate()
	case "m":
		return m.addMove()
	case "s":
		return m.addShare()
	case "x":
		return m.removeSelected()
	}
	return m, nil
}

// activate toggles a session/window, or moves a pane.
func (m *model) activate() (tea.Model, tea.Cmd) {
	if m.cursor >= len(m.rows) {
		return m, nil
	}
	r := m.rows[m.cursor]
	switch r.kind {
	case sessionNode:
		m.toggle(r.session)
	case windowNode:
		m.toggle(r.session + "\x1f" + r.windowID)
	case paneNode:
		return m.addMove()
	}
	m.rebuildRows()
	return m, nil
}

func (m *model) addMove() (tea.Model, tea.Cmd) {
	if m.cursor >= len(m.rows) {
		return m, nil
	}
	r := m.rows[m.cursor]
	if r.kind != paneNode {
		m.status = "select a pane to move"
		return m, nil
	}
	if r.paneID == m.selfPane {
		m.status = "cannot move the view's own pane"
		return m, nil
	}
	if _, ok := m.moved[r.paneID]; ok {
		m.status = r.paneID + " already in view"
		return m, nil
	}
	item, err := m.composer.MovePane(r.paneID, view.Target{Pane: m.selfPane}, m.split, false)
	if err != nil {
		m.status = "move failed: " + err.Error()
		return m, nil
	}
	m.moved[r.paneID] = item
	m.status = "moved " + r.paneID + " into view"
	return m, m.rescan
}

func (m *model) addShare() (tea.Model, tea.Cmd) {
	if m.cursor >= len(m.rows) {
		return m, nil
	}
	r := m.rows[m.cursor]
	if r.windowID == "" {
		m.status = "select a window or pane to share"
		return m, nil
	}
	// Take this viewer client out of size negotiation first, so switching to the
	// shared window does not resize the source (best-effort).
	_ = m.composer.SetViewerIgnoreSize()
	item, err := m.composer.ShareWindow(r.windowID, m.viewSession)
	if err != nil {
		m.status = "share failed: " + err.Error()
		return m, nil
	}
	// Key shared windows by their window id so `x` can find them.
	m.moved["@share:"+r.windowID] = item
	m.status = "shared window " + r.windowID
	return m, m.rescan
}

func (m *model) removeSelected() (tea.Model, tea.Cmd) {
	if m.cursor >= len(m.rows) {
		return m, nil
	}
	r := m.rows[m.cursor]
	// A pane row restores that pane; only a window row unshares its window, so
	// pressing x on an unmoved pane inside a shared window does nothing.
	key := r.paneID
	if _, ok := m.moved[key]; !ok && r.kind == windowNode {
		key = "@share:" + r.windowID
	}
	item, ok := m.moved[key]
	if !ok {
		m.status = "nothing here to restore"
		return m, nil
	}
	if err := m.composer.Restore(item); err != nil {
		m.status = "restore failed: " + err.Error()
		return m, nil
	}
	delete(m.moved, key)
	m.status = "restored to origin"
	return m, m.rescan
}

// pruneReturned drops moved panes that have already gone home on their own
// (e.g. someone pressed Enter in the placeholder), so they stop showing as
// "(in view)" and can be moved again.
func (m *model) pruneReturned() {
	for k, item := range m.moved {
		if m.composer.Returned(item) {
			delete(m.moved, k)
		}
	}
}

func (m *model) restoreAll() {
	for k, item := range m.moved {
		_ = m.composer.Restore(item)
		delete(m.moved, k)
	}
}

func (m *model) toggle(key string) { m.collapsed[key] = !m.collapsed[key] }

func (m *model) rebuildRows() {
	rows := m.rows[:0]
	for _, s := range m.sessions {
		attached := ""
		if s.Attached {
			attached = " *"
		}
		rows = append(rows, row{
			kind: sessionNode, depth: 0, session: s.Name,
			label: fmt.Sprintf("%s%s (%d win)", s.Name, attached, len(s.Windows)),
		})
		if m.collapsed[s.Name] {
			continue
		}
		for _, w := range s.Windows {
			wkey := s.Name + "\x1f" + w.ID
			rows = append(rows, row{
				kind: windowNode, depth: 1, session: s.Name, windowID: w.ID,
				label: fmt.Sprintf("%d:%s (%d pane)", w.Index, w.Name, len(w.Panes)),
			})
			if m.collapsed[wkey] {
				continue
			}
			for _, p := range w.Panes {
				rows = append(rows, row{
					kind: paneNode, depth: 2, session: s.Name, windowID: w.ID,
					paneID: p.ID, cmd: p.CurrentCommand,
					label: fmt.Sprintf("%s %s [%dx%d]", p.ID, p.CurrentCommand, p.Width, p.Height),
				})
			}
		}
	}
	m.rows = rows
	if m.cursor >= len(m.rows) {
		m.cursor = max(0, len(m.rows)-1)
	}
}

var (
	cursorStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("15")).Background(lipgloss.Color("4"))
	movedStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("2"))
	selfStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	dimStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	titleStyle  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("6"))
)

func (m *model) View() string {
	var b strings.Builder
	b.WriteString(titleStyle.Render("tmux-view") + dimStyle.Render("  session -> window -> pane") + "\n\n")

	for i, r := range m.rows {
		indent := strings.Repeat("  ", r.depth)
		body := indent + m.marker(r) + r.label
		switch {
		case i == m.cursor:
			body = cursorStyle.Render(body)
		case r.paneID != "" && r.paneID == m.selfPane:
			body = selfStyle.Render(body + "  (this view)")
		case r.paneID != "" && m.isMoved(r.paneID):
			body = movedStyle.Render(body + "  (in view)")
		case r.kind == windowNode && m.isShared(r.windowID):
			body = movedStyle.Render(body + "  (shared)")
		}
		gutter := "  "
		if i == m.cursor {
			gutter = "> "
		}
		b.WriteString(gutter + body + "\n")
	}

	b.WriteString("\n" + dimStyle.Render(m.help()) + "\n")
	b.WriteString(dimStyle.Render("status: ") + m.status + "\n")
	return b.String()
}

func (m *model) marker(r row) string {
	switch r.kind {
	case sessionNode:
		if m.collapsed[r.session] {
			return "> "
		}
		return "v "
	case windowNode:
		if m.collapsed[r.session+"\x1f"+r.windowID] {
			return "  > "
		}
		return "  v "
	default:
		return "    - "
	}
}

func (m *model) isMoved(paneID string) bool { _, ok := m.moved[paneID]; return ok }

func (m *model) isShared(windowID string) bool { _, ok := m.moved["@share:"+windowID]; return ok }

func (m *model) help() string {
	dir := "left|right"
	if m.split.Dir == view.TopBottom {
		dir = "top-bottom"
	}
	return fmt.Sprintf("j/k move  enter expand/move  m move  s share  x restore  | - split(%s)  r refresh  q quit", dir)
}
