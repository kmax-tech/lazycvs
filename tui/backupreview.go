package tui

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/kmax-tech/lazycvs/cvs"
	"github.com/kmax-tech/lazycvs/fs"
)

// The backup review is how lazycvs deletes backups (<file>.lazycvs-backup):
// not at once and not from a dialog, but from a list in the main view.
// `X` on a directory lists every backup below it in the file pane, each
// with its size and how it stands to the file it was copied from
// (identical, differs, no original, not checked). The identical ones
// are selected; Space changes the selection. `D` asks once and then
// deletes the selected backups for good, comparing each again first.
// The list then shows what was deleted, skipped and what failed.
//
// It is the update review's sibling (updatereview.go) with a state of
// its own: backupReview. While it is open the file pane lists the
// review's files (listing), the key bar's second line says what is
// listed and which keys answer it (barText), and only keys that look
// at things pass through (handleBackupReviewKey). cvs's own copies
// (.#<file>.<rev>) are not part of it.

// backupPhase is where a backup review stands.
type backupPhase int

const (
	backupsOff       backupPhase = iota // no review
	backupsSearching                    // the search and the comparisons run
	backupsListed                       // the backups are listed, the selection is open
	backupsDeleting                     // the confirmed deletion runs
	backupsDone                         // the deletion is over, its outcome is listed
)

// backupOutcome is what the deletion did with one selected backup; it
// is the word the result lists the backup with.
type backupOutcome string

const (
	backupDeleted backupOutcome = "deleted"
	// backupSkipped: the backup, or its comparison with the original,
	// was no longer what the list showed when it was selected.
	backupSkipped backupOutcome = "skipped"
	backupFailed  backupOutcome = "failed"
)

// backupReview is the state of one backup review. The zero value is
// "no review".
type backupReview struct {
	phase backupPhase
	// dir is the directory the backups were searched below, relative to
	// the working copy ("." for the working copy itself). It stays
	// fixed for the whole review, wherever the tree cursor goes.
	dir string
	// copies are the backups found, as they were when the list was
	// built; their paths are relative to the working copy.
	copies []fs.BackupCopy
	// unreadable are the directories below dir the search could not
	// read. While it is not empty the list is incomplete.
	unreadable []string
	// overlay is what the file pane shows on top of the rows: the
	// selection (overlay.selected), the word per backup, the shift of
	// the names. The file list toggles the selection itself.
	overlay *listOverlay
	// outcomes maps each backup the deletion was asked for to what
	// happened (phase backupsDone).
	outcomes map[string]backupOutcome
	// viewBefore and filterBefore are the file pane's view mode and
	// status filter from before the review, put back when it closes.
	viewBefore   FileViewMode
	filterBefore bool
}

// active reports whether a backup review is going on, in any phase.
func (r backupReview) active() bool { return r.phase != backupsOff }

// listsFiles reports whether the file pane shows the review's backups
// instead of a directory: from the moment the search is back.
func (r backupReview) listsFiles() bool { return r.phase >= backupsListed }

// incomplete reports whether the search could not read every directory.
func (r backupReview) incomplete() bool { return len(r.unreadable) > 0 }

// selectedCopies returns the backups that are selected, in list order.
func (r backupReview) selectedCopies() []fs.BackupCopy {
	var out []fs.BackupCopy
	for _, c := range r.copies {
		if r.overlay.selected[c.Path] {
			out = append(out, c)
		}
	}
	return out
}

// preselected is the selection a new list starts with: the backups
// that are byte for byte their original, the only ones whose deletion
// loses nothing. A backup that differs, has no original or could not
// be compared is left for the user to select.
func preselected(copies []fs.BackupCopy) map[string]bool {
	selected := make(map[string]bool)
	for _, c := range copies {
		if c.Comparison == fs.BackupIdentical {
			selected[c.Path] = true
		}
	}
	return selected
}

// notes is the word each listed row carries: the comparison with the
// original while the selection is open, the outcome after the deletion.
func (r backupReview) notes() map[string]string {
	notes := make(map[string]string)
	if r.phase == backupsDone {
		for path, outcome := range r.outcomes {
			notes[path] = string(outcome)
		}
		return notes
	}
	for _, c := range r.copies {
		notes[c.Path] = c.Comparison.String()
	}
	return notes
}

