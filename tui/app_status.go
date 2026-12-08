package tui

import (
	"fmt"
	"github.com/kmax-tech/lazycvs/cvs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	tea "github.com/charmbracelet/bubbletea"
)

// CVS status loading. The general flow is:
//   user action / startup → backgroundDirScan or refreshMarkedFiles
//   → loadDirStatus / refreshMarkedFiles dispatched per directory or path
//   → dirStatusMsg / markedStatusMsg handlers in app_core.go merge into
//     m.statusMap via m.applyStatuses

// isCVSDir reports whether absDir is part of a CVS working copy, i.e.
// carries the CVS/ administrative subdirectory. The single source of
// truth for the "is this dir tracked" question — the file listing,
// the tree scanner, and the partition walker all use it so the
// definition can't drift between callers. (main.go's hasCVSMetadata
// additionally requires CVS/Root because it validates a *working copy
// root*, which is a stricter question.)
func isCVSDir(absDir string) bool {
	info, err := os.Stat(filepath.Join(absDir, "CVS"))
	return err == nil && info.IsDir()
}

// isDirOnDisk reports whether path, relative to workDir, is a
// directory on disk — the one answer to "file or directory?" for the
// actions that branch on it (update preview, recursive scan, directory
// revert). A directory that exists only on the server is not on disk
// and is treated as a file by all of them alike.
// Side effects: reads the filesystem.
func isDirOnDisk(workDir, path string) bool {
	info, err := os.Stat(filepath.Join(workDir, path))
	return err == nil && info.IsDir()
}

// resolveFileStatus returns the CVS status code for path, and is the
// one way to ask for it: statusMap alone lacks the files cvs has not
// been told about yet (see below), so a caller reading the map
// directly disagrees with the file pane about them. If statusMap
// has no entry, walks every ancestor directory from the file's
// immediate parent up to the working-copy root, looking for a missing
// CVS/ marker. A *single* missing marker anywhere in the chain means
// the file is in a user-created subdirectory that hasn't been
// `cvs add`-ed yet — its files aren't tracked, so we report "?". The
// file is only treated as tracked-but-clean ("") when every ancestor
// has its own CVS/ marker.
//
// Stat'ing each ancestor is cheap (the filesystem caches inode lookups
// and CVS depths are usually shallow), so there's no artificial cap on
// the walk: an unbroken chain of CVS/ markers all the way to the root
// is the only condition that returns "".
func (m *App) resolveFileStatus(path string) string {
	if s := m.statusMap[path]; s != "" {
		return s
	}
	dir := filepath.Dir(path)
	for {
		if !isCVSDir(filepath.Join(m.exec.WorkDir, dir)) {
			return "?"
		}
		if dir == "." || dir == "/" || dir == "" {
			break
		}
		dir = filepath.Dir(dir)
	}
	// Every ancestor has CVS/ metadata and statusMap knows nothing —
	// that is NOT proof the file is clean: a file can sit in a tracked
	// dir without being registered in its CVS/Entries (freshly created,
	// or the dir carries CVS/ but isn't hooked into the parent checkout,
	// so the dry-run never visits it). The file listing promotes exactly
	// this case to "?" via readCVSEntries — mirror it here, or the two
	// resolvers drift: the list shows ? while the commit gate sees ""
	// and `c` silently refuses the file.
	if tracked := readCVSEntries(filepath.Join(m.exec.WorkDir, filepath.Dir(path))); tracked != nil && !tracked[filepath.Base(path)] {
		return "?"
	}
	return ""
}

// statusesFor returns a path → status code map for the given paths,
// using resolveFileStatus per entry (so untracked files in
// CVS-less subdirs get "?" rather than ""). Used by the commit /
// remove dialogs and any other multi-path action that needs to
// display or branch on status per file.
func (m *App) statusesFor(paths []string) map[string]string {
	out := make(map[string]string, len(paths))
	for _, p := range paths {
		out[p] = m.resolveFileStatus(p)
	}
	return out
}

