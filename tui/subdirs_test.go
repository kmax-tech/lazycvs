package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// lostFixture builds a working copy root with module "mod": sub/ is
// registered in the parent's Entries, lost/ is checked out but missing
// there, foreign/ carries another module's CVS/, plain/ has none.
func lostFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	write := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, path)), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, path), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write("CVS/Repository", "mod\n")
	write("CVS/Entries", "/top.txt/1.2/Mon Oct  5 11:53:44 2026//\nD/sub////\n")
	write("sub/CVS/Repository", "mod/sub\n")
	write("sub/CVS/Entries", "D\n")
	write("lost/CVS/Repository", "mod/lost\n")
	write("lost/CVS/Entries", "/a.txt/1.1/Mon Oct  5 11:53:44 2026//\nD\n")
	write("lost/deep/CVS/Repository", "mod/lost/deep\n")
	write("foreign/CVS/Repository", "othermodule/foreign\n")
	write("plain/readme.txt", "x")
	return root
}

func TestLostSubdir(t *testing.T) {
	root := lostFixture(t)
	for _, c := range []struct {
		dir  string
		want bool
	}{
		{"lost", true},      // checked out, missing in the parent's Entries
		{"lost/deep", true}, // the same one level down
		{"sub", false},      // registered
		{"foreign", false},  // another module's checkout: not ours to register
		{"plain", false},    // no CVS/ of its own
		{"absent", false},   // not on disk
		{".", false},        // the working copy has no parent to be lost from
	} {
		if got := lostSubdir(root, c.dir); got != c.want {
			t.Errorf("lostSubdir(%q) = %v, want %v", c.dir, got, c.want)
		}
	}
}

func TestRegisterSubdir(t *testing.T) {
	root := lostFixture(t)
	before, _ := os.ReadFile(filepath.Join(root, "CVS", "Entries"))
	if err := registerSubdir(root, "lost"); err != nil {
		t.Fatalf("registerSubdir: %v", err)
	}
	after, _ := os.ReadFile(filepath.Join(root, "CVS", "Entries"))
	want := string(before) + "D/lost////\n"
	if string(after) != want {
		t.Errorf("Entries after registering =\n%s\nwant\n%s", after, want)
	}
	if backup, _ := os.ReadFile(filepath.Join(root, "CVS", "Entries"+backupSuffix)); string(backup) != string(before) {
		t.Errorf("Entries%s = %q, want the previous content", backupSuffix, backup)
	}
	if lostSubdir(root, "lost") {
		t.Error("lost is still reported as lost after registering")
	}
	// Registering again changes nothing.
	if err := registerSubdir(root, "lost"); err != nil {
		t.Fatal(err)
	}
	if again, _ := os.ReadFile(filepath.Join(root, "CVS", "Entries")); string(again) != want {
		t.Errorf("registering twice changed Entries:\n%s", again)
	}
	// A parent whose Entries ends in the bare "D" line (no
	// subdirectories known) and lacks a final newline.
	if err := os.WriteFile(filepath.Join(root, "lost", "CVS", "Entries"), []byte("/a.txt/1.1/x//\nD"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := registerSubdir(root, "lost/deep"); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(root, "lost", "CVS", "Entries"))
	if !strings.HasSuffix(string(got), "\nD/deep////\n") || !strings.HasPrefix(string(got), "/a.txt/1.1/x//\n") {
		t.Errorf("Entries of lost after registering deep = %q", got)
	}
}

// u in a preview that lists a lost subdirectory registers it before
// the update runs: otherwise every update finds the directory's files
// "in the way" again, however often they are fetched (seen on a real
// checkout, 2026-12-07).
func TestUpdateFromPreviewRegistersLostSubdirs(t *testing.T) {
	app, _ := reviewTestApp(t)
	root := app.exec.WorkDir
	for path, content := range map[string]string{
		"CVS/Repository":     "mod\n",
		"CVS/Entries":        "/top.txt/1.1/x//\n",
		"sub/CVS/Repository": "mod/sub\n",
		"sub/CVS/Entries":    "/direct.txt/1.1/x//\nD/deep////\n",
	} {
		if err := os.WriteFile(filepath.Join(root, path), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	app.updateReview.entries = map[string]string{"top.txt": "U", "sub": "+"}
	if cmd := app.handleKey(runeKey("u")); cmd == nil {
		t.Fatal("u returned no command")
	}
	entries, _ := os.ReadFile(filepath.Join(root, "CVS", "Entries"))
	if !strings.Contains(string(entries), "D/sub////\n") {
		t.Errorf("after u the parent's Entries does not register sub:\n%s", entries)
	}
}
