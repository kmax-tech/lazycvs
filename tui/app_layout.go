package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/kmax-tech/lazycvs/cvs"
	"github.com/kmax-tech/lazycvs/fs"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// PanelDims is the layout envelope passed to every sub-model's SetSize.
// Each model reads only the fields it cares about: a single-panel model
// (tree, filelist, favorites, console) ignores the side it doesn't fill;
// a two-panel model (marked, history) reads both LeftW and RightW. Zero
// values for unread fields are by design — they're never inspected, so
// no sentinel logic is needed inside the models.
type PanelDims struct {
	LeftW  int
	RightW int
	Height int
}

func (m *App) updateSizes() {
	leftW, rightW, contentH, consoleH := m.layout()
	innerLeftW := leftW - 2
	innerRightW := rightW - 2

	m.tree.SetSize(PanelDims{LeftW: innerLeftW, Height: contentH})
	m.filelist.SetSize(PanelDims{RightW: innerRightW, Height: contentH})
	m.favorites.SetSize(PanelDims{LeftW: innerLeftW, Height: contentH})
	m.markedTab.SetSize(PanelDims{LeftW: innerLeftW, RightW: innerRightW, Height: contentH})
	m.history.SetSize(PanelDims{LeftW: innerLeftW, RightW: innerRightW, Height: contentH})
	m.console.SetSize(PanelDims{LeftW: m.width - 2, Height: consoleH})
	m.dialog.SetSize(PanelDims{LeftW: m.width, Height: m.height})
	m.search.width = m.width
	m.search.height = m.height
	if m.diffReady {
		m.diffVP.Width = innerRightW
		m.diffVP.Height = contentH
	}
}

// consoleCollapsed is the height of the console when it has nothing to
// say: one line, carrying the last command.
const consoleCollapsed = 1

// uiSizes is the TUI's view of the [ui] config section, resolved once
// at startup so the render path never reads the config manager.
type uiSizes struct {
	treeWidth     int // 0 = the automatic third-of-terminal rule
	consoleHeight int // expanded height
}

// consoleState is everything the console's height depends on. Keeping
// it a value (and the height a pure function of it) is what makes the
// collapse/expand rules testable without a terminal — an
// auto-collapsing panel is exactly the kind of thing that starts
// flickering when its rules are scattered across handlers.
type consoleState struct {
	focused      bool
	unreadErrors int // a failure the user has not looked at yet
	override     int // set by +/-; 0 = use the configured height
}

// consoleHeight resolves the two states. The "user has seen the error"
// transition is not tracked here: focusing the console clears the
// unread counter (App.Update), so the panel collapses on its own once
// the user has looked.
func consoleHeight(ui uiSizes, st consoleState) int {
	expanded := ui.consoleHeight
	if st.override > 0 {
		expanded = st.override
	}
	if expanded < consoleCollapsed {
		expanded = consoleCollapsed
	}
	if st.focused || st.unreadErrors > 0 {
		return expanded
	}
	return consoleCollapsed
}

// treeWidth resolves the left panel's width: the configured number of
// columns, or the automatic third-of-the-terminal rule when unset.
// Either way it leaves at least half the terminal to the file pane.
func treeWidth(ui uiSizes, total int) int {
	w := ui.treeWidth
	if w == 0 {
		w = total / 3
		if w < 25 {
			w = 25
		}
		if w > 40 {
			w = 40
		}
	}
	if max := total / 2; max > 0 && w > max {
		w = max
	}
	if w < 15 {
		w = 15
	}
	return w
}

func (m App) layout() (leftWidth, rightWidth, contentHeight, consoleHeight int) {
	leftWidth = treeWidth(m.ui, m.width)
	rightWidth = m.width - leftWidth
	consoleHeight = m.consoleH()
	// tabbar(1) + keybar(2: nav row + context row) + main borders(2) +
	// main padding(1) + console borders(2) + console padding(1)
	overhead := 9
	if m.notification != "" {
		overhead++ // banner takes one extra line above the tab bar
	}
	contentHeight = m.height - consoleHeight - overhead
	if contentHeight < 5 {
		contentHeight = 5
		consoleHeight = m.height - contentHeight - overhead
		if consoleHeight < 3 {
			consoleHeight = 3
		}
	}
	return
}

