package tui

import (
	"errors"
	"github.com/kmax-tech/lazycvs/cvs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// File listing, ignore-pattern handling, and per-tab path resolution.
// CVS is encoding-agnostic; the patterns and skip rules here mirror what
// `cvs` itself ignores, plus a couple of editor backup conventions
// (`.#*`, `*.~`) that aren't in the cvs(5) defaults but should be hidden
// in any TUI listing.

// cvsDefaultIgnore is the built-in CVS ignore list (see cvs(5) "Ignoring files
// via cvsignore"). These patterns are always active unless cleared with "!".
var cvsDefaultIgnore = append(strings.Fields(`
	RCS SCCS CVS CVS.adm
	RCSLOG cvslog.*
	tags TAGS
	.make.state .nse_depinfo
	*~ #* .#* ,* _$* *$
	*.old *.bak *.BAK *.orig *.rej .del-*
	*.a *.olb *.o *.obj *.so *.exe
	*.Z *.elc *.ln
	core
`), "*"+backupSuffix)

// globalIgnorePatterns returns the ignore list built from:
//  1. CVS built-in defaults
//  2. ~/.cvsignore
//  3. $CVSIGNORE environment variable
//
// A lone "!" entry resets the list.
//
// The result is computed once per process (sync.Once): ~/.cvsignore
// and $CVSIGNORE don't change while lazycvs runs, and loadIgnorePatterns
// is on the file-listing hot path — it fires for the listed dir plus
// every visible subdir on each refresh, so re-reading the home file
// every time added dozens of redundant file reads per render cycle.
func globalIgnorePatterns() []string {
	globalIgnoreOnce.Do(func() {
		patterns := append([]string{}, cvsDefaultIgnore...)
		if home, err := os.UserHomeDir(); err == nil {
			patterns = appendIgnoreFile(patterns, filepath.Join(home, ".cvsignore"))
		}
		if env := os.Getenv("CVSIGNORE"); env != "" {
			patterns = appendPatterns(patterns, strings.Fields(env))
		}
		globalIgnoreCache = patterns
	})
	return globalIgnoreCache
}

var (
	globalIgnoreOnce  sync.Once
	globalIgnoreCache []string
)

// loadIgnorePatterns collects all CVS ignore patterns that apply to a directory:
// built-in defaults + ~/.cvsignore + $CVSIGNORE + per-directory .cvsignore.
// The returned slice always starts with a fresh copy of the global set, so
// appending the per-dir patterns can't corrupt the shared cache.
func loadIgnorePatterns(absDir string) []string {
	global := globalIgnorePatterns()
	patterns := make([]string, len(global), len(global)+8)
	copy(patterns, global)
	patterns = appendIgnoreFile(patterns, filepath.Join(absDir, ".cvsignore"))
	return patterns
}

// appendIgnoreFile reads a cvsignore file and appends its patterns. CVS ignore
// files contain space-separated patterns (no comment syntax). "!" resets the
// list.
func appendIgnoreFile(patterns []string, path string) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		return patterns
	}
	return appendPatterns(patterns, strings.Fields(string(data)))
}

// appendPatterns adds entries to the pattern list, handling "!" as a reset.
func appendPatterns(patterns, entries []string) []string {
	for _, e := range entries {
		if e == "!" {
			patterns = patterns[:0]
		} else {
			patterns = append(patterns, e)
		}
	}
	return patterns
}

func matchesIgnore(name string, patterns []string) bool {
	for _, p := range patterns {
		if matched, _ := filepath.Match(p, name); matched {
			return true
		}
	}
	return false
}

func skipInListing(name string) bool {
	// .cvsignore stays in the listing: it's tracked by CVS, users
	// edit it directly, and hiding the local copy made it appear as
	// a phantom "(server)" entry whenever cvs status reported it.
	return name == "CVS" || name == ".DS_Store" ||
		strings.HasPrefix(name, ".#") || strings.HasSuffix(name, ".~")
}

// readCVSEntries returns the set of names listed in absDir/CVS/Entries
// (both file and directory entries). Nil when the file is missing or
// unreadable — the caller treats that as "no Entries info available"
// and falls back to the ancestor walk. Used to distinguish a clean,
// tracked file from an untracked one in a dir that has a CVS/ marker
// but where Entries is empty or doesn't list the file (typical right
// after `cvs add <dir>` before the files themselves are added).
func readCVSEntries(absDir string) map[string]bool {
	data, err := os.ReadFile(filepath.Join(absDir, "CVS", "Entries"))
	if err != nil {
		return nil
	}
	tracked := make(map[string]bool)
	for _, e := range parseCVSEntries(string(data)) {
		tracked[e.name] = true
	}
	return tracked
}

