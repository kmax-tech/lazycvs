package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kmax-tech/lazycvs/config"
	"github.com/kmax-tech/lazycvs/cvs"
)

// Every consumer of the status follows a status change — the favorites'
// counts too. They were refreshed only by `s`; after an action or a
// directory scan they kept the old numbers (audit 2026-12-07, H5).
func TestStatusChangeReachesFavorites(t *testing.T) {
	app, _ := reviewTestApp(t)
	app.closeUpdateReview()
	app.favorites = FavoritesModel{favorites: []FavoriteEntry{{Config: config.FavoriteDir{Name: "sub", Path: "sub"}}}}
	app.statusMap = map[string]string{}
	app.applyStatuses(nil, []cvs.FileStatus{{Path: "sub/direct.txt", Status: "Locally Modified"}})
	if got := app.favorites.favorites[0].Counts["M"]; got != 1 {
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
	app.closeUpdateReview()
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

// The in-the-way question must show its choices however many files are
// blocked. With 68 files in a 21-row panel the list pushed m/d/k below
// the edge of the screen (seen in conspectus, 2026-12-07).
func TestInTheWayDialogKeepsItsChoicesVisible(t *testing.T) {
	var files []string
	for i := 0; i < 68; i++ {
		files = append(files, fmt.Sprintf("bibliographies-by-field/a-rather-long-file-name-number-%02d-lit.bib", i))
	}
	for _, height := range []int{21, 30, 60} {
		d := NewDialogModel()
		d.width, d.height = 120, height
		d.OpenInTheWay(files)
		view := d.View()
		lines := strings.Split(view, "\n")
		if len(lines) > height {
			t.Errorf("height %d: the dialog is %d lines tall", height, len(lines))
		}
		for _, want := range []string{"68 local files", "move aside", "delete", "keep", "m/d/k"} {
			if !strings.Contains(view, want) {
				t.Errorf("height %d: the dialog does not show %q", height, want)
			}
		}
		if !strings.Contains(view, "more") {
			t.Errorf("height %d: 68 files listed without saying how many are left out", height)
		}
	}
	// A short list is shown whole, each file by its name.
	d := NewDialogModel()
	d.width, d.height = 120, 40
	d.OpenInTheWay([]string{"sub/a.txt", "sub/b.txt"})
	if view := d.View(); !strings.Contains(view, "sub/a.txt") || !strings.Contains(view, "sub/b.txt") || strings.Contains(view, "more") {
		t.Errorf("two files: want both named and nothing left out:\n%s", view)
	}
}

// An update that fetched what it could and was held back only by local
// files in the way has not failed: cvs exits 1 for it, and lazycvs
// answers with the in-the-way question. It used to count as a failed
// update — outside a review the question did not even open.
func TestUpdateHeldBackByFilesInTheWayIsNotAFailure(t *testing.T) {
	app := newListingTestApp(t)
	fake := filepath.Join(t.TempDir(), "cvs")
	script := "#!/bin/sh\necho 'U top.txt'\necho \"cvs update: move away 'sub/direct.txt'; it is in the way\" >&2\necho 'C sub/direct.txt'\nexit 1\n"
	if err := os.WriteFile(fake, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	app.exec.CVSBin = fake
	app.exec.Timeout = 10 * time.Second
	msg := updatePathsCmd(app.exec, []string{"."})().(updateDoneMsg)
	if len(msg.inTheWay) != 1 || msg.inTheWay[0] != "sub/direct.txt" {
		t.Fatalf("inTheWay = %v, want sub/direct.txt", msg.inTheWay)
	}
	if msg.err != nil {
		t.Errorf("update held back by a file in the way reported as failed: %v", msg.err)
	}

	// The same exit status without a blocked file stays a failure.
	plain := filepath.Join(t.TempDir(), "cvs")
	if err := os.WriteFile(plain, []byte("#!/bin/sh\necho 'cvs update: something else' >&2\nexit 1\n"), 0755); err != nil {
		t.Fatal(err)
	}
	app.exec.CVSBin = plain
	if msg := updatePathsCmd(app.exec, []string{"."})().(updateDoneMsg); msg.err == nil {
		t.Error("exit 1 without a blocked file reported no failure")
	}
}

// A force update of a directory fetches all its conflicted files with
// one cvs call, not one call per file: against a remote server each
// call costs about a second, and 68 files took over a minute (seen in
// conspectus, 2026-12-07).
func TestRevertDirFetchesConflictedFilesInOneCall(t *testing.T) {
	app := newListingTestApp(t)
	root := app.exec.WorkDir
	calls := filepath.Join(t.TempDir(), "calls")
	fake := filepath.Join(t.TempDir(), "cvs")
	// The first call is `update -C …` and names three conflicted files;
	// every later call succeeds silently.
	script := "#!/bin/sh\necho \"$@\" >> '" + calls + "'\n" +
		"case \"$*\" in *-C*) echo 'C sub/direct.txt'; echo 'C sub/deep/modified.txt'; echo 'C top.txt'; exit 1;; esac\nexit 0\n"
	if err := os.WriteFile(fake, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	app.exec.CVSBin = fake
	app.exec.Timeout = 10 * time.Second

	outcome, err := revertDir(app.exec, root, ".")
	if err != nil {
		t.Fatalf("revertDir: %v", err)
	}
	if len(outcome.conflictsReplaced) != 3 {
		t.Errorf("conflictsReplaced = %v, want the three files", outcome.conflictsReplaced)
	}
	got, _ := os.ReadFile(calls)
	lines := strings.Split(strings.TrimSpace(string(got)), "\n")
	if len(lines) != 2 {
		t.Fatalf("cvs ran %d times, want 2 (update -C, then one update for all conflicted files):\n%s", len(lines), got)
	}
	for _, f := range []string{"sub/direct.txt", "sub/deep/modified.txt", "top.txt"} {
		if !strings.Contains(lines[1], f) {
			t.Errorf("the second call %q does not fetch %s", lines[1], f)
		}
		if _, err := os.Stat(filepath.Join(root, f+backupSuffix)); err != nil {
			t.Errorf("no backup for %s: %v", f, err)
		}
	}
}

// While an update or force update runs, the review says for how long,
// and a tick keeps the console and that number moving; a force update
// of a directory started with the plain U key gets the same line.
func TestRunningReviewShowsProgress(t *testing.T) {
	start := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	r := updateReview{phase: reviewRunning, started: start}
	if got := r.barText("sub/", start.Add(12*time.Second)); got != "Updating sub/… 12 s" {
		t.Errorf("running bar = %q", got)
	}
	r.forced = true
	if got := r.barText("sub/", start.Add(75*time.Second)); got != "Fetching the server version of sub/… 75 s" {
		t.Errorf("forced running bar = %q", got)
	}

	app, _ := reviewTestApp(t)
	app.closeUpdateReview()
	if _, cmd := app.Update(reviewTickMsg{}); cmd != nil {
		t.Error("a tick without a running review schedules another tick")
	}
	model, _ := app.Update(forceUpdateMsg{paths: []string{"sub"}})
	running := model.(App)
	if running.updateReview.phase != reviewRunning || !running.updateReview.forced || running.updateReview.target != "sub" || running.updateReview.started.IsZero() {
		t.Fatalf("U on a directory, confirmed: review %+v, want it running, forced, on sub, with a start time", running.updateReview)
	}
	if _, cmd := running.Update(reviewTickMsg{}); cmd == nil {
		t.Error("a tick during a running review does not schedule the next one")
	}
	// A force update of files only is not a review.
	app2, _ := reviewTestApp(t)
	app2.closeUpdateReview()
	model, _ = app2.Update(forceUpdateMsg{paths: []string{"top.txt"}})
	if model.(App).updateReview.active() {
		t.Error("a force update of a single file opened a review")
	}
}