func (m App) View() string {
	// At least 3 rows are needed for any meaningful layout (1 row of
	// content + 2-row keybar). Below that we'd produce a negative
	// slice index a few lines down and panic — return the placeholder
	// instead so the initial WindowSizeMsg or a single-line terminal
	// degrades gracefully.
	if m.width == 0 || m.height < 3 {
		return "Loading..."
	}

	// Bootstrap mode: skip the full TUI chrome and render only the
	// centered DialogCheckout overlay. The dialog overlay below
	// draws on top of the rest; here we just provide
	// an empty backdrop so the dialog has clean space.
	if m.setupMode {
		dialog := m.dialog.View()
		// Centre the dialog roughly in the terminal — same trick the
		// modal overlay uses normally, but without any other content.
		body := lipgloss.Place(m.width, m.height-1,
			lipgloss.Center, lipgloss.Center, dialog)
		footer := " " + helpStyle.Render("lazycvs init — bootstrap mode")
		return body + "\n" + footer
	}

	tabBar := m.renderTabBar()
	mainContent := m.renderMainContent()
	console := m.renderConsole()
	keybar := m.renderKeybar() // two lines

	rows := []string{}
	if m.notification != "" {
		rows = append(rows, m.renderBanner())
	}
	rows = append(rows, tabBar, mainContent, console)

	// Assemble body (everything except keybar) with explicit join, then
	// enforce exactly m.height lines with the keybar always last. The
	// keybar itself is now two lines (nav row + context row).
	body := strings.Join(rows, "\n")
	lines := strings.Split(body, "\n")
	target := m.height - 2 // reserve two lines for keybar
	if len(lines) > target {
		lines = lines[:target]
	}
	for len(lines) < target {
		lines = append(lines, "")
	}
	lines = append(lines, keybar)
	view := strings.Join(lines, "\n")

	// Overlay dialog/search if active
	if m.dialog.Active() {
		view = m.overlay(view, m.dialog.View())
	}
	if m.search.active {
		view = m.overlay(view, m.search.View())
	}

	return view
}

// renderBanner renders the transient notification line shown above the tab
// bar. Green for success, red for failure. Padded to full width so it spans
// the screen — easier to spot than a short floating message.
func (m App) renderBanner() string {
	bg := colorUpdated // green-ish: success
	switch {
	case m.bannerInProgress():
		bg = colorStale // yellow-ish: running
	case !m.notificationOK:
		bg = colorConflict // red-ish: failure
	}
	style := lipgloss.NewStyle().
		Foreground(lipgloss.Color("0")). // black text on bright bg
		Background(bg).
		Bold(true).
		Width(m.width).
		Padding(0, 1)

	// A failure banner names its own way to the detail. "see Console"
	// used to leave the user to find the panel and then the filter.
	text := m.notification
	if m.bannerPointsToConsole() {
		text += "   (C-j: console, errors only)"
	}
	return style.Render(text)
}

// refreshAge is how long ago the whole tree was last checked against
// the server, in one or two characters. Precision past the minute is
// noise: the question the header answers is "can I trust what I see",
// not "how many seconds exactly".
func refreshAge(since time.Duration) string {
	switch {
	case since < time.Minute:
		return "now"
	case since < time.Hour:
		return fmt.Sprintf("%dm", int(since.Minutes()))
	case since < 24*time.Hour:
		return fmt.Sprintf("%dh", int(since.Hours()))
	default:
		return fmt.Sprintf("%dd", int(since.Hours()/24))
	}
}

