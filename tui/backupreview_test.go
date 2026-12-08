package tui

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/kmax-tech/lazycvs/fs"
)

// The three backups below sub/ in backupTestApp, one of each kind a
// user has to tell apart.
const (
	identicalBackup = "sub/direct.txt" + backupSuffix        // same bytes as sub/direct.txt
	differingBackup = "sub/deep/modified.txt" + backupSuffix // other bytes than its original
	orphanBackup    = "sub/gone.txt" + backupSuffix          // no sub/gone.txt
)

// backupTestApp is the listing fixture with the tree cursor on the
// directory sub/, the three backups above below it, and two that a
// review of sub/ must not touch: one beside sub/, one in sub/CVS/.
func backupTestApp(t *testing.T) (app *App, elsewhere []string) {
	t.Helper()
	app = newListingTestApp(t)
	app.activeTab = TabTree
	app.focus = PanelLeft
	app.tree.workDir = app.exec.WorkDir
	app.tree.root = []*TreeNode{{Path: "sub", IsDir: true}}
	app.tree.rebuildFlat()
	// A terminal wide enough for the names: every banner recomputes the
	// pane sizes from these.
	app.width, app.height = 160, 40
	app.updateSizes()

	elsewhere = []string{"top.txt" + backupSuffix, "sub/CVS/Entries" + backupSuffix}
	content := map[string]string{
		identicalBackup: "x", // the fixture writes "x" into every file
		differingBackup: "before",
		orphanBackup:    "x",
		elsewhere[0]:    "x",
		elsewhere[1]:    "x",
	}
	for p, c := range content {
		if err := os.WriteFile(filepath.Join(app.exec.WorkDir, p), []byte(c), 0644); err != nil {
			t.Fatal(err)
		}
	}
	return app, elsewhere
}

// pressKey sends one key through the app's whole key chain.
func pressKey(app *App, k string) tea.Cmd {
	switch k {
	case "esc":
		return app.handleKey(tea.KeyMsg{Type: tea.KeyEsc})
	case " ":
		return app.handleKey(tea.KeyMsg{Type: tea.KeySpace, Runes: []rune(" ")})
	}
	return app.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)})
}

// openBackupReview presses X and lets the search come back.
func openBackupReview(t *testing.T, app *App) {
	t.Helper()
	cmd := pressKey(app, "X")
	if cmd == nil {
		t.Fatal("X started no search")
	}
	msg, ok := cmd().(backupsFoundMsg)
	if !ok {
		t.Fatal("X did not start the search for backups")
	}
	app.handleBackupsFound(msg)
}

// confirmDeletion presses D, answers the question with y and lets the
// deletion come back.
func confirmDeletion(t *testing.T, app *App) {
	t.Helper()
	pressKey(app, "D")
	if app.dialog.kind != DialogDeleteBackups {
		t.Fatalf("D opened dialog kind %v, want the delete-backups question", app.dialog.kind)
	}
	asked := pressKey(app, "y")
	if asked == nil {
		t.Fatal("y in the question produced no command")
	}
	if _, ok := asked().(deleteBackupsMsg); !ok {
		t.Fatal("y did not confirm the deletion")
	}
	running := app.deleteSelectedBackups()
	if running == nil {
		t.Fatal("the confirmed deletion started nothing")
	}
	app.handleBackupsDeleted(running().(backupsDeletedMsg))
}

func exists(t *testing.T, app *App, path string) bool {
	t.Helper()
	_, err := os.Lstat(filepath.Join(app.exec.WorkDir, path))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return err == nil
}

func backupRows(app *App) []string {
	var paths []string
	for _, r := range app.filelist.rows() {
		if r.file != nil {
			paths = append(paths, r.file.Path)
		}
	}
	sort.Strings(paths)
	return paths
}