// cvsEntry is one line of a CVS/Entries file.
type cvsEntry struct {
	name string
	// revision is the second field of a file's line ("1.4", "0" for an
	// added file, "-1.4" for one scheduled for removal); empty for a
	// directory.
	revision string
	isDir    bool
}

// parseCVSEntries reads the text of a CVS/Entries file — the one
// reader of its line format:
//
//	/name/revision/timestamp/options/tag   a file
//	D/name////                             a subdirectory
//	D                                      "no subdirectories", skipped
//
// Lines without a name are skipped.
func parseCVSEntries(text string) []cvsEntry {
	var entries []cvsEntry
	for _, line := range strings.Split(text, "\n") {
		parts := strings.Split(strings.TrimRight(line, "\r"), "/")
		if len(parts) < 2 || parts[1] == "" || (parts[0] != "" && parts[0] != "D") {
			continue
		}
		e := cvsEntry{name: parts[1], isDir: parts[0] == "D"}
		if !e.isDir && len(parts) > 2 {
			e.revision = parts[2]
		}
		entries = append(entries, e)
	}
	return entries
}

// entryRemoved reports whether name is scheduled for removal in
// absDir/CVS/Entries — `cvs remove` marks that by prefixing the
// revision with "-" (/name/-1.2/…). Such a file is gone from disk, and
// neither `cvs update` nor `cvs update -C` brings it back: only
// `cvs add` undoes the remove. A missing Entries file means "not
// removed"; any other read error is returned.
func entryRemoved(absDir, name string) (bool, error) {
	data, err := os.ReadFile(filepath.Join(absDir, "CVS", "Entries"))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return entriesMarkRemoved(string(data), name), nil
}

// entriesMarkRemoved is the pure half of entryRemoved: true when the
// Entries text has a file line for name whose revision starts with "-".
func entriesMarkRemoved(entries, name string) bool {
	for _, e := range parseCVSEntries(entries) {
		if !e.isDir && e.name == name {
			return strings.HasPrefix(e.revision, "-")
		}
	}
	return false
}

// resolveListingStatus derives the badge code and ignore flag for one
// entry in the file-list build. Shared between the top-level dir scan
// and each visible subdir scan so both apply the same precedence:
// (1) promote a clean status to "?" when the file isn't in the dir's
// Entries (CVS/ exists but Entries doesn't list it — typical right
// after `cvs add <dir>` before the files themselves are added);
// (2) apply `.cvsignore` patterns to clean *and* "?" entries, matching
// cvs(1)'s precedence (ignore patterns consulted before "?" reporting).
func resolveListingStatus(name, status string, tracked map[string]bool, ignorePatterns []string) (string, bool) {
	if status == "" && tracked != nil && !tracked[name] {
		status = "?"
	}
	// A status other than "" or "?" (M, A, R, C, U) belongs to a file
	// cvs knows, as does a name listed in Entries.
	known := (status != "" && status != "?") || (tracked != nil && tracked[name])
	return status, isIgnoredEntry(name, known, ignorePatterns)
}

// updateFileList rebuilds the right-pane file list from the active tab's
// selected directory.
//
// The right pane shows the file list on every tab — the left-pane tabs
// only decide what drives it — so "this tab has no directory for me" is
// never a reason to skip the rebuild. Marked and History don't select a
// directory at all, and Favorites doesn't while the list is empty or the
// cursor sits past its end; in all three cases the listing on screen is
// the one the Tree tab last built, and it has to be rebuilt or it keeps
// the statuses it was born with. That is how a committed file went on
// showing M: the commit refreshed statusMap, but the rows nobody rebuilt
// still carried the old code.
func (m *App) updateFileList() {
	var dir string
	switch m.activeTab {
	case TabTree:
		node := m.tree.SelectedNode()
		if node == nil {
			// No node selected (e.g. root has only files, no dirs) —
			// fall back to showing root directory.
			m.updateFileListForDir(".")
			return
		}
		if node.IsDir {
			dir = node.Path
		} else {
			dir = filepath.Dir(node.Path)
			if dir == "." {
				dir = "."
			}
		}
	case TabFavorites:
		dir = m.favorites.SelectedPath()
	}

	if dir == "" {
		// Refresh whatever the file list is already showing. Empty only
		// before the first build, when there is nothing to refresh.
		dir = m.filelist.dir
	}
	if dir == "" {
		return
	}

	m.updateFileListForDir(dir)
}

