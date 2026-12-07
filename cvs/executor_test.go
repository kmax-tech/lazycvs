package cvs

import (
	"errors"
	"testing"
)

func TestFailure(t *testing.T) {
	timeout := errors.New("command timed out after 30s")
	for _, c := range []struct {
		name    string
		r       *CommandResult
		err     error
		wantErr string // "" = no failure
	}{
		{"clean run", &CommandResult{Args: []string{"update", "f"}, Success: true}, nil, ""},
		{"could not start", nil, timeout, "command timed out after 30s"},
		{"timed out", &CommandResult{Args: []string{"commit"}, ExitCode: -1}, timeout, "command timed out after 30s"},
		{"rejected commit", &CommandResult{Args: []string{"commit", "-m", "x", "f"}, ExitCode: 1}, nil, "cvs commit exited 1"},
		{"global flags before the command", &CommandResult{Args: []string{"-q", "rlog", "mod"}, ExitCode: 1}, nil, "cvs rlog exited 1"},
		{"informational exit 1", &CommandResult{Args: []string{"-n", "update"}, ExitCode: 1, Success: true, Combined: "C f.txt\n"}, nil, ""},
		{"aborted behind an informational exit", &CommandResult{Args: []string{"-n", "update"}, ExitCode: 1, Success: true,
			Combined: "cvs update: warning\ncvs [update aborted]: connect to host failed\n"}, nil,
			"cvs aborted: cvs [update aborted]: connect to host failed"},
		// What a cvs server answers when its repository is not there
		// (cvs 1.12.13 through :fork:, exit 1): no "aborted" anywhere.
		{"server without its repository behind an informational exit", &CommandResult{Args: []string{"status"}, ExitCode: 1, Success: true,
			Combined: "Cannot access /srv/cvsroot/CVSROOT\nNo such file or directory\n"}, nil,
			"cvs aborted: Cannot access /srv/cvsroot/CVSROOT: No such file or directory"},
		{"a file named like the server's refusal", &CommandResult{Args: []string{"status"}, Success: true,
			Combined: "File: Cannot access notes.txt\tStatus: Up-to-date\n"}, nil, ""},
		{"exit 1 without a word", &CommandResult{Args: []string{"status", "-l", "src"}, ExitCode: 1, Success: true}, nil,
			"cvs status failed: exit 1 without any output"},
		// The server answers for part of the tree, then gives up.
		{"status cut short after a partial answer", &CommandResult{Args: []string{"status"}, ExitCode: 1, Success: true,
			Combined: "cvs status: Examining a\n===================================================================\nFile: f.txt            \tStatus: Locally Modified\n\n   Working revision:\t1.1\nFatal server error: disk full\n"}, nil,
			"cvs status failed: stopped after a partial answer: Fatal server error: disk full"},
		{"status at exit 1 that ends inside a block", &CommandResult{Args: []string{"status"}, ExitCode: 1, Success: true,
			Combined: "cvs status: cannot open directory /r/gone\n===================================================================\nFile: f.txt            \tStatus: Up-to-date\n\n   Working revision:\t1.1\n   Sticky Options:\t(none)\n\n"}, nil, ""},

		// Dry runs, as the executor returns them: stdout and stderr apart
		// (dryRun). A server refusing in its own words is cvs 1.12.13
		// through :fork:, the server answering "E Fatal server error:
		// disk full".
		{"server refusal in words lazycvs has never seen",
			dryRun(1, "", "Fatal server error: disk full\n"), nil,
			"cvs update failed: Fatal server error: disk full"},
		{"dry run at exit 1 without a word",
			dryRun(1, "", ""), nil,
			"cvs update failed: exit 1 without any output"},
		{"exit 1 with a warning in cvs's own voice",
			dryRun(1, "", "cvs update: cannot open directory /r/mod/gone: No such file or directory\n"), nil, ""},
		{"exit 1 with an unknown line on stderr before ordinary ones",
			dryRun(1, "? new.txt\nM a.txt\n", "Welcome to the server\ncvs update: skipping directory gone\n"), nil, ""},
		{"exit 1 with file lines and nothing on stderr",
			dryRun(1, "C f.txt\n", ""), nil, ""},
		{"dry run cut short after a partial answer",
			dryRun(1, "? a/new.txt\nM a/f.txt\n", "Fatal server error: disk full\n"), nil,
			"cvs update failed: stopped after a partial answer: Fatal server error: disk full"},
		// The server gives up between the pieces of a file line: after
		// "M " and after the name (recorded, cvs 1.12.13 through :fork:).
		// Merged into one stream these read "M Fatal server error: disk
		// full" and "M a/f.txtFatal server error: disk full".
		{"dry run cut short after the status letter",
			dryRun(1, "? a/new.txt\nM a/f.txt\nM ", "Fatal server error: disk full\n"), nil,
			"cvs update failed: stopped in the middle of a line: Fatal server error: disk full"},
		{"dry run cut short before the end of the line",
			dryRun(1, "? a/new.txt\nM a/f.txt", "Fatal server error: disk full\n"), nil,
			"cvs update failed: stopped in the middle of a line: Fatal server error: disk full"},
		{"stdout ending inside a line with nothing said",
			dryRun(0, "M ", ""), nil,
			"cvs update failed: stopped in the middle of a line: no message from cvs"},
		// Recorded from cvs 1.12.13 (through :fork: and by path, six runs
		// each, identical; every line recorded, the repository's path
		// shortened to /r): a dry run in which one directory is gone
		// from the server, one file conflicts and one merges. cvs itself
		// ended it with exit 0; exit 1 is set here, as a server warning
		// elsewhere in the tree would cause, so that the rule judges it.
		// The lines of a merge are on stdout, the merge program's
		// warning on stderr.
		{"dry run with a conflict and a merge",
			dryRun(1,
				"RCS file: /r/mod/z/clash.txt,v\n"+
					"retrieving revision 1.1.1.1\n"+
					"retrieving revision 1.2\n"+
					"Merging differences between 1.1.1.1 and 1.2 into clash.txt\n"+
					"C z/clash.txt\n"+
					"RCS file: /r/mod/z/clean.txt,v\n"+
					"retrieving revision 1.1.1.1\n"+
					"retrieving revision 1.2\n"+
					"Merging differences between 1.1.1.1 and 1.2 into clean.txt\n"+
					"M z/clean.txt\n",
				"cvs update: cannot open directory /r/mod/gone: No such file or directory\n"+
					"cvs update: skipping directory gone\n"+
					"rcsmerge: warning: conflicts during merge\n"+
					"cvs update: conflicts found in z/clash.txt\n"), nil, ""},
		// Made from the recording, not recorded: the merge program's
		// warning as the last line of stderr.
		{"dry run whose stderr ends with the merge program's warning",
			dryRun(1, "C z/clash.txt\n", "rcsmerge: warning: conflicts during merge\n"), nil, ""},
		// A result that is not split is not judged: the executor makes
		// every dry run a split one.
		{"dry run in one merged stream", &CommandResult{Args: []string{"-n", "-q", "update"}, ExitCode: 1, Success: true,
			Combined: "Fatal server error: disk full\n"}, nil, ""},
		{"unknown words at exit 0", &CommandResult{Args: []string{"status"}, Success: true,
			Combined: "Welcome to the server\n"}, nil, ""},
		{"diff output is not judged", &CommandResult{Args: []string{"diff", "-u", "f"}, ExitCode: 1, Success: true,
			Combined: "Index: f\n"}, nil, ""},
	} {
		got := Failure(c.r, c.err)
		switch {
		case c.wantErr == "" && got != nil:
			t.Errorf("%s: Failure = %v, want nil", c.name, got)
		case c.wantErr != "" && (got == nil || got.Error() != c.wantErr):
			t.Errorf("%s: Failure = %v, want %q", c.name, got, c.wantErr)
		}
	}
}

// A dry run skips directories it would have to create and says so:
// "New directory `x' -- ignored". The files below them are missing
// from its answer, so the directories themselves are part of it.
func TestParseUpdateNewDirectories(t *testing.T) {
	out := "? bibliographies-by-field\n" +
		"M notes.txt\n" +
		"cvs update: New directory `bibliographies-by-field' -- ignored\n" +
		"cvs update: New directory `sub/history' -- ignored\n" +
		"U webis/a.bib\n"
	r := ParseUpdate(out, out, "")
	if len(r.NewDirs) != 2 || r.NewDirs[0] != "bibliographies-by-field" || r.NewDirs[1] != "sub/history" {
		t.Errorf("NewDirs = %v, want the two skipped directories", r.NewDirs)
	}
}

// dryRun is the result the executor returns for a dry-run update that
// ended with exit status exit: stdout and stderr apart (Split).
func dryRun(exit int, stdout, stderr string) *CommandResult {
	return &CommandResult{
		Args:     []string{"-n", "-q", "update", "-d", "-P"},
		ExitCode: exit,
		Success:  true,
		Split:    true,
		Stdout:   stdout,
		Stderr:   stderr,
		Combined: stdout + stderr,
	}
}
