package tui

import (
	"github.com/kmax-tech/lazycvs/cvs"
	"os"
	"path/filepath"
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
		cvsDir := filepath.Join(m.exec.WorkDir, dir, "CVS")
		if _, err := os.Stat(cvsDir); os.IsNotExist(err) {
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
		args := []string{"status", "-l"}
		if dir != "." {
			args = append(args, dir)
		}
		result, err := executor.RunReadOnly(args...)
		if err := cvs.Failure(result, err); err != nil {
			return dirStatusMsg{dir: dir, epoch: epoch, gen: gen, err: err}
		}
		// Pass `dir` as the parser's default context: some CVS versions
		// skip the "Examining <dir>" line for a `-l <dir>` invocation
		// (most notably when the dir only contains Locally Removed
		// files), which would leave parsed paths as bare basenames and
		// surface them in the parent dir instead of the scoped subdir.
		// Use Combined: cvs writes "Examining <dir>" to stderr and the
		// File: blocks to stdout. Only the combined stream preserves the
		// order needed to attribute each file to the right dir.
		return dirStatusMsg{dir: dir, statuses: cvs.ParseStatusInDir(result.Combined, dir), epoch: epoch, gen: gen}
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
		statuses, err := runPartitionScan(executor, scope)
		return dirStatusMsg{
			dir:       dirLabel,
			recursive: true,
			statuses:  statuses,
			err:       err,
			epoch:     epoch,
			gen:       gen,
		}
	}
}

// runPartitionScan executes the per-partition `cvs status` worker pool
// synchronously and returns the combined result. Shared between the
// background-scan Cmd and the parallel branch of refreshStatusUser, so
// both paths get identical partitioning + concurrency behavior.
//
// Returns the first failure of any partition (see cvs.Failure). The
// statuses of the partitions that did answer come back with it, but a
// caller must not treat them as the state of the whole scope.
func runPartitionScan(executor *cvs.CVSExecutor, scope string) ([]cvs.FileStatus, error) {
	root := buildDirTree(executor.WorkDir, scope)
	specs := partitionTree(root)
	if len(specs) == 0 {
		return nil, nil
	}
	var firstErr error

	var (
		mu       sync.Mutex
		combined []cvs.FileStatus
		wg       sync.WaitGroup
	)
	sem := make(chan struct{}, scanWorkerCount)
	for _, spec := range specs {
		wg.Add(1)
		go func(s scanSpec) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			args := []string{"status"}
			if !s.recursive {
				args = append(args, "-l")
			}
			if s.dir != "." {
				args = append(args, s.dir)
			}
			result, err := executor.RunReadOnly(args...)
			if err := cvs.Failure(result, err); err != nil {
				mu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				mu.Unlock()
				return
			}
			parsed := cvs.ParseStatusInDir(result.Combined, s.dir)
			if len(parsed) == 0 {
				return
			}
			mu.Lock()
			combined = append(combined, parsed...)
			mu.Unlock()
		}(spec)
	}
	wg.Wait()
	return combined, firstErr
}

// cvsStatusCode maps the long-form status strings emitted by `cvs status`
// to the single-letter codes used throughout the UI. Returns "" for
// statuses that don't map to anything actionable (e.g. "Up-to-date").
func cvsStatusCode(status string) string {
	return cvs.ClassifyStatus(status).StatusCode()
}