// headerContext builds the right-hand side of the tab bar: which
// checkout, which branch, how old the picture is.
//
// The branch is the reason this exists. CVS pins stickiness per
// directory, so `cvs update -r release-2` in one subdirectory leaves
// the rest of the tree on the trunk, and nothing in a file listing
// says which one you are looking at. A whole afternoon can land on the
// wrong branch without a single hint on screen.
//
// When the width runs out, the age goes first and the module second:
// the branch is the part whose absence costs you work.
func headerContext(module string, sticky cvs.Sticky, age string, width int) string {
	if width <= 0 {
		return ""
	}
	branch := mutedStyle.Render(sticky.Label())
	if !sticky.OnTrunk() {
		branch = lipgloss.NewStyle().Foreground(colorStale).Bold(true).Render(sticky.Label())
		if sticky.NonBranch {
			// A non-branch tag cannot be committed to. Better to read
			// that here than in cvs's refusal after writing the code.
			branch += mutedStyle.Render(" no-commit")
		}
	}
	sep := mutedStyle.Render(" · ")

	candidates := []string{branch}
	if age != "" {
		candidates = append(candidates, mutedStyle.Render("⟳ "+age))
	}
	if module != "" {
		candidates = append([]string{mutedStyle.Render(module)}, candidates...)
	}

	// Drop from the least important end until it fits: age, then module.
	for {
		row := strings.Join(candidates, sep) + " "
		if lipgloss.Width(row) <= width || len(candidates) == 1 {
			if lipgloss.Width(row) > width {
				return ""
			}
			return row
		}
		if len(candidates) == 3 {
			candidates = candidates[:2] // drop the age
		} else {
			candidates = candidates[1:] // drop the module
		}
	}
}

// tabNames are the four tab labels, built in one place because two
// surfaces need them: the tab bar draws them, and the mouse handler
// measures them to work out which tab a click landed on. They used to
// be built twice, so renaming a tab in one place silently shifted every
// click target in the other.
func (m App) tabNames() []string {
	treeName := "Files"
	if m.filesLayout == LayoutDiff {
		treeName = "Diff"
	}
	// "Staged" promised a CVS index. CVS has none: the tab shows the
	// files the user marked, and the marks are a worklist every bulk
	// action reads. One word for one thing — the code called it
	// marked, the key was called mark, and only the tab said staged.
	markedName := "Marked"
	if n := len(m.filelist.marked); n > 0 {
		markedName = fmt.Sprintf("Marked(%d)", n)
	}
	return []string{treeName, "Fav", markedName, "History"}
}

// tabLabel is how a name appears in the bar, separators excluded.
func tabLabel(i int, name string) string {
	return fmt.Sprintf(" %d:%s ", i+1, name)
}

func (m App) renderTabBar() string {
	names := m.tabNames()
	active := lipgloss.NewStyle().Foreground(colorActive).Bold(true)
	inactive := mutedStyle

	var parts []string
	for i, name := range names {
		label := tabLabel(i, name)
		if Tab(i) == m.activeTab {
			parts = append(parts, active.Render(label))
		} else {
			parts = append(parts, inactive.Render(label))
		}
	}
	bar := strings.Join(parts, mutedStyle.Render("│"))

	// Right-aligned warning indicator: number of failed CVS commands since
	// the user last focused the console panel. Tab/Ctrl+J resets it.
	warn := ""
	if n := m.cmdLog.UnreadErrors(); n > 0 {
		warnStyle := lipgloss.NewStyle().Foreground(colorConflict).Bold(true)
		warn = warnStyle.Render(fmt.Sprintf(" ⚠ %d ", n))
	}

	// Between the tabs and the warning: where this checkout is. The
	// space left over decides how much of it fits.
	ctx := headerContext(m.module, m.sticky, m.refreshAge(),
		m.width-lipgloss.Width(bar)-lipgloss.Width(warn)-1)

	pad := m.width - lipgloss.Width(bar) - lipgloss.Width(ctx) - lipgloss.Width(warn)
	if pad > 0 {
		bar += strings.Repeat(" ", pad)
	}
	return bar + ctx + warn
}

// refreshAge reports how long ago the whole tree was last checked, or
// "" before the first check has come back — an empty slot says "not
// yet", which a "0m" would quietly misreport.
func (m App) refreshAge() string {
	if m.statusAt.IsZero() {
		return ""
	}
	return refreshAge(time.Since(m.statusAt))
}

