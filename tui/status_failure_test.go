package tui

import (
	"errors"
	"os"
	"path/filepath"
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
		app.closeReview()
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

// A server can refuse in any words. Each case replaces the cvs server
// with a script (cvs starts the program named in CVS_SERVER for :fork:)
// and asks for the status: a refusal must come back as an error, never
// as "no file has changes" — with the server's words when it sent any,
// with cvs's "end of file from server" when the connection just ended.
// A server that only adds a line of its own before working must not be
// an error: the refresh then reports f.txt as modified.
func TestStatusRefreshAgainstARefusingServer(t *testing.T) {
	for _, c := range []struct {
		name    string
		server  string // body of the script standing in for `cvs server`
		wantErr string // part of the error; "" = the refresh must succeed and report f.txt as modified
	}{
		{"the server reports an error of its own",
			`echo "E Fatal server error: disk full"; echo "error  "; cat >/dev/null`,
			"Fatal server error: disk full"},
		{"the connection ends before the server answers",
			`echo "Permission denied (publickey)." >&2; exit 255`,
			"end of file from server"},
		{"the server program exits at once",
			`exit 1`,
			"end of file from server"},
		{"the server greets, then works",
			`echo "Welcome to the server"; exec "$REAL_CVS" "$@"`,
			""},
	} {
		t.Run(c.name, func(t *testing.T) {
			cvsBin, _, root, run, write := cvsSandbox(t, ":fork:")
			run(root, "init")
			imp := filepath.Join(root, "imp")
			if err := os.Mkdir(imp, 0755); err != nil {
				t.Fatal(err)
			}
			write(filepath.Join(imp, "f.txt"), "one\n")
			run(imp, "import", "-m", "init", "mod", "vendor", "start")
			run(root, "checkout", "-d", "wc", "mod")
			wc := filepath.Join(root, "wc")
			write(filepath.Join(wc, "f.txt"), "changed\n")

			server := filepath.Join(root, "server.sh")
			if err := os.WriteFile(server, []byte("#!/bin/sh\n"+c.server+"\n"), 0755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("REAL_CVS", cvsBin)
			t.Setenv("CVS_SERVER", server)

			msg := realCvsApp(wc, cvsBin).refreshStatusUser()().(statusRefreshedMsg)
			if c.wantErr == "" {
				if msg.err != nil {
					t.Fatalf("refresh failed: %v", msg.err)
				}
				if m := msg.result.Modified; len(m) != 1 || m[0].Path != "f.txt" {
					t.Errorf("modified = %+v, want f.txt alone", m)
				}
				return
			}
			if msg.err == nil {
				t.Fatalf("refresh returned no error, result %+v", msg.result)
			}
			if !strings.Contains(msg.err.Error(), c.wantErr) {
				t.Errorf("error = %q, want it to name %q", msg.err, c.wantErr)
			}
		})
	}
}
