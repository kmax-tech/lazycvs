package tui

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/kmax-tech/lazycvs/cvs"
)

func TestReviewPhases(t *testing.T) {
	for _, c := range []struct {
		phase              reviewPhase
		active, listsFiles bool
	}{
		{reviewOff, false, false},
		{reviewAsking, true, false},
		{reviewPreview, true, true},
		{reviewRunning, true, true},
		{reviewResult, true, true},
	} {
		r := updateReview{phase: c.phase}
		if r.active() != c.active || r.listsFiles() != c.listsFiles {
			t.Errorf("phase %d: active %v listsFiles %v, want %v %v", c.phase, r.active(), r.listsFiles(), c.active, c.listsFiles)
		}
	}
}

func TestReviewEntries(t *testing.T) {
	dry := cvs.ParseUpdate("U sub/new.txt\nP sub/patched.txt\nM mine.txt\nC both.txt\n? stray.log\n", "", "")
	dry.InTheWay = []cvs.InTheWayEntry{{Path: "sub/blocked.txt"}}
	got := previewEntries(dry)
	want := map[string]string{
		"sub/new.txt": "U", "sub/patched.txt": "U", "mine.txt": "M", "both.txt": "C", "sub/blocked.txt": "!",
	}
	if len(got) != len(want) {
		t.Fatalf("previewEntries = %v, want %v (unknown files are not part of an update)", got, want)
	}
	for p, code := range want {
		if got[p] != code {
			t.Errorf("previewEntries[%s] = %q, want %q", p, got[p], code)
		}
	}
	// A directory the dry run skipped is listed too: what lies below it
	// is not in the dry run, and local files there can block the update.
	dry.NewDirs = []string{"sub/skipped"}
	withDir := previewEntries(dry)
	if withDir["sub/skipped"] != "+" || len(withDir) != len(want)+1 {
		t.Errorf("previewEntries with a skipped directory = %v, want it listed as +", withDir)
	}
	if c := countEntries(withDir); c.newDirs != 1 {
		t.Errorf("countEntries: newDirs = %d, want 1", c.newDirs)
	}
	if c := countEntries(got); c != (reviewCounts{fetched: 2, modified: 1, conflicts: 1, blocked: 1}) {
		t.Errorf("countEntries = %+v", c)
	}
	if !(updateReview{entries: got}).hasLocalChanges() {
		t.Error("hasLocalChanges = false with an M and a C entry")
	}
	if (updateReview{entries: map[string]string{"a": "U"}}).hasLocalChanges() {
		t.Error("hasLocalChanges = true with only fetched files")
	}

	done := updateEntries(cvs.ParseUpdate("U a.txt\nM b.txt\nC c.txt\n? stray.log\n", "", ""))
	if len(done) != 3 || done["a.txt"] != "U" || done["b.txt"] != "M" || done["c.txt"] != "C" {
		t.Errorf("updateEntries = %v", done)
	}

	forced := forceEntries(revertOutcome{fetched: []string{"a.txt"}, conflictsReplaced: []string{"c.txt"}})
	if len(forced) != 2 || forced["a.txt"] != "U" || forced["c.txt"] != "U" {
		t.Errorf("forceEntries = %v, want both files as fetched", forced)
	}
}

