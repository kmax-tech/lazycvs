package tui

import (
	"fmt"
	"github.com/kmax-tech/lazycvs/config"
	"github.com/kmax-tech/lazycvs/cvs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

type DialogKind int

const (
	DialogNone DialogKind = iota
	DialogCommit
	DialogRevert
	DialogRemove
	DialogIgnore
	DialogConflict
	DialogHelp
	DialogForceUpdate
	DialogNotice
	DialogInTheWay
	DialogRestoreRev
	DialogCheckoutRoot   // CVSROOT input (lazycvs init)
	DialogCheckoutModule // module picker after `cvs co -c` returns
	DialogRecent         // recent repository changes (`H`), Enter jumps to History
	DialogDeleteBackups  // delete the .lazycvs-backup files below a directory (`X`)
)

type DialogModel struct {
	kind DialogKind

	// Help-modal filter: what was typed after "/", and whether the
	// keys currently belong to it.
	helpFilter    string
	helpFiltering bool

	path  string
	files []string
	// commitStatuses maps path → status code (M/C/A/?/…) for the files in
	// the current commit dialog, so viewCommit can show real status instead
	// of hard-coding M for everything. Set by OpenCommit alongside files.
	commitStatuses map[string]string
	input          textinput.Model
	conflict       *cvs.ConflictFile
	// scroll is the scrollable body shared by the help modal and the
	// notice dialog — named for what it is, since it serves both.
	scroll viewport.Model
	width  int
	height int

	// Restore-revision dialog state.
	restoreRev    string // the revision the user wants to check out
	restoreStatus string // working-copy status of restoreRev's path (M/C/A/…)

	// Bootstrap-checkout dialog state (lazycvs init).
	// checkoutErr stays sticky between renders so the user can read the
	// error after the loading line clears; it's wiped on the next
	// successful state transition.
	checkoutModules []cvs.Module
	checkoutCursor  int
	checkoutErr     string
	checkoutLoading string // non-empty while a bootstrap cvs call is in flight

	// Recent-changes dialog state (`H`).
	recentEntries   []recentEntry
	recentCursor    int
	recentOffset    int
	recentTitle     string
	recentDays      int
	recentDir       string    // queried dir — target for the r-reload round trip
	recentFetchedAt time.Time // when the underlying cvs rlog ran (cache age)
}

func NewDialogModel() DialogModel {
	ti := textinput.New()
	ti.Placeholder = "Commit message..."
	ti.CharLimit = 256
	return DialogModel{input: ti}
}

// OpenRecent shows the recent-repository-changes list (`H`). Enter on
// a row jumps to the History tab for that file.
func (m *DialogModel) OpenRecent(title string, days int, entries []recentEntry) {
	m.kind = DialogRecent
	m.recentTitle = title
	m.recentDays = days
	m.recentEntries = entries
	m.recentCursor = 0
	m.recentOffset = 0
}

// SetRecentMeta records which dir the list was built for and when the
// underlying fetch ran — feeds the r-reload round trip and the cache
// age shown in the header.
func (m *DialogModel) SetRecentMeta(dir string, fetchedAt time.Time) {
	m.recentDir = dir
	m.recentFetchedAt = fetchedAt
}

// UpdateRecentEntries patches an open recent dialog in place after a
// background delta refresh — the cursor survives (clamped), no reset
// to the top like a reopen would cause.
func (m *DialogModel) UpdateRecentEntries(entries []recentEntry, fetchedAt time.Time) {
	m.recentEntries = entries
	m.recentFetchedAt = fetchedAt
	if m.recentCursor >= len(entries) {
		m.recentCursor = max(0, len(entries)-1)
	}
	m.recentOffset = ensureCursorVisible(m.recentCursor, m.recentOffset, m.recentVisibleRows())
}

func (m *DialogModel) OpenCommit(files []string, statuses map[string]string) {
	m.kind = DialogCommit
	m.files = files
	m.commitStatuses = statuses
	m.input.Focus()
	m.input.SetValue("")
}

// OpenRemove opens a confirmation dialog for `cvs remove` on the given
// paths. statuses maps each path to its current CVS status code (M, A,
// ?, C, R, "") — used to phrase the dialog wording and decide the
// actual command in doRemove. Single-file and bulk-remove flows share
// this dialog: len(paths) == 1 renders the original per-file detail;
// len(paths) > 1 renders a checklist with status counts.
func (m *DialogModel) OpenRemove(paths []string, statuses map[string]string) {
	m.kind = DialogRemove
	m.files = paths
	m.commitStatuses = statuses
	if len(paths) > 0 {
		m.path = paths[0]
	}
}

func (m *DialogModel) OpenRevert(path string) {
	m.kind = DialogRevert
	m.path = path
	m.files = nil
	m.commitStatuses = nil
}

// OpenRevertBulk opens the same DialogRevert dialog in multi-file
// mode: viewRevert lists every path and waits for the same y/n
// confirmation. statuses carries the per-path CVS state so the
// dispatch can pick the right revert sequence (cvs update -C for M,
// rm + cvs update for C) without re-reading state across the
// goroutine boundary.
func (m *DialogModel) OpenRevertBulk(paths []string, statuses map[string]string) {
	m.kind = DialogRevert
	m.files = paths
	m.commitStatuses = statuses
	if len(paths) > 0 {
		m.path = paths[0] // for the title/header; viewRevert handles the bulk render
	}
}

// OpenRestoreRev opens a confirmation dialog before running
// `cvs update -C -r <rev> <path>`, which overwrites the working copy
// with the chosen revision. status is the current working-copy status
// of path so the dialog can warn about discarded local changes (M/C/A)
// instead of giving the same wording for a clean file.
func (m *DialogModel) OpenRestoreRev(path, rev, status string) {
	m.kind = DialogRestoreRev
	m.path = path
	m.restoreRev = rev
	m.restoreStatus = status
}

// OpenCheckoutRoot starts the bootstrap dialog at the CVSROOT-input
// phase. initialRoot pre-fills the input from $CVSROOT / config.root /
// the positional arg; the user can edit it before pressing enter to
// load the module list.
func (m *DialogModel) OpenCheckoutRoot(initialRoot string) {
	m.kind = DialogCheckoutRoot
	m.input.Placeholder = ":pserver:user@host:/path/to/cvsroot"
	m.input.SetValue(initialRoot)
	m.input.CursorEnd()
	m.input.Focus()
	m.checkoutErr = ""
	m.checkoutLoading = ""
	m.checkoutModules = nil
	m.checkoutCursor = 0
}

// SetCheckoutModules transitions the dialog from the root phase to
// the module-picker phase after a successful `cvs co -c`. Called from
// the App's modulesLoadedMsg handler.
func (m *DialogModel) SetCheckoutModules(mods []cvs.Module) {
	m.kind = DialogCheckoutModule
	m.checkoutModules = mods
	m.checkoutCursor = 0
	m.checkoutErr = ""
	m.checkoutLoading = ""
	m.input.Blur()
}

// SetCheckoutError surfaces a bootstrap failure under the current
// phase without closing the dialog so the user can retry. Re-focuses
// the input when we're in the root phase.
func (m *DialogModel) SetCheckoutError(msg string) {
	m.checkoutErr = msg
	m.checkoutLoading = ""
	if m.kind == DialogCheckoutRoot {
		m.input.Focus()
	}
}

// SetCheckoutLoading sets a transient "doing X…" line beneath the
// current phase so the user knows a background call is running.
func (m *DialogModel) SetCheckoutLoading(msg string) {
	m.checkoutLoading = msg
	m.checkoutErr = ""
}

// CheckoutRoot returns the trimmed CVSROOT the user typed.
func (m DialogModel) CheckoutRoot() string {
	return strings.TrimSpace(m.input.Value())
}

// CheckoutSelectedModule returns the module under the picker cursor,
// or nil when the list is empty / cursor is out of range.
func (m DialogModel) CheckoutSelectedModule() *cvs.Module {
	if m.checkoutCursor < 0 || m.checkoutCursor >= len(m.checkoutModules) {
		return nil
	}
	return &m.checkoutModules[m.checkoutCursor]
}

func (m *DialogModel) OpenIgnore(path string) {
	m.kind = DialogIgnore
	m.path = path
}

func (m *DialogModel) OpenConflict(path string, conflict *cvs.ConflictFile) {
	m.kind = DialogConflict
	m.path = path
	m.conflict = conflict
}

// OpenHelp shows the keymap, scrolled to the section for where the
// user actually is. A hundred lines of scroll text that always starts
// at "Navigation" answers the question the user did not ask: pressing ?
// in the History tab means "what can I do *here*".
func (m *DialogModel) OpenHelp(section string) {
	m.kind = DialogHelp
	m.helpFilter = ""
	m.helpFiltering = false
	// The frame is Width(boxWidth) with Padding(1, 2), and lipgloss
	// counts padding inside that width: the text area is four columns
	// narrower than the box. Getting this wrong is what wrapped help
	// rows twice — once by us, once by the viewport, the second time
	// back to column zero.
	w := max(20, dialogBoxWidth(m.width)-4)
	h := min(m.height-8, 38)
	m.scroll = viewport.New(w, h)
	body := m.setHelpContent()
	m.scrollHelpTo(body, section)
}

// setHelpContent re-renders the body for the current filter and the
// width of the box it is displayed in, and returns it.
func (m *DialogModel) setHelpContent() string {
	body := buildHelpBody(m.helpFilter, m.scroll.Width)
	m.scroll.SetContent(body)
	if m.helpFilter != "" {
		m.scroll.GotoTop()
	}
	return body
}

// scrollHelpTo puts the named section's heading at the top of the
// viewport. An unknown or empty name leaves the view at the start.
func (m *DialogModel) scrollHelpTo(body, section string) {
	if section == "" {
		return
	}
	for i, line := range strings.Split(body, "\n") {
		if strings.TrimSpace(ansi.Strip(line)) == section {
			m.scroll.SetYOffset(i)
			return
		}
	}
}

// helpSectionFor maps where the user is to the part of the help that
// answers it.
func helpSectionFor(ctx keyContext) string {
	if ctx.focus == PanelConsole {
		return "Console"
	}
	switch ctx.tab {
	case TabHistory:
		return "History tab"
	default:
		return "File actions"
	}
}

func (m *DialogModel) OpenForceUpdate(paths []string) {
	m.kind = DialogForceUpdate
	m.files = paths
}

// OpenDeleteBackups asks whether to delete backups, the backup copies
// found below dir (both as working-copy paths).
func (m *DialogModel) OpenDeleteBackups(dir string, backups []string) {
	m.kind = DialogDeleteBackups
	m.path = dir
	m.files = backups
}

// OpenInTheWay opens the resolution dialog for paths CVS reported as
// "move away" — local files that blocked the server's version from
// being pulled. The user picks one action that applies to all paths
// (move-aside / delete / keep).
func (m *DialogModel) OpenInTheWay(paths []string) {
	m.kind = DialogInTheWay
	m.files = paths
	if len(paths) > 0 {
		m.path = paths[0]
	}
}

func (m *DialogModel) OpenNotice(path, content string) {
	m.kind = DialogNotice
	m.path = path
	w := min(m.width-6, 80)
	h := min(m.height-10, 30)
	m.scroll = viewport.New(w, h)
	m.scroll.SetContent(content)
}

func (m *DialogModel) Close() {
	m.kind = DialogNone
	m.input.Blur()
}

// SetSize takes the App's layout envelope. Dialogs are overlays sized to
// the full terminal, so the App passes the screen size via LeftW and
// Height; RightW is unused.
// dialogBoxWidth is the width of every dialog frame. The help modal
// used to size its viewport to 78 while the frame it lives in was
// capped at 55, so its text was wrapped for a box twice as wide as the
// one on screen.
func dialogBoxWidth(total int) int { return min(total-4, 55) }

func (m *DialogModel) SetSize(d PanelDims) {
	m.width = d.LeftW
	m.height = d.Height
}

func (m DialogModel) Active() bool {
	return m.kind != DialogNone
}

// Messages produced by dialogs
type commitMsg struct {
	message string
	// untracked are paths that need a `cvs add` before the commit (i.e.,
	// files that were marked while still in `?` status). Empty for the
	// common case where everything is already tracked.
	untracked []string
	// files are all paths to include in the commit (= untracked + the
	// already-tracked A/M/C files). After cvs-add the untracked ones
	// transition to A and become commit-able in the same operation.
	files []string
}
type revertMsg struct{ path string }

// revertBulkMsg dispatches the bulk-revert flow from the Marked tab.
// Carries per-path statuses so the action handler can pick the right
// cvs sequence (rm + update for C, cvs update -C for M).
type revertBulkMsg struct {
	paths    []string
	statuses map[string]string
}

// restoreRevMsg is dispatched from the DialogRestoreRev confirmation;
// the handler runs cvs update -C -r <rev> <path>, refreshes status for
// the path and invalidates the per-file History cache so the working
// pseudo-row reflects the checkout.
type restoreRevMsg struct {
	path string
	rev  string
}

// removeMsg carries the user's confirmation from the Remove dialog. paths
// is non-empty (single or bulk); statuses[path] is the CVS status code
// each file had at dialog-open time so doRemove can pick the right cvs
// command per file.
type removeMsg struct {
	paths    []string
	statuses map[string]string
}

// removeDoneMsg reports the outcome of doRemove. The handler in App.Update
// turns this into a banner notification, drops the paths from marked on
// success, and dispatches a follow-up status refresh. err is the first
// error encountered, or nil on success.
type removeDoneMsg struct {
	paths []string
	err   error
}
type ignoreMsg struct {
	path   string
	choice int // 1=local, 2=global pattern, 3=global exact
}
type conflictResolveMsg struct {
	path   string
	choice string // "local" or "server"
}
type forceUpdateMsg struct {
	paths []string
}

// deleteBackupsMsg is the yes to the delete-backups question: delete
// backups, the copies the question listed below dir.
type deleteBackupsMsg struct {
	dir     string
	backups []string
}

// inTheWayChoice is the action the user picked in the "move away"
// resolution dialog.
type inTheWayChoice int

const (
	inTheWayKeep      inTheWayChoice = iota // do nothing — keep local files, server versions stay out
	inTheWayMoveAside                       // rename each local file to "<name>.moved-by-lazycvs", then re-update
	inTheWayDelete                          // os.Remove each local file, then re-update
)

// inTheWayResolveMsg carries the user's chosen action for the
// blocking paths. The handler in app_core.go performs the disk
// operations and re-runs cvs update on the now-unblocked paths.
type inTheWayResolveMsg struct {
	paths  []string
	choice inTheWayChoice
}

type editorClosedMsg struct {
	path string
	err  error
}

// commitMessageEditedMsg is dispatched by openCommitEditor after $EDITOR
// closes. message is the user's text with comment lines stripped (empty
// means "abort the commit"); err is non-nil if the editor invocation
// itself failed.
type commitMessageEditedMsg struct {
	message string
	err     error
}

// ensureParentDirs adds any ancestor directories of relPath that are not yet
// known to CVS (i.e. missing a CVS/ subdirectory). Directories are added
// top-down so that `cvs add <file>` inside a new directory tree succeeds.
// Returns the first cvs failure encountered — non-nil means later file adds
// under that ancestor will likely fail too, and the caller can short-circuit
// or surface the error instead of letting the operation silently degrade.
func ensureParentDirs(exec *cvs.CVSExecutor, relPath string) error {
	dir := filepath.Dir(relPath)
	if dir == "." || dir == "" {
		return nil
	}
	// Collect ancestors that need adding (bottom-up), then add top-down.
	var missing []string
	for d := dir; d != "." && d != ""; d = filepath.Dir(d) {
		cvsDir := filepath.Join(exec.WorkDir, d, "CVS")
		if info, err := os.Stat(cvsDir); err == nil && info.IsDir() {
			break
		}
		missing = append(missing, d)
	}
	for i := len(missing) - 1; i >= 0; i-- {
		if err := cvs.Failure(exec.Run("add", missing[i])); err != nil {
			return err
		}
	}
	return nil
}

// doCommit runs `cvs add` for any untracked paths first (one command per
// file so each shows in the console), then a single `cvs commit -m msg` for
// all files. After cvs-add the untracked files are in A status and the
// single commit picks them up alongside the existing A/M/C/R entries.
//
// Returns commitDoneMsg with the first error encountered (if any). The
// commitDoneMsg handler in App.Update is responsible for the banner, the
// marked-set cleanup, and the follow-up status refresh.
func doCommit(exec *cvs.CVSExecutor, message string, untracked, files []string) tea.Cmd {
	return func() tea.Msg {
		if err := validatePaths(exec, files...); err != nil {
			return commitDoneMsg{files: files, message: message, err: err}
		}
		var firstErr error
		for _, p := range untracked {
			if err := ensureParentDirs(exec, p); err != nil {
				if firstErr == nil {
					firstErr = err
				}
				continue // skip the add; cvs would fail with a confusing
				// "no such directory" error anyway, and the captured
				// firstErr will surface the actual root cause.
			}
			r, err := exec.Run(addArgs(exec.WorkDir, p)...)
			if firstErr == nil {
				firstErr = cvs.Failure(r, err)
			}
		}
		// Bail before the commit step if any add failed — cvs commit
		// would otherwise try to commit files whose add never ran and
		// the user would see a misleading "commit failed" message
		// hiding the original ensureParentDirs / add error.
		if firstErr != nil {
			return commitDoneMsg{files: files, message: message, err: firstErr}
		}
		args := []string{"commit", "-m", message}
		args = append(args, files...)
		r, err := exec.Run(args...)
		firstErr = cvs.Failure(r, err)
		return commitDoneMsg{files: files, message: message, err: firstErr}
	}
}

// doRevert reverts a single file driven by the per-file Revert dialog.
// status is the file's current CVS status code (M/C/…) captured at the
// time of dispatch — needed so revertOne can pick the right cvs
// sequence (update -C for M; rm + update for C, see comment there).
func doRevert(exec *cvs.CVSExecutor, path, status string) tea.Cmd {
	return func() tea.Msg {
		// Create backup. path is relative to the working copy — join
		// with WorkDir so the backup works no matter which directory
		// lazycvs was launched from (cwd and WorkDir often differ when
		// the user starts from a subdir or via the lcvs shell helper).
		if writeBackupFile(exec.WorkDir, path) {
			exec.Log.LogFileOp("cp "+path+" "+path+backupSuffix+"  # pre-revert safety copy", nil)
		}
		outcome, err := revertOne(exec, exec.WorkDir, path, status)
		return actionDoneMsg{paths: []string{path}, err: err, reverted: outcome}
	}
}

// doRestoreRev runs `cvs update -C -r <rev> <path>` to forcibly check
// out the given revision into the working copy. Any local changes
// (M/C/A) are discarded; the user already confirmed in the dialog.
// Reuses actionDoneMsg so the existing handler clears the progress
// banner, refreshes status for the dir, and invalidates the History
// cache for the path.
func doRestoreRev(exec *cvs.CVSExecutor, path, rev string) tea.Cmd {
	return func() tea.Msg {
		// Backup mirrors doRevert: keep a copy of whatever's on disk in
		// case the user decides the restore was a mistake.
		if writeBackupFile(exec.WorkDir, path) {
			exec.Log.LogFileOp("cp "+path+" "+path+backupSuffix+"  # pre-restore safety copy", nil)
		}
		err := cvs.Failure(exec.Run("update", "-C", "-r", rev, path))
		return actionDoneMsg{paths: []string{path}, err: err}
	}
}

// doRemove deletes each path from the working copy and (when applicable)
// tells CVS to schedule it for removal at the next commit. Behavior per
// path is decided from the status passed in `statuses` AND whether the
// file still exists on disk:
//   - "?"            : just delete from disk (CVS doesn't know about it)
//   - "A"            : `cvs remove -f` un-schedules the add
//   - "" / M / C / U + on-disk : `cvs remove -f` deletes the working
//     file AND schedules removal; status becomes R.
//   - "" / M / C / U + missing : `cvs remove` (no -f) only schedules.
//     The user already deleted the file with `rm` and
//     sees it as `(server)` in the listing; -f would
//     then fail trying to delete a file that isn't
//     there.
//   - "R"            : already scheduled — no-op
//
// Returns removeDoneMsg with the first error encountered (or nil on success).
// The handler in App.Update is responsible for the banner, the marked-set
// cleanup, and the follow-up status refresh. Single-file removal is just
// the len(paths)==1 case.
func doRemove(executor *cvs.CVSExecutor, paths []string, statuses map[string]string) tea.Cmd {
	return func() tea.Msg {
		if err := validatePaths(executor, paths...); err != nil {
			return removeDoneMsg{paths: paths, err: err}
		}
		var firstErr error
		for _, path := range paths {
			var err error
			switch statuses[path] {
			case "R":
				// already removed — nothing to do
			case "?":
				// untracked — just delete the file
				abs := filepath.Join(executor.WorkDir, path)
				err = os.Remove(abs)
				executor.Log.LogFileOp("rm "+path+"  # remove untracked", err)
			default:
				// Pick -f vs no-flag based on whether the file is still
				// on disk. cvs remove -f insists on deleting first, so
				// it bombs when the user already rm'd the file.
				args := []string{"remove", "-f", path}
				if _, statErr := os.Stat(filepath.Join(executor.WorkDir, path)); os.IsNotExist(statErr) {
					args = []string{"remove", path}
				}
				r, runErr := executor.Run(args...)
				err = cvs.Failure(r, runErr)
			}
			if err != nil && firstErr == nil {
				firstErr = err
			}
		}
		return removeDoneMsg{paths: paths, err: firstErr}
	}
}

func openEditor(path string) tea.Cmd {
	editor := os.Getenv("EDITOR")
	if editor == "" {
		editor = "vim"
	}
	c := exec.Command(editor, path)
	return tea.ExecProcess(c, func(err error) tea.Msg {
		return editorClosedMsg{path: path, err: err}
	})
}

// openCommitEditor creates a temp file pre-filled with currentMsg plus
// a comment header listing the files to commit, suspends to $EDITOR
// so the user can write a multi-line message, then reads the file
// back and emits commitMessageEditedMsg with the comment lines stripped.
//
// The dispatch happens in tea.ExecProcess's callback so the TUI is
// suspended during the edit and restored cleanly afterward — same
// pattern the e key uses for editing files.
func openCommitEditor(currentMsg string, files []string, statuses map[string]string) tea.Cmd {
	tmp, err := os.CreateTemp("", "lazycvs-commit-*.txt")
	if err != nil {
		return func() tea.Msg { return commitMessageEditedMsg{err: err} }
	}
	if currentMsg != "" {
		fmt.Fprintln(tmp, currentMsg)
	} else {
		fmt.Fprintln(tmp, "")
	}
	fmt.Fprintln(tmp, "")
	fmt.Fprintln(tmp, "# Commit message for lazycvs")
	fmt.Fprintln(tmp, "# Lines starting with # are ignored.")
	fmt.Fprintln(tmp, "# Save and quit to commit; leave empty to abort.")
	fmt.Fprintln(tmp, "#")
	fmt.Fprintln(tmp, "# Files:")
	for _, f := range files {
		st := statuses[f]
		if st == "" {
			st = " "
		}
		fmt.Fprintf(tmp, "#   %s  %s\n", st, f)
	}
	path := tmp.Name()
	tmp.Close()

	editor := os.Getenv("EDITOR")
	if editor == "" {
		editor = "vim"
	}
	c := exec.Command(editor, path)
	return tea.ExecProcess(c, func(err error) tea.Msg {
		defer os.Remove(path)
		if err != nil {
			return commitMessageEditedMsg{err: err}
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return commitMessageEditedMsg{err: readErr}
		}
		return commitMessageEditedMsg{message: stripCommentLines(string(data))}
	})
}

// stripCommentLines removes lines starting with '#' from s and trims
// surrounding whitespace, matching the convention used by git commit
// messages.
func stripCommentLines(s string) string {
	var keep []string
	for _, line := range strings.Split(s, "\n") {
		if !strings.HasPrefix(line, "#") {
			keep = append(keep, line)
		}
	}
	return strings.TrimSpace(strings.Join(keep, "\n"))
}

func (m DialogModel) Update(msg tea.Msg) (DialogModel, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyMsg:
		switch m.kind {
		case DialogCommit:
			return m.updateCommit(msg)
		case DialogRevert:
			return m.updateRevert(msg)
		case DialogRestoreRev:
			return m.updateRestoreRev(msg)
		case DialogCheckoutRoot:
			return m.updateCheckoutRoot(msg)
		case DialogCheckoutModule:
			return m.updateCheckoutModule(msg)
		case DialogRecent:
			return m.updateRecent(msg)
		case DialogRemove:
			return m.updateRemove(msg)
		case DialogIgnore:
			return m.updateIgnore(msg)
		case DialogConflict:
			return m.updateConflict(msg)
		case DialogForceUpdate:
			return m.updateForceUpdate(msg)
		case DialogDeleteBackups:
			return m.updateDeleteBackups(msg)
		case DialogInTheWay:
			return m.updateInTheWay(msg)
		case DialogNotice:
			if key.Matches(msg, keys.Escape) || msg.String() == "q" || msg.String() == "p" {
				m.Close()
				return m, nil
			}
			var cmd tea.Cmd
			m.scroll, cmd = m.scroll.Update(msg)
			return m, cmd
		case DialogHelp:
			// While typing a filter the keys belong to the filter:
			// "q" is a letter there, not quit — the same rule the
			// commit input follows.
			if m.helpFiltering {
				switch {
				case key.Matches(msg, keys.Escape):
					m.helpFiltering = false
					m.helpFilter = ""
					m.setHelpContent()
				case key.Matches(msg, keys.Enter):
					m.helpFiltering = false // keep the result, scroll it
				case msg.Type == tea.KeyBackspace:
					if n := len(m.helpFilter); n > 0 {
						m.helpFilter = m.helpFilter[:n-1]
						m.setHelpContent()
					}
				case msg.Type == tea.KeyRunes:
					m.helpFilter += string(msg.Runes)
					m.setHelpContent()
				}
				return m, nil
			}
			if msg.String() == "/" {
				m.helpFiltering = true
				return m, nil
			}
			if key.Matches(msg, keys.Escape) || msg.String() == "?" || msg.String() == "q" {
				if m.helpFilter != "" {
					// First Esc drops the filter, second closes: the
					// same "one layer at a time" rule the History tab
					// uses for its comparison.
					m.helpFilter = ""
					m.setHelpContent()
					return m, nil
				}
				m.Close()
				return m, nil
			}
			var cmd tea.Cmd
			m.scroll, cmd = m.scroll.Update(msg)
			return m, cmd
		}
	}

	// Update text input if in commit mode or root-prompt phase of the
	// bootstrap dialog.
	if m.kind == DialogCommit || m.kind == DialogCheckoutRoot {
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		return m, cmd
	}
	return m, nil
}