// listed returns the backups the file pane lists: all that were found,
// and after the deletion those it was asked for.
func (r backupReview) listed() []fs.BackupCopy {
	if r.phase != backupsDone {
		return r.copies
	}
	var out []fs.BackupCopy
	for _, c := range r.copies {
		if _, asked := r.outcomes[c.Path]; asked {
			out = append(out, c)
		}
	}
	return out
}

// listing builds the file pane's content for the review: the directory,
// the backups directly in it, and one group per subdirectory directly
// below it holding the backups anywhere under that subdirectory.
func (r backupReview) listing() (dir string, files []cvs.FileEntry, subDirs []SubDirGroup) {
	var entries []cvs.FileEntry
	for _, c := range r.listed() {
		entries = append(entries, cvs.FileEntry{Path: c.Path, Size: c.Size})
	}
	files, subDirs = groupBelow(r.dir, entries)
	return r.dir, files, subDirs
}

// incompleteWarning says that the search left directories out, and how
// many; "" when it read them all.
func (r backupReview) incompleteWarning() string {
	if !r.incomplete() {
		return ""
	}
	return fmt.Sprintf("Search incomplete: %s could not be read", countLabel(len(r.unreadable), "folder"))
}

// barText is the key bar's second line during a backup review: what is
// listed, then the keys that answer it. label is the directory's
// display name.
func (r backupReview) barText(label string) string {
	switch r.phase {
	case backupsSearching:
		return "Looking for backups below " + label + "…  esc:cancel"
	case backupsListed:
		var identical, differing, noOriginal, notChecked int
		for _, c := range r.copies {
			switch c.Comparison {
			case fs.BackupIdentical:
				identical++
			case fs.BackupDiffers:
				differing++
			case fs.BackupOriginalMissing:
				noOriginal++
			default:
				notChecked++
			}
		}
		text := "Backups below " + label + " — " + joinCounts(
			countPart{identical, fs.BackupIdentical.String()}, countPart{differing, "differing"},
			countPart{noOriginal, fs.BackupOriginalMissing.String()}, countPart{notChecked, fs.BackupNotCompared.String()})
		if warning := r.incompleteWarning(); warning != "" {
			text = "⚠ " + warning + " — " + text
		}
		return text + fmt.Sprintf("  %d selected  space:select  D:delete selected…  </>:long names  esc:close", len(r.overlay.selected))
	case backupsDeleting:
		return "Deleting backups below " + label + "…"
	case backupsDone:
		var deleted, skipped, failed int
		for _, outcome := range r.outcomes {
			switch outcome {
			case backupDeleted:
				deleted++
			case backupSkipped:
				skipped++
			case backupFailed:
				failed++
			}
		}
		return "Backups below " + label + " — " + joinCounts(
			countPart{deleted, "deleted"}, countPart{skipped, "skipped (changed since listed)"},
			countPart{failed, "failed (see Console)"}) + "  esc:close"
	}
	return ""
}

// ── The backup review in the app ────────────────────────────────────

// backupsFoundMsg carries the search a backup review asked for.
type backupsFoundMsg struct {
	dir        string
	copies     []fs.BackupCopy // paths relative to the working copy
	unreadable []string        // likewise
	err        error
	gen        uint64
}

// findBackupsCmd searches the backups below dir and compares each with
// its original, off the main goroutine. It only reads.
func findBackupsCmd(workDir, dir string, gen uint64) tea.Cmd {
	return func() tea.Msg {
		msg := backupsFoundMsg{dir: dir, gen: gen}
		found, err := fs.FindBackupCopies(filepath.Join(workDir, dir), false)
		if err != nil {
			msg.err = err
			return msg
		}
		for _, abs := range found.Copies {
			c := fs.InspectBackup(abs)
			if c.Path, err = filepath.Rel(workDir, abs); err != nil {
				msg.err = err
				return msg
			}
			msg.copies = append(msg.copies, c)
		}
		for _, abs := range found.Unreadable {
			rel, err := filepath.Rel(workDir, abs)
			if err != nil {
				msg.err = err
				return msg
			}
			msg.unreadable = append(msg.unreadable, rel)
		}
		return msg
	}
}

// startBackupReview is `X` on dir: it starts the search for the backups
// below dir. Nothing is listed, and nothing can be deleted, before the
// search is back (handleBackupsFound).
func (m *App) startBackupReview(dir string) tea.Cmd {
	if err := validatePaths(m.exec, dir); err != nil {
		return m.setResult(fmt.Sprintf("✗ %v", err), false)
	}
	m.backups = backupReview{phase: backupsSearching, dir: dir}
	m.setProgress("⟳ Looking for backups below " + m.targetLabel(dir) + "…")
	return findBackupsCmd(m.exec.WorkDir, dir, m.rootGen)
}

