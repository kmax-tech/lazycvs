package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/kmax-tech/lazycvs/cvs"
)

// The update review is how lazycvs shows what an update of a directory
// would do, and afterwards what it did: in the main view, not in a
// dialog. While it is open the file pane lists exactly the files the
// update touches (listing), the key bar asks the question or states
// the result (barText), and only keys that look at things pass through
// (updateReviewAllows).
//
// updateReview is the one place that knows a review is going on. It
// answers "what does this update do, or what did it do"; App.statusMap
// keeps answering "how does the working copy stand now". After an
// update the fetched files are clean in statusMap and still listed
// here as fetched, until the review is closed.

// reviewPhase is where a review stands.
type reviewPhase int

const (
	reviewOff     reviewPhase = iota // no review
	reviewAsking                     // the dry run is on its way
	reviewPreview                    // the dry run is listed, the question is open
	reviewRunning                    // the update (or force update) runs; no key starts a second one
	reviewResult                     // the update is done, its outcome is listed
)

// updateReview is the state of one review. The zero value is "no
// review".
type updateReview struct {
	phase reviewPhase
	// target is the directory the update is for, relative to the
	// working copy ("." for the working copy itself). It stays fixed
	// for the whole review, wherever the tree cursor goes.
	target string
	// entries maps each file the update touches to its code. In the
	// preview: U newer on the server, M changed locally, C conflict,
	// ! blocked by a local file not in CVS, + a directory the dry run
	// skipped (cvs would have to create it, so what the update does
	// below it is not previewed; local files there can block it). In the result: U fetched,
	// M changed locally and kept, C now in conflict.
	entries map[string]string
	// err is why the update stopped early; entries then holds what it
	// had changed up to that point.
	err error
	// forced marks the result of a force update ("server wins");
	// backups is how many files with conflict markers it replaced,
	// each kept as <file>.lazycvs-backup.
	forced  bool
	backups int
	// started is when the run began (phase reviewRunning), for the
	// elapsed time in the bar.
	started time.Time
}

// active reports whether a review is going on, in any phase.
func (r updateReview) active() bool { return r.phase != reviewOff }

// listsFiles reports whether the file pane shows the review's files
// instead of a directory: from the moment there is something to list.
func (r updateReview) listsFiles() bool { return r.phase >= reviewPreview }

// hasLocalChanges reports whether the preview holds files a plain
// update would not simply replace (M, C, or R: a scheduled removal) —
// the case in which "server wins" is a different action from "update".
// A file scheduled for addition (A) does not count: "server wins"
// leaves it alone as well.
func (r updateReview) hasLocalChanges() bool {
	c := countEntries(r.entries)
	return c.modified+c.conflicts+c.removed > 0
}

// previewEntries turns a dry run into review entries. Unknown files
// (`?`) are left out: an update does not touch them. Files scheduled
// for removal or addition (R, A) are listed although an update leaves
// them alone too: they are local changes, and a preview without them
// would call a working copy that has only those "up to date".
func previewEntries(dry *cvs.UpdateResult) map[string]string {
	entries := updateEntries(dry)
	for _, f := range dry.InTheWay {
		entries[f.Path] = "!"
	}
	for _, dir := range dry.NewDirs {
		entries[dir] = "+"
	}
	return entries
}

// updateEntries turns the output of a finished update into review
// entries. A nil result (cvs could not be started) gives none.
func updateEntries(done *cvs.UpdateResult) map[string]string {
	entries := make(map[string]string)
	if done == nil {
		return entries
	}
	for _, f := range done.Updated {
		entries[f.Path] = "U"
	}
	for _, f := range done.Modified {
		entries[f.Path] = "M"
	}
	for _, f := range done.Conflicts {
		entries[f.Path] = "C"
	}
	for _, f := range done.Added {
		entries[f.Path] = "A"
	}
	for _, f := range done.Removed {
		entries[f.Path] = "R"
	}
	return entries
}