// HandleMouse lets the wheel scroll the scrollable dialogs (help and
// notice share the viewport; the recent-changes list moves its
// cursor). Other dialog kinds are single-screen prompts — the mouse is
// deliberately ignored there so a stray wheel flick over a
// confirmation can't change anything.
func (m *DialogModel) HandleMouse(msg tea.MouseMsg) {
	switch m.kind {
	case DialogHelp, DialogNotice:
		switch msg.Button {
		case tea.MouseButtonWheelUp:
			m.scroll.LineUp(3)
		case tea.MouseButtonWheelDown:
			m.scroll.LineDown(3)
		}
	case DialogRecent:
		switch msg.Button {
		case tea.MouseButtonWheelUp:
			m.recentCursor = clamp(m.recentCursor-3, 0, max(0, len(m.recentEntries)-1))
		case tea.MouseButtonWheelDown:
			m.recentCursor = clamp(m.recentCursor+3, 0, max(0, len(m.recentEntries)-1))
		}
		m.recentOffset = ensureCursorVisible(m.recentCursor, m.recentOffset, m.recentVisibleRows())
	}
}

// recentVisibleRows is the row budget for the recent-changes list:
// terminal height minus the dialog chrome (title, legend, help line,
// box borders/padding), clamped to something sane.
func (m DialogModel) recentVisibleRows() int {
	return clamp(m.height-12, 5, 30)
}

