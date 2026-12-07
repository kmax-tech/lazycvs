package tui

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kmax-tech/lazycvs/cvs"
)

func TestEntriesMarkRemoved(t *testing.T) {
	entries := "/kept.txt/1.2/Wed Oct  7 15:52:58 2026//\n" +
		"/gone.xlsx/-1.3/Wed Oct  7 15:52:58 2026/-kb/\n" +
		"D/sub////\n" +
		"D\n"
	cases := []struct {
		name string
		want bool
	}{
		{"kept.txt", false},
		{"gone.xlsx", true},
		{"sub", false},    // directory line, never "removed"
		{"absent", false}, // not in Entries at all
		{"gone", false},   // prefix of a removed name must not match
	}
	for _, c := range cases {
		if got := entriesMarkRemoved(entries, c.name); got != c.want {
			t.Errorf("entriesMarkRemoved(%q) = %v, want %v", c.name, got, c.want)
		}
	}
}

// TestRevertOneUndoesRemove drives revertOne against a real local CVS
// repository for the two shapes of a scheduled removal: R (server
// unchanged — `update -C` used to exit 0 and leave it removed) and C
// (server moved on — `update` used to fail with "removed `f' was
// modified by second party"). Both must end with the server's current
// content back on disk and nothing pending.
func TestRevertOneUndoesRemove(t *testing.T) {
	inBothAccessModes(t, func(t *testing.T, access string) {
		cvsBin, repo, root, run, write := cvsSandbox(t, access)

		run(root, "init")
		imp := filepath.Join(root, "imp")
		if err := os.Mkdir(imp, 0755); err != nil {
			t.Fatal(err)
		}
		write(filepath.Join(imp, "r.txt"), "r1\n")
		write(filepath.Join(imp, "c.txt"), "c1\n")
		run(imp, "import", "-m", "init", "mod", "vendor", "start")
		run(root, "checkout", "-d", "wc", "mod")
		run(root, "checkout", "-d", "other", "mod")

		// Second party moves c.txt on; r.txt stays at the imported revision.
		write(filepath.Join(root, "other", "c.txt"), "c1\nc2\n")
		run(filepath.Join(root, "other"), "commit", "-m", "second party", "c.txt")

		wc := filepath.Join(root, "wc")
		for _, f := range []string{"r.txt", "c.txt"} {
			if err := os.Remove(filepath.Join(wc, f)); err != nil {
				t.Fatal(err)
			}
			run(wc, "remove", f)
		}

		ex := cvs.NewCVSExecutor(wc, cvsBin, 30*time.Second, cvs.NewCommandLog(50))
		for _, c := range []struct{ path, status, want string }{
			{"r.txt", "R", "r1\n"},
			{"c.txt", "C", "c1\nc2\n"},
		} {
			if _, err := revertOne(ex, wc, c.path, c.status); err != nil {
				t.Fatalf("revertOne(%s, %s): %v", c.path, c.status, err)
			}
			got, err := os.ReadFile(filepath.Join(wc, c.path))
			if err != nil {
				t.Fatalf("%s not back on disk: %v", c.path, err)
			}
			if string(got) != c.want {
				t.Errorf("%s content = %q, want %q", c.path, got, c.want)
			}
			removed, err := entryRemoved(wc, c.path)
			if err != nil {
				t.Fatal(err)
			}
			if removed {
				t.Errorf("%s still scheduled for removal after revert", c.path)
			}
		}

		cmd := exec.Command(cvsBin, "-d", access+repo, "-n", "-q", "update")
		cmd.Dir = wc
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("cvs -n update: %v\n%s", err, out)
		}
		if len(out) != 0 {
			t.Errorf("working copy not clean after revert:\n%s", out)
		}
	})
}

// cvsSandbox gives a test a real CVS repository in a temp dir: the cvs
// binary, the repository path, the temp root, and two helpers — `run`
// (cvs -Q -d <access><repo> <args> in dir, fatal on failure) and
// `write` (a file with content, fatal on failure). The repository is not
// initialised yet — the test runs `init` and `import` itself.
//
// access is how every command and the working copies checked out here
// reach the repository: "" for the path itself, ":fork:" for cvs's
// client/server protocol with the server started on this machine — the
// protocol a remote server speaks, without the network. A test's own
// cvs calls use access+repo as their -d. Skips under -short and when
// cvs is not installed.
func cvsSandbox(t *testing.T, access string) (cvsBin, repo, root string, run func(dir string, args ...string), write func(path, content string)) {
	t.Helper()
	if testing.Short() {
		// The fast stage (`make check-fast`, the pre-commit hook): a
		// real repository per test costs seconds. `make check` runs them.
		t.Skip("needs a real cvs repository; skipped with -short")
	}
	cvsBin, err := exec.LookPath("cvs")
	if err != nil {
		t.Skip("cvs binary not installed")
	}
	root = t.TempDir()
	repo = filepath.Join(root, "repo")
	run = func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command(cvsBin, append([]string{"-Q", "-d", access + repo}, args...)...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("cvs %v: %v\n%s", args, err, out)
		}
	}
	write = func(path, content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	return cvsBin, repo, root, run, write
}

