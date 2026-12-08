package tui

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/kmax-tech/lazycvs/cvs"
)

// Without a reachable repository the status refresh must say so and
// carry no result: cvs exits 1 with "[update aborted]", the same exit
// status a dry run with differences has, and the empty output used to
// be read as "no file has changes" (audit 2026-12-07, B2).
func TestStatusRefreshWithoutRepositoryIsAnError(t *testing.T) {
	inBothAccessModes(t, func(t *testing.T, access string) {
		cvsBin, repo, root, run, write := cvsSandbox(t, access)
		run(root, "init")
		imp := filepath.Join(root, "imp")
		if err := os.Mkdir(imp, 0755); err != nil {
			t.Fatal(err)
		}
		write(filepath.Join(imp, "f.txt"), "one\n")
		run(imp, "import", "-m", "init", "mod", "vendor", "start")
		run(root, "checkout", "-d", "wc", "mod")
		if err := os.Rename(repo, repo+".gone"); err != nil {
			t.Fatal(err)
		}
		wc := filepath.Join(root, "wc")
		ex := cvs.NewCVSExecutor(wc, cvsBin, 30*time.Second, cvs.NewCommandLog(50))

		if _, err := ex.DryRunUpdate(); err == nil {
			t.Error("DryRunUpdate with the repository gone returned no error")
		}
		app := &App{exec: ex}
		if msg := app.refreshStatusUser()().(statusRefreshedMsg); msg.err == nil {
			t.Errorf("refreshStatusUser with the repository gone: no error, result %+v", msg.result)
		}
		if msg := loadDirStatus(ex, ".", 1, 0)().(dirStatusMsg); msg.err == nil {
			t.Error("loadDirStatus with the repository gone: no error")
		}
		if msg := backgroundDirScan(ex, 1, 0, "")().(dirStatusMsg); msg.err == nil {
			t.Error("backgroundDirScan with the repository gone: no error")
		}
	})
}

// A failed refresh or scan leaves the status the app already has.
func TestFailedStatusScanKeepsTheStatus(t *testing.T) {
	failed := errors.New("cvs aborted: connect failed")
	for name, msg := range map[string]interface{}{
		"refresh":        statusRefreshedMsg{err: failed},
		"recursive scan": dirStatusMsg{dir: ".", recursive: true, err: failed},
		"directory scan": dirStatusMsg{dir: "sub", err: failed},
		"marked files":   markedStatusMsg{paths: []string{"sub/direct.txt"}, err: failed},
	} {
		app, _ := reviewTestApp(t)
		app.closeUpdateReview()
		app.dirEpoch = map[string]uint64{}
		app.statusMap = map[string]string{"sub/direct.txt": "M", "top.txt": "U"}
		model, _ := app.Update(msg)
		after := model.(App)
		if len(after.statusMap) != 2 || after.statusMap["sub/direct.txt"] != "M" {
			t.Errorf("%s failed: statusMap = %v, want it unchanged", name, after.statusMap)
		}
	}
}

// goneDirSandbox is a checkout with three subdirectories, one of which
// ("gone") the repository no longer has while the working copy still
// lists it — what is left when someone deletes a directory on the
// server. In "z", the directory cvs examines after it, one file is
// scheduled for addition and one for removal.
// access: see cvsSandbox.
func goneDirSandbox(t *testing.T, access string) *App {
	t.Helper()
	cvsBin, repo, root, run, write := cvsSandbox(t, access)
	run(root, "init")
	imp := filepath.Join(root, "imp")
	for _, d := range []string{"a", "gone", "z"} {
		if err := os.MkdirAll(filepath.Join(imp, d), 0755); err != nil {
			t.Fatal(err)
		}
		write(filepath.Join(imp, d, "kept.txt"), "one\n")
	}
	write(filepath.Join(imp, "top.txt"), "one\n")
	run(imp, "import", "-m", "init", "mod", "vendor", "start")
	run(root, "checkout", "-d", "wc", "mod")
	wc := filepath.Join(root, "wc")
	write(filepath.Join(wc, "z", "new.txt"), "new\n")
	run(wc, "add", "z/new.txt")
	run(wc, "remove", "-f", "z/kept.txt")
	if err := os.RemoveAll(filepath.Join(repo, "mod", "gone")); err != nil {
		t.Fatal(err)
	}

	return realCvsApp(wc, cvsBin)
}