func (m *App) updateFileListForDir(dir string) {
	// An update review holds the file pane: it lists the files of the
	// update, on the review's target, whatever directory was asked for.
	if m.updateReview.listsFiles() {
		m.setUpdateFileList()
		return
	}
	// So does a backup review: it lists the backups it found.
	if m.backups.listsFiles() {
		m.setBackupFileList()
		return
	}
	// CVS pins stickiness per directory, so the header's branch has to
	// follow the directory on screen rather than the checkout root.
	m.sticky = cvs.ReadSticky(filepath.Join(m.exec.WorkDir, dir))
	prefix := dirPrefix(dir)

	absDir := filepath.Join(m.exec.WorkDir, dir)
	entries, err := os.ReadDir(absDir)
	if err != nil {
		return
	}

	var files []cvs.FileEntry
	var subDirs []SubDirGroup
	ignorePatterns := loadIgnorePatterns(absDir)
	tracked := readCVSEntries(absDir)

	for _, e := range entries {
		name := e.Name()
		if skipInListing(name) {
			continue
		}

		path := prefix + name
		if dir == "." {
			path = name
		}

		if e.IsDir() {
			// A directory is "ignored" when the parent's .cvsignore (or
			// the global pattern set) matches its name AND it isn't
			// CVS-tracked. Tracked dirs are never hidden — we always
			// surface them so a user-edited file inside a tracked dir
			// stays reachable even if the dirname happens to match a
			// generic pattern.
			subHasCVS := isCVSDir(filepath.Join(absDir, name))
			sg := SubDirGroup{
				Name:    name,
				Path:    path,
				Ignored: isIgnoredEntry(name, subHasCVS, ignorePatterns),
			}
			if node := m.tree.findNode(path); node != nil {
				sg.Counts = node.Counts
			}
			subAbsDir := filepath.Join(absDir, name)
			subEntries, err := os.ReadDir(subAbsDir)
			subIgnore := loadIgnorePatterns(subAbsDir)
			subTracked := readCVSEntries(subAbsDir)
			if err == nil {
				for _, se := range subEntries {
					sn := se.Name()
					if skipInListing(sn) || se.IsDir() {
						continue
					}
					sp := path + "/" + sn
					var sz int64
					if info, err := se.Info(); err == nil {
						sz = info.Size()
					}
					st, ignored := resolveListingStatus(sn, m.resolveFileStatus(sp), subTracked, subIgnore)
					sf := cvs.FileEntry{Path: sp, Status: st, Size: sz, Ignored: ignored}
					if !ignored {
						sf.EncodingIssue = m.encodingIssueFor(sp)
					}
					sg.Files = append(sg.Files, sf)
				}
			}
			subDirs = append(subDirs, sg)
			continue
		}

		var size int64
		if info, err := e.Info(); err == nil {
			size = info.Size()
		}
		status, ignored := resolveListingStatus(name, m.resolveFileStatus(path), tracked, ignorePatterns)
		fe := cvs.FileEntry{Path: path, Status: status, Size: size, Ignored: ignored}
		if !ignored {
			fe.EncodingIssue = m.encodingIssueFor(path)
		}
		files = append(files, fe)
	}

	// Surface changed files the directory walk above didn't see. Two
	// kinds land here:
	//
	//   - server-only files ("U"/"P" for files not pulled to disk yet)
	//   - files more than one level below dir — the walk only descends
	//     one level, but the dir badges count the whole subtree, so a
	//     deep `M` file must still get a selectable row (attached to
	//     its top-level subdir group) or the user sees "1M" with no M
	//     row anywhere to act on.
	seen := make(map[string]bool, len(files))
	for _, f := range files {
		seen[f.Path] = true
	}
	for i := range subDirs {
		for _, sf := range subDirs[i].Files {
			seen[sf.Path] = true
		}
	}
	for path, status := range m.statusMap {
		if status == "" || seen[path] {
			continue
		}
		if !strings.HasPrefix(path, prefix) {
			continue
		}
		rel := strings.TrimPrefix(path, prefix)
		parts := strings.Split(rel, "/")

		// Whether this is really server-side is a question for the
		// disk, at any depth. The direct-child case used to answer it
		// by assumption — "ReadDir listed everything, so an unseen
		// child can only be server-side" — which is false for
		// directories: the walk collects them separately from files,
		// so every untracked top-level directory (`cvs -n update`
		// reports one as a single "? build" line) was labelled
		// "(server)" while sitting right there on disk.
		entry := cvs.FileEntry{Path: path, Status: status, ServerOnly: true}
		if info, err := os.Stat(filepath.Join(m.exec.WorkDir, path)); err == nil {
			entry.ServerOnly = false
			entry.IsDir = info.IsDir()
			if !info.IsDir() {
				entry.Size = info.Size()
				entry.EncodingIssue = m.encodingIssueFor(path)
			}
		}
		if len(parts) == 1 {
			if status == "?" && matchesIgnore(filepath.Base(path), ignorePatterns) {
				entry.Ignored = true
			}
			files = append(files, entry)
			continue
		}
		// The disk scans run names through the ignore patterns; do the
		// same for surfaced entries or *.lazycvs-backup and friends leak
		// past hide-ignored.
		if status == "?" && matchesIgnore(filepath.Base(path), ignorePatterns) {
			entry.Ignored = true
		}
		subdirName := parts[0]
		found := false
		for j := range subDirs {
			if subDirs[j].Name == subdirName {
				subDirs[j].Files = append(subDirs[j].Files, entry)
				found = true
				break
			}
		}
		if !found {
			// The subdir itself doesn't exist on disk (server-side
			// addition) — synthesize its group so the row has a home.
			sg := SubDirGroup{Name: subdirName, Path: prefix + subdirName, Files: []cvs.FileEntry{entry}}
			if node := m.tree.findNode(sg.Path); node != nil {
				sg.Counts = node.Counts
			}
			subDirs = append(subDirs, sg)
		}
	}
	// statusMap iteration order is random and the appended deep entries
	// land behind the ReadDir-sorted ones — sort every bucket so the
	// listing is stable across refreshes.
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	sort.Slice(subDirs, func(i, j int) bool { return subDirs[i].Path < subDirs[j].Path })
	for i := range subDirs {
		sf := subDirs[i].Files
		sort.Slice(sf, func(a, b int) bool { return sf[a].Path < sf[b].Path })
	}

	m.filelist.SetFiles(dir, files, subDirs)
}