// X lists the backups below the directory in the file pane, each with
// how it stands to its original, and selects only the identical one.
// Nothing is deleted, and the marks for commit are not touched.
func TestBackupReviewListsTheBackupsBelowTheDirectory(t *testing.T) {
	app, elsewhere := backupTestApp(t)
	app.filelist.marked["top.txt"] = true
	openBackupReview(t, app)

	if app.backups.phase != backupsListed {
		t.Fatalf("phase = %v, want the list open", app.backups.phase)
	}
	want := []string{differingBackup, identicalBackup, orphanBackup}
	if got := backupRows(app); !reflect.DeepEqual(got, want) {
		t.Fatalf("the file pane lists %v, want %v", got, want)
	}
	comparisons := map[string]fs.BackupComparison{}
	for _, c := range app.backups.copies {
		comparisons[c.Path] = c.Comparison
	}
	wantComparisons := map[string]fs.BackupComparison{
		identicalBackup: fs.BackupIdentical, differingBackup: fs.BackupDiffers, orphanBackup: fs.BackupOriginalMissing,
	}
	if !reflect.DeepEqual(comparisons, wantComparisons) {
		t.Errorf("comparisons = %v, want %v", comparisons, wantComparisons)
	}
	if sel := app.backups.overlay.selected; len(sel) != 1 || !sel[identicalBackup] {
		t.Errorf("selected = %v, want only the identical backup", sel)
	}

	view := ansi.Strip(app.filelist.View())
	for path, word := range map[string]string{"direct.txt": "identical", "modified.txt": "differs", "gone.txt": "no original"} {
		if row := rowWith(t, view, path); !strings.Contains(row, word) {
			t.Errorf("row of %s = %q, want the word %q", path, row, word)
		}
	}
	bar := app.backups.barText("sub")
	for _, part := range []string{"1 identical", "1 differing", "1 no original", "1 selected", "D:delete selected"} {
		if !strings.Contains(bar, part) {
			t.Errorf("key bar = %q, want it to say %q", bar, part)
		}
	}
	if app.filesTitleWord() != "Backups" {
		t.Errorf("title = %q, want Backups", app.filesTitleWord())
	}

	for _, p := range append(want, elsewhere...) {
		if !exists(t, app, p) {
			t.Errorf("%s was deleted by opening the list", p)
		}
	}
	if len(app.filelist.marked) != 1 || !app.filelist.marked["top.txt"] {
		t.Errorf("the marks for commit changed: %v", app.filelist.marked)
	}
}

// Only D deletes, and only after y: a second X, D answered with n, and
// every other key leave the backups where they are. After y exactly the
// selected backup is gone, the list shows the outcome, and esc gives
// the file pane back as it was.
func TestBackupReviewDeletesOnlyAfterDAndYes(t *testing.T) {
	app, elsewhere := backupTestApp(t)
	app.filelist.viewMode = FileViewFlat
	app.filelist.filter = filterAnyStatus
	openBackupReview(t, app)
	all := append([]string{identicalBackup, differingBackup, orphanBackup}, elsewhere...)
	stillAllThere := func(after string) {
		t.Helper()
		for _, p := range all {
			if !exists(t, app, p) {
				t.Fatalf("%s was deleted after %s", p, after)
			}
		}
	}

	pressKey(app, "X")
	if app.dialog.Active() || app.backups.phase != backupsListed {
		t.Fatalf("a second X: dialog open = %v, phase = %v; want neither a question nor a deletion", app.dialog.Active(), app.backups.phase)
	}
	stillAllThere("a second X")

	pressKey(app, "u") // an update must not run under an open list
	if app.backups.phase != backupsListed || app.updateReview.active() {
		t.Fatal("u was not refused during the backup review")
	}

	pressKey(app, "D")
	if view := app.dialog.viewDeleteBackups(); !strings.Contains(view, "1 backup ") || !strings.Contains(view, "for good") {
		t.Errorf("the question names neither the count nor that it is for good:\n%s", view)
	}
	stillAllThere("D, before the answer")
	if cmd := pressKey(app, "n"); cmd != nil || app.dialog.Active() {
		t.Fatal("n did not just close the question")
	}
	stillAllThere("D answered with n")

	confirmDeletion(t, app)
	if exists(t, app, identicalBackup) {
		t.Error("the selected backup is still there after y")
	}
	for _, p := range append([]string{differingBackup, orphanBackup, "sub/direct.txt"}, elsewhere...) {
		if !exists(t, app, p) {
			t.Errorf("%s was deleted, and was not selected", p)
		}
	}
	if app.backups.phase != backupsDone {
		t.Fatalf("phase = %v, want the result listed", app.backups.phase)
	}
	if got := backupRows(app); !reflect.DeepEqual(got, []string{identicalBackup}) {
		t.Errorf("the result lists %v, want the one backup that was asked for", got)
	}
	if row := rowWith(t, app.filelist.View(), "direct.txt"); !strings.Contains(row, "deleted") {
		t.Errorf("result row = %q, want it to say deleted", row)
	}
	if !app.notificationOK || !strings.Contains(app.notification, "1 deleted") {
		t.Errorf("banner = %q (ok=%v), want a success naming 1 deleted", app.notification, app.notificationOK)
	}

	pressKey(app, "esc")
	if app.backups.active() || app.filelist.overlay != nil {
		t.Error("esc did not close the review")
	}
	if app.filelist.viewMode != FileViewFlat || app.filelist.filter != filterAnyStatus {
		t.Errorf("view mode %v, filter %v after the review; want them as before (flat, on)", app.filelist.viewMode, app.filelist.filter)
	}
}

