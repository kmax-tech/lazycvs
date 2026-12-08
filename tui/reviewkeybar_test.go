package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// During a review the first line of the key bar names only keys the
// review lets through: the tab keys are refused then and must not be
// offered, the search is free in the update review only.
func TestKeybarNavRowDuringAReview(t *testing.T) {
	navRow := func(app *App) string {
		app.width = 200
		return strings.SplitN(ansi.Strip(app.renderKeybar()), "\n", 2)[0]
	}
	app := newListingTestApp(t)
	app.activeTab = TabTree
	before := navRow(app)
	for _, want := range []string{"1:files", "4:history", "/:search", "j/k:nav", "q:quit"} {
		if !strings.Contains(before, want) {
			t.Fatalf("nav row without a review = %q, want %q in it", before, want)
		}
	}

	app.updateReview = updateReview{phase: reviewPreview, target: ".", entries: map[string]string{"top.txt": "U"}}
	during := navRow(app)
	for _, refused := range []string{"1:files", "2:fav", "3:marked", "4:history"} {
		if strings.Contains(during, refused) {
			t.Errorf("nav row during the update review = %q, names the refused %q", during, refused)
		}
	}
	for _, free := range []string{"/:search", "j/k:nav", "C-h/C-l:pane", "q:quit"} {
		if !strings.Contains(during, free) {
			t.Errorf("nav row during the update review = %q, lacks the free %q", during, free)
		}
	}

	app.updateReview = updateReview{}
	app.backups = backupReview{phase: backupsListed, dir: ".", overlay: &listOverlay{}}
	during = navRow(app)
	for _, refused := range []string{"1:files", "4:history", "/:search"} {
		if strings.Contains(during, refused) {
			t.Errorf("nav row during the backup review = %q, names the refused %q", during, refused)
		}
	}
	if !strings.Contains(during, "j/k:nav") || !strings.Contains(during, "q:quit") {
		t.Errorf("nav row during the backup review = %q, lacks the free keys", during)
	}
}