func (m DialogModel) updateRecent(msg tea.KeyMsg) (DialogModel, tea.Cmd) {
	last := max(0, len(m.recentEntries)-1)
	switch {
	case key.Matches(msg, keys.Escape), msg.String() == "q", msg.String() == "H":
		m.Close()
		return m, nil
	case msg.String() == "r":
		// Force-refresh: the dialog STAYS open showing the current
		// list; the delta fetch patches it in place when it lands.
		dir := m.recentDir
		return m, func() tea.Msg { return recentReloadMsg{dir: dir} }
	case key.Matches(msg, keys.Down):
		m.recentCursor = clamp(m.recentCursor+1, 0, last)
	case key.Matches(msg, keys.Up):
		m.recentCursor = clamp(m.recentCursor-1, 0, last)
	case key.Matches(msg, keys.Top):
		m.recentCursor = 0
	case key.Matches(msg, keys.Bottom):
		m.recentCursor = last
	case key.Matches(msg, keys.PageDown):
		m.recentCursor = clamp(m.recentCursor+m.recentVisibleRows(), 0, last)
	case key.Matches(msg, keys.PageUp):
		m.recentCursor = clamp(m.recentCursor-m.recentVisibleRows(), 0, last)
	case key.Matches(msg, keys.Enter):
		if m.recentCursor < len(m.recentEntries) {
			path := m.recentEntries[m.recentCursor].wcPath
			m.Close()
			return m, func() tea.Msg { return recentOpenMsg{path: path} }
		}
	}
	m.recentOffset = ensureCursorVisible(m.recentCursor, m.recentOffset, m.recentVisibleRows())
	return m, nil
}