// Space selects a backup that was not preselected, and D then deletes
// it too: differing is a warning, not a lock.
func TestBackupReviewDeletesADifferingBackupTheUserSelected(t *testing.T) {
	app, _ := backupTestApp(t)
	openBackupReview(t, app)
	if !app.filelist.FocusOnFile(differingBackup) {
		t.Fatal("the differing backup is not in the list")
	}
	app.focus = PanelLeft
	pressKey(app, " ")
	if app.backups.overlay.selected[differingBackup] || len(app.filelist.marked) != 0 {
		t.Fatalf("Space with the focus on the tree selected %v and marked %v; want neither", app.backups.overlay.selected, app.filelist.marked)
	}
	app.focus = PanelRight
	pressKey(app, " ")
	if !app.backups.overlay.selected[differingBackup] {
		t.Fatal("Space did not select the backup under the cursor")
	}
	if len(app.filelist.marked) != 0 {
		t.Errorf("Space in the review marked files for commit: %v", app.filelist.marked)
	}

	pressKey(app, "D")
	if view := app.dialog.viewDeleteBackups(); !strings.Contains(view, "2 backups") || !strings.Contains(view, "1 of them not identical") {
		t.Errorf("the question does not say that one of the two selected backups is the only copy:\n%s", view)
	}
	pressKey(app, "n")

	confirmDeletion(t, app)
	if exists(t, app, differingBackup) || exists(t, app, identicalBackup) {
		t.Error("a selected backup is still there")
	}
	if !exists(t, app, orphanBackup) {
		t.Error("the backup without an original was deleted, and was not selected")
	}
}

// A backup that is no longer what the list showed is skipped, not
// deleted: here its original changed after the list was built, so
// "identical" is no longer true.
func TestBackupReviewSkipsABackupThatChangedSinceItWasListed(t *testing.T) {
	app, _ := backupTestApp(t)
	openBackupReview(t, app)
	if err := os.WriteFile(filepath.Join(app.exec.WorkDir, "sub/direct.txt"), []byte("y"), 0644); err != nil {
		t.Fatal(err)
	}

	confirmDeletion(t, app)
	if !exists(t, app, identicalBackup) {
		t.Fatal("the backup was deleted although its original had changed since the list")
	}
	if app.backups.outcomes[identicalBackup] != backupSkipped {
		t.Errorf("outcome = %q, want skipped", app.backups.outcomes[identicalBackup])
	}
	if app.notificationOK || !strings.Contains(app.notification, "1 skipped") {
		t.Errorf("banner = %q (ok=%v), want a warning naming 1 skipped", app.notification, app.notificationOK)
	}
	if bar := app.backups.barText("sub"); !strings.Contains(bar, "1 skipped (changed since listed)") {
		t.Errorf("key bar = %q, want it to say why the backup was skipped", bar)
	}
}

