package tui

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kmax-tech/lazycvs/cvs"
)

func TestParseStartAction(t *testing.T) {
	for _, c := range []struct {
		name    string
		want    StartAction
		wantErr bool
	}{
		{"", StartActionNone, false},
		{"update", StartActionUpdate, false},
		{"force-update", StartActionForceUpdate, false},
		{"Update", StartActionNone, true}, // values are exact
		{"commit", StartActionNone, true},
	} {
		got, err := ParseStartAction(c.name)
		if got != c.want || (err != nil) != c.wantErr {
			t.Errorf("ParseStartAction(%q) = %q, %v; want %q, error %v", c.name, got, err, c.want, c.wantErr)
		}
	}
}

func TestWithStartActionDefaultsToWorkingCopy(t *testing.T) {
	if got := (App{}).WithStartAction(StartActionUpdate, "").startTarget; got != "." {
		t.Errorf("empty target = %q, want \".\"", got)
	}
	if got := (App{}).WithStartAction(StartActionUpdate, "sub").startTarget; got != "sub" {
		t.Errorf("target = %q, want \"sub\"", got)
	}
}

// TestUpdatePreviewAndUpdateAgainstRealCVS runs the two commands of the
// update review against a real local repository: the dry run
// must list the server's new revision and the local edit without
// changing the working copy, the update must fetch and report it, and a
// dry run against a repository that is gone must be an error.
func TestUpdatePreviewAndUpdateAgainstRealCVS(t *testing.T) {
	inBothAccessModes(t, func(t *testing.T, access string) {
		cvsBin, repo, root, run, write := cvsSandbox(t, access)

		run(root, "init")
		imp := filepath.Join(root, "imp")
		if err := os.MkdirAll(filepath.Join(imp, "sub"), 0755); err != nil {
			t.Fatal(err)
		}
		write(filepath.Join(imp, "sub", "server.txt"), "s1\n")
		write(filepath.Join(imp, "sub", "mine.txt"), "m1\n")
		run(imp, "import", "-m", "init", "mod", "vendor", "start")
		run(root, "checkout", "-d", "wc", "mod")
		run(root, "checkout", "-d", "other", "mod")
		write(filepath.Join(root, "other", "sub", "server.txt"), "s1\ns2\n")
		run(filepath.Join(root, "other"), "commit", "-m", "second party", "sub/server.txt")
		wc := filepath.Join(root, "wc")
		write(filepath.Join(wc, "sub", "mine.txt"), "local edit\n")

		ex := cvs.NewCVSExecutor(wc, cvsBin, 30*time.Second, cvs.NewCommandLog(50))

		preview := previewUpdateCmd(ex, 7, "sub")().(updatePreviewMsg)
		if preview.err != nil {
			t.Fatalf("preview: %v", preview.err)
		}
		if preview.gen != 7 || preview.target != "sub" {
			t.Errorf("preview carries gen %d target %q, want 7 and sub", preview.gen, preview.target)
		}
		if got := previewEntries(preview.result); len(got) != 2 || got["sub/server.txt"] != "U" || got["sub/mine.txt"] != "M" {
			t.Errorf("preview entries = %v, want server.txt U and mine.txt M", got)
		}
		if got, _ := os.ReadFile(filepath.Join(wc, "sub", "server.txt")); string(got) != "s1\n" {
			t.Errorf("the dry run changed server.txt to %q", got)
		}

		done := updatePathsCmd(ex, []string{"sub"})().(updateDoneMsg)
		if done.err != nil {
			t.Fatalf("update: %v", done.err)
		}
		if got := updateEntries(done.result); len(got) != 2 || got["sub/server.txt"] != "U" || got["sub/mine.txt"] != "M" {
			t.Errorf("update entries = %v, want server.txt U and mine.txt M", got)
		}
		if got, _ := os.ReadFile(filepath.Join(wc, "sub", "server.txt")); string(got) != "s1\ns2\n" {
			t.Errorf("after the update server.txt = %q, want the server's content", got)
		}

		if err := os.Rename(repo, repo+".gone"); err != nil {
			t.Fatal(err)
		}
		if gone := previewUpdateCmd(ex, 7, "sub")().(updatePreviewMsg); gone.err == nil {
			t.Errorf("preview with the repository gone: no error, result %+v", gone.result)
		}
	})
}
