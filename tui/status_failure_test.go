package tui

import (
	"errors"
	"os"
	"os/exec"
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
	cvsBin, repo, root, run, write := cvsSandbox(t)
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
//
// access is how the working copy reaches the repository: "" for the
// path itself, ":fork:" for cvs's client/server protocol with the
// server started on this machine — the protocol a remote server
// speaks, without the network.
func goneDirSandbox(t *testing.T, access string) *App {
	t.Helper()
	cvsBin, repo, root, run, write := cvsSandbox(t)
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
	checkout := exec.Command(cvsBin, "-Q", "-d", access+repo, "checkout", "-d", "wc", "mod")
	checkout.Dir = root
	if out, err := checkout.CombinedOutput(); err != nil {
		t.Fatalf("checkout through %q: %v\n%s", access, err, out)
	}
	wc := filepath.Join(root, "wc")
	// From here on cvs takes the repository from the working copy's
	// CVS/Root, so run's own -d must not override the access method.
	run = func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command(cvsBin, append([]string{"-Q"}, args...)...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("cvs %v: %v\n%s", args, err, out)
		}
	}
	write(filepath.Join(wc, "z", "new.txt"), "new\n")
	run(wc, "add", "z/new.txt")
	run(wc, "remove", "-f", "z/kept.txt")
	if err := os.RemoveAll(filepath.Join(repo, "mod", "gone")); err != nil {
		t.Fatal(err)
	}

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
	for name, access := range repositoryAccess {
		t.Run(name, func(t *testing.T) { statusRefreshWithGoneDir(t, access) })
	}
}

// repositoryAccess names the two ways the gone-directory tests reach
// their repository (see goneDirSandbox).
var repositoryAccess = map[string]string{"local path": "", "client/server": ":fork:"}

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
	for name, access := range repositoryAccess {
		t.Run(name, func(t *testing.T) { startupScanWithGoneDir(t, access) })
	}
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