// A backup that cannot be deleted is listed as failed, and the others
// are still deleted.
func TestBackupReviewListsWhatItCouldNotDelete(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root deletes from any directory")
	}
	app, _ := backupTestApp(t)
	second := "sub/deep/also.txt"
	for _, p := range []string{second, second + backupSuffix} {
		if err := os.WriteFile(filepath.Join(app.exec.WorkDir, p), []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	openBackupReview(t, app)
	// Readable but not writable: the comparison works, the removal fails.
	deep := filepath.Join(app.exec.WorkDir, "sub/deep")
	if err := os.Chmod(deep, 0555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(deep, 0755) })

	confirmDeletion(t, app)
	if app.backups.outcomes[second+backupSuffix] != backupFailed || app.backups.outcomes[identicalBackup] != backupDeleted {
		t.Errorf("outcomes = %v, want %s failed and %s deleted", app.backups.outcomes, second+backupSuffix, identicalBackup)
	}
	if exists(t, app, identicalBackup) {
		t.Error("one failure stopped the rest")
	}
	if app.notificationOK || !strings.Contains(app.notification, "1 failed") {
		t.Errorf("banner = %q (ok=%v), want a warning naming 1 failed", app.notification, app.notificationOK)
	}
}

// A directory the search could not read makes the list say that it is
// incomplete, as long as it is on screen, and how many directories.
func TestBackupReviewSaysWhenTheSearchIsIncomplete(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every directory")
	}
	app, _ := backupTestApp(t)
	deep := filepath.Join(app.exec.WorkDir, "sub/deep")
	if err := os.Chmod(deep, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(deep, 0755) })
	openBackupReview(t, app)

	if got := app.backups.unreadable; !reflect.DeepEqual(got, []string{"sub/deep"}) {
		t.Fatalf("unreadable = %v, want [sub/deep]", got)
	}
	const warning = "Search incomplete: 1 folder could not be read"
	if bar := app.backups.barText("sub"); !strings.Contains(bar, warning) {
		t.Errorf("key bar = %q, want %q", bar, warning)
	}
	if !strings.Contains(app.notification, warning) || app.notificationOK {
		t.Errorf("banner = %q (ok=%v), want the warning", app.notification, app.notificationOK)
	}
	if title := app.filesTitleWord(); !strings.Contains(title, "incomplete") {
		t.Errorf("title = %q, want it to say the search is incomplete", title)
	}
}

// With no backup below the directory there is nothing to list: X says
// so and opens no review. If the search was incomplete, "none" is not
// a finding, and the banner says that instead.
func TestBackupReviewWithNoneBelow(t *testing.T) {
	app, _ := backupTestApp(t)
	for _, p := range []string{identicalBackup, differingBackup, orphanBackup} {
		if err := os.Remove(filepath.Join(app.exec.WorkDir, p)); err != nil {
			t.Fatal(err)
		}
	}
	openBackupReview(t, app)
	if app.backups.active() || app.filelist.overlay != nil {
		t.Fatal("a review is open although no backup lies below sub/")
	}
	if !strings.Contains(app.notification, "No "+backupSuffix) || !strings.Contains(app.notification, "sub") {
		t.Errorf("banner = %q, want it to say that sub holds no backup", app.notification)
	}

	if os.Geteuid() == 0 {
		return
	}
	deep := filepath.Join(app.exec.WorkDir, "sub/deep")
	if err := os.Chmod(deep, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(deep, 0755) })
	openBackupReview(t, app)
	if app.notificationOK || !strings.Contains(app.notification, "Search incomplete") {
		t.Errorf("banner = %q (ok=%v), want it to say the search was incomplete", app.notification, app.notificationOK)
	}
}

// < and > shift the names in the list, so the end of a long path can
// be read; never further left than the start.
func TestBackupReviewShiftsLongNames(t *testing.T) {
	app, _ := backupTestApp(t)
	openBackupReview(t, app)
	pressKey(app, ">")
	pressKey(app, ">")
	if app.filelist.overlay.shift != 2*backupNameShiftStep {
		t.Errorf("shift after > > = %d, want %d", app.filelist.overlay.shift, 2*backupNameShiftStep)
	}
	for range 5 {
		pressKey(app, "<")
	}
	if app.filelist.overlay.shift != 0 {
		t.Errorf("shift after more < than > = %d, want 0", app.filelist.overlay.shift)
	}
}
