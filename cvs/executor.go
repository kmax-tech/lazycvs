package cvs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// CVSExecutor runs CVS commands with mutex serialization and timeout.
// Write commands use an exclusive lock; read-only commands (status, diff,
// log) can run concurrently via RunReadOnly.
type CVSExecutor struct {
	WorkDir string
	CVSBin  string
	Timeout time.Duration
	Log     *CommandLog
	mu      sync.RWMutex

	// retired is closed by Retire when the app stops using this executor
	// (a follow-mode re-root). Read-only commands then stop: a running
	// one is killed, a queued one never starts. nil (an executor built
	// as a literal, as tests do) never retires.
	retired    chan struct{}
	retireOnce sync.Once
}

// NewCVSExecutor creates a new executor.
func NewCVSExecutor(workDir, cvsBin string, timeout time.Duration, log *CommandLog) *CVSExecutor {
	return &CVSExecutor{
		WorkDir: workDir,
		CVSBin:  cvsBin,
		Timeout: timeout,
		Log:     log,
		retired: make(chan struct{}),
	}
}

// ErrRetired is returned by RunReadOnly on a retired executor.
var ErrRetired = errors.New("executor retired")

// Retire stops this executor's read-only work: running status/diff/log
// commands are killed and later ones return ErrRetired without running,
// silently — the caller replaced the executor and logs that once
// itself. Write commands are untouched (the app never retires an
// executor while one runs, and killing a commit midway is never fine).
// Safe to call more than once.
func (e *CVSExecutor) Retire() {
	if e.retired == nil {
		return
	}
	e.retireOnce.Do(func() { close(e.retired) })
}

// isRetired reports whether Retire was called.
func (e *CVSExecutor) isRetired() bool {
	select {
	case <-e.retired:
		return true
	default:
		return false
	}
}

// Run executes a CVS command with an exclusive lock.
func (e *CVSExecutor) Run(args ...string) (*CommandResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.run(nil, nil, e.Timeout, args...)
}