// handleBackupsFound puts the search's result on screen:
//
//	0 a result nobody waits for any more (other working copy, review
//	  cancelled) is dropped
//	1 the search failed: the review ends, the banner says why
//	2 every directory the search could not read becomes a console line
//	3 no backup found: the review ends, the banner says so, and that
//	  the search was incomplete if it was
//	4 otherwise the backups are listed, the identical ones selected
func (m *App) handleBackupsFound(msg backupsFoundMsg) tea.Cmd {
	if m.staleRoot(msg.gen) || m.backups.phase != backupsSearching || m.backups.dir != msg.dir { // 0
		return nil
	}
	label := m.targetLabel(msg.dir)
	if msg.err != nil { // 1
		m.backups = backupReview{}
		return m.setResult(fmt.Sprintf("✗ Looking for backups below %s: %v", label, msg.err), false)
	}
	for _, p := range msg.unreadable { // 2
		m.cmdLog.LogFileOp("read "+p+"  # looking for backups", errors.New("could not be read"))
	}
	m.backups.unreadable = msg.unreadable
	if len(msg.copies) == 0 { // 3
		warning := m.backups.incompleteWarning()
		m.backups = backupReview{}
		if warning != "" {
			return m.setResult(fmt.Sprintf("⚠ No %s files found below %s — %s, see Console", backupSuffix, label, warning), false)
		}
		return m.setResult(fmt.Sprintf("No %s files below %s", backupSuffix, label), true)
	}
	// 4
	m.backups.phase = backupsListed
	m.backups.copies = msg.copies
	m.backups.overlay = &listOverlay{selected: preselected(msg.copies)}
	m.backups.viewBefore, m.backups.filterBefore = m.filelist.viewMode, m.filelist.changedOnly
	// Grouped by subdirectory, so the names stay short; no status
	// filter, because a backup carries no status and would be hidden.
	m.filelist.viewMode, m.filelist.changedOnly = FileViewTree, false
	m.activeTab = TabTree
	m.focus = PanelRight
	m.updateFileList()
	for i := range m.filelist.subDirs {
		m.filelist.subDirs[i].Expanded = true
	}
	if warning := m.backups.incompleteWarning(); warning != "" {
		return m.setResult("⚠ "+warning+" — see Console", false)
	}
	m.clearProgress()
	return nil
}

// setBackupFileList fills the file pane from the backup review instead
// of from a directory.
func (m *App) setBackupFileList() {
	m.sticky = cvs.ReadSticky(filepath.Join(m.exec.WorkDir, m.backups.dir))
	m.backups.overlay.notes = m.backups.notes()
	m.filelist.overlay = m.backups.overlay
	m.filelist.SetFiles(m.backups.listing())
}

// closeBackupReview ends the review and gives the file pane back: the
// view mode and status filter from before, and the directory under the
// tree cursor.
func (m *App) closeBackupReview() {
	m.dropBackupReview()
	m.updateFileList()
}

// dropBackupReview forgets the review without rebuilding the file pane
// — for a change of working copy, which builds a new pane itself.
func (m *App) dropBackupReview() {
	if m.backups.listsFiles() {
		m.filelist.viewMode, m.filelist.changedOnly = m.backups.viewBefore, m.backups.filterBefore
	}
	m.filelist.overlay = nil
	m.backups = backupReview{}
}

// backupReviewAllows lists the keys that stay free during a backup
// review: moving around and looking at a file (in the editor, the
// opener, the file manager). Everything else that is not an answer to
// the review is refused.
var backupReviewAllows = []*key.Binding{
	&keys.Up, &keys.Down, &keys.Left, &keys.Right, &keys.Top, &keys.Bottom,
	&keys.PageUp, &keys.PageDown, &keys.Enter,
	&keys.Tab, &keys.BackTab, &keys.FocusL, &keys.FocusR, &keys.FocusC, &keys.FocusUp,
	&keys.Help, &keys.Quit,
	&keys.Edit, &keys.Open, &keys.AltOpen, &keys.Reveal, &keys.CopyPath,
}

// backupNameShiftStep is how many cells `<` and `>` move the names.
const backupNameShiftStep = 8