// refreshMarkedFiles runs `cvs status` for the given file paths. CVS
// reports basenames only when status is invoked on individual files,
// so this remaps basenames back to the caller's full paths before
// returning the message.
func refreshMarkedFiles(exec *cvs.CVSExecutor, paths []string, gen uint64) tea.Cmd {
	return func() tea.Msg {
		args := append([]string{"status"}, paths...)
		result, err := exec.RunReadOnly(args...)
		if err := cvs.Failure(result, err); err != nil {
			return markedStatusMsg{paths: paths, gen: gen, err: err}
		}
		statuses := cvs.ParseStatus(result.Combined)
		// `cvs status <path>` reports the basename only ("File: notes.txt")
		// — no "Examining <dir>" prefix to give ParseStatus a directory
		// context. Remap basenames back to the original input paths so the
		// markedStatusMsg handler keys statusMap correctly.
		byBase := make(map[string]string, len(paths))
		for _, p := range paths {
			byBase[filepath.Base(p)] = p
		}
		for i, s := range statuses {
			if full, ok := byBase[s.Path]; ok {
				statuses[i].Path = full
			}
		}
		return markedStatusMsg{paths: paths, statuses: statuses, gen: gen}
	}
}

func loadDirStatus(executor *cvs.CVSExecutor, dir string, epoch, gen uint64) tea.Cmd {
	return func() tea.Msg {
		statuses, err := statusOfDir(executor, dir, false)
		if err != nil {
			return dirStatusMsg{dir: dir, epoch: epoch, gen: gen, err: err}
		}
		return dirStatusMsg{dir: dir, statuses: statuses, epoch: epoch, gen: gen}
	}
}

// scanTargetFiles is the soft upper bound on how many CVS-managed
// files one cvs status invocation should cover. The partitioning
// algorithm splits the directory tree so each scan stays roughly at
// or below this number — large enough that the per-scan startup cost
// is amortized, small enough that we get useful parallelism on big
// working copies.
const scanTargetFiles = 200

// scanWorkerCount caps how many cvs status invocations run at once.
// Each one shares the executor's read lock, so they really do execute
// in parallel; the cap prevents fork-storm on huge repos.
const scanWorkerCount = 8

// scanSpec is one unit of work for the worker pool: scan dir, either
// recursively (for subtrees that fit within scanTargetFiles) or just
// the directory's own files (for nodes too big to scan as one chunk;
// their children become their own scanSpecs).
type scanSpec struct {
	dir       string
	recursive bool
}

// dirNode is the in-memory tree the partitioning algorithm walks.
// It only contains CVS-managed directories — non-CVS subtrees are
// pruned during the filesystem walk so they don't pollute the counts.
type dirNode struct {
	relPath  string // relative to working copy root, "." for root
	files    int    // direct file count (CVS-relevant; excludes hidden / build artifacts)
	subtree  int    // direct + descendants
	children []*dirNode
}

// buildDirTree walks the working copy under root, descending only into
// directories that have a CVS/ subdirectory. Returns the tree root or
// nil if root itself isn't CVS-managed. Cheap — pure filesystem stat,
// no cvs invocations.
func buildDirTree(workDir, scope string) *dirNode {
	rootAbs := workDir
	rootRel := "."
	if scope != "" && scope != "." {
		rootAbs = filepath.Join(workDir, scope)
		rootRel = scope
	}
	if !isCVSDir(rootAbs) {
		return nil
	}
	return walkDirNode(rootAbs, rootRel)
}

func walkDirNode(absDir, relDir string) *dirNode {
	entries, err := os.ReadDir(absDir)
	if err != nil {
		return nil
	}
	n := &dirNode{relPath: relDir}
	for _, e := range entries {
		name := e.Name()
		if name == "CVS" || strings.HasPrefix(name, ".") {
			continue
		}
		if e.IsDir() {
			subAbs := filepath.Join(absDir, name)
			if !isCVSDir(subAbs) {
				continue // not part of the CVS working copy
			}
			subRel := name
			if relDir != "." {
				subRel = relDir + "/" + name
			}
			if c := walkDirNode(subAbs, subRel); c != nil {
				n.children = append(n.children, c)
				n.subtree += c.subtree
			}
		} else if !skipInListing(name) {
			n.files++
		}
	}
	n.subtree += n.files
	return n
}