// forceEntries turns the outcome of a force update into review
// entries: every replaced file is one the server's version was fetched
// for.
func forceEntries(o revertOutcome) map[string]string {
	entries := make(map[string]string, len(o.fetched)+len(o.conflictsReplaced))
	for _, p := range o.fetched {
		entries[p] = "U"
	}
	for _, p := range o.conflictsReplaced {
		entries[p] = "U"
	}
	return entries
}

// reviewCounts is how many entries carry each code, in the order the
// bar names them.
type reviewCounts struct {
	fetched, modified, conflicts, removed, added, blocked, newDirs int
}

func countEntries(entries map[string]string) reviewCounts {
	var c reviewCounts
	for _, code := range entries {
		switch code {
		case "U":
			c.fetched++
		case "M":
			c.modified++
		case "C":
			c.conflicts++
		case "R":
			c.removed++
		case "A":
			c.added++
		case "!":
			c.blocked++
		case "+":
			c.newDirs++
		}
	}
	return c
}

// newDirWord names n directories the dry run skipped, for the bar.
func newDirWord(n int) string {
	if n == 1 {
		return "new dir, not previewed"
	}
	return "new dirs, not previewed"
}

// countPart is one count with the word for it ("2", "fetched").
type countPart struct {
	n    int
	word string
}

// joinCounts renders the non-zero parts as "2 U · 1 M".
func joinCounts(parts ...countPart) string {
	var out []string
	for _, p := range parts {
		if p.n > 0 {
			out = append(out, fmt.Sprintf("%d %s", p.n, p.word))
		}
	}
	return strings.Join(out, " · ")
}

// barText is the key bar's second line during a review: what is being
// asked or what happened, then the keys that answer it. label is the
// target's display name; now is for the elapsed time of a running
// update. The keys are the ones the action has
// everywhere: u update, U force update.
func (r updateReview) barText(label string, now time.Time) string {
	c := countEntries(r.entries)
	switch r.phase {
	case reviewAsking:
		return "Update " + label + " — asking the server…  esc:cancel"
	case reviewPreview:
		text := "Update " + label + " — " + joinCounts(
			countPart{c.fetched, "U"}, countPart{c.modified, "M"},
			countPart{c.conflicts, "C"}, countPart{c.removed, "R"}, countPart{c.added, "A"},
			countPart{c.blocked, "blocked"},
			countPart{c.newDirs, newDirWord(c.newDirs)}) + "  u:update"
		if r.hasLocalChanges() {
			text += "  U:server wins"
		}
		return text + "  esc:cancel"
	case reviewRunning:
		text := "Updating " + label + "…"
		if r.forced {
			text = "Fetching the server version of " + label + "…"
		}
		if !r.started.IsZero() {
			text += fmt.Sprintf(" %d s", int(now.Sub(r.started).Seconds()))
		}
		return text
	case reviewResult:
		// kept: every local change the update left as it was.
		done := joinCounts(
			countPart{c.fetched, "fetched"}, countPart{c.modified + c.removed + c.added, "kept"},
			countPart{c.conflicts, "conflict"}, countPart{c.blocked, "blocked"},
			countPart{r.backups, backupSuffix})
		what, ok := "Update of ", "Updated "
		if r.forced {
			what, ok = "Server version of ", "Server version of "
		}
		if r.err != nil {
			return what + label + " failed: " + r.err.Error() + " — " + done + " before that  esc:close"
		}
		return ok + label + " — " + done + "  esc:close"
	}
	return ""
}

// fetchedMark is how the result lists a file whose server version was
// fetched. Not U: everywhere else U says "newer on the server, not
// fetched yet", and the same letter for "done" read as "still to do".
const fetchedMark = "✓"

// shownCode is the code a row carries on screen for an entry's code:
// the code itself, except for a fetched file in the result.
func (r updateReview) shownCode(code string) string {
	if r.phase == reviewResult && code == "U" {
		return fetchedMark
	}
	return code
}