// repositoryAccess names the ways a test with a real repository reaches
// it (see cvsSandbox).
var repositoryAccess = map[string]string{"local path": "", "client/server": ":fork:"}

// inBothAccessModes runs body once per entry of repositoryAccess, as a
// subtest named after it.
func inBothAccessModes(t *testing.T, body func(t *testing.T, access string)) {
	for name, access := range repositoryAccess {
		t.Run(name, func(t *testing.T) { body(t, access) })
	}
}

// TestRevertOneDirectoryReplacesConflictedFiles: force update on a
// directory must end with the server's content in every file below it.
// `cvs update -C <dir>` alone does not get there: a file an earlier
// update left with conflict markers is answered `C` again and stays
// (exit 1). The markers version must survive as <file>.lazycvs-backup,
// a locally modified file is overwritten by -C itself, and a directory
// that exists only on the server comes along (-d).
func TestRevertOneDirectoryReplacesConflictedFiles(t *testing.T) {
	inBothAccessModes(t, func(t *testing.T, access string) {
		cvsBin, repo, root, run, write := cvsSandbox(t, access)

		run(root, "init")
		imp := filepath.Join(root, "imp")
		if err := os.MkdirAll(filepath.Join(imp, "sub"), 0755); err != nil {
			t.Fatal(err)
		}
		write(filepath.Join(imp, "sub", "conflict.txt"), "one\ntwo\nthree\n")
		write(filepath.Join(imp, "sub", "modified.txt"), "m1\n")
		run(imp, "import", "-m", "init", "mod", "vendor", "start")
		run(root, "checkout", "-d", "wc", "mod")
		run(root, "checkout", "-d", "other", "mod")

		// Second party changes conflict.txt and adds a directory.
		other := filepath.Join(root, "other")
		write(filepath.Join(other, "sub", "conflict.txt"), "one\nTWO-server\nthree\n")
		run(other, "commit", "-m", "second party", "sub/conflict.txt")
		if err := os.Mkdir(filepath.Join(other, "sub", "newdir"), 0755); err != nil {
			t.Fatal(err)
		}
		write(filepath.Join(other, "sub", "newdir", "n.txt"), "n1\n")
		run(other, "add", "sub/newdir")
		run(other, "add", "sub/newdir/n.txt")
		run(other, "commit", "-m", "new dir", "sub/newdir/n.txt")

		// Local edits; a plain update then leaves conflict.txt with markers.
		wc := filepath.Join(root, "wc")
		write(filepath.Join(wc, "sub", "conflict.txt"), "one\nTWO-local\nthree\n")
		write(filepath.Join(wc, "sub", "modified.txt"), "local edit\n")
		run(wc, "update", "sub/conflict.txt")
		withMarkers, err := os.ReadFile(filepath.Join(wc, "sub", "conflict.txt"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(withMarkers), "<<<<<<<") {
			t.Fatalf("setup: conflict.txt has no conflict markers:\n%s", withMarkers)
		}

		ex := cvs.NewCVSExecutor(wc, cvsBin, 30*time.Second, cvs.NewCommandLog(50))
		outcome, err := revertOne(ex, wc, "sub", "")
		if err != nil {
			t.Fatalf("revertOne(sub): %v", err)
		}
		if !outcome.directory {
			t.Error("outcome.directory = false for a directory revert")
		}
		if got := strings.Join(outcome.fetched, " "); got != "sub/modified.txt sub/newdir/n.txt" {
			t.Errorf("outcome.fetched = %q, want modified.txt and newdir/n.txt", got)
		}
		if got := strings.Join(outcome.conflictsReplaced, " "); got != "sub/conflict.txt" {
			t.Errorf("outcome.conflictsReplaced = %q, want conflict.txt", got)
		}

		for path, want := range map[string]string{
			"sub/conflict.txt":                withMarkersGone,
			"sub/modified.txt":                "m1\n",
			"sub/newdir/n.txt":                "n1\n",
			"sub/conflict.txt" + backupSuffix: string(withMarkers),
		} {
			got, err := os.ReadFile(filepath.Join(wc, path))
			if err != nil {
				t.Errorf("%s: %v", path, err)
				continue
			}
			if string(got) != want {
				t.Errorf("%s content = %q, want %q", path, got, want)
			}
		}

		cmd := exec.Command(cvsBin, "-d", access+repo, "-n", "-q", "update")
		cmd.Dir = wc
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("cvs -n update: %v\n%s", err, out)
		}
		// What may remain: unknown files — our backup and the copy cvs -C
		// keeps of modified.txt (.#modified.txt.<rev> is ignored by cvs).
		if strings.TrimSpace(string(out)) != "? sub/conflict.txt"+backupSuffix {
			t.Errorf("working copy not at the server state after revert:\n%s", out)
		}
	})
}

