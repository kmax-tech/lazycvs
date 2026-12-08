package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func TestFindWorkingCopy(t *testing.T) {
	tmp := t.TempDir()
	// Layout:
	//   tmp/                        (no CVS)
	//     repo/                     (has CVS)
	//       CVS/Root
	//       sub/                    (no CVS — new dir)
	//         deeper/               (no CVS)
	//     elsewhere/                (no CVS)
	mustMk := func(rel string) string {
		p := filepath.Join(tmp, rel)
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	repo := mustMk("repo")
	mustMk("repo/CVS")
	if err := os.WriteFile(filepath.Join(repo, "CVS", "Root"), []byte(":local:/srv/cvsroot"), 0o644); err != nil {
		t.Fatal(err)
	}
	sub := mustMk("repo/sub")
	deeper := mustMk("repo/sub/deeper")
	elsewhere := mustMk("elsewhere")

	for _, tc := range []struct {
		name     string
		start    string
		wantRoot string
		wantRel  string
		wantOK   bool
	}{
		{"sub dir under repo finds repo", sub, repo, "sub", true},
		{"two levels deep also finds repo", deeper, repo, "sub/deeper", true},
		{"repo itself returns root with empty rel", repo, repo, "", true},
		{"dir outside any working copy returns false", elsewhere, "", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gotRoot, gotRel, gotOK := findWorkingCopy(tc.start)
			if gotOK != tc.wantOK || gotRoot != tc.wantRoot || gotRel != tc.wantRel {
				t.Errorf("findWorkingCopy(%q)\n  got  (%q, %q, %v)\n  want (%q, %q, %v)",
					tc.start, gotRoot, gotRel, gotOK, tc.wantRoot, tc.wantRel, tc.wantOK)
			}
		})
	}
}

// A file argument keeps its name for the selection: `lazycvs dir/f.txt`
// opens the working copy on dir and lands on f.txt. resolvePath alone
// drops the name, so the README's "landing on the file" never happened.
func TestFileArgument(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "f.txt")
	if err := os.WriteFile(file, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ path, want string }{
		{file, "f.txt"},
		{dir, ""},                          // a directory names no file
		{filepath.Join(dir, "absent"), ""}, // nothing there: no file to select
	} {
		if got := fileArgument(c.path); got != c.want {
			t.Errorf("fileArgument(%q) = %q, want %q", c.path, got, c.want)
		}
	}
	if got := selectionPath("", "f.txt"); got != "f.txt" {
		t.Errorf("selectionPath in the root = %q, want f.txt", got)
	}
	if got := selectionPath("sub/deep", "f.txt"); got != "sub/deep/f.txt" {
		t.Errorf("selectionPath below the root = %q", got)
	}
	if got := selectionPath("sub", ""); got != "sub" {
		t.Errorf("selectionPath without a file = %q, want the directory", got)
	}
}