func (m DialogModel) viewRecent() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n\n", titleStyle.Render(m.recentTitle))
	if len(m.recentEntries) == 0 {
		fmt.Fprintf(&b, "No recorded changes in the last %d day(s).\n\n", m.recentDays)
		b.WriteString(helpStyle.Render("esc: close"))
		return b.String()
	}
	age := ""
	if !m.recentFetchedAt.IsZero() {
		age = fmt.Sprintf("   fetched %s ago", time.Since(m.recentFetchedAt).Round(time.Second))
	}
	b.WriteString(mutedStyle.Render(fmt.Sprintf(
		"%d change(s), newest first.   M=commit  A=add  R=remove%s\n\n", len(m.recentEntries), age)))

	visible := m.recentVisibleRows()
	end := min(m.recentOffset+visible, len(m.recentEntries))
	maxW := max(20, m.width-12)
	for i := m.recentOffset; i < end; i++ {
		en := m.recentEntries[i]
		line := fmt.Sprintf("%s  %s %-6s %-10s %s",
			en.event.Time.Local().Format("2006-01-02 15:04"),
			en.event.Code, en.event.Rev, en.event.User, en.label)
		line = ansi.Truncate(line, maxW, "…")
		if i == m.recentCursor {
			line = lipgloss.NewStyle().Reverse(true).Render(line)
		}
		b.WriteString(line + "\n")
	}
	if rest := len(m.recentEntries) - end; rest > 0 {
		b.WriteString(mutedStyle.Render(fmt.Sprintf("… %d more below\n", rest)))
	}
	b.WriteString("\n" + helpStyle.Render("enter: open file history   r: reload   j/k: move   esc: close"))
	return b.String()
}