// fileListInfo is the file pane's footer: the cursor's position among
// the files, or the plain total while the cursor rests on a directory
// header. It counts what the header counts — the two used to disagree,
// the footer including the header row in its total.
func fileListInfo(fl FileListModel) string {
	total := fl.FileCount()
	if total == 0 {
		return ""
	}
	if pos, onFile := fl.CursorFileIndex(); onFile {
		return fmt.Sprintf(" %d of %d ", pos, total)
	}
	return " " + countLabel(total, "file") + " "
}

func renderPanel(title, content string, width, height int, active bool, info string) string {
	if width < 4 {
		width = 4
	}
	if height < 1 {
		height = 1
	}
	bc := colorBorder
	if active {
		bc = colorActive
	}
	bClr := lipgloss.NewStyle().Foreground(bc)
	innerW := width - 2

	// Top: ╭─title──────────╮
	titleW := lipgloss.Width(title)
	maxTitleW := width - 3 // space for ╭─ and ╮
	if titleW > maxTitleW && maxTitleW > 0 {
		title = ansi.Truncate(title, maxTitleW, "…")
		titleW = lipgloss.Width(title)
	}
	topFill := max(0, width-3-titleW)
	top := bClr.Render("╭─") + title + bClr.Render(strings.Repeat("─", topFill)+"╮")

	// Content lines
	contentLines := strings.Split(content, "\n")
	var lines []string
	lines = append(lines, top)

	// Top padding line
	lines = append(lines, bClr.Render("│")+strings.Repeat(" ", innerW)+bClr.Render("│"))

	for i := 0; i < height; i++ {
		var cl string
		if i < len(contentLines) {
			cl = contentLines[i]
		}
		lw := lipgloss.Width(cl)
		if lw > innerW {
			cl = ansi.Truncate(cl, innerW, "…")
			lw = lipgloss.Width(cl)
		}
		pad := innerW - lw
		if pad > 0 {
			cl += strings.Repeat(" ", pad)
		}
		lines = append(lines, bClr.Render("│")+cl+bClr.Render("│"))
	}

	// Bottom: ╰──────info─╯ or ╰──────╯
	if info != "" {
		infoStr := bClr.Render(info)
		infoW := lipgloss.Width(infoStr)
		botFill := max(0, width-2-infoW)
		bottom := bClr.Render("╰"+strings.Repeat("─", botFill)) + infoStr + bClr.Render("╯")
		lines = append(lines, bottom)
	} else {
		lines = append(lines, bClr.Render("╰"+strings.Repeat("─", innerW)+"╯"))
	}

	return strings.Join(lines, "\n")
}

// filesTitleWord names what the file pane lists: a directory's files,
// during an update review the files of the update, and after it the
// files it changed.
func (m App) filesTitleWord() string {
	if m.updateReview.phase == reviewResult {
		// Not the question any more: what the update did. The list
		// looks the same as the preview, so the title has to say it.
		return "Done, this was updated"
	}
	if m.updateReview.listsFiles() {
		return "Update"
	}
	switch {
	case m.backups.phase == backupsDone && m.backups.incomplete():
		return "Backups, result (the search was incomplete)"
	case m.backups.phase == backupsDone:
		return "Backups, result"
	case m.backups.listsFiles() && m.backups.incomplete():
		// In the title, because it has to stay on screen as long as
		// the list does: the list is not all there is.
		return "Backups, search incomplete"
	case m.backups.listsFiles():
		return "Backups"
	}
	return "Files"
}

// filesTitle is the file pane's title: what it lists (filesTitleWord)
// and where. shortPath is the place as the pane names it day to day,
// the working copy's name plus the directory inside it.
//
// An update review names the place in full instead — the directory on
// disk that was or will be updated, the home directory written "~":
// "bibliographies" alone does not say which checkout an update changed.
func (m App) filesTitle(shortPath string) string {
	where := shortPath
	if m.updateReview.listsFiles() || m.updateReview.phase == reviewResult || m.backups.listsFiles() {
		where = tildePath(filepath.Join(m.exec.WorkDir, m.filelist.dir))
	}
	return m.filesTitleWord() + " — " + where
}

