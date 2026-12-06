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

func TestUpdatePreviewText(t *testing.T) {
	dry := cvs.ParseUpdate("U sub/new.txt\nP sub/patched.txt\nM mine.txt\nC both.txt\n? stray.log\n", "", "")
	want := "Newer on the server, fetched (2):\n" +
		"  U sub/new.txt\n" +
		"  U sub/patched.txt\n" +
		"\n" +
		"Changed locally, kept and merged (1):\n" +
		"  M mine.txt\n" +
		"\n" +
		"Conflict, local and server collide (1):\n" +
		"  C both.txt"
	if got := updatePreviewText(dry); got != want {
		t.Errorf("updatePreviewText =\n%s\nwant\n%s", got, want)
	}
	if got := localChangeCount(dry); got != 2 {
		t.Errorf("localChangeCount = %d, want 2 (M and C)", got)
	}
	if updateTouchesNothing(dry) {
		t.Error("updateTouchesNothing = true for a dry run with U, M and C")
	}
	// Unknown files alone are nothing an update touches.
	if !updateTouchesNothing(cvs.ParseUpdate("? stray.log\n", "", "")) {
		t.Error("updateTouchesNothing = false for a dry run with only an unknown file")
	}
	if got := updateReportText(cvs.ParseUpdate("", "", "")); got != "" {
		t.Errorf("updateReportText of an update that changed nothing = %q, want empty", got)
	}
}

func previewDialog(localChanges int) DialogModel {
	d := NewDialogModel()
	d.width, d.height = 100, 40
	d.OpenUpdatePreview("sub", "sub", "  U sub/new.txt", localChanges)
	return d
}

func TestUpdatePreviewDialogKeys(t *testing.T) {
	// y: closes and confirms the update for the target.
	d, cmd := previewDialog(0).Update(runeKey("y"))
	if d.Active() || cmd == nil {
		t.Fatalf("y: dialog active = %v, cmd nil = %v; want closed with a command", d.Active(), cmd == nil)
	}
	if msg, ok := cmd().(updateConfirmedMsg); !ok || msg.target != "sub" {
		t.Errorf("y sent %#v, want updateConfirmedMsg{target: \"sub\"}", cmd())
	}

	// r without local changes: not offered, nothing happens.
	d, _ = previewDialog(0).Update(runeKey("r"))
	if d.kind != DialogUpdatePreview {
		t.Errorf("r with no local changes switched the dialog to kind %d", d.kind)
	}

	// r with local changes: the force-update confirmation for the target.
	d, _ = previewDialog(2).Update(runeKey("r"))
	if d.kind != DialogForceUpdate || len(d.files) != 1 || d.files[0] != "sub" {
		t.Errorf("r with local changes: kind %d files %v, want DialogForceUpdate for [sub]", d.kind, d.files)
	}

	// n: closes, no command.
	d, cmd = previewDialog(2).Update(runeKey("n"))
	if d.Active() || cmd != nil {
		t.Errorf("n: dialog active = %v, cmd nil = %v; want closed without a command", d.Active(), cmd == nil)
	}
}

// TestUpdatePreviewAndUpdateAgainstRealCVS runs the two commands of the
// `-action update` flow against a real local repository: the dry run
// must list the server's new revision and the local edit without
// changing the working copy, the update must fetch and report it, and a
// dry run against a repository that is gone must be an error.
func TestUpdatePreviewAndUpdateAgainstRealCVS(t *testing.T) {
	cvsBin, repo, root, run, write := cvsSandbox(t)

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
	want := "Newer on the server, fetched (1):\n  U sub/server.txt\n\n" +
		"Changed locally, kept and merged (1):\n  M sub/mine.txt"
	if got := updatePreviewText(preview.result); got != want {
		t.Errorf("preview text =\n%s\nwant\n%s", got, want)
	}
	if got, _ := os.ReadFile(filepath.Join(wc, "sub", "server.txt")); string(got) != "s1\n" {
		t.Errorf("the dry run changed server.txt to %q", got)
	}

	done := updatePathsCmd(ex, []string{"sub"}, true)().(updateDoneMsg)
	if done.err != nil || !done.report {
		t.Fatalf("update: err %v report %v", done.err, done.report)
	}
	wantReport := "Fetched from the server (1):\n  U sub/server.txt\n\n" +
		"Changed locally, kept (1):\n  M sub/mine.txt"
	if got := updateReportText(done.result); got != wantReport {
		t.Errorf("report text =\n%s\nwant\n%s", got, wantReport)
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
}