func (m DialogModel) updateCommit(msg tea.KeyMsg) (DialogModel, tea.Cmd) {
	switch {
	case key.Matches(msg, keys.Escape):
		m.Close()
		return m, nil
	case key.Matches(msg, keys.Enter):
		message := m.input.Value()
		// Universal commit: include untracked (?), added (A), modified (M),
		// conflict (C), removed (R). The handler runs `cvs add` for ?
		// files first, then a single `cvs commit` for everything.
		// Mirrors isCommittable in marked.go.
		var untracked, files []string
		for _, f := range m.files {
			s := m.commitStatuses[f]
			switch s {
			case "?":
				untracked = append(untracked, f)
				files = append(files, f)
			case "A", "M", "C", "R":
				files = append(files, f)
			}
		}
		if len(files) == 0 {
			return m, nil // nothing committable; keep dialog open
		}
		m.Close()
		return m, func() tea.Msg {
			return commitMsg{message: message, untracked: untracked, files: files}
		}
	}

	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	return m, cmd
}

func (m DialogModel) updateRevert(msg tea.KeyMsg) (DialogModel, tea.Cmd) {
	switch {
	case key.Matches(msg, keys.Yes):
		// Bulk vs single-file is decided by whether OpenRevertBulk
		// populated files. Both routes go through the same dialog +
		// confirmation; the message split happens here.
		if len(m.files) > 0 {
			paths := m.files
			statuses := m.commitStatuses
			m.Close()
			return m, func() tea.Msg {
				return revertBulkMsg{paths: paths, statuses: statuses}
			}
		}
		path := m.path
		m.Close()
		return m, func() tea.Msg {
			return revertMsg{path: path}
		}
	case key.Matches(msg, keys.No), key.Matches(msg, keys.Escape):
		m.Close()
		return m, nil
	}
	return m, nil
}

func (m DialogModel) updateRestoreRev(msg tea.KeyMsg) (DialogModel, tea.Cmd) {
	switch {
	case key.Matches(msg, keys.Yes):
		path, rev := m.path, m.restoreRev
		m.Close()
		return m, func() tea.Msg {
			return restoreRevMsg{path: path, rev: rev}
		}
	case key.Matches(msg, keys.No), key.Matches(msg, keys.Escape):
		m.Close()
		return m, nil
	}
	return m, nil
}

func (m DialogModel) updateRemove(msg tea.KeyMsg) (DialogModel, tea.Cmd) {
	switch {
	case key.Matches(msg, keys.Yes):
		paths := m.files
		statuses := m.commitStatuses
		m.Close()
		return m, func() tea.Msg {
			return removeMsg{paths: paths, statuses: statuses}
		}
	case key.Matches(msg, keys.No), key.Matches(msg, keys.Escape):
		m.Close()
		return m, nil
	}
	return m, nil
}

func (m DialogModel) updateIgnore(msg tea.KeyMsg) (DialogModel, tea.Cmd) {
	switch msg.String() {
	case "1", "2", "3":
		choice := int(msg.String()[0] - '0')
		path := m.path
		m.Close()
		return m, func() tea.Msg {
			return ignoreMsg{path: path, choice: choice}
		}
	case "esc":
		m.Close()
		return m, nil
	}
	return m, nil
}

func (m DialogModel) updateForceUpdate(msg tea.KeyMsg) (DialogModel, tea.Cmd) {
	switch {
	case key.Matches(msg, keys.Yes):
		paths := m.files
		m.Close()
		return m, func() tea.Msg {
			return forceUpdateMsg{paths: paths}
		}
	case key.Matches(msg, keys.No), key.Matches(msg, keys.Escape):
		m.Close()
		return m, nil
	}
	return m, nil
}

func (m DialogModel) updateDeleteBackups(msg tea.KeyMsg) (DialogModel, tea.Cmd) {
	switch {
	case key.Matches(msg, keys.Yes):
		dir, backups := m.path, m.files
		m.Close()
		return m, func() tea.Msg {
			return deleteBackupsMsg{dir: dir, backups: backups}
		}
	case key.Matches(msg, keys.No), key.Matches(msg, keys.Escape):
		m.Close()
		return m, nil
	}
	return m, nil
}

// updateInTheWay handles the "move away" resolution dialog. The chosen
// action applies to every blocking path; per-file editing isn't
// supported (rare enough that the user can drop to the shell).
func (m DialogModel) updateInTheWay(msg tea.KeyMsg) (DialogModel, tea.Cmd) {
	switch msg.String() {
	case "m":
		paths := m.files
		m.Close()
		return m, func() tea.Msg {
			return inTheWayResolveMsg{paths: paths, choice: inTheWayMoveAside}
		}
	case "d":
		paths := m.files
		m.Close()
		return m, func() tea.Msg {
			return inTheWayResolveMsg{paths: paths, choice: inTheWayDelete}
		}
	case "k":
		paths := m.files
		m.Close()
		return m, func() tea.Msg {
			return inTheWayResolveMsg{paths: paths, choice: inTheWayKeep}
		}
	}
	if key.Matches(msg, keys.Escape) {
		paths := m.files
		m.Close()
		return m, func() tea.Msg {
			return inTheWayResolveMsg{paths: paths, choice: inTheWayKeep}
		}
	}
	return m, nil
}

func (m DialogModel) updateConflict(msg tea.KeyMsg) (DialogModel, tea.Cmd) {
	switch msg.String() {
	case "l":
		path := m.path
		m.Close()
		return m, func() tea.Msg {
			return conflictResolveMsg{path: path, choice: "local"}
		}
	case "s":
		path := m.path
		m.Close()
		return m, func() tea.Msg {
			return conflictResolveMsg{path: path, choice: "server"}
		}
	case "e":
		path := m.path
		m.Close()
		return m, openEditor(path)
	case "esc":
		m.Close()
		return m, nil
	}
	return m, nil
}

