package tui

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// backupTestApp is the listing fixture with the tree cursor on the
// directory sub/ and a backup copy in every place the deletion has to
// tell apart: two below sub/, one beside it, one in sub/CVS/.
func backupTestApp(t *testing.T) (app *App, below, elsewhere []string) {
	t.Helper()
	app = newListingTestApp(t)
	app.activeTab = TabTree
	app.focus = PanelLeft
	app.tree.workDir = app.exec.WorkDir
	app.tree.root = []*TreeNode{{Path: "sub", IsDir: true}}
	app.tree.rebuildFlat()

	below = []string{
		"sub/deep/modified.txt" + backupSuffix,
		"sub/direct.txt" + backupSuffix,
	}
	elsewhere = []string{
		"top.txt" + backupSuffix,
		"sub/CVS/Entries" + backupSuffix,
	}
	for _, p := range append(append([]string{}, below...), elsewhere...) {
		if err := os.WriteFile(filepath.Join(app.exec.WorkDir, p), []byte("before"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	return app, below, elsewhere
}

func pressKey(app *App, k string) tea.Cmd {
	return app.delegateKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)})
}

func exists(t *testing.T, app *App, path string) bool {
	t.Helper()
	_, err := os.Lstat(filepath.Join(app.exec.WorkDir, path))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return err == nil
}

// X on a directory asks first, naming the backups below that directory
// and how many they are; nothing is deleted before the answer. y then
// deletes exactly those: not the files they were copied from, not a
// backup beside the directory, nothing in a CVS/ directory.
func TestDeleteBackupsBelowDirectory(t *testing.T) {
	app, below, elsewhere := backupTestApp(t)

	pressKey(app, "X")
	if app.dialog.kind != DialogDeleteBackups {
		t.Fatalf("X on a directory with backups: dialog kind = %v, want the delete-backups question", app.dialog.kind)
	}
	if !reflect.DeepEqual(app.dialog.files, below) {
		t.Fatalf("the question lists %v, want %v", app.dialog.files, below)
	}
	app.dialog.SetSize(PanelDims{LeftW: 100, Height: 40})
	if view := app.dialog.viewDeleteBackups(); !strings.Contains(view, "2 backups") || !strings.Contains(view, "sub/") {
		t.Errorf("the question names neither the count nor the directory:\n%s", view)
	}
	for _, p := range below {
		if !exists(t, app, p) {
			t.Fatalf("%s was deleted before the question was answered", p)
		}
	}

	var cmd tea.Cmd
	app.dialog, cmd = app.dialog.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	if cmd == nil {
		t.Fatal("y in the question produced no command")
	}
	updated, _ := app.Update(cmd())
	after := updated.(App)

	for _, p := range below {
		if exists(t, app, p) {
			t.Errorf("%s is still there after y", p)
		}
	}
	for _, p := range append(elsewhere, "sub/direct.txt", "sub/deep/modified.txt", "top.txt") {
		if !exists(t, app, p) {
			t.Errorf("%s was deleted, and is not a backup below sub/", p)
		}
	}
	if !after.notificationOK || !strings.Contains(after.notification, "2 backups") {
		t.Errorf("result = %q (ok=%v), want a success naming 2 backups", after.notification, after.notificationOK)
	}
}

// n leaves every backup where it is.
func TestDeleteBackupsDeclined(t *testing.T) {
	app, below, _ := backupTestApp(t)
	pressKey(app, "X")
	var cmd tea.Cmd
	app.dialog, cmd = app.dialog.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	if cmd != nil || app.dialog.Active() {
		t.Fatalf("n: command %v, dialog still open = %v; want neither", cmd != nil, app.dialog.Active())
	}
	for _, p := range below {
		if !exists(t, app, p) {
			t.Errorf("%s was deleted although the question was answered with n", p)
		}
	}
}

// Without a backup below the directory there is nothing to ask: X says
// so and opens no question.
func TestDeleteBackupsWithNoneBelow(t *testing.T) {
	app, _, _ := backupTestApp(t)
	app.tree.root = []*TreeNode{{Path: "sub/deep", IsDir: true}}
	app.tree.rebuildFlat()
	if err := os.Remove(filepath.Join(app.exec.WorkDir, "sub/deep/modified.txt"+backupSuffix)); err != nil {
		t.Fatal(err)
	}

	pressKey(app, "X")
	if app.dialog.Active() {
		t.Fatal("X opened a question although no backup lies below sub/deep")
	}
	if !strings.Contains(app.notification, "No "+backupSuffix) || !strings.Contains(app.notification, "sub/deep") {
		t.Errorf("notification = %q, want it to say that sub/deep holds no backup", app.notification)
	}
}

// A backup that cannot be deleted is reported, not passed over: the
// result counts it and is not a success.
func TestDeleteBackupsReportsWhatItCouldNotDelete(t *testing.T) {
	app, below, _ := backupTestApp(t)
	pressKey(app, "X")
	// Gone between the question and the answer: os.Remove fails on it.
	if err := os.Remove(filepath.Join(app.exec.WorkDir, below[0])); err != nil {
		t.Fatal(err)
	}
	var cmd tea.Cmd
	app.dialog, cmd = app.dialog.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	updated, _ := app.Update(cmd())
	after := updated.(App)

	if exists(t, app, below[1]) {
		t.Errorf("%s is still there: one failure stopped the rest", below[1])
	}
	if after.notificationOK || !strings.Contains(after.notification, "1 failed") {
		t.Errorf("result = %q (ok=%v), want a failure naming 1 failed", after.notification, after.notificationOK)
	}
}
