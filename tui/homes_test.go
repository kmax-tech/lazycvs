package tui

import (
	"testing"

	"github.com/kmax-tech/lazycvs/config"
	"github.com/kmax-tech/lazycvs/cvs"
)

// Every consumer of the status follows a status change — the favorites'
// counts too. They were refreshed only by `s`; after an action or a
// directory scan they kept the old numbers (audit 2026-12-07, H5).
func TestStatusChangeReachesFavorites(t *testing.T) {
	app, _ := reviewTestApp(t)
	app.closeReview()
	app.favorites = FavoritesModel{favorites: []FavoriteEntry{{Config: config.FavoriteDir{Name: "sub", Path: "sub"}}}}
	app.statusMap = map[string]string{}
	app.applyStatuses(nil, []cvs.FileStatus{{Path: "sub/direct.txt", Status: "Locally Modified"}})
	if got := app.favorites.favorites[0].Counts.Modified; got != 1 {
		t.Errorf("favorite sub counts %d modified after applyStatuses, want 1", got)
	}
}

// cvs never ignores a file it tracks. The file list used to hide a
// checked-in, unchanged file whose name matches an ignore pattern,
// while the tree showed it (audit 2026-12-07, H6).
func TestTrackedFileIsNeverIgnored(t *testing.T) {
	patterns := []string{"core", "*.bak"}
	tracked := map[string]bool{"core": true}
	if _, ignored := resolveListingStatus("core", "", tracked, patterns); ignored {
		t.Error("a tracked, clean file named core is listed as ignored")
	}
	if status, ignored := resolveListingStatus("old.bak", "", tracked, patterns); status != "?" || !ignored {
		t.Errorf("an untracked old.bak: status %q ignored %v, want ? and ignored", status, ignored)
	}
	if !isIgnoredEntry("old.bak", false, patterns) || isIgnoredEntry("old.bak", true, patterns) || isIgnoredEntry("notes.txt", false, patterns) {
		t.Error("isIgnoredEntry: want untracked+matching only")
	}
}

// With the focus on the favorites list no file is selected: the list
// holds directories. The key bar and selectedFilePath used to name a
// file there that no key acted on (audit 2026-12-07, H4).
func TestNoFileSelectedOnTheFavoritesList(t *testing.T) {
	app, _ := reviewTestApp(t)
	app.closeReview()
	app.activeTab = TabFavorites
	app.updateFileListForDir(".")
	for c := 0; c < 10 && app.filelist.SelectedFile() == nil; c++ {
		app.filelist.cursor = c
	}
	if app.filelist.SelectedFile() == nil {
		t.Fatal("fixture: no file row in the file pane")
	}
	app.focus = PanelLeft
	if got := app.selectedFilePath(); got != "" {
		t.Errorf("selectedFilePath on the favorites list = %q, want none", got)
	}
	if ctx := app.keyContext(); ctx.isFile {
		t.Errorf("key bar context on the favorites list names a file (status %q)", ctx.status)
	}
	app.focus = PanelRight
	if app.selectedFilePath() == "" || !app.keyContext().isFile {
		t.Error("with the focus on the file pane the file must be selected")
	}
}

func TestDirPrefixAndPathUnder(t *testing.T) {
	for _, c := range []struct{ dir, want string }{{".", ""}, {"", ""}, {"sub", "sub/"}, {"sub/deep", "sub/deep/"}} {
		if got := dirPrefix(c.dir); got != c.want {
			t.Errorf("dirPrefix(%q) = %q, want %q", c.dir, got, c.want)
		}
	}
	for _, c := range []struct {
		dir, path string
		want      bool
	}{
		{".", "a.txt", true}, {"", "sub/a.txt", true},
		{"sub", "sub/a.txt", true}, {"sub", "sub/deep/a.txt", true},
		{"sub", "sub", false}, // the directory itself is not below itself
		{"sub", "subway/a.txt", false}, {"sub", "a.txt", false},
	} {
		if got := pathUnder(c.dir, c.path); got != c.want {
			t.Errorf("pathUnder(%q, %q) = %v, want %v", c.dir, c.path, got, c.want)
		}
	}
}