// listing builds the file pane's content for the review: the target
// directory, its own affected files, and one group per subdirectory
// directly below it holding the affected files anywhere under that
// subdirectory — the shape updateFileListForDir produces from disk.
// Entries outside the target are not listed. sizeOf returns a file's
// size, or false when it is not on disk (a file that exists only on
// the server, or one scheduled for removal, which is gone locally and
// not marked as server-only).
func (r updateReview) listing(sizeOf func(path string) (int64, bool)) (dir string, files []cvs.FileEntry, subDirs []SubDirGroup) {
	var entries []cvs.FileEntry
	for path, code := range r.entries {
		if !pathUnder(r.target, path) {
			continue
		}
		size, onDisk := sizeOf(path)
		entries = append(entries, cvs.FileEntry{Path: path, Status: r.shownCode(code), Size: size, ServerOnly: !onDisk && code != "R", IsDir: code == "+"})
	}
	files, subDirs = groupBelow(r.target, entries)
	// The groups count by the entries' own codes, not by the codes shown.
	for i := range subDirs {
		for _, f := range subDirs[i].Files {
			addStatusToCount(&subDirs[i].Counts, r.entries[f.Path])
		}
	}
	return r.target, files, subDirs
}

// ── The review in the app ───────────────────────────────────────────

// updatePreviewMsg carries the dry run a review asked for.
type updatePreviewMsg struct {
	target string
	result *cvs.UpdateResult
	err    error
	gen    uint64
}

// previewUpdateCmd asks the server what `cvs update -d -P target` would
// change (`cvs -n -q update -d -P target`, nothing is written) and
// returns an updatePreviewMsg. An aborted cvs (server unreachable) is
// an error, not an empty preview.
func previewUpdateCmd(exec *cvs.CVSExecutor, gen uint64, target string) tea.Cmd {
	return func() tea.Msg {
		msg := updatePreviewMsg{target: target, gen: gen}
		if err := exec.ValidatePath(target); err != nil {
			msg.err = err
			return msg
		}
		r, err := exec.RunReadOnly("-n", "-q", "update", "-d", "-P", target)
		if msg.err = cvs.Failure(r, err); msg.err == nil {
			msg.result = cvs.ParseUpdate(r.Stdout, r.Stderr, "")
		}
		return msg
	}
}

// previewUpdate begins the review of an update of the directory
// target: the one entry for the `u` key on a directory and for
// `-action update`.
// Side effects: starts a review in phase reviewAsking, switches to the
// Files tab.
func (m *App) previewUpdate(target string) tea.Cmd {
	m.updateReview = updateReview{phase: reviewAsking, target: target}
	m.activeTab = TabTree
	return previewUpdateCmd(m.exec, m.rootGen, target)
}

// handleUpdatePreview takes the dry run of a review: an error or an
// empty dry run ends the review with a banner, anything else opens the
// preview. A dry run nobody waits for any more (the review was
// cancelled, or belongs to another working copy) is dropped.
func (m *App) handleUpdatePreview(msg updatePreviewMsg) tea.Cmd {
	if m.staleRoot(msg.gen) || m.updateReview.phase != reviewAsking || m.updateReview.target != msg.target {
		return nil
	}
	label := m.targetLabel(msg.target)
	if msg.err != nil {
		m.updateReview = updateReview{}
		return m.setResult(actionFailure("Update check", label, msg.err), false)
	}
	entries := previewEntries(msg.result)
	if len(entries) == 0 {
		m.updateReview = updateReview{}
		return m.setResult("✓ "+label+" is up to date: nothing newer on the server, no local changes", true)
	}
	m.applyDryRun(msg.target, msg.result)
	m.showUpdateReview(updateReview{phase: reviewPreview, target: msg.target, entries: entries})
	return nil
}

// showUpdateReview puts a review with files to list on screen: the file pane
// switches to the review's listing in the flat view and takes the
// focus. The file list keeps the view mode from before — once, so a
// preview that turns into a result still returns to what the user had
// (lendView).
// Side effects: replaces m.updateReview, changes the file pane's view mode,
// tab and focus, rebuilds the file list.
func (m *App) showUpdateReview(next updateReview) {
	// Only the view mode changes; the status filter is passed on as
	// the user has it.
	m.filelist.lendView(listView{mode: FileViewFlat, changedOnly: m.filelist.changedOnly})
	m.updateReview = next
	m.activeTab = TabTree
	m.focus = PanelRight
	m.updateFileList()
}