func (m DialogModel) View() string {
	if m.kind == DialogNone {
		return ""
	}

	boxWidth := dialogBoxWidth(m.width)
	boxStyle := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(colorActive).
		Padding(1, 2).
		Width(boxWidth)

	var content string
	switch m.kind {
	case DialogCommit:
		content = m.viewCommit()
	case DialogRevert:
		content = m.viewRevert()
	case DialogRestoreRev:
		content = m.viewRestoreRev()
	case DialogCheckoutRoot:
		content = m.viewCheckoutRoot()
	case DialogCheckoutModule:
		content = m.viewCheckoutModule()
	case DialogRemove:
		content = m.viewRemove()
	case DialogIgnore:
		content = m.viewIgnore()
	case DialogConflict:
		content = m.viewConflict()
	case DialogForceUpdate:
		content = m.viewForceUpdate()
	case DialogDeleteBackups:
		content = m.viewDeleteBackups()
	case DialogInTheWay:
		content = m.viewInTheWay()
	case DialogNotice:
		content = m.viewNotice()
	case DialogHelp:
		content = m.viewHelp()
	case DialogRecent:
		content = m.viewRecent()
	}

	return boxStyle.Render(content)
}

func (m DialogModel) viewCommit() string {
	var b strings.Builder
	// Split marked files by committability so the dialog body can
	// focus on what will actually be sent to `cvs commit` and report
	// the skipped count separately. Same predicate as marked.go's isCommittable.
	var committable, skipped []string
	for _, f := range m.files {
		if isCommittable(m.commitStatuses[f]) {
			committable = append(committable, f)
		} else {
			skipped = append(skipped, f)
		}
	}

	fmt.Fprintf(&b, "%s\n\n", titleStyle.Render(fmt.Sprintf("Commit (%d of %d)", len(committable), len(m.files))))

	if len(committable) == 0 {
		fmt.Fprintf(&b, "No committable files among %d marked.\n", len(m.files))
		b.WriteString(mutedStyle.Render("All marked files are clean or up-to-date —\nthey may already be committed.\n\n"))
		// `s` is the global status-refresh key but the dialog's text
		// input swallows it; only esc actually works from this state.
		b.WriteString(helpStyle.Render("esc: close   (then press s to refresh status)"))
		return b.String()
	}

	// header (3) + skipped line (2) + message label (2) + input (1) +
	// blank (1) + help (1) + box border/padding (4). Anything left
	// over is the file-list budget; cap below that to keep a hint
	// of the message input visible even on very small terminals.
	const commitDialogChromeLines = 14
	maxFiles := m.height - commitDialogChromeLines
	if maxFiles < 4 {
		maxFiles = 4
	}

	b.WriteString("Files:\n")
	visible := committable
	truncated := 0
	if len(committable) > maxFiles {
		visible = committable[:maxFiles-1]
		truncated = len(committable) - len(visible)
	}
	for _, f := range visible {
		s := m.commitStatuses[f]
		label := statusStyle(s).Width(2).Render(s)
		line := "  " + label + "  " + f
		if s == "?" {
			line += mutedStyle.Render("  (will be added first)")
		}
		b.WriteString(line + "\n")
	}
	if truncated > 0 {
		b.WriteString(mutedStyle.Render(fmt.Sprintf("  … %s more committable\n", countLabel(truncated, "file"))))
	}
	if len(skipped) > 0 {
		b.WriteString(mutedStyle.Render(fmt.Sprintf("\nSkipped: %s — clean or up-to-date\n", countLabel(len(skipped), "file"))))
	}
	b.WriteString("\nMessage:\n")
	b.WriteString(m.input.View() + "\n\n")
	b.WriteString(helpStyle.Render("enter:commit  esc:cancel"))
	return b.String()
}

func (m DialogModel) viewRevert() string {
	var b strings.Builder
	b.WriteString(titleStyle.Render("Revert") + "\n\n")

	if len(m.files) > 0 {
		// Bulk-revert confirmation: show counts per status so the user
		// sees what they're agreeing to discard. Same shape as the
		// bulk-remove dialog (viewRemove) so the two flows feel
		// consistent.
		var mCount, cCount, otherCount int
		for _, p := range m.files {
			switch m.commitStatuses[p] {
			case "M":
				mCount++
			case "C":
				cCount++
			default:
				otherCount++
			}
		}
		fmt.Fprintf(&b, "Revert %s?\n\n", countLabel(len(m.files), "file"))
		if mCount > 0 {
			fmt.Fprintf(&b, "  %d modified — local edits discarded (cvs update -C)\n", mCount)
		}
		if cCount > 0 {
			fmt.Fprintf(&b, "  %d in conflict — markers + edits discarded (rm + cvs update)\n", cCount)
		}
		if otherCount > 0 {
			fmt.Fprintf(&b, "  %d other status — handled as M\n", otherCount)
		}
		b.WriteString("\n")
		// Show the first handful of paths so the user can sanity-check
		// the scope. Cap at 8 to keep the dialog readable on small
		// terminals; the count above always carries the full figure.
		const maxList = 8
		shown := len(m.files)
		if shown > maxList {
			shown = maxList
		}
		for i := 0; i < shown; i++ {
			st := m.commitStatuses[m.files[i]]
			label := "  "
			if st != "" {
				label = statusStyle(st).Width(2).Render(st)
			}
			fmt.Fprintf(&b, "  %s  %s\n", label, m.files[i])
		}
		if len(m.files) > maxList {
			fmt.Fprintf(&b, "  %s\n", mutedStyle.Render(
				fmt.Sprintf("… and %d more", len(m.files)-maxList)))
		}
		b.WriteString("\n")
		b.WriteString(mutedStyle.Render(
			"Per-file backups land next to each as <file>.lazycvs-backup.") + "\n\n")
		b.WriteString(helpStyle.Render("y:revert all  n:cancel"))
		return b.String()
	}

	// Single-file confirmation (file-action `r`).
	fmt.Fprintf(&b, "Revert %s?\n\n", m.path)
	b.WriteString("Local changes will be overwritten.\n")
	fmt.Fprintf(&b, "Backup: %s.lazycvs-backup\n\n", m.path)
	b.WriteString(helpStyle.Render("y:revert  n:cancel"))
	return b.String()
}

func (m DialogModel) viewRestoreRev() string {
	var b strings.Builder
	b.WriteString(titleStyle.Render("Restore revision") + "\n\n")
	fmt.Fprintf(&b, "Check out %s at %s into the working copy?\n\n",
		m.path, keyStyle.Render(m.restoreRev))
	switch m.restoreStatus {
	case "M":
		b.WriteString("⚠ Working copy has local modifications.\n")
		b.WriteString("  They will be discarded.\n\n")
	case "C":
		b.WriteString("⚠ Working copy is in conflict (C).\n")
		b.WriteString("  Conflict markers + your local changes will be discarded.\n\n")
	case "A":
		b.WriteString("⚠ File is scheduled as Added (A) but not committed.\n")
		b.WriteString("  The schedule and your local content will be discarded.\n\n")
	default:
		b.WriteString(mutedStyle.Render(
			"Working copy is clean — the file will simply be\n" +
				"replaced with the chosen revision.\n\n"))
	}
	b.WriteString(mutedStyle.Render(
		"Runs `cvs update -C -r " + m.restoreRev + " " + m.path + "`.\n\n"))
	b.WriteString(helpStyle.Render("y:restore  n:cancel"))
	return b.String()
}