// partitionTree returns a list of scanSpecs covering every file in
// the tree exactly once. A subtree fitting within scanTargetFiles
// becomes one recursive scan; bigger subtrees are split — the parent
// directory's own files become a non-recursive scan and each child
// is partitioned independently.
//
// Tiny dirs (e.g. one with 3 files) never get their own scan — they
// roll up into the nearest ancestor whose subtree fits the target.
func partitionTree(n *dirNode) []scanSpec {
	if n == nil {
		return nil
	}
	var specs []scanSpec
	var visit func(*dirNode)
	visit = func(d *dirNode) {
		// A subtree fits as one recursive scan if the file count is
		// within budget OR there are no children to split into. Leaf
		// directories with more than scanTargetFiles still scan as
		// one chunk — there's nothing to break them up further.
		if d.subtree <= scanTargetFiles || len(d.children) == 0 {
			specs = append(specs, scanSpec{dir: d.relPath, recursive: true})
			return
		}
		// Too big as one chunk: scan this dir's direct files non-
		// recursively, then partition each child independently.
		if d.files > 0 {
			specs = append(specs, scanSpec{dir: d.relPath, recursive: false})
		}
		for _, c := range d.children {
			visit(c)
		}
	}
	visit(n)
	return specs
}

// backgroundDirScan partitions the working copy into balanced scan
// units (each ~scanTargetFiles files) and runs them concurrently with
// a bounded worker pool, then merges the results into one
// dirStatusMsg.
//
// Why this shape: a single recursive `cvs status` on a large repo is
// slow (one process scanning thousands of files); one cvs invocation
// per directory is the opposite extreme (fork-storm + quadratic tree
// refresh). Partitioning first by file count gives the right
// granularity — small dirs roll up into ancestor scans (no per-3-file
// cvs call), large dirs split into per-subdir scans that parallelize
// well.
//
// The partitioning walk is pure filesystem stat and runs entirely in
// the goroutine spawned by tea.Cmd, so it doesn't block the main loop.
// All cvs invocations happen via the executor (so they show up in the
// console panel) but stay capped at scanWorkerCount in flight.
//
// Targeted refreshes after individual actions still use loadDirStatus
// directly (via refreshStatusForPaths), which only touches the
// affected directories — unaffected by repo size.
func backgroundDirScan(executor *cvs.CVSExecutor, epoch, gen uint64, scope string) tea.Cmd {
	dirLabel := scope
	if dirLabel == "" {
		dirLabel = "."
	}
	return func() tea.Msg {
		scan := runPartitionScan(executor, scope)
		return dirStatusMsg{
			dir:        dirLabel,
			recursive:  true,
			statuses:   scan.statuses,
			unanswered: scan.unanswered,
			err:        scan.failure(),
			epoch:      epoch,
			gen:        gen,
		}
	}
}

// partitionScan is what one run of the partition scan learned.
type partitionScan struct {
	statuses []cvs.FileStatus
	// answeredCalls is how many `cvs status` calls gave a usable
	// answer, recursive ones and per-directory ones alike.
	answeredCalls int
	// unanswered holds every directory whose own files cvs gave no
	// status for, with the reason. Nothing in statuses is from them.
	unanswered map[string]error
}

// failure is the error of a scan in which not one `cvs status` call
// answered — a server that cannot be reached, a working copy without a
// repository. As soon as one call answered, the scan is a result and
// failure is nil, even while unanswered lists directories: the gaps
// are the caller's to report.
func (s partitionScan) failure() error {
	if s.answeredCalls > 0 {
		return nil
	}
	for _, dir := range sortedKeys(s.unanswered) {
		return s.unanswered[dir]
	}
	return nil
}

// unansweredSummary names the directories without an answer for the
// banner: the first one, how many more, and the first one's reason.
// skip leaves out directories the caller already accounts for.
func unansweredSummary(unanswered map[string]error, skip func(dir string) bool) (label string, reason error, hasGaps bool) {
	var dirs []string
	for _, dir := range sortedKeys(unanswered) {
		if skip == nil || !skip(dir) {
			dirs = append(dirs, dir)
		}
	}
	if len(dirs) == 0 {
		return "", nil, false
	}
	label = dirs[0] + "/"
	if len(dirs) > 1 {
		label += fmt.Sprintf(" and %d more", len(dirs)-1)
	}
	return label, unanswered[dirs[0]], true
}

// sortedKeys returns the keys of m in sorted order.
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// retryGiveUpAfter is how many directories the per-directory retry of
// a failed partition asks at its start: when none of these first ones
// answers, it stops asking. A server that cannot be reached fails for
// every directory, and each of those calls can run into the executor's
// timeout. Once one directory has answered the retry asks all the
// rest, however many of them fail. Three is a choice, not a
// measurement.
const retryGiveUpAfter = 3