// handleBackupReviewKey is the backup review's place in the key chain,
// beside the update review's. It answers the review's own keys (space,
// D, <, >, esc), lets backupReviewAllows through and refuses the rest.
// `X`, the key that opened the review, deletes nothing here: only D
// does, and D asks.
func (m *App) handleBackupReviewKey(msg tea.KeyMsg) (tea.Cmd, bool) {
	if !m.backups.active() {
		return nil, false
	}
	label := m.targetLabel(m.backups.dir)
	switch {
	case key.Matches(msg, keys.Escape):
		switch m.backups.phase {
		case backupsDeleting:
			return m.setResult("The backups below "+label+" are being deleted — it cannot be cancelled here", false), true
		case backupsSearching:
			m.backups = backupReview{}
			return m.setResult("Search for backups below "+label+" cancelled", true), true
		case backupsListed:
			m.closeBackupReview()
			return m.setResult("Backups below "+label+" left as they are: nothing deleted", true), true
		}
		m.closeBackupReview()
		return nil, true
	case key.Matches(msg, keys.Space):
		if m.backups.phase != backupsListed {
			return m.backupReviewRefusal(), true
		}
		if m.focus != PanelRight {
			// In the tree, Space would mark files for commit.
			return m.setResult("Select backups in the list on the right (C-l)", false), true
		}
		return nil, false // the file list toggles the review's selection
	case key.Matches(msg, keys.ScrollLeft), key.Matches(msg, keys.ScrollRight):
		if !m.backups.listsFiles() {
			return m.backupReviewRefusal(), true
		}
		step := backupNameShiftStep
		if key.Matches(msg, keys.ScrollLeft) {
			step = -step
		}
		m.backups.overlay.shift = max(0, m.backups.overlay.shift+step)
		return nil, true
	case key.Matches(msg, keys.Remove):
		if m.backups.phase != backupsListed {
			return m.backupReviewRefusal(), true
		}
		selected := m.backups.selectedCopies()
		if len(selected) == 0 {
			return m.setResult("No backup selected — space selects the one under the cursor", false), true
		}
		onlyCopies := 0
		for _, c := range selected {
			if c.Comparison != fs.BackupIdentical {
				onlyCopies++
			}
		}
		m.dialog.OpenDeleteBackups(len(selected), onlyCopies, label)
		return nil, true
	}
	for _, allowed := range backupReviewAllows {
		if key.Matches(msg, *allowed) {
			return nil, false
		}
	}
	return m.backupReviewRefusal(), true
}

// backupReviewRefusal is the banner for a key the backup review does
// not let through; it names the keys that end the current phase.
func (m *App) backupReviewRefusal() tea.Cmd {
	switch m.backups.phase {
	case backupsListed:
		return m.setResult("Backup list open: space selects, D deletes the selected backups, esc closes", false)
	case backupsDone:
		return m.setResult("Close the result first: esc", false)
	case backupsDeleting:
		return m.setResult("The backups are still being deleted", false)
	}
	return m.setResult("Still looking for backups: esc cancels", false)
}

// backupResult is what the deletion did with one backup.
type backupResult struct {
	path    string // relative to the working copy
	outcome backupOutcome
	err     error // why it failed; nil otherwise
}

// backupsDeletedMsg carries the outcome of a confirmed deletion.
type backupsDeletedMsg struct {
	results []backupResult
	gen     uint64
}

// deleteBackupsCmd deletes the backups in seen (paths relative to
// workDir), off the main goroutine. Each is inspected again first: one
// that is no longer what seen recorded — another comparison with its
// original, another size or modification time — is skipped, because
// the selection was made on what the list showed.
// Side effects: removes files.
func deleteBackupsCmd(workDir string, seen []fs.BackupCopy, gen uint64) tea.Cmd {
	return func() tea.Msg {
		msg := backupsDeletedMsg{gen: gen}
		for _, was := range seen {
			abs := filepath.Join(workDir, was.Path)
			result := backupResult{path: was.Path, outcome: backupDeleted}
			if now := fs.InspectBackup(abs); !now.SameAs(was) {
				result.outcome = backupSkipped
			} else if err := os.Remove(abs); err != nil {
				result.outcome, result.err = backupFailed, err
			}
			msg.results = append(msg.results, result)
		}
		return msg
	}
}

// deleteSelectedBackups is the yes to the question D asked: the
// selected backups are deleted, and the review waits for the outcome.
func (m *App) deleteSelectedBackups() tea.Cmd {
	if m.backups.phase != backupsListed {
		return nil
	}
	seen := m.backups.selectedCopies()
	paths := make([]string, len(seen))
	for i, c := range seen {
		paths[i] = c.Path
	}
	if err := validatePaths(m.exec, paths...); err != nil {
		return m.setResult(fmt.Sprintf("✗ %v", err), false)
	}
	m.backups.phase = backupsDeleting
	m.setProgress(fmt.Sprintf("⟳ Deleting %s…", countLabel(len(seen), "backup")))
	return deleteBackupsCmd(m.exec.WorkDir, seen, m.rootGen)
}