// closeUpdateReview ends the review and gives the file pane back: the view
// mode from before, and the directory under the tree cursor.
func (m *App) closeUpdateReview() {
	m.dropUpdateReview()
	m.updateFileList()
}

// setUpdateFileList fills the file pane from the review instead of
// from a directory. Side effects: reads file sizes from disk.
func (m *App) setUpdateFileList() {
	m.sticky = cvs.ReadSticky(filepath.Join(m.exec.WorkDir, m.updateReview.target))
	dir, files, subDirs := m.updateReview.listing(func(path string) (int64, bool) {
		info, err := os.Stat(filepath.Join(m.exec.WorkDir, path))
		if err != nil {
			return 0, false
		}
		return info.Size(), true
	})
	m.filelist.SetFiles(dir, files, subDirs)
}

// awaits reports whether the review is waiting for the outcome of a
// run on paths: it is running, and paths is its target.
func (r updateReview) awaits(paths []string) bool {
	return r.phase == reviewRunning && len(paths) == 1 && paths[0] == r.target
}

// takesRerun reports whether an update of paths is the second run for
// files this review lists as blocked: after the in-the-way dialog the
// app updates those files themselves, not the review's target.
func (r updateReview) takesRerun(paths []string) bool {
	if r.phase != reviewResult || len(paths) == 0 {
		return false
	}
	for _, p := range paths {
		if r.entries[p] != "!" {
			return false
		}
	}
	return true
}

// beginForcedRun is the confirmed "server wins" for paths. When it
// was asked out of this review's preview, the review waits for its
// outcome; a force update of anything else leaves the review alone.
//
// A force update of one directory asked with the plain `U` key, with
// no review open, starts one in the running phase: it can take a
// while, and its outcome is listed in the review anyway.
// Returns the tick that keeps the running line alive, or nil.
func (m *App) beginForcedRun(paths []string) tea.Cmd {
	if len(paths) != 1 {
		return nil
	}
	target := paths[0]
	switch {
	case m.updateReview.phase == reviewPreview && target == m.updateReview.target:
		// A failure to register is in the console; the force update
		// still runs and reports what it could do.
		_ = m.registerLostSubdirs()
		m.updateReview.phase = reviewRunning
		m.updateReview.forced = true
		m.updateReview.started = time.Now()
	case !m.updateReview.active() && m.isDirectory(target):
		m.showUpdateReview(updateReview{phase: reviewRunning, target: target, forced: true, started: time.Now()})
	default:
		return nil
	}
	return reviewTick()
}

// isDirectory reports whether the path, relative to the working copy,
// is a directory on disk. Side effects: reads the filesystem.
func (m *App) isDirectory(path string) bool {
	info, err := os.Stat(filepath.Join(m.exec.WorkDir, path))
	return err == nil && info.IsDir()
}

// reviewTick schedules the next reviewTickMsg.
func reviewTick() tea.Cmd {
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return reviewTickMsg{} })
}

// handleReviewTick keeps a running review alive on screen: the console
// shows the commands finished so far, and being redrawn advances the
// elapsed time in the bar. The ticks stop with the run.
func (m *App) handleReviewTick() tea.Cmd {
	if m.updateReview.phase != reviewRunning {
		return nil
	}
	m.console.refreshContent()
	return reviewTick()
}

// dropUpdateReview forgets the review without rebuilding the file pane — for
// a change of working copy, which builds a new pane itself. The view
// mode from before the review is put back; without a review that
// lists files nothing is lent and nothing changes (returnView).
func (m *App) dropUpdateReview() {
	m.filelist.returnView()
	m.updateReview = updateReview{}
}

