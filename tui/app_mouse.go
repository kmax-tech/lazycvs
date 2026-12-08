package tui

import (
	"github.com/charmbracelet/lipgloss"

	tea "github.com/charmbracelet/bubbletea"
)

// Mouse and click/scroll dispatch for the TUI. The handlers translate
// terminal coordinates into panel-and-row indices, then delegate to the
// click* / scroll* methods which know how to update each tab's
// underlying model. Pure routing logic lives here; business logic lives
// in the model methods.

func (m *App) handleMouse(msg tea.MouseMsg) tea.Cmd {
	leftW, _, contentH, consoleH := m.layout()
	x, y := msg.X, msg.Y

	// Layout: [banner] tabBar mainContent console keybar
	tabBarY := 0
	if m.notification != "" {
		tabBarY = 1
	}

	// Tab bar click
	if y == tabBarY && msg.Button == tea.MouseButtonLeft && msg.Action == tea.MouseActionPress {
		if tab := m.tabAtX(x); tab >= 0 && !m.updateReview.active() && !m.backups.active() {
			// tabAtX keeps an int -1 sentinel; the cast is the
			// boundary between "no tab here" and a real Tab.
			m.activeTab = Tab(tab)
			m.updateFileList()
		}
		return nil
	}

	mainTop := tabBarY + 1               // top border of main content
	mainBottom := mainTop + contentH + 1 // bottom border
	consoleTop := mainBottom + 1         // top border of console
	consoleBottom := consoleTop + consoleH + 1

	// Main content area (between borders)
	if y > mainTop && y < mainBottom {
		contentRow := y - mainTop - 1

		if msg.Button == tea.MouseButtonLeft && msg.Action == tea.MouseActionPress {
			// The Marked tab's actions mode is a single full-width panel — every
			// click belongs to it. Splitting at leftW here used to set
			// focus to the nonexistent right panel, where action keys
			// silently died ("clicked the row, pressed c, nothing").
			if x < leftW || (m.activeTab == TabMarked && m.markedTab.mode == MarkedActions) {
				m.focus = PanelLeft
				return m.clickLeft(contentRow)
			}
			m.focus = PanelRight
			m.clickRight(contentRow)
			return nil
		}

		// Scroll wheel — scroll the panel under the mouse, regardless of
		// focus. step is ±1 wheel tick; cursor lists move one row per tick
		// (so every row is selectable while scrolling), text viewports
		// multiply it to 3 lines per tick themselves.
		if msg.Button == tea.MouseButtonWheelUp || msg.Button == tea.MouseButtonWheelDown {
			step := 1
			if msg.Button == tea.MouseButtonWheelUp {
				step = -1
			}
			if x < leftW {
				return m.scrollLeft(step)
			} else {
				m.scrollRight(step)
			}
			return nil
		}
		return nil
	}

	// Console area
	if y > consoleTop && y < consoleBottom {
		if msg.Button == tea.MouseButtonLeft && msg.Action == tea.MouseActionPress {
			m.focus = PanelConsole
			return nil
		}
		if msg.Button == tea.MouseButtonWheelUp {
			m.console.viewport.LineUp(3)
			return nil
		}
		if msg.Button == tea.MouseButtonWheelDown {
			m.console.viewport.LineDown(3)
			return nil
		}
	}

	return nil
}

// tabAtX returns the tab index for a given X coordinate, or -1 if outside.
func (m *App) tabAtX(x int) int {
	names := m.tabNames()
	pos := 0
	for i, name := range names {
		end := pos + lipgloss.Width(tabLabel(i, name))
		if x >= pos && x < end {
			return i
		}
		pos = end + 1 // +1 for the │ separator
	}
	return -1
}