// handleBackupsDeleted lists the outcome of the deletion (a skipped
// backup is one that changed, or vanished, since it was listed): what was
// deleted, what was skipped because it had changed since it was listed,
// and what failed (each failure and each skip is a console line).
// Side effects: drops the marks of deleted files, writes the console
// log, starts a status refresh of the directories that lost a file.
func (m *App) handleBackupsDeleted(msg backupsDeletedMsg) tea.Cmd {
	if m.staleRoot(msg.gen) || m.backups.phase != backupsDeleting {
		// Nobody waits for the outcome any more (the working copy was
		// changed while the deletion ran), but the files are gone: the
		// console says so.
		deleted := 0
		for _, r := range msg.results {
			if r.outcome == backupDeleted {
				deleted++
			}
		}
		if deleted > 0 {
			m.cmdLog.LogFileOp(fmt.Sprintf("rm %s  # *%s, in the working copy open before", countLabel(deleted, "backup"), backupSuffix), nil)
		}
		return nil
	}
	label := m.targetLabel(m.backups.dir)
	outcomes := make(map[string]backupOutcome, len(msg.results))
	var deleted []string
	var skipped, failed int
	marksChanged := false
	for _, r := range msg.results {
		outcomes[r.path] = r.outcome
		switch r.outcome {
		case backupDeleted:
			deleted = append(deleted, r.path)
			if m.filelist.marked[r.path] {
				delete(m.filelist.marked, r.path)
				marksChanged = true
			}
		case backupSkipped:
			skipped++
			m.cmdLog.LogFileOp("rm "+r.path+"  # delete backup", errors.New("skipped: changed since it was listed"))
		case backupFailed:
			failed++
			m.cmdLog.LogFileOp("rm "+r.path+"  # delete backup", r.err)
		}
	}
	if len(deleted) > 0 {
		m.cmdLog.LogFileOp(fmt.Sprintf("rm %s below %s  # *%s", countLabel(len(deleted), "backup"), label, backupSuffix), nil)
	}
	if marksChanged {
		m.markedTab.Refresh(m.filelist.marked, m.resolveFileStatus)
	}
	m.backups.phase = backupsDone
	m.backups.outcomes = outcomes
	m.backups.overlay.selected = make(map[string]bool)
	m.updateFileList()

	summary := joinCounts(countPart{len(deleted), "deleted"}, countPart{skipped, "skipped"}, countPart{failed, "failed"})
	var notifyCmd tea.Cmd
	if skipped+failed > 0 {
		notifyCmd = m.setResult("⚠ Backups below "+label+": "+summary+" — see Console", false)
	} else {
		notifyCmd = m.setResult("✓ Backups below "+label+": "+summary, true)
	}
	if len(deleted) == 0 {
		return notifyCmd
	}
	return tea.Batch(notifyCmd, m.refreshStatusForPaths(deleted))
}

// groupBelow sorts entries (paths relative to the working copy, all
// below dir) into the shape the file pane lists a directory in: the
// entries directly in dir, and one group per subdirectory directly
// below dir holding the entries anywhere under that subdirectory. Both
// are sorted by path. The groups carry no counts.
func groupBelow(dir string, entries []cvs.FileEntry) (files []cvs.FileEntry, subDirs []SubDirGroup) {
	prefix := dirPrefix(dir)
	groups := make(map[string]*SubDirGroup)
	for _, entry := range entries {
		rel := strings.TrimPrefix(entry.Path, prefix)
		slash := strings.Index(rel, "/")
		if slash < 0 {
			files = append(files, entry)
			continue
		}
		name := rel[:slash]
		g := groups[name]
		if g == nil {
			g = &SubDirGroup{Name: name, Path: prefix + name}
			groups[name] = g
		}
		g.Files = append(g.Files, entry)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	for _, g := range groups {
		sort.Slice(g.Files, func(i, j int) bool { return g.Files[i].Path < g.Files[j].Path })
		subDirs = append(subDirs, *g)
	}
	sort.Slice(subDirs, func(i, j int) bool { return subDirs[i].Path < subDirs[j].Path })
	return files, subDirs
}
