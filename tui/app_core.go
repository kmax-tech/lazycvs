package tui

import (
	"fmt"
	"github.com/kmax-tech/lazycvs/config"
	"github.com/kmax-tech/lazycvs/cvs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

type Panel int

const (
	PanelLeft Panel = iota
	PanelRight
	PanelConsole
)

// Tab identifies one of the four top-level views. Typed rather than a
// bare int so the keymap registry can say `tabs: []Tab{TabHistory}` and
// have the compiler check it.
type Tab int

const (
	TabTree Tab = iota
	TabFavorites
	TabMarked
	TabHistory
)

type FilesLayout int

const (
	LayoutList FilesLayout = iota // Variant A: dirs left, files right
	LayoutDiff                    // tree incl. files left, the cursor file's diff right
)

// statusRefreshedMsg carries the merged result of the user-triggered
// refresh (`s` key). It bundles two complementary CVS calls so both
// land in the same handler tick — one View() render, atomic state:
//
//	result   — `cvs -n update`: server-side U-status, conflicts
//	           that update would surface, and StaleDirs (only this
//	           call sees dirs removed on the server).
//	statuses — per-partition `cvs status`: per-file WorkingRev
//	           (sticky-tag aware), the only source for baseRevMap.
//
// Running them sequentially produced two frames; the layout shift
// between them caused terminal-diff glitches (doubled headers,
// stray ANSI escapes). Parallel-then-merge gives the same data in
// one frame.
type statusRefreshedMsg struct {
	result   *cvs.UpdateResult
	err      error // the dry run failed (server unreachable, …); result is nil
	statuses []cvs.FileStatus
	// unanswered: directories whose own files `cvs status` gave no
	// answer for, with the reason (see partitionScan).
	unanswered map[string]error
	epoch      uint64
	gen        uint64 // root generation the scan ran against (see App.rootGen)
}

// dirStatusMsg carries the result of a `cvs status` invocation.
//
//	recursive == false (default) — `cvs status -l <dir>`, scanning only
//	  the immediate directory. The handler clears statusMap entries
//	  whose immediate parent equals dir, then merges the new statuses.
//
//	recursive == true — recursive `cvs status [scope]`. The handler
//	  clears every entry under dir's subtree, then merges. Used for
//	  the initial scan and for whole-tree refreshes; the targeted
//	  refresh path (refreshStatusForPaths) keeps the per-dir form
//	  because it only touches a small set of directories.
type dirStatusMsg struct {
	dir       string
	recursive bool
	err       error // cvs failed; statuses is not a result
	statuses  []cvs.FileStatus
	// unanswered: directories of a recursive scan whose own files cvs
	// gave no status for, with the reason; statuses holds the rest.
	unanswered map[string]error
	epoch      uint64
	gen        uint64 // root generation the scan ran against (see App.rootGen)
}

type diffLoadedMsg struct {
	path string
	diff *cvs.DiffResult
	gen  uint64 // root generation (see App.rootGen)
}

type markedStatusMsg struct {
	paths    []string         // files that were checked
	statuses []cvs.FileStatus // results from cvs status
	err      error            // cvs failed; statuses is not a result
	gen      uint64           // root generation (see App.rootGen)
}

// commitDoneMsg is sent by doCommit when its async cvs add+commit sequence
// finishes. The handler turns this into a banner notification, drops the
// committed paths from the marked set (so the Marked tab reflects success),
// and triggers a status refresh. err is non-nil if any cvs invocation failed.
type commitDoneMsg struct {
	files   []string
	message string
	err     error
}

// recentEntry is one row of the `H` recent-changes dialog: the parsed
// history event plus the two path forms the UI needs — label is shown
// (relative to the queried dir), wcPath is relative to the working-copy
// root and feeds the jump-to-History action on Enter.
type recentEntry struct {
	event  cvs.HistoryEvent
	label  string
	wcPath string
}

// recentChangesMsg carries the result of the `H` recent-activity query
// (cvs rlog scoped to a dir + time window). output holds the raw
// combined output on error so the handler can surface cvs's own
// explanation (e.g. missing CVSROOT/history database).
type recentChangesMsg struct {
	dir     string
	days    int
	raw     []cvs.HistoryEvent         // all cached events after the merge, newest-first
	scopes  map[string]cvs.RecentScope // fetched dirs incl. the one just queried
	fetched time.Time                  // when the covering fetch started
	// storeErr: the fetch succeeded but the persistent store could not
	// be written — shown as a banner, the result is still used.
	storeErr error
	entries  []recentEntry
	// background marks a stale-while-revalidate delta fetch: the dialog
	// already shows the local history, so the handler patches it in
	// place (or drops the result if the user closed it) instead of
	// (re)opening.
	background bool
	err        error
	output     string
	gen        uint64 // root generation (see App.rootGen)
}

// recentReloadMsg is emitted by the recent-changes dialog's `r` key:
// fetch the delta since the last query and patch the (still open)
// dialog in place when it lands.
type recentReloadMsg struct {
	dir string
}

// recentOpenMsg is emitted by the recent-changes dialog when the user
// presses Enter on a row: jump to the History tab for that file.
type recentOpenMsg struct {
	path string
}

// notificationExpiredMsg is fired by a tea.Tick to clear the banner after
// the notification's display window elapses.
type notificationExpiredMsg struct{}

// updateDoneMsg reports the outcome of an actual `cvs update -d` operation
// (NOT the silent dry-run that just refreshes the status display). The
// handler in App.Update shows a banner and triggers a follow-up status
// refresh — same shape as commitDoneMsg / removeDoneMsg.
//
// inTheWay carries any paths CVS reported as "move away" — local files
// that blocked the server's version from being pulled down. The
// handler opens DialogInTheWay so the user can resolve them.
//
// result is the parsed output of the update; an update that ran from a
// review is listed from it (finishReviewedUpdate).
type updateDoneMsg struct {
	paths    []string
	err      error
	inTheWay []string
	result   *cvs.UpdateResult
}

// actionDoneMsg is sent by async actions (add, revert) that previously ran a
// full DryRunUpdate. It carries the affected paths so the handler can dispatch
// a fast, targeted directory refresh instead of a full repo scan. The `err`
// field carries the first cvs invocation that failed during the action — when
// non-nil the handler surfaces a banner so add/revert don't fail silently.
//
// Mark lifecycle ("marks are a worklist"): the handler consumes the
// marks for the acted-on paths on success and keeps them on failure so
// the user can fix the problem and retry with the same selection.
// keepMarks opts out — set by `add`, which is a preparation step for
// commit and must leave the worklist in place.
//
// reverted is what a force update did below a directory; the handler
// lists it in the update review (empty for every other action).
type actionDoneMsg struct {
	paths     []string
	err       error
	keepMarks bool
	reverted  revertOutcome
}

// notifyAfter schedules a notificationExpiredMsg after d.
func notifyAfter(d time.Duration) tea.Cmd {
	return tea.Tick(d, func(time.Time) tea.Msg { return notificationExpiredMsg{} })
}

// setProgress puts the banner into the running state. The renderer
// treats a non-zero notificationExpiry as the result-set signal, so
// existing handlers don't need to clear notificationInProgress —
// they just overwrite the banner text and set an expiry as before.
// uiSizesFrom resolves the [ui] config section, applying the defaults
// for values left unset.
func uiSizesFrom(cfg config.Config) uiSizes {
	ui := uiSizes{
		treeWidth:     cfg.UI.TreeWidth,
		consoleHeight: cfg.UI.ConsoleHeight,
	}
	if ui.consoleHeight <= 0 {
		ui.consoleHeight = 6
	}
	return ui
}

// consoleH is the console panel's current height: collapsed to a
// single line unless it is focused or holds an error the user has not
// seen.
func (m App) consoleH() int {
	return consoleHeight(m.ui, consoleState{
		focused:      m.focus == PanelConsole,
		unreadErrors: m.cmdLog.UnreadErrors(),
		override:     m.consoleOverride,
	})
}

// unsavedWork describes what a quit would throw away, or "" when
// quitting costs nothing.
func (m *App) unsavedWork() string {
	marks := len(m.filelist.marked)
	message := strings.TrimSpace(m.markedTab.input.Value())
	switch {
	case marks > 0 && message != "":
		return fmt.Sprintf("%s marked and a commit message typed", countLabel(marks, "file"))
	case marks > 0:
		return countLabel(marks, "file") + " marked"
	case message != "":
		return "commit message not sent"
	}
	return ""
}

// pathsLabel names the files an action touched: the file itself when
// there is one, a count otherwise.
// targetLabel names an action's target path for banners and dialog
// titles. The working copy itself (".") is named by its directory,
// since "." says nothing to someone who started lazycvs from a launcher.
func (m *App) targetLabel(target string) string {
	if target == "." || target == "" {
		return filepath.Base(m.exec.WorkDir) + "/"
	}
	return target
}

func pathsLabel(paths []string) string {
	if len(paths) == 1 {
		return filepath.Base(paths[0])
	}
	return countLabel(len(paths), "file")
}

// actionFailure phrases a failed action for the banner. It carries the
// reason rather than pointing at the console: "see Console" is only an
// answer when the console has something to say, and a refusal that
// never reached cvs (a path escaping the working copy, say) leaves it
// empty. Long cvs errors are cut — the console has the full text.
func actionFailure(what, label string, err error) string {
	msg := fmt.Sprintf("✗ %s failed for %s", what, label)
	if err == nil {
		return msg + " — see Console"
	}
	reason := strings.TrimSpace(strings.SplitN(err.Error(), "\n", 2)[0])
	if reason == "" {
		return msg + " — see Console"
	}
	// Cells, not bytes: a byte cut lands inside an umlaut and the
	// banner carries invalid UTF-8.
	reason = ansi.Truncate(reason, 80, "…")
	if strings.Contains(reason, label) {
		// The reason already names the file; saying it twice reads
		// like a stutter.
		return fmt.Sprintf("✗ %s failed: %s", what, reason)
	}
	return msg + ": " + reason
}

// bannerPointsToConsole reports whether the banner is a failure the
// console can say more about: a red banner *and* an unread error in
// the command log.
//
// The two halves are both needed. A red banner alone is not proof of
// console detail — the quit warning ("2 files marked — press q
// again") is a refusal, not a failed command, and telling the user to
// go read the console about it would send them to a panel with nothing
// new in it. Unread errors alone are not proof either: they may be
// minutes old and unrelated to what the banner says.
func (m App) bannerPointsToConsole() bool {
	return m.notification != "" && !m.notificationOK && !m.bannerInProgress() &&
		m.cmdLog.UnreadErrors() > 0
}

// focusConsoleOnErrors sends the user to the console with the errors
// filter on — the "see Console" in a failure banner, made into one
// keystroke instead of a panel hunt.
func (m *App) focusConsoleOnErrors() {
	m.focus = PanelConsole
	m.console.ShowErrors()
}

func (m *App) setProgress(msg string) {
	m.notification = msg
	m.notificationInProgress = true
	m.notificationOK = false
	m.notificationExpiry = time.Time{}
	m.updateSizes()
}

// bannerInProgress reports whether the banner is in its "running"
// state — set by setProgress and not yet overwritten by a result
// handler. A non-zero notificationExpiry signals "result published",
// so the inProgress palette only applies until that lands.
func (m App) bannerInProgress() bool {
	return m.notificationInProgress && m.notificationExpiry.IsZero()
}

// clearProgress removes a running banner without overwriting it with
// a result message. Used by action handlers (add, revert) whose
// completion has no useful headline — the banner just disappearing
// is the "done" signal.
func (m *App) clearProgress() {
	if !m.notificationInProgress {
		return
	}
	m.notification = ""
	m.notificationInProgress = false
	m.notificationExpiry = time.Time{}
	m.updateSizes()
}

// setResult publishes an action outcome on the banner: green for
// ok, red otherwise, auto-expiring after notifyDuration. Returns the
// tick Cmd that clears it — callers must return it (or batch it) or
// the banner sticks until the next notification. Every result handler
// goes through here so the banner state transitions stay in one place
// (the counterpart of setProgress for the "running" state).
func (m *App) setResult(msg string, ok bool) tea.Cmd {
	m.notification = msg
	m.notificationOK = ok
	m.notificationInProgress = false
	m.notificationExpiry = time.Now().Add(notifyDuration)
	m.updateSizes()
	return notifyAfter(notifyDuration)
}

// scanScopeFor is the directory the status scan at start covers for the
// path the app was opened on: the path itself when it is a directory,
// the directory holding it when it is a file ("" = the whole working
// copy). A file as scope finds no status at all.
// Side effects: reads the filesystem.
func scanScopeFor(workDir, initialPath string) string {
	if initialPath == "" {
		return ""
	}
	if info, err := os.Stat(filepath.Join(workDir, initialPath)); err == nil && !info.IsDir() {
		if dir := filepath.Dir(initialPath); dir != "." {
			return dir
		}
		return ""
	}
	return initialPath
}

// refreshStatusForTargets refreshes the status after an action on
// paths that may be directories: a directory gets the recursive scan
// of its subtree (an update or force update reaches every file below
// it), a file the scan of its parent directory. refreshStatusForPaths
// alone would rescan only the directory's parent, one level, and leave
// the counts below it as they were before the action.
func (m *App) refreshStatusForTargets(paths []string) tea.Cmd {
	var files []string
	var cmds []tea.Cmd
	for _, p := range paths {
		if info, err := os.Stat(filepath.Join(m.exec.WorkDir, p)); err == nil && info.IsDir() {
			m.statusEpoch++
			cmds = append(cmds, backgroundDirScan(m.exec, m.statusEpoch, m.rootGen, p))
			continue
		}
		files = append(files, p)
	}
	if len(files) > 0 {
		cmds = append(cmds, m.refreshStatusForPaths(files))
	}
	return tea.Batch(cmds...)
}

// refreshStatusForPaths dispatches loadDirStatus for each unique parent
// directory of the given paths. Much faster than a full DryRunUpdate when
// only a few directories are affected.
func (m *App) refreshStatusForPaths(paths []string) tea.Cmd {
	m.statusEpoch++
	epoch := m.statusEpoch
	seen := make(map[string]bool)
	var cmds []tea.Cmd
	for _, p := range paths {
		dir := filepath.Dir(p)
		if dir == "" {
			dir = "."
		}
		if !seen[dir] {
			seen[dir] = true
			cmds = append(cmds, loadDirStatus(m.exec, dir, epoch, m.rootGen))
		}
	}
	if len(cmds) == 0 {
		return nil
	}
	return tea.Batch(cmds...)
}

// notifyDuration controls how long success/error banners stay visible.
const notifyDuration = 3 * time.Second

type App struct {
	activeTab   Tab
	focus       Panel
	filesLayout FilesLayout

	tree      TreeModel
	filelist  FileListModel
	console   ConsoleModel
	favorites FavoritesModel
	markedTab MarkedTabModel
	history   HistoryModel
	search    SearchModel
	dialog    DialogModel
	// updateReview is the update review in progress, if any (updatereview.go).
	updateReview updateReview
	// backups is the backup review in progress, if any (backupreview.go).
	backups backupReview

	exec   *cvs.CVSExecutor
	cmdLog *cvs.CommandLog
	cfgMgr *config.ConfigManager

	// Bootstrap mode (lazycvs init): when true, render only the
	// DialogCheckout overlay and skip every working-copy-dependent
	// init. parentDir is the cwd captured at startup — the eventual
	// checkout lands inside it. bootstrapWorkDir is set on success
	// and inspected by main after tea.Quit to decide whether to
	// chain into the normal startup path against that path.
	setupMode        bool
	bootstrapRoot    string // initial CVSROOT (env / config / arg)
	bootstrapSSHKey  string // CVS_RSH=ssh -i <SSHKey> when non-empty
	bootstrapCVSBin  string // path to cvs binary for the bootstrap calls
	bootstrapParent  string // parentDir for cvs co MODULE
	bootstrapWorkDir string // populated by bootstrapCheckoutDoneMsg on success

	width  int
	height int

	// Header context: which checkout, which branch, how old the
	// picture is.
	//
	// module is read once — CVS/Repository does not change under a
	// running checkout. sticky follows the directory the file pane is
	// showing, because CVS pins per directory: one subdirectory can sit
	// on a branch while the rest of the tree is on the trunk.
	// statusAt is the last *full* refresh; a per-directory scan does
	// not reset it, or the age would always read "now" and answer
	// nothing.
	module   string
	sticky   cvs.Sticky
	statusAt time.Time

	// ui carries the [ui] sizes, read once at startup. consoleOverride
	// is the height the user dialled in with +/- (0 = use the config).
	ui              uiSizes
	consoleOverride int
	initialPath     string // path to navigate to on startup
	// startAction / startTarget: what `-action` asked for and on which
	// path (relative to the working copy); run once from Init.
	startAction StartAction
	startTarget string

	// Follow mode (follow.go): the latest path from the -follow FIFO
	// waiting for the user to be idle — relative in pendingFollow when
	// it lies inside the working copy, absolute in pendingReroot when it
	// lies in another checkout (at most one of the two is set) — and
	// whether the current tree has loaded (before that, revealPath has
	// nothing to move through).
	pendingFollow string
	pendingReroot string
	followReady   bool

	// statusMap is the single source of truth for per-file CVS status codes
	// (M/A/R/U/C/?). Owned by App and only mutated inside Update(), which
	// Bubble Tea serializes on the main goroutine. Sub-models receive it as
	// a read-only parameter when they need to render or compute over it.
	statusMap map[string]string

	// staleDirs is the set of directory paths CVS reported as gone from
	// the server (parsed from `cvs update -n` output). Populated on
	// statusRefreshedMsg and rendered in the tree as a yellow "!" badge.
	// Only the dry-run-update knows the truth about staleness; per-dir
	// `cvs status` doesn't report it, so this map is only refreshed by
	// the explicit `s` action, not the targeted refreshes after commit
	// or the initial directory scan.
	staleDirs map[string]bool

	// baseRevMap holds the working revision (sticky-tag aware) for each
	// known path, parsed from `cvs status` output. This is the revision
	// the on-disk file is actually checked out to — not necessarily the
	// repo HEAD. The History tab uses it to badge the "matches working"
	// row correctly when the working copy is on a sticky tag or branch.
	baseRevMap map[string]string

	// encCache memoizes per-file encoding verdicts (see encoding_check.go).
	// Invalidation is stat-based on access — a changed mtime or size
	// triggers a fresh read — so no explicit clearing is needed.
	encCache map[string]encVerdict

	// expectedEnc is the repo's expected text encoding (config
	// `cvs.expected_encoding`), read once at startup. Zero value is
	// ExpectLatin1 — the CVS default.
	expectedEnc cvs.ExpectedEncoding

	// Epoch-based staleness tracking: each status command dispatch
	// increments statusEpoch. dirEpoch records the epoch of the most
	// recently applied update per directory. A result is only applied if
	// its epoch >= dirEpoch for that directory, so late-arriving full
	// scans don't overwrite fresher dir scans.
	statusEpoch uint64
	dirEpoch    map[string]uint64

	// rootGen is the working-copy root generation. It is bumped by
	// switchWorkDir (follow mode re-rooting the app on another
	// checkout) and stamped into every async message whose payload is
	// relative to a root: tree listings, status scans, diffs, history
	// loads. A result that comes back carrying an older generation ran
	// against the previous root and is dropped — its paths mean
	// something else under the new one. The cvs command itself still
	// finishes and keeps its console entry; only the result is thrown
	// away. Epochs and request IDs alone cannot do this: they are reset
	// or bumped per root, so an old-root result could pass as fresh.
	rootGen uint64

	// Diff-pane state (LayoutDiff)
	diffPath  string
	diffData  *cvs.DiffResult
	diffVP    viewport.Model
	diffReady bool

	// Transient banner shown above the tab bar (e.g. "✓ Committed 2 files").
	// Cleared automatically via notificationExpiredMsg after a few seconds.
	// notificationInProgress overrides the OK/error palette with a neutral
	// "running" color and disables auto-expiry — used to surface dispatched
	// CVS commands until their *DoneMsg overwrites the banner.
	// quitPending is set by a q that found unsaved work; the next key
	// either confirms (q again) or clears it. Deliberately not a
	// dialog: a modal for "are you sure" on every quit would be worse
	// than the loss it prevents.
	quitPending bool

	notification           string
	notificationOK         bool // true=success (green), false=error (red)
	notificationInProgress bool
	notificationExpiry     time.Time

	// History tab caches — per-file, never wiped on file switch. Async
	// results carry the path they were loaded for; handlers write into
	// the matching slot regardless of which file the user is currently
	// viewing. So switching A → B → A reuses A's revisions and diffs
	// without re-running cvs.
	histRevisions map[string]*cvs.FileHistory
	histDiffs     map[string]map[string]*cvs.DiffResult // path → "from:to" → diff
	histContents  map[string]map[string]string          // path → rev → content
	// histPending tracks (path, key) load requests already dispatched, so
	// fast cursor movement doesn't queue duplicate cvs commands for the
	// same revision pair.
	histPending map[string]bool // keys built via pendingLog/pendingContent/pendingDiff

	// Recent-changes cache (`H`), filled from `cvs rlog` — not from
	// `cvs history`, whose server-side record misses commits (2026-12-01:
	// every bmst2305 commit under lecturenotes/databases). rlog is per
	// directory and slow over a whole module (69 s on lecturenotes vs
	// 3.4 s on lecturenotes/databases), so the cache is per scope:
	// recentEvents holds every event seen (deduplicated across scopes),
	// recentScopes says which repository dirs were fetched, since when
	// they are complete and when they were last fetched. A scope also
	// serves every dir below it. Within the TTL H renders from here;
	// after it (or on `r`) only the delta since the covering scope's
	// LastFetch is asked for. Backed by a persistent HistoryStore on
	// disk. Own commits/removes drop the session copy (the next H
	// reloads the store and tops it up incrementally).
	recentEvents []cvs.HistoryEvent
	recentScopes map[string]cvs.RecentScope

	// histRequestID + histStreams support streaming cvs log loads.
	// Each openHistoryFor that misses the cache bumps histRequestID
	// and stashes the stream's channel in histStreams. The handler
	// drops batches whose requestID isn't current (e.g., user opened
	// a different file mid-stream), so a slow loader from the
	// previous file can't poison the new view.
	histRequestID uint64
	histStreams   map[uint64]chan tea.Msg
}

func NewApp(exec *cvs.CVSExecutor, cmdLog *cvs.CommandLog, cfgMgr *config.ConfigManager, initialPath string) App {
	cfg := cfgMgr.Get()
	return App{
		activeTab:     TabTree,
		focus:         PanelLeft,
		tree:          NewTreeModel(exec.WorkDir),
		filelist:      NewFileListModel(),
		console:       NewConsoleModel(cmdLog),
		favorites:     NewFavoritesModel(&cfg),
		markedTab:     NewMarkedTabModel(),
		history:       NewHistoryModel(),
		search:        NewSearchModel(),
		dialog:        NewDialogModel(),
		exec:          exec,
		cmdLog:        cmdLog,
		cfgMgr:        cfgMgr,
		ui:            uiSizesFrom(cfg),
		module:        moduleName(exec),
		initialPath:   initialPath,
		statusMap:     make(map[string]string),
		staleDirs:     make(map[string]bool),
		baseRevMap:    make(map[string]string),
		encCache:      make(map[string]encVerdict),
		expectedEnc:   cvs.ParseExpectedEncoding(cfg.CVS.ExpectedEncoding),
		statusEpoch:   1,
		dirEpoch:      make(map[string]uint64),
		histRevisions: make(map[string]*cvs.FileHistory),
		histDiffs:     make(map[string]map[string]*cvs.DiffResult),
		histContents:  make(map[string]map[string]string),
		histPending:   make(map[string]bool),
		histStreams:   make(map[uint64]chan tea.Msg),
	}
}

// NewSetupApp constructs an App in bootstrap mode: only the
// DialogCheckoutRoot overlay renders, the rest of the TUI stays
// blank. main calls this for `lazycvs init`. parentDir is the cwd
// the new working copy should be created in (captured once before
// the TUI takes over, so nothing else has to call os.Getwd).
func NewSetupApp(cfgMgr *config.ConfigManager, cvsBin, root, sshKey, parentDir string) App {
	cfg := cfgMgr.Get()
	app := App{
		// Minimal panel set — they're never shown but a few helpers
		// (renderBanner, View() short-circuit) read these fields.
		activeTab:       TabTree,
		focus:           PanelLeft,
		tree:            NewTreeModel(parentDir), // benign placeholder
		filelist:        NewFileListModel(),
		console:         NewConsoleModel(cvs.NewCommandLog(1)),
		favorites:       NewFavoritesModel(&cfg),
		markedTab:       NewMarkedTabModel(),
		history:         NewHistoryModel(),
		search:          NewSearchModel(),
		dialog:          NewDialogModel(),
		cfgMgr:          cfgMgr,
		ui:              uiSizesFrom(cfg),
		statusMap:       make(map[string]string),
		staleDirs:       make(map[string]bool),
		baseRevMap:      make(map[string]string),
		statusEpoch:     1,
		dirEpoch:        make(map[string]uint64),
		histRevisions:   make(map[string]*cvs.FileHistory),
		histDiffs:       make(map[string]map[string]*cvs.DiffResult),
		histContents:    make(map[string]map[string]string),
		histPending:     make(map[string]bool),
		histStreams:     make(map[uint64]chan tea.Msg),
		setupMode:       true,
		bootstrapRoot:   root,
		bootstrapSSHKey: sshKey,
		bootstrapCVSBin: cvsBin,
		bootstrapParent: parentDir,
	}
	app.dialog.OpenCheckoutRoot(root)
	return app
}

// BootstrapResult returns the absolute path of the new working copy
// the user just checked out, or "" if they aborted. main inspects this
// after tea.Quit returns to decide whether to chain into runApp.
func (m App) BootstrapResult() string { return m.bootstrapWorkDir }

// applyStatuses removes statusMap entries listed in toClear, then merges
// the codes parsed from statuses on top, and refreshes the tree and
// Marked panel. Used by both dirStatusMsg (clears a whole directory)
// and markedStatusMsg (clears specific paths) so the
// clear-then-merge-then-refresh sequence stays in one place.
//
// Also threads each file's working revision (the rev the on-disk
// content is actually checked out to — sticky-tag aware) into
// baseRevMap so the History tab can badge the right row.
func (m *App) applyStatuses(toClear []string, statuses []cvs.FileStatus) {
	for _, p := range toClear {
		delete(m.statusMap, p)
		delete(m.baseRevMap, p)
	}
	for _, fs := range statuses {
		if code := cvsStatusCode(fs.Status); code != "" {
			m.statusMap[fs.Path] = code
		}
		if fs.WorkingRev != "" {
			m.baseRevMap[fs.Path] = fs.WorkingRev
		}
	}
	m.statusChanged()
}

// statusChanged brings everything that shows a copy of the status in
// line with statusMap: the tree's nodes and counts, the favorites'
// counts, the Marked tab's rows, the History tab's working-copy row.
// Call it after every change of statusMap; the file pane is rebuilt by
// the caller, which knows whether its directory is affected.
func (m *App) statusChanged() {
	m.tree.RefreshStatus(m.statusMap, m.staleDirs)
	m.favorites.UpdateCounts(m.statusMap)
	m.markedTab.Refresh(m.filelist.marked, m.resolveFileStatus)
	m.refreshHistoryWorkingState()
}

// refreshHistoryWorkingState pushes the latest dirty flag and base
// revision into HistoryModel for the currently-viewed file. Called
// after every statusMap mutation so a History tab opened before the
// background dir scan finished still picks up the (working) badge or
// pseudo-row once the data lands.
func (m *App) refreshHistoryWorkingState() {
	path := m.history.Path()
	if path == "" {
		return
	}
	m.history.RefreshWorkingState(m.workingCopyIsDirty(path), m.baseRevMap[path])
}

// rebuildStatusMap replaces the status / stale-dir maps with fresh
// entries derived from a dry-run update result. Called from the
// statusRefreshedMsg handler — it's the only path that knows about
// stale directories, since per-dir `cvs status -l` doesn't report
// them.
func (m *App) rebuildStatusMap(result *cvs.UpdateResult) {
	m.statusMap = dryRunCodes(result)
	m.staleDirs = make(map[string]bool)
	if result == nil {
		return
	}
	for _, dir := range result.StaleDirs {
		m.staleDirs[dir] = true
	}
}

// markedStale reports whether dir is, or lies below, a directory the
// last dry run reported as gone from the server (the tree's "! stale").
func (m *App) markedStale(dir string) bool {
	for stale := range m.staleDirs {
		if dir == stale || pathUnder(stale, dir) {
			return true
		}
	}
	return false
}

// staleRoot reports whether an async result stamped with gen ran
// against a root the app has since left (see rootGen).
func (m *App) staleRoot(gen uint64) bool {
	return gen != m.rootGen
}

// clockTickMsg wakes the app so the header's refresh age advances on
// its own. Without it the age freezes at whatever the last keystroke
// left behind — and a header that says "2m" twenty minutes later is
// worse than one that says nothing.
type clockTickMsg time.Time

const clockTickInterval = 30 * time.Second

func clockTick() tea.Cmd {
	return tea.Tick(clockTickInterval, func(t time.Time) tea.Msg { return clockTickMsg(t) })
}

func (m App) Init() tea.Cmd {
	// Bootstrap mode has no working copy yet — skip the tree init and
	// the background dir scan (both would blow up on a nil exec).
	if m.setupMode {
		return nil
	}
	initEpoch := m.statusEpoch
	cmds := []tea.Cmd{
		m.tree.Init(),
		clockTick(),
		backgroundDirScan(m.exec, initEpoch, m.rootGen, scanScopeFor(m.exec.WorkDir, m.initialPath)),
	}
	if m.startAction != StartActionNone {
		cmds = append(cmds, func() tea.Msg { return startActionMsg{} })
	}
	return tea.Batch(cmds...)
}

// humanizeBootstrapErr trims the noisy "cvs [...] failed:" wrap that
// cvs/bootstrap puts on every error and surfaces a short single-line
// message suitable for the dialog footer. Long stderr dumps are kept
// as-is when they're the whole error.
func humanizeBootstrapErr(err error) string {
	if err == nil {
		return ""
	}
	s := err.Error()
	if i := strings.Index(s, "\n"); i > 0 && i < 200 {
		return s[:i]
	}
	if len(s) > 200 {
		return s[:200] + "…"
	}
	return s
}

// refreshStatusUser fans out the two refresh sources in parallel
// (dry-run update + per-partition `cvs status`) and returns a single
// statusRefreshedMsg. Total wait equals the slower of the two; both
// share the same statusEpoch so a stale targeted scan can't override
// the merged result.
func (m *App) refreshStatusUser() tea.Cmd {
	m.statusEpoch++
	epoch := m.statusEpoch
	gen := m.rootGen
	exec := m.exec
	return func() tea.Msg {
		var (
			wg     sync.WaitGroup
			result *cvs.UpdateResult
			dryErr error
			scan   partitionScan
		)
		wg.Add(2)
		go func() {
			defer wg.Done()
			result, dryErr = exec.DryRunUpdate()
		}()
		go func() {
			defer wg.Done()
			scan = runPartitionScan(exec, "")
		}()
		wg.Wait()
		// The scan's failure() is not asked here: a failed dry run is
		// this refresh's error, and a scan in which nothing answered
		// arrives as no statuses and every directory in unanswered —
		// the handler then keeps the working revisions it had and names
		// the gap in its banner.
		return statusRefreshedMsg{result: result, err: dryErr, statuses: scan.statuses, unanswered: scan.unanswered, epoch: epoch, gen: gen}
	}
}

// revealPath moves the selection onto target, a path relative to the
// working copy, and returns any command the move needs. Shared by the
// fuzzy finder's pick and by the path given on the command line, so
// both land in the same place.
//
// Behavior depends on which left-panel variant is active:
//
//	LayoutList (default — left=dirs, right=files):
//	  Expand the tree down to the file's parent directory and populate
//	  the right-pane file list. For a file the filelist cursor lands on
//	  the file and focus shifts to the right panel so e/E/c/D/d/... work
//	  immediately. For a dir the tree cursor lands on the dir itself;
//	  the right pane shows that dir's contents.
//
//	LayoutDiff (left=tree incl. files, right=the file's diff):
//	  Tree shows everything, so the cursor goes directly on the target
//	  (file or directory). Focus stays on the left panel; the diff
//	  diff refreshes for the new selection on the next event tick.
func (m *App) revealPath(target string) tea.Cmd {
	m.activeTab = TabTree
	isDir := false
	if info, err := os.Stat(filepath.Join(m.exec.WorkDir, target)); err == nil {
		isDir = info.IsDir()
	}
	if m.filesLayout == LayoutDiff {
		m.tree.ExpandToPath(target)
		// ExpandToPath loads a directory's children synchronously, so
		// rows can appear here that no status pass has ever seen.
		// Annotate after expanding, never before: an unannotated row
		// reads as "clean" to everything that asks a node for its
		// status — the keybar context and the diff pane included.
		m.tree.RefreshStatus(m.statusMap, m.staleDirs)
		m.focus = PanelLeft
		return m.autoLoadDiff()
	}
	dir := target
	if !isDir {
		dir = filepath.Dir(target)
		if dir == "" {
			dir = "."
		}
	}
	m.tree.ExpandToPath(dir)
	m.tree.RefreshStatus(m.statusMap, m.staleDirs)
	m.updateFileListForDir(dir)
	if !isDir && m.filelist.FocusOnFile(target) {
		m.focus = PanelRight
	} else {
		m.focus = PanelLeft
	}
	return nil
}

// handleKey runs the key priority chain: commit input →
// overlays (dialog/search) → update review, backup review → global keys →
// focused-panel delegate.
func (m *App) handleKey(msg tea.KeyMsg) tea.Cmd {
	if cmd, handled := m.handleCommitInput(msg); handled {
		return cmd
	}
	if cmd, handled := m.handleKeyPriority(msg); handled {
		return cmd
	}
	if cmd, handled := m.handleUpdateReviewKey(msg); handled {
		return cmd
	}
	if cmd, handled := m.handleBackupReviewKey(msg); handled {
		return cmd
	}
	if cmd, handled := m.handleGlobalKey(msg); handled {
		return cmd
	}
	return m.delegateKey(msg)
}

// resizeOnFocusChange re-lays-out when focus moved, because the console
// expands on focus and collapses when it loses it: the panels around it
// change height with it, and their models have to hear about it.
func (m *App) resizeOnFocusChange(prevFocus Panel) {
	if m.focus != prevFocus {
		m.updateSizes()
	}
}

// Update runs the message, then applies a queued follow path if the user
// is idle now (follow.go) — checked after every message, so a path that
// arrived during a dialog lands as soon as the dialog closes.
func (m App) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	next, cmd := m.update(msg)
	app, ok := next.(App)
	if !ok {
		return next, cmd
	}
	if follow := app.applyPendingFollow(); follow != nil {
		cmd = tea.Batch(cmd, follow)
	}
	return app, cmd
}