// runPartitionScan executes the per-partition `cvs status` worker pool
// synchronously and returns the combined result. Shared between the
// background-scan Cmd and the parallel branch of refreshStatusUser, so
// both paths get identical partitioning + concurrency behavior.
//
// A recursive partition that fails is asked again directory by
// directory (`cvs status -l`): cvs aborts a recursive status at the
// first directory the repository no longer has and says nothing about
// the directories after it. What still gives no answer then is listed
// in unanswered; see partitionScan.failure for when the scan as a
// whole counts as failed.
func runPartitionScan(executor *cvs.CVSExecutor, scope string) partitionScan {
	root := buildDirTree(executor.WorkDir, scope)
	specs := partitionTree(root)
	scan := partitionScan{unanswered: map[string]error{}}
	if len(specs) == 0 {
		return scan
	}
	nodes := map[string]*dirNode{}
	indexDirNodes(root, nodes)

	var (
		mu sync.Mutex
		wg sync.WaitGroup
	)
	// ask runs one `cvs status` and records its answer or its failure.
	ask := func(dir string, recursive bool) error {
		parsed, err := statusOfDir(executor, dir, recursive)
		mu.Lock()
		defer mu.Unlock()
		if err != nil {
			if !recursive {
				scan.unanswered[dir] = err
			}
			return err
		}
		scan.answeredCalls++
		scan.statuses = append(scan.statuses, parsed...)
		return nil
	}
	sem := make(chan struct{}, scanWorkerCount)
	for _, spec := range specs {
		wg.Add(1)
		go func(s scanSpec) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			if !s.recursive {
				_ = ask(s.dir, false) // recorded in scan.unanswered
				return
			}
			if ask(s.dir, true) == nil {
				return
			}
			// The partition as a whole failed: one directory at a time.
			dirs := subtreeDirs(nodes[s.dir])
			answeredHere := 0
			for i, dir := range dirs {
				err := ask(dir, false)
				if err == nil {
					answeredHere++
					continue
				}
				if answeredHere == 0 && i+1 == retryGiveUpAfter {
					// None of the first directories answered: the rest
					// get the same reason without being asked.
					mu.Lock()
					for _, rest := range dirs[i+1:] {
						scan.unanswered[rest] = err
					}
					mu.Unlock()
					return
				}
			}
		}(spec)
	}
	wg.Wait()
	return scan
}

// statusOfDir runs `cvs status` for dir — its own files only, or its
// whole subtree when recursive — and parses the answer.
func statusOfDir(executor *cvs.CVSExecutor, dir string, recursive bool) ([]cvs.FileStatus, error) {
	args := []string{"status"}
	if !recursive {
		args = append(args, "-l")
	}
	if dir != "." {
		args = append(args, dir)
	}
	result, err := executor.RunReadOnly(args...)
	if err := cvs.Failure(result, err); err != nil {
		return nil, err
	}
	// Combined, with dir as the parser's default context: cvs writes
	// "Examining <dir>" to stderr and the File: blocks to stdout, and
	// some versions skip the "Examining" line for a `-l <dir>` call
	// (most notably when the dir only contains Locally Removed files).
	return cvs.ParseStatusInDir(result.Combined, dir), nil
}

// indexDirNodes fills byPath with every node of the tree below n.
func indexDirNodes(n *dirNode, byPath map[string]*dirNode) {
	if n == nil {
		return
	}
	byPath[n.relPath] = n
	for _, c := range n.children {
		indexDirNodes(c, byPath)
	}
}

// subtreeDirs lists n and every directory below it, parents first.
func subtreeDirs(n *dirNode) []string {
	if n == nil {
		return nil
	}
	dirs := []string{n.relPath}
	for _, c := range n.children {
		dirs = append(dirs, subtreeDirs(c)...)
	}
	return dirs
}

// cvsStatusCode maps the long-form status strings emitted by `cvs status`
// to the single-letter codes used throughout the UI. Returns "" for
// statuses that don't map to anything actionable (e.g. "Up-to-date").
func cvsStatusCode(status string) string {
	return cvs.ClassifyStatus(status).StatusCode()
}
