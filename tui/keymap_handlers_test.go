package tui

import (
	"os"
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/key"
)

// D with files marked removes the marked set, wherever the cursor is —
// also on a directory row of the tree, where no file is selected. The
// key bar offered it there and nothing happened (issue 025, item 4).
func TestRemoveWithMarksOnADirectoryRow(t *testing.T) {
	app, _ := reviewTestApp(t)
	app.updateReview = updateReview{}
	app.focus = PanelLeft
	app.updateFileListForDir(".")
	if node := app.tree.SelectedNode(); node == nil || !node.IsDir {
		t.Fatalf("fixture: the tree cursor is on %v, want a directory", node)
	}
	app.filelist.marked["top.txt"] = true
	if ctx := app.keyContext(); !canRemove(ctx) {
		t.Fatal("fixture: the key bar does not offer D here")
	}

	app.handleKey(runeKey("D"))

	if !app.dialog.Active() || app.dialog.kind != DialogRemove {
		t.Errorf("D with a mark and the cursor on a directory: dialog active %v kind %d, want the remove dialog", app.dialog.Active(), app.dialog.kind)
	}
}

// The key bar offers a key in the tabs in which its handler acts. The
// tabs below are read from the handlers in app_keys.go (issue 025, item
// 14: seven keys worked in tabs whose bar did not show them).
func TestKeyTableCoversTheTabsTheHandlersAccept(t *testing.T) {
	ctxFor := func(tab Tab) keyContext {
		return keyContext{tab: tab, focus: PanelLeft, isFile: true, status: "?", marked: 2, markedRevertable: 1, markedUntracked: 1}
	}
	all := []Tab{TabTree, TabFavorites, TabMarked, TabHistory}
	cases := []struct {
		name    string
		binding key.Binding
		tabs    []Tab
	}{
		{"s", keys.Status, all},
		{"x", keys.ClearMarks, all},
		{"I", keys.HideIgnored, []Tab{TabTree, TabFavorites}},
		{"+", keys.FavAdd, []Tab{TabTree, TabFavorites}},
		{"a", keys.Add, []Tab{TabTree, TabFavorites, TabMarked}},
		{"D", keys.Remove, []Tab{TabTree, TabFavorites, TabMarked}},
		{"U", keys.ForceUpdate, []Tab{TabTree, TabFavorites, TabMarked}},
	}
	for _, c := range cases {
		for _, tab := range all {
			want := false
			for _, t := range c.tabs {
				want = want || t == tab
			}
			got := false
			for _, e := range keyRegistry {
				if e.group != groupConsole && sameKeys(e.binding, c.binding) && e.live(ctxFor(tab)) {
					got = true
				}
			}
			if got != want {
				t.Errorf("%s in tab %d: the key table has it live = %v, the handler acts = %v", c.name, tab, got, want)
			}
		}
	}
}

// The help says its list is all the keys. These acted and had no row
// (issue 025, items 15 and 18).
func TestHelpListsTheKeysThatHadNoRow(t *testing.T) {
	rows := map[string]string{}
	for _, section := range helpSectionOrder {
		for _, r := range helpRows(section) {
			rows[r[0]] += r[1] + "\n"
		}
	}
	for keyLabel, word := range map[string]string{
		"?":         "help",
		"S-tab":     "backwards",
		"PgUp/PgDn": "C-b/C-f",
		"esc":       "back to Files",
		"enter":     "commit message",
		"f/b/d/u":   "half page",
	} {
		if !strings.Contains(rows[keyLabel], word) {
			t.Errorf("help row %q = %q, want it to mention %q", keyLabel, rows[keyLabel], word)
		}
	}
}

// A notice closes with esc and q. p used to close it too, a leftover
// of the removed preview key (issue 025, item 17).
func TestNoticeDialogIgnoresP(t *testing.T) {
	d := NewDialogModel()
	d.width, d.height = 100, 40
	d.OpenNotice("a.txt", "text")
	d, _ = d.Update(runeKey("p"))
	if !d.Active() {
		t.Error("p closed the notice dialog")
	}
	d, _ = d.Update(runeKey("q"))
	if d.Active() {
		t.Error("q did not close the notice dialog")
	}
}

// Restoring a revision checks its path like every other action: a path
// outside the working copy is refused before cvs runs.
func TestRestoreRevisionRefusesAPathOutsideTheWorkingCopy(t *testing.T) {
	app, argsFile := reviewTestApp(t)
	msg := doRestoreRev(app.exec, "../outside.txt", "1.1")().(actionDoneMsg)
	if msg.err == nil {
		t.Error("restore of ../outside.txt returned no error")
	}
	if _, err := os.Stat(argsFile); err == nil {
		t.Error("cvs was run for a path outside the working copy")
	}
}
