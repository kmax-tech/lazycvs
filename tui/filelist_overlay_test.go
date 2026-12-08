package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/kmax-tech/lazycvs/cvs"
)

// overlayList is a file list of one top-level file and a subdirectory
// with two, none carrying a status, under an overlay that has a.txt
// selected and a note for two of the three.
func overlayList() FileListModel {
	m := NewFileListModel()
	m.viewMode = FileViewTree
	m.SetSize(PanelDims{RightW: 70, Height: 10})
	m.SetFiles(".", []cvs.FileEntry{{Path: "a.txt", Size: 10}}, []SubDirGroup{{
		Name: "sub", Path: "sub", Expanded: true,
		Files: []cvs.FileEntry{{Path: "sub/b.txt", Size: 10}, {Path: "sub/a-very-long-name-that-goes-on.txt", Size: 10}},
	}})
	m.subDirs[0].Expanded = true
	m.marked["sub/b.txt"] = true // a mark for commit, from before the review
	m.overlay = &listOverlay{
		selected: map[string]bool{"a.txt": true},
		notes:    map[string]string{"a.txt": "identical", "sub/b.txt": "differs"},
	}
	return m
}

func rowWith(t *testing.T, view, name string) string {
	t.Helper()
	for _, line := range strings.Split(ansi.Strip(view), "\n") {
		if strings.Contains(line, name) {
			return line
		}
	}
	t.Fatalf("no row with %q in:\n%s", name, ansi.Strip(view))
	return ""
}

func press(m FileListModel, k string) FileListModel {
	msg := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
	if k == " " {
		msg = tea.KeyMsg{Type: tea.KeySpace, Runes: []rune(" ")}
	}
	m, _ = m.Update(msg)
	return m
}

// Under an overlay the rows show the review's selection and its word
// per file; the marks for commit are neither shown nor counted.
func TestOverlayShowsSelectionAndNotes(t *testing.T) {
	view := overlayList().View()
	if row := rowWith(t, view, "a.txt"); !strings.Contains(row, "*") || !strings.Contains(row, "identical") {
		t.Errorf("selected file with a note: %q, want * and the note", row)
	}
	if row := rowWith(t, view, "b.txt"); strings.Contains(row, "*") || !strings.Contains(row, "differs") {
		t.Errorf("file marked for commit but not selected: %q, want no * and the note", row)
	}
	if head := rowWith(t, view, "./"); !strings.Contains(head, "1 selected") || strings.Contains(head, "marked") {
		t.Errorf("header = %q, want it to count the selection, not the marks", head)
	}
}

// Space toggles the selection and leaves the marks for commit alone; on
// a directory header it takes every file of the directory, with or
// without a status.
func TestOverlaySpaceTogglesTheSelection(t *testing.T) {
	m := overlayList()
	m.cursor = 1 // a.txt
	m = press(m, " ")
	if m.overlay.selected["a.txt"] {
		t.Error("Space on a selected file left it selected")
	}
	m.cursor = 2 // header of sub/
	m = press(m, " ")
	if !m.overlay.selected["sub/b.txt"] || !m.overlay.selected["sub/a-very-long-name-that-goes-on.txt"] {
		t.Errorf("Space on the header of sub/ selected %v, want both files below it", m.overlay.selected)
	}
	m.cursor = 0 // main header: everything
	m = press(m, " ")
	if len(m.overlay.selected) != 3 {
		t.Errorf("Space on the main header selected %v, want all three files", m.overlay.selected)
	}
	m = press(m, " ")
	if len(m.overlay.selected) != 0 {
		t.Errorf("Space again left %v selected, want none", m.overlay.selected)
	}
	if len(m.marked) != 1 || !m.marked["sub/b.txt"] {
		t.Errorf("the marks for commit changed: %v", m.marked)
	}
}

// Without an overlay Space on a header still takes only the files that
// carry a status.
func TestSpaceOnHeaderWithoutOverlaySkipsCleanFiles(t *testing.T) {
	m := overlayList()
	m.overlay = nil
	m.marked = map[string]bool{}
	m.files[0].Status = "M"
	m.cursor = 0
	m = press(m, " ")
	if len(m.marked) != 1 || !m.marked["a.txt"] {
		t.Errorf("marked = %v, want only the modified a.txt", m.marked)
	}
}

// A name longer than its column is cut at the right; shifting brings
// its end into view.
func TestOverlayShiftShowsTheEndOfALongName(t *testing.T) {
	m := overlayList()
	m.SetSize(PanelDims{RightW: 50, Height: 10})
	if strings.Contains(ansi.Strip(m.View()), "goes-on.txt") {
		t.Fatal("the long name fits: the test needs a narrower list")
	}
	m.overlay.shift = 16
	if row := rowWith(t, m.View(), "goes-on.txt"); !strings.Contains(row, "…") {
		t.Errorf("shifted row = %q, want the cut marked with …", row)
	}
}
