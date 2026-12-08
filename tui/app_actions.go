package tui

import (
	"fmt"
	"github.com/kmax-tech/lazycvs/config"
	"github.com/kmax-tech/lazycvs/cvs"
	"github.com/kmax-tech/lazycvs/fs"
	"hash/fnv"
	"os"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// User-initiated CVS actions: commit / update / revert / add / ignore /
// remove. Each method either dispatches a tea.Cmd that runs the cvs
// binary in the background, or opens a dialog so the user can confirm /
// supply input. The actual cvs invocation happens inside the returned
// closure; the main goroutine is never blocked.

// backupSuffix is fs.BackupSuffix, the extension of the safety copies
// written before destructive actions (revert, restore-rev), under the
// name this package has always used for it.
const backupSuffix = fs.BackupSuffix

// writeBackupFile copies path's on-disk content to path+backupSuffix.
// Returns true when a backup was written; a path missing on disk is
// not an error (nothing to protect). Logging is the caller's job —
// single-file flows log per file, bulk flows log one summary.
func writeBackupFile(workDir, path string) bool {
	abs := filepath.Join(workDir, path)
	data, err := os.ReadFile(abs)
	if err != nil {
		return false
	}
	return os.WriteFile(abs+backupSuffix, data, 0644) == nil
}

// validatePaths runs every path through the executor's traversal- and
// symlink-escape check. This is the enforcement point for the
// path-validation rule (CLAUDE.md): every action dispatcher that
// accepts working-copy paths calls it before touching cvs or the
// filesystem.
func validatePaths(exec *cvs.CVSExecutor, paths ...string) error {
	for _, p := range paths {
		if err := exec.ValidatePath(p); err != nil {
			// A refusal happens before any cvs command runs, so
			// without this the console — which the failure banner
			// tells the user to consult — had nothing to show. The
			// action was correctly refused and the reason was lost.
			exec.Log.LogFileOp("refused "+p, err)
			return err
		}
	}
	return nil
}

// revertPathsCmd is the async bulk revert shared by the Marked tab
// dispatch and the confirmation-dialog dispatch — one loop, one
// backup pass, so the two flows can't drift apart. statuses decides
// the per-path cvs sequence (see revertOne).
func revertPathsCmd(exec *cvs.CVSExecutor, paths []string, statuses map[string]string) tea.Cmd {
	if err := validatePaths(exec, paths...); err != nil {
		return func() tea.Msg { return actionDoneMsg{paths: paths, err: err} }
	}
	markedBulkPrepareBackups(exec, paths)
	return func() tea.Msg {
		var firstErr error
		var outcome revertOutcome
		for _, p := range paths {
			o, err := revertOne(exec, exec.WorkDir, p, statuses[p])
			if err != nil && firstErr == nil {
				firstErr = err
			}
			outcome = outcome.merged(o)
		}
		return actionDoneMsg{paths: paths, err: firstErr, reverted: outcome}
	}
}

// revertOutcome is what a force update of a directory did to the files
// below it, for the review shown afterwards (finishForceUpdate). A single file leaves it
// empty: the user named that file, there is nothing to list.
type revertOutcome struct {
	// directory is set once a directory was reverted, so "nothing
	// differed from the server" can be told from "only files reverted".
	directory bool
	// fetched are the files cvs wrote from the server: locally modified
	// ones it overwrote (its own copy: .#<file>.<rev>) and ones that
	// were merely out of date.
	fetched []string
	// conflictsReplaced are the files that held conflict markers and
	// were fetched anew; each has a <file>.lazycvs-backup.
	conflictsReplaced []string
}

// merged returns o extended by other.
func (o revertOutcome) merged(other revertOutcome) revertOutcome {
	return revertOutcome{
		directory:         o.directory || other.directory,
		fetched:           append(o.fetched, other.fetched...),
		conflictsReplaced: append(o.conflictsReplaced, other.conflictsReplaced...),
	}
}

// entryPaths returns the paths of entries, in order.
func entryPaths(entries []cvs.FileEntry) []string {
	paths := make([]string, len(entries))
	for i, e := range entries {
		paths[i] = e.Path
	}
	return paths
}

func (m *App) openCommitDialog() tea.Cmd {
	marked := m.filelist.MarkedFiles()
	if len(marked) > 0 {
		m.dialog.OpenCommit(marked, m.statusesFor(marked))
		return nil
	}
	// If nothing marked, commit the selected modified file
	if f := m.filelist.SelectedFile(); f != nil {
		s := m.resolveFileStatus(f.Path)
		if isCommittable(s) {
			m.dialog.OpenCommit([]string{f.Path}, map[string]string{f.Path: s})
			return nil
		}
	}
	return nil
}

// toggleDirFiles toggles the marked state of every changed file under
// dirPath. If all are already marked, it unmarks them; otherwise it
// marks any that aren't yet marked.
func (m *App) toggleDirFiles(dirPath string) {
	prefix := dirPrefix(dirPath)
	// Collect candidates from two sources:
	//   1. statusMap entries under the prefix — covers M/C/?/A/R/U files
	//      that cvs status reported.
	//   2. Files already marked under the prefix — covers entries that
	//      live outside statusMap (e.g. ? files in a freshly-added dir
	//      whose status comes from the Entries-lookup promotion in the
	//      listing). Without this branch, marks made via Space on the
	//      filelist's dir header couldn't be cleared with A — A would
	//      find zero candidates and return.
	seen := make(map[string]bool)
	var candidates []string
	for path, status := range m.statusMap {
		if strings.HasPrefix(path, prefix) && status != "" && !seen[path] {
			seen[path] = true
			candidates = append(candidates, path)
		}
	}
	for path := range m.filelist.marked {
		if strings.HasPrefix(path, prefix) && !seen[path] {
			seen[path] = true
			candidates = append(candidates, path)
		}
	}
	if len(candidates) == 0 {
		return
	}
	// Check if all are already marked
	allMarked := true
	for _, p := range candidates {
		if !m.filelist.marked[p] {
			allMarked = false
			break
		}
	}
	for _, p := range candidates {
		if allMarked {
			delete(m.filelist.marked, p)
		} else {
			m.filelist.marked[p] = true
		}
	}
}

// markedBulkAction runs `cvs update -C` (revert) or `cvs update`
// (refresh) on the given paths. Marks follow the worklist
// model: the actionDoneMsg/updateDoneMsg handlers consume them on
// success and keep them on failure — nothing is unmarked here at
// dispatch time.
func (m *App) markedBulkAction(action string, paths []string) tea.Cmd {
	exec := m.exec
	switch action {
	case "revert":
		// Capture per-path statuses BEFORE the goroutine: cvs needs a
		// different sequence for C ("Unresolved Conflict") than for M.
		// `cvs update -C` reliably restores an M file from the server,
		// but for C the Entries "Result of merge" marker survives the
		// rewrite and the file keeps reporting as C. `rm <path> && cvs
		// update <path>` deletes the working copy and re-fetches fresh
		// — that path clears the marker for both M and C, at the cost
		// of losing CVS's own `.#file.rev` backup. We already write a
		// `<file>.lazycvs-backup` next to every reverted file (see
		// markedBulkPrepareBackups below), so no actual recovery info
		// is lost.
		statuses := make(map[string]string, len(paths))
		for _, p := range paths {
			// resolveFileStatus, not the raw statusMap: the map can lack
			// entries the resolver derives (Entries promotion), and the
			// C-vs-M revert sequence depends on getting this right.
			statuses[p] = m.resolveFileStatus(p)
		}
		return revertPathsCmd(exec, paths, statuses)
	case "update":
		return updatePathsCmd(exec, paths)
	}
	return nil
}

// restoreFromBackup swaps a file with its <file>.lazycvs-backup sibling
// — used after the user thinks a revert was a mistake and wants the
// pre-revert content back. Accepts either side of the pair: cursor on
// foo.jpg → restore from foo.jpg.lazycvs-backup; cursor on
// foo.jpg.lazycvs-backup → restore foo.jpg from it. The backup file is
// renamed (not deleted) over the working file, so the user sees the
// restored content immediately and there's no leftover backup file
// that would re-appear as ? on the next refresh.
func (m *App) restoreFromBackup(path string) tea.Cmd {
	target, backup := path, path+backupSuffix
	if strings.HasSuffix(path, backupSuffix) {
		target = strings.TrimSuffix(path, backupSuffix)
		backup = path
	}
	if err := validatePaths(m.exec, target, backup); err != nil {
		return m.setResult(fmt.Sprintf("✗ %v", err), false)
	}
	absTarget := filepath.Join(m.exec.WorkDir, target)
	absBackup := filepath.Join(m.exec.WorkDir, backup)
	if _, err := os.Stat(absBackup); err != nil {
		notifyCmd := m.setResult(fmt.Sprintf("✗ No backup at %s", backup), false)
		return notifyCmd
	}
	if err := os.Rename(absBackup, absTarget); err != nil {
		m.cmdLog.LogFileOp("mv "+backup+" "+target+"  # restore backup", err)
		notifyCmd := m.setResult(fmt.Sprintf("✗ Restore failed: %v", err), false)
		return notifyCmd
	}
	m.cmdLog.LogFileOp("mv "+backup+" "+target+"  # restore backup", nil)
	// The restored file is back in M state from CVS's perspective —
	// reuse the per-path refresh that the action handlers use so the
	// listing picks up the new status and the now-gone backup file.
	notifyCmd := m.setResult(fmt.Sprintf("✓ Restored %s from backup", filepath.Base(target)), true)
	return tea.Batch(notifyCmd, m.refreshStatusForPaths([]string{target, backup}))
}

// restoreFromBackupBulk is the marked-set companion to
// restoreFromBackup. Each input path is normalized to its
// <file>/<file>.lazycvs-backup pair, then renamed in place. Paths
// that don't have a matching backup are reported in the result
// banner but don't abort the rest — partial restore is better than
// none when the user just wants their data back.
func (m *App) restoreFromBackupBulk(paths []string) tea.Cmd {
	seen := make(map[string]bool, len(paths))
	type pair struct{ target, backup string }
	var pairs []pair
	for _, p := range paths {
		target := p
		backup := p + backupSuffix
		if strings.HasSuffix(p, backupSuffix) {
			target = strings.TrimSuffix(p, backupSuffix)
			backup = p
		}
		if seen[target] {
			continue // user marked both halves of the pair — restore once
		}
		seen[target] = true
		pairs = append(pairs, pair{target: target, backup: backup})
	}

	var restored, missing, failed int
	var firstErr error
	var refreshPaths []string
	for _, p := range pairs {
		absTarget := filepath.Join(m.exec.WorkDir, p.target)
		absBackup := filepath.Join(m.exec.WorkDir, p.backup)
		if _, err := os.Stat(absBackup); err != nil {
			missing++
			continue
		}
		if err := os.Rename(absBackup, absTarget); err != nil {
			m.cmdLog.LogFileOp("mv "+p.backup+" "+p.target+"  # restore backup (bulk)", err)
			failed++
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		m.cmdLog.LogFileOp("mv "+p.backup+" "+p.target+"  # restore backup (bulk)", nil)
		restored++
		refreshPaths = append(refreshPaths, p.target, p.backup)
		delete(m.filelist.marked, p.target)
		delete(m.filelist.marked, p.backup)
	}

	var notifyCmd tea.Cmd
	switch {
	case restored == 0 && missing > 0:
		notifyCmd = m.setResult(fmt.Sprintf("✗ No backups found for %d marked path(s)", missing), false)
	case failed > 0:
		notifyCmd = m.setResult(fmt.Sprintf("⚠ Restored %d, %d failed — see Console", restored, failed), false)
	case missing > 0:
		notifyCmd = m.setResult(fmt.Sprintf("✓ Restored %d (skipped %d without backup)", restored, missing), true)
	default:
		notifyCmd = m.setResult(fmt.Sprintf("✓ Restored %s from backup", countLabel(restored, "file")), true)
	}
	if len(refreshPaths) == 0 {
		return notifyCmd
	}
	return tea.Batch(notifyCmd, m.refreshStatusForPaths(refreshPaths))
}

// restoreBackupsInSubtree walks dirPath relative to the working copy
// and renames every <file>.lazycvs-backup it finds over <file>. Skips
// CVS/ admin dirs. dirPath == "." restores the whole working copy;
// that's allowed but the user explicitly chose the root in the tree
// pane so the scope is on them.
func (m *App) restoreBackupsInSubtree(dirPath string) tea.Cmd {
	if err := validatePaths(m.exec, dirPath); err != nil {
		return m.setResult(fmt.Sprintf("✗ %v", err), false)
	}
	abs := filepath.Join(m.exec.WorkDir, dirPath)
	var restored, failed int
	var firstErr error
	var refreshPaths []string
	walkErr := filepath.Walk(abs, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return nil // tolerate unreadable subtrees
		}
		if info.IsDir() {
			if info.Name() == "CVS" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(info.Name(), backupSuffix) {
			return nil
		}
		target := strings.TrimSuffix(p, backupSuffix)
		relTarget := target
		if r, err := filepath.Rel(m.exec.WorkDir, target); err == nil {
			relTarget = r
		}
		if err := os.Rename(p, target); err != nil {
			m.cmdLog.LogFileOp("mv "+relTarget+backupSuffix+" "+relTarget+"  # restore backup (subtree)", err)
			failed++
			if firstErr == nil {
				firstErr = err
			}
			return nil
		}
		m.cmdLog.LogFileOp("mv "+relTarget+backupSuffix+" "+relTarget+"  # restore backup (subtree)", nil)
		restored++
		// Both halves of the pair, expressed relative to WorkDir so
		// the refresh keys line up with statusMap entries.
		if rel, err := filepath.Rel(m.exec.WorkDir, target); err == nil {
			refreshPaths = append(refreshPaths, rel, rel+backupSuffix)
		}
		return nil
	})
	if walkErr != nil && firstErr == nil {
		firstErr = walkErr
	}
	var notifyCmd tea.Cmd
	switch {
	case restored == 0 && failed == 0:
		notifyCmd = m.setResult(fmt.Sprintf("No .lazycvs-backup files under %s", dirPath), false)
	case failed > 0:
		notifyCmd = m.setResult(fmt.Sprintf("⚠ Restored %d, %d failed — see Console", restored, failed), false)
	default:
		notifyCmd = m.setResult(fmt.Sprintf("✓ Restored %d backup(s) under %s", restored, dirPath), true)
	}
	if len(refreshPaths) == 0 {
		return notifyCmd
	}
	return tea.Batch(notifyCmd, m.refreshStatusForPaths(refreshPaths))
}

// belowDir says where backups are looked for, for a sentence: "below
// sub/deep/", and "in the whole working copy" for its root ("." or "").
func belowDir(dir string) string {
	if dir == "." || dir == "" {
		return "in the whole working copy"
	}
	return "below " + dir + "/"
}

// askDeleteBackups opens the question whether to delete the
// <file>.lazycvs-backup files below dir (a working-copy path; "." is
// the whole working copy), listing them. Without any it says so and
// asks nothing. cvs's own copies (.#<file>.<rev>) are not looked for:
// after a force update they can be the only copy of a change.
// Reads the directory tree; deletes nothing.
func (m *App) askDeleteBackups(dir string) tea.Cmd {
	if err := validatePaths(m.exec, dir); err != nil {
		return m.setResult(fmt.Sprintf("✗ %v", err), false)
	}
	search, err := fs.FindBackupCopies(filepath.Join(m.exec.WorkDir, dir), false)
	if err != nil {
		return m.setResult(fmt.Sprintf("✗ Looking for backups %s: %v", belowDir(dir), err), false)
	}
	backups := make([]string, 0, len(search.Copies))
	for _, abs := range search.Copies {
		rel, err := filepath.Rel(m.exec.WorkDir, abs)
		if err != nil {
			return m.setResult(fmt.Sprintf("✗ Looking for backups %s: %v", belowDir(dir), err), false)
		}
		backups = append(backups, rel)
	}
	if len(backups) == 0 {
		return m.setResult(fmt.Sprintf("No %s files %s", backupSuffix, belowDir(dir)), false)
	}
	m.dialog.OpenDeleteBackups(dir, backups)
	return nil
}

// deleteBackups deletes backups, the backup copies the user confirmed
// in the question askDeleteBackups opened (working-copy paths below
// dir). One that cannot be deleted is logged to the console and
// counted in the result, and the others are still deleted.
// Side effects: removes the files, drops their marks, writes to the
// console log, and starts a status refresh of their directories.
func (m *App) deleteBackups(dir string, backups []string) tea.Cmd {
	if err := validatePaths(m.exec, backups...); err != nil {
		return m.setResult(fmt.Sprintf("✗ %v", err), false)
	}
	var deleted []string
	failed := 0
	for _, p := range backups {
		if err := os.Remove(filepath.Join(m.exec.WorkDir, p)); err != nil {
			m.cmdLog.LogFileOp("rm "+p+"  # delete backup", err)
			failed++
			continue
		}
		deleted = append(deleted, p)
		if m.filelist.marked[p] {
			delete(m.filelist.marked, p)
			m.markedTab.Refresh(m.filelist.marked, m.resolveFileStatus)
		}
	}
	if len(deleted) > 0 {
		m.cmdLog.LogFileOp(fmt.Sprintf("rm %s %s  # *%s", countLabel(len(deleted), "backup"), belowDir(dir), backupSuffix), nil)
	}
	var notifyCmd tea.Cmd
	if failed > 0 {
		notifyCmd = m.setResult(fmt.Sprintf("⚠ Deleted %s %s, %d failed — see Console", countLabel(len(deleted), "backup"), belowDir(dir), failed), false)
	} else {
		notifyCmd = m.setResult(fmt.Sprintf("✓ Deleted %s %s", countLabel(len(deleted), "backup"), belowDir(dir)), true)
	}
	if len(deleted) == 0 {
		return notifyCmd
	}
	return tea.Batch(notifyCmd, m.refreshStatusForPaths(deleted))
}

// revertOne reverts a single file. For M-status it runs `cvs update -C`
// (the conventional revert). For C-status — "Unresolved Conflict" —
// the safer path is `rm <path>` followed by `cvs update <path>`: cvs
// keeps a "Result of merge" marker in CVS/Entries that `update -C`
// doesn't fully clear, so the file keeps reporting as C even after
// the working copy has been overwritten. Removing the working file
// first forces cvs to re-create it cleanly and the marker is wiped
// with it.
//
// A file scheduled for removal (`cvs remove`, revision "-1.x" in
// Entries) is the exception to both: `update -C` leaves it removed
// with exit 0, and if the server moved on meanwhile, plain `update`
// fails with "removed `f' was modified by second party" — the file
// stays C forever. So it gets `cvs add` first, which resurrects the
// last checked-out revision, and then `update -C` to fetch the
// server's current one.
//
// A directory goes through revertDir: the whole subtree, including the
// files below it that are already in conflict. Only that case fills the
// returned revertOutcome.
func revertOne(exec *cvs.CVSExecutor, workDir, path, status string) (revertOutcome, error) {
	abs := filepath.Join(workDir, path)
	if info, err := os.Stat(abs); err == nil && info.IsDir() {
		return revertDir(exec, workDir, path)
	}
	return revertOutcome{}, revertFile(exec, abs, path, status)
}

// revertFile is revertOne for a path that is not a directory; abs is
// its absolute path.
func revertFile(exec *cvs.CVSExecutor, abs, path, status string) error {
	removed, err := entryRemoved(filepath.Dir(abs), filepath.Base(path))
	if err != nil {
		return err
	}
	if removed {
		// `cvs add` lifts the removal only while the working file is
		// absent; with the file back on disk it answers "should be
		// removed and is still there". The callers have written the
		// backup, so the leftover can go.
		if err := os.Remove(abs); err == nil {
			exec.Log.LogFileOp("rm "+path+"  # undo removal: cvs add needs the file gone", nil)
		}
		if err := cvs.Failure(exec.Run("add", path)); err != nil {
			return err
		}
		status = "" // resurrected: a clean working copy, plain update -C below
	}
	if status == "C" {
		// Best-effort delete: if the file is already gone the next
		// cvs update will still bring it back, which is the goal.
		if err := os.Remove(abs); err == nil {
			exec.Log.LogFileOp("rm "+path+"  # revert conflict: refetch clean copy", nil)
		}
		return cvs.Failure(exec.Run("update", path))
	}
	return cvs.Failure(exec.Run("update", "-C", path))
}

// revertDir brings every file below the directory path to the server's
// content: `cvs update -C -d -P <path>` (new server directories come
// along, emptied ones are pruned), then, for each file cvs answers `C`,
// the conflict sequence of revertOne.
//
// The second pass exists because -C does not overwrite a file an
// earlier update left with conflict markers: cvs prints `C <file>`
// again, leaves it as it is and exits 1 (TestRevertOneDirectory-
// ReplacesConflictedFiles). cvs keeps its own `.#<file>.<rev>` copy of
// every modified file -C overwrites; the conflicted files get
// <file>.lazycvs-backup here, before they are removed and fetched anew.
//
// Returns what it replaced, and an error when cvs aborted (server
// unreachable, no login), when the server gave up part-way (the outcome
// then holds the files fetched until then), or when a conflicted file
// could not be fetched. A failure of the first `cvs update -C` ends
// the revert there; of the errors after it the first wins and the
// remaining files are still tried.
func revertDir(exec *cvs.CVSExecutor, workDir, path string) (revertOutcome, error) {
	outcome := revertOutcome{directory: true}
	r, err := exec.Run("update", "-C", "-d", "-P", path)
	if err := cvs.Failure(r, err); err != nil {
		// cvs may have stopped part-way (a server that gave up): the
		// files it had fetched by then are replaced all the same, and
		// the outcome names them next to the error.
		if r != nil {
			outcome.fetched = entryPaths(cvs.ParseUpdate(r.Stdout, "", "").Updated)
		}
		return outcome, err
	}
	answered := cvs.ParseUpdate(r.Stdout, "", "")
	outcome.fetched = entryPaths(answered.Updated)

	// Files scheduled for removal: -C leaves them removed and answers
	// `R <file>`. "Server wins" lifts the removal — the server still has
	// the file — through the per-file sequence of revertFile.
	var firstErr error
	for _, line := range strings.Split(r.Stdout, "\n") {
		p, isRemoval := strings.CutPrefix(strings.TrimSpace(line), "R ")
		if !isRemoval {
			continue
		}
		if err := exec.ValidatePath(p); err != nil {
			return outcome, err
		}
		if writeBackupFile(workDir, p) {
			exec.Log.LogFileOp("cp "+p+" "+p+backupSuffix+"  # pre-revert safety copy", nil)
		}
		if err := revertFile(exec, filepath.Join(workDir, p), p, "R"); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		outcome.fetched = append(outcome.fetched, p)
	}

	// The files cvs answered `C`: back each one up, remove it, then
	// fetch them all with one `cvs update` per chunk. One call per file
	// costs about a second each against a remote server.
	var refetch []string
	for _, conflicted := range answered.Conflicts {
		p := conflicted.Path
		if err := exec.ValidatePath(p); err != nil {
			return outcome, err
		}
		abs := filepath.Join(workDir, p)
		if writeBackupFile(workDir, p) {
			exec.Log.LogFileOp("cp "+p+" "+p+backupSuffix+"  # pre-revert safety copy", nil)
		}
		// A file scheduled for removal needs `cvs add` first; that
		// rare case keeps the per-file sequence (see revertOne).
		if removed, err := entryRemoved(filepath.Dir(abs), filepath.Base(p)); err != nil || removed {
			if err == nil {
				err = revertFile(exec, abs, p, "C")
			}
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			outcome.conflictsReplaced = append(outcome.conflictsReplaced, p)
			continue
		}
		// Best-effort delete, as in revertFile: a file already gone is
		// fetched all the same.
		_ = os.Remove(abs)
		refetch = append(refetch, p)
	}
	if len(refetch) > 0 {
		exec.Log.LogFileOp(fmt.Sprintf("rm %s  # revert conflict: refetch clean copies", countLabel(len(refetch), "file")), nil)
	}
	for start := 0; start < len(refetch); start += refetchChunk {
		chunk := refetch[start:min(start+refetchChunk, len(refetch))]
		if err := cvs.Failure(exec.Run(append([]string{"update"}, chunk...)...)); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		outcome.conflictsReplaced = append(outcome.conflictsReplaced, chunk...)
	}
	return outcome, firstErr
}

// refetchChunk is how many files one `cvs update` of revertDir names:
// enough to make a large directory a handful of calls, small enough to
// stay far below the limit on a command line's length.
const refetchChunk = 200

// markedBulkPrepareBackups writes a <path>.lazycvs-backup for every
// path that's still on disk *before* the revert goroutine touches it.
// Mirrors the per-file backup doRevert already writes for the
// dialog-driven single-file revert, but lifts it out of the goroutine
// so the backups are guaranteed in place before any `rm` lands.
func markedBulkPrepareBackups(exec *cvs.CVSExecutor, paths []string) {
	n := 0
	for _, p := range paths {
		if writeBackupFile(exec.WorkDir, p) {
			n++
		}
	}
	if n > 0 {
		// One summary line, not one per file — an 18-file bulk revert
		// shouldn't spend a third of the console on backup notes.
		exec.Log.LogFileOp(fmt.Sprintf("cp %s → *.lazycvs-backup  # pre-revert safety copies", countLabel(n, "file")), nil)
	}
}

// addArgs builds the `cvs add` argument list for a file, inserting -kb
// when the on-disk content is binary. Without -kb, CVS applies keyword
// expansion and line-ending conversion on every future checkout, which
// silently corrupts PDFs, images, zips, … (Directories never get -kb;
// use plain "add" for those.)
func addArgs(workDir, path string) []string {
	if fs.IsBinary(filepath.Join(workDir, path)) {
		return []string{"add", "-kb", path}
	}
	return []string{"add", path}
}

// recentCacheTTL bounds how stale a cached rlog fetch may be before H
// re-queries the server. Within the window, re-pressing H on the same
// dir (or any dir below it) renders instantly from the cache.
const recentCacheTTL = 5 * time.Minute

// recentFetchTimeout is the time limit for H's `cvs rlog`. rlog reads
// every RCS file below the dir on the server: 69 s for the whole
// lecturenotes module on webis (2026-12-01), above the executor's 60 s
// default — a module-root H must not die of the general limit.
const recentFetchTimeout = 10 * time.Minute

// recentRepoDir maps a working-copy dir to its repository dir relative
// to CVSROOT — the key of a cache scope and the argument of `cvs rlog`.
// The one home for that join: buildRecentEntries filters by the same.
func recentRepoDir(root, dir string) string {
	return filepath.ToSlash(filepath.Clean(root + "/" + dir))
}

// buildRecentEntries scopes the cached event list to dir (incl.
// subdirs) and the display window, and attaches the two path forms
// the dialog needs. Pure — shared by the fresh-fetch path and the
// cache path. The stored list deliberately reaches further back than
// the window (full local history); the window is display-only.
func buildRecentEntries(events []cvs.HistoryEvent, root, dir string, windowStart time.Time) []recentEntry {
	modulePrefix := recentRepoDir(root, dir)
	filtered := cvs.FilterHistoryByRepoPrefix(events, modulePrefix)
	entries := make([]recentEntry, 0, len(filtered))
	for _, e := range filtered {
		if e.Time.Before(windowStart) {
			continue
		}
		full := e.RepoDir + "/" + e.File
		entries = append(entries, recentEntry{
			event:  e,
			label:  strings.TrimPrefix(full, modulePrefix+"/"),
			wcPath: strings.TrimPrefix(full, root+"/"),
		})
	}
	return entries
}

// historyStorePath returns the on-disk location of the persistent
// recent-changes store for this working copy's CVSROOT (stores are
// shared between checkouts of the same repository), plus the root
// string used as consistency key. Empty when CVS/Root is unreadable.
//
// The "recent-rlog-" prefix replaced "history-" on 2026-12-01: stores
// filled from `cvs history` lack commits that server never recorded,
// so they must not seed the rlog-based cache.
func historyStorePath(exec *cvs.CVSExecutor) (string, string) {
	data, err := os.ReadFile(filepath.Join(exec.WorkDir, "CVS", "Root"))
	if err != nil {
		return "", ""
	}
	cvsroot := strings.TrimSpace(string(data))
	h := fnv.New32a()
	h.Write([]byte(cvsroot))
	name := fmt.Sprintf("recent-rlog-%08x.json", h.Sum32())
	return filepath.Join(filepath.Dir(config.DefaultConfigPath()), name), cvsroot
}

func recentTitle(dir string, days int) string {
	return fmt.Sprintf("Changes — %s (last %dd)", dir, days)
}

// openRecentFromCache serves H from the cached events — no cvs round
// trip, the dialog opens in the same frame. fetched is the covering
// scope's LastFetch, shown as the cache age.
func (m *App) openRecentFromCache(dir string, days int, fetched time.Time) tea.Cmd {
	root, err := moduleRoot(m.exec)
	if err != nil {
		return m.setResult(fmt.Sprintf("✗ %v", err), false)
	}
	windowStart := time.Now().AddDate(0, 0, -days)
	m.dialog.OpenRecent(recentTitle(dir, days), days, buildRecentEntries(m.recentEvents, root, dir, windowStart))
	m.dialog.SetRecentMeta(dir, fetched)
	return nil
}

// recentSkewOverlap is subtracted from the last-fetch time on
// incremental refreshes so client/server clock skew can't hide
// events; MergeHistory dedups whatever the overlap re-delivers.
const recentSkewOverlap = 10 * time.Minute

// loadRecentStore seeds the in-memory cache from the persistent
// store — a synchronous local JSON read, cheap enough for the key
// handler. Best-effort: mismatched CVSROOT or a missing file leave
// the cache empty and the caller falls back to a full fetch.
func (m *App) loadRecentStore() {
	storePath, cvsroot := historyStorePath(m.exec)
	if storePath == "" {
		return
	}
	st, err := cvs.LoadHistoryStore(storePath)
	if err != nil || st.CVSRoot != cvsroot {
		return
	}
	m.recentEvents = st.Events
	m.recentScopes = st.Scopes
}

// loadRecentChanges asks the repository which files below dir changed:
// `cvs rlog -S -N -d ">since" <repo-dir>`. rlog reads the RCS files
// themselves, so it sees every commit, unlike `cvs history`. With a
// covering scope in hand (this dir or an ancestor, fetched far enough
// back) the query is INCREMENTAL — since = that scope's LastFetch
// minus a skew overlap; otherwise it pulls the full `days` window.
// Either way the result is recorded as a scope for this dir.
func (m *App) loadRecentChanges(dir string, days int, background bool) tea.Cmd {
	exec := m.exec
	gen := m.rootGen
	prior := m.recentEvents // snapshot; App only ever replaces the slice
	priorScopes := m.recentScopes
	return func() tea.Msg {
		fail := func(err error, output string) tea.Msg {
			return recentChangesMsg{dir: dir, days: days, background: background, err: err, output: output, gen: gen}
		}
		root, err := moduleRoot(exec)
		if err != nil {
			return fail(err, "")
		}
		storePath, cvsroot := historyStorePath(exec)
		if cvsroot == "" {
			return fail(fmt.Errorf("read CVS/Root in %s: needed to map rlog paths to the working copy", exec.WorkDir), "")
		}
		// Session cache empty (fresh start or invalidated)? Seed from
		// the persistent store, so even the first H of a session only
		// fetches the delta since the previous run.
		if prior == nil && storePath != "" {
			if st, err := cvs.LoadHistoryStore(storePath); err == nil && st.CVSRoot == cvsroot {
				prior, priorScopes = st.Events, st.Scopes
			}
		}

		repoDir := recentRepoDir(root, dir)
		windowStart := time.Now().AddDate(0, 0, -days)
		since, coverage := windowStart, windowStart
		if sc, ok := cvs.BestScope(priorScopes, repoDir, windowStart); ok {
			since, coverage = sc.LastFetch.Add(-recentSkewOverlap), sc.CoverageStart
		}
		// Datetime precision; "GMT" because cvs's getdate parser
		// understands it and RCS stamps are UTC.
		sinceArg := ">" + since.UTC().Format("2006-01-02 15:04") + " GMT"
		fetchStart := time.Now()
		r, runErr := exec.RunReadOnlyTimeout(recentFetchTimeout, "-q", "rlog", "-S", "-N", "-d", sinceArg, repoDir)
		if e := cvs.Failure(r, runErr); e != nil {
			out := ""
			if r != nil {
				out = r.Combined
			}
			return fail(e, out)
		}
		fresh, err := cvs.ParseRlog(r.Stdout, cvs.CVSRootDir(cvsroot))
		if err != nil {
			return fail(err, "")
		}
		// Zero cutoff: the local history keeps everything it has ever
		// seen (bounded by the store cap); the display window filters.
		events := cvs.MergeHistory(prior, fresh, time.Time{})
		scopes := make(map[string]cvs.RecentScope, len(priorScopes)+1)
		for k, v := range priorScopes {
			scopes[k] = v
		}
		// LastFetch is when the query STARTED: a commit landing while
		// rlog runs may be missing from this answer, and the next delta
		// must still ask for it.
		scopes[repoDir] = cvs.RecentScope{LastFetch: fetchStart, CoverageStart: coverage}
		// A failed save keeps the fresh result (it is true) and reports
		// the error, instead of discarding what the server just sent.
		var storeErr error
		if storePath != "" {
			if err := (&cvs.HistoryStore{CVSRoot: cvsroot, Scopes: scopes, Events: events}).Save(storePath); err != nil {
				storeErr = fmt.Errorf("save recent-changes store %s: %w", storePath, err)
			}
		}
		return recentChangesMsg{
			gen: gen, storeErr: storeErr,
			dir: dir, days: days, raw: events, scopes: scopes, fetched: fetchStart,
			background: background,
			entries:    buildRecentEntries(events, root, dir, windowStart),
		}
	}
}

// addFavorite pins the directory the user is looking at: the tree
// cursor's dir (or the parent dir when the cursor is on a file),
// falling back to the file-list's current dir. The entry is written
// through ConfigManager so it survives restarts, then mirrored into
// the in-memory model.
func (m *App) addFavorite() tea.Cmd {
	dir := ""
	if m.activeTab == TabTree {
		if node := m.tree.SelectedNode(); node != nil {
			if node.IsDir {
				dir = node.Path
			} else {
				dir = filepath.Dir(node.Path)
			}
		}
	}
	if dir == "" || dir == "." {
		dir = m.filelist.dir
	}
	if dir == "" || dir == "." {
		// The working-copy root is always one keypress away (Tab 1);
		// favoriting it would just duplicate that.
		return m.setResult("✗ Select a directory to add as favorite", false)
	}
	if m.favorites.Contains(dir) {
		return m.setResult(fmt.Sprintf("Already a favorite: %s", dir), false)
	}
	fav := config.FavoriteDir{Name: filepath.Base(dir), Path: dir}
	if err := m.cfgMgr.Update(func(c *config.Config) {
		c.Favorites.Dirs = append(c.Favorites.Dirs, fav)
	}); err != nil {
		return m.setResult(fmt.Sprintf("✗ Save favorites: %v", err), false)
	}
	m.favorites.Add(fav)
	m.favorites.UpdateCounts(m.statusMap)
	return m.setResult(fmt.Sprintf("✓ Added %s to favorites", dir), true)
}

// removeFavorite unpins the favorite under the cursor (Favorites tab)
// and persists the shrunken list.
func (m *App) removeFavorite() tea.Cmd {
	path := m.favorites.RemoveSelected()
	if path == "" {
		return nil
	}
	if err := m.cfgMgr.Update(func(c *config.Config) {
		kept := c.Favorites.Dirs[:0]
		for _, d := range c.Favorites.Dirs {
			if d.Path != path {
				kept = append(kept, d)
			}
		}
		c.Favorites.Dirs = kept
	}); err != nil {
		return m.setResult(fmt.Sprintf("✗ Save favorites: %v", err), false)
	}
	m.updateFileList()
	return m.setResult(fmt.Sprintf("✓ Removed %s from favorites", path), true)
}

func (m *App) markedBulkIgnore(paths []string) tea.Cmd {
	written := 0
	for _, p := range paths {
		dir := filepath.Dir(p)
		ignPath := filepath.Join(m.exec.WorkDir, dir, ".cvsignore")
		if err := fs.AppendIgnoreEntries(ignPath, base(p)); err == nil {
			written++
			// Worklist model: only successfully-ignored paths are
			// consumed; a failed write keeps its mark for a retry.
			delete(m.filelist.marked, p)
		}
	}
	if written > 0 {
		m.cmdLog.LogFileOp(fmt.Sprintf("echo %d name(s) >> .cvsignore  # ignore bulk", written), nil)
	}
	m.markedTab.Refresh(m.filelist.marked, m.resolveFileStatus)
	return m.refreshStatusForPaths(paths)
}

// doUpdatePaths runs `cvs update -d -P` on the given paths. Returns
// updateDoneMsg with success/error and any in-the-way paths CVS
// reported; the handler in App.Update shows a banner, dispatches the
// follow-up status refresh, and (if needed) opens DialogInTheWay.
func (m *App) doUpdatePaths(paths []string) tea.Cmd {
	return updatePathsCmd(m.exec, paths)
}

// updatePathsCmd runs `cvs update -d -P` on paths and returns an
// updateDoneMsg with the error, the in-the-way paths and the parsed
// output. Every update the TUI runs goes through here. -d adds directories the server has
// and the working copy lacks, -P prunes the ones the update leaves
// empty: the same pair the dry run uses, so the preview and the update
// agree.
func updatePathsCmd(exec *cvs.CVSExecutor, paths []string) tea.Cmd {
	return func() tea.Msg {
		msg := updateDoneMsg{paths: paths}
		if err := validatePaths(exec, paths...); err != nil {
			msg.err = err
			return msg
		}
		args := append([]string{"update", "-d", "-P"}, paths...)
		r, err := exec.Run(args...)
		msg.err = cvs.Failure(r, err)
		// cvs exits 1 when a local file is in the way of a server file,
		// after fetching everything else. That is not a failed update:
		// the handler answers it with the in-the-way question. Only the
		// plain exit status is waved through — a start error, a timeout
		// or an abort stays a failure.
		heldBack := func() bool {
			return err == nil && r != nil && r.ExitCode == 1 && !cvs.Aborted(r) && len(cvs.ParseInTheWay(r.Stderr)) > 0
		}
		if heldBack() {
			msg.err = nil
		}
		if r != nil {
			msg.inTheWay = cvs.ParseInTheWay(r.Stderr)
			msg.result = cvs.ParseUpdate(r.Stdout, r.Stderr, "")
		}
		return msg
	}
}

// doUpdateSelected is the `u` key on the row under the cursor
// (selectedTarget): the file when the file pane has the focus, else the
// tree's directory — the same target U force-updates and the progress
// line names. It used to take the tree's directory even with the cursor
// on a file, so u pulled a whole directory while announcing one file.
//
// A file is updated at once. A directory goes through the update
// review first (previewUpdate): an update of a directory can touch any
// number of files, so the user sees them and confirms, exactly as
// after `-action update`. With nothing selected, falls back to a silent
// status refresh (no banner).
func (m *App) doUpdateSelected() tea.Cmd {
	target := m.selectedTarget()
	if target == "" {
		m.statusEpoch++
		return backgroundDirScan(m.exec, m.statusEpoch, m.rootGen, "")
	}
	if info, err := os.Stat(filepath.Join(m.exec.WorkDir, target)); err == nil && info.IsDir() {
		return m.previewUpdate(target)
	}
	m.setProgress(fmt.Sprintf("⟳ Updating %s…", target))
	return updatePathsCmd(m.exec, []string{target})
}

func (m *App) addFile(path string) tea.Cmd {
	exec := m.exec
	return func() tea.Msg {
		if err := validatePaths(exec, path); err != nil {
			return actionDoneMsg{paths: []string{path}, err: err, keepMarks: true}
		}
		if err := ensureParentDirs(exec, path); err != nil {
			return actionDoneMsg{paths: []string{path}, err: err}
		}
		err := cvs.Failure(exec.Run(addArgs(exec.WorkDir, path)...))
		return actionDoneMsg{paths: []string{path}, err: err, keepMarks: true}
	}
}

// blockedByConflict filters paths to those whose status is "C" AND whose
// on-disk content still contains the three-way merge markers. CVS would
// reject a commit on these (`had a conflict and has not been modified`),
// so we surface the problem at the UI layer instead of failing into the
// console panel.
//
// statusGetter looks up status by path (typically m.statusMap or the
// commit-dialog's commitStatuses). Paths whose status isn't C are skipped
// without touching the disk — no read I/O for non-conflict files.
func (m *App) blockedByConflict(paths []string, statusGetter func(string) string) []string {
	var blocked []string
	for _, p := range paths {
		if statusGetter(p) != "C" {
			continue
		}
		if cvs.HasConflictMarkers(filepath.Join(m.exec.WorkDir, p)) {
			blocked = append(blocked, p)
		}
	}
	return blocked
}

// handleIgnore writes a pattern into the appropriate .cvsignore file
// based on the user's choice from the ignore dialog: 1 = local, 2 =
// global pattern by extension, 3 = global exact match.
func (m *App) handleIgnore(msg ignoreMsg) tea.Cmd {
	switch msg.choice {
	case 1:
		// Local .cvsignore
		dir := filepath.Dir(msg.path)
		ignPath := filepath.Join(m.exec.WorkDir, dir, ".cvsignore")
		err := fs.AppendIgnoreEntries(ignPath, base(msg.path))
		m.cmdLog.LogFileOp("echo "+base(msg.path)+" >> "+filepath.Join(dir, ".cvsignore"), err)
	case 2:
		// Global pattern → ~/.cvsignore
		e := ext(msg.path)
		if e != "" {
			err := appendToGlobalCvsignore("*" + e)
			m.cmdLog.LogFileOp("echo *"+e+" >> ~/.cvsignore", err)
		}
	case 3:
		// Global exact → ~/.cvsignore
		err := appendToGlobalCvsignore(base(msg.path))
		m.cmdLog.LogFileOp("echo "+base(msg.path)+" >> ~/.cvsignore", err)
	}
	return m.refreshStatusForPaths([]string{msg.path})
}

func appendToGlobalCvsignore(pattern string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	return fs.AppendIgnoreEntries(filepath.Join(home, ".cvsignore"), pattern)
}

// handleInTheWayResolve performs the user's chosen resolution for paths
// CVS reported as "move away" / "in the way" — local files that
// blocked the server's version from being pulled by `cvs update`.
//
//	inTheWayMoveAside — rename each local file to "<name>.moved-by-lazycvs"
//	                    so the server version can come down on the next
//	                    update; the local content is preserved as a sibling
//	inTheWayDelete    — os.Remove each local file outright
//	inTheWayKeep      — no-op; user wants to keep their local files and
//	                    skip the server-side additions
//
// After move-aside or delete, dispatches `cvs update -d` on the freed
// paths so the previously blocked files actually arrive.
func (m *App) handleInTheWayResolve(msg inTheWayResolveMsg) tea.Cmd {
	if len(msg.paths) == 0 || msg.choice == inTheWayKeep {
		return nil
	}
	for _, p := range msg.paths {
		abs := filepath.Join(m.exec.WorkDir, p)
		switch msg.choice {
		case inTheWayMoveAside:
			err := os.Rename(abs, abs+".moved-by-lazycvs")
			m.cmdLog.LogFileOp("mv "+p+" "+p+".moved-by-lazycvs  # in-the-way", err)
		case inTheWayDelete:
			err := os.Remove(abs)
			m.cmdLog.LogFileOp("rm "+p+"  # in-the-way", err)
		}
	}
	// Re-run cvs update on the now-unblocked paths so the server
	// versions actually land. doUpdatePaths reports back via
	// updateDoneMsg — if a new "in the way" appears (rare), the
	// dialog re-opens.
	return m.doUpdatePaths(msg.paths)
}