func (m DialogModel) viewRemove() string {
	var b strings.Builder
	b.WriteString(titleStyle.Render("Remove") + "\n\n")

	// Single-file detail view: keep the existing wording so the most
	// common case stays unchanged.
	if len(m.files) <= 1 {
		path := m.path
		status := ""
		if len(m.files) == 1 {
			status = m.commitStatuses[path]
		}
		fmt.Fprintf(&b, "Remove %s?\n\n", path)
		switch status {
		case "?":
			b.WriteString("Untracked file — will be deleted from disk only.\n\n")
		case "A":
			b.WriteString("Added but not committed — un-schedules the add\n")
			b.WriteString("and deletes the file from disk.\n\n")
		case "R":
			b.WriteString("Already scheduled for removal — nothing to do.\n\n")
		default:
			// Wording covers both branches in doRemove: file present →
			// cvs remove -f deletes + schedules; file already gone (the
			// (server) case after a manual rm) → cvs remove just
			// schedules. Either way the end state is R + needs commit.
			b.WriteString("Schedules removal in CVS (and deletes the\n")
			b.WriteString("working copy if it's still on disk). Status\n")
			b.WriteString("becomes R until you commit.\n\n")
		}
		b.WriteString(helpStyle.Render("y:remove  n:cancel"))
		return b.String()
	}

	// Bulk view: list each file with its status code so the user can
	// review exactly what will happen before confirming.
	fmt.Fprintf(&b, "Remove %s?\n\n", countLabel(len(m.files), "file"))
	for _, p := range m.files {
		st := m.commitStatuses[p]
		marker := " "
		if st != "" {
			marker = st
		}
		fmt.Fprintf(&b, "  %s  %s\n", marker, p)
	}
	b.WriteString("\nUntracked (?) → deleted from disk only.\n")
	b.WriteString("Added (A)     → un-scheduled, deleted from disk.\n")
	b.WriteString("Tracked / M / C / U → deleted, scheduled for removal\n")
	b.WriteString("                      (status → R until next commit).\n\n")
	b.WriteString(helpStyle.Render("y:remove  n:cancel"))
	return b.String()
}

func (m DialogModel) viewIgnore() string {
	var b strings.Builder
	b.WriteString(titleStyle.Render("Ignore") + "\n\n")
	fmt.Fprintf(&b, "Ignore %s:\n\n", m.path)
	b.WriteString(" [1] This file only (.cvsignore local)\n")
	b.WriteString(" [2] Pattern *" + ext(m.path) + " (global ~/.cvsignore)\n")
	b.WriteString(" [3] \"" + base(m.path) + "\" everywhere (global)\n\n")
	b.WriteString(helpStyle.Render("1-3:choose  esc:cancel"))
	return b.String()
}

func (m DialogModel) viewConflict() string {
	var b strings.Builder
	b.WriteString(titleStyle.Render("Conflict — "+m.path) + "\n\n")

	if m.conflict != nil && len(m.conflict.Regions) > 0 {
		r := m.conflict.Regions[0]
		b.WriteString(fmt.Sprintf("Region %d of %d:\n\n", 1, len(m.conflict.Regions)))
		b.WriteString(titleStyle.Render("LOCAL (yours):") + "\n")
		for _, line := range r.LocalLines {
			b.WriteString("  " + diffAdd.Render(line) + "\n")
		}
		b.WriteString("\n" + titleStyle.Render("SERVER (theirs):") + "\n")
		for _, line := range r.ServerLines {
			b.WriteString("  " + diffDel.Render(line) + "\n")
		}
	}

	b.WriteString("\n" + helpStyle.Render("l:keep local  s:keep server  e:edit  esc:cancel"))
	return b.String()
}

func (m DialogModel) viewNotice() string {
	var b strings.Builder
	b.WriteString(titleStyle.Render(m.path) + "\n\n")
	b.WriteString(m.scroll.View())
	b.WriteString("\n\n" + helpStyle.Render("j/k:scroll  esc:close"))
	return b.String()
}

func (m DialogModel) viewForceUpdate() string {
	var b strings.Builder
	b.WriteString(titleStyle.Render("Force Update") + "\n\n")
	b.WriteString("Overwrite local changes with server version?\n\n")
	for _, f := range m.files {
		if f == "." {
			f = "./  (this directory and everything below)"
		}
		b.WriteString("  " + f + "\n")
	}
	b.WriteString("\n" + lipgloss.NewStyle().Foreground(colorConflict).Render("Local changes are replaced — copies stay as .#<file>.<rev> / <file>.lazycvs-backup") + "\n\n")
	b.WriteString(helpStyle.Render("y:confirm  n:cancel"))
	return b.String()
}

// deleteBackupsFixedLines is what the delete-backups question needs
// besides its file list: border and padding (4), title and blank (2),
// headline and blank (2), the "… more" line (1), blank (1), the two
// lines on what is lost and what stays (2), blank (1), help (1).
const deleteBackupsFixedLines = 14

func (m DialogModel) viewDeleteBackups() string {
	var b strings.Builder
	b.WriteString(titleStyle.Render("Delete Backups") + "\n\n")
	fmt.Fprintf(&b, "Delete %s %s?\n\n", countLabel(len(m.files), "backup"), belowDir(m.path))
	inner := dialogBoxWidth(m.width) - 4
	shown, more := inTheWayListing(m.files, m.height-deleteBackupsFixedLines, inner-2)
	for _, f := range shown {
		b.WriteString("  " + f + "\n")
	}
	if more > 0 {
		fmt.Fprintf(&b, "  … and %d more\n", more)
	}
	b.WriteString("\n" + lipgloss.NewStyle().Foreground(colorConflict).Render("Each holds a file as it was before it was replaced.") + "\n")
	b.WriteString("The files themselves and cvs's .#<file>.<rev> stay.\n\n")
	b.WriteString(helpStyle.Render("y:delete  n:cancel"))
	return b.String()
}

func (m DialogModel) viewInTheWay() string {
	var b strings.Builder
	b.WriteString(titleStyle.Render("Files in the way") + "\n\n")
	if len(m.files) == 1 {
		fmt.Fprintf(&b, "%s exists locally and blocks the server version\n", m.files[0])
		b.WriteString("from being pulled.\n\n")
	} else {
		fmt.Fprintf(&b, "%d local files block the server versions:\n\n", len(m.files))
		inner := dialogBoxWidth(m.width) - 4
		shown, more := inTheWayListing(m.files, m.height-inTheWayFixedLines, inner-2)
		for _, f := range shown {
			b.WriteString("  " + f + "\n")
		}
		if more > 0 {
			fmt.Fprintf(&b, "  … and %d more\n", more)
		}
		b.WriteString("\n")
	}
	// One line each, short enough for the box: the choices must stay
	// on screen however long the list above is.
	b.WriteString("For all of them:\n")
	b.WriteString("  m  move aside as <name>.moved-by-lazycvs, fetch\n")
	b.WriteString("  d  delete the local file, then fetch\n")
	b.WriteString("  k  keep the local file, server version stays out\n\n")
	b.WriteString(helpStyle.Render("m/d/k:choose  esc:keep (cancel)"))
	return b.String()
}

// inTheWayFixedLines is what the in-the-way dialog needs besides its
// file list: border and padding (4), title and blank (2), headline and
// blank (2), the "… more" line (1), blank (1), the four choice lines
// (4), blank (1), help (1).
const inTheWayFixedLines = 16

// inTheWayListing picks the files the in-the-way dialog names: as many
// as fit into room lines (at least one), each cut to width cells with
// its end kept — the file name tells more than the leading directory.
// more is the number of files left out.
func inTheWayListing(files []string, room, width int) (shown []string, more int) {
	n := max(1, min(room, len(files)))
	for _, f := range files[:n] {
		if w := ansi.StringWidth(f); w > width && width > 1 {
			f = "…" + ansi.TruncateLeft(f, w-width+1, "")
		}
		shown = append(shown, f)
	}
	return shown, len(files) - n
}

