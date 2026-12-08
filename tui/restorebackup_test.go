package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeFiles writes each path below root with the content given.
func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, rel)), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, rel), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
}

func fileContent(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		return "<" + err.Error() + ">"
	}
	return string(data)
}

func TestBackupPair(t *testing.T) {
	for _, in := range []string{"sub/a.txt", "sub/a.txt" + backupSuffix} {
		target, backup := backupPair(in)
		if target != "sub/a.txt" || backup != "sub/a.txt"+backupSuffix {
			t.Errorf("backupPair(%q) = %q, %q", in, target, backup)
		}
	}
}

// B on one file, from either half of the pair: the backup's content is
// back in the file and the backup is gone.
func TestRestoreFromBackupSingle(t *testing.T) {
	for _, cursor := range []string{"top.txt", "top.txt" + backupSuffix} {
		app := newListingTestApp(t)
		root := app.exec.WorkDir
		writeFiles(t, root, map[string]string{"top.txt": "new", "top.txt" + backupSuffix: "old"})
		app.restoreFromBackup(cursor)
		if got := fileContent(t, filepath.Join(root, "top.txt")); got != "old" {
			t.Errorf("cursor on %s: top.txt = %q, want the backup's content", cursor, got)
		}
		if _, err := os.Stat(filepath.Join(root, "top.txt"+backupSuffix)); err == nil {
			t.Errorf("cursor on %s: the backup is still there", cursor)
		}
		if !app.notificationOK {
			t.Errorf("cursor on %s: banner %q is a failure", cursor, app.notification)
		}
	}
}

// B on the marked set: a pair marked on both halves is restored once, a
// path without backup is counted, restored paths lose their marks.
func TestRestoreFromBackupBulk(t *testing.T) {
	app := newListingTestApp(t)
	root := app.exec.WorkDir
	writeFiles(t, root, map[string]string{"top.txt": "new", "top.txt" + backupSuffix: "old"})
	paths := []string{"top.txt", "top.txt" + backupSuffix, "sub/direct.txt"}
	for _, p := range paths {
		app.filelist.marked[p] = true
	}
	app.restoreFromBackupBulk(paths)
	if got := fileContent(t, filepath.Join(root, "top.txt")); got != "old" {
		t.Errorf("top.txt = %q, want the backup's content", got)
	}
	if !strings.Contains(app.notification, "Restored 1 (skipped 1 without backup)") {
		t.Errorf("banner = %q", app.notification)
	}
	if app.filelist.marked["top.txt"] || !app.filelist.marked["sub/direct.txt"] {
		t.Errorf("marks = %v, want only the path without a backup", app.filelist.marked)
	}
}

// B on a directory restores every backup below it; a directory that
// cannot be read is reported, not passed over in silence.
func TestRestoreBackupsInSubtreeReportsAnUnreadableDirectory(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads every directory")
	}
	app := newListingTestApp(t)
	root := app.exec.WorkDir
	writeFiles(t, root, map[string]string{
		"sub/direct.txt": "new", "sub/direct.txt" + backupSuffix: "old",
		"sub/locked/x.txt" + backupSuffix: "old",
	})
	locked := filepath.Join(root, "sub", "locked")
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0755) })

	app.restoreBackupsInSubtree("sub")

	if got := fileContent(t, filepath.Join(root, "sub/direct.txt")); got != "old" {
		t.Errorf("sub/direct.txt = %q, want the backup's content", got)
	}
	if !strings.Contains(app.notification, "Restored 1 backup(s) under sub") || !strings.Contains(app.notification, "could not be read") {
		t.Errorf("banner = %q, want the restore and the directory that could not be read", app.notification)
	}
	if app.cmdLog.UnreadErrors() != 1 {
		t.Errorf("unread console errors = %d, want 1 for sub/locked", app.cmdLog.UnreadErrors())
	}
}

// The two titles of the Marked tab's commit view count the same set:
// everything a commit takes (?, A, M, C, R). The right one counted M
// and C only, so a commit of new or removed files read "commit (0
// files)" beside "commit (2 of 2)".
func TestMarkedCommitTitlesCountTheSameSet(t *testing.T) {
	m := NewMarkedTabModel()
	m.files = []markedFile{{path: "new.txt", status: "?"}, {path: "gone.txt", status: "R"}, {path: "clean.txt", status: ""}}
	m.mode = MarkedCommit
	if left := m.viewCommitFiles(); !strings.Contains(left, "commit (2 of 3)") {
		t.Errorf("left title: %q", strings.SplitN(left, "\n", 2)[0])
	}
	if right := m.viewCommit(); !strings.Contains(right, "commit (2 files)") {
		t.Errorf("right title: %q", strings.SplitN(right, "\n", 2)[0])
	}
}

func TestIsRevertable(t *testing.T) {
	for status, want := range map[string]bool{"M": true, "C": true, "": false, "?": false, "A": false, "R": false, "U": false} {
		if isRevertable(status) != want {
			t.Errorf("isRevertable(%q) = %v, want %v", status, !want, want)
		}
	}
}

func TestParseCVSEntries(t *testing.T) {
	text := "/a.txt/1.4/Mon Dec  7 10:00:00 2026//\n/gone.txt/-1.2/dummy timestamp//\n/new.txt/0/dummy timestamp//\nD/sub////\nD\n\n/broken\nX/odd/1.1//\n"
	got := parseCVSEntries(text)
	want := []cvsEntry{
		{name: "a.txt", revision: "1.4"}, {name: "gone.txt", revision: "-1.2"}, {name: "new.txt", revision: "0"},
		{name: "sub", isDir: true}, {name: "broken"},
	}
	if len(got) != len(want) {
		t.Fatalf("parseCVSEntries = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("entry %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}