// tildePath writes an absolute path with the user's home directory as
// "~"; a path outside it, or an unknown home, comes back unchanged.
func tildePath(abs string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return abs
	}
	if abs == home {
		return "~"
	}
	if rest, inHome := strings.CutPrefix(abs, home+string(filepath.Separator)); inHome {
		return "~" + string(filepath.Separator) + rest
	}
	return abs
}

func (m App) renderMainContent() string {
	leftW, rightW, contentH, _ := m.layout()

	// Left panel title (context-specific)
	var leftTitle string
	switch m.activeTab {
	case TabTree:
		leftTitle = "Tree"
	case TabFavorites:
		leftTitle = "Favorites"
	case TabMarked:
		leftTitle = fmt.Sprintf("Marked (%d)", len(m.markedTab.files))
	case TabHistory:
		if p := m.history.Path(); p != "" {
			leftTitle = "Revisions — " + p
		} else {
			leftTitle = "Revisions"
		}
	}
	lt := " " + lipgloss.NewStyle().Foreground(colorMuted).Bold(true).Render(leftTitle) + " "

	// The Marked tab in actions mode is single-panel: the right side would be a
	// static action overview duplicating the keybar, so we render the file
	// list full-width instead. The right panel reappears in commit mode
	// (MarkedCommit) below the regular two-panel branch.
	if m.activeTab == TabMarked && m.markedTab.mode == MarkedActions {
		info := ""
		if len(m.markedTab.files) > 0 {
			info = fmt.Sprintf(" %d of %d ", m.markedTab.cursor+1, len(m.markedTab.files))
		}
		return renderPanel(lt, m.markedTab.ViewLeft(), m.width, contentH, m.focus == PanelLeft, info)
	}

	// Left panel info
	var leftInfo string
	switch m.activeTab {
	case TabTree:
		if len(m.tree.flat) > 0 {
			leftInfo = fmt.Sprintf(" %d of %d ", m.tree.cursor+1, len(m.tree.flat))
		}
	case TabFavorites:
		if len(m.favorites.favorites) > 0 {
			leftInfo = fmt.Sprintf(" %d of %d ", m.favorites.cursor+1, len(m.favorites.favorites))
		}
	case TabMarked:
		if len(m.markedTab.files) > 0 {
			leftInfo = fmt.Sprintf(" %d of %d ", m.markedTab.cursor+1, len(m.markedTab.files))
		}
	case TabHistory:
		if m.history.NumRevisions() > 0 {
			leftInfo = fmt.Sprintf(" %d of %d ", m.history.cursor+1, m.history.NumRevisions())
		}
	}

	// Right panel title & info
	var rightTitle string
	var rightInfo string
	wcRoot := filepath.Base(m.exec.WorkDir)
	// fullDirPath joins the working-copy basename with the file-list's
	// relative dir so the title always says "where in this checkout am
	// I". Without it the title only showed the immediate dir name and
	// couldn't disambiguate when several working copies have the same
	// leaf names.
	fullDirPath := func(rel string) string {
		if rel == "" || rel == "." {
			return wcRoot
		}
		return wcRoot + "/" + rel
	}
	switch m.activeTab {
	case TabTree:
		if m.filesLayout == LayoutDiff {
			node := m.tree.SelectedNode()
			if node != nil {
				if node.IsDir {
					rightTitle = fullDirPath(node.Path) + "/"
				} else if node.Status != "" {
					rightTitle = node.Status + " " + fullDirPath(node.Path)
				} else {
					rightTitle = fullDirPath(node.Path)
				}
				if !node.IsDir {
					if issue := m.encodingIssueFor(node.Path); issue != cvs.EncodingOK {
						rightTitle += "  ⚠ " + issue.String()
					}
				}
			} else {
				rightTitle = "Diff"
			}
		} else {
			rightTitle = m.filesTitle(fullDirPath(m.filelist.dir))
			rightInfo = fileListInfo(m.filelist)
		}
	case TabFavorites:
		rightTitle = m.filesTitle(fullDirPath(m.filelist.dir))
		rightInfo = fileListInfo(m.filelist)
	case TabMarked:
		rightTitle = "Commit"
	case TabHistory:
		switch m.history.mode {
		case HistoryContent:
			if m.history.diffToRev != "" {
				rightTitle = fmt.Sprintf("Content — %s", m.history.diffToRev)
			} else {
				rightTitle = "Content"
			}
		case HistoryDiff:
			from := m.history.diffFromRev
			to := prettyRev(m.history.diffToRev)
			verb := "Diff"
			if m.history.HasCompare() {
				verb = "Compare"
			}
			switch {
			case from != "" && to != "":
				rightTitle = fmt.Sprintf("%s — %s ↔ %s", verb, from, to)
			case to != "":
				rightTitle = fmt.Sprintf("Content — %s (initial)", to)
			default:
				rightTitle = verb
			}
		case HistoryBlame:
			rightTitle = "Blame"
		}
	}

	// Content
	var leftContent, rightContent string
	switch m.activeTab {
	case TabTree:
		leftContent = m.tree.View()
		if m.filesLayout == LayoutDiff {
			rightContent = m.renderDiffPane()
		} else {
			rightContent = m.filelist.View()
		}
	case TabFavorites:
		leftContent = m.favorites.View()
		rightContent = m.filelist.View()
	case TabMarked:
		leftContent = m.markedTab.ViewLeft()
		rightContent = m.markedTab.ViewRight()
	case TabHistory:
		leftContent = m.history.ViewLeft()
		rightContent = m.history.ViewRight()
	}

	rt := " " + lipgloss.NewStyle().Foreground(colorMuted).Bold(true).Render(rightTitle) + " "
	left := renderPanel(lt, leftContent, leftW, contentH, m.focus == PanelLeft, leftInfo)
	right := renderPanel(rt, rightContent, rightW, contentH, m.focus == PanelRight, rightInfo)

	return lipgloss.JoinHorizontal(lipgloss.Top, left, right)
}