func TestReviewBarText(t *testing.T) {
	entries := map[string]string{"a": "U", "b": "U", "c": "M", "d": "C"}
	for _, c := range []struct {
		name string
		r    updateReview
		want string
	}{
		{"asking", updateReview{phase: reviewAsking},
			"Update sub/ — asking the server…  esc:cancel"},
		{"preview with local changes", updateReview{phase: reviewPreview, entries: entries},
			"Update sub/ — 2 U · 1 M · 1 C  u:update  U:server wins  esc:cancel"},
		{"preview without local changes", updateReview{phase: reviewPreview, entries: map[string]string{"a": "U"}},
			"Update sub/ — 1 U  u:update  esc:cancel"},
		{"preview with a blocked file", updateReview{phase: reviewPreview, entries: map[string]string{"a": "U", "x": "!"}},
			"Update sub/ — 1 U · 1 blocked  u:update  esc:cancel"},
		{"preview with a skipped directory", updateReview{phase: reviewPreview, entries: map[string]string{"a": "U", "d": "+"}},
			"Update sub/ — 1 U · 1 new dir, not previewed  u:update  esc:cancel"},
		{"running", updateReview{phase: reviewRunning, entries: entries},
			"Updating sub/…"},
		{"result", updateReview{phase: reviewResult, entries: entries},
			"Updated sub/ — 2 fetched · 1 kept · 1 conflict  esc:close"},
		{"forced result", updateReview{phase: reviewResult, forced: true, backups: 1, entries: map[string]string{"a": "U", "b": "U"}},
			"Server version of sub/ — 2 fetched · 1 .lazycvs-backup  esc:close"},
		{"failed", updateReview{phase: reviewResult, err: errors.New("cvs update exited 1"), entries: map[string]string{"a": "U", "b": "M"}},
			"Update of sub/ failed: cvs update exited 1 — 1 fetched · 1 kept before that  esc:close"},
		{"forced, failed", updateReview{phase: reviewResult, forced: true, backups: 1, err: errors.New("cvs update exited 1"), entries: map[string]string{"a": "U"}},
			"Server version of sub/ failed: cvs update exited 1 — 1 fetched · 1 .lazycvs-backup before that  esc:close"},
	} {
		if got := c.r.barText("sub/", time.Time{}); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}

func TestReviewListing(t *testing.T) {
	r := updateReview{phase: reviewPreview, target: "src", entries: map[string]string{
		"src/top.txt":         "M",
		"src/lib/a.txt":       "U",
		"src/lib/deep/b.txt":  "C",
		"src/doc/server.txt":  "U",
		"elsewhere/other.txt": "U", // outside the target: never listed
	}}
	onDisk := map[string]int64{"src/top.txt": 10, "src/lib/a.txt": 20, "src/lib/deep/b.txt": 30}
	dir, files, subDirs := r.listing(func(p string) (int64, bool) { s, ok := onDisk[p]; return s, ok })

	if dir != "src" {
		t.Errorf("dir = %q, want src", dir)
	}
	if len(files) != 1 || files[0].Path != "src/top.txt" || files[0].Status != "M" || files[0].Size != 10 || files[0].ServerOnly {
		t.Errorf("files = %+v, want the one file directly in src", files)
	}
	if len(subDirs) != 2 || subDirs[0].Path != "src/doc" || subDirs[1].Path != "src/lib" {
		t.Fatalf("subDirs = %+v, want src/doc and src/lib, sorted", subDirs)
	}
	doc, lib := subDirs[0], subDirs[1]
	if doc.Name != "doc" || len(doc.Files) != 1 || !doc.Files[0].ServerOnly || doc.Counts["U"] != 1 {
		t.Errorf("src/doc = %+v, want one server-only file counted as updated", doc)
	}
	if len(lib.Files) != 2 || lib.Files[0].Path != "src/lib/a.txt" || lib.Files[1].Path != "src/lib/deep/b.txt" {
		t.Errorf("src/lib files = %+v, want a.txt and deep/b.txt, sorted", lib.Files)
	}
	if lib.Counts["U"] != 1 || lib.Counts["C"] != 1 {
		t.Errorf("src/lib counts = %+v, want 1 updated 1 conflict", lib.Counts)
	}

	// The working copy itself as target: no prefix to strip.
	root := updateReview{target: ".", entries: map[string]string{"a.txt": "U", "sub/b.txt": "M"}}
	_, files, subDirs = root.listing(func(string) (int64, bool) { return 0, true })
	if len(files) != 1 || files[0].Path != "a.txt" || len(subDirs) != 1 || subDirs[0].Path != "sub" {
		t.Errorf("root listing: files %+v subDirs %+v", files, subDirs)
	}
}

// reviewTestApp is the listing fixture with a tree, a recording
// stand-in for cvs and an open preview of the working copy: top.txt is
// newer on the server, sub/direct.txt changed locally, sub/new.txt
// exists only on the server.
func reviewTestApp(t *testing.T) (app *App, argsFile string) {
	t.Helper()
	app = newListingTestApp(t)
	root := app.exec.WorkDir
	argsFile = filepath.Join(t.TempDir(), "args")
	fake := filepath.Join(t.TempDir(), "cvs")
	script := "#!/bin/sh\necho run >> '" + argsFile + "'\n"
	if err := os.WriteFile(fake, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	app.exec.CVSBin = fake
	app.exec.Timeout = 10 * time.Second
	app.baseRevMap = map[string]string{}
	app.staleDirs = map[string]bool{}
	app.tree = NewTreeModel(root)
	app.tree, _ = app.tree.Update(treeLoadedMsg{nodes: scanDir(root, ".")})
	app.markedTab = NewMarkedTabModel()
	app.dialog = NewDialogModel()
	app.activeTab = TabTree
	app.filelist.viewMode = FileViewTree
	app.updateFileListForDir(".")
	app.showUpdateReview(updateReview{phase: reviewPreview, target: ".", entries: map[string]string{
		"top.txt": "U", "sub/direct.txt": "M", "sub/new.txt": "U",
	}})
	return app, argsFile
}

func listedPaths(app *App) string {
	var paths []string
	for _, r := range app.filelist.rows() {
		if r.file != nil {
			paths = append(paths, r.file.Path+":"+r.file.Status)
		}
	}
	return strings.Join(paths, " ")
}

// The file pane lists the review's files and nothing else — whatever
// directory a rebuild asks for and whatever filters are on — and gets
// its view back when the review closes.
func TestReviewHoldsTheFilePane(t *testing.T) {
	app, _ := reviewTestApp(t)
	const want = "top.txt:U sub/direct.txt:M sub/new.txt:U"
	if got := listedPaths(app); got != want {
		t.Fatalf("preview lists %q, want %q", got, want)
	}
	if app.filelist.viewMode != FileViewFlat || app.focus != PanelRight {
		t.Errorf("preview: view mode %d focus %d, want flat and the file pane", app.filelist.viewMode, app.focus)
	}

	app.updateFileListForDir("sub") // the tree cursor moved
	app.filelist.filter = filterAnyStatus
	app.filelist.hideIgnored = true
	if got := listedPaths(app); got != want {
		t.Errorf("after a rebuild for another directory with filters on: %q, want %q", got, want)
	}

	// The result of the update: the fetched files are clean on disk and
	// in statusMap, and still listed.
	app.showUpdateReview(updateReview{phase: reviewResult, target: ".", entries: map[string]string{"sub/direct.txt": "U"}})
	if app.filesTitleWord() != "Done, this was updated" {
		t.Errorf("result title = %q, want it to say the update is done", app.filesTitleWord())
	}
	// The title of a review names the directory on disk in full, with
	// the home directory as "~"; outside a review the short name stays.
	home := t.TempDir()
	t.Setenv("HOME", home)
	before := app.exec.WorkDir
	app.exec.WorkDir = filepath.Join(home, "cvsrepo", "lecturenotes", "bibliographies")
	if got, want := app.filesTitle("bibliographies"), "Done, this was updated — ~/cvsrepo/lecturenotes/bibliographies"; got != want {
		t.Errorf("result title = %q, want %q", got, want)
	}
	app.exec.WorkDir = "/srv/checkouts/bibliographies"
	if got, want := app.filesTitle("bibliographies"), "Done, this was updated — /srv/checkouts/bibliographies"; got != want {
		t.Errorf("result title outside the home directory = %q, want %q", got, want)
	}
	withoutReview := *app
	withoutReview.updateReview = updateReview{}
	if got, want := withoutReview.filesTitle("bibliographies"), "Files — bibliographies"; got != want {
		t.Errorf("title outside a review = %q, want %q", got, want)
	}
	app.exec.WorkDir = before
	// In the result a fetched file carries ✓, not U: U means "newer on
	// the server, not fetched yet" everywhere else.
	if got := listedPaths(app); got != "sub/direct.txt:✓" {
		t.Errorf("result lists %q, want the fetched file marked ✓", got)
	}

	app.filelist.filter = filterAll
	app.closeUpdateReview()
	if app.updateReview.active() {
		t.Error("review still active after closeUpdateReview")
	}
	if app.filelist.viewMode != FileViewTree {
		t.Errorf("view mode after the review = %d, want the tree view from before", app.filelist.viewMode)
	}
	if got := listedPaths(app); !strings.Contains(got, "top.txt:") || strings.Contains(got, "sub/new.txt") {
		t.Errorf("after the review the pane lists %q, want the directory from disk", got)
	}
}

func TestReviewKeys(t *testing.T) {
	// A key that changes things is refused and changes nothing.
	app, _ := reviewTestApp(t)
	app.handleKey(runeKey(" "))
	app.handleKey(runeKey("c"))
	if len(app.filelist.marked) != 0 || app.dialog.Active() || app.updateReview.phase != reviewPreview {
		t.Errorf("space and c during a preview: marks %d dialog %v phase %d", len(app.filelist.marked), app.dialog.Active(), app.updateReview.phase)
	}
	// A key that only looks passes through to the pane.
	before := app.filelist.cursor
	app.handleKey(runeKey("j"))
	if app.filelist.cursor == before {
		t.Error("j did not move the cursor during a preview")
	}

	// u in the search field is text, not a decision.
	app, argsFile := reviewTestApp(t)
	app.search.active = true
	app.handleKey(runeKey("u"))
	if app.updateReview.phase != reviewPreview {
		t.Errorf("u typed into the search field moved the review to phase %d", app.updateReview.phase)
	}
	app.search.active = false

	// u starts the update once; a second u does not start another.
	cmd := app.handleKey(runeKey("u"))
	if cmd == nil || app.updateReview.phase != reviewRunning {
		t.Fatalf("u: cmd nil %v, phase %d; want a command and reviewRunning", cmd == nil, app.updateReview.phase)
	}
	// u returns the update together with the tick that keeps the
	// running line alive; the update is the first of the two.
	batch, ok := cmd().(tea.BatchMsg)
	if !ok || len(batch) != 2 {
		t.Fatalf("u produced %T, want the update and the tick as a batch", cmd())
	}
	if _, ok := batch[0]().(updateDoneMsg); !ok {
		t.Fatalf("the first command of u is not the update")
	}
	runs, _ := os.ReadFile(argsFile)
	// The second u returns the refusal banner's timer; running that
	// command would only wait out the banner (3 s). Whether cvs ran
	// again is what counts, and the stand-in records every run.
	app.handleKey(runeKey("u"))
	if app.updateReview.phase != reviewRunning || !strings.Contains(app.notification, "still running") {
		t.Errorf("a second u: phase %d, banner %q; want it refused as still running", app.updateReview.phase, app.notification)
	}
	if after, _ := os.ReadFile(argsFile); string(after) != string(runs) {
		t.Error("a second u ran cvs again")
	}

	// U without local changes has nothing to overwrite; with them it
	// asks before it overwrites.
	app, _ = reviewTestApp(t)
	app.updateReview.entries = map[string]string{"top.txt": "U"}
	app.handleKey(runeKey("U"))
	if app.dialog.Active() {
		t.Error("U opened the force-update question without local changes")
	}
	app, _ = reviewTestApp(t)
	app.handleKey(runeKey("U"))
	if app.dialog.kind != DialogForceUpdate || len(app.dialog.files) != 1 || app.dialog.files[0] != "." {
		t.Errorf("U: dialog kind %d files %v, want the force-update question for the target", app.dialog.kind, app.dialog.files)
	}

	// esc cancels the preview and gives the view back.
	app, _ = reviewTestApp(t)
	app.handleKey(tea.KeyMsg{Type: tea.KeyEsc})
	if app.updateReview.active() || app.filelist.viewMode != FileViewTree {
		t.Errorf("esc: review active %v, view mode %d", app.updateReview.active(), app.filelist.viewMode)
	}
}

func TestFinishReviewedUpdate(t *testing.T) {
	// A failed update that had already fetched a file: both are shown.
	app, _ := reviewTestApp(t)
	app.updateReview.phase = reviewRunning
	app.finishReviewedUpdate(updateDoneMsg{
		paths: []string{"."}, err: errors.New("cvs update exited 1"),
		result: cvs.ParseUpdate("U top.txt\n", "", ""),
	})
	if app.updateReview.phase != reviewResult || app.updateReview.err == nil || app.updateReview.entries["top.txt"] != "U" {
		t.Errorf("failed update: %+v, want the result phase with the error and the fetched file", app.updateReview)
	}

	// An update that changed nothing leaves no empty list behind.
	app, _ = reviewTestApp(t)
	app.updateReview.phase = reviewRunning
	app.finishReviewedUpdate(updateDoneMsg{paths: []string{"."}, result: cvs.ParseUpdate("", "", "")})
	if app.updateReview.active() {
		t.Error("review still open after an update that changed nothing")
	}
}

// A dry run of a subtree corrects the codes a dry run reports and
// keeps everything else: scheduled adds and removals, files outside
// the subtree, working revisions.
func TestApplyDryRun(t *testing.T) {
	app, _ := reviewTestApp(t)
	app.statusMap = map[string]string{
		"sub/added.txt":   "A",
		"sub/removed.txt": "R",
		"sub/was-mod.txt": "M", // no longer reported: clean now
		"sub/was-new.txt": "U", // no longer reported: fetched meanwhile
		"top.txt":         "M", // outside the target
	}
	app.baseRevMap = map[string]string{"sub/was-mod.txt": "1.4"}
	app.applyDryRun("sub", cvs.ParseUpdate("U sub/server.txt\nM sub/mine.txt\n", "", ""))

	want := map[string]string{
		"sub/added.txt": "A", "sub/removed.txt": "R", "top.txt": "M",
		"sub/server.txt": "U", "sub/mine.txt": "M",
	}
	if len(app.statusMap) != len(want) {
		t.Errorf("statusMap = %v, want %v", app.statusMap, want)
	}
	for p, code := range want {
		if app.statusMap[p] != code {
			t.Errorf("statusMap[%s] = %q, want %q", p, app.statusMap[p], code)
		}
	}
	if app.baseRevMap["sub/was-mod.txt"] != "1.4" {
		t.Error("applyDryRun dropped a working revision")
	}
}

// The file manager moving on must not move a review's target.
func TestReviewHoldsFollow(t *testing.T) {
	app, _ := reviewTestApp(t)
	app.followReady = true
	if app.followIdle() {
		t.Error("followIdle = true during a review")
	}
	app.closeUpdateReview()
	if !app.followIdle() {
		t.Error("followIdle = false after the review closed")
	}
}

// A file held back by a local copy is listed as blocked. Once the
// in-the-way dialog has moved the copy aside, the app updates the
// blocked files themselves — not the review's target — and that
// second run has to reach the review too (audit 2026-12-07, B3).
func TestReviewTakesTheRerunForBlockedFiles(t *testing.T) {
	app, _ := reviewTestApp(t)
	app.updateReview.phase = reviewRunning
	model, _ := app.Update(updateDoneMsg{
		paths: []string{"."}, inTheWay: []string{"sub/new.txt"},
		result: cvs.ParseUpdate("U top.txt\n", "", ""),
	})
	after := model.(App)
	if after.updateReview.entries["sub/new.txt"] != "!" || after.updateReview.entries["top.txt"] != "U" {
		t.Fatalf("first run: entries %v, want top.txt fetched and sub/new.txt blocked", after.updateReview.entries)
	}
	model, _ = after.Update(updateDoneMsg{paths: []string{"sub/new.txt"}, result: cvs.ParseUpdate("U sub/new.txt\n", "", "")})
	after = model.(App)
	if after.updateReview.entries["sub/new.txt"] != "U" || after.updateReview.entries["top.txt"] != "U" {
		t.Errorf("after the re-run: entries %v, want both fetched", after.updateReview.entries)
	}

	// An update of some other file meanwhile is not the review's.
	model, _ = after.Update(updateDoneMsg{paths: []string{"sub/deep/modified.txt"}, result: cvs.ParseUpdate("U sub/deep/modified.txt\n", "", "")})
	if _, listed := model.(App).updateReview.entries["sub/deep/modified.txt"]; listed {
		t.Error("an unrelated file update was taken into the review")
	}
}

// "Server wins" out of the preview must end the review whatever comes
// back — also a failure before cvs ran, which carries no directory
// outcome. The review used to stay in "running", where every key is
// refused (audit 2026-12-07, B4).
func TestForceUpdateFromPreviewAlwaysEndsTheRun(t *testing.T) {
	app, _ := reviewTestApp(t)
	model, _ := app.Update(forceUpdateMsg{paths: []string{"."}})
	running := model.(App)
	if running.updateReview.phase != reviewRunning {
		t.Fatalf("after the confirmed force update: phase %d, want reviewRunning", running.updateReview.phase)
	}
	model, _ = running.Update(actionDoneMsg{paths: []string{"."}, err: errors.New("path escapes the working copy")})
	if after := model.(App); after.updateReview.phase == reviewRunning {
		t.Error("the review is still running after the force update came back failed")
	}
}

// Files scheduled for removal (R) or addition (A) are part of the
// preview: an update leaves them as they are, and a dry run that names
// nothing else is not "no local changes". A removal counts as a local
// change "server wins" would undo; an addition does not.
func TestReviewListsScheduledRemovalsAndAdditions(t *testing.T) {
	dry := cvs.ParseUpdate("R sub/gone.txt\nA sub/fresh.txt\n", "", "")
	got := previewEntries(dry)
	if len(got) != 2 || got["sub/gone.txt"] != "R" || got["sub/fresh.txt"] != "A" {
		t.Fatalf("previewEntries = %v, want the R and the A file", got)
	}
	r := updateReview{phase: reviewPreview, target: ".", entries: got}
	if bar := r.barText("./", time.Time{}); !strings.Contains(bar, "1 R · 1 A") || !strings.Contains(bar, "U:server wins") {
		t.Errorf("preview bar = %q, want the two counts and the server-wins key", bar)
	}
	if (updateReview{entries: map[string]string{"a": "A"}}).hasLocalChanges() {
		t.Error("hasLocalChanges = true with only an added file, which server wins leaves alone")
	}
	_, files, subDirs := r.listing(func(string) (int64, bool) { return 0, false })
	if len(files) != 0 || len(subDirs) != 1 || len(subDirs[0].Files) != 2 {
		t.Fatalf("listing = %v %v, want both files under sub", files, subDirs)
	}
	for _, f := range subDirs[0].Files {
		if f.Path == "sub/gone.txt" && f.ServerOnly {
			t.Error("the removed file is listed as existing only on the server")
		}
	}
	r.phase = reviewResult
	if bar := r.barText("./", time.Time{}); !strings.Contains(bar, "2 kept") {
		t.Errorf("result bar = %q, want both files counted as kept", bar)
	}
}
