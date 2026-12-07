package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/kmax-tech/lazycvs/cvs"
)

// A start action is what `lazycvs -action <name> [path]` does right
// after the TUI is up, so a launcher (a file manager, an editor) can
// offer "update this directory" as one keypress and still leave every
// cvs decision to lazycvs:
//
//	update        what the `u` key does on a directory: dry run for the
//	              path, then the update-preview dialog with the files
//	              an update would touch and the choice
//	              update / server wins / cancel
//	force-update  the force-update confirmation for the path (the `U` key)
type StartAction string

const (
	StartActionNone        StartAction = ""
	StartActionUpdate      StartAction = "update"
	StartActionForceUpdate StartAction = "force-update"
)

// ParseStartAction validates the value of the -action flag. The empty
// string is "no action". Returns an error naming the accepted values
// for anything else.
func ParseStartAction(name string) (StartAction, error) {
	switch a := StartAction(name); a {
	case StartActionNone, StartActionUpdate, StartActionForceUpdate:
		return a, nil
	}
	return StartActionNone, fmt.Errorf("unknown action %q (want %q or %q)",
		name, StartActionUpdate, StartActionForceUpdate)
}

// WithStartAction returns the app set up to run action on target once
// it starts. target is relative to the working copy; "" means the
// working copy itself.
func (m App) WithStartAction(action StartAction, target string) App {
	if target == "" {
		target = "."
	}
	m.startAction = action
	m.startTarget = target
	return m
}

// previewUpdate begins the update of the directory target: it shows
// the "asking the server" progress line and returns the dry run, whose
// updatePreviewMsg opens the update-preview dialog. One entry for the
// `u` key on a directory and for `-action update`.
// Side effects: sets the progress banner.
func (m *App) previewUpdate(target string) tea.Cmd {
	m.setProgress("⟳ Asking the server what an update of " + m.targetLabel(target) + " would change…")
	return previewUpdateCmd(m.exec, m.rootGen, target)
}

// startActionMsg is sent once from Init when a start action is set.
type startActionMsg struct{}

// updatePreviewMsg carries the dry run the update-preview dialog shows.
type updatePreviewMsg struct {
	target string
	result *cvs.UpdateResult
	err    error
	gen    uint64
}

// updateConfirmedMsg is the `y` of the update-preview dialog: run the
// real update on target and report what it changed.
type updateConfirmedMsg struct {
	target string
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
		switch {
		case err != nil:
			msg.err = err
		case strings.Contains(r.Combined, cvsAbortedMarker):
			msg.err = fmt.Errorf("cvs aborted: %s", lastOutputLine(r.Combined))
		case !r.Success:
			msg.err = fmt.Errorf("cvs -n update exited %d", r.ExitCode)
		default:
			msg.result = cvs.ParseUpdate(r.Stdout, r.Stderr, "")
		}
		return msg
	}
}

// lastOutputLine returns the last non-empty line of s, trimmed.
func lastOutputLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// localChangeCount is the number of files in a dry run that carry local
// changes an update would not simply replace: modified ones and
// conflicts. It decides whether the preview offers "server wins".
func localChangeCount(r *cvs.UpdateResult) int {
	return len(r.Modified) + len(r.Conflicts)
}

// updateTouchesNothing reports whether a dry run lists no file an
// update would fetch, merge, or be blocked by.
func updateTouchesNothing(r *cvs.UpdateResult) bool {
	return len(r.Updated)+len(r.Modified)+len(r.Conflicts)+len(r.InTheWay) == 0
}

// updatePreviewText renders a dry run for the update-preview dialog:
// one block per kind of file, each line as cvs prints it (`U path`).
// Unknown files (`?`) are left out — an update does not touch them.
// "Conflict" covers both cases cvs prints as `C` in a dry run: local
// and server changes that collide, and markers left by an earlier
// update. Headings stay under 50 characters: the dialog's viewport
// cuts a longer line instead of wrapping it.
func updatePreviewText(r *cvs.UpdateResult) string {
	var b strings.Builder
	writeEntryBlock(&b, "Newer on the server, fetched", "U", entryPaths(r.Updated))
	writeEntryBlock(&b, "Changed locally, kept and merged", "M", entryPaths(r.Modified))
	writeEntryBlock(&b, "Conflict, local and server collide", "C", entryPaths(r.Conflicts))
	writeEntryBlock(&b, "Blocked by a local file not in CVS", "!", inTheWayPaths(r.InTheWay))
	return strings.TrimRight(b.String(), "\n")
}

// updateReportText renders what a finished update did, for the notice
// shown after an update confirmed in the preview dialog. Empty when
// the update changed no file.
func updateReportText(r *cvs.UpdateResult) string {
	var b strings.Builder
	writeEntryBlock(&b, "Fetched from the server", "U", entryPaths(r.Updated))
	writeEntryBlock(&b, "Changed locally, kept", "M", entryPaths(r.Modified))
	writeEntryBlock(&b, "Now in conflict, r takes the server version", "C", entryPaths(r.Conflicts))
	return strings.TrimRight(b.String(), "\n")
}

// writeEntryBlock appends "heading (n):" and one "  <code> <path>" line
// per path, followed by a blank line; nothing for an empty list.
func writeEntryBlock(b *strings.Builder, heading, code string, paths []string) {
	if len(paths) == 0 {
		return
	}
	fmt.Fprintf(b, "%s (%d):\n", heading, len(paths))
	for _, p := range paths {
		fmt.Fprintf(b, "  %s %s\n", code, p)
	}
	b.WriteString("\n")
}

func entryPaths(entries []cvs.FileEntry) []string {
	paths := make([]string, len(entries))
	for i, e := range entries {
		paths[i] = e.Path
	}
	return paths
}

func inTheWayPaths(entries []cvs.InTheWayEntry) []string {
	paths := make([]string, len(entries))
	for i, e := range entries {
		paths[i] = e.Path
	}
	return paths
}
