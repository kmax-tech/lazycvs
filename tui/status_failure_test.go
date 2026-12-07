package tui

import (
	"errors"
	"os"
	"path/filepath"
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