// clean-backups removes lazycvs's own backup files always and cvs's
// copies of overwritten files only with -cvs-copies. It leaves alone what
// merely looks similar, and everything below a CVS/ directory.
func TestCleanBackups(t *testing.T) {
	// name → whether it is removed without -cvs / with -cvs.
	files := map[string][2]bool{
		"notes.txt":                  {false, false},
		"notes.txt.lazycvs-backup":   {true, true},
		"sub/img.jpg.lazycvs-backup": {true, true},
		".#notes.txt.1.4":            {false, true},
		"sub/.#f.txt.1.1.1.1":        {false, true},
		".#notes.txt":                {false, false}, // no revision
		".#notes.txt.orig":           {false, false}, // no revision
		// Not told apart from the copy of a file "v2" at a one-number
		// revision; cvs has no such revisions, so two numbers are asked.
		".#v2.1":                        {false, false},
		"CVS/.#Entries.1.2":             {false, false},
		"CVS/Entries.lazycvs-backup":    {false, false},
		"sub/CVS/x.txt.lazycvs-backup":  {false, false},
		"notes.txt.lazycvs-backup.keep": {false, false},
	}
	for i, cvsCopies := range []bool{false, true} {
		for _, dryRun := range []bool{true, false} {
			root := t.TempDir()
			for name := range files {
				p := filepath.Join(root, name)
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			// What Emacs leaves next to a file being edited.
			lock := filepath.Join(root, ".#lock.txt.1.2")
			if err := os.Symlink("user@host.1234", lock); err != nil {
				t.Fatal(err)
			}

			// lazycvs's own backup goes by its suffix whatever it is —
			// here a symbolic link. It is counted on top of the table.
			linked := filepath.Join(root, "linked.lazycvs-backup")
			if err := os.Symlink("notes.txt", linked); err != nil {
				t.Fatal(err)
			}

			var out, errOut bytes.Buffer
			count, unreadable, err := cleanBackups(root, cvsCopies, dryRun, &out, &errOut)
			count-- // linked.lazycvs-backup
			if _, statErr := os.Lstat(linked); (statErr != nil) == dryRun {
				t.Errorf("cvs=%v dryRun=%v: linked.lazycvs-backup still there = %v, want %v", cvsCopies, dryRun, statErr == nil, dryRun)
			}
			if err != nil || unreadable != 0 || errOut.Len() > 0 {
				t.Fatalf("cleanBackups(cvs=%v, dryRun=%v): %v %s", cvsCopies, dryRun, err, errOut.String())
			}
			var wantGone, gone, listed []string
			for name, removed := range files {
				if removed[i] {
					wantGone = append(wantGone, name)
				}
				if _, statErr := os.Lstat(filepath.Join(root, name)); statErr != nil {
					gone = append(gone, name)
				}
				if strings.Contains(out.String(), filepath.Join(root, name)+"\n") {
					listed = append(listed, name)
				}
			}
			sort.Strings(wantGone)
			sort.Strings(gone)
			sort.Strings(listed)
			want := strings.Join(wantGone, " ")
			if count != len(wantGone) {
				t.Errorf("cvs=%v dryRun=%v: count = %d, want %d", cvsCopies, dryRun, count, len(wantGone))
			}
			if got := strings.Join(listed, " "); got != want {
				t.Errorf("cvs=%v dryRun=%v: printed %q, want %q", cvsCopies, dryRun, got, want)
			}
			wantRemoved := want
			if dryRun {
				wantRemoved = ""
			}
			if got := strings.Join(gone, " "); got != wantRemoved {
				t.Errorf("cvs=%v dryRun=%v: removed %q, want %q", cvsCopies, dryRun, got, wantRemoved)
			}
			if _, statErr := os.Lstat(lock); statErr != nil {
				t.Errorf("cvs=%v dryRun=%v: the symbolic link .#lock.txt.1.2 was removed", cvsCopies, dryRun)
			}
		}
	}
}

// The dry run says, before each path, how the backup compares to the
// file it was copied from: only "identical" is safe to delete unseen.
func TestCleanBackupsDryRunSaysHowEachBackupCompares(t *testing.T) {
	root := t.TempDir()
	for name, content := range map[string]string{
		"same.txt": "x", "same.txt.lazycvs-backup": "x",
		"changed.txt": "new", "changed.txt.lazycvs-backup": "old",
		"gone.txt.lazycvs-backup": "x",
		".#same.txt.1.4":          "x",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var out, errOut bytes.Buffer
	if _, _, err := cleanBackups(root, true, true, &out, &errOut); err != nil || errOut.Len() > 0 {
		t.Fatalf("dry run: %v %s", err, errOut.String())
	}
	for name, word := range map[string]string{
		"same.txt.lazycvs-backup": "identical", "changed.txt.lazycvs-backup": "differs",
		"gone.txt.lazycvs-backup": "no original", ".#same.txt.1.4": "cvs copy",
	} {
		want := fmt.Sprintf("%-11s  %s\n", word, filepath.Join(root, name))
		if !strings.Contains(out.String(), want) {
			t.Errorf("dry run lacks the line %q in:\n%s", want, out.String())
		}
	}
}

// clean-backups names a directory it cannot read and counts it: the
// caller turns that into exit status 1, because backups may be left.
func TestCleanBackupsNamesUnreadableDirectories(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every directory")
	}
	root := t.TempDir()
	locked := filepath.Join(root, "locked")
	if err := os.MkdirAll(locked, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{filepath.Join(root, "a.txt.lazycvs-backup"), filepath.Join(locked, "b.txt.lazycvs-backup")} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o755) })

	var out, errOut bytes.Buffer
	count, unreadable, err := cleanBackups(root, false, false, &out, &errOut)
	if err != nil {
		t.Fatal(err)
	}
	if count != 1 || unreadable != 1 {
		t.Errorf("removed %d, unreadable %d; want 1 and 1", count, unreadable)
	}
	if !strings.Contains(errOut.String(), "cannot read "+locked) {
		t.Errorf("stderr does not name the directory it could not read: %q", errOut.String())
	}
}

// Flags of clean-backups go before the path. A flag after it would be
// read as a second path and ignored — for -n, a dry run that deletes
// (issue 074) — so more than one path is refused.
func TestParseCleanBackupsArgs(t *testing.T) {
	for _, c := range []struct {
		args          []string
		root          string
		cvsCopies     bool
		dryRun        bool
		wantErrNaming string // "" = no error
	}{
		{args: nil, root: "."},
		{args: []string{"-n"}, root: ".", dryRun: true},
		{args: []string{"some/dir"}, root: "some/dir"},
		{args: []string{"-n", "-cvs-copies", "some/dir"}, root: "some/dir", cvsCopies: true, dryRun: true},
		{args: []string{"-cvs-copies", "some/dir"}, root: "some/dir", cvsCopies: true},
		{args: []string{"some/dir", "-n"}, wantErrNaming: `["-n"] after "some/dir"`},
		{args: []string{"some/dir", "-cvs-copies"}, wantErrNaming: `["-cvs-copies"] after "some/dir"`},
		{args: []string{"-n", "one", "two"}, wantErrNaming: `["two"] after "one"`},
		{args: []string{"-no-such-flag"}, wantErrNaming: "no-such-flag"},
	} {
		var messages bytes.Buffer
		root, cvsCopies, dryRun, err := parseCleanBackupsArgs(c.args, &messages)
		if c.wantErrNaming != "" {
			if err == nil || !strings.Contains(err.Error(), c.wantErrNaming) {
				t.Errorf("%q: error = %v, want one naming %s", c.args, err, c.wantErrNaming)
			}
			// The caller prints nothing: the error is in messages, once.
			if n := strings.Count(messages.String(), c.wantErrNaming); n != 1 {
				t.Errorf("%q: messages name the error %d times, want once:\n%s", c.args, n, messages.String())
			}
			continue
		}
		if messages.Len() > 0 {
			t.Errorf("%q: messages = %q, want none", c.args, messages.String())
		}
		if err != nil {
			t.Errorf("%q: %v", c.args, err)
			continue
		}
		if root != c.root || cvsCopies != c.cvsCopies || dryRun != c.dryRun {
			t.Errorf("%q: root %q, cvsCopies %v, dryRun %v; want %q, %v, %v", c.args, root, cvsCopies, dryRun, c.root, c.cvsCopies, c.dryRun)
		}
	}
}
