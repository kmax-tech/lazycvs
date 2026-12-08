package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
)

// statusFilter says which files the file pane lists, by status: every
// file (filterAll), every file that carries a status (filterAnyStatus),
// or — any other value — only the files with that one status code
// ("M", "C", "?", …).
type statusFilter string

const (
	filterAll       statusFilter = ""
	filterAnyStatus statusFilter = "*"
)

// matches reports whether a file with this status is listed.
func (f statusFilter) matches(status string) bool {
	switch f {
	case filterAll:
		return true
	case filterAnyStatus:
		return status != ""
	}
	return status == string(f)
}

// chip is the filter's note in the file pane's header; empty when
// nothing is filtered.
func (f statusFilter) chip() string {
	switch f {
	case filterAll:
		return ""
	case filterAnyStatus:
		return "filter:changed"
	}
	return "filter:" + string(f)
}

// filterChoice is one row of the filter dialog: the key that picks it,
// the filter it sets and the words for it.
type filterChoice struct {
	key    string
	filter statusFilter
	label  string
}

// filterChoices are the rows of the filter dialog, top to bottom: all
// files, every file with a status, then one row per status a directory
// counts (statusSigns, in its order), picked by the status letter.
func filterChoices() []filterChoice {
	choices := []filterChoice{
		{key: "0", filter: filterAll, label: "all files"},
		// In the dialog F is a switch (updateFilter): it sets this row
		// only while no filter is set, and clears any filter otherwise.
		{key: "F", filter: filterAnyStatus, label: "every file with a status (on/off)"},
	}
	for _, s := range statusSigns {
		if !s.counted {
			continue
		}
		name, _, _ := strings.Cut(s.meaning, " — ")
		choices = append(choices, filterChoice{
			key: strings.ToLower(s.sign), filter: statusFilter(s.sign), label: "only " + s.sign + " — " + name,
		})
	}
	return choices
}

// filterChosenMsg carries the filter picked in the filter dialog.
type filterChosenMsg struct{ filter statusFilter }

// OpenFilter shows the filter dialog with the cursor on the filter
// that is set now.
func (m *DialogModel) OpenFilter(current statusFilter) {
	m.kind = DialogFilter
	m.filterCurrent = current
	m.filterCursor = 0
	for i, c := range filterChoices() {
		if c.filter == current {
			m.filterCursor = i
		}
	}
}

// chooseFilter closes the dialog and reports the choice.
func (m DialogModel) chooseFilter(f statusFilter) (DialogModel, tea.Cmd) {
	m.Close()
	return m, func() tea.Msg { return filterChosenMsg{filter: f} }
}

// updateFilter is the filter dialog's key handler. A row is picked by
// its key (a status letter in either case), or with j/k and enter.
// F is the old on/off switch kept as a second press: it sets "every
// file with a status", or back to all files when a filter is set. Esc
// and q leave the filter as it is.
func (m DialogModel) updateFilter(msg tea.KeyMsg) (DialogModel, tea.Cmd) {
	choices := filterChoices()
	switch {
	case key.Matches(msg, keys.Escape), key.Matches(msg, keys.Quit):
		m.Close()
		return m, nil
	case key.Matches(msg, keys.Filter):
		if m.filterCurrent != filterAll {
			return m.chooseFilter(filterAll)
		}
		return m.chooseFilter(filterAnyStatus)
	case key.Matches(msg, keys.Enter):
		return m.chooseFilter(choices[m.filterCursor].filter)
	case key.Matches(msg, keys.Down):
		m.filterCursor = min(m.filterCursor+1, len(choices)-1)
		return m, nil
	case key.Matches(msg, keys.Up):
		m.filterCursor = max(m.filterCursor-1, 0)
		return m, nil
	}
	pressed := strings.ToLower(msg.String())
	for _, c := range choices {
		if strings.ToLower(c.key) == pressed {
			return m.chooseFilter(c.filter)
		}
	}
	return m, nil
}

// filterRowsStart is the line of the dialog's content on which the
// first choice stands (after the title and a blank line). The view and
// the click test both count from it.
const filterRowsStart = 2

// viewFilter renders the filter dialog: one line per choice, the
// cursor row marked with ▸ and the filter set now with ●.
func (m DialogModel) viewFilter() string {
	var b strings.Builder
	b.WriteString(titleStyle.Render("Filter the file list") + "\n\n")
	for i, c := range filterChoices() {
		cursor, set := " ", " "
		if i == m.filterCursor {
			cursor = "▸"
		}
		if c.filter == m.filterCurrent {
			set = "●"
		}
		fmt.Fprintf(&b, "%s %s %s  %s\n", cursor, set, keyStyle.Render(c.key), c.label)
	}
	b.WriteString("\n" + helpStyle.Render("key or click: choose   F: with a status on/off   esc: keep"))
	return b.String()
}

// filterChoiceAt returns the choice on the screen line y, for a click
// at column x; ok is false outside the rows. The dialog is centred in
// the terminal (App.overlay); a row lies below the frame's border and
// padding and the lines before filterRowsStart. The position is
// computed here a second time, apart from the rendering:
// TestFilterDialogClick clicks where the row stands on the rendered
// screen and fails when the two disagree.
func (m DialogModel) filterChoiceAt(x, y int) (choice filterChoice, ok bool) {
	lines := strings.Split(m.View(), "\n")
	top := max((m.height-len(lines))/2, 0)
	const borderAndPadding = 2
	row := y - top - borderAndPadding - filterRowsStart
	choices := filterChoices()
	if row < 0 || row >= len(choices) {
		return filterChoice{}, false
	}
	width := dialogBoxWidth(m.width) + 2 // the frame's two border columns
	left := max((m.width-width)/2, 0)
	if x < left || x >= left+width {
		return filterChoice{}, false
	}
	return choices[row], true
}
