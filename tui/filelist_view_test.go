package tui

import "testing"

// A review borrows the list's view and gives it back; what the user
// switched during the review does not survive, and neither a second
// lendView nor a returnView without a loan changes anything.
func TestFileListLendsAndReturnsItsView(t *testing.T) {
	m := NewFileListModel()
	m.viewMode, m.changedOnly = FileViewFlat, true
	view := func() listView { return listView{mode: m.viewMode, changedOnly: m.changedOnly} }
	own := view()

	m.returnView()
	if view() != own {
		t.Errorf("returnView without a loan: %+v, want the view untouched %+v", view(), own)
	}

	review := listView{mode: FileViewTree, changedOnly: false}
	m.lendView(review)
	if view() != review {
		t.Errorf("after lendView: %+v, want %+v", view(), review)
	}

	m.ToggleViewMode() // the user switches during the review
	switched := view()
	m.lendView(review) // the review goes on to its next phase
	if view() != switched {
		t.Errorf("second lendView: %+v, want the view left as switched %+v", view(), switched)
	}

	m.returnView()
	if view() != own {
		t.Errorf("after returnView: %+v, want the view from before the review %+v", view(), own)
	}
	m.lendView(review)
	m.returnView()
	if view() != own {
		t.Errorf("after a second loan: %+v, want %+v", view(), own)
	}
}