func (m App) renderConsole() string {
	_, _, _, consoleH := m.layout()
	consoleTitle := "Console"
	if fl := m.console.FilterLabel(); fl != "" {
		consoleTitle += " [" + fl + "]"
	}
	// Echo the working-copy root so the cvs invocations in the log
	// are unambiguous — every command runs with cmd.Dir = WorkDir,
	// and with multiple checkouts on disk the path args (relative
	// to WorkDir) alone don't tell you which one was acted on.
	if m.exec != nil && m.exec.WorkDir != "" {
		consoleTitle += " — " + filepath.Base(m.exec.WorkDir)
	}
	title := " " + lipgloss.NewStyle().Foreground(colorMuted).Bold(true).Render(consoleTitle) + " "
	info := ""
	if m.console.lastLen > 0 {
		info = fmt.Sprintf(" %d cmds ", m.console.lastLen)
	}
	return renderPanel(title, m.console.ViewAt(consoleH), m.width, consoleH, m.focus == PanelConsole, info)
}

// renderKeybar returns two lines, both assembled from the keymap
// registry (keymap.go) — the single table that also feeds the help
// modal, so the two can no longer disagree.
//
//	Line 1 — the nav segment: the same on every tab, a stable map of
//	how to move around.
//
//	Line 2 — the active tab's action segments, separated by │. Which
//	segments exist and in what order is barSegmentOrder; which keys
//	are live inside them is the entries' own applies predicate (a
//	merge key on a conflict row, the History mode variants).
//
// The commit input is the one hand-written row: while the message
// field has focus the keys belong to the text input, not to the file
// list, so no registry entry applies.
func (m App) renderKeybar() string {
	sep := mutedStyle.Render(" │ ")
	ctx := m.keyContext()

	navEntries := barEntries(ctx, "nav")
	if allows := m.reviewAllows(); allows != nil {
		// A review refuses most keys; the row names only those it
		// lets through, and esc, which every review answers itself.
		navEntries = entriesAmong(navEntries, append([]*key.Binding{&keys.Escape}, allows...))
	}
	nav := strings.Join(barItems(navEntries), sep)
	if m.width > 2 {
		nav = ansi.Truncate(nav, m.width-1, "…")
	}

	actions := m.actionRow(ctx)
	if m.updateReview.active() {
		// A review replaces the action row: the keys that count now
		// are its own, and the row says what they decide.
		actions = truncateRow(keyStyle.Render(m.updateReview.barText(m.targetLabel(m.updateReview.target), time.Now())), m.width)
	}
	if m.backups.active() {
		actions = truncateRow(keyStyle.Render(m.backups.barText(m.targetLabel(m.backups.dir))), m.width)
	}
	return " " + nav + "\n " + actions
}

