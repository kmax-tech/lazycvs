package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Ignoring several marked files at once, with one .cvsignore that
// cannot be written (its directory is read-only): the failure is a
// console line and a banner, the file keeps its mark, and the file
// whose .cvsignore could be written is ignored and loses its mark.
func TestBulkIgnoreReportsAWriteFailure(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes into a read-only directory")
	}
	app := newListingTestApp(t)
	root := app.exec.WorkDir
	for _, f := range []string{"new.txt", "sub/new.txt"} {
		if err := os.WriteFile(filepath.Join(root, f), []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
		app.filelist.marked[f] = true
	}
	app.markedTab = NewMarkedTabModel()
	if err := os.Chmod(filepath.Join(root, "sub"), 0555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(filepath.Join(root, "sub"), 0755) })

	app.markedBulkIgnore([]string{"new.txt", "sub/new.txt"})

	if got, err := os.ReadFile(filepath.Join(root, ".cvsignore")); err != nil || string(got) != "new.txt\n" {
		t.Errorf(".cvsignore = %q, %v; want the one writable entry", got, err)
	}
	if app.filelist.marked["new.txt"] || !app.filelist.marked["sub/new.txt"] {
		t.Errorf("marks = %v, want only the file that was not ignored", app.filelist.marked)
	}
	if app.notificationOK || !strings.Contains(app.notification, "1 of 2") {
		t.Errorf("banner = %q (ok %v), want a failure naming 1 of 2 files", app.notification, app.notificationOK)
	}
	var failed []string
	for _, e := range app.cmdLog.All() {
		if !e.Success {
			failed = append(failed, e.Command)
		}
	}
	if len(failed) != 1 || !strings.Contains(failed[0], filepath.Join("sub", ".cvsignore")) {
		t.Errorf("failed console lines = %q, want one naming sub/.cvsignore", failed)
	}
	if app.cmdLog.UnreadErrors() != 1 {
		t.Errorf("unread errors = %d, want 1", app.cmdLog.UnreadErrors())
	}
}
