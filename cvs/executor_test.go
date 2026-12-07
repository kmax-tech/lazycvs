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