// reviewAllows is the list of keys the open review lets through to the
// general handlers (updateReviewAllows or backupReviewAllows); nil
// without a review.
func (m App) reviewAllows() []*key.Binding {
	switch {
	case m.updateReview.active():
		return updateReviewAllows
	case m.backups.active():
		return backupReviewAllows
	}
	return nil
}

// entriesAmong returns the entries whose binding is one of bindings,
// in their order. Two bindings are the same when they have the same
// keys.
func entriesAmong(entries []keyEntry, bindings []*key.Binding) []keyEntry {
	var out []keyEntry
	for _, e := range entries {
		for _, b := range bindings {
			if sameKeys(e.binding, *b) {
				out = append(out, e)
				break
			}
		}
	}
	return out
}

// sameKeys reports whether two bindings are bound to the same keys.
func sameKeys(a, b key.Binding) bool { return slices.Equal(a.Keys(), b.Keys()) }

// barItems renders entries as "key:description" in registry order.
func barItems(entries []keyEntry) []string {
	items := make([]string, 0, len(entries))
	for _, e := range entries {
		k, d := e.barText()
		items = append(items, keyStyle.Render(k)+":"+d)
	}
	return items
}

// actionRow builds keybar line 2 for the current context and width.
//
// Two things distinguish it from a static toolbar. It shows only keys
// that apply to the row under the cursor (an untracked file offers add
// and ignore, a conflict offers the merge tool), and when the keys
// exceed the terminal width it *drops* the lowest-ranked ones and says
// how many, instead of cutting the row mid-word. The old behaviour hid
// the entire [View] group on an 80-column terminal behind a single "…"
// with nothing to indicate what was missing.
func (m App) actionRow(ctx keyContext) string {
	sep := mutedStyle.Render(" │ ")

	// The commit input is not a key catalogue: while it has focus the
	// keys belong to the text field.
	if ctx.commitInput {
		row := keyStyle.Render("enter") + ":commit" + sep +
			keyStyle.Render("C-e") + ":editor" + sep +
			keyStyle.Render("esc") + ":back"
		return truncateRow(row, m.width)
	}

	// Rule 1 made visible: with a worklist, actions address the marked
	// set, and the row says so before naming a single key.
	prefix := ""
	if ctx.marked > 0 {
		prefix = lipgloss.NewStyle().Foreground(colorMod).Bold(true).
			Render(fmt.Sprintf("%d marked ▸ ", ctx.marked))
	}

	type unit struct {
		segment string
		text    string
		keep    int // segment rank; higher goes first when space runs out
		bar     int // rank within the segment
	}
	var units []unit
	for _, id := range barSegmentOrder(ctx.tab) {
		entries := barEntries(ctx, id)
		for i, item := range barItems(entries) {
			units = append(units, unit{
				segment: entries[i].barSegment,
				text:    item,
				keep:    barSegmentKeep(entries[i].barSegment),
				bar:     entries[i].bar,
			})
		}
	}

	// Drop order: least deserving segment first, lowest rank within it.
	// Display order is untouched — dropping [View] must not reshuffle
	// what remains.
	order := make([]int, len(units))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool {
		ua, ub := units[order[a]], units[order[b]]
		if ua.keep != ub.keep {
			return ua.keep > ub.keep
		}
		return ua.bar > ub.bar
	})

	render := func(dropped map[int]bool) string {
		var b strings.Builder
		current := ""
		for i, u := range units {
			if dropped[i] {
				continue
			}
			switch {
			case u.segment != current:
				if current != "" {
					b.WriteString(sep)
				}
				b.WriteString(mutedStyle.Render(barSegmentLabel(u.segment, ctx)))
				current = u.segment
			default:
				b.WriteString("  ")
			}
			b.WriteString(u.text)
		}
		return b.String()
	}

	// A blank row reads as a broken UI. When nothing applies — an empty
	// Marked tab, a cursor on a row with no actions — say so and point
	// at the one key that always works.
	if len(units) == 0 {
		return truncateRow(prefix+mutedStyle.Render("no actions for this row — ")+
			keyStyle.Render("?")+mutedStyle.Render(" lists every key"), m.width)
	}

	budget := m.width - 1
	dropped := map[int]bool{}
	for n := 0; ; n++ {
		marker := ""
		if n > 0 {
			marker = mutedStyle.Render(fmt.Sprintf("  +%d (?)", n))
		}
		row := prefix + render(dropped) + marker
		if n == len(units) || m.width <= 2 || lipgloss.Width(row) <= budget {
			return truncateRow(row, m.width)
		}
		dropped[order[n]] = true
	}
}