// RunReadOnly executes a read-only CVS command (status, diff, log) with a
// shared lock, allowing multiple reads to run concurrently.
func (e *CVSExecutor) RunReadOnly(args ...string) (*CommandResult, error) {
	if e.isRetired() {
		return nil, ErrRetired
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.run(e.retired, nil, e.Timeout, args...)
}

// RunReadOnlyTimeout is RunReadOnly with its own time limit instead of
// the executor-wide one — for reads known to outlast it, such as
// `cvs rlog` over a whole module (69 s on webis's lecturenotes,
// 2026-12-01, against a 60 s default).
func (e *CVSExecutor) RunReadOnlyTimeout(timeout time.Duration, args ...string) (*CommandResult, error) {
	if e.isRetired() {
		return nil, ErrRetired
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.run(e.retired, nil, timeout, args...)
}

// RunReadOnlyStdout is RunReadOnly for commands whose stdout is file
// content (`cvs co -p`): stdout comes back as the exact bytes cvs wrote,
// never merged with stderr. The merged stream of RunReadOnly is right for
// parsers that need stderr's progress lines in order, but it lets a
// server warning land inside a PDF or an image. The logged result (and the
// returned one) carries stderr plus a one-line size note in place of the
// content, so the Console panel never renders binary data.
func (e *CVSExecutor) RunReadOnlyStdout(args ...string) ([]byte, *CommandResult, error) {
	if e.isRetired() {
		return nil, nil, ErrRetired
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	var stdout bytes.Buffer
	result, err := e.run(e.retired, &stdout, e.Timeout, args...)
	return stdout.Bytes(), result, err
}

// dashPathArgs rewrites arguments that are really working-copy paths
// but look like flags: a file named "-dashfile.txt" handed to cvs as
// an argument produces "add: illegal option -- d" and no action at
// all. Prefixing it with "./" makes cvs read it as the path it is.
//
// The test is deliberately narrow — the argument must start with "-",
// be longer than a short flag, and exist in the working copy — because
// every cvs flag we pass is one or two characters and none of them
// names a file. A working copy containing a file called exactly "-u"
// would still confuse cvs, and confuses it from a shell too.
//
// This lives in the executor rather than at the twenty call sites that
// build paths into arguments: a rule that has to be remembered
// separately at each of them is a rule that will be forgotten at the
// twenty-first.
func dashPathArgs(workDir string, args []string) []string {
	out := make([]string, len(args))
	copy(out, args)
	for i, a := range out {
		if i == 0 || !strings.HasPrefix(a, "-") || len(a) <= 2 {
			continue
		}
		if _, err := os.Lstat(filepath.Join(workDir, a)); err == nil {
			out[i] = "./" + a
		}
	}
	return out
}

// run executes one cvs command. stop, when non-nil, kills the command
// once closed (Retire); such a command is not logged and returns
// ErrRetired. stdout, when non-nil, receives the raw stdout bytes and the
// result's text fields hold only stderr plus a size note (see
// RunReadOnlyStdout); nil merges both streams into the result — except
// for a dry-run or force update, whose streams the result holds apart
// (splitStreams).
func (e *CVSExecutor) run(stop <-chan struct{}, stdout *bytes.Buffer, timeout time.Duration, args ...string) (*CommandResult, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if stop != nil {
		go func() {
			select {
			case <-stop:
				cancel()
			case <-ctx.Done():
			}
		}()
	}

	args = dashPathArgs(e.WorkDir, args)
	cmd := exec.CommandContext(ctx, e.CVSBin, args...)
	cmd.Dir = e.WorkDir

	// cvs interleaves progress messages on stderr with data on stdout
	// (most visibly `cvs status`, where "Examining <dir>" headers are
	// on stderr but the File: blocks are on stdout). Parsers that need
	// to associate each file with the dir it lives in must see them in
	// the order cvs wrote them.
	//
	// Setting cmd.Stdout and cmd.Stderr to the SAME *bytes.Buffer makes
	// exec.Cmd reuse a single OS pipe for both streams; the kernel then
	// serializes writes from cvs at the syscall boundary so the
	// captured byte order matches cvs's actual write order.
	//
	// Side effect (not for a dry-run or force update, see below):
	// result.Stdout and result.Stderr end up identical
	// (both = combined output). Callers that used stderr for warning
	// regexes (move-away, stale dirs) keep working because those
	// regexes are specific enough that running them over the combined
	// stream doesn't false-match the data lines on stdout.
	var combined bytes.Buffer
	cmd.Stdout = &combined
	cmd.Stderr = &combined
	if stdout != nil {
		cmd.Stdout = stdout
	}
	// A dry-run or force update is read stream by stream (see
	// splitStreams).
	split := stdout == nil && isLenientUpdate(args)
	var streams *splitStreams
	if split {
		streams = &splitStreams{}
		cmd.Stdout = streamWriter{streams, &streams.stdout}
		cmd.Stderr = streamWriter{streams, &streams.stderr}
	}

	start := time.Now()
	err := cmd.Run()
	duration := time.Since(start)
	if stdout != nil {
		fmt.Fprintf(&combined, "[%d bytes of file content on stdout]\n", stdout.Len())
	}

	quoted := make([]string, len(args))
	for i, a := range args {
		if strings.ContainsAny(a, " \t\"'") {
			quoted[i] = fmt.Sprintf("%q", a)
		} else {
			quoted[i] = a
		}
	}

	// One merged text in all three fields, or for a split run each
	// stream in its own field and Combined in the order of arrival.
	outText, errText, bothText := combined.String(), combined.String(), combined.String()
	if split {
		outText, errText, bothText = streams.stdout.String(), streams.stderr.String(), streams.arrived.String()
	}
	result := &CommandResult{
		Command:   e.CVSBin + " " + strings.Join(quoted, " "),
		Args:      args,
		Stdout:    outText,
		Stderr:    errText,
		Combined:  bothText,
		Split:     split,
		Duration:  duration,
		Timestamp: start,
		WorkDir:   e.WorkDir,
		Success:   err == nil,
	}

	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			result.ExitCode = exitErr.ExitCode()
			if result.ExitCode == 1 && isInformationalExit(args) {
				result.Success = true
			}
		} else if ctx.Err() == context.DeadlineExceeded {
			result.ExitCode = -1
			// Append to all three: the Console panel renders Stdout,
			// or Combined for a split run, and the timeout must show
			// in either.
			msg := "\nTimeout: command exceeded " + timeout.String()
			result.Stdout += msg
			result.Stderr += msg
			result.Combined += msg
		}
	}

	if stop != nil && e.isRetired() && ctx.Err() == context.Canceled {
		return nil, ErrRetired
	}
	e.Log.Add(*result)

	if ctx.Err() == context.DeadlineExceeded {
		return result, fmt.Errorf("command timed out after %s", timeout)
	}

	return result, nil
}

// splitStreams collects a command's stdout and stderr each on its own,
// and both together in the order their pieces arrived here.
//
// Why a dry-run or force update (isLenientUpdate) is read this way: its
// file lines ("M a.txt") are on stdout and a server's error is on
// stderr. A server that gives up
// in the middle of a file line leaves stdout ending without a newline
// ("M " or "M a.txt"); merged into one stream that reads as the file
// "M Fatal server error: disk full" (issue 072). Nothing that reads
// these updates needs the two streams in one order.
//
// arrived is for the Console panel only. Its order is the order the
// two pipes were read in, which can differ from the order cvs wrote in
// when both streams are written at nearly the same time.
type splitStreams struct {
	mu      sync.Mutex
	stdout  bytes.Buffer
	stderr  bytes.Buffer
	arrived bytes.Buffer
}

// streamWriter writes to one stream of a splitStreams and to its
// arrived buffer.
type streamWriter struct {
	streams *splitStreams
	own     *bytes.Buffer
}

func (w streamWriter) Write(p []byte) (int, error) {
	w.streams.mu.Lock()
	defer w.streams.mu.Unlock()
	w.own.Write(p)
	return w.streams.arrived.Write(p)
}

// isLenientUpdate reports whether args are an update whose exit 1 the
// executor counts as success (isInformationalExit): a dry run
// (`cvs -n … update`) or a force update (`cvs update -C`). Exit 1 is
// ordinary for both — a dry run that skips a directory, a force update
// that leaves a conflicted file — so the exit status cannot tell a
// server that gave up from a run that did its work.
func isLenientUpdate(args []string) bool {
	return subcommand(args) == "update" && isInformationalExit(args)
}

// Failure is the one answer to "did this cvs run fail?" for a finished
// Run or RunReadOnly. It returns
//   - err, when the command could not be started or timed out;
//   - "cvs aborted: <cvs's reason>", when cvs said it stopped before
//     doing its work (server unreachable, no login, no repository at
//     the server; see abortReason). The exit status
//     cannot tell this from "there are differences" — both are 1, and
//     for diff, status, log, -n update and update -C the executor counts
//     exit 1 as success (isInformationalExit);
//   - "cvs <command> failed: <the end of the output>", when a status or
//     dry-run or force update ended with exit 1 and its output does not
//     end with cvs reporting on its work, or is empty; and, at any exit
//     status, when such an update's stdout ends inside a line (see
//     unexplainedExit);
//   - "cvs <command> exited <n>", for every other exit status the
//     executor does not count as success;
//   - nil otherwise.
func Failure(r *CommandResult, err error) error {
	if err != nil {
		return err
	}
	if r == nil {
		return nil
	}
	if reason, aborted := abortReason(r); aborted {
		return fmt.Errorf("cvs aborted: %s", reason)
	}
	if said, unexplained := unexplainedExit(r); unexplained {
		return fmt.Errorf("cvs %s failed: %s", subcommand(r.Args), said)
	}
	if !r.Success {
		return fmt.Errorf("cvs %s exited %d", subcommand(r.Args), r.ExitCode)
	}
	return nil
}

// unexplainedExit reports a status, dry-run update or force update
// whose output does not end with cvs reporting on its work. Their exit 1
// the executor counts as success (isInformationalExit); the missing
// lines of the first two read as "nothing has changed", and a force
// update cut short reads as done while files are still as they were.
//
// It catches what a server says in its own words when it gives up, for
// which no fixed wording exists. The server's error ends its answer, so
// its words are the last thing cvs prints — whether it gave up at once
// or after answering for part of the tree. Seen with cvs 1.12.13
// through :fork: and a server that sends "E Fatal server error: disk
// full":
//
//	? a/new.txt
//	Fatal server error: disk full          (exit 1)
//
// Only the end is judged, not every line: an unknown line followed by
// ordinary ones is not a failure.
//
// What is read:
//   - status: the merged output (Combined); its last lines must be of
//     statusLineRe.
//   - dry-run and force update (isLenientUpdate): only a split result
//     (CommandResult.Split, which the executor makes of every such
//     run) is judged. The last lines of
//     stderr must be of updateStderrRe, and stdout must end with a
//     newline — in a dry run, a server that gives up in the middle
//     of a file line leaves it ending in "M " or "M a.txt" (a force
//     update prints no line it has not received whole). That check
//     does not wait for exit 1.
//
// said is the unknown end on one line — its last three lines, after a
// "…" when there were more — or "exit 1 without any output". When cvs
// had reported something before the unknown end, said starts with
// "stopped after a partial answer"; when stdout ends inside a line,
// with "stopped in the middle of a line".
func unexplainedExit(r *CommandResult) (said string, unexplained bool) {
	if r == nil {
		return "", false
	}
	var judged string // the text whose end must be cvs reporting
	var workLine *regexp.Regexp
	reportedBefore := false // cvs reported something outside judged
	switch {
	case subcommand(r.Args) == "status":
		workLine = statusLineRe
		judged = r.Combined
		if judged == "" {
			judged = r.Stdout
		}
	case isLenientUpdate(r.Args) && r.Split:
		workLine = updateStderrRe
		judged = r.Stderr
		reportedBefore = strings.TrimSpace(r.Stdout) != ""
		if r.Stdout != "" && !strings.HasSuffix(r.Stdout, "\n") {
			why := lastLine(r.Stderr)
			if why == "" {
				why = "no message from cvs"
			}
			return "stopped in the middle of a line: " + why, true
		}
	default:
		return "", false
	}
	if r.ExitCode != 1 {
		return "", false
	}
	var lines []string
	for _, line := range strings.Split(judged, "\n") {
		if strings.TrimSpace(line) != "" {
			lines = append(lines, strings.TrimRight(line, " \t\r"))
		}
	}
	if len(lines) == 0 {
		if reportedBefore {
			return "", false
		}
		return "exit 1 without any output", true
	}
	end := len(lines)
	for end > 0 && !workLine.MatchString(lines[end-1]) {
		end--
	}
	if end == len(lines) {
		return "", false
	}
	unknown := lines[end:]
	const shown = 3
	if len(unknown) > shown {
		unknown = append([]string{"…"}, unknown[len(unknown)-shown:]...)
	}
	for i := range unknown {
		unknown[i] = strings.TrimSpace(unknown[i])
	}
	said = strings.Join(unknown, " / ")
	if end > 0 || reportedBefore {
		said = "stopped after a partial answer: " + said
	}
	return said, true
}

// cvsVoice is how a message of cvs itself starts, from the client or
// passed on from the server: "cvs update: …", "cvs status: …",
// "cvs server: …". The first word is the program's name and need not be
// "cvs". A last line in this voice is trusted whatever it says: cvs
// warns in it at exit 1 as a matter of course ("cannot open directory
// …"), and what stops a command it words as "[… aborted]" (abortReason).
const cvsVoice = `\S+ (update|status|server): `

// updateStderrRe matches a line cvs writes to stderr while an update
// does its work: a message in its own voice (cvsVoice), or the merge
// program's ("rcsmerge: warning: conflicts during merge"). The file
// lines and the other lines of a merge are on stdout.
var updateStderrRe = regexp.MustCompile(`^(` + cvsVoice + `|rcsmerge: )`)

// statusLineRe matches a line in which cvs reports on its work for a
// status: its own voice, a "? new.txt" line, and the lines of a status
// block — the row of "=", "File: …" and the indented lines below it.
// Any indented line matches, inside a block or not.
var statusLineRe = regexp.MustCompile(`^(` + cvsVoice + `|\? \S|={20,}|File: |[ \t]+\S)`)

// Aborted reports whether cvs said it stopped before doing its work
// (see abortReason).
func Aborted(r *CommandResult) bool {
	_, aborted := abortReason(r)
	return aborted
}

// abortReason finds cvs's statement that it stopped before doing its
// work and returns it as one line. Two forms are known:
//   - the client's own: a line ending in "aborted]: <why>" (abortedMarker);
//   - a server that does not find its repository (serverRefusalRe),
//     which the client passes on without adding an "aborted" line.
func abortReason(r *CommandResult) (reason string, aborted bool) {
	if r == nil {
		return "", false
	}
	out := r.Combined
	if out == "" {
		out = r.Stdout
	}
	if strings.Contains(out, abortedMarker) {
		return lastLine(out), true
	}
	if m := serverRefusalRe.FindStringSubmatch(out); m != nil {
		reason = m[1]
		if why := strings.TrimSpace(m[2]); why != "" {
			reason += ": " + why
		}
		return reason, true
	}
	return "", false
}

// abortedMarker is how cvs ends its message when a command stopped
// before doing its work: "cvs [update aborted]: connect to … failed".
const abortedMarker = " aborted]"

// serverRefusalRe matches what a cvs server answers when the root the
// client names is not a repository there, with the reason on the next
// line. Seen with cvs 1.12.13 through :fork:, exit 1, for update,
// -n update and status alike:
//
//	Cannot access /srv/cvsroot/CVSROOT
//	No such file or directory
//
// Anchored to a whole line ending in /CVSROOT so that a file name in
// cvs's output cannot match.
var serverRefusalRe = regexp.MustCompile(`(?m)^(Cannot access \S.*/CVSROOT)[ \t]*\r?\n?(.*)$`)

// lastLine returns the last non-empty line of s, trimmed.
func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// subcommand returns the cvs command in args: the first argument that
// is not a flag ("-n -q update -d" → "update").
func subcommand(args []string) string {
	for _, a := range args {
		if !strings.HasPrefix(a, "-") {
			return a
		}
	}
	return ""
}

// DryRunUpdate runs cvs update in dry-run mode and parses the result.
// A run that failed (see Failure — an unreachable server among them)
// returns the error and no result: its empty output is not "nothing
// has changed".
func (e *CVSExecutor) DryRunUpdate() (*UpdateResult, error) {
	result, err := e.RunReadOnly("-n", "-q", "update", "-d", "-P")
	if err := Failure(result, err); err != nil {
		return nil, err
	}

	update := ParseUpdate(result.Stdout, result.Stderr, e.WorkDir)
	update.Duration = result.Duration
	return update, nil
}

// ValidatePath checks that a path is safe (no traversal, no symlink
// escape). Enforced centrally by the TUI's action dispatchers before
// any cvs or filesystem operation touches the path.
func (e *CVSExecutor) ValidatePath(path string) error {
	if path == "" {
		return fmt.Errorf("path is empty")
	}
	if filepath.IsAbs(path) {
		return fmt.Errorf("absolute paths are not allowed: %s", path)
	}

	cleaned := filepath.Clean(path)
	if cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(os.PathSeparator)) {
		return fmt.Errorf("path outside working copy: %s", path)
	}

	full := filepath.Join(e.WorkDir, cleaned)
	resolved, err := filepath.EvalSymlinks(full)
	if err != nil {
		// File may not exist yet (e.g. for add), just check the directory
		resolved, err = filepath.EvalSymlinks(filepath.Dir(full))
		if err != nil {
			return fmt.Errorf("cannot resolve path: %s", path)
		}
		resolved = filepath.Join(resolved, filepath.Base(full))
	}

	// Resolve the working dir too: on macOS /tmp and /var are symlinks
	// into /private, so an unresolved WorkDir would flag every valid
	// path as escaping. The comparison is path-boundary aware — a
	// sibling like <workdir>-evil must not pass the prefix test.
	wd, err := filepath.EvalSymlinks(e.WorkDir)
	if err != nil {
		wd = e.WorkDir
	}
	if resolved != wd && !strings.HasPrefix(resolved, wd+string(os.PathSeparator)) {
		return fmt.Errorf("path escapes working copy: %s", path)
	}

	return nil
}

// isInformationalExit reports whether an exit-1 from CVS for the given args
// is "informational" (the command succeeded in delivering data, exit code 1
// just signals a noteworthy condition like differences/conflicts) rather than
// a real failure. Used to keep the unread-error counter focused on real
// problems.
func isInformationalExit(args []string) bool {
	dryRun := false
	cmd := ""
	for _, a := range args {
		if a == "-n" {
			dryRun = true
			continue
		}
		// First non-flag arg is the cvs subcommand.
		if cmd == "" && !strings.HasPrefix(a, "-") {
			cmd = a
		}
	}
	switch cmd {
	case "diff", "status", "log":
		return true
	case "update":
		return dryRun || hasFlag(args, "-C")
	}
	return false
}

func hasFlag(args []string, flag string) bool {
	for _, a := range args {
		if a == flag {
			return true
		}
	}
	return false
}