func (m DialogModel) viewHelp() string {
	var b strings.Builder

	title := titleStyle.Render("Keybindings")
	if m.helpFilter != "" || m.helpFiltering {
		cursor := ""
		if m.helpFiltering {
			cursor = "▌"
		}
		title += "   " + keyStyle.Render("/") + m.helpFilter + cursor
	}
	b.WriteString(title + "\n\n")
	b.WriteString(m.scroll.View())

	var footer string
	switch {
	case m.helpFiltering:
		footer = helpStyle.Render("  type to filter  ") +
			keyStyle.Render("enter") + helpStyle.Render(":keep  ") +
			keyStyle.Render("esc") + helpStyle.Render(":clear")
	case m.helpFilter != "":
		footer = helpStyle.Render(fmt.Sprintf("  ↑/↓:scroll  %.0f%%  ", m.scroll.ScrollPercent()*100)) +
			keyStyle.Render("/") + helpStyle.Render(":filter again  ") +
			keyStyle.Render("esc") + helpStyle.Render(":clear filter")
	default:
		footer = helpStyle.Render(fmt.Sprintf("  ↑/↓:scroll  %.0f%%  ", m.scroll.ScrollPercent()*100)) +
			keyStyle.Render("/") + helpStyle.Render(":filter  ") +
			keyStyle.Render("esc") + helpStyle.Render(":close")
	}
	b.WriteString("\n" + footer)
	return b.String()
}

// helpRow formats one keybinding row as "<keys>  <description>" with a
// fixed-width key column so descriptions line up across rows. Keeps the
// help screen scannable instead of zig-zagging.
// helpRowIndent is the width of the key column plus its padding: where
// a wrapped description has to resume.
const helpRowIndent = 14

// helpRulesWidth is the text width of one rule in the help banner —
// the banner's own hand-wrapped lines below it run to about 60 columns,
// minus the "  1. " in front of a rule.
const helpRulesWidth = 56

func helpRow(k, desc string, width int) string {
	lines := strings.Split(ansi.Wordwrap(desc, width, " -/"), "\n")
	out := "  " + keyStyle.Render(fmt.Sprintf("%-10s", k)) + "  " + lines[0]
	for _, l := range lines[1:] {
		out += "\n" + strings.Repeat(" ", helpRowIndent) + strings.TrimLeft(l, " ")
	}
	return out
}

func helpSection(title string) string {
	return "\n" + titleStyle.Render(title) + "\n" +
		mutedStyle.Render(strings.Repeat("─", len(title))) + "\n"
}

// helpIntro and helpOutro are the prose that frames a section's key
// rows. The rows themselves come from the keymap registry — the table
// owns what a key does, these own the explanation around it.
var helpIntro = map[string]string{
	"Navigation": "  Vertical: arrows / jk move within the pane. Horizontal is a\n" +
		"  ranger/yazi axis: → goes deeper (expand, then cross into the\n" +
		"  right pane), ← goes shallower (fold / walk up; from a right\n" +
		"  pane it returns to the left). Ctrl+h/l/j/k jump panes directly.\n",
}

func helpOutro(section string) string {
	switch section {
	case "Tabs":
		return "\n  " + mutedStyle.Render(
			"Bootstrap: `lazycvs init` in an empty dir to check out a fresh\n"+
				"module from a CVSROOT (TUI prompts for root + module).") + "\n"
	case "CVS":
		return mutedStyle.Render("             cvs rlog; window: history_days (default 7d).\n"+
			"             Enter on a row opens that file's History tab.") + "\n"
	case "History tab":
		return "\n  " + mutedStyle.Render(
			"Top row is the working copy when modified — diff there shows\n"+
				"local changes vs repository.") + "\n"
	case "Console":
		return "\n  " + mutedStyle.Render(
			"Every cvs command and file operation (rm / mv / backup) is\n"+
				"also appended to "+sessionLogPath()) + "\n"
	}
	return ""
}

// helpGoldenWidth is the content width the golden files pin. The live
// dialog renders for whatever width it actually has.
const helpGoldenWidth = 51

func buildHelpContent() string { return buildHelpBody("", helpGoldenWidth) }

// sessionLogPath names the session log in the Console help note. A
// variable so the help golden can pin a machine-independent path: the
// real one carries the user's home directory and OS-specific config
// location, and a golden recorded on one machine fails on every other.
var sessionLogPath = config.DefaultLogPath

// buildHelpBody renders the help. With a filter, only rows whose key or
// description contain it survive, sections with no surviving row
// disappear, and the prose between sections is dropped — when you are
// looking for one key, paragraphs are in the way.
func buildHelpBody(filter string, width int) string {
	var b strings.Builder
	filter = strings.ToLower(strings.TrimSpace(filter))
	filtering := filter != ""
	// Descriptions wrap before the dialog does: left to the viewport, a
	// long one wrapped to column 2 and collided with the key column,
	// turning the list into prose.
	descWidth := max(20, width-helpRowIndent)

	// ── Convention banner ─────────────────────────────────────────
	if !filtering {
		var rules strings.Builder
		for i, rule := range keymapRules {
			lines := strings.Split(ansi.Wordwrap(rule, helpRulesWidth, " "), "\n")
			rules.WriteString(fmt.Sprintf("  %d. %s\n", i+1, lines[0]))
			for _, line := range lines[1:] {
				rules.WriteString("     " + line + "\n")
			}
		}
		b.WriteString(mutedStyle.Render(
			"How the keys work:\n" + rules.String() +
				"The keybar shows the keys that apply to the current row; this\n" +
				"list is all of them. Marks are a worklist: a bulk action\n" +
				"consumes them on success and keeps them on failure (fix +\n" +
				"retry). `a` (add) keeps them for the follow-up commit, `x`\n" +
				"clears them all.\n"))
	}

	// ── Key sections, straight off the registry ───────────────────
	matches := 0
	for _, section := range helpSectionOrder {
		rows := helpRows(section)
		if filtering {
			var kept [][2]string
			for _, row := range rows {
				hay := strings.ToLower(row[0] + " " + row[1])
				if strings.Contains(hay, filter) {
					kept = append(kept, row)
				}
			}
			rows = kept
			if len(rows) == 0 {
				continue
			}
		}
		matches += len(rows)
		b.WriteString(helpSection(section))
		if !filtering {
			if intro := helpIntro[section]; intro != "" {
				b.WriteString(mutedStyle.Render(intro))
			}
		}
		for _, row := range rows {
			b.WriteString(helpRow(row[0], row[1], descWidth) + "\n")
		}
		if !filtering {
			b.WriteString(helpOutro(section))
		}
	}
	if filtering {
		if matches == 0 {
			b.WriteString("\n" + mutedStyle.Render("  no key matches "+filter) + "\n")
		}
		return b.String()
	}

	// ── Status codes ──────────────────────────────────────────────
	// Not part of the filter: it answers "what does this letter mean",
	// which is not a question about keys.
	// Not keys: the legend for the status column, which has no place
	// in a keymap table.
	b.WriteString(helpSection("Status codes"))
	b.WriteString(statusLegend())
	// The tree's badge after a directory name, not a sign of the status
	// column: it shares the "!" and would otherwise read as "blocked".
	b.WriteString("  " + lipgloss.NewStyle().Foreground(colorStale).Render("! stale") +
		" Directory gone from the server (after its name in the tree)\n")
	// Not a status code but a tag after the name; listed here because
	// it is the other thing in a file row that needs a legend.
	b.WriteString("  " + lipgloss.NewStyle().Foreground(colorStale).Render(encodingTag) +
		" Encoding — text not in cvs.expected_encoding; d names the problem\n")

	return b.String()
}

func ext(path string) string {
	for i := len(path) - 1; i >= 0; i-- {
		if path[i] == '.' {
			return path[i:]
		}
		if path[i] == '/' {
			break
		}
	}
	return ""
}

func base(path string) string {
	for i := len(path) - 1; i >= 0; i-- {
		if path[i] == '/' {
			return path[i+1:]
		}
	}
	return path
}