// registerLostSubdirs repairs, before an update runs, every directory
// the preview lists as skipped (+) that is in fact checked out and only
// missing from its parent's CVS/Entries (see subdirs.go). Each repair
// is a line in the console. Returns the first failure.
// Side effects: writes CVS/Entries of the parent directories.
func (m *App) registerLostSubdirs() error {
	var dirs []string
	for path, code := range m.updateReview.entries {
		if code == "+" && lostSubdir(m.exec.WorkDir, path) {
			dirs = append(dirs, path)
		}
	}
	sort.Strings(dirs)
	var firstErr error
	for _, dir := range dirs {
		err := registerSubdir(m.exec.WorkDir, dir)
		parent := filepath.Join(filepath.Dir(dir), "CVS", "Entries")
		m.cmdLog.LogFileOp("echo 'D/"+filepath.Base(dir)+"////' >> "+parent+"  # register a checked-out directory its parent had lost", err)
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// runReviewedUpdate is `u` in the preview: the update of the target.
func (m *App) runReviewedUpdate() tea.Cmd {
	if err := m.registerLostSubdirs(); err != nil {
		return m.setResult(actionFailure("Update", m.targetLabel(m.updateReview.target), err), false)
	}
	m.updateReview.phase = reviewRunning
	m.updateReview.started = time.Now()
	return tea.Batch(updatePathsCmd(m.exec, []string{m.updateReview.target}), reviewTick())
}

// finishReviewedUpdate takes the outcome of an update that ran from a
// review and lists it. Files held back by a local copy stay listed as
// blocked; the re-run after the in-the-way dialog comes through here
// again and replaces them. An update that changed nothing and did not
// fail ends the review with a banner instead of an empty list.
func (m *App) finishReviewedUpdate(msg updateDoneMsg) tea.Cmd {
	entries := updateEntries(msg.result)
	if m.updateReview.phase == reviewResult {
		// The re-run: keep what the first run did.
		for p, code := range m.updateReview.entries {
			if _, again := entries[p]; !again && code != "!" {
				entries[p] = code
			}
		}
	}
	for _, p := range msg.inTheWay {
		entries[p] = "!"
	}
	label := m.targetLabel(m.updateReview.target)
	if len(entries) == 0 {
		m.closeUpdateReview()
		if msg.err != nil {
			return m.setResult(actionFailure("Update", label, msg.err), false)
		}
		return m.setResult("✓ Updated "+label+": nothing changed", true)
	}
	m.showUpdateReview(updateReview{phase: reviewResult, target: m.updateReview.target, entries: entries, err: msg.err})
	m.clearProgress()
	return nil
}

// finishForceUpdate lists what a force update of a directory replaced.
// It may come out of a preview (`U` there) or straight from the `U`
// key. With nothing replaced there is nothing to list: the review
// closes, and the banner says the directory already matched the
// server, or why the force update failed.
func (m *App) finishForceUpdate(target string, o revertOutcome, err error) tea.Cmd {
	entries := forceEntries(o)
	label := m.targetLabel(target)
	if len(entries) == 0 {
		m.closeUpdateReview()
		if err != nil {
			return m.setResult(actionFailure("Force update", label, err), false)
		}
		return m.setResult("✓ "+label+" already matched the server: nothing replaced", true)
	}
	m.showUpdateReview(updateReview{
		phase: reviewResult, target: target, entries: entries, err: err,
		forced: true, backups: len(o.conflictsReplaced),
	})
	m.clearProgress()
	return nil
}

// updateReviewAllows lists the keys that stay free during a review: moving
// around and looking at things. Everything else that is not an answer
// to the review is refused — lazycvs itself must not change the
// working copy under an open question.
//
// One deliberate exception: the keys that hand a file to an external
// program (e/E editor and diff tool, o and Ctrl-o openers) are allowed,
// because reading a file is part of deciding (Max, 2026-12-07). An
// editor can save, so the preview is a snapshot; the result after `u`
// shows what really happened.
var updateReviewAllows = []*key.Binding{
	&keys.Up, &keys.Down, &keys.Left, &keys.Right, &keys.Top, &keys.Bottom,
	&keys.PageUp, &keys.PageDown, &keys.Enter,
	&keys.Tab, &keys.BackTab, &keys.FocusL, &keys.FocusR, &keys.FocusC, &keys.FocusUp,
	&keys.Diff, &keys.SideBySide, &keys.ScrollLeft, &keys.ScrollRight,
	&keys.FileView, &keys.CollapseAll,
	&keys.Search, &keys.Help, &keys.Quit,
	&keys.Edit, &keys.EditDiff, &keys.Open, &keys.AltOpen, &keys.Reveal, &keys.CopyPath,
}

// handleUpdateReviewKey is the review's place in the key chain, after dialog
// and search, before the general keys. It answers the review's own
// keys (u, U, esc), lets updateReviewAllows through and refuses the rest.
// Esc with a diff open is left to the general handler, which closes
// the diff; the next Esc reaches the review.
func (m *App) handleUpdateReviewKey(msg tea.KeyMsg) (tea.Cmd, bool) {
	if !m.updateReview.active() {
		return nil, false
	}
	label := m.targetLabel(m.updateReview.target)
	switch {
	case key.Matches(msg, keys.Escape):
		if m.filesLayout == LayoutDiff {
			return nil, false
		}
		switch m.updateReview.phase {
		case reviewRunning:
			return m.setResult("The update of "+label+" is running — it cannot be cancelled here", false), true
		case reviewResult:
			m.closeUpdateReview()
			return nil, true
		}
		// Nothing on disk changed. The counts the dry run put into
		// statusMap stay: files newer on the server are still newer.
		m.closeUpdateReview()
		return m.setResult("Update of "+label+" cancelled: nothing changed", true), true
	case key.Matches(msg, keys.Update):
		if m.updateReview.phase != reviewPreview {
			return m.updateReviewRefusal(), true
		}
		return m.runReviewedUpdate(), true
	case key.Matches(msg, keys.ForceUpdate):
		if m.updateReview.phase != reviewPreview {
			return m.updateReviewRefusal(), true
		}
		if !m.updateReview.hasLocalChanges() {
			// Information, not a failure: shown in the neutral style.
			return m.setResult("Nothing to overwrite in "+label+": no file there is changed locally — press u to update", true), true
		}
		m.dialog.OpenForceUpdate([]string{m.updateReview.target})
		return nil, true
	}
	for _, allowed := range updateReviewAllows {
		if key.Matches(msg, *allowed) {
			return nil, false
		}
	}
	return m.updateReviewRefusal(), true
}

// updateReviewRefusal is the banner for a key the review does not let
// through; it names the keys that end the current phase.
func (m *App) updateReviewRefusal() tea.Cmd {
	switch m.updateReview.phase {
	case reviewPreview:
		return m.setResult("Answer the update first: u update, U server wins, esc cancel", false)
	case reviewResult:
		return m.setResult("Close the update result first: esc", false)
	}
	return m.setResult("The update is still running", false)
}

// applyDryRun brings statusMap in line with a dry run of target, so
// the tree's counts show what the review lists: codes the dry run
// names are set, and codes it could have named (M, C, U, ?) but no
// longer does are dropped below target. A and R, which statusMap takes
// from `cvs status` and not from a dry run (dryRunCodes), and the
// working revisions (baseRevMap) are left alone.
// Side effects: mutates statusMap and tells its consumers
// (statusChanged).
func (m *App) applyDryRun(target string, dry *cvs.UpdateResult) {
	codes := dryRunCodes(dry)
	for path, code := range m.statusMap {
		if !pathUnder(target, path) {
			continue
		}
		if _, named := codes[path]; named {
			continue
		}
		switch code {
		case "M", "C", "U", "?":
			delete(m.statusMap, path)
		}
	}
	for path, code := range codes {
		m.statusMap[path] = code
	}
	m.statusChanged()
}

// dryRunCodes maps every file a dry run names to its status code. The
// one translation from a dry run to statusMap entries.
func dryRunCodes(dry *cvs.UpdateResult) map[string]string {
	codes := make(map[string]string)
	if dry == nil {
		return codes
	}
	for _, f := range dry.Modified {
		codes[f.Path] = "M"
	}
	for _, f := range dry.Conflicts {
		codes[f.Path] = "C"
	}
	for _, f := range dry.Untracked {
		codes[f.Path] = "?"
	}
	for _, f := range dry.Updated {
		codes[f.Path] = "U"
	}
	return codes
}

// reviewTickMsg arrives once a second while a review's run is going.
type reviewTickMsg struct{}