// realCvsApp is an App on the working copy wc that runs the real cvs
// binary: enough of it for the status messages to be handled and the
// tree to be read, without a terminal.
func realCvsApp(wc, cvsBin string) *App {
	cmdLog := cvs.NewCommandLog(50)
	app := &App{
		exec:       cvs.NewCVSExecutor(wc, cvsBin, 30*time.Second, cmdLog),
		cmdLog:     cmdLog,
		console:    NewConsoleModel(cmdLog),
		filelist:   NewFileListModel(),
		statusMap:  map[string]string{},
		baseRevMap: map[string]string{},
		staleDirs:  map[string]bool{},
		dirEpoch:   map[string]uint64{},
		markedTab:  NewMarkedTabModel(),
		dialog:     NewDialogModel(),
		activeTab:  TabTree,
	}
	app.tree = NewTreeModel(wc)
	app.tree, _ = app.tree.Update(treeLoadedMsg{nodes: scanDir(wc, ".")})
	return app
}

// A directory the server no longer has must not cost the status of the
// rest: cvs aborts the whole `cvs status` at it, and the scan used to
// be dropped, so no A and no R was shown anywhere (issue 069).
func TestStatusRefreshSurvivesADirectoryGoneFromTheServer(t *testing.T) {
	inBothAccessModes(t, statusRefreshWithGoneDir)
}

func statusRefreshWithGoneDir(t *testing.T, access string) {
	app := goneDirSandbox(t, access)
	msg := app.refreshStatusUser()().(statusRefreshedMsg)
	if msg.err != nil {
		t.Fatalf("refresh failed: %v", msg.err)
	}
	model, _ := app.Update(msg)
	after := model.(App)
	if got := after.statusMap["z/new.txt"]; got != "A" {
		t.Errorf("z/new.txt = %q, want A; statusMap = %v", got, after.statusMap)
	}
	if got := after.statusMap["z/kept.txt"]; got != "R" {
		t.Errorf("z/kept.txt = %q, want R; statusMap = %v", got, after.statusMap)
	}
	if after.baseRevMap["a/kept.txt"] == "" {
		t.Errorf("no working revision for a/kept.txt; baseRevMap = %v", after.baseRevMap)
	}
	if !after.staleDirs["gone"] {
		t.Errorf("staleDirs = %v, want gone marked", after.staleDirs)
	}
	// The tree's "! stale" badge already says it; no failure banner.
	if strings.Contains(after.notification, "✗") {
		t.Errorf("banner = %q, want no failure for a directory the tree marks stale", after.notification)
	}
}

// The scan at startup has no dry run beside it to say the directory is
// gone: it applies what the other directories answered, keeps what it
// had for the one that did not, and says which one that was.
func TestStartupScanSurvivesADirectoryGoneFromTheServer(t *testing.T) {
	inBothAccessModes(t, startupScanWithGoneDir)
}

func startupScanWithGoneDir(t *testing.T, access string) {
	app := goneDirSandbox(t, access)
	app.statusMap["gone/kept.txt"] = "M"
	app.statusMap["a/kept.txt"] = "M" // stale: a answers "Up-to-date"
	msg := backgroundDirScan(app.exec, 1, 0, "")().(dirStatusMsg)
	if msg.err != nil {
		t.Fatalf("scan failed: %v", msg.err)
	}
	model, _ := app.Update(msg)
	after := model.(App)
	if after.statusMap["z/new.txt"] != "A" || after.statusMap["z/kept.txt"] != "R" {
		t.Errorf("statusMap = %v, want z/new.txt A and z/kept.txt R", after.statusMap)
	}
	if _, still := after.statusMap["a/kept.txt"]; still {
		t.Errorf("a/kept.txt kept its old status %q though a answered", after.statusMap["a/kept.txt"])
	}
	if after.statusMap["gone/kept.txt"] != "M" {
		t.Errorf("gone/kept.txt = %q, want the status from before", after.statusMap["gone/kept.txt"])
	}
	if banner := after.notification; !strings.Contains(banner, "gone") || !strings.Contains(banner, "✗") {
		t.Errorf("banner = %q, want it to name the directory that gave no answer", banner)
	}
}

