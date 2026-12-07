package tui

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The demo working copy (scripts/demo.py) holds one file in every
// status the TUI cares about, a conflict, a sticky tag and a directory
// gone from the server. This test builds it, asks for the status the
// way the `s` key does, and compares everything the status column and
// the directory counters would show with testdata/demo-status.golden.
// Before it existed the copy was only looked at by hand, and that A and
// R were missing from it after `s` went unnoticed (issue 069).
//
// Building the copy takes about a minute: cvs waits out the second
// after every commit, and the copy has some fifty. Skipped with -short.
// After a deliberate change to scripts/demo.py:
// go test ./tui/ -run TestDemoCopyStatus -update
func TestDemoCopyStatus(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the demo working copy (about a minute); skipped with -short")
	}
	cvsBin, err := exec.LookPath("cvs")
	if err != nil {
		t.Skip("cvs binary not installed")
	}
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}
	dest, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dest = filepath.Join(dest, "demo")
	if out, err := exec.Command(python, filepath.Join("..", "scripts", "demo.py"), dest).CombinedOutput(); err != nil {
		t.Fatalf("scripts/demo.py: %v\n%s", err, out)
	}

	app := realCvsApp(filepath.Join(dest, "wc"), cvsBin)
	msg := app.refreshStatusUser()().(statusRefreshedMsg)
	if msg.err != nil {
		t.Fatalf("status refresh failed: %v", msg.err)
	}
	model, _ := app.Update(msg)
	got := strings.ReplaceAll(demoStatusListing(model.(App)), dest, "<demo>")

	golden := filepath.Join("testdata", "demo-status.golden")
	if *updateKeybarGolden {
		if err := os.WriteFile(golden, []byte(got), 0644); err != nil {
			t.Fatal(err)
		}
		t.Logf("wrote %s (%d bytes)", golden, len(got))
		return
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("read golden: %v (run: go test ./tui/ -run TestDemoCopyStatus -update)", err)
	}
	if string(want) != got {
		t.Errorf("status of the demo copy changed.\n--- want ---\n%s\n--- got ---\n%s", want, got)
	}
}

// demoStatusListing writes down what the app holds after a status
// refresh, sorted: the banner, the counters of the working copy and of
// each directory directly below its root, the directories marked
// stale, every file with a status, and the files with a working
// revision (as a count — the revisions are in the History tests).
func demoStatusListing(app App) string {
	var b strings.Builder
	fmt.Fprintf(&b, "banner: %s\n\ncounters\n", app.notification)
	counts := map[string]*StatusCounts{".": {}}
	for path, status := range app.statusMap {
		addStatusToCount(counts["."], status)
		if top, _, below := strings.Cut(path, "/"); below {
			if counts[top] == nil {
				counts[top] = &StatusCounts{}
			}
			addStatusToCount(counts[top], status)
		}
	}
	for _, dir := range sortedKeys(counts) {
		fmt.Fprintf(&b, "  %-12s %s\n", dir, counts[dir].String())
	}
	b.WriteString("\nstale\n")
	for _, dir := range sortedKeys(app.staleDirs) {
		fmt.Fprintf(&b, "  %s\n", dir)
	}
	b.WriteString("\nstatus\n")
	for _, path := range sortedKeys(app.statusMap) {
		fmt.Fprintf(&b, "  %s  %s\n", app.statusMap[path], path)
	}
	fmt.Fprintf(&b, "\nfiles with a working revision: %d\n", len(app.baseRevMap))
	return b.String()
}