func (m *App) clickLeft(row int) tea.Cmd {
	switch m.activeTab {
	case TabTree:
		idx := m.tree.offset + row
		if idx >= 0 && idx < len(m.tree.flat) {
			m.tree.cursor = idx
			m.updateFileList()
		}
	case TabFavorites:
		idx := row - 1 // header row
		if idx >= 0 && idx < len(m.favorites.favorites) {
			m.favorites.cursor = idx
			m.updateFileList()
		}
	case TabMarked:
		// One header row at the top, then one row per file.
		idx := m.markedTab.offset + row - 1
		if idx >= 0 && idx < len(m.markedTab.files) {
			m.markedTab.cursor = idx
		}
	case TabHistory:
		prevCursor := m.history.cursor
		// Each revision row spans 2 visual lines and there's no inline
		// header (the file name lives in the panel frame title).
		idx := m.history.offset + row/2
		if idx >= 0 && idx < m.history.NumRevisions() {
			m.history.cursor = idx
		}
		if m.history.cursor != prevCursor {
			return m.loadHistoryContent()
		}
	}
	return nil
}

func (m *App) clickRight(row int) {
	switch m.activeTab {
	case TabTree:
		if m.filesLayout == LayoutDiff {
			return // no click target in the diff pane
		}
		idx := m.filelist.offset + row - 1
		files := m.filelist.rows()
		if idx >= 0 && idx < len(files) {
			m.filelist.cursor = idx
		}
	case TabFavorites:
		idx := m.filelist.offset + row - 1 // header row
		files := m.filelist.rows()
		if idx >= 0 && idx < len(files) {
			m.filelist.cursor = idx
		}
	}
}

// scrollLeft moves the left panel's cursor by delta rows (one per wheel
// tick — these are selection lists, not viewports).
func (m *App) scrollLeft(delta int) tea.Cmd {
	switch m.activeTab {
	case TabTree:
		m.tree.cursor = clamp(m.tree.cursor+delta, 0, max(0, len(m.tree.flat)-1))
		m.tree.ensureVisible()
		m.updateFileList()
	case TabFavorites:
		m.favorites.cursor = clamp(m.favorites.cursor+delta, 0, max(0, len(m.favorites.favorites)-1))
	case TabMarked:
		m.markedTab.cursor = clamp(m.markedTab.cursor+delta, 0, max(0, len(m.markedTab.files)-1))
		m.markedTab.ensureVisible()
	case TabHistory:
		prevCursor := m.history.cursor
		m.history.cursor = clamp(m.history.cursor+delta, 0, max(0, m.history.NumRevisions()-1))
		m.history.ensureVisible()
		if m.history.cursor != prevCursor {
			return m.loadHistoryContent()
		}
	}
	return nil
}

// scrollRight scrolls the right panel by delta wheel ticks: cursor lists
// move one row per tick, text viewports (diff pane, history) 3 lines.
func (m *App) scrollRight(delta int) {
	switch m.activeTab {
	case TabTree:
		if m.filesLayout == LayoutDiff {
			if m.diffReady {
				if delta < 0 {
					m.diffVP.LineUp(-3 * delta)
				} else {
					m.diffVP.LineDown(3 * delta)
				}
			}
			return
		}
		files := m.filelist.rows()
		m.filelist.cursor = clamp(m.filelist.cursor+delta, 0, max(0, len(files)-1))
		m.filelist.ensureVisible()
	case TabFavorites:
		files := m.filelist.rows()
		m.filelist.cursor = clamp(m.filelist.cursor+delta, 0, max(0, len(files)-1))
		m.filelist.ensureVisible()
	case TabMarked:
		// The Marked tab is single-panel full-width in MarkedActions;
		// clicking the "right" half should still scroll its list. In
		// MarkedCommit the right pane is the single-line input, which
		// doesn't have anything to scroll.
		if m.markedTab.mode == MarkedActions {
			m.markedTab.cursor = clamp(m.markedTab.cursor+delta, 0, max(0, len(m.markedTab.files)-1))
			m.markedTab.ensureVisible()
		}
	case TabHistory:
		if delta < 0 {
			m.history.viewport.LineUp(-3 * delta)
		} else {
			m.history.viewport.LineDown(3 * delta)
		}
	}
}