// A server can refuse in any words, at once or after answering for part
// of the tree. Each case replaces the cvs server with a script (cvs
// starts the program named in CVS_SERVER for :fork:) and asks for the
// status of a working copy with the directories a, b and c, one
// modified file in each, and one file cvs does not know (a/new.txt).
//
// A refusal must never read as "no file has changes":
//   - when the dry run is refused or cut short, the refresh is an error
//     that carries the server's words, or cvs's "end of file from
//     server" when the connection just ended;
//   - when only `cvs status` is cut short, the refresh succeeds and the
//     directory without an answer travels as unanswered.
//
// A server that only adds a line of its own before working is no error.
func TestStatusRefreshAgainstARefusingServer(t *testing.T) {
	for _, c := range []struct {
		name           string
		server         string // body of the script standing in for `cvs server`
		cutAt          string // $CUT_AT for the script
		wantErr        string // part of the refresh's error; "" = it must succeed with a/, b/, c/f.txt modified and a/new.txt unknown to cvs
		wantUnanswered string // directory the status scan must report as unanswered
		wantConsole    string // a stderr line of the dry run the Console panel must show
	}{
		{name: "the server reports an error of its own",
			server:  `echo "E Fatal server error: disk full"; echo "error  "; cat >/dev/null`,
			wantErr: "cvs update failed: Fatal server error: disk full"},
		{name: "the connection ends before the server answers",
			server:  `echo "Permission denied (publickey)." >&2; exit 255`,
			wantErr: "end of file from server"},
		{name: "the server program exits at once",
			server:  `exit 1`,
			wantErr: "end of file from server"},
		{name: "the server gives up in the middle of the dry run",
			// The server sends "M ? a/new.txt" first and opens every
			// modified file's line with "MT text M ": the cut falls
			// between the two, on a line boundary of what cvs prints.
			server: cuttingServer, cutAt: "MT text M",
			wantErr: "stopped after a partial answer: Fatal server error: disk full"},
		// The server sends a file's line in pieces — "MT text M ",
		// "MT fname b/f.txt", "MT newline". Giving up between them
		// leaves "M " or "M b/f.txt" without its newline on stdout, and
		// used to read as a modified file named after the error.
		{name: "the server gives up after a file's status letter",
			server: cuttingServer, cutAt: "MT fname b/f.txt",
			wantErr: "stopped in the middle of a line: Fatal server error: disk full"},
		{name: "the server gives up before the end of a file's line",
			server: cuttingServer, cutAt: "MT newline",
			wantErr: "stopped in the middle of a line: Fatal server error: disk full"},
		{name: "the server gives up in the middle of cvs status",
			server: cuttingServer, cutAt: "Examining b",
			wantUnanswered: "b"},
		{name: "the server greets, then works",
			server:      `echo "Welcome to the server"; exec ` + realServer,
			wantConsole: "unrecognized response `Welcome to the server'"},
	} {
		t.Run(c.name, func(t *testing.T) {
			cvsBin, wc := scriptedServerSandbox(t, c.server, c.cutAt)

			app := realCvsApp(wc, cvsBin)
			// A failure prints every cvs call with its exit status and
			// its output — the dry run's streams apart, the others as
			// the one pipe the executor reads them through: this test
			// failed once without its message being kept
			// (issues/071, "One failure without an explanation").
			t.Cleanup(func() {
				if !t.Failed() {
					return
				}
				for _, e := range app.cmdLog.All() {
					if e.Split {
						t.Logf("%s (exit %d)\nstdout:\n%s\nstderr:\n%s", e.Command, e.ExitCode, e.Stdout, e.Stderr)
						continue
					}
					t.Logf("%s (exit %d)\nboth streams, one pipe:\n%s", e.Command, e.ExitCode, e.Combined)
				}
			})
			msg := app.refreshStatusUser()().(statusRefreshedMsg)
			if c.wantErr != "" {
				if msg.err == nil {
					t.Fatalf("refresh returned no error, result %+v", msg.result)
				}
				if !strings.Contains(msg.err.Error(), c.wantErr) {
					t.Errorf("error = %q, want it to contain %q", msg.err, c.wantErr)
				}
				return
			}
			if msg.err != nil {
				t.Fatalf("refresh failed: %v", msg.err)
			}
			var modified []string
			for _, f := range msg.result.Modified {
				modified = append(modified, f.Path)
			}
			sort.Strings(modified)
			if got, want := strings.Join(modified, " "), "a/f.txt b/f.txt c/f.txt"; got != want {
				t.Errorf("modified = %q, want %q", got, want)
			}
			if u := msg.result.Untracked; len(u) != 1 || u[0].Path != "a/new.txt" {
				t.Errorf("untracked = %+v, want a/new.txt alone", u)
			}
			// The Console panel still gets both streams of the dry
			// run: its file lines and what cvs said on stderr. Checked
			// where the refresh succeeds only.
			dryRuns := 0
			for _, e := range app.cmdLog.All() {
				if !e.Split {
					continue
				}
				dryRuns++
				shown := strings.Join(append(append(e.StdoutLines, e.StderrLines...), e.WarnLines...), "\n")
				for _, want := range []string{"M a/f.txt", "? a/new.txt", c.wantConsole} {
					if !strings.Contains(shown, want) {
						t.Errorf("console lines of the dry run lack %q:\n%s", want, shown)
					}
				}
			}
			if dryRuns != 1 {
				t.Errorf("command log holds %d dry runs read stream by stream, want 1", dryRuns)
			}
			var unanswered []string
			for dir := range msg.unanswered {
				unanswered = append(unanswered, dir)
			}
			if got := strings.Join(unanswered, " "); got != c.wantUnanswered {
				t.Errorf("unanswered = %q (%v), want %q", got, msg.unanswered, c.wantUnanswered)
			}
			answered := map[string]bool{}
			for _, fs := range msg.statuses {
				answered[fs.Path] = true
			}
			for _, d := range []string{"a", "b", "c"} {
				if got, want := answered[d+"/f.txt"], d != c.wantUnanswered; got != want {
					t.Errorf("cvs status answered for %s/f.txt = %v, want %v", d, got, want)
				}
			}
		})
	}
}