// countLabel writes a count and its noun, singular when there is one
// of something. "1 files" is the kind of detail that makes an
// interface feel like nobody read it.
func countLabel(n int, noun string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", noun)
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// padCells truncates s to w display cells and pads it out to exactly w.
//
// Display cells, not bytes: fmt's %-*s verb pads by byte count, so a
// single umlaut in a file name or an author shifted every column to its
// right by one cell — routine in a repo whose expected encoding is
// Latin-1.
func padCells(s string, w int) string {
	if w <= 0 {
		return ""
	}
	s = ansi.Truncate(s, w, "…")
	if pad := w - lipgloss.Width(s); pad > 0 {
		s += strings.Repeat(" ", pad)
	}
	return s
}

// cursorBar paints a row as the selection bar: plain text (reversing a
// coloured badge turns it into a solid block), truncated and padded to
// the pane width so the bar spans the pane instead of ending ragged
// wherever the text happens to stop.
func cursorBar(line string, width int) string {
	plain := ansi.Strip(line)
	if width > 0 {
		plain = padCells(plain, width)
	}
	return lipgloss.NewStyle().Reverse(true).Render(plain)
}

// truncateRow is the last-resort guard for a terminal too narrow for
// even one key.
func truncateRow(row string, width int) string {
	if width > 2 {
		return ansi.Truncate(row, width-1, "…")
	}
	return row
}

func (m App) renderDiffPane() string {
	node := m.tree.SelectedNode()
	if node == nil {
		return mutedStyle.Render("  No selection")
	}
	if node.IsDir {
		if !node.Counts.IsZero() {
			return "  " + renderCounts(node.Counts)
		}
		return mutedStyle.Render("  No changes in this directory")
	}
	if fs.IsBinary(filepath.Join(m.exec.WorkDir, node.Path)) {
		return mutedStyle.Render("  Binary file — cannot display")
	}
	if !m.diffReady || m.diffPath != node.Path {
		return mutedStyle.Render("  Loading...")
	}
	if m.diffData == nil || len(m.diffData.Hunks) == 0 {
		return mutedStyle.Render("  No local changes")
	}
	return m.diffVP.View()
}

func (m App) overlay(bg, fg string) string {
	bgLines := strings.Split(bg, "\n")
	fgLines := strings.Split(fg, "\n")

	fgWidth := 0
	for _, line := range fgLines {
		if w := lipgloss.Width(line); w > fgWidth {
			fgWidth = w
		}
	}

	startY := (m.height - len(fgLines)) / 2
	startX := (m.width - fgWidth) / 2
	if startY < 0 {
		startY = 0
	}
	if startX < 0 {
		startX = 0
	}

	for i, fgLine := range fgLines {
		row := startY + i
		if row >= len(bgLines) {
			break
		}
		bgLine := bgLines[row]
		// ANSI-aware overlay — truncate background at visual position
		if startX < lipgloss.Width(bgLine) {
			before := ansi.Truncate(bgLine, startX, "")
			bgLines[row] = before + fgLine
		} else {
			bgLines[row] = strings.Repeat(" ", startX) + fgLine
		}
	}

	return strings.Join(bgLines, "\n")
}