func (m App) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	// While the user has the console panel focused, treat any logged errors
	// as "seen" — clear the unread counter so the ⚠ indicator in the tab
	// bar disappears. New errors that arrive while still on console will
	// flash briefly before the next Update tick clears them again.
	if m.focus == PanelConsole {
		m.cmdLog.MarkRead()
	}

	switch msg := msg.(type) {
	case clockTickMsg:
		// Nothing to do but come back: having run Update is what
		// redraws the header.
		return m, clockTick()

	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.updateSizes()
		return m, nil

	case tea.MouseMsg:
		if m.dialog.Active() {
			// Wheel scrolls the dialog's own viewport (help / notice);
			// the panels underneath must not move while covered.
			m.dialog.HandleMouse(msg)
			return m, nil
		}
		if !m.search.active {
			prevFocus := m.focus
			cmd := m.handleMouse(msg)
			m.resizeOnFocusChange(prevFocus)
			return m, cmd
		}
		return m, nil

	case tea.KeyMsg:
		// A pending quit confirmation survives exactly one keystroke:
		// the q that confirms it. Anything else means the user went
		// back to work and the warning is stale.
		if m.quitPending && !key.Matches(msg, keys.Quit) {
			m.quitPending = false
		}

		prevFocus := m.focus
		cmd := m.handleKey(msg)
		m.resizeOnFocusChange(prevFocus)
		return m, cmd

	case FollowMsg:
		m.queueFollow(msg.Path)
		return m, nil

	case treeLoadedMsg:
		if m.staleRoot(msg.gen) {
			return m, nil
		}
		var cmd tea.Cmd
		m.tree, cmd = m.tree.Update(msg)
		m.followReady = true
		if m.initialPath != "" {
			// A path was passed on the command line (`lazycvs
			// path/to/file`). Same navigation the fuzzy finder
			// does, so a file argument lands on the file and not
			// merely in its directory.
			revealCmd := m.revealPath(m.initialPath)
			m.initialPath = ""
			return m, tea.Batch(cmd, revealCmd)
		}
		m.updateFileListForDir(".")
		return m, cmd

	case treeDirLoadedMsg:
		if m.staleRoot(msg.gen) {
			return m, nil
		}
		var cmd tea.Cmd
		m.tree, cmd = m.tree.Update(msg)
		// Rows that just arrived carry no status yet. Annotate them
		// from what we already know instead of leaving them blank
		// until this directory's background scan comes back: a file
		// row without a badge is not "clean", it is "not asked yet",
		// and everything reading a node's Status — the keybar context,
		// the diff pane — would believe the first reading.
		m.tree.RefreshStatus(m.statusMap, m.staleDirs)
		m.updateFileList()
		m.statusEpoch++
		statusCmd := backgroundDirScan(m.exec, m.statusEpoch, m.rootGen, msg.path)
		return m, tea.Batch(cmd, statusCmd)

	case historyBatchMsg:
		// Stale batch from a previous request? Drop it. The
		// goroutine will keep pushing until it finishes or its
		// channel goes unread; the historyLoadedMsg sentinel for
		// that request is what eventually closes the loop. A batch
		// from a previous root is stale the same way — the stream
		// is drained, nothing of it is shown or cached.
		if msg.requestID != m.histRequestID || m.staleRoot(msg.gen) {
			return m, historyStreamNext(m.histStreams[msg.requestID])
		}
		// Append batch to the model if the user is on this file. The
		// first batch also kicks off the diff load now that we know
		// the cursor's revision (and thus PrevNumber).
		needsDiff := false
		if m.history.Path() == msg.path {
			needsDiff = !m.history.HasRevisions()
			m.history.AppendRevisions(msg.revisions, m.workingCopyIsDirty(msg.path), m.baseRevMap[msg.path])
		}
		next := historyStreamNext(m.histStreams[msg.requestID])
		if needsDiff && m.history.NumRevisions() > 0 {
			return m, tea.Batch(next, m.loadHistoryContent())
		}
		return m, next

	case historyStreamErrMsg:
		// Treat as "loader finished, no data". The pending guard
		// clears so the user can retry by reopening the file.
		if msg.requestID == m.histRequestID {
			delete(m.histPending, pendingLog(msg.path))
		}
		delete(m.histStreams, msg.requestID)
		return m, nil

	case historyLoadedMsg:
		// Final sentinel from the streaming loader: full revisions
		// list arrives so we can fill the cache atomically. If a
		// newer request started while we were streaming, the cache
		// is still authoritative for this path — store it — but
		// don't touch the model (newer request owns the display).
		delete(m.histStreams, msg.requestID)
		if m.staleRoot(msg.gen) {
			return m, nil // the path is relative to a root we left
		}
		m.histRevisions[msg.path] = msg.history
		if msg.requestID != m.histRequestID {
			return m, nil
		}
		delete(m.histPending, pendingLog(msg.path))
		// Re-apply with the canonical revisions list to re-derive
		// PrevNumber on the most-recent rev (the streaming parser
		// can't fill PrevNumber for the last revision it emits in a
		// batch — only the next batch can). The batched revisions
		// already in the model and the canonical list match
		// element-for-element, so we just rebuild from the cache.
		if m.history.Path() == msg.path && msg.history != nil {
			m.history.ApplyRevisions(msg.history, m.workingCopyIsDirty(msg.path), m.baseRevMap[msg.path])
			m.history.MarkLoaded(m.historyEmptyNote(msg.path))
			if m.history.NumRevisions() > 0 {
				return m, m.loadHistoryContent()
			}
		}
		return m, nil

	case historyContentMsg:
		if m.staleRoot(msg.gen) {
			return m, nil
		}
		// Cache by (path, rev). Update display only if we're still on
		// that file and the cursor is on that revision.
		if m.histContents[msg.path] == nil {
			m.histContents[msg.path] = make(map[string]string)
		}
		m.histContents[msg.path][msg.rev] = msg.content
		delete(m.histPending, pendingContent(msg.path, msg.rev))
		if m.history.Path() == msg.path && m.currentContentKey() == msg.rev {
			m.history.ApplyContent(msg.rev, msg.content)
		}
		return m, nil

	case historyDiffMsg:
		if m.staleRoot(msg.gen) {
			return m, nil
		}
		if m.histDiffs[msg.path] == nil {
			m.histDiffs[msg.path] = make(map[string]*cvs.DiffResult)
		}
		m.histDiffs[msg.path][diffCacheKey(msg.fromRev, msg.toRev)] = msg.diff
		delete(m.histPending, pendingDiff(msg.path, msg.fromRev, msg.toRev))
		if m.history.Path() == msg.path {
			fromRev, toRev := m.currentDiffKey()
			if fromRev == msg.fromRev && toRev == msg.toRev {
				m.history.ApplyDiff(msg.fromRev, msg.toRev, msg.diff)
			}
		}
		return m, nil

	case dirStatusMsg:
		m.console.refreshContent()
		if m.staleRoot(msg.gen) || msg.epoch < m.dirEpoch[msg.dir] {
			return m, nil
		}
		if msg.err != nil {
			// No answer for this directory: its entries stay as they
			// are instead of being cleared for an empty result.
			return m, m.setResult(actionFailure("Status scan", m.targetLabel(msg.dir), msg.err)+" — the status shown is from before", false)
		}
		m.dirEpoch[msg.dir] = msg.epoch
		var toClear []string
		if msg.recursive {
			// Recursive scan covers msg.dir and every descendant; drop
			// every existing statusMap entry under that subtree before
			// merging so removed/cleaned files disappear.
			// What sits directly in a directory without an answer keeps
			// the status it had.
			for path := range m.statusMap {
				if _, noAnswer := msg.unanswered[filepath.Dir(path)]; noAnswer {
					continue
				}
				if path == msg.dir || pathUnder(msg.dir, path) {
					toClear = append(toClear, path)
				}
			}
			// Bump dirEpoch for every dir under this scope so a later
			// targeted scan (with a fresher epoch) is the only one
			// that can override us.
			for d := range m.dirEpoch {
				if d == msg.dir || pathUnder(msg.dir, d) {
					m.dirEpoch[d] = msg.epoch
				}
			}
		} else {
			for path := range m.statusMap {
				if filepath.Dir(path) == msg.dir {
					toClear = append(toClear, path)
				}
			}
		}
		m.applyStatuses(toClear, msg.statuses)
		m.updateFileList()
		if msg.recursive && msg.dir == "." {
			// A recursive scan of the root is a whole-tree check, the
			// same claim the explicit refresh makes — and it is what
			// runs at startup, so the header can answer "how old is
			// this?" from the first frame instead of staying blank
			// until the user presses s.
			m.statusAt = time.Now()
		}
		// Directories without an answer: named in a failure banner,
		// unless an earlier refresh already marked them "! stale" in
		// the tree. The first scan after start knows no stale ones.
		if label, reason, hasGaps := unansweredSummary(msg.unanswered, m.markedStale); hasGaps {
			return m, m.setResult(actionFailure("Status scan", label, reason)+" — its status is from before, the rest is current", false)
		}
		return m, nil

	case statusRefreshedMsg:
		m.console.refreshContent()
		if m.staleRoot(msg.gen) {
			return m, nil
		}
		if msg.err != nil {
			// The server gave no answer: what is on screen stays, and
			// keeps its age.
			return m, m.setResult(actionFailure("Status refresh", "the working copy", msg.err)+" — the status shown is from before", false)
		}
		// The header's age hangs off this: the moment the whole tree
		// was last compared with the server.
		m.statusAt = time.Now()
		if msg.result != nil {
			// Dry-run gives the canonical statusMap (incl. server-side
			// U-status the partition scan can't see) and StaleDirs.
			m.rebuildStatusMap(msg.result)
			// Overlay partition-scan results: per-file WorkingRev
			// (the only source for baseRevMap, needed for the History
			// (working) badge), and any sticky-tag-aware status the
			// scan reports more accurately than the dry-run summary.
			// Skip the reset on empty statuses — a failed/timed-out
			// scan must not wipe the prior baseRevMap.
			if len(msg.statuses) > 0 {
				before := m.baseRevMap
				m.baseRevMap = make(map[string]string, len(msg.statuses))
				for path, rev := range before {
					if _, noAnswer := msg.unanswered[filepath.Dir(path)]; noAnswer {
						m.baseRevMap[path] = rev
					}
				}
				for _, fs := range msg.statuses {
					if fs.WorkingRev != "" {
						m.baseRevMap[fs.Path] = fs.WorkingRev
					}
					if code := cvsStatusCode(fs.Status); code != "" {
						if _, ok := m.statusMap[fs.Path]; !ok {
							m.statusMap[fs.Path] = code
						}
					}
				}
			}
			for dir := range m.dirEpoch {
				m.dirEpoch[dir] = msg.epoch
			}
			m.statusChanged()
			m.updateFileList()
			changes := len(m.statusMap)
			// A directory the dry run reports as gone from the server
			// carries the tree's "! stale" badge; that it has no status
			// is not news. Any other gap is, and its banner takes the
			// place of the "N files with changes" line.
			if label, reason, hasGaps := unansweredSummary(msg.unanswered, m.markedStale); hasGaps {
				return m, m.setResult(actionFailure("Status scan", label, reason)+" — the rest is current", false)
			}
			notifyCmd := m.setResult(fmt.Sprintf("Status: %s with changes (dry-run, nothing pulled)", countLabel(changes, "file")), true)
			return m, notifyCmd
		}

	case commitMsg:
		// Block files that are still in C status with on-disk conflict
		// markers — cvs commit would refuse those anyway, and a blanket
		// "Commit failed" notification doesn't tell the user what to do
		// next. Surface the issue with a clear "press M to merge first"
		// hint and don't dispatch.
		blocked := m.blockedByConflict(msg.files, m.resolveFileStatus)
		if len(blocked) > 0 {
			noun := "file"
			if len(blocked) > 1 {
				noun = "files"
			}
			notifyCmd := m.setResult(fmt.Sprintf("✗ %d %s with unresolved conflict markers — press M to merge first", len(blocked), noun), false)
			return m, notifyCmd
		}
		m.setProgress(fmt.Sprintf("⟳ Committing %s…", countLabel(len(msg.files), "file")))
		return m, doCommit(m.exec, msg.message, msg.untracked, msg.files)

	case actionDoneMsg:
		m.console.refreshContent()
		// actionDoneMsg covers add / revert. Add doesn't touch history
		// (no new revision until commit), but revert can change the
		// working-copy diff cache for the path; safest to drop the
		// per-path History cache so the next view re-fetches.
		// A force update of a directory ends in the review: whenever
		// the outcome says a directory was reverted, and whenever a
		// review is waiting for this run — a failure before cvs ran
		// carries no outcome, and the review must not wait for ever.
		forced := msg.reverted.directory || m.updateReview.awaits(msg.paths)
		if msg.err != nil {
			var notifyCmd tea.Cmd
			if forced {
				// A force update that failed part-way still replaced
				// files; the review lists them next to the error.
				notifyCmd = m.finishForceUpdate(msg.paths[0], msg.reverted, msg.err)
			} else {
				notifyCmd = m.setResult(actionFailure("Action", pathsLabel(msg.paths), msg.err), false)
			}
			invalidateCmd := m.invalidateHistoryCache(msg.paths)
			return m, tea.Batch(notifyCmd, m.refreshStatusForTargets(msg.paths), invalidateCmd)
		}
		m.clearProgress()
		if !msg.keepMarks {
			for _, p := range msg.paths {
				delete(m.filelist.marked, p)
			}
			m.markedTab.Refresh(m.filelist.marked, m.resolveFileStatus)
		}
		// A force update of a directory lists what it replaced, in the
		// same review an update ends in.
		var notifyCmd tea.Cmd
		if forced {
			notifyCmd = m.finishForceUpdate(msg.paths[0], msg.reverted, nil)
		}
		invalidateCmd := m.invalidateHistoryCache(msg.paths)
		return m, tea.Batch(notifyCmd, m.refreshStatusForTargets(msg.paths), invalidateCmd)

	case commitDoneMsg:
		var notifyCmd tea.Cmd
		if msg.err == nil {
			notifyCmd = m.setResult(fmt.Sprintf("✓ Committed %s: %q", countLabel(len(msg.files), "file"), msg.message), true)
			for _, p := range msg.files {
				delete(m.filelist.marked, p)
			}
			m.markedTab.Refresh(m.filelist.marked, m.resolveFileStatus)
			// Own commits create history events the H cache can't know.
			m.recentEvents, m.recentScopes = nil, nil
		} else {
			notifyCmd = m.setResult(actionFailure("Commit", pathsLabel(msg.files), msg.err), false)
		}
		// A successful commit creates a new revision: drop the cached
		// revisions / diffs / contents for every committed path so the
		// History tab reflects the new state immediately.
		var invalidateCmd tea.Cmd
		if msg.err == nil {
			invalidateCmd = m.invalidateHistoryCache(msg.files)
		}
		return m, tea.Batch(notifyCmd, m.refreshStatusForPaths(msg.files), invalidateCmd)

	case notificationExpiredMsg:
		// Only clear if we're actually past the displayed expiry. Multiple
		// ticks can stack if commits happen back-to-back — earlier ticks
		// shouldn't blank a freshly-set notification.
		if !m.notificationExpiry.IsZero() && !time.Now().Before(m.notificationExpiry) {
			m.notification = ""
			m.notificationExpiry = time.Time{}
			m.updateSizes()
		}
		return m, nil

	case revertMsg:
		m.setProgress(fmt.Sprintf("⟳ Reverting %s…", filepath.Base(msg.path)))
		// One file through the path every revert takes: checked,
		// backed up, then reverted by its status.
		return m, revertPathsCmd(m.exec, []string{msg.path},
			map[string]string{msg.path: m.resolveFileStatus(msg.path)})

	case revertBulkMsg:
		// Mirror the dispatch in markedBulkAction("revert", …) but with
		// explicit statuses from the dialog. Marks are consumed by the
		// actionDoneMsg handler on success — a failed revert keeps the
		// worklist so the user can retry.
		m.setProgress(fmt.Sprintf("⟳ Reverting %s…", countLabel(len(msg.paths), "file")))
		return m, revertPathsCmd(m.exec, msg.paths, msg.statuses)

	case recentChangesMsg:
		if m.staleRoot(msg.gen) {
			return m, nil
		}
		m.clearProgress()
		title := recentTitle(msg.dir, msg.days)
		if msg.err != nil && msg.background {
			// The stale list is still on screen and still true — a
			// failed refresh only warrants a banner, not an error page
			// stomping the dialog.
			return m, m.setResult("✗ History refresh failed — showing cached events", false)
		}
		if msg.err != nil {
			body := fmt.Sprintf("Could not query the repository history:\n\n  %v\n", msg.err)
			if msg.output != "" {
				body += "\n" + strings.TrimSpace(msg.output) + "\n"
			}
			m.dialog.OpenNotice(title, body)
			return m, nil
		}
		m.recentEvents = msg.raw
		m.recentScopes = msg.scopes
		var storeNote tea.Cmd
		if msg.storeErr != nil {
			storeNote = m.setResult(fmt.Sprintf("✗ %v", msg.storeErr), false)
		}
		if m.dialog.Active() && m.dialog.kind == DialogRecent && m.dialog.recentDir == msg.dir {
			// Background delta landed while the dialog is open on the
			// same dir — patch in place, cursor survives.
			m.dialog.UpdateRecentEntries(msg.entries, msg.fetched)
			return m, storeNote
		}
		if msg.background {
			// User closed the dialog while the refresh ran; the cache is
			// updated, nothing to show.
			return m, storeNote
		}
		m.dialog.OpenRecent(title, msg.days, msg.entries)
		m.dialog.SetRecentMeta(msg.dir, msg.fetched)
		return m, storeNote

	case recentReloadMsg:
		// Keep the cache AND the open dialog: the refresh is an
		// incremental background fetch that patches the list in place
		// when the delta lands.
		days := m.cfgMgr.Get().CVS.HistoryDays
		if days <= 0 {
			days = 7
		}
		m.setProgress(fmt.Sprintf("⟳ Refreshing repo changes for %s…", msg.dir))
		return m, m.loadRecentChanges(msg.dir, days, true)

	case recentOpenMsg:
		// Enter on a recent-changes row: land in the History tab for
		// that file — revision list, diffs, commit messages.
		m.activeTab = TabHistory
		m.focus = PanelLeft
		return m, m.openHistoryFor(msg.path)

	case restoreRevMsg:
		m.setProgress(fmt.Sprintf("⟳ Restoring %s @ %s…", filepath.Base(msg.path), msg.rev))
		return m, doRestoreRev(m.exec, msg.path, msg.rev)

	case modulesLoadRequestedMsg:
		// Bootstrap dialog phase 1 → 2 trigger. Run `cvs co -c` off
		// the UI goroutine; result lands as modulesLoadedMsg.
		cvsBin := m.bootstrapCVSBin
		sshKey := m.bootstrapSSHKey
		root := msg.root
		return m, func() tea.Msg {
			mods, err := cvs.ListModules(cvsBin, root, sshKey)
			return modulesLoadedMsg{root: root, modules: mods, err: err}
		}

	case modulesLoadedMsg:
		if msg.err != nil {
			m.dialog.SetCheckoutError(humanizeBootstrapErr(msg.err))
			return m, nil
		}
		if len(msg.modules) == 0 {
			m.dialog.SetCheckoutError("CVSROOT has no modules (cvs co -c returned empty)")
			return m, nil
		}
		m.dialog.SetCheckoutModules(msg.modules)
		return m, nil

	case bootstrapCheckoutMsg:
		cvsBin := m.bootstrapCVSBin
		sshKey := m.bootstrapSSHKey
		parent := m.bootstrapParent
		root := msg.root
		mod := msg.module
		return m, func() tea.Msg {
			workDir, err := cvs.CheckoutModule(cvsBin, root, sshKey, mod, parent)
			return bootstrapCheckoutDoneMsg{workDir: workDir, err: err}
		}

	case bootstrapCheckoutDoneMsg:
		if msg.err != nil {
			m.dialog.SetCheckoutError(humanizeBootstrapErr(msg.err))
			return m, nil
		}
		// Success: stash the path so main can chain into the normal
		// startup, close the dialog, and quit the bootstrap loop.
		m.bootstrapWorkDir = msg.workDir
		m.dialog.Close()
		return m, tea.Quit

	case removeMsg:
		// Deliberately do NOT touch m.filelist.marked here — let the
		// removeDoneMsg handler clean up after success, mirroring the
		// commit path. A failed remove leaves the marked set
		// intact so the user can retry.
		m.setProgress(fmt.Sprintf("⟳ Removing %s…", countLabel(len(msg.paths), "file")))
		return m, doRemove(m.exec, msg.paths, msg.statuses)

	case updateDoneMsg:
		reviewed := m.updateReview.awaits(msg.paths) || m.updateReview.takesRerun(msg.paths)
		var notifyCmd tea.Cmd
		switch {
		case reviewed && len(msg.inTheWay) > 0:
			m.dialog.OpenInTheWay(msg.inTheWay)
			notifyCmd = m.finishReviewedUpdate(msg)
		case reviewed:
			notifyCmd = m.finishReviewedUpdate(msg)
		case msg.err != nil:
			notifyCmd = m.setResult(actionFailure("Update", pathsLabel(msg.paths), msg.err), false)
		case len(msg.inTheWay) > 0:
			// CVS held back N files because local files were in the
			// way; surface that in the banner and open the dialog.
			notifyCmd = m.setResult(fmt.Sprintf("⚠ %s blocked by local copies — choose how to resolve", countLabel(len(msg.inTheWay), "file")), false)
			m.dialog.OpenInTheWay(msg.inTheWay)
		case len(msg.paths) == 1:
			notifyCmd = m.setResult(fmt.Sprintf("✓ Updated %s", filepath.Base(msg.paths[0])), true)
		default:
			notifyCmd = m.setResult(fmt.Sprintf("✓ Updated %s", countLabel(len(msg.paths), "file")), true)
		}
		// Clean success consumes the worklist. Partial success (in-the-way
		// paths) keeps it: the blocked files re-run update after the
		// resolve dialog and consume on THAT updateDoneMsg.
		if msg.err == nil && len(msg.inTheWay) == 0 {
			for _, p := range msg.paths {
				delete(m.filelist.marked, p)
			}
			m.markedTab.Refresh(m.filelist.marked, m.resolveFileStatus)
		}
		// `cvs update` may pull new server revisions for these paths;
		// drop the History cache so the next view sees them.
		var invalidateCmd tea.Cmd
		if msg.err == nil {
			invalidateCmd = m.invalidateHistoryCache(msg.paths)
		}
		return m, tea.Batch(notifyCmd, m.refreshStatusForTargets(msg.paths), invalidateCmd)

	case inTheWayResolveMsg:
		return m, m.handleInTheWayResolve(msg)

	case startActionMsg:
		switch m.startAction {
		case StartActionUpdate:
			return m, m.previewUpdate(m.startTarget)
		case StartActionForceUpdate:
			m.dialog.OpenForceUpdate([]string{m.startTarget})
		}
		return m, nil

	case updatePreviewMsg:
		return m, m.handleUpdatePreview(msg)

	case removeDoneMsg:
		if msg.err != nil {
			notifyCmd := m.setResult(actionFailure("Remove", pathsLabel(msg.paths), msg.err), false)
			return m, tea.Batch(notifyCmd, m.refreshStatusForPaths(msg.paths))
		}
		for _, p := range msg.paths {
			delete(m.filelist.marked, p)
		}
		m.markedTab.Refresh(m.filelist.marked, m.resolveFileStatus)
		m.recentEvents, m.recentScopes = nil, nil // scheduled removals will show up as R events
		var notifyCmd tea.Cmd
		if len(msg.paths) == 1 {
			notifyCmd = m.setResult(fmt.Sprintf("✓ Removed %s", filepath.Base(msg.paths[0])), true)
		} else {
			notifyCmd = m.setResult(fmt.Sprintf("✓ Removed %s", countLabel(len(msg.paths), "file")), true)
		}
		// Removed files: their on-disk state changed (R-status / gone)
		// so any cached working-copy diff is now stale. Tracked files
		// will get a new revision once the removal is committed; drop
		// the cache now so that future commit auto-refreshes the
		// History view.
		invalidateCmd := m.invalidateHistoryCache(msg.paths)
		return m, tea.Batch(notifyCmd, m.refreshStatusForPaths(msg.paths), invalidateCmd)

	case editorClosedMsg:
		return m, m.refreshStatusForPaths([]string{msg.path})

	case fileActionDoneMsg:
		if msg.err != nil {
			return m, m.setResult("✗ "+msg.err.Error(), false)
		}
		return m, m.setResult(msg.note, true)

	case externalDiffMsg:
		// Launch failures used to vanish silently — E/M read as dead keys
		// when the tool binary was missing. A plain diff stays silent: the
		// tool window (or the suspend/resume cycle) is the feedback. A merge
		// carries a note, because the tool writes into the working copy —
		// and a refreshPath, so the tree status and the vs-working diff
		// don't keep showing the pre-merge state.
		if msg.err != nil {
			return m, m.setResult("✗ "+msg.err.Error(), false)
		}
		var cmds []tea.Cmd
		if msg.refreshPath != "" {
			cmds = append(cmds,
				m.refreshStatusForPaths([]string{msg.refreshPath}),
				m.invalidateHistoryCache([]string{msg.refreshPath}))
		}
		if msg.note != "" {
			cmds = append(cmds, m.setResult(msg.note, true))
		}
		return m, tea.Batch(cmds...)

	case commitMessageEditedMsg:
		// User came back from $EDITOR. Empty message → abort; otherwise
		// dispatch the universal commitMsg so the conflict-marker check
		// and doCommit run via the same path as the inline-input flow.
		if msg.err != nil {
			return m, m.setResult("✗ Editor invocation failed — see Console", false)
		}
		message := strings.TrimSpace(msg.message)
		if message == "" {
			return m, m.setResult("Commit aborted (empty message)", false)
		}
		untracked := m.markedTab.PathsByStatus("?")
		commitFiles := m.markedTab.CommittablePaths()
		if len(commitFiles) == 0 {
			return m, nil
		}
		// Reset the inline input + mode so the post-commit state matches
		// what an Enter-based commit would leave behind.
		m.markedTab.input.SetValue("")
		m.markedTab.input.Blur()
		m.markedTab.mode = MarkedActions
		m.focus = PanelLeft
		return m, func() tea.Msg {
			return commitMsg{message: message, untracked: untracked, files: commitFiles}
		}

	case searchSelectedMsg:
		// Navigate to the path the user picked from the fuzzy finder.
		// Behavior depends on which left-panel variant is active:
		//
		//   LayoutList (default — left=dirs, right=files):
		//     Expand the tree down to the file's parent directory and
		//     populate the right-pane file list. For a file pick the
		//     filelist cursor lands on the file and focus shifts to
		//     the right panel so e/E/c/D/d/... work immediately. For
		//     a dir pick the tree cursor lands on the dir itself; the
		//     right pane shows that dir's contents.
		//
		//   LayoutDiff (left=tree incl. files, right=the file's diff):
		//     Tree shows everything, so the cursor goes directly on
		//     the picked path (file or directory). Focus stays on the
		//     left panel; the diff refreshes for the new
		//     selection on the next event tick.
		return m, m.revealPath(msg.path)

	case ignoreMsg:
		return m, m.handleIgnore(msg)

	case conflictResolveMsg:
		return m, m.handleConflictResolve(msg)

	case forceUpdateMsg:
		tick := m.beginForcedRun(msg.paths)
		for _, p := range msg.paths {
			delete(m.filelist.marked, p)
		}
		m.markedTab.Refresh(m.filelist.marked, m.resolveFileStatus)
		return m, tea.Batch(m.markedBulkAction("revert", msg.paths), tick)

	case backupsFoundMsg:
		return m, m.handleBackupsFound(msg)

	case deleteBackupsMsg:
		return m, m.deleteSelectedBackups()

	case backupsDeletedMsg:
		return m, m.handleBackupsDeleted(msg)

	case reviewTickMsg:
		return m, m.handleReviewTick()

	case markedStatusMsg:
		if m.staleRoot(msg.gen) {
			return m, nil
		}
		if msg.err != nil {
			return m, m.setResult(actionFailure("Status check", pathsLabel(msg.paths), msg.err)+" — the status shown is from before", false)
		}
		m.applyStatuses(msg.paths, msg.statuses)
		// applyStatuses refreshes the tree and the Marked tab, but the
		// file list bakes its status codes in at build time — without
		// the rebuild it would go on showing the codes these fresh
		// statuses just replaced.
		m.updateFileList()
		return m, nil

	case diffLoadedMsg:
		if m.staleRoot(msg.gen) {
			return m, nil
		}
		m.diffPath = msg.path
		m.diffData = msg.diff
		_, rightW, contentH, _ := m.layout()
		m.diffVP = viewport.New(rightW-2, contentH)
		if msg.diff != nil && len(msg.diff.Hunks) > 0 {
			m.diffVP.SetContent(renderUnifiedDiff(msg.diff.Hunks))
		} else {
			m.diffVP.SetContent(mutedStyle.Render("  No local changes"))
		}
		m.diffReady = true
		return m, nil
	}

	// Delegate all other messages to sub-models
	var cmds []tea.Cmd

	var cmd tea.Cmd
	m.tree, cmd = m.tree.Update(msg)
	if cmd != nil {
		cmds = append(cmds, cmd)
	}

	m.console, cmd = m.console.Update(msg)
	if cmd != nil {
		cmds = append(cmds, cmd)
	}

	m.search, cmd = m.search.Update(msg)
	if cmd != nil {
		cmds = append(cmds, cmd)
	}

	return m, tea.Batch(cmds...)
}
