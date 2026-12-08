package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// filterTestApp is the listing fixture on the Files tab, sized like a
// terminal, with the root listed in the flat view: top.txt (clean),
// sub/deep/modified.txt (M) and gone.txt (U).
func filterTestApp(t *testing.T) *App {
	t.Helper()
	app := newListingTestApp(t)
	app.markedTab = NewMarkedTabModel()
	app.dialog = NewDialogModel()
	app.tree = NewTreeModel(app.exec.WorkDir)
	app.tree, _ = app.tree.Update(treeLoadedMsg{nodes: scanDir(app.exec.WorkDir, ".")})
	app.activeTab = TabTree
	app.width, app.height = 100, 30
	app.updateSizes()
	app.updateFileListForDir(".")
	return app
}

// run feeds a command's message back into the app, as the runtime does.
func run(t *testing.T, app *App, cmd tea.Cmd) {
	t.Helper()
	if cmd == nil {
		return
	}
	model, _ := app.Update(cmd())
	*app = model.(App)
}

func pressIn(t *testing.T, app *App, msg tea.KeyMsg) {
	t.Helper()
	model, cmd := app.Update(msg)
	*app = model.(App)
	run(t, app, cmd)
}

func TestStatusFilterMatches(t *testing.T) {
	cases := []struct {
		filter statusFilter
		status string
		want   bool
	}{
		{filterAll, "", true}, {filterAll, "M", true},
		{filterAnyStatus, "", false}, {filterAnyStatus, "?", true},
		{"M", "M", true}, {"M", "C", false}, {"M", "", false}, {"?", "?", true},
	}
	for _, c := range cases {
		if got := c.filter.matches(c.status); got != c.want {
			t.Errorf("filter %q matches status %q = %v, want %v", c.filter, c.status, got, c.want)
		}
	}
	if filterAll.chip() != "" || filterAnyStatus.chip() != "filter:changed" || statusFilter("M").chip() != "filter:M" {
		t.Errorf("chips: %q %q %q", filterAll.chip(), filterAnyStatus.chip(), statusFilter("M").chip())
	}
}

// F opens the dialog; a status letter sets the filter to that one
// status, F F is the old switch on and off, 0 clears, esc keeps.
func TestFilterDialogKeys(t *testing.T) {
	app := filterTestApp(t)
	steps := []struct {
		keys string
		want statusFilter
	}{
		{"Fm", "M"},             // one status, lower case
		{"FU", "U"},             // or as the list shows it
		{"F?", "?"},             //
		{"F0", filterAll},       // back to everything
		{"FF", filterAnyStatus}, // the old switch: on
		{"FF", filterAll},       // … and off
		{"Fr", "R"},             //
		{"FF", filterAll},       // F F with a single status set clears it
	}
	for _, s := range steps {
		for _, k := range s.keys {
			pressIn(t, app, runeKey(string(k)))
		}
		if app.filelist.filter != s.want || app.dialog.Active() {
			t.Fatalf("after %q: filter %q (dialog open %v), want %q and the dialog closed", s.keys, app.filelist.filter, app.dialog.Active(), s.want)
		}
	}

	app.filelist.SetStatusFilter("M")
	pressIn(t, app, runeKey("F"))
	pressIn(t, app, tea.KeyMsg{Type: tea.KeyEsc})
	if app.filelist.filter != "M" || app.dialog.Active() {
		t.Errorf("esc: filter %q, dialog open %v; want M kept and the dialog closed", app.filelist.filter, app.dialog.Active())
	}

	// j and enter: the cursor starts on the filter that is set.
	pressIn(t, app, runeKey("F"))
	pressIn(t, app, runeKey("j"))
	pressIn(t, app, tea.KeyMsg{Type: tea.KeyEnter})
	if app.filelist.filter != "C" {
		t.Errorf("j then enter from M: filter %q, want the next row, C", app.filelist.filter)
	}
}

// The filter decides which rows the pane lists, and the header says
// which filter is set.
func TestSingleStatusFilterListsOnlyThatStatus(t *testing.T) {
	app := filterTestApp(t)
	app.filelist.viewMode = FileViewFlat
	app.updateFileListForDir(".")
	all := listedPaths(app)
	if !strings.Contains(all, "top.txt:") || !strings.Contains(all, "modified.txt:M") || !strings.Contains(all, "gone.txt:U") {
		t.Fatalf("fixture lists %q", all)
	}
	pressIn(t, app, runeKey("F"))
	pressIn(t, app, runeKey("u"))
	rows := ansi.Strip(app.filelist.View())
	if !strings.Contains(rows, "gone.txt") || strings.Contains(rows, "modified.txt") || strings.Contains(rows, "top.txt") {
		t.Errorf("with the filter on U the pane shows:\n%s", rows)
	}
	if !strings.Contains(rows, "filter:U") {
		t.Errorf("the header does not name the filter:\n%s", rows)
	}
}

// A click on a row of the dialog picks it. The click goes to where the
// row stands in the rendered screen.
func TestFilterDialogClick(t *testing.T) {
	app := filterTestApp(t)
	pressIn(t, app, runeKey("F"))
	screen := strings.Split(ansi.Strip(app.View()), "\n")
	x, y := -1, -1
	for i, line := range screen {
		if col := strings.Index(line, "only C"); col >= 0 {
			x, y = ansi.StringWidth(line[:col]), i
		}
	}
	if y < 0 {
		t.Fatalf("no row \"only C\" on screen:\n%s", strings.Join(screen, "\n"))
	}
	model, cmd := app.Update(tea.MouseMsg{X: x, Y: y, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	*app = model.(App)
	run(t, app, cmd)
	if app.filelist.filter != "C" || app.dialog.Active() {
		t.Errorf("click on the C row: filter %q, dialog open %v", app.filelist.filter, app.dialog.Active())
	}

	// A click beside the rows changes nothing and leaves the dialog open.
	pressIn(t, app, runeKey("F"))
	model, cmd = app.Update(tea.MouseMsg{X: 0, Y: 0, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	*app = model.(App)
	run(t, app, cmd)
	if app.filelist.filter != "C" || !app.dialog.Active() {
		t.Errorf("click outside: filter %q, dialog open %v; want C and the dialog still open", app.filelist.filter, app.dialog.Active())
	}
}

// A filter that matches nothing must say so: "No files" alone reads as
// an empty directory.
func TestEmptyListNamesTheFilter(t *testing.T) {
	app := filterTestApp(t)
	app.filelist.viewMode = FileViewFlat
	app.updateFileListForDir(".")
	app.filelist.SetStatusFilter("C")
	if view := ansi.Strip(app.filelist.View()); !strings.Contains(view, "No files match filter:C") || !strings.Contains(view, "F") {
		t.Errorf("empty list under a filter reads:\n%s", strings.TrimSpace(view))
	}
	app.filelist.SetStatusFilter(filterAll)
	app.filelist.SetFiles(".", nil, nil)
	if view := ansi.Strip(app.filelist.View()); !strings.Contains(view, "No files") || strings.Contains(view, "filter") {
		t.Errorf("empty directory without a filter reads:\n%s", strings.TrimSpace(view))
	}
}