// selectedFilePath returns the path of the file under cursor in the active
// tab, or "" if no file is selected (cursor on a dir, no selection, etc.).
// The one answer to "which file is selected": delegateKey acts on it, and
// keyContext follows the same cases for the key bar.
func (m App) selectedFilePath() string {
	switch m.activeTab {
	case TabMarked:
		return m.markedTab.SelectedPath()
	case TabHistory:
		return m.history.Path()
	case TabTree:
		if m.focus == PanelRight && m.filesLayout != LayoutDiff {
			if f := m.filelist.SelectedFile(); f != nil {
				return f.Path
			}
			return ""
		}
		if node := m.tree.SelectedNode(); node != nil && !node.IsDir {
			return node.Path
		}
		return ""
	case TabFavorites:
		// The favorites list on the left holds directories; a file is
		// selected only with the focus on the file pane.
		if m.focus == PanelRight {
			if f := m.filelist.SelectedFile(); f != nil {
				return f.Path
			}
		}
	}
	return ""
}

// selectedTarget returns the path of the currently focused file or directory.
func (m *App) selectedTarget() string {
	if m.focus == PanelRight {
		if f := m.filelist.SelectedFile(); f != nil {
			return f.Path
		}
	}
	if node := m.tree.SelectedNode(); node != nil {
		return node.Path
	}
	return ""
}

// dirPrefix is what every path below dir starts with: "dir/", and ""
// for the working copy itself ("." or ""). The one place that knows
// the root's special case.
func dirPrefix(dir string) string {
	if dir == "." || dir == "" {
		return ""
	}
	return dir + "/"
}

// pathUnder reports whether path lies below dir, at any depth. The
// directory itself is not below itself.
func pathUnder(dir, path string) bool {
	prefix := dirPrefix(dir)
	return len(path) > len(prefix) && strings.HasPrefix(path, prefix)
}

// isIgnoredEntry is the one definition of "ignored" for a file or
// directory in a listing: cvs does not track it and its name matches
// an ignore pattern. A tracked entry is never ignored, whatever its
// name — the tree and the file list both ask here.
func isIgnoredEntry(name string, tracked bool, patterns []string) bool {
	return !tracked && matchesIgnore(name, patterns)
}