// withMarkersGone is the server's conflict.txt in
// TestRevertOneDirectoryReplacesConflictedFiles.
const withMarkersGone = "one\nTWO-server\nthree\n"

// TestRevertOneDirectoryReportsAbortedCvs: cvs exits 1 both for "a file
// is in conflict" and for "could not reach the repository"; only the
// first is a result. A directory revert against a repository that is
// gone must return an error instead of reporting success.
func TestRevertOneDirectoryReportsAbortedCvs(t *testing.T) {
	inBothAccessModes(t, func(t *testing.T, access string) {
		cvsBin, repo, root, run, write := cvsSandbox(t, access)

		run(root, "init")
		imp := filepath.Join(root, "imp")
		if err := os.MkdirAll(filepath.Join(imp, "sub"), 0755); err != nil {
			t.Fatal(err)
		}
		write(filepath.Join(imp, "sub", "f.txt"), "f1\n")
		run(imp, "import", "-m", "init", "mod", "vendor", "start")
		run(root, "checkout", "-d", "wc", "mod")
		if err := os.Rename(repo, repo+".gone"); err != nil {
			t.Fatal(err)
		}

		wc := filepath.Join(root, "wc")
		ex := cvs.NewCVSExecutor(wc, cvsBin, 30*time.Second, cvs.NewCommandLog(50))
		_, err := revertOne(ex, wc, "sub", "")
		if err == nil || !strings.Contains(err.Error(), "aborted") {
			t.Errorf("revertOne(sub) with the repository gone = %v, want an \"aborted\" error", err)
		}
	})
}

// TestForceUpdateUndoesRemovalWithTheFileStillThere: a file scheduled
// for removal whose working file is back on disk ("R", seen on a real
// checkout on 2026-12-07 for nine files). `cvs add` refuses it — "should
// be removed and is still there" — so neither r on the file nor U on
// its directory could lift the removal. Both must end with the server's
// content, nothing scheduled, and the local file kept as a backup.
func TestForceUpdateUndoesRemovalWithTheFileStillThere(t *testing.T) {
	inBothAccessModes(t, func(t *testing.T, access string) {
		cvsBin, repo, root, run, write := cvsSandbox(t, access)
		run(root, "init")
		imp := filepath.Join(root, "imp")
		if err := os.MkdirAll(filepath.Join(imp, "sub"), 0755); err != nil {
			t.Fatal(err)
		}
		write(filepath.Join(imp, "sub", "one.zip"), "server one\n")
		write(filepath.Join(imp, "sub", "two.zip"), "server two\n")
		run(imp, "import", "-m", "init", "mod", "vendor", "start")
		run(root, "checkout", "-d", "wc", "mod")
		wc := filepath.Join(root, "wc")
		for _, f := range []string{"one.zip", "two.zip"} {
			p := filepath.Join(wc, "sub", f)
			if err := os.Remove(p); err != nil {
				t.Fatal(err)
			}
			run(wc, "remove", "sub/"+f)
			write(p, "local leftover\n") // the file is back, the removal still scheduled
		}
		ex := cvs.NewCVSExecutor(wc, cvsBin, 30*time.Second, cvs.NewCommandLog(50))

		// r on the one file.
		if _, err := revertOne(ex, wc, "sub/one.zip", "R"); err != nil {
			t.Fatalf("revertOne(sub/one.zip, R): %v", err)
		}
		// U on the directory, for the other.
		outcome, err := revertOne(ex, wc, "sub", "")
		if err != nil {
			t.Fatalf("revertOne(sub): %v", err)
		}
		if got := strings.Join(outcome.fetched, " "); got != "sub/two.zip" {
			t.Errorf("outcome.fetched = %q, want sub/two.zip", got)
		}
		for f, want := range map[string]string{"one.zip": "server one\n", "two.zip": "server two\n"} {
			got, err := os.ReadFile(filepath.Join(wc, "sub", f))
			if err != nil || string(got) != want {
				t.Errorf("sub/%s = %q (%v), want the server's content", f, got, err)
			}
			if removed, _ := entryRemoved(filepath.Join(wc, "sub"), f); removed {
				t.Errorf("sub/%s is still scheduled for removal", f)
			}
		}
		if backup, _ := os.ReadFile(filepath.Join(wc, "sub", "two.zip"+backupSuffix)); string(backup) != "local leftover\n" {
			t.Errorf("no backup of the local two.zip: %q", backup)
		}
		cmd := exec.Command(cvsBin, "-d", access+repo, "-n", "-q", "update")
		cmd.Dir = wc
		if out, _ := cmd.CombinedOutput(); strings.Contains(string(out), "R sub/") {
			t.Errorf("removals still pending:\n%s", out)
		}
	})
}