// Scripts standing in for `cvs server` (see scriptedServerSandbox).
// realServer is the real cvs server; cuttingServer pipes its answer
// through awk,
// which replaces the first line containing $CUT_AT and everything after
// it with the error a server sends when it gives up.
const (
	realServer    = `"$REAL_CVS" "$@"`
	cuttingServer = realServer + ` | awk -v pat="$CUT_AT" '{ if (index($0, pat)) { print "E Fatal server error: disk full"; print "error  "; fflush(); exit } print; fflush() }'`
)

// scriptedServerSandbox is a checkout reached through :fork: with the
// directories a, b and c, in each a file f.txt changed locally ("one"
// on the server, "changed" here), and a/new.txt, which cvs does not
// know. From its return on, every cvs call of the test talks to a
// script with the body server instead of the cvs server (CVS_SERVER),
// with $CUT_AT set to cut. Returns the cvs binary and the working copy.
func scriptedServerSandbox(t *testing.T, server, cut string) (cvsBin, wc string) {
	t.Helper()
	cvsBin, _, root, run, write := cvsSandbox(t, ":fork:")
	run(root, "init")
	imp := filepath.Join(root, "imp")
	for _, d := range []string{"a", "b", "c"} {
		if err := os.MkdirAll(filepath.Join(imp, d), 0755); err != nil {
			t.Fatal(err)
		}
		write(filepath.Join(imp, d, "f.txt"), "one\n")
	}
	run(imp, "import", "-m", "init", "mod", "vendor", "start")
	run(root, "checkout", "-d", "wc", "mod")
	wc = filepath.Join(root, "wc")
	for _, d := range []string{"a", "b", "c"} {
		write(filepath.Join(wc, d, "f.txt"), "changed\n")
	}
	write(filepath.Join(wc, "a", "new.txt"), "new\n")

	script := filepath.Join(root, "server.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\n"+server+"\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("REAL_CVS", cvsBin)
	t.Setenv("CUT_AT", cut)
	t.Setenv("CVS_SERVER", script)
	return cvsBin, wc
}

// A force update overwrites local changes, so a server that gives up
// part-way must not read as done: the error names what the server said,
// and the outcome the files replaced until then. cvs exits 1 for this as
// it does for a force update that leaves a conflicted file.
//
// What the user is shown: the review with the replaced files and the
// error, or a failure banner alone — "Force update" for a directory of
// which nothing was replaced, "Action" for a single file.
func TestForceUpdateAgainstAServerThatGivesUp(t *testing.T) {
	for _, c := range []struct {
		name        string
		target      string // what is force-updated; "" = the whole working copy
		cutAt       string
		wantErr     string
		wantFetched string // files the outcome reports as replaced
		wantServer  string // directories whose f.txt has the server's content afterwards
	}{
		// The server sends "E cvs update: Updating b" before b's file.
		{name: "between two directories", cutAt: "Updating b",
			wantErr:     "stopped after a partial answer: Fatal server error: disk full",
			wantFetched: "a/f.txt", wantServer: "a"},
		// "MT text U " opens a file's line, "MT fname b/f.txt" names it.
		// Unlike in a dry run, the server brackets the pieces of the
		// line ("MT +updated" … "MT -updated") and cvs prints nothing
		// of a line that is not closed: stdout ends after a/f.txt.
		{name: "between the pieces of a file's line", cutAt: "MT fname b/f.txt",
			wantErr:     "stopped after a partial answer: Fatal server error: disk full",
			wantFetched: "a/f.txt", wantServer: "a"},
		{name: "before the first file", cutAt: "Updating a",
			wantErr: "Fatal server error: disk full"},
		// After a file's line the server sends where the file goes
		// ("Update-existing b/", "mod/b/f.txt") and then its content.
		// Cut there, cvs itself gives up and has not printed
		// "U b/f.txt": it prints a file's line when the file has
		// arrived. The outcome must not name b/f.txt.
		{name: "between a file's line and its content", cutAt: "mod/b/f.txt",
			wantErr:     "[update aborted]: bad entries line",
			wantFetched: "a/f.txt", wantServer: "a"},
		// One file: `cvs update -C b/f.txt`. An outcome lists files for
		// a directory only, so these two assert the error, that all
		// three files keep their local change, and the banner.
		{name: "one file, between the pieces of its line", target: "b/f.txt", cutAt: "MT fname b/f.txt",
			wantErr: "stopped after a partial answer: Fatal server error: disk full"},
		{name: "one file, between its line and its content", target: "b/f.txt", cutAt: "mod/b/f.txt",
			wantErr: "[update aborted]: bad entries line"},
	} {
		t.Run(c.name, func(t *testing.T) {
			cvsBin, wc := scriptedServerSandbox(t, cuttingServer, c.cutAt)
			ex := cvs.NewCVSExecutor(wc, cvsBin, 30*time.Second, cvs.NewCommandLog(50))

			// revertOne reads the status for a file only: "M" is what
			// the sandbox's f.txt files have.
			target, status := ".", ""
			if c.target != "" {
				target, status = c.target, "M"
			}
			outcome, err := revertOne(ex, wc, target, status)
			if err == nil {
				t.Fatalf("force update returned no error, outcome %+v", outcome)
			}
			if !strings.Contains(err.Error(), c.wantErr) {
				t.Errorf("error = %q, want it to contain %q", err, c.wantErr)
			}
			if got := strings.Join(outcome.fetched, " "); got != c.wantFetched {
				t.Errorf("outcome.fetched = %q, want %q", got, c.wantFetched)
			}
			for _, d := range []string{"a", "b", "c"} {
				content, readErr := os.ReadFile(filepath.Join(wc, d, "f.txt"))
				if readErr != nil {
					t.Fatal(readErr)
				}
				want := "changed\n"
				if strings.Contains(c.wantServer, d) {
					want = "one\n"
				}
				if string(content) != want {
					t.Errorf("%s/f.txt = %q, want %q", d, content, want)
				}
			}

			model, _ := realCvsApp(wc, cvsBin).Update(actionDoneMsg{paths: []string{target}, reverted: outcome, err: err})
			after := model.(App)
			if c.wantFetched == "" {
				what := "Force update"
				if c.target != "" {
					what = "Action"
				}
				if banner := after.notification; !strings.Contains(banner, "✗ "+what) || !strings.Contains(banner, c.wantErr) {
					t.Errorf("banner = %q, want a failed %q naming %q", banner, what, c.wantErr)
				}
				return
			}
			if after.updateReview.err == nil || !strings.Contains(after.updateReview.err.Error(), c.wantErr) {
				t.Errorf("review error = %v, want it to contain %q", after.updateReview.err, c.wantErr)
			}
			if _, listed := after.updateReview.entries[c.wantFetched]; !listed || len(after.updateReview.entries) != 1 {
				t.Errorf("review lists %v, want %s alone", after.updateReview.entries, c.wantFetched)
			}
		})
	}
}

// Restoring a revision (`cvs update -C -r <rev> <file>`) is a force
// update too: a server that gives up must come back as an error, and the
// file must keep its local change. The last case is the same call with
// a server that works, so the two before it fail for the cut alone.
func TestRestoreRevisionAgainstAServerThatGivesUp(t *testing.T) {
	for _, c := range []struct {
		name    string
		server  string
		cutAt   string
		wantErr string // part of the error; "" = the restore must succeed
	}{
		{name: "between the pieces of the file's line", server: cuttingServer, cutAt: "MT fname b/f.txt",
			wantErr: "stopped after a partial answer: Fatal server error: disk full"},
		{name: "between the file's line and its content", server: cuttingServer, cutAt: "mod/b/f.txt",
			wantErr: "[update aborted]: bad entries line"},
		{name: "a server that works", server: realServer},
	} {
		t.Run(c.name, func(t *testing.T) {
			cvsBin, wc := scriptedServerSandbox(t, c.server, c.cutAt)
			ex := cvs.NewCVSExecutor(wc, cvsBin, 30*time.Second, cvs.NewCommandLog(50))

			// 1.1.1.1 is the revision the sandbox's import created.
			msg := doRestoreRev(ex, "b/f.txt", "1.1.1.1")().(actionDoneMsg)
			content, err := os.ReadFile(filepath.Join(wc, "b", "f.txt"))
			if err != nil {
				t.Fatal(err)
			}
			if c.wantErr == "" {
				if msg.err != nil {
					t.Fatalf("restore failed: %v", msg.err)
				}
				if string(content) != "one\n" {
					t.Errorf("b/f.txt = %q, want the revision's content", content)
				}
				return
			}
			if msg.err == nil {
				t.Fatalf("restore returned no error")
			}
			if !strings.Contains(msg.err.Error(), c.wantErr) {
				t.Errorf("error = %q, want it to contain %q", msg.err, c.wantErr)
			}
			if string(content) != "changed\n" {
				t.Errorf("b/f.txt = %q, want the local change kept", content)
			}
			model, _ := realCvsApp(wc, cvsBin).Update(msg)
			if banner := model.(App).notification; !strings.Contains(banner, "✗ Action") || !strings.Contains(banner, c.wantErr) {
				t.Errorf("banner = %q, want a failed action naming %q", banner, c.wantErr)
			}
		})
	}
}
